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
// -XX:MaxDirectMemorySize). With HOLD held it first starts a thread of its own, not a daemon, that
// never ends.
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
        if ("HOLD".equals("held")) {
            Thread holder = new Thread(() -> {
                while (true) {
                    try {
                        Thread.sleep(60_000);
                    } catch (InterruptedException e) {
                        return;
                    }
                }
            });
            holder.start();
        }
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
//
// A JVM out of Metaspace exits however it is held (JK-8BHA7): its runner's report of the error
// needs a class it can no longer define, so the runner's thread dies of a BootstrapMethodError
// instead of exiting the JVM, and a thread of the test's (the held row), or the tests' own, held
// it until the idle watch took it for hung; in CI one hung until the build's limit cancelled the
// step. Every row has a 60 s window, so a JVM held open is taken for hung (its threads dumped in
// the output this test logs) well before that limit.
func TestJavaTestMemoryAHeapDoesNotCure(t *testing.T) {
	parallelRows(t)
	for _, c := range []struct{ name, mode, hold, flag, said string }{
		{"meta", "meta", "", "-XX:MaxMetaspaceSize=64m", "ran out of Metaspace (more heap does not cure it"},
		{"meta held", "meta", "held", "-XX:MaxMetaspaceSize=64m", "ran out of Metaspace (more heap does not cure it"},
		{"direct", "direct", "", "-XX:MaxDirectMemorySize=1m", "ran out of direct buffer memory (more heap does not cure it"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setupAlone(t)
			dir := fixture(t)
			write(t, filepath.Join(dir, "jk.toml"), fixtureToml+"\n[test]\nidle-timeout = \"60s\"\n\n[java.test]\njvm-args = [\""+c.flag+"\"]\n")
			src := strings.NewReplacer("MODE", c.mode, "HOLD", c.hold).Replace(memoryTest)
			write(t, filepath.Join(dir, "src/test/java/com/example/MemoryTest.java"), src)
			b := newBuilder(t, f, dir, smallBudget(&memoryBook{}))
			b.verb = "test"
			b.request = &protocol.BuildRequest{}
			did, _ := b.build()
			ds := b.diagnostics()
			if did["test"] != "failed" || said(ds, c.said) == 0 || said(ds, "taken for hung") != 0 {
				for _, o := range b.output() {
					t.Logf("%s %s: %s", o.Step, o.Stream, o.Line)
				}
			}
			if did["test"] != "failed" {
				t.Fatalf("a suite that runs out of %s: %v, want test failed; diagnostics %v", c.mode, did, ds)
			}
			if said(ds, c.said) == 0 {
				t.Errorf("the run did not say %q: %v", c.said, ds)
			}
			if n := said(ds, "taken for hung"); n != 0 {
				t.Errorf("a JVM out of %s did not exit; taken for hung: %v", c.mode, ds)
			}
			if n := said(ds, "ran out of heap"); n != 0 {
				t.Errorf("a %s exhaustion climbed the heap ladder %d times: %v", c.mode, n, ds)
			}
		})
	}
}
