package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// newestProject is the javaapp fixture with the given test classes (name to test-method body)
// in place of its own: its env and directory.
func newestProject(t *testing.T, classes map[string]string) (*env, string) {
	t.Helper()
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	if err := os.Remove(filepath.Join(dir, "src/test/java/com/example/GreeterTest.java")); err != nil {
		t.Fatal(err)
	}
	for name, body := range classes {
		write(t, filepath.Join(dir, "src/test/java/com/example/"+name+".java"), `package com.example;

import static org.junit.jupiter.api.Assertions.*;

import java.io.*;
import java.nio.file.*;
import org.junit.jupiter.api.Test;

class `+name+` {
    @Test
    void check() throws Exception {
        `+body+`
    }
}
`)
	}
	return e, dir
}

// newestStep is one jk run of a sequence: what it is, the jk arguments, variables over the env's,
// what to do first, and the exit status and whether the test step replayed, as jk test --rerun
// would have it.
type newestStep struct {
	what   string
	args   []string
	env    []string
	before func()
	code   int
	cached bool
}

// runNewest runs steps in dir, failing at the first that differs from what it wants.
func runNewest(t *testing.T, e *env, dir string, steps []newestStep) {
	t.Helper()
	jk := filepath.Join(bin, exe("jk"))
	for i, s := range steps {
		if s.before != nil {
			s.before()
		}
		r := e.run(dir, s.env, jk, append([]string{"-O", "jsonl"}, s.args...)...)
		if cached := testCached.MatchString(r.stdout); r.code != s.code || cached != s.cached {
			t.Fatalf("step %d, %s (jk %v %v): exit %d cached %v, want exit %d cached %v\n%s",
				i+1, s.what, s.args, s.env, r.code, cached, s.code, s.cached, tail(r.stdout, 20))
		}
	}
}

