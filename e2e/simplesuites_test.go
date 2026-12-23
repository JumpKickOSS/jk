package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/fstamp"
)

// TestJavaSimpleSuitesThroughThePlanCache: in the simple layout any directory beside src may become
// a test suite. A plan that was kept notices one that appears, or that can be read again, and is
// kept through what else changes there: files, and directories that hold no sources.
func TestJavaSimpleSuitesThroughThePlanCache(t *testing.T) {
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_PLAN_CACHE_DEBUG=1")
	dir := t.TempDir()
	write := func(rel, body string) { writeFile(t, filepath.Join(dir, rel), body) }
	write("jk.toml", "name = \"app\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\nlayout = \"simple\"\n")
	write("src/A.java", "/** A. */\npublic final class A {\n    private A() {}\n}\n")
	write("test/src/T.java", "/** Helper. */\nfinal class T {\n    private T() {}\n}\n")
	remove := func(rel string) {
		t.Helper()
		if err := os.RemoveAll(filepath.Join(dir, rel)); err != nil {
			t.Fatal(err)
		}
	}
	// settle outlasts the racy window: a directory written that recently keeps no plan that read it.
	settle := func() { time.Sleep(fstamp.DefaultRacyWindow + 200*time.Millisecond) }
	run := func(args ...string) (r result, cached bool) {
		t.Helper()
		r = e.jk(dir, append([]string{"-O", "jsonl"}, args...)...)
		return r, strings.Contains(planLabel(t, r.stdout), "from the plan cache")
	}
	// kept runs the command until its plan is kept, and says how many runs planned anew.
	kept := func(what string, args ...string) int {
		t.Helper()
		for n := range 4 {
			r, cached := run(args...)
			if r.code != 0 {
				t.Fatalf("%s: jk %v: %s", what, args, r)
			}
			if cached {
				return n
			}
		}
		t.Fatalf("%s: the plan of jk %v is never kept; jkd's plan cache said:\n%s", what, args, planCacheLog(e))
		return 0
	}
	all, guard := []string{"test", "-A"}, []string{"test", "-g"}
	if r := firstJavaBuild(t, e, dir, all...); r.code != 0 {
		t.Fatalf("first run: %s", r)
	}
	settle()

	// The build's own output, its results and an editor's files are beside the sources too.
	kept("a no-op", all...)
	remove("target")
	if n := kept("target gone and back", all...); n > 1 {
		t.Errorf("target gone and back: planned %d times, want at most once more", n)
	}
	for i, rel := range []string{"jk-results.md", ".A.java.swp", "scratch/x/y.txt", "logs/1.log"} {
		write(rel, "x\n")
		if r, cached := run(all...); r.code != 0 || !cached {
			t.Errorf("run %d after %s appeared: want the kept plan; jkd's plan cache said:\n%s\n%s", i, rel, planCacheLog(e), r)
		}
	}

	const broken = "class Broken {\n"
	compiled := func(what string, args ...string) {
		t.Helper()
		if r, _ := run(args...); r.code == 0 || !strings.Contains(r.stdout, "Broken.java") {
			t.Errorf("%s: jk %v did not compile it: %s", what, args, r)
		}
	}
	kept("before the suite", guard...)
	write("integration/src/Broken.java", broken)
	compiled("a new suite", all...)
	compiled("a new suite", guard...)
	remove("integration")
	kept("the suite gone", all...)

	// A suite asked for before it exists.
	if r, _ := run("test", "-s", "perf"); r.code == 0 || !strings.Contains(r.stdout, "unknown") {
		t.Errorf("a suite that is not there: %s", r)
	}
	write("perf/src/Broken.java", broken)
	compiled("a suite asked for before it was there", "test", "-s", "perf")
	remove("perf")

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return // no directory refuses
	}
	// A data directory that refuses is as it was until it does not: its refusal is kept like the rest.
	write("pgdata/src/Broken.java", broken)
	pgdata := filepath.Join(dir, "pgdata")
	t.Cleanup(func() { _ = os.Chmod(pgdata, 0o755) })
	for _, closed := range []string{pgdata, filepath.Join(pgdata, "src")} {
		if err := os.Chmod(closed, 0); err != nil {
			t.Fatal(err)
		}
		settle()
		for _, args := range [][]string{all, {"test"}, {"build"}} {
			if n := kept("beside "+closed+", closed", args...); n > 1 {
				t.Errorf("beside %s, closed: jk %v planned %d times before its plan was kept", closed, args, n)
			}
		}
		if err := os.Chmod(closed, 0o755); err != nil {
			t.Fatal(err)
		}
		compiled("a suite that can be read again", all...)
	}
}
