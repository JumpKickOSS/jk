//go:build bench && linux

package e2e

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/protocol"
)

// TestJavaFactsCost measures what the exact graph facts the compile emits (report jk:graph) cost
// the build, and what they save the graph: jk's tree built through jkd, the same sequence with
// the facts on and off (JK_GRAPH_FACTS=0: every report empty, the compile as before), each in a
// fresh home. Run it under the self-host lock (flock -o /var/tmp/jkd-selfhost.lock go test -tags bench …). Per step the wall, the daemon tree's CPU and its peak by
// class (the rtSampler of the runtime-hosts bench). After the cold build, the first graph question
// (the index: with the facts the code parse of every compiled file is skipped), then the jkd
// process settled; after the ABI edit, the refresh a question makes.
//
// Opt-in: JK_E2E_FACTSBENCH=1 (JK_E2E_FACTSBENCH_MODES, default "on,off", in that order; the tree
// as for TestSelfHostJavaTree). Figures go to the log as table rows (e2e/BENCH.md).
func TestJavaFactsCost(t *testing.T) {
	if os.Getenv("JK_E2E_FACTSBENCH") != "1" {
		t.Skip("measurement: set JK_E2E_FACTSBENCH=1")
	}
	alone(t) // one mode at a time: its walls and peaks are the figures
	src := rtSource(t)
	modes := strings.Split(cmpOr(os.Getenv("JK_E2E_FACTSBENCH_MODES"), "on,off"), ",")
	t.Logf("| facts | step | wall | daemon tree CPU | peak RSS, tree | by class: peak sum (count, largest) | load |")
	for i, mode := range modes {
		t.Run(fmt.Sprintf("%d-%s", i, mode), func(t *testing.T) { factsCostRun(t, src, mode) })
	}
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func factsCostRun(t *testing.T, src, mode string) {
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		s, missing := javatest.SeedLock(t, dir, filepath.Join(src, "jk-lock.toml"))
		if len(missing) > 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("%d packages the tree's lock names are not on this machine", len(missing))
		}
		return s
	})
	if mode == "off" {
		e.vars = append(e.vars, "JK_GRAPH_FACTS=0")
	}
	tree := filepath.Join(t.TempDir(), "jk")
	copySource(t, src, tree)
	jkdForm(t, tree)
	lockTree(t, e, tree)
	root := func() int { return transport.ReadPID(transport.Paths(e.home)) }
	classify := func(pid, root int, argv []string) string {
		if pid == root {
			return "jkd"
		}
		return javaMain(argv)
	}
	step := func(name string, args ...string) result {
		t.Helper()
		load := loadAvg()
		s := newRTSampler(root, classify)
		stop := make(chan struct{})
		anonFile := make(chan [2]int64, 1)
		go func() { // jkd's own peak, anonymous (heap, stacks) apart from file-backed (mapped snapshots)
			var most [2]int64
			tick := time.NewTicker(100 * time.Millisecond)
			defer tick.Stop()
			for {
				a, f := rssSplit(root())
				most[0], most[1] = max(most[0], a), max(most[1], f)
				select {
				case <-stop:
					anonFile <- most
					return
				case <-tick.C:
				}
			}
		}()
		r := e.jk(tree, args...)
		peak, cpu, _, classes := s.done()
		close(stop)
		af := <-anonFile
		t.Logf("| %s | %s | %.1f s | %.0f s | %d MiB | %s; jkd anon %d, file %d MiB | %s |", mode, name, r.wall.Seconds(), cpu.Seconds(), peak>>20, classes, af[0]>>20, af[1]>>20, strings.Fields(load)[0])
		return r
	}
	build := []string{"-O", "jsonl", "build", "-S"}
	if r := step("cold build", build...); r.code != 0 {
		t.Fatalf("cold build: %s", errorLines(r.stdout+r.stderr))
	}
	var size int64
	var reports int
	for _, b := range e.graphReports() {
		size += int64(len(b))
		reports++
	}
	t.Logf("%s: %d graph reports, %d MiB", mode, reports, size>>20)
	r := step("first graph question (index)", "code", "usages", "Hashing.sha256Hex")
	if r.code != 0 {
		t.Fatalf("code usages: %s", r)
	}
	t.Logf("%s: %s", mode, firstLines(r.stdout, 4))
	time.Sleep(10 * time.Second)
	t.Logf("%s: jkd settled 10 s after the question: %d MiB", mode, rssOf(root())>>20)
	if r := step("warm no-op", build...); r.code != 0 {
		t.Fatalf("no-op: %s", tail(r.stdout, 20))
	}
	hashing := filepath.Join(tree, rtHashing)
	b, err := os.ReadFile(hashing)
	if err != nil {
		t.Fatal(err)
	}
	write(t, hashing, strings.Replace(string(b), "return ", "return  ", 1))
	if r := step("body edit", build...); r.code != 0 {
		t.Fatalf("body edit: %s", tail(r.stdout, 20))
	} else {
		t.Logf("%s: body edit steps run: %s", mode, ranSteps(t, r.stdout))
	}
	// The edited source's facts: every report line for it, with the digest it was read from.
	if now, err := os.ReadFile(hashing); err == nil {
		sum := sha256.Sum256(now)
		t.Logf("%s: Hashing.java is sha256:%x", mode, sum)
	}
	for task, b := range e.graphReports() {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.Contains(l, "host/Hashing.java\"") {
				i := max(0, strings.Index(l, `"digest":"`))
				t.Logf("%s: report %s holds Hashing.java at %.80s", mode, task, l[i:])
			}
		}
	}
	reportLines := func() map[string]bool {
		out := map[string]bool{}
		for _, b := range e.graphReports() {
			for _, l := range strings.Split(string(b), "\n") {
				out[l] = true
			}
		}
		return out
	}
	before := reportLines()
	i := strings.LastIndex(string(b), "}")
	write(t, hashing, string(b[:i])+"    public static int jkdSelfHostProbe() {\n        return 1;\n    }\n}\n")
	if r := step("ABI edit", build...); r.code != 0 {
		t.Fatalf("ABI edit: %s", tail(r.stdout, 20))
	}
	changedLines := 0
	for l := range reportLines() {
		if !before[l] {
			changedLines++
		}
	}
	t.Logf("%s: the ABI edit changed %d report lines of %d", mode, changedLines, len(before))
	if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.Contains(l, "fact reports read") || strings.Contains(l, "graph: refreshed") {
				t.Logf("%s: jkd log: %s", mode, l)
			}
		}
	}
	r = step("graph question after the ABI edit", "code", "usages", "Hashing.sha256Hex")
	if r.code != 0 {
		t.Fatalf("code usages: %s", r)
	}
	t.Logf("%s: %s", mode, firstLines(r.stdout, 4))
	if keep := os.Getenv("JK_E2E_FACTSBENCH_LOG"); keep != "" {
		if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
			_ = os.WriteFile(keep+"-"+mode+".log", b, 0o644)
		}
	}
	stopAndWait(t, e)
}

