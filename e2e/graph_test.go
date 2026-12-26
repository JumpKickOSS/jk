package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/transport"
)

// The first graph question on a never-indexed tree is held to two limits, each failing with its
// own message.
//
// It must never wait for the exact pass (seconds to over a minute on a cold build cache; 2 min
// on a CI runner): it answers once the syntactic index is done, or once the service's look at
// the pass ends (graphsvc.DefaultAnswerWait, counted from the question), whichever is later,
// plus answerSlack for the client, the query and the reply. The index's own wall is what `jk
// code status` reports, so this holds on any machine, however slow.
//
// And the first index itself must stay within firstIndexLimit. That index is some 3 CPU-seconds
// of work on this repository's copy (about 2,000 files; JK-23WBM, Ryzen 9 7900X): 2.0–2.1 s on 4
// idle CPUs (taskset -c 0-3) and 1.9 s on 24, its parse spread over the CPUs and its link (half
// of it) on at most 4. It slows with the load beside it: on those 4 CPUs 5.1–5.3 s with 4 busy
// loops beside it and 10.8–11.0 s with 12. The CI runner's 4 slower vCPUs, the suite's other
// tests beside it (two general and three JVM slots), took 24.3 and 26.8 s. Both limits are held
// against the machine as it is during the question: the share of a CPU a busy thread gets just
// before and just after it (cpuShare), the lower of the two, divides them. A merge gate at a load
// of 75 on 24 CPUs (a share of ~0.3) failed the unscaled 15 s; an index slower than its limit
// on the machine as measured still fails, with the share and the load in the message.
//
// The copy leaves out what the cut of 2026-11-29 brought that this test is not about
// (graphCopyLeaves): with the Java tree the same question indexes 8,400 files, an index
// proportional to its files (the first question on the Java tree is TestJavaTestsExactCost's to
// measure).
const answerSlack = 3 * time.Second

// firstIndexLimit is the first index's limit on a machine of cpus where a busy thread gets share
// of a CPU: on an idle machine 45 s on 4 (the CI runner's 24–27 s with room), less with more
// CPUs as the harness gives the suite's slots by CPUs (generalSlotsFor), never under 15 s (a
// loaded 24-CPU host indexes in 2–5 s); divided by the share on a busy one.
func firstIndexLimit(cpus int, share float64) time.Duration {
	idle := max(15*time.Second, 180*time.Second/time.Duration(max(cpus, 1)))
	return time.Duration(float64(idle) / share)
}

// shareNow is cpuShare over a quarter second, 1 where it is not measured; logged with the load.
func shareNow(t *testing.T, when string) float64 {
	t.Helper()
	share, ok := cpuShare(250 * time.Millisecond)
	if !ok {
		return 1
	}
	t.Logf("a busy thread's share of a CPU %s: %.2f (load %s)", when, share, loadNow())
	return share
}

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
	shareBefore := shareNow(t, "before the first question")
	r = e.jk(dir, "-O", "jsonl", "code", "usages", "Store.PutBytes")
	share := min(shareBefore, shareNow(t, "after it"))
	sum := summaryOf(t, r, "graph-usages")
	t.Logf("first usages on a never-indexed tree: %v, tier %v, %d sites, note %v", r.wall.Round(time.Millisecond), sum["tier"], sitesOf(t, r.stdout, ""), sum["note"])
	firstWall := r.wall
	st := summaryOf(t, e.jk(dir, "-O", "jsonl", "code", "status"), "graph-status")
	indexMs, _ := st["indexMs"].(float64)
	indexWall := time.Duration(indexMs) * time.Millisecond
	load := loadNow()
	t.Logf("the first index took %v (%v files; load %s)", indexWall, st["files"], load)
	if indexWall <= 0 {
		t.Errorf("status after the first question reports no index wall: %v", st)
	}
	// Did not wait for the exact pass: answered by the index's end or the service's look at
	// the pass, whichever ended later, and the slack.
	slack := time.Duration(float64(answerSlack) / share)
	if limit := max(indexWall, graphsvc.DefaultAnswerWait) + slack; firstWall > limit {
		passLog(t, e.home)
		t.Errorf("the first question took %v, more than its index (%v) or the look at the exact pass (%v) and %v (a busy thread's share of a CPU %.2f, load %s): it waited for the exact pass",
			firstWall.Round(time.Millisecond), indexWall, graphsvc.DefaultAnswerWait, slack.Round(time.Millisecond), share, load)
	}
	if limit := firstIndexLimit(runtime.NumCPU(), share); indexWall > limit {
		passLog(t, e.home) // the index's phases (walk, link)
		t.Errorf("the first syntactic index took %v (limit %v on %d CPUs at a busy thread's share of a CPU %.2f, load %s): the index is slow, not the exact pass",
			indexWall, limit.Round(time.Millisecond), runtime.NumCPU(), share, load)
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

	// A route both of whose ends go through functions of their own: the server registers it with
	// api(…), the page asks for it with get(…) over send(…) over fetch.
	r = e.jk(dir, "code", "usages", "route:GET /api/history", "-v")
	t.Logf("usages of a route: %s", r)
	for _, want := range []string{"internal/httpapi/routes.go:", "web/src/core/api.ts:"} {
		if r.code != 0 || !strings.Contains(r.stdout, want) {
			t.Errorf("the usages of route:GET /api/history name no place in %s", want)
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
	// The pass after the edit re-checks internal/cas and what imports it (39 of the host pass's
	// 112 packages), after the go command compiles their export data again: 43 s against the first
	// pass's 133 s on 4 CPUs of a loaded host with a cold build cache, 60 s against 200 s with four
	// busy loops on them. The suite's build cache is shared and warm, so the first pass here may
	// have compiled little and the edit's pass compiles cas's importers: it is held to twice what
	// the first pass took on this machine, never under 2 min (a saturated 4-CPU runner landed the
	// first pass after 2m45s and the edit's not within 2 min). Both walls go to the log.
	editLimit := max(2*time.Minute, 2*landed)
	edited := waitExact(t, e, dir, editLimit)
	t.Logf("exact pass after the edit landed %v after its answer (the first pass: %v; limit %v)",
		edited.Round(time.Millisecond), landed.Round(time.Millisecond), editLimit.Round(time.Second))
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
