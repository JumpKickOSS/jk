package e2e

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestJavaTestReadsHold: a passing Java suite is answered from the cache only while what its
// tests read holds. Each case's test passes on the tree as set up and fails once mutate has
// changed something it read or found missing; the jk test after the change must not answer green
// from the cache where jk test --rerun fails. A case whose change does not reach the test (jk
// keeps it from the test JVM) passes both ways and holds too. A file made in the member's
// directory reruns the suite whatever call the test made to find it missing (the names there are
// keyed), so each of those cases looks for it differently.
func TestJavaTestReadsHold(t *testing.T) {
	parallel(t, generalSlots)
	type ctx = testReadsCtx
	made := func(rel string) func(t *testing.T, c ctx) []string {
		return func(t *testing.T, c ctx) []string {
			writeAll(t, filepath.Join(c.dir, filepath.FromSlash(rel)), "x")
			return nil
		}
	}
	dataDir := func(t *testing.T, c ctx) { writeAll(t, filepath.Join(c.dir, "data", "keep.txt"), "k") }
	for _, c := range []struct {
		name   string
		body   func(c ctx) string // the test method's body
		setup  func(t *testing.T, c ctx)
		mutate func(t *testing.T, c ctx) []string // extra environment for the runs after it
	}{
		{
			name: "open absent at the root",
			body: func(c ctx) string {
				return `assertThrows(NoSuchFileException.class, () -> Files.readString(Path.of("probe.txt")));`
			},
			mutate: made("probe.txt"),
		},
		{
			name: "java.io open absent",
			body: func(c ctx) string {
				return `assertThrows(FileNotFoundException.class, () -> new FileInputStream("probe.txt").close());`
			},
			mutate: made("probe.txt"),
		},
		{
			name:   "Files.exists",
			body:   func(c ctx) string { return `assertFalse(Files.exists(Path.of("probe.txt")));` },
			mutate: made("probe.txt"),
		},
		{
			name:   "File.exists",
			body:   func(c ctx) string { return `assertFalse(new File("probe.txt").exists());` },
			mutate: made("probe.txt"),
		},
		{
			name: "reflection",
			body: func(c ctx) string {
				return `assertFalse((Boolean) Files.class.getMethod("exists", Path.class, LinkOption[].class).invoke(null, Path.of("probe.txt"), new LinkOption[0]));`
			},
			mutate: made("probe.txt"),
		},
		{
			name: "a glob listing",
			body: func(c ctx) string {
				return `try (var s = Files.newDirectoryStream(Path.of("data"), "*.conf")) { assertFalse(s.iterator().hasNext()); }`
			},
			setup:  dataDir,
			mutate: made("data/opt.conf"),
		},
		{
			name: "a File.listFiles filter",
			body: func(c ctx) string {
				return `assertEquals(0, new File("data").listFiles((d, n) -> n.endsWith(".conf")).length);`
			},
			setup:  dataDir,
			mutate: made("data/sub.conf"),
		},
		{
			// A file an earlier run or another step left under the build output, read by the tests.
			name: "read under target",
			body: func(c ctx) string {
				return `assertEquals("a", Files.readString(Path.of(` + q(filepath.Join(c.dir, "target", "state.txt")) + `)));`
			},
			setup: func(t *testing.T, c ctx) { writeAll(t, filepath.Join(c.dir, "target", "state.txt"), "a") },
			mutate: func(t *testing.T, c ctx) []string {
				writeAll(t, filepath.Join(c.dir, "target", "state.txt"), "b")
				return nil
			},
		},
		{
			name: "read outside the workspace",
			body: func(c ctx) string {
				return `assertEquals("a", Files.readString(Path.of(` + q(filepath.Join(c.outside, "x.txt")) + `)));`
			},
			setup:  func(t *testing.T, c ctx) { writeAll(t, filepath.Join(c.outside, "x.txt"), "a") },
			mutate: func(t *testing.T, c ctx) []string { writeAll(t, filepath.Join(c.outside, "x.txt"), "b"); return nil },
		},
		{
			name: "read under HOME",
			body: func(c ctx) string {
				return `assertEquals("a", Files.readString(Path.of(` + q(filepath.Join(c.home, ".config", "jkt", "x")) + `)));`
			},
			setup: func(t *testing.T, c ctx) { writeAll(t, filepath.Join(c.home, ".config", "jkt", "x"), "a") },
			mutate: func(t *testing.T, c ctx) []string {
				writeAll(t, filepath.Join(c.home, ".config", "jkt", "x"), "b")
				return nil
			},
		},
		{
			// The test JVM's temp root: a file left there between runs.
			name: "file in java.io.tmpdir",
			body: func(c ctx) string {
				return `Path tmp = Path.of(System.getProperty("java.io.tmpdir"));
        Files.writeString(Path.of(` + q(filepath.Join(c.outside, "tmpdir")) + `), tmp.toString());
        assertFalse(Files.exists(tmp.resolve("marker")));`
			},
			mutate: func(t *testing.T, c ctx) []string {
				b, err := os.ReadFile(filepath.Join(c.outside, "tmpdir"))
				if err != nil {
					t.Fatal(err)
				}
				writeAll(t, filepath.Join(string(b), "marker"), "x")
				return nil
			},
		},
		{
			// A class added beside the test, found by listing its classes directory.
			name: "class directory listing",
			body: func(c ctx) string {
				return `Path here = Path.of(ProbeTest.class.getProtectionDomain().getCodeSource().getLocation().toURI()).resolve("com/example");
        try (var s = Files.list(here)) { assertTrue(s.noneMatch(p -> p.getFileName().toString().equals("Extra.class"))); }`
			},
			mutate: func(t *testing.T, c ctx) []string {
				writeAll(t, filepath.Join(c.dir, "src/test/java/com/example/Extra.java"), "package com.example;\n\nclass Extra {}\n")
				return nil
			},
		},
		{
			name: "environment variable",
			body: func(c ctx) string { return `assertNull(System.getenv("JKT_PROBE"));` },
			mutate: func(t *testing.T, c ctx) []string {
				return []string{"JKT_PROBE=1"}
			},
		},
		{
			name: "system property",
			body: func(c ctx) string { return `assertNull(System.getProperty("jkt.probe"));` },
			mutate: func(t *testing.T, c ctx) []string {
				return []string{"JAVA_TOOL_OPTIONS=-Djkt.probe=1 -Duser.home=" + c.home}
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, dir, cx := testReadsProject(t, c.body)
			if c.setup != nil {
				c.setup(t, cx)
			}
			jk := func(extra []string, args ...string) result {
				return e.run(dir, extra, filepath.Join(bin, exe("jk")), append([]string{"-O", "jsonl"}, args...)...)
			}
			if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
				t.Fatalf("jk build -S: %s", r)
			}
			if r := jk(nil, "test"); r.code != 0 {
				t.Fatalf("green first: %s", r)
			}
			// Keying what a test read or found missing costs no cache hit: nothing changed, the answer is kept.
			if r := jk(nil, "test"); r.code != 0 || !testCached.MatchString(r.stdout) {
				t.Errorf("not answered from the cache with nothing changed (exit %d)\n%s", r.code, tail(r.stdout, 20))
			}
			extra := c.mutate(t, cx)
			plain := jk(extra, "test")
			rerun := jk(extra, "test", "--rerun")
			cached := testCached.MatchString(plain.stdout)
			t.Logf("after the change: jk test exit %d (cached %v), jk test --rerun exit %d", plain.code, cached, rerun.code)
			if plain.code == 0 && rerun.code != 0 {
				t.Errorf("wrong green: jk test exit 0 where jk test --rerun fails (exit %d)\n%s", rerun.code, tail(plain.stdout, 20))
			}
		})
	}
}