func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = append(lines[:n], "…", lines[len(lines)-1])
	}
	return strings.Join(lines, " / ")
}

// errorLines are the lines of -O jsonl output that carry an error, else its tail.
func errorLines(out string) string {
	var keep []string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, `"severity":"error"`) || strings.Contains(l, `"status":"failed"`) {
			keep = append(keep, l)
		}
	}
	if len(keep) == 0 {
		return tail(out, 30)
	}
	return strings.Join(keep, "\n")
}

// ranSteps is the steps a -O jsonl build ran (not cached), with their status.
func ranSteps(t *testing.T, out string) string {
	var ran []string
	for k, v := range stepStatuses(t, out) {
		if v != "cached" {
			ran = append(ran, k+"="+v)
		}
	}
	slices.Sort(ran)
	return strings.Join(ran, ", ")
}

// TestJavaTestsExactCost measures the background test compile on jk's tree: after a cold
// build -S, the first graph question (which starts it), a build -S asked for while it runs (it
// must not wait for it), and how long until the graph is exact, with jkd's and the tree's peaks.
// The tree's peak while the tests turn exact is graph.tests-exact.tree-peak (e2e/perf-budgets.toml;
// the bench fails over it, as over jkd's own). Its like-for-like reference is a cold build that
// compiles the tests and runs none, in a fresh home with no graph (JK_E2E_TESTSEXACT_REF=1, after
// the rest): logged beside it, not held. With JK_E2E_QUIET_LOAD each cold build waits for a
// 1-minute load under it. Opt-in: JK_E2E_TESTSEXACT=1 (the tree as for
// TestSelfHostJavaTree); run it under the self-host lock (flock -o /var/tmp/jkd-selfhost.lock go
// test -tags bench …).
func TestJavaTestsExactCost(t *testing.T) {
	if os.Getenv("JK_E2E_TESTSEXACT") != "1" {
		t.Skip("measurement: set JK_E2E_TESTSEXACT=1")
	}
	src := rtSource(t)
	e, tree := treeHome(t, src)
	root := func() int { return transport.ReadPID(transport.Paths(e.home)) }
	classify := func(pid, root int, argv []string) string {
		if pid == root {
			return "jkd"
		}
		return javaMain(argv)
	}
	if w := os.Getenv("JK_TEST_COMPILE_WORKERS"); w != "" {
		e.vars = append(e.vars, "JK_TEST_COMPILE_WORKERS="+w) // the background compile's actions at once
	}
	quietLoad(t)
	cs := newRTSampler(root, classify)
	if r := e.jk(tree, "-O", "jsonl", "build", "-S"); r.code != 0 {
		t.Fatalf("cold build: %s", errorLines(r.stdout+r.stderr))
	}
	if peak, cpu, _, classes := cs.done(); true {
		t.Logf("cold build -S: tree peak %d MiB (at it: %s), CPU %.0f s (%s); load %s", peak>>20, cs.peakShares(), cpu.Seconds(), classes, strings.Fields(loadAvg())[0])
	}
	if os.Getenv("JK_E2E_TESTSEXACT_CANCEL") == "1" {
		// A user's build with tests cancelled 15 s in (as the background compile is when a build
		// arrives), then built again: does the restart compile?
		cmd := exec.Command(filepath.Join(bin, exe("jk")), "build", "-m", "server/engine")
		cmd.Dir, cmd.Env = tree, e.vars
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(15 * time.Second)
		_ = cmd.Process.Signal(os.Interrupt)
		_ = cmd.Wait()
		r := e.jk(tree, "-O", "jsonl", "build", "-m", "server/engine")
		t.Logf("after a cancelled build, build -m server/engine: exit %d, %.1f s: %s", r.code, r.wall.Seconds(), firstLines(errorLines(r.stdout+r.stderr), 6))
		stopAndWait(t, e)
		return
	}
	if probe := os.Getenv("JK_E2E_TESTSEXACT_PROBE"); probe != "" {
		// A comparison: the same members built by the CLI before any question (tests run).
		r := e.jk(tree, append([]string{"-O", "jsonl"}, strings.Fields(probe)...)...)
		t.Logf("probe %q: exit %d, %.1f s: %s", probe, r.code, r.wall.Seconds(), firstLines(errorLines(r.stdout+r.stderr), 6))
	}
	s := newRTSampler(root, classify)
	mem := sampleJkdMem(root)
	recorded := map[string]float64{}
	start := time.Now()
	ask := func() (map[string]any, result) {
		r := e.jk(tree, "-O", "jsonl", "code", "usages", "Hashing.sha256Hex(Path)")
		return summaryOf(t, r, "graph-usages"), r
	}
	sum, r := ask()
	t.Logf("first question: %.1f s (load %s); note: %s", r.wall.Seconds(), strings.Fields(loadAvg())[0], firstLines(fmt.Sprint(sum["note"]), 3))
	if os.Getenv("JK_E2E_TESTSEXACT_ALONE") != "1" {
		time.Sleep(15 * time.Second)
		b := e.jk(tree, "-O", "jsonl", "build", "-S")
		t.Logf("build -S beside the background compile: %.1f s, exit %d (load %s)", b.wall.Seconds(), b.code, strings.Fields(loadAvg())[0])
	}
	// The answer turns exact with the last test source: its coverage counts every file of its
	// language without exact facts that could hold a use (graph/query.scopedCoverage), so the
	// members it touches, compiled first, bind its sites sooner but cannot make it exact sooner.
	own := time.Duration(0)
	if sum["tier"] == "exact" {
		own = time.Since(start)
	}
	said, quiet := "", time.Time{}
wait:
	for time.Since(start) < 15*time.Minute {
		time.Sleep(2 * time.Second)
		sum, r = ask()
		if now := fmt.Sprintf("%v %v: %v", sum["tier"], sum["complete"], sum["note"]); now != said {
			said = now // each change of what the answer says, for where its wait goes
			t.Logf("at %.1f s: tier %s", time.Since(start).Seconds(), firstLines(now, 3))
		}
		if own == 0 && sum["tier"] == "exact" {
			own = time.Since(start)
			t.Logf("the question's answer exact after %.1f s (load %s): %s", own.Seconds(), strings.Fields(loadAvg())[0], firstLines(r.stdout, 1))
		}
		// Exact, or no compile running for 10 s: the graph reads the last build's reports a moment
		// after its note stops saying it compiles, so that alone ended the wait while still mixed.
		if sum["tier"] == "exact" {
			break
		}
		switch {
		case strings.Contains(fmt.Sprint(sum["note"]), "compiling the tests"):
			quiet = time.Time{}
		case quiet.IsZero():
			quiet = time.Now()
		case time.Since(quiet) > 10*time.Second:
			break wait
		}
	}
	peak, cpu, _, classes := s.done()
	lastAsked := time.Now()
	t.Logf("exact after %.0f s: tier %v complete %v; daemon tree CPU %.0f s, peak %d MiB (at it: %s; by class: %s); load %s", time.Since(start).Seconds(), sum["tier"], sum["complete"], cpu.Seconds(), peak>>20, s.peakShares(), classes, strings.Fields(loadAvg())[0])
	if sum["tier"] == "exact" { // a run that never turned exact measured a shorter window
		treePeak := float64(peak >> 20)
		metric(t, "graph.tests-exact.tree-peak", treePeak, "MiB")
		recorded["graph.tests-exact.tree-peak"] = treePeak
	} else {
		t.Errorf("the graph never turned exact (tier %v): no tree peak recorded", sum["tier"])
	}
	t.Logf("while the tests turn exact: %s", mem.done(t, "graph.tests-exact", recorded))
	// Idle with the graph loaded: past the quiet drop (15 s after the last question), before the
	// idle unload (2 minutes), the linker held.
	t.Logf("with the graph loaded, the last question: %s", jkdIdle(t, root, "graph.tests-exact", lastAsked, 20*time.Second, 90*time.Second, recorded))
	graphMemGate(t, recorded)
	t.Logf("last answer: %s; note: %s", firstLines(r.stdout, 2), firstLines(fmt.Sprint(sum["note"]), 4))
	if h := e.jk(tree, "history", "-n", "8"); h.code == 0 {
		t.Logf("history:\n%s", h.stdout)
	}
	if h := e.jk(tree, "results"); h.code == 0 {
		t.Logf("last results:\n%s", firstLines(h.stdout, 40))
	}
	if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.Contains(l, "background test compile") || strings.Contains(l, "no build compiles") {
				t.Logf("jkd log: %s", l)
			}
		}
	}
	stopAndWait(t, e)
	if out := os.Getenv("JK_E2E_TESTSEXACT_LOG"); out != "" { // jkd's whole log, for its steps' timings
		if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
			_ = os.WriteFile(out, b, 0o644)
		}
	}
	if os.Getenv("JK_E2E_TESTSEXACT_REF") == "1" {
		testCompilingColdBuild(t, src)
	}
}

