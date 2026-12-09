package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A build of a workspace that is not graph-active does no graph work, on CI or off it: once the
// run's after-build step is done (jkd's afterJob.anchors phase) it got none (afterJob.graph
// work=none), no graph is on disk, its jk-results.md says no stale-anchor check ran and what
// starts one, and status says the workspace is not active. A graph question makes it active; from
// then on a build (here on CI) refreshes the graph and names what an edit left under an old name.
func TestABuildDoesGraphWorkOnlyWhenGraphActive(t *testing.T) {
	e := newEnv(t)
	trace := filepath.Join(t.TempDir(), "phases")
	e.vars = append(e.vars, "JK_PHASES="+trace)
	jk := filepath.Join(bin, exe("jk"))
	ci := []string{"CI=true"}
	ciDir := fixture(t, "anchors")
	if r := e.jk(ciDir, "daemon", "start"); r.code != 0 { // jkd's own environment has no CI
		t.Fatalf("daemon start: %s", r)
	}
	graphDirs := func() []os.DirEntry {
		ents, _ := os.ReadDir(filepath.Join(e.home, "graph"))
		return ents
	}
	afterJobs := func() int {
		b, _ := os.ReadFile(trace)
		return strings.Count(string(b), " afterJob.anchors ")
	}
	// graphWork is the work each run got after it, in order (jkd's afterJob.graph phase).
	graphWork := func() []string {
		b, _ := os.ReadFile(trace)
		var w []string
		for _, line := range strings.Split(string(b), "\n") {
			if strings.Contains(line, " afterJob.graph ") {
				_, v, _ := strings.Cut(line, " work=")
				w = append(w, strings.TrimSpace(v))
			}
		}
		return w
	}
	waitAfterJobs := func(n int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Minute)
		for afterJobs() < n {
			if time.Now().After(deadline) {
				t.Fatalf("jkd never finished the step after build %d", n)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}

	for i, run := range []struct {
		name string
		env  []string
	}{{"CI build", ci}, {"build off CI", nil}} {
		if r := e.run(ciDir, run.env, jk, "build"); r.code != 0 {
			t.Fatalf("%s: %s", run.name, r)
		}
		waitAfterJobs(i + 1)
		if w := graphWork(); len(w) != i+1 || w[i] != "none" {
			t.Errorf("graph work after a %s nobody asked a graph question about: %q, want none", run.name, w)
		}
		if g := graphDirs(); len(g) != 0 {
			t.Errorf("a %s nobody asked a graph question about left a graph: %v", run.name, g)
		}
		// The phase is marked when the lines are known; they reach the file a moment later.
		for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			b, err := os.ReadFile(e.out(ciDir, "jk-results.md"))
			if strings.Contains(string(b), "Stale anchors not checked") {
				break
			}
			if time.Now().After(deadline) {
				t.Errorf("the results of a %s do not say no stale-anchor check ran (read: %v):\n%s", run.name, err, b)
				break
			}
		}
	}
	if r := e.run(ciDir, ci, jk, "code", "status"); r.code != 0 || !strings.Contains(r.stdout, "not indexed") || !strings.Contains(r.stdout, "Active    no") {
		t.Errorf("status of a workspace nobody asked about: %s", r)
	}

	// A question (here on CI) indexes on demand and makes the workspace active; then a CI build
	// refreshes and compares.
	if r := e.run(ciDir, ci, jk, "code", "find", "main"); r.code != 0 {
		t.Fatalf("code find on CI: %s", r)
	}
	if r := e.run(ciDir, ci, jk, "code", "status"); r.code != 0 || strings.Contains(r.stdout, "not indexed") || !strings.Contains(r.stdout, "Active    yes") {
		t.Fatalf("status after a question on CI: %s", r)
	}
	write(t, filepath.Join(ciDir, ".env"), "SERVER_PORT=8080\nDB_URL=postgres://localhost/app\n")
	if r := e.run(ciDir, ci, jk, "build"); r.code != 0 {
		t.Fatalf("CI build after the rename: %s", r)
	}
	waitAfterJobs(3)
	if w := graphWork(); len(w) != 3 || w[2] != "refresh" {
		t.Errorf("graph work after a CI build that followed a question: %q, want a refresh", w)
	}
	deadline := time.Now().Add(2 * time.Minute)
	for {
		b, _ := os.ReadFile(e.out(ciDir, "jk-results.md"))
		if strings.Contains(string(b), "these places still use the old one") && strings.Contains(string(b), "Dockerfile:2") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a CI build after a graph question did not name what the rename left:\n%s", b)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
