package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// The tests of a suite that reads one variable of the caller's by name and a data file by path.
const replayReadsTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotEquals;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

class ReplayReadsTest {
    @Test
    void readsTheDataFile() throws Exception {
        assertEquals("ada", Files.readString(Path.of("src/test/data/name.txt")).strip());
    }

    @Test
    void readsOneVariable() {
        assertNotEquals("boom", System.getenv("E2E_READ"));
    }
}
`

// The tests of a suite that lists the environment's names, as Spring and Quarkus bind their
// configuration, and reads one value through the map.
const replayListingTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertNotEquals;

import java.util.Map;
import org.junit.jupiter.api.Test;

class ReplayListingTest {
    @Test
    void bindsWhatItFinds() {
        Map<String, String> env = System.getenv();
        int found = 0;
        for (String name : env.keySet()) if (name.startsWith("E2E_")) found++;
        assertNotEquals(0, found);
        assertNotEquals("boom", env.get("E2E_LISTED"));
    }
}
`

// TestJavaFirstTestAfterBuildReplays: jk build runs the unit tests, and the jk test after it, on an
// unchanged tree and the same environment, replays that result instead of running the suite again,
// though the build's run was the first to find what the suite reads (the variable and the data
// file). From there the result follows what was read and nothing else: a variable the suite never
// read replays, one it read re-runs when its value moves or when it goes from set to absent, the
// data file's edit re-runs, and the first environment back replays the first result.
func TestJavaFirstTestAfterBuildReplays(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	write(t, filepath.Join(dir, "src/test/java/com/example/ReplayReadsTest.java"), replayReadsTest)
	data := filepath.Join(dir, "src/test/data/name.txt")
	if err := os.MkdirAll(filepath.Dir(data), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, data, "ada\n")
	jk := filepath.Join(bin, exe("jk"))
	steps := []struct {
		what string
		verb string
		env  []string
		want string
	}{
		{"build", "build", []string{"E2E_READ=calm", "E2E_UNREAD=1"}, "succeeded"},
		{"the first test after the build", "test", []string{"E2E_READ=calm", "E2E_UNREAD=1"}, "cached"},
		{"the second test", "test", []string{"E2E_READ=calm", "E2E_UNREAD=1"}, "cached"},
		{"a variable the suite never read moved", "test", []string{"E2E_READ=calm", "E2E_UNREAD=2"}, "cached"},
		{"a variable the suite never read newly set", "test", []string{"E2E_READ=calm", "E2E_UNREAD=2", "E2E_NEW=x"}, "cached"},
		{"the variable it read moved", "test", []string{"E2E_READ=other", "E2E_UNREAD=2"}, "succeeded"},
		{"unchanged again", "test", []string{"E2E_READ=other", "E2E_UNREAD=2"}, "cached"},
		{"the variable it read unset", "test", []string{"E2E_UNREAD=2"}, "succeeded"},
		{"unset again", "test", []string{"E2E_UNREAD=2"}, "cached"},
		{"the first environment back", "test", []string{"E2E_READ=calm", "E2E_UNREAD=3"}, "cached"},
		{"a value that fails", "test", []string{"E2E_READ=boom", "E2E_UNREAD=3"}, "failed"},
	}
	for i, s := range steps {
		r := e.run(dir, s.env, jk, "-O", "jsonl", s.verb)
		if i == 0 && r.code == protocol.ExitResolve && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("the fixture's packages are not in the local stores (set JK_E2E_NETWORK=1):\n%s", r)
		}
		if got := stepStatuses(t, r.stdout)[". app:java:test"]; got != s.want {
			t.Errorf("run %d, %s (%s, %v): java:test %q, want %s\n%s", i+1, s.what, s.verb, s.env, got, s.want, notCachedLines(r.stdout+r.stderr))
		}
	}
	write(t, data, "bob\n")
	r := e.run(dir, []string{"E2E_READ=calm", "E2E_UNREAD=3"}, jk, "-O", "jsonl", "test")
	if got := stepStatuses(t, r.stdout)[". app:java:test"]; got != "failed" {
		t.Errorf("the data file edited: java:test %q, want failed", got)
	}
	write(t, data, "ada\n")
	r = e.run(dir, []string{"E2E_READ=calm", "E2E_UNREAD=3"}, jk, "-O", "jsonl", "test")
	if got := stepStatuses(t, r.stdout)[". app:java:test"]; got != "cached" {
		t.Errorf("the data file restored: java:test %q, want cached\n%s", got, notCachedLines(r.stdout+r.stderr))
	}
}

