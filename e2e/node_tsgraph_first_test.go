package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
)

// tsUsagesOfTotal asks for the uses of total() in a tsGraphProject: whether the answer is from
// the exact tier with the namespace use bound, its summary record, and what jk printed.
func tsUsagesOfTotal(t *testing.T, e *env, dir string) (exact bool, sum map[string]any, out string) {
	t.Helper()
	r, recs := jsonlRecords(t, e, dir, 0, "code", "usages", "total")
	const total = "ts . . . `src/shapes`/total()."
	bound := false
	for _, rec := range recs {
		switch rec["type"] {
		case "graph-site":
			if rec["target"] == total && fmt.Sprintf("%v:%v", rec["file"], rec["line"]) == "src/use.ts:8" && rec["grade"] == "bound" {
				bound = true
			}
		case "graph-usages":
			sum = rec
		}
	}
	return sum != nil && sum["tier"] != "syntactic" && bound, sum, r.stdout
}

// tsExactTotal fails t unless the uses of total() are answered from the exact tier.
func tsExactTotal(t *testing.T, e *env, dir, when string) {
	t.Helper()
	if exact, sum, out := tsUsagesOfTotal(t, e, dir); !exact {
		t.Fatalf("%s: the answer is not exact (summary %v):\n%s\n%s", when, sum, out, e.jkdLogTail())
	}
}

