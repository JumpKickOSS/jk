package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
)

// The node pack's TypeScript host (packs/node/tshost): a Node process per workspace that jkd
// starts for a `tsc --noEmit` type-check, keeps warm between builds, trims, idles out, starts
// again after a death, and runs again on twice the heap after a death of its heap limit. These
// tests read what it did from jkd's log: the worker's start line and the host's own line per
// check ("check tsconfig.json: <n> of <m> files checked (warm|cold)").

// tsHostSeed is the Node seed when it has the TypeScript 6 fixture (packs/node/test-seed.sh), or
// a skip.
func tsHostSeed(t *testing.T) string {
	t.Helper()
	needNode(t)
	seed := nodeSeed(t)
	if !fileExists(filepath.Join(seed, "fixtures", "ts6", "package-lock.json")) {
		nodeMissing(t, "the Node seed has no fixtures/ts6 (TypeScript 6): make it again with packs/node/test-seed.sh")
	}
	return seed
}

// tsHostEnv is an env whose npm installs offline from the seed's cache.
func tsHostEnv(t *testing.T, seed string, vars ...string) *env {
	t.Helper()
	e := newEnv(t)
	cache := filepath.Join(t.TempDir(), "npm-cache")
	copyTree(t, filepath.Join(seed, "npm-cache"), cache)
	e.vars = append(e.vars, "npm_config_cache="+cache, "npm_config_offline=true")
	e.vars = append(e.vars, vars...)
	return e
}

// tsHostProject writes a TypeScript package named name on the seed's TypeScript 6 whose only
// script is `typecheck: tsc --noEmit`, with n generated modules (src/m<i>.ts, a chain of calls);
// heavy gives each module a type its check must compute (more than 256 MiB of heap at 400 modules).
func tsHostProject(t *testing.T, seed, name string, n int, heavy bool) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	fixture := filepath.Join(seed, "fixtures", "ts6")
	writeFile(t, filepath.Join(dir, "package-lock.json"), strings.Replace(read(t, filepath.Join(fixture, "package-lock.json")), "ts6-fixture", name, -1))
	writeFile(t, filepath.Join(dir, "package.json"), strings.Replace(strings.Replace(read(t, filepath.Join(fixture, "package.json")), "ts6-fixture", name, 1),
		`"private": true,`, `"private": true,
  "scripts": { "typecheck": "tsc --noEmit" },`, 1))
	writeFile(t, filepath.Join(dir, "tsconfig.json"), `{
  "compilerOptions": { "strict": true, "target": "es2022", "module": "nodenext", "moduleResolution": "nodenext", "types": [] },
  "include": ["src"]
}
`)
	writeTSModules(t, dir, n, heavy)
	return dir
}

func writeTSModules(t *testing.T, dir string, n int, heavy bool) {
	t.Helper()
	_ = os.RemoveAll(filepath.Join(dir, "src"))
	writeFile(t, filepath.Join(dir, "src", "m0.ts"), "export function f0(x: number): number {\n  return x;\n}\n")
	for i := 1; i < n; i++ {
		body := fmt.Sprintf("import { f%d } from \"./m%d.js\";\n\nexport function f%d(x: number): number {\n  return f%d(x) + %d;\n}\n", i-1, i-1, i, i-1, i)
		if heavy {
			k := 300 + i%400
			body += fmt.Sprintf("\ntype Up%d<N extends number, A extends unknown[] = []> = A[\"length\"] extends N ? A : Up%d<N, [...A, A[\"length\"]]>;\n"+
				"export type T%d = Up%d<%d>;\nexport const v%d: T%d[\"length\"] = %d;\n", i, i, i, i, k, i, i, k)
		}
		writeFile(t, filepath.Join(dir, "src", fmt.Sprintf("m%d.ts", i)), body)
	}
}

// tsHostStart is one start of a TypeScript host in jkd's log.
type tsHostStart struct {
	workspace string // the label's workspace: its root's base name
	pid       int
}

