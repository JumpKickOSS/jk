package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
)

// answerBudget is how long the first graph question on a never-indexed tree may take through
// the real binaries: the syntactic index of this repository's Go tree (about 1,500 files: 2.2–4.5 s
// on a loaded host) and the service's short look at the exact pass, with room for a loaded
// machine. It must never wait for the exact pass (seconds to over a minute on a cold build
// cache). The copy leaves out what the cut of 2026-11-29 brought that this test is not about
// (graphCopyLeaves): with the Java tree the same question indexes 8,400 files, 11.3 s at load
// 2–7 and 24–28 s on the loaded platform runs, an index proportional to its files (the first
// question on the Java tree is TestJavaTestsExactCost's to measure).
const answerBudget = 20 * time.Second

// graphCopyLeaves are the directories of this repository the graph test leaves out of its copy:
// the Java pack's source (6,400 Java files; the Go questions here never touch it). The agent
// bench's hidden task files stay: a nested module that compiles only inside a task's sandbox,
// whose type errors made every Go answer of the workspace not complete until completeness counted
// only the packages that can use the target's (JK-2MH5A).
var graphCopyLeaves = []string{"packs/java/jvm/"}

// The code graph on this repository: the first `jk code usages` answers within the budget from
// what is ready and says which tier answered; once the exact pass lands the same question is
// exact and complete; an edit is reflected by the next answer, and the snapshot survives a daemon
// restart. Timings go to the log.
func TestCodeGraphOnRepository(t *testing.T) {
	slowTest(t)
	if os.Getenv(nestedEnv) != "" {
		t.Skip("inside a jk build made by this suite")
	}
	if testing.Short() {
		t.Skip("-short")
	}
	e := newEnv(t)
	dir := copyRepo(t)
	for _, d := range graphCopyLeaves {
		if err := os.RemoveAll(filepath.Join(dir, filepath.FromSlash(d))); err != nil {
			t.Fatal(err)
		}
	}
	// The tree-sitter spike's cgo reference is a module of C bindings: with no C compiler (a
	// stock Windows host, branch ports) no type checker can read it, so the graph is never
	// exact, which is the truth there and not what this test is about.
	if !haveCCompiler() {
		t.Log("no C compiler: the cgo spike (spikes/treesitter/cgoref) is left out of the copy")
		if err := os.RemoveAll(filepath.Join(dir, "spikes", "treesitter", "cgoref")); err != nil {
			t.Fatal(err)
		}
	}

	r := e.jk(dir, "code", "status")
	if r.code != 0 || !strings.Contains(r.stdout, "not indexed yet") {
		t.Fatalf("status before: %s", r)
	}

	// The first question: answered from what is ready, tier and progress reported.
	r = e.jk(dir, "-O", "jsonl", "code", "usages", "Store.PutBytes")
	sum := summaryOf(t, r, "graph-usages")
	t.Logf("first usages on a never-indexed tree: %v, tier %v, %d sites, note %v", r.wall.Round(time.Millisecond), sum["tier"], sitesOf(t, r.stdout, ""), sum["note"])
	if r.wall > answerBudget {
		t.Errorf("the first question took %v (budget %v): it waited for the exact pass", r.wall, answerBudget)
	}
	switch sum["tier"] {
	case "exact":
	case "syntactic", "mixed":
		if sum["complete"] == true || sum["passes"] == nil || !strings.Contains(fmt.Sprint(sum["note"]), "ask again") {
			t.Errorf("a non-exact answer must name its pass, say when to ask again and never be complete: %v", sum)
		}
	default:
		t.Errorf("no tier in %v", sum)
	}
	// Text output says the tier too.
	if r := e.jk(dir, "code", "find", "PutBytes"); r.code != 0 || !strings.Contains(r.stdout, "tier ") {
		t.Errorf("text answer without its tier: %s", r)
	}

	landed := waitExact(t, e, dir, 5*time.Minute)
	t.Logf("exact pass landed %v after the first answer", landed.Round(time.Millisecond))

	r = e.jk(dir, "code", "usages", "Store.PutBytes", "-v") // -v: the complete answer says so
	t.Logf("usages %v:\n%s", r.wall.Round(time.Millisecond), r.stdout)
	if r.code != 0 || !strings.Contains(r.stdout, "Complete: a type checker read every file") || !strings.Contains(r.stdout, "tier exact") {
		passLog(t, e.home) // which platform passes ran, and what they said
		t.Fatalf("usages: %s", r)
	}
	for _, want := range []string{"internal/action/", "internal/cas/"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("usages lack a site in %s", want)
		}
	}

	// Machine output: sites and a summary that says exact and complete.
	r = e.jk(dir, "-O", "jsonl", "code", "usages", "Store.PutBytes")
	if sum := summaryOf(t, r, "graph-usages"); sum["complete"] != true || sum["tier"] != "exact" || sum["passes"] != nil {
		t.Errorf("jsonl usages after the pass: %v", sum)
	}
	sites := sitesOf(t, r.stdout, "")

	// An edit: the new caller is in the next answer (from syntactic facts if the pass is still
	// running), and in the exact answer once the pass lands.
	write(t, filepath.Join(dir, "internal", "cas", "e2e_extra.go"),
		"package cas\n\n// E2EExtra exists for the graph e2e.\nfunc E2EExtra(s *Store) { _, _ = s.PutBytes(nil) }\n")
	r = e.jk(dir, "-O", "jsonl", "code", "usages", "Store.PutBytes")
	sum = summaryOf(t, r, "graph-usages")
	t.Logf("usages after a one-file edit: %v, tier %v", r.wall.Round(time.Millisecond), sum["tier"])
	if sitesOf(t, r.stdout, "internal/cas/e2e_extra.go") != 1 {
		t.Errorf("the edit's new caller is not in the next answer:\n%s", r.stdout)
	}
	waitExact(t, e, dir, 2*time.Minute)
	r = e.jk(dir, "-O", "jsonl", "code", "usages", "Store.PutBytes")
	if sum := summaryOf(t, r, "graph-usages"); sum["complete"] != true || sum["tier"] != "exact" || sitesOf(t, r.stdout, "") != sites+1 {
		t.Errorf("after the edit's pass: %d sites (was %d), %v", sitesOf(t, r.stdout, ""), sites, sum)
	}

	for _, args := range [][]string{
		{"code", "find", "PutBytes"},
		{"code", "outline", "internal/cas/store.go"},
		{"code", "impact", "Store.PutBytes", "--hops", "1"},
	} {
		if r := e.jk(dir, args...); r.code != 0 || strings.TrimSpace(r.stdout) == "" {
			t.Errorf("jk %v: %s", args, r)
		}
	}

	// Restart: the snapshot answers at once, exact (nothing changed).
	e.stopDaemon()
	t0 := time.Now()
	r = e.jk(dir, "code", "status")
	t.Logf("status after a restart (daemon start + snapshot load): %v\n%s", time.Since(t0).Round(time.Millisecond), r.stdout)
	if r.code != 0 || strings.Contains(r.stdout, "not indexed yet") {
		t.Errorf("status after restart: %s", r)
	}
	r = e.jk(dir, "-O", "jsonl", "code", "usages", "Store.PutBytes")
	sum = summaryOf(t, r, "graph-usages")
	t.Logf("first query after a restart: %v, tier %v", r.wall.Round(time.Millisecond), sum["tier"])
	if sitesOf(t, r.stdout, "internal/cas/e2e_extra.go") != 1 || sum["tier"] != "exact" {
		t.Errorf("usages after restart: %v\n%s", sum, r.stdout)
	}
	t.Logf("daemon RSS with the graph loaded: %d MiB", e.status().Memory.RSSBytes>>20)
	// The exact pass ran in jk's environment (the harness's GOMODCACHE, GOPROXY=off), not in
	// jkd's minimal one, where the go command fetched this repository's modules into $HOME/go.
	if _, err := os.Stat(filepath.Join(e.user, "go")); !os.IsNotExist(err) {
		t.Errorf("the graph pass wrote under the private home's go directory: %v", err)
	}
}