// tsExactSoon asks for the uses of total() until the answer is exact, as an agent told to ask
// again does: no answer on the way may say the pass failed. It returns how long the exact
// answer took from the first question.
func tsExactSoon(t *testing.T, e *env, dir, when string) time.Duration {
	t.Helper()
	start := time.Now()
	for {
		exact, sum, out := tsUsagesOfTotal(t, e, dir)
		if note := fmt.Sprint(sum["note"]); strings.Contains(note, "failed") || strings.Contains(note, "not bound") {
			t.Fatalf("%s: the exact pass failed: %s\n%s", when, note, e.jkdLogTail())
		}
		if exact {
			return time.Since(start)
		}
		if time.Since(start) > 2*time.Minute {
			t.Fatalf("%s: no exact answer after 2 minutes:\n%s\n%s", when, out, e.jkdLogTail())
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// npmCI installs dir's node_modules from the seed's cache with npm itself, as a project a person
// cloned and installed is before jk ever ran on it.
func npmCI(t *testing.T, e *env, dir string) {
	t.Helper()
	if r := e.run(dir, nil, "npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund"); r.code != 0 {
		t.Fatalf("npm ci: %s", r)
	}
}

// A graph question before any build, on a fresh home and daemon, gets the exact tier of a
// TypeScript package: the pass resolves its Node as a build would (here from PATH), not only
// through what an earlier plan bound, and the first question waits for that pass (the answer's
// bound, graphsvc.DefaultAnswerWait), so its own answer is exact (JK-7Y9NK). How long the answer
// waits is graphsvc's to prove (TestAnswerWait); whether the pass lands inside it is the
// machine's: on a loaded 4-core runner Node's start and TypeScript's first check of the package
// took past the bound, and past the next question's bound too (CI run 49419575797: 3.1 s, then
// still running at 5.5 s). So a first answer that is not exact must name the pass, running, the
// member's first, not failed; every question after it, as an agent told to ask again asks, names
// the same pass until it lands, and the answer once it has is exact. The pass must land within
// firstPassLimit.
func TestNodeTSGraphExactBeforeAnyBuild(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := tsGraphProject(t, seed, "first")
	npmCI(t, e, dir)
	start := time.Now()
	exact, sum, out := tsUsagesOfTotal(t, e, dir)
	wall := time.Since(start).Round(time.Millisecond)
	if exact {
		t.Logf("the first question answered exact in %v", wall)
	} else {
		if !runningFirstPass(sum) {
			t.Fatalf("the first question, before any build: the answer is neither exact nor beside its running pass (summary %v):\n%s\n%s", sum, out, e.jkdLogTail())
		}
		t.Logf("the first question answered in %v beside its running pass (%v): the pass outlasted the wait", wall, sum["passes"])
		limit := firstPassLimit(runtime.NumCPU())
		for asked := 1; ; asked++ {
			exact, sum, out = tsUsagesOfTotal(t, e, dir)
			if exact {
				t.Logf("question %d answered exact, %v after the first", asked+1, time.Since(start).Round(time.Millisecond))
				break
			}
			if !runningFirstPass(sum) {
				t.Fatalf("question %d after a first answer that named its running pass: the answer is neither exact nor beside that pass (summary %v):\n%s\n%s", asked+1, sum, out, e.jkdLogTail())
			}
			if waited := time.Since(start); waited > limit {
				t.Fatalf("the first exact pass did not land in %v (limit %v on %d CPUs, load %s): %v\n%s", waited.Round(time.Millisecond), limit, runtime.NumCPU(), loadNow(), sum["passes"], e.jkdLogTail())
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	tsExactTotal(t, e, dir, "a question after it")
}

// firstPassLimit is how long a small TypeScript package's first exact pass on a fresh daemon may
// take on a machine of cpus, counted from the first question: Node's start and TypeScript's first
// check of the package, under 1 s on an idle workstation and past 5.5 s on the CI runner's 4 slower
// vCPUs beside the suite's other tests. 60 s on 4, less with more CPUs as the harness gives the
// suite's slots by CPUs (generalSlotsFor), never under 20 s.
func firstPassLimit(cpus int) time.Duration {
	return max(20*time.Second, 240*time.Second/time.Duration(max(cpus, 1)))
}

// runningFirstPass reports whether an answer's summary names member .'s first exact pass, running
// or about to (a busy machine's first index alone may take as long as the answer waits, and the
// pass starts after it), and says to ask again (no failure).
func runningFirstPass(sum map[string]any) bool {
	passes, _ := sum["passes"].([]any)
	if len(passes) != 1 {
		return false
	}
	p, _ := passes[0].(map[string]any)
	note := fmt.Sprint(sum["note"])
	return p["member"] == "." && p["first"] == true &&
		(p["running"] == true || strings.Contains(note, "exact pass starting")) &&
		strings.Contains(note, "ask again") && !strings.Contains(note, "failed")
}

// jk code status --refresh before any build, on a fresh home and daemon, starts an exact pass of
// a TypeScript package that lands, as a question does (JK-7Y9NK).
func TestNodeTSGraphStatusRefreshBeforeAnyBuild(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := tsGraphProject(t, seed, "status")
	npmCI(t, e, dir)
	r := e.jk(dir, "code", "status", "--refresh")
	if r.code != 0 || strings.Contains(r.stdout+r.stderr, "failed") || strings.Contains(r.stdout+r.stderr, "not bound") {
		t.Fatalf("code status --refresh: %s\n%s", r, e.jkdLogTail())
	}
	tsExactSoon(t, e, dir, "a question after the status refresh")
}

// A build of a workspace that is not graph-active, then a cache hit of its type-check under a new
// daemon, then a question: the exact facts come from the pass, whatever the check's record held
// (JK-7Y9NK).
func TestNodeTSGraphExactAfterCachedBuild(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := tsGraphProject(t, seed, "cached")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
	}
	e.stopDaemon()
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("second build: %s\n%s", r, e.jkdLogTail())
	}
	tsExactTotal(t, e, dir, "a question after a cached build")
	e.stopDaemon()
	tsExactTotal(t, e, dir, "a question on a fresh daemon after the builds")
}

// A TypeScript package whose compiler fails on it says so: an import chain of 13,000 modules
// overflows TypeScript 6's stack (tsc's too), so the pass a question starts fails, and the answer
// and jk code status say it failed, why, and what shows it outside jk, rather than answering
// name-only with no reason while the status said "Tier exact" (JK-1X0FS). Nothing changed, so
// questions after it do not run the doomed pass again nor tell the agent to ask again: every
// answer leads with the failure and says what runs it again, and jk code status agrees.
func TestNodeTSGraphCompilerFailureSaysWhy(t *testing.T) {
	if testing.Short() {
		t.Skip("13,000 modules: -short skips it")
	}
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := tsHostProject(t, seed, "deep", 13000, false)
	npmCI(t, e, dir)
	const why = "TypeScript 6.0.3's compiler failed on this project (RangeError: Maximum call stack size exceeded in "
	ask := func() map[string]any {
		t.Helper()
		_, recs := jsonlRecords(t, e, dir, 0, "code", "usages", "f0")
		var sum map[string]any
		for _, rec := range recs {
			if rec["type"] == "graph-usages" {
				sum = rec
			}
		}
		return sum
	}
	// failed is an answer after the failure: it leads with it, says why and what shows it, and
	// that only a change runs the pass again, never to ask again.
	failed := func(what string, sum map[string]any) {
		t.Helper()
		note := fmt.Sprint(sum["note"])
		if sum["tier"] != "syntactic" || !strings.HasPrefix(note, "tier syntactic: the type-checked pass failed (below)") ||
			!strings.Contains(note, "the exact pass of member . failed (node: "+why) || !strings.Contains(note, "`tsc --noEmit` there shows whether it fails on its own") ||
			!strings.Contains(note, "asking again changes nothing") || strings.Contains(note, "ask again") || sum["passes"] != nil {
			t.Fatalf("%s: tier %v, passes %v, note %q\n%s", what, sum["tier"], sum["passes"], note, e.jkdLogTail())
		}
	}
	// The first question answers once the syntactic index of the 13,000 files is done: 2 s here,
	// 131 s on a loaded Windows runner (CI run 49419575797), which is not the pass's time. The pass
	// is held to its limit from that answer on.
	began := time.Now()
	sum := ask()
	var start time.Time
	if r := e.jk(dir, "-O", "jsonl", "code", "status"); r.code == 0 {
		st := summaryOf(t, r, "graph-status")
		t.Logf("the first answer came in %v; the first index took %vms (%v files; load %s)", time.Since(began).Round(time.Millisecond), st["indexMs"], st["files"], loadNow())
	}
	for start = time.Now(); ; sum = ask() {
		if strings.Contains(fmt.Sprint(sum["note"]), "failed") {
			failed("the answer after the failed pass", sum)
			break
		}
		if time.Since(start) > 2*time.Minute {
			t.Fatalf("no answer said the pass failed 2 minutes after the first answer (last: %v)\n%s", sum, e.jkdLogTail())
		}
		time.Sleep(500 * time.Millisecond)
	}
	// However long after it (a loaded runner's questions took over 30 s each), a question on the
	// same files runs no pass and says the same.
	failed("a question after it", ask())
	failed("another question after it", ask())
	log, _ := os.ReadFile(transport.Paths(e.home).Log)
	var passes []string
	for line := range strings.Lines(string(log)) {
		if strings.Contains(line, "graph: exact pass") {
			passes = append(passes, line)
		}
	}
	if len(passes) != 1 {
		t.Fatalf("questions on unchanged files ran the failing pass again (%d passes logged):\n%s", len(passes), strings.Join(passes, ""))
	}
	r := e.jk(dir, "code", "status", "--no-ansi")
	flat := strings.Join(strings.Fields(r.stdout), " ")
	if r.code != 0 || !strings.Contains(flat, "Tier syntactic") || !strings.Contains(flat, "Member .: syntactic only (exact pass failed: node: "+why) ||
		!strings.Contains(flat, "; it runs again when the files or settings change or a build passes)") {
		t.Fatalf("code status: %s", r)
	}
}

// A TypeScript package whose exact answer passes the framing's 64 MiB line bound (about 6,500
// files as dense as typeorm's), question first on a fresh home and daemon, becomes exact: the host
// sends its fragments in parts (fragments events) ahead of the result. Before, the answer was one
// line, which jkd's reader cut into pieces that were not JSON, and the pass waited for ever while
// every answer said "ask again shortly" (JK-1X0FS).
//
// Opt-in, as it takes a minute and over a gigabyte: JK_E2E_TS_LARGE is the module count (9000
// modules of 16 functions each answer 73 MiB; 7000, 57 MiB). TestExactPassAnswerPastTheLineBound
// (internal/pack) and TestTSHostFactsInPieces (packs/node) prove the parts at the suite's sizes.
func TestNodeTSGraphLargeExact(t *testing.T) {
	n, _ := strconv.Atoi(os.Getenv("JK_E2E_TS_LARGE"))
	if n <= 0 {
		t.Skip("opt-in: JK_E2E_TS_LARGE is the module count (9000 pass the 64 MiB bound)")
	}
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := tsHostProject(t, seed, "large", 1, false)
	writeTSTree(t, dir, n, 16)
	npmCI(t, e, dir)
	start := time.Now()
	for {
		_, recs := jsonlRecords(t, e, dir, 0, "code", "usages", "f0_0")
		var sum map[string]any
		for _, rec := range recs {
			if rec["type"] == "graph-usages" {
				sum = rec
			}
		}
		if note := fmt.Sprint(sum["note"]); strings.Contains(note, "failed") {
			t.Fatalf("the exact pass failed: %s\n%s", note, e.jkdLogTail())
		}
		if sum != nil && sum["tier"] == "exact" {
			break
		}
		if time.Since(start) > 10*time.Minute {
			t.Fatalf("no exact answer after 10 minutes (last: %v)\n%s", sum, e.jkdLogTail())
		}
		time.Sleep(2 * time.Second)
	}
	t.Logf("%d modules: the first exact answer %v after the first question", n, time.Since(start).Round(100*time.Millisecond))
}

// writeTSTree writes n modules under dir/src as a binary tree of imports (m<i> imports m<(i-1)/2>,
// so no chain is deeper than log2 n), each with k functions calling its parent's.
func writeTSTree(t *testing.T, dir string, n, k int) {
	t.Helper()
	_ = os.RemoveAll(filepath.Join(dir, "src"))
	for i := range n {
		var b strings.Builder
		p := (i - 1) / 2
		if i > 0 {
			fmt.Fprintf(&b, "import { ")
			for j := range k {
				fmt.Fprintf(&b, "%sf%d_%d", map[bool]string{true: "", false: ", "}[j == 0], p, j)
			}
			fmt.Fprintf(&b, " } from \"./m%d.js\";\n\n", p)
		}
		for j := range k {
			body := "x"
			if i > 0 {
				body = fmt.Sprintf("f%d_%d(x) + %d", p, j, i)
			}
			fmt.Fprintf(&b, "export function f%d_%d(x: number): number {\n  return %s;\n}\n", i, j, body)
		}
		writeFile(t, filepath.Join(dir, "src", fmt.Sprintf("m%d.ts", i)), b.String())
	}
}
