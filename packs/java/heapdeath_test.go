package javapack_test

import (
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// TestJavaTestHeapClimbsWithoutItsMark (JK-PW64Q): a test JVM that dies of heap exhaustion and
// leaves no heap mark still climbs the ladder, read from the words it dies with. In CI a JVM on
// 256 MiB whose test kept the heap it filled died as "OutOfMemoryError thrown from the
// UncaughtExceptionHandler in thread jk-test-runner", too starved to print the message, and
// HotSpot never ran -XX:OnOutOfMemoryError (no mark, no "# java.lang.OutOfMemoryError" report):
// the step failed instead of running again. Here the mark is impossible, not unlikely: the run's
// outputs, and the marks directory with them, sit under a directory whose name holds ';', which
// HotSpot splits OnOutOfMemoryError's commands on, so the pack gives the JVMs no mark flag at all
// (SuiteHeapRun.onOutOfMemory). midTest keeps 500 MiB in a static field on a 384 MiB heap: the
// same starved death, every run. Both ladders: a suite in one JVM, and a JVM per class (the class
// the dead JVM held runs again).
func TestJavaTestHeapClimbsWithoutItsMark(t *testing.T) {
	parallelRows(t)
	for _, c := range []struct{ name, toml string }{
		{"one JVM", ""},
		{"a JVM per class", "\n[java.test]\nclasses-per-jvm = 1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setupAlone(t)
			dir := fixture(t)
			write(t, filepath.Join(dir, "jk.toml"), fixtureToml+c.toml)
			write(t, filepath.Join(dir, "src/test/java/com/example/BigTest.java"), midTest)
			out := filepath.Join(t.TempDir(), "no;mark", "out")
			b := newBuilder(t, f, dir, smallBudget(&memoryBook{}), func(cf *pack.Config) { cf.OutputRoot = out })
			b.verb = "test"
			b.request = &protocol.BuildRequest{}
			did, r := b.build()
			if did["test"] != "ran" {
				for _, f := range r.Failed {
					t.Logf("%s: %v", f, r.Nodes[f].Err)
				}
				for _, o := range b.output() {
					t.Logf("%s %s: %s", o.Step, o.Stream, o.Line)
				}
				t.Fatalf("a suite that needs 500 MiB on 384 MiB, with no heap mark: %v; diagnostics %v", did, b.diagnostics())
			}
			ds := b.diagnostics()
			if n := said(ds, "ran out of heap at 384 MiB; running it again at 768 MiB (it left no heap mark"); n != 1 {
				t.Errorf("climbed %d times from 384 MiB on its words, want once: %v", n, ds)
			}
			for _, cs := range b.cases() {
				if cs.Outcome != protocol.TestPassed {
					t.Errorf("case %v: %s %s", cs.Test, cs.Outcome, cs.Message)
				}
			}
		})
	}
}

// memoryTest runs out of Metaspace (MODE meta: classes defined until the JVM's
// -XX:MaxMetaspaceSize is spent) or of direct buffer memory (MODE direct: 8 MiB past a 1 MiB
// -XX:MaxDirectMemorySize).
const memoryTest = `package com.example;

import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;

class MemoryTest {
    static final List<Object> held = new ArrayList<>();

    static class Filler {}

    static final class Loader extends ClassLoader {
        Loader() {
            super(null);
        }

        Class<?> define(String name, byte[] code) {
            return defineClass(name, code, 0, code.length);
        }
    }

    @Test
    void runsOut() throws Exception {
        if ("MODE".equals("direct")) {
            held.add(java.nio.ByteBuffer.allocateDirect(8 << 20));
            return;
        }
        String name = Filler.class.getName();
        byte[] code;
        try (var in = MemoryTest.class.getResourceAsStream("MemoryTest$Filler.class")) {
            code = in.readAllBytes();
        }
        while (true) held.add(new Loader().define(name, code));
    }
}
`

// TestJavaTestMemoryAHeapDoesNotCure (JK-PW64Q): a test JVM on a heap the pack planned that runs
// out of Metaspace (which HotSpot marks as it marks the heap) or of direct buffer memory (thrown by
// Java code, unmarked) is not run again on a larger heap, which would not cure it: the step fails
// once, saying what ran out and which flag raises it.
func TestJavaTestMemoryAHeapDoesNotCure(t *testing.T) {
	parallelRows(t)
	for _, c := range []struct{ mode, flag, said string }{
		{"meta", "-XX:MaxMetaspaceSize=64m", "ran out of Metaspace (more heap does not cure it"},
		{"direct", "-XX:MaxDirectMemorySize=1m", "ran out of direct buffer memory (more heap does not cure it"},
	} {
		t.Run(c.mode, func(t *testing.T) {
			f := setupAlone(t)
			dir := fixture(t)
			write(t, filepath.Join(dir, "jk.toml"), fixtureToml+"\n[java.test]\njvm-args = [\""+c.flag+"\"]\n")
			write(t, filepath.Join(dir, "src/test/java/com/example/MemoryTest.java"), strings.ReplaceAll(memoryTest, "MODE", c.mode))
			b := newBuilder(t, f, dir, smallBudget(&memoryBook{}))
			b.verb = "test"
			b.request = &protocol.BuildRequest{}
			did, _ := b.build()
			ds := b.diagnostics()
			if did["test"] != "failed" {
				t.Fatalf("a suite that runs out of %s: %v, want test failed; diagnostics %v", c.mode, did, ds)
			}
			if said(ds, c.said) == 0 {
				for _, o := range b.output() {
					t.Logf("%s %s: %s", o.Step, o.Stream, o.Line)
				}
				t.Errorf("the run did not say %q: %v", c.said, ds)
			}
			if n := said(ds, "ran out of heap"); n != 0 {
				t.Errorf("a %s exhaustion climbed the heap ladder %d times: %v", c.mode, n, ds)
			}
		})
	}
}