// TestJavaListingSuiteReplaysAfterBuild: a suite that lists the environment's names is keyed on
// the names (and the values it read), and that holds from its first run: the jk test after jk build
// replays, a variable newly set re-runs it, a value it never read moving replays.
func TestJavaListingSuiteReplaysAfterBuild(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	write(t, filepath.Join(dir, "src/test/java/com/example/ReplayListingTest.java"), replayListingTest)
	jk := filepath.Join(bin, exe("jk"))
	steps := []struct {
		what string
		verb string
		env  []string
		want string
	}{
		{"build", "build", []string{"E2E_LISTED=calm", "E2E_OTHER=1"}, "succeeded"},
		{"the first test after the build", "test", []string{"E2E_LISTED=calm", "E2E_OTHER=1"}, "cached"},
		{"a value it never read moved", "test", []string{"E2E_LISTED=calm", "E2E_OTHER=2"}, "cached"},
		{"a variable newly set (the names moved)", "test", []string{"E2E_LISTED=calm", "E2E_OTHER=2", "E2E_MORE=x"}, "succeeded"},
		{"the value it read moved", "test", []string{"E2E_LISTED=boom", "E2E_OTHER=2", "E2E_MORE=x"}, "failed"},
		{"the first environment back", "test", []string{"E2E_LISTED=calm", "E2E_OTHER=7"}, "cached"},
	}
	for i, s := range steps {
		r := e.run(dir, s.env, jk, "-O", "jsonl", s.verb)
		if i == 0 && r.code == protocol.ExitResolve && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("the fixture's packages are not in the local stores (set JK_E2E_NETWORK=1):\n%s", r)
		}
		if got := stepStatuses(t, r.stdout)[". app:java:test"]; got != s.want {
			t.Errorf("run %d, %s (%s, %v): java:test %q, want %s\n%s", i+1, s.what, s.verb, s.env, got, s.want, notCachedLines(r.stdout+r.stderr))
		}
	}
}

// notCachedLines are a run's lines that say why a result was not cached.
func notCachedLines(out string) string {
	var keep []string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "not cached") || strings.Contains(l, "not-cached") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

// The tests of a suite that enumerates the whole environment, every name and every value, as
// IntelliJ's headless IDE reads it at start.
const replayEnumeratingTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertNotEquals;

import java.util.Map;
import org.junit.jupiter.api.Test;

