package e2e

import (
	"os"
	"path/filepath"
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