// tsHostCheck is one check the host logged.
type tsHostCheck struct {
	workspace   string
	checked, of int
	warm        bool
	errors      int
}

var (
	tsStartRe = regexp.MustCompile(`worker node/ts \(([^)]+)\) started \(pid (\d+)\)`)
	tsCheckRe = regexp.MustCompile(`worker node/ts \(([^)]+)\): tshost: check \S+: (\d+) of (\d+) files checked \((warm|cold)\), (\d+) errors`)
)

// tsHostLog is what jkd's log says of the TypeScript hosts so far.
func (e *env) tsHostLog() (starts []tsHostStart, checks []tsHostCheck) {
	e.t.Helper()
	b, _ := os.ReadFile(transport.Paths(e.home).Log)
	for _, line := range strings.Split(string(b), "\n") {
		if m := tsStartRe.FindStringSubmatch(line); m != nil {
			pid, _ := strconv.Atoi(m[2])
			starts = append(starts, tsHostStart{workspace: m[1], pid: pid})
		}
		if m := tsCheckRe.FindStringSubmatch(line); m != nil {
			c := tsHostCheck{workspace: m[1], warm: m[4] == "warm"}
			c.checked, _ = strconv.Atoi(m[2])
			c.of, _ = strconv.Atoi(m[3])
			c.errors, _ = strconv.Atoi(m[5])
			checks = append(checks, c)
		}
	}
	return starts, checks
}

// tsHostLogWith is tsHostLog once it has n checks: jkd logs a host's line as it reads it, which
// may be after the build that asked for the check has ended. It fails the test after 10 s.
func (e *env) tsHostLogWith(n int) (starts []tsHostStart, checks []tsHostCheck) {
	e.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if starts, checks = e.tsHostLog(); len(checks) >= n {
			return starts, checks
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("jkd logged %d checks, want %d:\n%s", len(checks), n, e.jkdLogTail())
		}
	}
}

// proven is a refactoring's output as it reads when the TypeScript host was warm. A machine short of
// memory has jkd ask the host for what it keeps, the errors before the change among it: the proof
// then holds as much and says "no new error", which is right only when jkd's log has the request.
func (e *env) proven(stdout string) string {
	b, _ := os.ReadFile(transport.Paths(e.home).Log)
	return provenWarm(stdout, string(b))
}

func provenWarm(stdout, log string) string {
	if !strings.Contains(log, " gave back what it keeps warm, memory pressure ") {
		return stdout
	}
	return strings.ReplaceAll(stdout, "no new error: the TypeScript host checked again", "the project type-checks: the TypeScript host checked again")
}