// flagFile is a file outside the workspace a test fails on while it is there (looked for, never
// read: its absence is not keyed, as the docs say), and the way to set and clear it.
func flagFile(t *testing.T) (path string, set func(on bool)) {
	path = filepath.Join(t.TempDir(), "flag")
	return path, func(on bool) {
		if on {
			writeAll(t, path, "x")
		} else if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

// TestJavaNewestRunAnswers: a test step is answered by its newest run alone. Each sequence is one
// a plain jk test answered from an older green where jk test --rerun failed.
func TestJavaNewestRunAnswers(t *testing.T) {
	parallel(t, generalSlots)
	t.Run("a green under another environment", func(t *testing.T) {
		flag, set := flagFile(t)
		e, dir := newestProject(t, map[string]string{
			"ATest": `if ("good".equals(System.getenv("E2E_MODE"))) assertFalse(Files.exists(Path.of(` + q(flag) + `)), "flag");`,
		})
		good, other := []string{"E2E_MODE=good"}, []string{"E2E_MODE=other"}
		if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
			t.Fatalf("jk build -S: %s", r)
		}
		runNewest(t, e, dir, []newestStep{
			{what: "first", args: []string{"test"}, env: good, code: 0},
			{what: "unchanged", args: []string{"test"}, env: good, code: 0, cached: true},
			{what: "--rerun red", args: []string{"test", "--rerun"}, env: good, before: func() { set(true) }, code: 4},
			{what: "green under the other environment", args: []string{"test"}, env: other, code: 0},
			{what: "back under the first", args: []string{"test"}, env: good, code: 4},
			{what: "flag gone", args: []string{"test"}, env: good, before: func() { set(false) }, code: 0},
			{what: "unchanged again", args: []string{"test"}, env: good, code: 0, cached: true},
		})
	})
	t.Run("a red selection", func(t *testing.T) {
		flag, set := flagFile(t)
		e, dir := newestProject(t, map[string]string{
			"ATest": `assertFalse(Files.exists(Path.of(` + q(flag) + `)), "flag");`,
			"BTest": `assertTrue(true);`,
		})
		if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
			t.Fatalf("jk build -S: %s", r)
		}
		runNewest(t, e, dir, []newestStep{
			{what: "first", args: []string{"test"}, code: 0},
			{what: "unchanged", args: []string{"test"}, code: 0, cached: true},
			{what: "one class, red", args: []string{"test", "-S", "com.example.ATest"}, before: func() { set(true) }, code: 4},
			{what: "the whole suite after it", args: []string{"test"}, code: 4},
			{what: "flag gone", args: []string{"test"}, before: func() { set(false) }, code: 0},
			{what: "the other class alone, green", args: []string{"test", "-S", "com.example.BTest"}, code: 0},
			{what: "the whole suite after a green selection", args: []string{"test"}, code: 0, cached: true},
		})
	})
	t.Run("a red selection after an edit and its revert", func(t *testing.T) {
		// The suite last ran under the edited sources; the red selection runs under the
		// reverted ones, and holds those red.
		flag, set := flagFile(t)
		e, dir := newestProject(t, map[string]string{
			"ATest": `assertFalse(Files.exists(Path.of(` + q(flag) + `)), "flag");`,
			"BTest": `assertTrue(true);`,
		})
		b := filepath.Join(dir, "src/test/java/com/example/BTest.java")
		orig, err := os.ReadFile(b)
		if err != nil {
			t.Fatal(err)
		}
		if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
			t.Fatalf("jk build -S: %s", r)
		}
		runNewest(t, e, dir, []newestStep{
			{what: "first", args: []string{"test"}, code: 0},
			{what: "an edit", args: []string{"test"}, before: func() {
				write(t, b, strings.Replace(string(orig), "assertTrue(true);", "assertEquals(2, Integer.parseInt(\"2\"));", 1))
			}, code: 0},
			{what: "reverted, one class, red", args: []string{"test", "-S", "com.example.ATest"}, before: func() {
				write(t, b, string(orig))
				set(true)
			}, code: 4},
			{what: "the whole suite after it", args: []string{"test"}, code: 4},
		})
	})
	t.Run("a selection after the whole suite went red", func(t *testing.T) {
		flag, set := flagFile(t)
		e, dir := newestProject(t, map[string]string{
			"ATest": `assertFalse(Files.exists(Path.of(` + q(flag) + `)), "flag");`,
			"BTest": `assertTrue(true);`,
		})
		if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
			t.Fatalf("jk build -S: %s", r)
		}
		runNewest(t, e, dir, []newestStep{
			{what: "first", args: []string{"test"}, code: 0},
			{what: "one class", args: []string{"test", "-S", "com.example.ATest"}, code: 0},
			{what: "one class again", args: []string{"test", "-S", "com.example.ATest"}, code: 0, cached: true},
			{what: "the whole suite, red", args: []string{"test", "--rerun"}, before: func() { set(true) }, code: 4},
			{what: "the class after it", args: []string{"test", "-S", "com.example.ATest"}, code: 4},
			{what: "the other class after it, green", args: []string{"test", "-S", "com.example.BTest"}, code: 0},
			{what: "the other class again: the suite is still red", args: []string{"test", "-S", "com.example.BTest"}, code: 0},
			{what: "flag gone, the whole suite", args: []string{"test"}, before: func() { set(false) }, code: 0},
			{what: "the class after a green whole", args: []string{"test", "-S", "com.example.BTest"}, code: 0, cached: true},
		})
	})
	t.Run("two checkouts alternating", func(t *testing.T) {
		// What the suite read under the workspace (a directory's listing, a file) is the same in
		// both: each replays the other's run.
		e, dir := newestProject(t, map[string]string{
			"ATest": `try (var s = Files.list(Path.of("data"))) { assertEquals(1, s.count()); }
        assertEquals("one", Files.readString(Path.of("data/a.txt")).trim());`,
		})
		writeAll(t, filepath.Join(dir, "data/a.txt"), "one\n")
		if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
			t.Fatalf("jk build -S: %s", r)
		}
		runNewest(t, e, dir, []newestStep{{what: "first", args: []string{"test"}, code: 0}})
		dir2 := filepath.Join(t.TempDir(), "co2")
		copyTree(t, dir, dir2)
		if err := os.RemoveAll(filepath.Join(dir2, "target")); err != nil {
			t.Fatal(err)
		}
		if r := e.jk(dir2, "build", "-S"); r.code != 0 {
			t.Fatalf("jk build -S in the second checkout: %s", r)
		}
		for i := range 2 {
			runNewest(t, e, dir2, []newestStep{{what: fmt.Sprintf("the second checkout, %d", i+1), args: []string{"test"}, code: 0, cached: true}})
			runNewest(t, e, dir, []newestStep{{what: fmt.Sprintf("the first checkout, %d", i+1), args: []string{"test"}, code: 0, cached: true}})
		}
		// Each values the reads in its own tree: an edit in the second runs it there, and the
		// first, whose inputs' newest run that was, runs again.
		write(t, filepath.Join(dir2, "data/a.txt"), "two\n")
		runNewest(t, e, dir2, []newestStep{{what: "the second checkout's data edited", args: []string{"test"}, code: 4}})
		runNewest(t, e, dir, []newestStep{{what: "the first checkout after it", args: []string{"test"}, code: 0}})
	})
	t.Run("the output directory and the daemon gone", func(t *testing.T) {
		flag, set := flagFile(t)
		e, dir := newestProject(t, map[string]string{
			"ATest": `assertFalse(Files.exists(Path.of(` + q(flag) + `)), "flag");`,
		})
		if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
			t.Fatalf("jk build -S: %s", r)
		}
		runNewest(t, e, dir, []newestStep{
			{what: "first", args: []string{"test"}, code: 0},
			{what: "--rerun red", args: []string{"test", "--rerun"}, before: func() { set(true) }, code: 4},
			{what: "after the daemon and target/ went", args: []string{"test"}, before: func() {
				e.jk(dir, "daemon", "stop")
				if err := os.RemoveAll(filepath.Join(dir, "target")); err != nil {
					t.Fatal(err)
				}
			}, code: 4},
		})
	})
	t.Run("a second checkout", func(t *testing.T) {
		flag, set := flagFile(t)
		e, dir := newestProject(t, map[string]string{
			"ATest": `assertFalse(Files.exists(Path.of(` + q(flag) + `)), "flag");`,
		})
		if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
			t.Fatalf("jk build -S: %s", r)
		}
		if r := e.jk(dir, "test"); r.code != 0 {
			t.Fatalf("jk test: %s", r)
		}
		dir2 := filepath.Join(t.TempDir(), "co2")
		copyTree(t, dir, dir2)
		if err := os.RemoveAll(filepath.Join(dir2, "target")); err != nil {
			t.Fatal(err)
		}
		if r := e.jk(dir2, "build", "-S"); r.code != 0 {
			t.Fatalf("jk build -S in the second checkout: %s", r)
		}
		runNewest(t, e, dir2, []newestStep{
			{what: "the second checkout, the first's green", args: []string{"test"}, code: 0, cached: true},
		})
		runNewest(t, e, dir, []newestStep{
			{what: "--rerun red in the first", args: []string{"test", "--rerun"}, before: func() { set(true) }, code: 4},
		})
		runNewest(t, e, dir2, []newestStep{
			{what: "the second checkout after it", args: []string{"test"}, code: 4},
		})
	})
	t.Run("a file under the output directory read and written", func(t *testing.T) {
		// A database file: the first run makes it (written first: its own output), later ones read
		// it and write it back. The third run would see three rows.
		e, dir := newestProject(t, map[string]string{
			"ATest": `Path p = Path.of("target/db/count.txt");
        int n = 1;
        if (Files.exists(p)) n = Integer.parseInt(Files.readString(p).trim()) + 1;
        else Files.createDirectories(p.getParent());
        Files.writeString(p, "" + n);
        assertTrue(n < 3, "rows " + n);`,
		})
		if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
			t.Fatalf("jk build -S: %s", r)
		}
		runNewest(t, e, dir, []newestStep{
			{what: "first: the file made", args: []string{"test"}, code: 0},
			{what: "--rerun: read and written", args: []string{"test", "--rerun"}, code: 0},
			{what: "plain: the newest run was not kept", args: []string{"test"}, code: 4},
		})
	})
}

