package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
)

// A graph lives while it is used, with one real jkd on every platform: a question makes the
// workspace graph-active; unused for 14 days (its mark's time set back), the next retention pass
// (jk cache clean) deletes its state while the graph is loaded in jkd, and a question indexes it
// again; the person deletes the project while jkd runs and is idle (nothing jkd holds stops it,
// on Windows too), and the next retention pass deletes the graph of the root that is gone. jkd's log says
// what each pass deleted.
func TestAGraphIsExpiredWhenUnusedOrItsProjectIsDeleted(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "tiny")
	elsewhere := t.TempDir()
	if r := e.jk(dir, "daemon", "start"); r.code != 0 {
		t.Fatalf("daemon start: %s", r)
	}
	ask := func(when string) {
		t.Helper()
		if r := e.jk(dir, "code", "find", "Add"); r.code != 0 || !strings.Contains(r.stdout, "calc.go") {
			t.Fatalf("code find %s: %s", when, r)
		}
		if r := e.jk(dir, "code", "status"); r.code != 0 || !strings.Contains(r.stdout, "Active    yes") {
			t.Fatalf("status %s: %s", when, r)
		}
	}
	// state is the workspace's saved state: the directory under <home>/graph whose mark names it.
	state := func() string {
		t.Helper()
		marks, _ := filepath.Glob(filepath.Join(e.home, "graph", "*", "active"))
		for _, m := range marks {
			b, _ := os.ReadFile(m)
			if r := strings.TrimSpace(string(b)); strings.EqualFold(filepath.Base(r), filepath.Base(dir)) {
				return filepath.Dir(m)
			}
		}
		t.Fatalf("no graph state names %s (marks: %v)", dir, marks)
		return ""
	}
	logLines := func(want string) int {
		b, _ := os.ReadFile(transport.Paths(e.home).Log)
		n := 0
		for _, l := range strings.Split(string(b), "\n") {
			if strings.Contains(l, "graph: deleted an unused graph") && strings.Contains(l, want) {
				n++
			}
		}
		return n
	}
	// cleanUntilGone runs retention passes (jk cache clean) until the graph's state st is gone: a
	// pass leaves a graph whose exact pass or write still runs to the next one.
	cleanUntilGone := func(when, st string) {
		t.Helper()
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
			if r := e.jk(elsewhere, "cache", "clean"); r.code != 0 {
				t.Fatalf("cache clean %s: %s", when, r)
			}
			_, err := os.Stat(st)
			if os.IsNotExist(err) {
				return
			}
			if time.Now().After(deadline) {
				ents, _ := os.ReadDir(st)
				b, _ := os.ReadFile(transport.Paths(e.home).Log)
				t.Fatalf("%s: the graph's state is still there after a minute of retention passes (%v): %d files\njkd log, last lines:\n%s", when, err, len(ents), tail(string(b), 30))
			}
		}
	}

	// passesEnded waits for the exact passes a question started to end.
	passesEnded := func() {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(100 * time.Millisecond) {
			r := e.jk(dir, "-O", "jsonl", "code", "status")
			if r.code != 0 {
				t.Fatalf("status: %s", r)
			}
			if !strings.Contains(r.stdout, `"pass":`) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("the exact passes never ended: %s", r)
			}
		}
	}

	ask("after the first question")
	passesEnded()
	st := state()
	// (c) Unused for 15 days, its graph loaded in jkd: the retention pass deletes it.
	back := time.Now().Add(-15 * 24 * time.Hour)
	if err := os.Chtimes(filepath.Join(st, "active"), back, back); err != nil {
		t.Fatal(err)
	}
	if r := e.jk(dir, "code", "status"); r.code != 0 || !strings.Contains(r.stdout, "Active    no") {
		t.Fatalf("status of a graph unused for 15 days: %s", r)
	}
	cleanUntilGone("a graph unused for 15 days", st)
	if logLines(`"gone":false`) != 1 {
		t.Error(`jkd's log does not say it deleted the unused graph ("gone":false)`)
	}
	ask("after the unused graph was deleted")
	if state() != st {
		t.Fatal("the graph indexed again is not where it was")
	}

	// (a) The person deletes the project while jkd runs and holds its graph. A pass's toolchain
	// process works in the project while it runs (on Windows its working directory keeps the
	// folder from being deleted, as a build's does); once the passes the question started have
	// ended, nothing of jkd's keeps it.
	passesEnded()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("deleting the project while jkd runs: %v", err)
	}
	// (b) The retention pass deletes the graph of the root that is gone.
	cleanUntilGone("the graph of a deleted project", st)
	if logLines(`"gone":true`) != 1 {
		t.Error(`jkd's log does not say it deleted the graph of the deleted project ("gone":true)`)
	}
}