func TestProvenWarm(t *testing.T) {
	const cold, warm = "Checked by JumpKick: no new error: the TypeScript host checked again the 2 files", "Checked by JumpKick: the project type-checks: the TypeScript host checked again the 2 files"
	const pressure = `{"msg":"node host gave back what it keeps warm, memory pressure warn: 90 MB resident"}`
	for name, c := range map[string]struct{ stdout, log, want string }{
		"warm":                           {warm, "", warm},
		"cold with no reason in the log": {cold, `{"msg":"node host gave back what it keeps warm, idle: 90 MB resident"}`, cold},
		"cold after memory pressure":     {cold, pressure, warm},
		"another answer":                 {"Not done", pressure, "Not done"},
	} {
		if got := provenWarm(c.stdout, c.log); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func (e *env) jkdLogTail() string {
	b, _ := os.ReadFile(transport.Paths(e.home).Log)
	return tail(string(b), 40)
}

// Started on demand by the first check, reused by the next: a body edit is checked warm, only
// what it can affect; a build with nothing changed starts nothing and checks nothing (the cache
// answers); a host killed between builds is started again by the next check; a host that dies
// in the middle of a check costs that check one replay on a fresh host, a warning, and the build
// is green.
func TestNodeTSHostLifecycle(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := tsHostProject(t, seed, "app", 40, false)

	build := func(what string) {
		t.Helper()
		r := e.jk(dir, "build", "-O", "jsonl")
		if st := stepStatuses(t, r.stdout); r.code != 0 || st[". node:check"] != "succeeded" {
			t.Fatalf("%s: exit %d, steps %v\n%s\njkd log:\n%s", what, r.code, st, r, e.jkdLogTail())
		}
	}
	build("cold")
	starts, checks := e.tsHostLogWith(1)
	if len(starts) != 1 || len(checks) != 1 || checks[0].warm || checks[0].checked < 40 || starts[0].workspace != "app" {
		t.Fatalf("the first build: starts %v, checks %v", starts, checks)
	}
	first := starts[0].pid

	appendTo(t, filepath.Join(dir, "src", "m20.ts"), "const local = 1;\nvoid local;\n")
	build("a body edit")
	starts, checks = e.tsHostLogWith(2)
	last := checks[len(checks)-1]
	if len(starts) != 1 || len(checks) != 2 || !last.warm || last.checked == 0 || last.checked >= checks[0].checked {
		t.Fatalf("a body edit: starts %v, checks %v; want the one host, warm, fewer files checked than cold", starts, checks)
	}

	r := e.jk(dir, "build", "-O", "jsonl")
	if st := stepStatuses(t, r.stdout); r.code != 0 || st[". node:check"] != "cached" {
		t.Fatalf("nothing changed: exit %d, steps %v", r.code, st)
	}
	if starts, checks = e.tsHostLogWith(2); len(starts) != 1 || len(checks) != 2 {
		t.Fatalf("nothing changed: starts %v, checks %v; want no check", starts, checks)
	}

	// Killed between builds: the next check starts a fresh host, cold.
	if p, err := os.FindProcess(first); err == nil {
		_ = p.Kill()
	}
	time.Sleep(300 * time.Millisecond)
	appendTo(t, filepath.Join(dir, "src", "m21.ts"), "const local = 2;\nvoid local;\n")
	build("after a kill")
	starts, checks = e.tsHostLogWith(3)
	if len(starts) != 2 || starts[1].pid == first || checks[len(checks)-1].warm {
		t.Fatalf("after a kill: starts %v, checks %v; want a second host, checking cold", starts, checks)
	}

	// Ended in the middle of a check (a signal that is not the one the kernel's OOM killer sends,
	// which is a death of memory): the check runs again once on a fresh host.
	if runtime.GOOS == "windows" {
		return // Windows has no signal but kill; the pack's own test covers the replay there
	}
	writeTSModules(t, dir, 300, true)
	second := starts[1].pid
	done := make(chan result, 1)
	go func() { done <- e.jk(dir, "build", "-O", "jsonl") }()
	waitFor(t, 2*time.Minute, "the check to start", func() bool { return hostBusy(e) })
	time.Sleep(500 * time.Millisecond) // into the check's files
	if p, err := os.FindProcess(second); err == nil {
		_ = p.Signal(syscall.SIGTERM)
	}
	r = <-done
	replayed := false
	for _, rec := range recordsOf(events(t, r.stdout), "diagnostic") {
		d := jobj(rec["diagnostic"])
		if d["code"] == "core:worker-replay" && d["severity"] == "warning" && strings.Contains(fmt.Sprint(d["message"]), "worker node/ts (app)") &&
			strings.Contains(fmt.Sprint(d["message"]), "ran it again on a fresh worker") {
			replayed = true
		}
	}
	if st := stepStatuses(t, r.stdout); r.code != 0 || st[". node:check"] != "succeeded" || !replayed {
		t.Fatalf("killed mid-check: exit %d, steps %v, replay said %v\n%s\njkd log:\n%s", r.code, st, replayed, r, e.jkdLogTail())
	}
	if starts, _ = e.tsHostLog(); len(starts) != 3 {
		t.Errorf("killed mid-check: starts %v, want a third host", starts)
	}
}

// hostBusy says whether jkd reports a busy worker.
func hostBusy(e *env) bool {
	st := e.daemonStatus()
	return st.Workers != nil && st.Workers.Busy > 0
}

// interruptWhen runs jk and interrupts it (as ^C does) once ready says so.
func (e *env) interruptWhen(dir string, ready func() bool, args ...string) result {
	e.t.Helper()
	cmd := exec.Command(filepath.Join(bin, exe("jk")), args...)
	cmd.Dir = dir
	cmd.Env = append([]string{}, e.vars...)
	if err := e.checkEnv(cmd.Env); err != nil {
		e.t.Fatalf("jk %v: %v", args, err)
	}
	var out, errb strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errb
	t0 := time.Now()
	unlock := dieWithTest(cmd)
	err := cmd.Start()
	unlock()
	if err != nil {
		e.t.Fatalf("jk %v: %v", args, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	deadline := time.Now().Add(2 * time.Minute)
	for err == nil {
		select {
		case err = <-done:
			e.t.Fatalf("jk %v ended before it was interrupted: %v\n%s%s", args, err, out.String(), errb.String())
		case <-time.After(50 * time.Millisecond):
		}
		if ready() {
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			e.t.Fatalf("jk %v: never ready to interrupt", args)
		}
	}
	_ = cmd.Process.Signal(os.Interrupt)
	select {
	case err = <-done:
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		err = <-done
	}
	reg.noteDaemon(e.home)
	r := result{stdout: out.String(), stderr: errb.String(), wall: time.Since(t0)}
	if ee, ok := err.(*exec.ExitError); ok {
		r.code = ee.ExitCode()
	}
	return r
}

func waitFor(t *testing.T, d time.Duration, what string, ok func() bool, why ...func() string) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			msg := fmt.Sprintf("waited %s for %s", d, what)
			for _, w := range why {
				msg += "\n" + w()
			}
			t.Fatal(msg)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Idle past its idle-out (JK_PACK_HOST_IDLE_MS here; ten minutes by default) the host exits; the
// next check starts another.
func TestNodeTSHostIdlesOut(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed, "JK_PACK_HOST_IDLE_MS=1500")
	dir := tsHostProject(t, seed, "app", 10, false)
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	waitFor(t, time.Minute, "the host to idle out", func() bool {
		st := e.daemonStatus()
		return st.Workers == nil || st.Workers.Busy+st.Workers.Idle == 0
	})
	appendTo(t, filepath.Join(dir, "src", "m5.ts"), "const local = 1;\nvoid local;\n")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build after the idle-out: %s", r)
	}
	if starts, checks := e.tsHostLogWith(2); len(starts) != 2 || len(checks) != 2 || checks[1].warm {
		t.Fatalf("after the idle-out: starts %v, checks %v; want a second host, cold", starts, checks)
	}
}

// A host that dies of its heap limit (--max-old-space-size at its ceiling: 256 MiB, the least,
// under the 512 MiB budget here) runs the check again on twice the heap, a warning; the ceiling that worked is where the
// next host starts, with no death.
func TestNodeTSHostHeapLimitRetry(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed, "JK_MEMORY_BUDGET=512m")
	dir := tsHostProject(t, seed, "app", 400, true)
	r := e.jk(dir, "build", "-O", "jsonl")
	var retries []string
	for _, rec := range recordsOf(events(t, r.stdout), "diagnostic") {
		if d := jobj(rec["diagnostic"]); d["code"] == "core:memory-retry" {
			retries = append(retries, fmt.Sprint(d["message"]))
		}
	}
	want := "worker node/ts (app) ran out of memory at 256 MiB running .:node:check; ran it again at 512 MiB (retry 1 of 3)"
	if st := stepStatuses(t, r.stdout); r.code != 0 || st[". node:check"] != "succeeded" || !slices.Equal(retries, []string{want}) {
		t.Fatalf("exit %d, steps %v, retries %q, want %q\n%s\njkd log:\n%s", r.code, st, retries, want, r, e.jkdLogTail())
	}
	// The next daemon's host starts at 512 MiB: no death this time.
	e.stopDaemon()
	appendTo(t, filepath.Join(dir, "src", "m7.ts"), "const local = 1;\nvoid local;\n")
	r = e.jk(dir, "build", "-O", "jsonl")
	if st := stepStatuses(t, r.stdout); r.code != 0 || st[". node:check"] != "succeeded" {
		t.Fatalf("the next build: exit %d, steps %v\n%s", r.code, st, r)
	}
	for _, rec := range recordsOf(events(t, r.stdout), "diagnostic") {
		if d := jobj(rec["diagnostic"]); d["code"] == "core:memory-retry" {
			t.Errorf("the next build retried again: %v", d["message"])
		}
	}
	b, _ := os.ReadFile(transport.Paths(e.home).Log)
	if !regexp.MustCompile(`worker node/ts \(app\) started \(pid \d+\): \d+ of \d+ slots offered at 512 MiB`).Match(b) {
		t.Errorf("the next host did not start at 512 MiB:\n%s", e.jkdLogTail())
	}
}

// A build interrupted while its check runs cancels the check on the host ($/cancel): the host
// stops it and stays up, and the next build's check runs on it, warm.
func TestNodeTSHostCancelledCheckKeepsTheHost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("jk is interrupted by a signal here; the host's own test cancels a check on every platform")
	}
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := tsHostProject(t, seed, "app", 10, false)
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	writeTSModules(t, dir, 300, true)
	// Once a worker is busy: nothing waits between its lease and the check's worker/execute, and
	// the host builds the program and checks the first file at one go (seconds here) before it
	// reads its input again, so the cancel finds the check running. An interrupt at the check's
	// first progress instead raced the check's end: the files after the first took 30 ms on a
	// Mac, and the check finished before it read the cancel.
	r := e.interruptWhen(dir, func() bool { return hostBusy(e) }, "build", "-O", "jsonl")
	if r.code == 0 {
		t.Fatalf("the interrupted build passed: %s", r)
	}
	waitFor(t, time.Minute, "the host to stop the check", func() bool {
		b, _ := os.ReadFile(transport.Paths(e.home).Log)
		return strings.Contains(string(b), "tshost: check tsconfig.json: cancelled after")
	}, func() string { return fmt.Sprintf("the interrupted build: %s\njkd log:\n%s", r, e.jkdLogTail()) })
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("the build after: %s\njkd log:\n%s", r, e.jkdLogTail())
	}
	starts, checks := e.tsHostLogWith(2)
	// On a machine short of memory jkd asks the host for what it keeps warm, and says so.
	b, _ := os.ReadFile(transport.Paths(e.home).Log)
	gaveBack := strings.Contains(string(b), "worker node/ts (app) gave back what it keeps warm")
	if len(starts) != 1 || !checks[len(checks)-1].warm && !gaveBack {
		t.Fatalf("after the cancel: starts %v, checks %v; want the one host, warm; jkd log:\n%s", starts, checks, e.jkdLogTail())
	}
}