// TestJavaOutputCopySettles: a test that copies a fixture under target/ (the JDK's native copy
// records no write) and reads it is kept by its second run and replays on the third, and says
// nothing without -v; an edit of the fixture runs it again.
func TestJavaOutputCopySettles(t *testing.T) {
	parallel(t, generalSlots)
	e, dir := newestProject(t, map[string]string{
		"ATest": `Path d = Path.of("target/fx-copy");
        Files.createDirectories(d);
        Files.copy(Path.of("src/test/resources/fx.txt"), d.resolve("fx.txt"), StandardCopyOption.REPLACE_EXISTING);
        assertEquals("one", Files.readString(d.resolve("fx.txt")).trim());`,
	})
	writeAll(t, filepath.Join(dir, "src/test/resources/fx.txt"), "one\n")
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	// The first run cannot tell its copy from a file that was there: not kept, said under -v
	// only; the second took the copy's content before it ran and finds it unchanged.
	for i, want := range []bool{false, false, true} {
		r := e.jk(dir, "-O", "jsonl", "test")
		if r.code != 0 || testCached.MatchString(r.stdout) != want {
			t.Fatalf("run %d: exit %d cached %v, want cached %v\n%s", i+1, r.code, testCached.MatchString(r.stdout), want, tail(r.stdout, 20))
		}
		if strings.Contains(r.stdout, `"severity":"warning"`) {
			t.Errorf("run %d warns:\n%s", i+1, tail(r.stdout, 20))
		}
	}
	if r := e.jk(dir, "test"); r.code != 0 || strings.Contains(r.stdout+r.stderr, "not cached") || strings.Contains(r.stdout+r.stderr, "ran again") {
		t.Errorf("a plain run says more than a pass:\n%s", r)
	}
	write(t, filepath.Join(dir, "src/test/resources/fx.txt"), "two\n")
	if r := e.jk(dir, "-O", "jsonl", "test"); r.code != 4 {
		t.Errorf("the fixture edited: exit %d, want 4\n%s", r.code, tail(r.stdout, 20))
	}
}

