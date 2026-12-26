package nodepack

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// The host answers a type-check script that is exactly `tsc --noEmit`, with at most a project;
// anything else runs as the script.
func TestHostCheck(t *testing.T) {
	for _, c := range []struct {
		script  string
		ok      bool
		project string
	}{
		{"tsc --noEmit", true, ""},
		{"tsc --noEmit -p tsconfig.app.json", true, "tsconfig.app.json"},
		{"tsc -p . --noEmit", true, "."},
		{"tsc --project=src --noEmit", true, "src"},
		{"tsc --noEmit=true", true, ""},
		{"tsc", false, ""},                         // emits
		{"tsc -p tsconfig.json", false, ""},        // emits
		{"tsc -b --noEmit", false, ""},             // build mode: references, a builder of its own
		{"tsc --noEmit --watch", false, ""},        // another flag
		{"tsc --noEmit && eslint .", false, ""},    // a chain
		{"vue-tsc --noEmit", false, ""},            // another tool
		{"tsc --noEmit -p a -p b", false, ""},      // two projects
		{"tsc --noEmit -p", false, ""},             // no project after -p
		{"tsc --noEmit -p $CONFIG", false, ""},     // a shell's word
		{"npx tsc --noEmit", false, ""},            // through another runner
		{"tsc --noEmit --pretty false", false, ""}, // another flag
		{"tsc  --noEmit   -p   web/tsconfig.json", true, "web/tsconfig.json"},
	} {
		spec, ok := hostCheck(c.script)
		if ok != c.ok || ok && (spec.Op != "check" || spec.Project != c.project) {
			t.Errorf("%q: %+v %v, want %v project %q", c.script, spec, ok, c.ok, c.project)
		}
	}
}