class ReplayEnumeratingTest {
    @Test
    void readsEveryVariable() {
        StringBuilder all = new StringBuilder();
        for (Map.Entry<String, String> e : System.getenv().entrySet()) all.append(e.getKey()).append(e.getValue());
        assertNotEquals(0, all.length());
    }
}
`

// TestJavaEnumeratingSuiteKeysEveryVariable: a suite that reads every variable's name and value is
// cached (JK-8BWDB): it replays while the environment is unchanged and runs again when any
// variable is set, unset or changes value (the names that move between two terminals of one user
// aside), and the first environment back replays the first result.
func TestJavaEnumeratingSuiteKeysEveryVariable(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	write(t, filepath.Join(dir, "src/test/java/com/example/ReplayEnumeratingTest.java"), replayEnumeratingTest)
	jk := filepath.Join(bin, exe("jk"))
	steps := []struct {
		what string
		verb string
		env  []string
		want string
	}{
		{"build", "build", []string{"E2E_A=1", "E2E_B=1"}, "succeeded"},
		{"the first test after the build", "test", []string{"E2E_A=1", "E2E_B=1"}, "cached"},
		{"unchanged", "test", []string{"E2E_A=1", "E2E_B=1"}, "cached"},
		{"a value moved", "test", []string{"E2E_A=1", "E2E_B=2"}, "succeeded"},
		{"unchanged again", "test", []string{"E2E_A=1", "E2E_B=2"}, "cached"},
		{"a variable newly set", "test", []string{"E2E_A=1", "E2E_B=2", "E2E_C=x"}, "succeeded"},
		{"a variable unset", "test", []string{"E2E_A=1", "E2E_C=x"}, "succeeded"},
		{"the first environment back", "test", []string{"E2E_A=1", "E2E_B=1"}, "cached"},
	}
	for i, s := range steps {
		r := e.run(dir, s.env, jk, "-O", "jsonl", s.verb)
		if i == 0 && r.code == protocol.ExitResolve && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("the fixture's packages are not in the local stores (set JK_E2E_NETWORK=1):\n%s", r)
		}
		if got := stepStatuses(t, r.stdout)[". app:java:test"]; got != s.want {
			t.Errorf("run %d, %s (%s, %v): java:test %q, want %s\n%s", i+1, s.what, s.verb, s.env, got, s.want, notCachedLines(r.stdout+r.stderr))
		}
	}
}

// replayProgramTest is a suite that starts prog (an absolute path) and sh (a bare name, found on the
// PATH), as IntelliJ's IDE starts /sbin/ldconfig.
func replayProgramTest(prog string) string {
	return `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class ReplayProgramTest {
    @Test
    void startsAProgramByItsPath() throws Exception {
        assertEquals(0, new ProcessBuilder("` + prog + `").inheritIO().start().waitFor());
    }

    @Test
    void startsAProgramByName() throws Exception {
        assertEquals(0, new ProcessBuilder("sh", "-c", "exit 0").inheritIO().start().waitFor());
    }
}
`
}

// TestJavaProgramStartingSuiteKeysTheProgram: a suite whose tests start programs is cached
// (JK-8BWDB), keyed on each program's file (by content; a bare name by the PATH search that found
// it) and on the whole environment the program saw: it replays while those hold, and runs again
// when the program's file changes or any variable moves.
func TestJavaProgramStartingSuiteKeysTheProgram(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the programs are shell scripts")
	}
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	prog := filepath.Join(t.TempDir(), "tool")
	if err := os.WriteFile(prog, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "src/test/java/com/example/ReplayProgramTest.java"), replayProgramTest(prog))
	jk := filepath.Join(bin, exe("jk"))
	env := []string{"E2E_A=1"}
	check := func(i int, what, verb string, env []string, want string) result {
		t.Helper()
		r := e.run(dir, env, jk, "-O", "jsonl", verb)
		if i == 0 && r.code == protocol.ExitResolve && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("the fixture's packages are not in the local stores (set JK_E2E_NETWORK=1):\n%s", r)
		}
		if got := stepStatuses(t, r.stdout)[". app:java:test"]; got != want {
			t.Errorf("run %d, %s (%s, %v): java:test %q, want %s\n%s", i+1, what, verb, env, got, want, notCachedLines(r.stdout+r.stderr))
		}
		return r
	}
	check(0, "build", "build", env, "succeeded")
	if r := check(1, "the first test after the build", "test", env, "cached"); strings.Contains(r.stdout, "test-not-cached") {
		t.Errorf("a suite whose programs jk can identify said it is not cached:\n%s", notCachedLines(r.stdout))
	}
	check(2, "unchanged", "test", env, "cached")
	check(3, "a variable the program could see newly set", "test", []string{"E2E_A=1", "E2E_B=1"}, "succeeded")
	check(4, "unchanged again", "test", []string{"E2E_A=1", "E2E_B=1"}, "cached")
	if err := os.WriteFile(prog, []byte("#!/bin/sh\n# another program\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	check(5, "the program's file changed", "test", []string{"E2E_A=1", "E2E_B=1"}, "succeeded")
	check(6, "unchanged after the change", "test", []string{"E2E_A=1", "E2E_B=1"}, "cached")
}

// TestJavaUnknowableProgramStaysUncached: a suite that starts a program by a path relative to the
// directory it ran in, which jk cannot tell apart from another of that name, is not cached, and the
// run says why once.
func TestJavaUnknowableProgramStaysUncached(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the program is a shell script")
	}
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin/tool"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "src/test/java/com/example/ReplayProgramTest.java"), replayProgramTest("bin/tool"))
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if got := stepStatuses(t, r.stdout)[". app:java:test"]; r.code != 0 || got != "succeeded" {
		t.Fatalf("jk build: java:test %q\n%s", got, r)
	}
	for i := 0; i < 2; i++ {
		r = e.jk(dir, "-O", "jsonl", "test")
		if got := stepStatuses(t, r.stdout)[". app:java:test"]; r.code != 0 || got != "succeeded" {
			t.Errorf("jk test %d: java:test %q, want run again\n%s", i+1, got, notCachedLines(r.stdout+r.stderr))
		}
		if n := strings.Count(r.stdout, "which jk cannot identify"); n != 1 {
			t.Errorf("jk test %d: want the run to say once why it is not cached, said %d times\n%s", i+1, n, notCachedLines(r.stdout+r.stderr))
		}
	}
}