// TestJavaTestSaysWhyItRan: a test that makes a uniquely named file in the member each run runs
// every time and says which name appeared, to a person under -v, in the records, the results file
// and an agent's verdict; a directory in the member it cannot list keeps the result out and says
// so.
func TestJavaTestSaysWhyItRan(t *testing.T) {
	parallel(t, generalSlots)
	e, dir := newestProject(t, map[string]string{
		"ATest": `Files.writeString(Path.of("out-" + System.nanoTime() + ".txt"), "x");`,
	})
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	if r := e.jk(dir, "test"); r.code != 0 {
		t.Fatalf("first jk test: %s", r)
	}
	const said = "1 name appeared in the member: out-"
	r := e.jk(dir, "-O", "jsonl", "test")
	if testCached.MatchString(r.stdout) || !strings.Contains(r.stdout, `"code":"core:test-ran-again"`) || !strings.Contains(r.stdout, said) {
		t.Errorf("-O jsonl: want a run and a core:test-ran-again note naming the file\n%s", tail(r.stdout, 20))
	}
	if b, err := os.ReadFile(filepath.Join(dir, "target", "jk-results.md")); err != nil || !strings.Contains(string(b), said) {
		t.Errorf("jk-results.md does not say why it ran (%v):\n%s", err, b)
	}
	if r := e.jk(dir, "test", "-v"); !strings.Contains(r.stdout+r.stderr, said) {
		t.Errorf("-v does not say why it ran:\n%s", r)
	}
	if r := e.jk(dir, "test"); strings.Contains(r.stdout+r.stderr, said) {
		t.Errorf("without -v it says why it ran:\n%s", r)
	}
	// To an agent it is a note, never a W: nothing it must act on.
	if r := e.run(dir, []string{"JK_AGENT=1"}, filepath.Join(bin, exe("jk")), "test"); !strings.Contains(r.stdout+r.stderr, "\nnote: tests ran again: "+said) || strings.Contains(r.stdout+r.stderr, "W tests ran again") {
		t.Errorf("the agent's verdict does not note why it ran:\n%s", r)
	}
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		return // a mode that keeps the owner out
	}
	locked := filepath.Join(dir, "locked")
	if err := os.MkdirAll(filepath.Join(locked, "in"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if r := e.jk(dir, "test", "-v"); !strings.Contains(r.stdout+r.stderr, "test results not cached: the names under") {
		t.Errorf("-v does not say an unreadable directory kept the result out:\n%s", r)
	}
}