// TestJavaTestOutputsSettle: a suite that looks at the build output and writes it (a report it
// deletes and writes again, a log it appends to, a walk of the output or of the whole member)
// settles: a second or third unchanged jk test is answered from the cache, and none prints
// anything a person would have to act on. One that reads a file there and then writes it is
// never kept, and says why under -v only.
func TestJavaTestOutputsSettle(t *testing.T) {
	parallel(t, generalSlots)
	report := `Path out = Path.of("target", "probe-report.txt");`
	for _, c := range []struct {
		name  string
		body  string
		never bool // read, then written: never kept
	}{
		{"delete and write a report", report + `
        if (Files.exists(out)) Files.delete(out);
        Files.createDirectories(out.getParent());
        Files.writeString(out, "report");`, false},
		{"append to a log that exists", report + `
        Files.createDirectories(out.getParent());
        if (Files.exists(out)) Files.writeString(out, "more\n", StandardOpenOption.APPEND);
        else Files.writeString(out, "first\n");`, false},
		{"walk the build output", `try (var s = Files.walk(Path.of("target"))) { assertTrue(s.count() > 0); }`, false},
		{"walk the member", `try (var s = Files.walk(Path.of("."))) { assertTrue(s.count() > 0); }`, false},
		{"read then write a state file", report + `
        Files.createDirectories(out.getParent());
        String was = Files.exists(out) ? Files.readString(out) : "";
        Files.writeString(out, was + "x");`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, dir, _ := testReadsProject(t, func(testReadsCtx) string { return c.body })
			if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
				t.Fatalf("jk build -S: %s", r)
			}
			if c.never {
				// There from the start, so every run reads it before writing it. (Whether a file
				// exists under the build output is not keyed: had the first run not found it, its
				// result would stand.)
				writeAll(t, filepath.Join(dir, "target", "probe-report.txt"), "seed")
			}
			cachedAt := 0
			for run := 1; run <= 4; run++ {
				r := e.jk(dir, "-O", "jsonl", "test")
				if r.code != 0 {
					t.Fatalf("run %d: %s", run, r)
				}
				if testCached.MatchString(r.stdout) && cachedAt == 0 {
					cachedAt = run
				}
				if strings.Contains(r.stdout, `"severity":"warning"`) {
					t.Errorf("run %d warned:\n%s", run, tail(r.stdout, 20))
				}
				if c.never && run == 4 && !strings.Contains(r.stdout, "java:test-not-cached") {
					t.Errorf("run %d: not kept, and no java:test-not-cached note says why:\n%s", run, tail(r.stdout, 20))
				}
			}
			switch {
			case c.never && cachedAt != 0:
				t.Errorf("answered from the cache at run %d: it reads what it writes", cachedAt)
			case !c.never && (cachedAt == 0 || cachedAt > 3):
				t.Errorf("not answered from the cache by the third unchanged run (first at %d)", cachedAt)
			}
			// What a person sees without -v: nothing but the settle line.
			if r := e.jk(dir, "test"); r.code != 0 || strings.Contains(r.stdout+r.stderr, "not cached") || strings.Contains(r.stdout+r.stderr, "warning") {
				t.Errorf("plain output says more than it should:\n%s", r)
			}
		})
	}
}