// quietLoad waits, up to 30 minutes, for the machine's 1-minute load to fall under
// JK_E2E_QUIET_LOAD (unset: it does not wait), so that each cold build of a series starts as
// quiet as the others.
func quietLoad(t *testing.T) {
	t.Helper()
	var under float64
	if _, err := fmt.Sscan(os.Getenv("JK_E2E_QUIET_LOAD"), &under); err != nil || under <= 0 {
		return
	}
	start := time.Now()
	for {
		var now float64
		fmt.Sscan(loadAvg(), &now)
		if now < under {
			t.Logf("load %.2f after %.0f s waiting for under %.1f", now, time.Since(start).Seconds(), under)
			return
		}
		if time.Since(start) > 30*time.Minute {
			t.Fatalf("the 1-minute load stayed at or over %.1f for 30 minutes (now %.2f)", under, now)
		}
		time.Sleep(5 * time.Second)
	}
}

// treeHome is a fresh private home and stores seeded from src's lock, and a copy of src in this
// jk's form, locked.
func treeHome(t *testing.T, src string) (*env, string) {
	t.Helper()
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		s, missing := javatest.SeedLock(t, dir, filepath.Join(src, "jk-lock.toml"))
		if len(missing) > 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("%d packages the tree's lock names are not on this machine", len(missing))
		}
		return s
	})
	tree := filepath.Join(t.TempDir(), "jk")
	copySource(t, src, tree)
	jkdForm(t, tree)
	lockTree(t, e, tree)
	return e, tree
}

