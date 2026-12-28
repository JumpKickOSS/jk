package javapack_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// TestJavaExitZeroInATestIsRed proves a suite whose JVM something ends with status 0 (System.exit,
// Runtime.halt) before the runner returned is a failed run that names the test and says what to
// do, in one JVM as in several: in one it was green and cached, the tests after it never run.
func TestJavaExitZeroInATestIsRed(t *testing.T) {
	parallelRows(t)
	for _, c := range []struct{ name, call, toml string }{
		{"System.exit, one JVM", "System.exit(0)", ""},
		{"Runtime.halt, one JVM", "Runtime.getRuntime().halt(0)", ""},
		{"System.exit, pulled", "System.exit(0)", "\n[java.test]\nclasses-per-jvm = 1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			dir := fixture(t)
			write(t, filepath.Join(dir, "jk.toml"), fixtureToml+c.toml)
			write(t, filepath.Join(dir, "src/test/java/com/example/ExitTest.java"), `package com.example;

import org.junit.jupiter.api.Test;

class ExitTest {
    @Test
    void callsAMain() {
        `+c.call+`;
    }
}
`)
			b := newBuilder(t, f, dir)
			did, _ := b.build()
			expect(t, "build", did, map[string]string{"test": "failed"})
			var failed []string
			for _, tc := range b.cases() {
				if tc.Outcome == "failed" {
					failed = append(failed, strings.Join(tc.Test.Container, "/")+": "+tc.Message)
				}
			}
			if len(failed) != 1 || !strings.Contains(failed[0], "ExitTest") || !strings.Contains(failed[0], "exited 0 before") {
				t.Errorf("failed cases %q, want ExitTest's alone, exited 0", failed)
			}
			if c.toml != "" {
				return
			}
			d := diagnosticWith(b.diagnostics(), "java:test-exit", "System.exit or Runtime.halt")
			if d == nil || d.Severity != protocol.SeverityError {
				t.Errorf("no error that says what ended the JVM: %v", b.diagnostics())
			}
		})
	}
}

// TestJavaClassesWithTestsNoEngineRunsAreRed proves a suite whose classes declare tests no engine
// on the path finds is red, with the reason, in one JVM or listed for several: it was green with
// no case and nothing said. A test root of helpers alone, and one whose every test
// another suite's tag claims, stay green.
func TestJavaClassesWithTestsNoEngineRunsAreRed(t *testing.T) {
	parallelRows(t)
	const declares = `package com.example;

import org.junit.platform.commons.annotation.Testable;

class OrphanTest {
    @Testable
    void nobodyRunsThis() {}
}
`
	const helper = "package com.example;\n\nclass Helper {}\n"
	const tagged = `package com.example;

import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;

class SlowTest {
    @Test
    @Tag("slow")
    void slow() {}
}
`
	const pulled = "\n[java.test]\nclasses-per-jvm = 1\n"
	for _, c := range []struct {
		name, toml, body, did string
		severity              protocol.Severity
		code                  string
	}{
		{"declared, one JVM", "", declares, "failed", protocol.SeverityError, "java:no-tests-discovered"},
		{"declared, pulled", pulled, declares, "failed", protocol.SeverityError, "java:no-tests-discovered"},
		{"helpers alone, one JVM", "", helper, "ran", protocol.SeverityInfo, "java:no-test-classes"},
		{"helpers alone, pulled", pulled, helper, "ran", protocol.SeverityInfo, "java:no-test-classes"},
		{"every test another suite's", "\n[test.suites.slow]\ntags = [\"slow\"]\n", tagged, "ran", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			dir := fixture(t)
			write(t, filepath.Join(dir, "jk.toml"), fixtureToml+c.toml)
			if err := os.RemoveAll(filepath.Join(dir, "src/test")); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(dir, "src/test/java/com/example/Only.java"), c.body)
			b := newBuilder(t, f, dir)
			did, _ := b.build()
			expect(t, "build", did, map[string]string{"test": c.did})
			if n := len(b.cases()); n != 0 {
				t.Errorf("%d cases: the row proves nothing", n)
			}
			if c.code != "" {
				said := ""
				if c.did == "failed" {
					said = "com.example.OrphanTest: add the engine of the framework to [java.test-dependencies]"
				}
				if d := diagnosticWith(b.diagnostics(), c.code, said); d == nil || d.Severity != c.severity {
					t.Errorf("no %s %s: %v", c.severity, c.code, b.diagnostics())
				}
			}
			for _, d := range b.diagnostics() {
				if c.did == "ran" && d.Severity != protocol.SeverityInfo {
					t.Errorf("a green run says %s %s: %s", d.Severity, d.Code, d.Message)
				}
			}
		})
	}
}

// TestJavaOutputHeldOpenIsNotCached proves a run whose output was given up, a process a test
// started still holding the pipe, stands by its results and is not cached.
func TestJavaOutputHeldOpenIsNotCached(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sleep")
	}
	f := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "src/test/java/com/example/LeavesTest.java"), `package com.example;

import org.junit.jupiter.api.Test;

class LeavesTest {
    @Test
    void leavesAProcess() throws Exception {
        new ProcessBuilder("sleep", "40").inheritIO().start();
    }
}
`)
	b := newBuilder(t, f, dir)
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"test": "ran"})
	if n := len(b.cases()); n != 3 {
		t.Errorf("%d cases, want 3", n)
	}
	if diagnosticWith(b.diagnostics(), "java:test-not-cached", "held its output open") == nil {
		t.Errorf("nothing says the run is not cached: %v", b.diagnostics())
	}
}
