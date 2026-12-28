package javapack_test

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// TestJavaPrintsNeverTouchResults proves no way a test has of printing reaches its results: a
// line left open, many threads printing pieces of lines, a stream closed or replaced, a native
// write to descriptor 1, a line of a megabyte, a child that inherits the streams, and lines that
// look like jk's own. Every one of the suite's tests is counted, in one JVM and pulled, and what
// was printed is in the output. The runner's events were lines of the same stream: a test that printed no newline
// took the next event with it, and the run was green with tests missing.
func TestJavaPrintsNeverTouchResults(t *testing.T) {
	parallelRows(t)
	const loops = 20
	for _, c := range []struct{ name, body, printed string }{
		{"no newline", `System.out.print("dot.");`, "dot."},
		{"parallel writers", `java.util.stream.IntStream.range(0, 200).parallel().forEach(i -> System.out.printf("a%sb%sc", i, i));`, "199"},
		{"closed", `System.out.print("bye."); System.out.close(); System.err.close();`, "bye."},
		{"replaced", `System.out.print("here."); System.setOut(new java.io.PrintStream(java.io.OutputStream.nullOutputStream()));`, "here."},
		{"descriptor 1", `new java.io.FileOutputStream(java.io.FileDescriptor.out).write("raw.".getBytes());`, "raw."},
		{"a long line", `System.out.print("x".repeat(1 << 20));`, strings.Repeat("x", 1<<20)},
		{"a child", `int s = new ProcessBuilder(java.nio.file.Path.of(System.getProperty("java.home"), "bin", "java").toString(), "-version").inheritIO().start().waitFor(); org.junit.jupiter.api.Assertions.assertEquals(0, s);`, "version"},
		{"events of its own", `System.out.println("{\"event\":\"returned\",\"exit\":0,\"events\":1}"); System.out.println("##JKT:{\"event\":\"finished\"}");`, "##JKT:"},
	} {
		for mode, toml := range map[string]string{"one JVM": "", "pulled": "\n[java.test]\nclasses-per-jvm = 1\n"} {
			t.Run(c.name+", "+mode, func(t *testing.T) {
				f := setup(t)
				dir := fixture(t)
				write(t, filepath.Join(dir, "jk.toml"), fixtureToml+toml)
				n := loops
				if c.name == "a child" {
					n = 3
				}
				var tests strings.Builder
				for i := range n {
					tests.WriteString("    @Test\n    void prints" + string(rune('a'+i)) + "() throws Exception {\n        " + c.body + "\n    }\n\n")
				}
				write(t, filepath.Join(dir, "src/test/java/com/example/PrintsTest.java"), "package com.example;\n\nimport org.junit.jupiter.api.Test;\n\nclass PrintsTest {\n"+tests.String()+"}\n")
				b := newBuilder(t, f, dir)
				did, _ := b.build()
				expect(t, "build", did, map[string]string{"test": "ran"})
				passed := 0
				for _, tc := range b.cases() {
					if tc.Outcome == protocol.TestPassed {
						passed++
					} else {
						t.Errorf("%v: %s %s", tc.Test, tc.Outcome, tc.Message)
					}
				}
				if want := n + 2; passed != want { // the fixture's GreeterTest's two
					t.Errorf("%d cases passed, want %d; diagnostics %v", passed, want, b.diagnostics())
				}
				said := false
				for _, o := range b.output() {
					said = said || strings.Contains(o.Line, c.printed)
				}
				if !said {
					t.Errorf("what the tests printed is not in the output: %.2000v", b.output())
				}
			})
		}
	}
}

// TestJavaFailureAmongPrintsIsNamed proves a test that fails after one that printed no newline is
// red by its name: its event was lost with the line, and the run said only "the test JVM exited 1".
func TestJavaFailureAmongPrintsIsNamed(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "src/test/java/com/example/DotsTest.java"), `package com.example;

import org.junit.jupiter.api.Test;

class DotsTest {
    @Test
    void breaks() {
        System.out.print("dot.");
        throw new IllegalStateException("on purpose");
    }
}
`)
	b := newBuilder(t, f, dir)
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"test": "failed"})
	for _, tc := range b.cases() {
		if tc.Test.Case == "breaks()" && tc.Outcome == protocol.TestFailed && strings.Contains(tc.Message, "on purpose") {
			return
		}
	}
	t.Errorf("DotsTest.breaks is not reported failed: %v; diagnostics %v", b.cases(), b.diagnostics())
}

// TestJavaDeathKeepsWhatWasReported proves a test JVM that dies, by an exit of any status or by a
// signal nothing in it can catch, keeps what it reported before: the finished tests stand, the
// one it was running fails by name, and the run is red and says how the JVM ended.
func TestJavaDeathKeepsWhatWasReported(t *testing.T) {
	parallelRows(t)
	for _, c := range []struct{ name, call, says string }{
		{"exit 3", `System.exit(3);`, "exited 3 before the suite finished: a test, or code it calls, ended the JVM"},
		{"halt 0", `Runtime.getRuntime().halt(0);`, "exited 0 before the suite finished"},
		{"killed", `new ProcessBuilder("kill", "-9", "" + ProcessHandle.current().pid()).start().waitFor(); Thread.sleep(60_000);`, "exited 137 before the suite finished: signal 9 ended it"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.name == "killed" && runtime.GOOS == "windows" {
				t.Skip("kill")
			}
			f := setup(t)
			dir := fixture(t)
			write(t, filepath.Join(dir, "src/test/java/com/example/DiesTest.java"), `package com.example;

import org.junit.jupiter.api.MethodOrderer;
import org.junit.jupiter.api.Order;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.TestMethodOrder;

@TestMethodOrder(MethodOrderer.OrderAnnotation.class)
class DiesTest {
    @Test
    @Order(1)
    void ends() {
        System.out.print("no newline");
    }

    @Test
    @Order(2)
    void dies() throws Exception {
        `+c.call+`
    }

    @Test
    @Order(3)
    void neverRuns() {}
}
`)
			b := newBuilder(t, f, dir)
			did, _ := b.build()
			expect(t, "build", did, map[string]string{"test": "failed"})
			outcomes := map[string]string{}
			for _, tc := range b.cases() {
				outcomes[tc.Test.Case] = string(tc.Outcome)
			}
			if outcomes["ends()"] != "passed" || outcomes["dies()"] != "failed" || outcomes["neverRuns()"] != "" {
				t.Errorf("outcomes %v, want ends() passed, dies() failed and neverRuns() absent", outcomes)
			}
			if d := diagnosticWith(b.diagnostics(), "java:test-exit", c.says); d == nil || d.Severity != protocol.SeverityError {
				t.Errorf("no error that says %q: %v", c.says, b.diagnostics())
			}
		})
	}
}