// Two workspaces get a host each, each reused by its own next check.
func TestNodeTSHostPerWorkspace(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	a := tsHostProject(t, seed, "alpha", 10, false)
	b := tsHostProject(t, seed, "beta", 10, false)
	for round := range 2 {
		for _, dir := range []string{a, b} {
			appendTo(t, filepath.Join(dir, "src", "m3.ts"), fmt.Sprintf("const local%d = 1;\nvoid local%d;\n", round, round))
			if r := e.jk(dir, "build"); r.code != 0 {
				t.Fatalf("round %d, %s: %s", round, filepath.Base(dir), r)
			}
		}
	}
	starts, checks := e.tsHostLogWith(4)
	byWS := map[string]int{}
	for _, s := range starts {
		byWS[s.workspace]++
	}
	// On a machine short of memory jkd ends idle hosts, or has them give back what they keep warm.
	if b, _ := os.ReadFile(transport.Paths(e.home).Log); strings.Contains(string(b), "memory pressure ") {
		t.Skip("jkd ended or trimmed an idle host for want of memory, as its log says")
	}
	if len(starts) != 2 || byWS["alpha"] != 1 || byWS["beta"] != 1 || starts[0].pid == starts[1].pid {
		t.Fatalf("starts %v, want one host per workspace; jkd log:\n%s", starts, e.jkdLogTail())
	}
	warm := map[string]int{}
	for _, c := range checks {
		if c.warm {
			warm[c.workspace]++
		}
	}
	if warm["alpha"] != 1 || warm["beta"] != 1 {
		t.Fatalf("checks %v, want each workspace's second check warm on its own host; jkd log:\n%s", checks, e.jkdLogTail())
	}
	if st := e.daemonStatus(); st.Workers == nil || st.Workers.Idle != 2 {
		t.Errorf("workers %+v, want two idle hosts", st.Workers)
	}
}