// testStageKinds are the Java pack's step kinds of the test stage (its descriptor's): a build that
// skips them compiles the tests and runs none, as jkd's background test compile asks.
var testStageKinds = []string{"java:test", "java:coverage"}

// testCompilingColdBuild is the tests-exact peak's like-for-like reference: in a fresh home, a
// cold build of the tree that compiles main and test sources and runs no test, and no graph
// question. No verb asks for that (build -S compiles no tests; build runs them), so it is
// submitted as jkd's background compile submits its own: a build skipping the test stage's kinds.
func testCompilingColdBuild(t *testing.T, src string) {
	t.Helper()
	e, tree := treeHome(t, src)
	root := func() int { return transport.ReadPID(transport.Paths(e.home)) }
	classify := func(pid, root int, argv []string) string {
		if pid == root {
			return "jkd"
		}
		return javaMain(argv)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	conn, _, err := transport.Dial(ctx, transport.DialOptions{Home: e.home, Purpose: protocol.PurposeConnect, Version: "0.0.0-dev"})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	env := map[string]string{}
	for _, kv := range e.vars {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			env[k] = v
		}
	}
	quietLoad(t)
	load := strings.Fields(loadAvg())[0]
	s := newRTSampler(root, classify)
	start := time.Now()
	var out protocol.JobOutcome
	err = conn.Call(ctx, "job/submit", protocol.SubmitParams{Origin: "e2e", Verb: "build", Dir: tree, Trigger: "cli", Env: env, FailedCasesOnly: true,
		Build: &protocol.BuildRequest{SkipKinds: testStageKinds}}, &out)
	wall := time.Since(start)
	peak, cpu, _, classes := s.done()
	if err != nil || out.Status != protocol.JobSucceeded {
		t.Fatalf("cold build compiling the tests: %v, status %s, %d errors (%s)", err, out.Status, out.Errors, out.DetailsPath)
	}
	t.Logf("cold build compiling the tests (no test run, no graph): %.1f s, tree peak %d MiB (at it: %s), CPU %.0f s (%s); load %s at its start",
		wall.Seconds(), peak>>20, s.peakShares(), cpu.Seconds(), classes, load)
	stopAndWait(t, e)
}