// summaryOf is the -O jsonl answer's last object, which must be of type typ.
func summaryOf(t *testing.T, r result, typ string) map[string]any {
	t.Helper()
	if r.code != 0 {
		t.Fatalf("jk: %s", r)
	}
	evs := events(t, r.stdout)
	if len(evs) == 0 || evs[len(evs)-1]["type"] != typ {
		t.Fatalf("no %s summary: %s", typ, r)
	}
	return evs[len(evs)-1]
}

// sitesOf counts the graph-site rows of -O jsonl output, in file when it is not "".
func sitesOf(t *testing.T, out, file string) int {
	t.Helper()
	n := 0
	for _, ev := range events(t, out) {
		if ev["type"] == "graph-site" && (file == "" || ev["file"] == file) {
			n++
		}
	}
	return n
}

// graphTier is what `jk code status` says a question would be answered from now.
func graphTier(t *testing.T, e *env, dir string) string {
	t.Helper()
	r := e.jk(dir, "-O", "jsonl", "code", "status")
	return fmt.Sprint(summaryOf(t, r, "graph-status")["tier"])
}

// waitExact polls `jk code status` until the graph is exact; how long that took.
func waitExact(t *testing.T, e *env, dir string, limit time.Duration) time.Duration {
	t.Helper()
	t0 := time.Now()
	for {
		if graphTier(t, e, dir) == "exact" {
			return time.Since(t0)
		}
		if time.Since(t0) > limit {
			r := e.jk(dir, "code", "status")
			t.Fatalf("no exact tier after %v:\n%s", limit, r)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// rssSampler records the daemon's resident set while it runs (Linux: /proc; elsewhere nothing).
type rssSampler struct {
	home string
	stop chan struct{}
	done sync.WaitGroup
	mu   sync.Mutex
	peak int64
}

func sampleRSS(home string) *rssSampler {
	s := &rssSampler{home: home, stop: make(chan struct{})}
	s.done.Add(1)
	go func() {
		defer s.done.Done()
		tk := time.NewTicker(50 * time.Millisecond)
		defer tk.Stop()
		for {
			if v := daemonRSS(home); v > 0 {
				s.mu.Lock()
				s.peak = max(s.peak, v)
				s.mu.Unlock()
			}
			select {
			case <-s.stop:
				return
			case <-tk.C:
			}
		}
	}()
	return s
}

// Peak stops the sampler and returns the largest resident set seen, in bytes.
func (s *rssSampler) Peak() int64 {
	close(s.stop)
	s.done.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.peak
}

// daemonRSS is the home's jkd's resident set in bytes (pidRSS); 0 when unknown.
func daemonRSS(home string) int64 {
	pid := transport.ReadPID(transport.Paths(home))
	if pid <= 0 {
		return 0
	}
	return pidRSS(pid)
}

// haveCCompiler reports whether the go command's C compiler (go env CC) is on this host.
func haveCCompiler() bool {
	out, err := exec.Command("go", "env", "CC").Output()
	if err != nil {
		return false
	}
	f := strings.Fields(string(out))
	if len(f) == 0 {
		return false
	}
	_, err = exec.LookPath(f[0])
	return err == nil
}

// passLog copies the daemon log's graph lines (index and exact pass timings) to the test log.
func passLog(t *testing.T, home string) {
	b, err := os.ReadFile(transport.Paths(home).Log)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.Contains(line, `"graph: `) || strings.Contains(line, "soft memory limit") {
			t.Logf("  log: %s", line)
		}
	}
}