// describedPack is a pack whose describe was given a cache directory: its TypeScript host is
// written there.
func describedPack(t *testing.T, os string) (*Pack, protocol.Descriptor) {
	t.Helper()
	p := New(Options{Index: StaticIndex{}})
	d, err := p.Host().Describe(context.Background(), protocol.DescribeParams{
		Platform: protocol.Platform{OS: os, Arch: "amd64"}, Cache: &protocol.PackCache{Dir: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	return p, d
}

// With its cache directory the pack declares the host's pool: the member's Node, its heap
// capped at the ceiling jkd sizes, one process per workspace, a death of its heap limit
// recognised; without one, no pool.
func TestTSHostPool(t *testing.T) {
	t.Parallel()
	if d := New(Options{}).Descriptor(); len(d.Workers) != 0 {
		t.Fatalf("a pack with no cache directory declares %+v", d.Workers)
	}
	for _, c := range []struct{ os, node string }{{"linux", "${toolchain}/bin/node"}, {"windows", "${toolchain}/node.exe"}} {
		_, d := describedPack(t, c.os)
		if len(d.Workers) != 1 {
			t.Fatalf("%s: workers %+v", c.os, d.Workers)
		}
		w := d.Workers[0]
		if w.Pool != PoolTS || w.Scope != protocol.ScopeWorkspace || w.Toolchain != Kind || w.Reuse != "warm" || w.IdleMs != tsHostIdle {
			t.Errorf("%s: pool %+v", c.os, w)
		}
		if len(w.Argv) != 4 || w.Argv[0] != c.node || w.Argv[1] != "--max-old-space-size=${memoryMiB}" || w.Argv[2] != "--expose-gc" {
			t.Errorf("%s: argv %q", c.os, w.Argv)
		}
		if b, err := os.ReadFile(w.Argv[3]); err != nil || !strings.Contains(string(b), "const CONTRACT = '"+protocol.ContractVersion+"'") {
			t.Errorf("%s: the host's program at %s: %v", c.os, w.Argv[3], err)
		}
		oom := w.Memory.OutOfMemory
		if w.Memory.DefaultBytes != tsHostCeiling || w.Memory.MinBytes != tsHostMin || oom == nil || !slices.Equal(oom.Lines, []string{"JavaScript heap out of memory"}) ||
			!slices.Equal(oom.Signals, []string{"aborted", "killed"}) || w.Env["GOMEMLIMIT"] != "${memoryMiB}MiB" {
			t.Errorf("%s: memory %+v env %v", c.os, w.Memory, w.Env)
		}
	}
}

// The ceiling is generous and never one the ledger must refuse: 4 GiB, or half a smaller budget,
// at least what Node and the default library need.
func TestTSCeiling(t *testing.T) {
	for _, c := range []struct{ budget, want int64 }{
		{0, 4 << 30},           // no budget said: the most
		{28 << 30, 4 << 30},    // a 32 GiB machine
		{6 << 30, 3 << 30},     // an 8 GiB machine
		{600 << 20, 300 << 20}, // JK_MEMORY_BUDGET=600m
		{300 << 20, 256 << 20}, // never under tsHostMin
	} {
		if got := tsCeiling(c.budget); got != c.want {
			t.Errorf("budget %d MiB: %d MiB, want %d", c.budget>>20, got>>20, c.want>>20)
		}
	}
	p := New(Options{})
	d, err := p.Host().Describe(context.Background(), protocol.DescribeParams{MemoryBudgetBytes: 6 << 30, Cache: &protocol.PackCache{Dir: t.TempDir()}})
	if err != nil || len(d.Workers) != 1 || d.Workers[0].Memory.DefaultBytes != 3<<30 {
		t.Fatalf("described with a 6 GiB budget: %+v %v", d.Workers, err)
	}
}

// The program is written once per release under its digest; a damaged copy is written again.
func TestTSHostScriptIsWrittenOnce(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	a, err := writeTSHost(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, digest := tsHostScript()
	if filepath.Base(filepath.Dir(a)) != digest {
		t.Errorf("written at %s, want under its digest %s", a, digest)
	}
	st, _ := os.Stat(a)
	b, err := writeTSHost(dir)
	if st2, _ := os.Stat(b); err != nil || a != b || !st2.ModTime().Equal(st.ModTime()) {
		t.Errorf("written again: %s %v", b, err)
	}
	if err := os.WriteFile(a, []byte("damaged"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := writeTSHost(dir); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(a); strings.Contains(string(got), "damaged") || strings.Contains(string(got), "__JK_CONTRACT__") {
		t.Errorf("not written again: %.40q", got)
	}
}

// A `tsc --noEmit` type-check runs on the host, keyed by the host's program and not by the
// package manager it no longer runs through, with the member's size as its first reservation;
// another type-check script runs as its script.
func TestTypeCheckOnTheHost(t *testing.T) {
	for _, c := range []struct {
		script string
		spec   string // "" runs the script
	}{
		{"tsc --noEmit", `{"op":"check"}`},
		{"tsc --noEmit -p tsconfig.app.json", `{"op":"check","project":"tsconfig.app.json"}`},
		{"tsc -b --noEmit", ""},
	} {
		dir := t.TempDir()
		files := map[string]string{"package.json": `{"scripts":{"build":"vite build","typecheck":"` + c.script + `"}}`, "package-lock.json": "{}"}
		for i := range 5 {
			files[fmt.Sprintf("src/m%d.ts", i)] = "export {}\n"
		}
		files["node_modules/typescript/lib/typescript.js"] = "" // installed files are not the member's
		write(t, dir, files)
		p, _ := describedPack(t, "linux")
		res := planWith(t, p, dir)
		check := action(res, "web:node:check")
		if check == nil {
			t.Fatalf("%s: no check", c.script)
		}
		if c.spec == "" {
			if check.Run.Exec == nil || check.Run.Worker != nil {
				t.Errorf("%s: runs %+v, want the script", c.script, check.Run)
			}
			continue
		}
		w := check.Run.Worker
		if w == nil || w.Pool != PoolTS || string(w.Spec) != c.spec || check.Run.Exec != nil {
			t.Fatalf("%s: runs %+v, want the host with %s", c.script, check.Run, c.spec)
		}
		_, digest := tsHostScript()
		var keyed []string
		for _, k := range check.Key.Material {
			if k.Value != nil {
				keyed = append(keyed, k.Name+"="+*k.Value)
			}
		}
		if !slices.Equal(keyed, []string{"script=typecheck", "command=" + c.script, "checker=" + digest}) {
			t.Errorf("%s: keyed on %q", c.script, keyed)
		}
		if check.Cost == nil || check.Cost.ReserveBytes != 512<<20+5<<20 || len(check.Cost.Locks) != 1 {
			t.Errorf("%s: cost %+v, want 517 MiB reserved for 5 files and the member's lock", c.script, check.Cost)
		}
	}
}

func planWith(t *testing.T, p *Pack, dir string) protocol.PlanResult {
	t.Helper()
	if _, err := p.memberRead(context.Background(), protocol.MemberReadParams{Member: "web", Dir: dir, Name: "web"}); err != nil {
		t.Fatal(err)
	}
	res, err := p.plan(protocol.PlanParams{Verb: "build", Platform: protocol.Platform{OS: "linux", Arch: "amd64"},
		Members:    []protocol.PlanInput{{Member: "web", Dir: dir}},
		Toolchains: []protocol.BoundToolchain{{Member: "web", Toolchain: "toolchain:node:24.21.0", Home: "/n"}}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// ---- the host itself, on the Node on PATH

// tsHost is a running host: the process and a connection speaking the worker contract to it.
type tsHost struct {
	t      *testing.T
	cmd    *exec.Cmd
	conn   *rpc.Conn
	in     *os.File // its stdin
	stderr *lockedBuf
	n      int
	mu     sync.Mutex
	events map[string][]protocol.WorkerEvent // by exec token
	parts  int                               // the events of the last extract
}

type lockedBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func needNodeOnPath(t *testing.T) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		nodeMissing(t, "no node on PATH")
	}
	return node
}

// nodeMissing skips t for want of Node or the Node seed, and fails it under CI (set on GitHub's
// runners): every CI job that runs these tests has Node and restores a seed made on its own OS
// (ci.yml), so one that skips there has stopped proving anything unseen.
func nodeMissing(t *testing.T, format string, args ...any) {
	t.Helper()
	if os.Getenv("CI") != "" {
		t.Fatalf("CI is set and "+format, args...)
	}
	t.Skipf(format, args...)
}

// startTSHost starts the host's program on the Node on PATH, heap capped at heapMiB, and says
// worker/hello.
func startTSHost(t *testing.T, heapMiB int, env ...string) *tsHost {
	t.Helper()
	node := needNodeOnPath(t)
	script, err := writeTSHost(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := &tsHost{t: t, stderr: &lockedBuf{}, events: map[string][]protocol.WorkerEvent{}}
	h.cmd = exec.Command(node, "--max-old-space-size="+strconv.Itoa(heapMiB), "--expose-gc", script)
	if len(env) > 0 {
		h.cmd.Env = append(os.Environ(), env...)
	}
	h.cmd.Stderr = h.stderr
	// The pipes are the test's own, not StdoutPipe's: Wait closes those while the connection may
	// still read one, and on Windows a close waits for a read pending on the pipe.
	inR, in, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	out, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	h.cmd.Stdin, h.cmd.Stdout = inR, outW
	h.cmd.WaitDelay = tsHostStopWait
	err = h.cmd.Start()
	_ = inR.Close()
	_ = outW.Close()
	if err != nil {
		_ = in.Close()
		_ = out.Close()
		t.Fatal(err)
	}
	mux := rpc.NewMux()
	mux.Register(protocol.MethodWorkerEvent, rpc.Notification(func(_ context.Context, ev protocol.WorkerEvent) {
		h.mu.Lock()
		h.events[ev.Exec] = append(h.events[ev.Exec], ev)
		h.mu.Unlock()
	}))
	mux.Register("worker/report", rpc.Notification(func(context.Context, protocol.WorkerReport) {}))
	h.conn, h.in = rpc.NewConn(out, in, rpc.Options{Handler: mux}), in
	t.Cleanup(func() { h.stop(in) })
	var hello protocol.WorkerHelloResult
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := h.conn.Call(ctx, "worker/hello", protocol.WorkerHelloParams{Contract: protocol.ContractVersion, Pool: PoolTS, Concurrency: 2,
		MemoryBudgetBytes: int64(heapMiB) << 20}, &hello); err != nil {
		t.Fatal(err)
	}
	if hello.Contract != protocol.ContractVersion || hello.PID != h.cmd.Process.Pid || hello.Concurrency != 2 || !strings.HasPrefix(hello.Runtime, "node v") {
		t.Fatalf("hello %+v", hello)
	}
	return h
}

// tsHostStopWait bounds each step of stopping a host in a test.
const tsHostStopWait = 30 * time.Second

// stop ends the host as jkd's stop does, each step bounded: end-of-input on its stdin, on which
// it exits; a kill when it has not within tsHostStopWait; then its stdout reaches its end, and
// only then is the connection closed. The connection is never closed first: on Windows closing
// stdout's read end waits for the read pending on it, and when the cancel that is to end that
// read misses (the read starts just after it) the close waits for a host that, its stdin still
// open, never exits (JK-KKGTF). A step that does not end fails the test, saying what it waited
// on, with the end of the host's stderr. A failed test says how its host ended.
func (h *tsHost) stop(in *os.File) {
	t := h.t
	how, stuck := h.end(in)
	if len(stuck) > 0 {
		t.Errorf("stopping the TypeScript host: %s; the end of its stderr:\n%s", strings.Join(stuck, "; "), tail(h.stderr.String(), 40))
	} else if t.Failed() {
		t.Logf("%s; its stderr:\n%s", how, h.stderr.String())
	}
}

// end is stop's steps: how the host ended (its exit status or signal, and whether it went before it
// was asked to), and the steps that did not end.
func (h *tsHost) end(in *os.File) (how string, stuck []string) {
	when := "the host ended when it was stopped"
	select {
	case <-h.conn.Done():
		when = "the host was gone before it was stopped"
	default:
	}
	go func() { _ = in.Close() }()
	waited := make(chan error, 1)
	go func() { waited <- h.cmd.Wait() }()
	select {
	case <-waited:
	case <-time.After(tsHostStopWait):
		stuck = append(stuck, fmt.Sprintf("the host (pid %d) did not exit within %s of end-of-input on its stdin, so it was killed", h.cmd.Process.Pid, tsHostStopWait))
		_ = h.cmd.Process.Kill()
		select {
		case <-waited:
		case <-time.After(tsHostStopWait):
			stuck = append(stuck, fmt.Sprintf("the killed host's Wait did not return within %s", tsHostStopWait))
		}
	}
	select {
	case <-h.conn.Done():
	case <-time.After(tsHostStopWait):
		stuck = append(stuck, fmt.Sprintf("the host's stdout did not reach its end within %s of it exiting (a process it started holds it?)", tsHostStopWait))
	}
	go func() { _ = h.conn.Close() }()
	if len(stuck) > 0 {
		return when, stuck // Wait may still be writing the state
	}
	return fmt.Sprintf("%s (pid %d: %s)", when, h.cmd.Process.Pid, h.cmd.ProcessState), nil
}

// A host that dies in the middle of a request leaves its exit status for the failure to name: its
// stderr is empty when something else killed it.
func TestTSHostSaysHowItEnded(t *testing.T) {
	t.Parallel()
	h := startTSHost(t, 128)
	if err := h.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := h.conn.Call(context.Background(), "worker/trim", nil, &protocol.WorkerReport{}); err == nil {
		t.Fatal("a killed host answered")
	}
	want := "signal: killed"
	if runtime.GOOS == "windows" {
		want = "exit status 1"
	}
	how, stuck := h.end(h.in)
	if len(stuck) > 0 || !strings.Contains(how, "gone before it was stopped") || !strings.Contains(how, want) {
		t.Errorf("a killed host ended: %q %q, want %q", how, stuck, want)
	}
}

// tail is the last n lines of s.
func tail(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

// check runs a check of the project at dir and returns its result and events.
func (h *tsHost) check(ctx context.Context, dir string, spec string) (protocol.ExecuteResult, []protocol.WorkerEvent, error) {
	h.n++
	exec := "e" + strconv.Itoa(h.n)
	var res protocol.ExecuteResult
	err := h.conn.Call(ctx, "worker/execute", protocol.ExecuteParams{Exec: exec, Action: "web:node:check", Kind: KindCheck, Member: "web",
		Cwd: dir, Spec: json.RawMessage(spec)}, &res)
	h.mu.Lock()
	defer h.mu.Unlock()
	return res, h.events[exec], err
}

func diagnosticsOf(evs []protocol.WorkerEvent) []protocol.Diagnostic {
	var out []protocol.Diagnostic
	for _, e := range evs {
		if e.Type == protocol.WevDiagnostic && e.Diagnostic != nil {
			out = append(out, *e.Diagnostic)
		}
	}
	return out
}

// checkedLine is the host's log line of a check: "check <project>: <n> of <m> files checked
// (<warm|cold>), <e> errors, <t> ms (<exec>)".
var checkedLine = regexp.MustCompile(`check (\S+): (\d+) of (\d+) files checked \((warm|cold)\), \d+ errors, \d+ ms \((\S+)\)`)

// lastChecked is what the host logged of the last check. Its stderr is read apart from its
// answers, so a line may arrive after the answer and after the next check was sent: the line is
// the one naming the last check's execution, not the last one read (JK-5P0NB).
func (h *tsHost) lastChecked() (checked, files int, warm bool) {
	exec := "e" + strconv.Itoa(h.n)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		for _, m := range checkedLine.FindAllStringSubmatch(h.stderr.String(), -1) {
			if m[5] == exec {
				checked, _ = strconv.Atoi(m[2])
				files, _ = strconv.Atoi(m[3])
				return checked, files, m[4] == "warm"
			}
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("the last check (%s) logged nothing:\n%s", exec, h.stderr.String())
		}
	}
}

// lastChecked answers with the line of the last check sent, though the line of the one before
// is read only after it was sent and its own after the answer: stderr is read apart from them.
func TestTSHostLastCheckedIsTheLastChecks(t *testing.T) {
	t.Parallel()
	h := &tsHost{t: t, stderr: &lockedBuf{}, n: 2}
	go func() {
		_, _ = h.stderr.Write([]byte("tshost: check tsconfig.json: 17 of 69 files checked (cold), 0 errors, 1688 ms (e1)\n"))
		time.Sleep(100 * time.Millisecond)
		_, _ = h.stderr.Write([]byte("tshost: check tsconfig.json: 2 of 69 files checked (warm), 2 errors, 48 ms (e2)\n"))
	}()
	if checked, files, warm := h.lastChecked(); checked != 2 || files != 69 || !warm {
		t.Errorf("lastChecked = %d of %d, warm %v; want 2 of 69, warm", checked, files, warm)
	}
}

// The contract without a compiler: hello, a check where none is installed (a located refusal
// naming the remedy), an unknown op, a trim that answers a report, a trim that says memory is
// wanted (the host then asks to be ended), and a shutdown that ends the process.
func TestTSHostContract(t *testing.T) {
	t.Parallel()
	h := startTSHost(t, 128)
	ctx := context.Background()
	dir := t.TempDir()
	write(t, dir, map[string]string{"package.json": `{}`})
	res, evs, err := h.check(ctx, dir, `{"op":"check"}`)
	ds := diagnosticsOf(evs)
	if err != nil || res.Status != "failed" || len(ds) != 1 || ds[0].Code != "node:tshost" || !strings.Contains(ds[0].Message, "no TypeScript compiler is installed") {
		t.Fatalf("a check with no compiler: %+v %v %+v", res, err, ds)
	}
	res, evs, err = h.check(ctx, dir, `{"op":"rename"}`)
	if ds := diagnosticsOf(evs); err != nil || res.Status != "failed" || len(ds) != 1 || !strings.Contains(ds[0].Message, `no op "rename"`) {
		t.Fatalf("an unknown op: %+v %v %+v", res, err, ds)
	}
	var r protocol.WorkerReport
	if err := h.conn.Call(ctx, "worker/trim", nil, &r); err != nil || r.RSSBytes <= 0 || r.HeapLimitBytes <= 0 || r.Retire {
		t.Fatalf("trim: %+v %v", r, err)
	}
	if err := h.conn.Call(ctx, "worker/trim", protocol.TrimParams{MemoryWanted: true}, &r); err != nil || !r.Retire {
		t.Fatalf("trim, memory wanted: %+v %v", r, err)
	}
	var unknown json.RawMessage
	if err := h.conn.Call(ctx, "graph/extract", struct{}{}, &unknown); err == nil {
		t.Error("an unknown method was answered")
	}
	if err := h.conn.Call(ctx, "worker/shutdown", protocol.WorkerShutdownParams{}, &protocol.WorkerShutdownResult{}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- h.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("exit after shutdown: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Error("the host did not exit after worker/shutdown")
	}
}

// ---- with a real TypeScript (the seed's ts6 fixture: JK_E2E_NODE_SEED, packs/node/test-seed.sh)

// tsProject is a project on the seed's TypeScript 6, installed offline, with a generated program
// of n modules: a chain, each module calling the one before; heavy adds a type each module's check
// must compute, so a check takes long enough to cancel.
func tsProject(t *testing.T, n int, heavy bool) string {
	t.Helper()
	return seededProject(t, "ts6", n, heavy)
}

// seededProject is tsProject on the seed's fixture name (ts6: TypeScript 6; ts: TypeScript 7.0,
// the native compiler, and Vitest; vue: TypeScript 6, vue and vue-tsc): a directory of the test's
// own holding the fixture's package.json and lock, a tsconfig.json, the generated modules, and the
// fixture's node_modules as npm ci installs it (seedInstall).
func seededProject(t *testing.T, name string, n int, heavy bool) string {
	t.Helper()
	seed := os.Getenv("JK_E2E_NODE_SEED")
	fixture := filepath.Join(seed, "fixtures", name)
	if seed == "" {
		nodeMissing(t, "no Node seed: JK_E2E_NODE_SEED (packs/node/test-seed.sh)")
	}
	if _, err := os.Stat(filepath.Join(fixture, "package-lock.json")); err != nil {
		nodeMissing(t, "the Node seed has no fixtures/%s: make it again with packs/node/test-seed.sh", name)
	}
	npm, err := exec.LookPath("npm")
	if err != nil {
		nodeMissing(t, "no npm on PATH")
	}
	modules, err := seedInstall(npm, seed, name)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "proj")
	files := map[string]string{
		"tsconfig.json": `{"compilerOptions":{"strict":true,"target":"ES2022","module":"NodeNext","moduleResolution":"NodeNext","types":[]},"include":["src"]}`,
	}
	for _, f := range []string{"package.json", "package-lock.json"} {
		b, err := os.ReadFile(filepath.Join(fixture, f))
		if err != nil {
			t.Fatal(err)
		}
		files[f] = string(b)
	}
	for name, body := range tsModules(n, heavy) {
		files[name] = body
	}
	write(t, dir, files)
	if err := linkTree(modules, filepath.Join(dir, "node_modules")); err != nil {
		t.Fatal(err)
	}
	return dir
}

// seedInstalls are the seed's fixtures as npm ci installs them, each installed once per test
// binary into a directory under root (TestMain removes it) and reached from every project on that
// fixture by hard links (linkTree). An npm ci per project (npm's start, a copy of the npm cache,
// the tree written and, on Windows, scanned file by file by the antivirus) was most of the
// package's time on a hosted Windows runner (JK-GNN6T). The trees are the same bytes npm ci gives
// each project; the projects stay their own directories, and no test writes under node_modules.
// The TestTSHost tests run in parallel: each has its own project, host process and temporary
// directories, and talks to its host over the host's own pipes (TestTSHostFactsNativeAPIThatHangs
// sets an environment variable, so it runs alone).
var seedInstalls struct {
	mu   sync.Mutex
	root string
	by   map[string]*seedTree
}

type seedTree struct {
	once    sync.Once
	modules string
	err     error
}

// seedInstall is the node_modules of the seed's fixture name, installed offline from a copy of
// the seed's npm cache with a private HOME, made on the first call for that fixture.
func seedInstall(npm, seed, name string) (string, error) {
	seedInstalls.mu.Lock()
	if seedInstalls.root == "" {
		root, err := os.MkdirTemp("", "jk-node-seed-")
		if err != nil {
			seedInstalls.mu.Unlock()
			return "", err
		}
		seedInstalls.root, seedInstalls.by = root, map[string]*seedTree{}
	}
	tree := seedInstalls.by[name]
	if tree == nil {
		tree = &seedTree{}
		seedInstalls.by[name] = tree
	}
	root := seedInstalls.root
	seedInstalls.mu.Unlock()
	tree.once.Do(func() {
		base := filepath.Join(root, name)
		dir, home, cache := filepath.Join(base, "proj"), filepath.Join(base, "home"), filepath.Join(base, "npm-cache")
		for _, d := range []string{dir, home} {
			if tree.err = os.MkdirAll(d, 0o755); tree.err != nil {
				return
			}
		}
		for _, f := range []string{"package.json", "package-lock.json"} {
			b, err := os.ReadFile(filepath.Join(seed, "fixtures", name, f))
			if err == nil {
				err = os.WriteFile(filepath.Join(dir, f), b, 0o644)
			}
			if err != nil {
				tree.err = err
				return
			}
		}
		if tree.err = copyTree(filepath.Join(seed, "npm-cache"), cache); tree.err != nil {
			return
		}
		cmd := exec.Command(npm, "ci", "--offline", "--no-audit", "--no-fund")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "npm_config_cache="+cache, "npm_config_update_notifier=false",
			"npm_config_userconfig="+filepath.Join(home, ".npmrc"))
		if out, err := cmd.CombinedOutput(); err != nil {
			tree.err = fmt.Errorf("npm ci of the seed's fixtures/%s: %v\n%s", name, err, out)
			return
		}
		tree.modules = filepath.Join(dir, "node_modules")
	})
	return tree.modules, tree.err
}

func TestMain(m *testing.M) {
	code := m.Run()
	if seedInstalls.root != "" {
		_ = os.RemoveAll(seedInstalls.root)
	}
	os.Exit(code)
}

// tsModules is a generated program of n modules (src/m<i>.ts); see tsProject.
func tsModules(n int, heavy bool) map[string]string {
	files := map[string]string{"src/m0.ts": "export function f0(x: number): number {\n  return x;\n}\n"}
	for i := 1; i < n; i++ {
		body := fmt.Sprintf("import { f%d } from \"./m%d.js\";\n\nexport function f%d(x: number): number {\n  return f%d(x) + %d;\n}\n", i-1, i-1, i, i-1, i)
		if heavy {
			body += fmt.Sprintf("\ntype Up%d<N extends number, A extends unknown[] = []> = A[\"length\"] extends N ? A : Up%d<N, [...A, A[\"length\"]]>;\n"+
				"export type T%d = Up%d<%d>;\nexport const v%d: T%d[\"length\"] = %d;\n", i, i, i, i, 300+i%400, i, i, 300+i%400)
		}
		files[fmt.Sprintf("src/m%d.ts", i)] = body
	}
	return files
}

// copyTree copies the tree at from to to, each file's bytes and permission bits.
func copyTree(from, to string) error { return mirror(from, to, false) }

// linkTree makes the tree at from again at to: directories of its own, each file a hard link to
// from's (a copy where the file system makes none), each symbolic link the same link.
func linkTree(from, to string) error { return mirror(from, to, true) }

func mirror(from, to string, link bool) error {
	return filepath.Walk(from, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		dst := filepath.Join(to, rel)
		switch {
		case info.IsDir():
			return os.MkdirAll(dst, 0o755)
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(target, dst)
		}
		if link && os.Link(p, dst) == nil {
			return nil
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
}

// The project's own TypeScript checks the project, cold, then warm: a check with nothing changed
// checks nothing again, a body edit checks the edited file and what it can affect, not the whole
// program; a type error comes back located, as tsc's exit status; the fix passes, still warm.
func TestTSHostChecksWarm(t *testing.T) {
	t.Parallel()
	dir := tsProject(t, 60, false)
	h := startTSHost(t, 512)
	ctx := context.Background()
	run := func(what string) (protocol.ExecuteResult, []protocol.Diagnostic) {
		t.Helper()
		res, evs, err := h.check(ctx, dir, `{"op":"check"}`)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		return res, diagnosticsOf(evs)
	}
	if res, ds := run("cold"); res.Status != "succeeded" || len(ds) != 0 {
		t.Fatalf("cold: %+v %+v", res, ds)
	}
	coldChecked, files, warm := h.lastChecked()
	if warm || coldChecked < 60 {
		t.Fatalf("cold: %d of %d checked, warm %v", coldChecked, files, warm)
	}
	if res, _ := run("again"); res.Status != "succeeded" {
		t.Fatalf("again: %+v", res)
	}
	if checked, _, warm := h.lastChecked(); !warm || checked != 0 {
		t.Errorf("nothing changed: %d checked again, warm %v", checked, warm)
	}
	m30 := filepath.Join(dir, "src", "m30.ts")
	appendFile(t, m30, "const local = 1;\nvoid local;\n")
	if res, _ := run("body edit"); res.Status != "succeeded" {
		t.Fatalf("body edit: %+v", res)
	}
	if checked, _, warm := h.lastChecked(); !warm || checked == 0 || checked >= coldChecked {
		t.Errorf("a body edit: %d checked of %d cold, warm %v", checked, coldChecked, warm)
	}
	appendFile(t, m30, "export const wrong: string = 30;\n")
	res, ds := run("error")
	if res.Status != "failed" || res.ExitCode == nil || *res.ExitCode != 2 || len(ds) != 1 {
		t.Fatalf("a type error: %+v %+v", res, ds)
	}
	d := ds[0]
	if d.Severity != protocol.SeverityError || d.Code != "tsc" || d.Message != "Type 'number' is not assignable to type 'string'." ||
		d.Location == nil || d.Location.File != m30 || d.Location.Line != 8 || d.Location.Col != 14 || d.Location.EndCol != 19 {
		t.Errorf("the error: %+v at %+v", d, d.Location)
	}
	write(t, filepath.Join(dir, "src"), map[string]string{"m30.ts": strings.Replace(readFile(t, m30), "export const wrong: string = 30;\n", "", 1)})
	if res, ds := run("fixed"); res.Status != "succeeded" || len(ds) != 0 {
		t.Fatalf("fixed: %+v %+v", res, ds)
	}
	if _, _, warm := h.lastChecked(); !warm {
		t.Error("the fix was checked cold")
	}
}

// Idle after its work, the host collects once (giving back the pages a check's or a pass's peak
// took), and not while requests keep coming; on either compiler (the native one's syntax trees and
// fragments are this process's heap too).
func TestTSHostCollectsWhenIdle(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, fixture string }{{"ts6", "ts6"}, {"ts7", "ts"}} {
		t.Run(c.name, func(t *testing.T) { testTSHostCollectsWhenIdle(t, seededProject(t, c.fixture, 20, false)) })
	}
}

func testTSHostCollectsWhenIdle(t *testing.T, dir string) {
	h := startTSHost(t, 512)
	ctx := context.Background()
	collected := func() int { return strings.Count(h.stderr.String(), "tshost: idle: collected") }
	for t0 := time.Now(); time.Since(t0) < 3*time.Second; {
		if res, _, err := h.check(ctx, dir, `{"op":"check"}`); err != nil || res.Status != "succeeded" {
			t.Fatalf("check: %+v %v", res, err)
		}
		if res, err := h.extract(ctx, dir, "src/m0.ts"); err != nil || len(res.Fragments)+len(res.Same) != 1 {
			t.Fatalf("pass: %+v %v", res, err)
		}
	}
	if n := collected(); n != 0 {
		t.Fatalf("%d collections between requests", n)
	}
	for deadline := time.Now().Add(15 * time.Second); collected() == 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no collection when idle:\n%s", h.stderr.String())
		}
	}
}

func appendFile(t *testing.T, p, s string) {
	t.Helper()
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	// A coarse clock (some file systems) must still see the edit.
	later := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(p, later, later)
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A check cancelled mid-way ($/cancel) answers cancelled at once, the host stays up, and the next
// check finishes what the cancelled one left, warm.
func TestTSHostCancelsMidCheck(t *testing.T) {
	t.Parallel()
	dir := tsProject(t, 200, true)
	h := startTSHost(t, 1024)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, _, err := h.check(ctx, dir, `{"op":"check"}`)
		done <- err
	}()
	deadline := time.Now().Add(60 * time.Second)
	for !h.progressed() {
		if time.Now().After(deadline) {
			t.Fatalf("no progress in a minute:\n%s", h.stderr.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("a cancelled check answered as if it ran")
	}
	deadline = time.Now().Add(30 * time.Second)
	for !strings.Contains(h.stderr.String(), "cancelled after") {
		if time.Now().After(deadline) {
			t.Fatalf("the host did not stop the check:\n%s", h.stderr.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	res, _, err := h.check(context.Background(), dir, `{"op":"check"}`)
	if err != nil || res.Status != "succeeded" {
		t.Fatalf("after the cancel: %+v %v", res, err)
	}
	if checked, files, warm := h.lastChecked(); !warm || checked >= files {
		t.Errorf("after the cancel: %d of %d checked, warm %v; want the rest of the cancelled check, warm", checked, files, warm)
	}
}

func (h *tsHost) progressed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, evs := range h.events {
		for _, e := range evs {
			if e.Type == protocol.WevProgress && e.Done != nil && *e.Done > 0 && *e.Done < e.Total {
				return true
			}
		}
	}
	return false
}

// A TypeScript without a JavaScript API (7.0, the native compiler) is run as tsc for each check:
// the same verdict and located errors, no warmth (7.1's API is where that goes).
func TestTSHostChecksWithTheNativeCompiler(t *testing.T) {
	t.Parallel()
	dir := seededProject(t, "ts", 20, false)
	plat := map[string]string{"windows": "win32"}[runtime.GOOS]
	if plat == "" {
		plat = runtime.GOOS
	}
	arch := map[string]string{"amd64": "x64"}[runtime.GOARCH]
	if arch == "" {
		arch = runtime.GOARCH
	}
	if native := "typescript-" + plat + "-" + arch; !dirHas(filepath.Join(dir, "node_modules", "@typescript", native)) {
		nodeMissing(t, "the seed's npm cache has no @typescript/%s: it holds the native compiler of the machine that made it", native)
	}
	h := startTSHost(t, 256)
	ctx := context.Background()
	res, evs, err := h.check(ctx, dir, `{"op":"check"}`)
	if err != nil || res.Status != "succeeded" || len(diagnosticsOf(evs)) != 0 {
		t.Fatalf("clean: %+v %v %+v", res, err, diagnosticsOf(evs))
	}
	// The host's stderr is read apart from its answers: wait for the check's line.
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(h.stderr.String(), "(the native compiler)"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("not run as the native tsc:\n%s", h.stderr.String())
		}
	}
	m5 := filepath.Join(dir, "src", "m5.ts")
	appendFile(t, m5, "export const wrong: string = 5;\n")
	res, evs, err = h.check(ctx, dir, `{"op":"check"}`)
	ds := diagnosticsOf(evs)
	if err != nil || res.Status != "failed" || res.ExitCode == nil || *res.ExitCode == 0 || len(ds) != 1 {
		t.Fatalf("a type error: %+v %v %+v", res, err, ds)
	}
	if d := ds[0]; d.Code != "tsc" || d.Severity != protocol.SeverityError || !strings.Contains(d.Message, "not assignable to type 'string'") ||
		d.Location == nil || d.Location.File != m5 || d.Location.Line != 6 || d.Location.Col != 14 {
		t.Errorf("the error: %+v at %+v", d, d.Location)
	}
}

func dirHas(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