// TestJavaRenameOnTree renames a method used across jk's tree through jkd's MCP rename tool and
// logs what it did and cost: after a cold build -S, Hashing.sha256Hex(Path) (about 260 files use
// it) to sha256HexOf. Opt-in: JK_E2E_RENAMEBENCH=1 (the tree as for TestSelfHostJavaTree); run it
// under the self-host lock. JK_E2E_RENAME_LOG=<file> keeps jkd's log, JK_E2E_RENAME_PHASES=<file>
// its phases (JK_PHASES), JK_E2E_RENAME_DIFF=<dir> each rename's edits, JK_E2E_RENAME_DETAILS=<dir>
// every build's details transcript.
func TestJavaRenameOnTree(t *testing.T) {
	if os.Getenv("JK_E2E_RENAMEBENCH") != "1" {
		t.Skip("measurement: set JK_E2E_RENAMEBENCH=1")
	}
	src := rtSource(t)
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		s, missing := javatest.SeedLock(t, dir, filepath.Join(src, "jk-lock.toml"))
		if len(missing) > 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("%d packages the tree's lock names are not on this machine", len(missing))
		}
		return s
	})
	tree := filepath.Join(t.TempDir(), "jk")
	copySource(t, src, tree)
	jkdForm(t, tree)
	if p := os.Getenv("JK_E2E_RENAME_PHASES"); p != "" {
		e.vars = append(e.vars, "JK_PHASES="+p) // where each step's wall goes (internal/phases), jkd's too
	}
	lockTree(t, e, tree)
	rtGitInit(t, tree, e.vars) // the edits each rename makes, counted by git
	coldStart := time.Now()
	if r := e.jk(tree, "-O", "jsonl", "build", "-S"); r.code != 0 {
		t.Fatalf("cold build: %s", errorLines(r.stdout+r.stderr))
	}
	t.Logf("cold build -S: %v (load %s)", time.Since(coldStart).Round(100*time.Millisecond), strings.Fields(loadAvg())[0])
	root := func() int { return transport.ReadPID(transport.Paths(e.home)) }
	classify := func(pid, root int, argv []string) string {
		if pid == root {
			return "jkd"
		}
		return javaMain(argv)
	}
	for _, args := range shipSteps {
		s := newRTSampler(root, classify)
		load := strings.Fields(loadAvg())[0]
		start := time.Now()
		r := e.jk(tree, args...)
		wall := time.Since(start)
		peak, cpu, _, classes := s.done()
		t.Logf("| jkd: jk %s | %.1f s | %.0f CPU-s | %d MiB | %s | load %s | exit %d |", strings.Join(args, " "), wall.Seconds(), cpu.Seconds(), peak>>20, classes, load, r.code)
		t.Logf("output: %s", tail(r.stdout+r.stderr, 6))
	}
	gitShortstat(t, tree, e.vars)
	recorded := map[string]float64{}
	c := e.mcp(tree)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	for _, step := range renameSteps {
		s := newRTSampler(root, classify)
		var mem *jkdMemSampler
		if step == renameSteps[0] {
			mem = sampleJkdMem(root)
		}
		load := strings.Fields(loadAvg())[0]
		start := time.Now()
		out, isErr := c.tool("rename", map[string]any{"address": step.address, "to": step.to, "dir": tree, "check": false})
		wall := time.Since(start)
		peak, cpu, _, classes := s.done()
		t.Logf("| jkd: rename %s → %s | %.1f s | %.0f CPU-s | %d MiB | %s | load %s | error %v | %s |", step.address, step.to, wall.Seconds(), cpu.Seconds(), peak>>20, classes, load, isErr, gitShortstatAs(t, tree, e.vars, "jkd-"+step.to))
		t.Logf("answer: %s", firstLines(out, 8))
		if isErr { // a refusal's wall is no rename's (main logged one as a timing from 2026-11-29 to 12-05)
			t.Errorf("rename %s refused: %s", step.address, firstLines(out, 3))
		}
		if step == renameSteps[0] && !isErr {
			metric(t, "rename.wide.wall", wall.Seconds(), "s") // e2e/perf-budgets.toml
			// The rename's refresh after its check build lands in the seconds after it returns.
			time.Sleep(5 * time.Second)
			t.Logf("the wide rename and 5 s after it: %s", mem.done(t, "rename.wide", recorded))
			t.Logf("with the graph loaded, the rename: %s", jkdIdle(t, root, "rename.wide", start.Add(wall), 20*time.Second, 90*time.Second, recorded))
		} else if mem != nil {
			mem.abandon()
		}
		for i, l := range strings.Split(strings.TrimSpace(out), "\n") {
			if i >= 8 && (strings.Contains(l, "Checked by") || strings.HasPrefix(l, "Not done")) {
				t.Logf("answer: %s", l)
			}
		}
	}
	// Whether the tree still compiles after both, as the Java-only jk's run checks it.
	after := time.Now()
	r := e.jk(tree, "-O", "jsonl", "build", "-S")
	t.Logf("build -S after both renames: %v, exit %d", time.Since(after).Round(100*time.Millisecond), r.code)
	if r.code != 0 {
		t.Errorf("the tree does not build after the renames: %s", errorLines(r.stdout+r.stderr))
	}
	graphMemGate(t, recorded)
	if dir := os.Getenv("JK_E2E_RENAME_DETAILS"); dir != "" { // every build's transcript: what each action compiled
		_ = os.MkdirAll(dir, 0o755)
		for b := 1; b <= 20; b++ {
			r := e.jk(tree, "-O", "jsonl", "details", "-b", strconv.Itoa(b), "-n", "100000", "-t", "*")
			if r.code != 0 {
				break
			}
			_ = os.WriteFile(filepath.Join(dir, "build-"+strconv.Itoa(b)+".jsonl"), []byte(r.stdout), 0o644)
		}
	}
	stopAndWait(t, e)
	if out := os.Getenv("JK_E2E_RENAME_LOG"); out != "" { // jkd's log, for what each rename built
		if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
			_ = os.WriteFile(out, b, 0o644)
		}
	}
}

// graphReports are the graph reports the home's cache keeps, by task (pack.ReportTask), each the
// last one its action's runs stored.
func (e *env) graphReports() map[string][]byte {
	e.t.Helper()
	out := map[string][]byte{}
	store, err := cas.Open(filepath.Join(e.home, "cache", "cas"))
	if err != nil {
		return out
	}
	c, err := action.New(filepath.Join(e.home, "cache", "actions"), store)
	if err != nil {
		return out
	}
	ents, _ := os.ReadDir(filepath.Join(e.home, "cache", "actions", "tasks"))
	for _, ent := range ents {
		task, err := url.PathUnescape(ent.Name())
		if err != nil || !pack.IsReportTask(task) {
			continue
		}
		k, ok, err := c.PointerOf(task)
		if err != nil || !ok {
			continue
		}
		rc, _, err := pack.OpenReport(context.Background(), c, k, false)
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		out[task] = b
	}
	return out
}
