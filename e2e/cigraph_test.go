package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A build whose client says CI (CI=true in jk's environment, carried by the job; jkd itself was
// started without it) does no graph work nobody asked for: once the run's after-build step is
// done (jkd's afterJob.anchors phase), it got none (afterJob.graph work=none), no graph is on disk
// and status says so. A build off CI
// starts one, as before. A graph question asked on CI indexes on demand, and from then on a CI
// build refreshes the graph and names what an edit left under an old name.
func TestCIBuildDoesNoGraphWorkNobodyAskedFor(t *testing.T) {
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

	if r := e.run(ciDir, ci, jk, "build"); r.code != 0 {
		t.Fatalf("CI build: %s", r)
	}
	waitAfterJobs(1)
	if w := graphWork(); len(w) != 1 || w[0] != "none" {
		t.Errorf("graph work after a CI build nobody asked a graph question about: %q, want none", w)
	}
	if g := graphDirs(); len(g) != 0 {
		t.Errorf("a CI build nobody asked a graph question about left a graph: %v", g)
	}
	if r := e.run(ciDir, ci, jk, "code", "status"); r.code != 0 || !strings.Contains(r.stdout, "not indexed") {
		t.Errorf("status after a CI build: %s", r)
	}

	// Off CI the first passing build starts the graph (the control: the window was real).
	offDir := fixture(t, "anchors")
	if r := e.jk(offDir, "build"); r.code != 0 {
		t.Fatalf("build off CI: %s", r)
	}
	waitAfterJobs(2)
	if w := graphWork(); len(w) != 2 || w[1] != "first" {
		t.Errorf("graph work after a build off CI: %q, want a first index", w)
	}
	deadline := time.Now().Add(2 * time.Minute)
	for len(graphDirs()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("a build off CI started no graph")
		}
		time.Sleep(50 * time.Millisecond)
	}

	// A question on CI indexes on demand; then a CI build refreshes and compares.
	if r := e.run(ciDir, ci, jk, "code", "find", "main"); r.code != 0 {
		t.Fatalf("code find on CI: %s", r)
	}
	if r := e.run(ciDir, ci, jk, "code", "status"); r.code != 0 || strings.Contains(r.stdout, "not indexed") {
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
	deadline = time.Now().Add(2 * time.Minute)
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