// TestJavaRedRerunHoldsWhatItRead: a jk test --rerun that goes red on a file the green run never
// read (here a file outside the member that the test reads only when it is there, which no key
// holds while it is absent) leaves its read set apart from the green run's; the next jk test must
// not answer the older green under the green's read set. The newest run under the step's key was
// red, so the tests run until a run of them passes.
func TestJavaRedRerunHoldsWhatItRead(t *testing.T) {
	parallel(t, generalSlots)
	var opt string
	e, dir, _ := testReadsProject(t, func(c testReadsCtx) string {
		opt = filepath.Join(c.outside, "opt.conf")
		return `Path opt = Path.of(` + q(opt) + `);
        if (Files.exists(opt)) assertEquals("", Files.readString(opt));`
	})
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	for i, s := range []struct {
		args   []string
		opt    bool // the file is there
		code   int
		cached bool
	}{
		{[]string{"test"}, false, 0, false},
		{[]string{"test"}, false, 0, true},
		{[]string{"test", "--rerun"}, true, 4, false},
		{[]string{"test"}, true, 4, false}, // the newest run was red: no older green answers
		{[]string{"test"}, true, 4, false},
		{[]string{"test"}, false, 0, false}, // a run of them passes
		{[]string{"test"}, false, 0, true},
	} {
		if s.opt {
			writeAll(t, opt, "x")
		} else if err := os.Remove(opt); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		r := e.jk(dir, append([]string{"-O", "jsonl"}, s.args...)...)
		if r.code != s.code || testCached.MatchString(r.stdout) != s.cached {
			t.Fatalf("step %d, jk %v (file there %v): exit %d cached %v, want exit %d cached %v\n%s",
				i, s.args, s.opt, r.code, testCached.MatchString(r.stdout), s.code, s.cached, tail(r.stdout, 20))
		}
	}
}

// testReadsCtx is where a test-reads fixture lives: the member, a directory outside the
// workspace, and the HOME its runs get.
type testReadsCtx struct {
	dir, outside, home string
}

// testReadsProject is the javaapp fixture with one test class, ProbeTest, whose test method is
// body: its env, its directory and context.
func testReadsProject(t *testing.T, body func(testReadsCtx) string) (*env, string, testReadsCtx) {
	t.Helper()
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	cx := testReadsCtx{dir: dir, outside: t.TempDir()}
	for _, kv := range e.vars {
		if v, ok := strings.CutPrefix(kv, "HOME="); ok {
			cx.home = v
		}
	}
	if err := os.Remove(filepath.Join(dir, "src/test/java/com/example/GreeterTest.java")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "src/test/java/com/example/ProbeTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.*;

import java.io.*;
import java.nio.file.*;
import org.junit.jupiter.api.Test;

class ProbeTest {
    @Test
    void probe() throws Exception {
        `+body(cx)+`
    }
}
`)
	return e, dir, cx
}

var testCached = regexp.MustCompile(`"step":"[^"]*:test","status":"cached"`)

// q is s as a Java string literal.
func q(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