// A type-check's errors are jk diagnostics, each at its file, line and column: what a person sees
// at a terminal and in plain output is pinned (testdata/golden/node-tshost-errors.txt), and an
// agent's -O jsonl records, jk-results.md and the details transcript carry every one in full.
func TestNodeTSHostDiagnostics(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := tsHostProject(t, seed, "app", 4, false)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	writeFile(t, filepath.Join(dir, "src", "bad.ts"), `import { f3 } from "./m3.js";

export const n: number = f3("four");

interface Shape { kind: "circle"; radius: number }
export const s: Shape = { kind: "square", radius: 1 };
`)
	// Install once per mode, unrecorded: the recorded runs show the check alone.
	for _, m := range humanModes {
		if r := e.run(dir, m.extra, filepath.Join(bin, exe("jk")), "build"); r.code != 1 {
			t.Fatalf("build (%s): want exit 1: %s", m.name, r)
		}
	}
	var g *golden
	if runtime.GOOS != "windows" {
		g = newGolden(t, e, "node-tshost-errors", "APP="+dir)
		g.run(dir, humanModes, "build")
		g.check()
	}

	r, recs := jsonlRecords(t, e, dir, 1, "build")
	type want struct {
		line, col, endCol int
		message           string
	}
	wants := []want{
		{3, 29, 35, "Argument of type 'string' is not assignable to parameter of type 'number'."},
		{6, 27, 31, "Type '\"square\"' is not assignable to type '\"circle\"'."},
	}
	var got []want
	for _, rec := range recordsOf(recs, "diagnostic") {
		d := jobj(rec["diagnostic"])
		if d["code"] != "tsc" {
			continue
		}
		loc := jobj(d["location"])
		if d["severity"] != "error" || loc["file"] != "src/bad.ts" || rec["member"] != "." || rec["step"] != "node:check" {
			t.Errorf("a diagnostic record: %v", rec)
		}
		got = append(got, want{int(jnum(loc["line"])), int(jnum(loc["col"])), int(jnum(loc["endCol"])), fmt.Sprint(d["message"])})
	}
	if !slices.Equal(got, wants) {
		t.Errorf("-O jsonl's tsc diagnostics:\n got %v\nwant %v\n%s", got, wants, r.stdout)
	}
	if st := stepStatuses(t, r.stdout); st[". node:check"] != "failed" {
		t.Errorf("steps %v, want node:check failed", st)
	}
	var outcome map[string]any
	for _, rec := range recordsOf(recs, "job-finished") {
		outcome = jobj(rec["outcome"])
	}
	for _, p := range []string{fmt.Sprint(outcome["resultsPath"]), fmt.Sprint(outcome["detailsPath"])} {
		text := read(t, p)
		for _, w := range wants {
			msg := w.message
			if strings.HasSuffix(p, ".jsonl") {
				b, _ := json.Marshal(msg)
				msg = strings.Trim(string(b), `"`)
			}
			if !strings.Contains(text, msg) || !strings.Contains(text, "bad.ts") {
				t.Errorf("%s lacks %q:\n%s", filepath.Base(p), msg, tail(text, 30))
			}
		}
	}
}
