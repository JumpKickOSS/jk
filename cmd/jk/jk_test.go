package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/protocol/validate"
)

// fakeDaemon serves the client contract over an in-memory pipe.
type fakeDaemon struct {
	t         *testing.T
	mu        sync.Mutex
	dials     int
	running   bool
	submits   []protocol.SubmitParams
	cancels   []protocol.CancelParams
	shutdowns []protocol.ShutdownParams
	envAnswer protocol.EnvAskResult
	// drainJobs is how many jobs a drain shutdown reports running.
	drainJobs int
	// linger is how many more times the daemon's process is seen alive once it answered a stop
	// (-1: it never exits); lingering is called each time.
	linger    int
	lingering func()
	// controls records job/suspend and job/resume, in order.
	controls []string
	// submit, when set, serves job/submit; else the build-stream transcript is replayed.
	submit func(ctx context.Context, req *rpc.Request, p protocol.SubmitParams) (any, error)
	// setups records agents/setup calls; agentChanges is what each answers it changed.
	setups       []protocol.AgentsSetupParams
	agentChanges []protocol.AgentsFileChange
	// progress is sent as daemon/progress notifications before agents/setup and the methods of
	// answers answer (a fetch made on a request's behalf).
	progress []protocol.ProgressParams
	// deps records deps/tree and deps/why calls.
	deps  []protocol.DepsParams
	conns []*rpc.Conn
	// agentNotes are the notes agents/setup answers with.
	agentNotes []string
	// agentWarnings are the warnings agents/setup answers with (a removal that is not whole).
	agentWarnings []string
	// answers, when set, answers every method the fake does not serve: the method's entry, else
	// an empty object.
	answers map[string]any
	// asked holds, by method, the last params answers served.
	asked map[string]json.RawMessage
}

var hello = &protocol.HelloResult{Version: version, PID: 4242, StartedAt: 1_767_225_600_000, BuildID: "abcdef0123456789"}

// alive stands in for the daemon's process: alive while it serves, and linger times after.
func (f *fakeDaemon) alive(proc.Owner) bool {
	f.mu.Lock()
	if f.running {
		f.mu.Unlock()
		return true
	}
	if f.linger == 0 {
		f.mu.Unlock()
		return false
	}
	if f.linger > 0 {
		f.linger--
	}
	hook := f.lingering
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	return true
}

func (f *fakeDaemon) dial(ctx context.Context, r DialRequest) (Daemon, *protocol.HelloResult, error) {
	f.mu.Lock()
	f.dials++
	if !f.running {
		if !r.Spawn {
			f.mu.Unlock()
			return nil, nil, ErrNotRunning
		}
		f.running = true
	}
	f.mu.Unlock()
	cr, dw := io.Pipe()
	dr, cw := io.Pipe()
	mux := rpc.NewMux()
	mux.Register("ping", rpc.Typed(func(context.Context, protocol.PingParams) (protocol.PingResult, error) {
		return protocol.PingResult{}, nil
	}))
	mux.Register("daemon/status", rpc.Typed(func(context.Context, protocol.StatusParams) (protocol.StatusResult, error) {
		return protocol.StatusResult{
			Version: version, PID: 4242, StartedAt: hello.StartedAt, Identity: protocol.DaemonIdentity{ID: "d1", Commit: "abcdef0123456789"},
			Jobs:   []protocol.JobSummary{{Job: 7, Verb: "build", Dir: "/w/shop", State: protocol.JobLive, Since: hello.StartedAt}},
			Memory: protocol.DaemonMemory{RSSBytes: 64 << 20, BudgetBytes: 8 << 30, LeasedBytes: 1 << 30},
			Host:   protocol.HostVitals{Cores: 8, TotalMemoryBytes: 32 << 30, AvailableMemoryBytes: 16 << 30},
			Packs: []protocol.PackHostState{
				{Pack: "go", State: "ready"},
				{Pack: "java", Process: "jk-java", State: "busy", PID: 501, RSSBytes: 300 << 20, Workspace: "/w/shop"},
				{Pack: "java", Process: "jk-java", State: "ready", PID: 502, RSSBytes: 150 << 20, Workspace: "/w/tools"},
			},
			HTTP: &protocol.Endpoint{URL: "http://127.0.0.1:8910/"},
			Background: []protocol.BackgroundWork{
				{Kind: "graph-pass", Dir: "/w/shop", Member: ".", State: "running", Since: hello.StartedAt + 57_000, Unasked: true},
				{Kind: "graph-pass", Dir: "/w/shop", Member: "lib", State: "queued"},
			},
		}, nil
	}))
	mux.Register("daemon/shutdown", rpc.Typed(func(_ context.Context, p protocol.ShutdownParams) (protocol.ShutdownResult, error) {
		f.mu.Lock()
		f.shutdowns = append(f.shutdowns, p)
		f.running = false
		jobs := f.drainJobs
		f.mu.Unlock()
		if p.Mode == "now" {
			jobs = 0
		}
		return protocol.ShutdownResult{Draining: true, Jobs: jobs}, nil
	}))
	for _, m := range []string{"job/suspend", "job/resume"} {
		mux.Register(m, rpc.Typed(func(_ context.Context, p protocol.ControlParams) (protocol.ControlResult, error) {
			f.mu.Lock()
			f.controls = append(f.controls, m)
			f.mu.Unlock()
			return protocol.ControlResult{Job: p.Job, Applied: true}, nil
		}))
	}
	mux.Register("agents/setup", rpc.HandlerFunc(func(ctx context.Context, req *rpc.Request) (any, error) {
		var p protocol.AgentsSetupParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		f.mu.Lock()
		f.setups = append(f.setups, p)
		progress := f.progress
		f.mu.Unlock()
		for _, pr := range progress {
			if err := req.Conn().Notify(ctx, protocol.MethodProgress, pr); err != nil {
				return nil, err
			}
		}
		root := p.Dir
		if p.Global {
			root = p.Home
		}
		return protocol.AgentsSetupResult{Root: root, Wired: []string{"codex"}, Notes: f.agentNotes, Changes: f.agentChanges, Warnings: f.agentWarnings}, nil
	}))
	for _, m := range []string{"deps/tree", "deps/why"} {
		mux.Register(m, rpc.Typed(func(_ context.Context, p protocol.DepsParams) (protocol.DepsResult, error) {
			f.mu.Lock()
			f.deps = append(f.deps, p)
			f.mu.Unlock()
			return protocol.DepsResult{}, nil
		}))
	}
	mux.Register("storage/usage", rpc.Typed(func(context.Context, protocol.StorageParams) (protocol.StorageResult, error) {
		return protocol.StorageResult{Home: "/h", Parts: []protocol.StoragePart{{Name: "cache/cas", Bytes: 1 << 20, Files: 3}}, Cache: protocol.CacheAccount{LimitSource: "floor", LimitFrom: "the least jk keeps"}}, nil
	}))
	mux.Register("job/cancel", rpc.Typed(func(_ context.Context, p protocol.CancelParams) (protocol.CancelResult, error) {
		f.mu.Lock()
		f.cancels = append(f.cancels, p)
		f.mu.Unlock()
		return protocol.CancelResult{Jobs: []int64{p.Job}, Cancelled: true}, nil
	}))
	mux.Register("job/submit", rpc.HandlerFunc(func(ctx context.Context, req *rpc.Request) (any, error) {
		var p protocol.SubmitParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		f.mu.Lock()
		f.submits = append(f.submits, p)
		serve := f.submit
		f.mu.Unlock()
		if serve != nil {
			return serve(ctx, req, p)
		}
		return f.replay(ctx, req, p)
	}))
	if f.answers != nil {
		mux.Fallback(rpc.HandlerFunc(func(_ context.Context, req *rpc.Request) (any, error) {
			if r.Purpose == protocol.PurposeProbe {
				return nil, rpc.Errorf(rpc.CodeUnsupported, "%s is not served on a probe connection", req.Method) // as jkd answers
			}
			f.mu.Lock()
			if f.asked == nil {
				f.asked = map[string]json.RawMessage{}
			}
			f.asked[req.Method] = req.Params
			progress := f.progress
			f.mu.Unlock()
			for _, pr := range progress {
				if err := req.Conn().Notify(ctx, protocol.MethodProgress, pr); err != nil {
					return nil, err
				}
			}
			if a, ok := f.answers[req.Method]; ok {
				return a, nil
			}
			return json.RawMessage(`{}`), nil
		}))
	}
	dconn := rpc.NewConn(dr, dw, rpc.Options{Handler: mux})
	cconn := rpc.NewConn(cr, cw, rpc.Options{Handler: r.Handler})
	f.mu.Lock()
	f.conns = append(f.conns, dconn)
	f.mu.Unlock()
	return cconn, hello, nil
}

// replay streams the build-stream transcript's job events for p, asks for DB_URL where the
// transcript does, and answers the transcript's outcome.
func (f *fakeDaemon) replay(ctx context.Context, req *rpc.Request, p protocol.SubmitParams) (any, error) {
	events, outcome := transcript(f.t)
	for _, e := range events {
		switch v := e.(type) {
		case *protocol.JobQueued:
			v.Origin = p.Origin
		case *protocol.JobStarted:
			v.Origin = p.Origin
		}
		if e.Header().Seq == 21 {
			var ans protocol.EnvAskResult
			if err := req.Conn().Call(ctx, "env/ask", protocol.EnvAskParams{Job: 7, Names: []string{"DB_URL"}}, &ans); err != nil {
				return nil, err
			}
			f.mu.Lock()
			f.envAnswer = ans
			f.mu.Unlock()
		}
		if err := req.Conn().Notify(ctx, protocol.MethodJobEvent, e); err != nil {
			return nil, err
		}
	}
	return outcome, nil
}

func transcript(t *testing.T) ([]protocol.JobEvent, protocol.JobOutcome) {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "protocol", "conformance", "build-stream.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var events []protocol.JobEvent
	var outcome protocol.JobOutcome
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var l struct {
			From string `json:"from"`
			Msg  struct {
				Method string          `json:"method"`
				ID     json.RawMessage `json:"id"`
				Params json.RawMessage `json:"params"`
				Result json.RawMessage `json:"result"`
			} `json:"msg"`
		}
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		if l.From != "jkd" {
			continue
		}
		switch {
		case l.Msg.Method == protocol.MethodJobEvent:
			e, err := protocol.DecodeJobEvent(l.Msg.Params)
			if err != nil {
				t.Fatal(err)
			}
			events = append(events, e)
		case l.Msg.Method == "" && bytes.Contains(l.Msg.Result, []byte(`"resultsPath"`)):
			if err := json.Unmarshal(l.Msg.Result, &outcome); err != nil {
				t.Fatal(err)
			}
		}
	}
	return events, outcome
}

// harness is a client with captured streams, a fixed clock, no terminal and a fake daemon.
type harness struct {
	c        *client
	out, err *syncBuffer
	d        *fakeDaemon
	sigs     chan os.Signal
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func newHarness(t *testing.T, env map[string]string) *harness {
	h := &harness{out: &syncBuffer{}, err: &syncBuffer{}, d: &fakeDaemon{t: t}, sigs: make(chan os.Signal, 2)}
	if env == nil {
		env = map[string]string{}
	}
	clock := time.UnixMilli(1_767_225_660_000)
	h.c = &client{
		stdout: h.out, stderr: h.err,
		env:        output.MapEnv(env),
		environ:    func() []string { return []string{"DB_URL=jdbc:h2:mem:t", "HOME=/h"} },
		terminal:   output.Fixed{Columns: 80},
		dial:       h.d.dial,
		getwd:      func() (string, error) { return "/contract/ws", nil },
		interrupts: h.sigs,
		now:        func() time.Time { return clock },
		exit:       func(code int) { t.Errorf("unexpected exit %d", code) },
		homeDir:    t.TempDir(),
		detectNerd: func() output.NerdCaps { return output.NerdNone },
	}
	h.c.daemonAlive = h.d.alive
	return h
}

// run runs jk, and holds every line it printed under -O jsonl to the published schema of its type.
func (h *harness) run(argv ...string) int {
	h.d.t.Helper()
	before := len(h.out.String())
	code := h.c.run(context.Background(), argv)
	if slices.Contains(argv, "jsonl") {
		v, err := lineValidator()
		if err != nil {
			h.d.t.Fatal(err)
		}
		for _, l := range strings.Split(h.out.String()[before:], "\n") {
			if strings.TrimSpace(l) == "" {
				continue
			}
			if err := v.Line([]byte(l)); err != nil {
				h.d.t.Errorf("jk %s: a line no published schema accepts: %s\n%v", strings.Join(argv, " "), l, err)
			}
		}
	}
	return code
}

var lineValidator = sync.OnceValues(validate.New)

// What an agent may run is its host's permission mode to decide, not jk's: -C and -D go anywhere.
func TestAgentStartedJkIsNotConfined(t *testing.T) {
	other := t.TempDir()
	for _, argv := range [][]string{
		{"-C", other, "version"},
		{"-D", filepath.Join(other, "jk.toml"), "version"},
	} {
		h := newHarness(t, map[string]string{"CLAUDECODE": "1"})
		if code := h.run(argv...); code != 0 {
			t.Errorf("%q: exit %d, stderr %q", argv, code, h.err.String())
		}
	}
}

func TestVersionNeedsNoDaemon(t *testing.T) {
	for _, argv := range [][]string{{"--version"}, {"-V"}, {"version"}, {"--no-ansi", "-V"}} {
		h := newHarness(t, nil)
		if code := h.run(argv...); code != 0 {
			t.Errorf("%v: exit %d", argv, code)
		}
		if h.out.String() != "jk "+version+"\n" {
			t.Errorf("%v: %q", argv, h.out.String())
		}
		if h.d.dials != 0 {
			t.Errorf("%v dialled the daemon", argv)
		}
	}
	h := newHarness(t, nil)
	h.run("--version", "-v")
	lines := strings.Split(strings.TrimSpace(h.out.String()), "\n")
	if len(lines) != 3 || lines[2] != "  daemon  not running" || !strings.HasPrefix(lines[1], "  client  "+version+" · commit ") {
		t.Errorf("verbose version %q", lines)
	}
	h.d.running = true
	h.out.b.Reset()
	h.run("version", "-v")
	if !strings.Contains(h.out.String(), "  daemon  "+version+" · commit abcdef012345 · pid 4242") {
		t.Errorf("verbose version with a daemon %q", h.out.String())
	}
}

func TestHelpAndUsage(t *testing.T) {
	h := newHarness(t, nil)
	if code := h.run("--help"); code != 0 || !strings.Contains(h.out.String(), "build") || !strings.Contains(h.out.String(), "daemon") {
		t.Errorf("help %d %q", code, h.out.String())
	}
	if strings.Contains(h.out.String(), "selftest") {
		t.Error("selftest is hidden")
	}
	h = newHarness(t, nil)
	if code := h.run("frobnicate"); code != args.ExitUsage || !strings.Contains(h.err.String(), "unrecognized command 'frobnicate'") {
		t.Errorf("unknown command %d %q", code, h.err.String())
	}
	h = newHarness(t, nil)
	if code := h.run("status", "-O", "xml"); code != args.ExitUsage {
		t.Errorf("-O xml %d", code)
	}
	// jkx is exactly "jk tool run …", which asks jkd's tool/resolve (TestJkxAsksToolResolve).
	h = newHarness(t, nil)
	if code := h.run(args.RewriteForProgramName([]string{"fmt"}, "jkx")...); code != 1 || !strings.Contains(h.err.String(), "tool/resolve") {
		t.Errorf("jkx %d %q", code, h.err.String())
	}
}

func TestStatus(t *testing.T) {
	h := newHarness(t, nil)
	if code := h.run("status"); code != 1 {
		t.Errorf("exit %d", code)
	}
	if h.out.String() != "\njk: o Daemon > Daemon is not running\n\n" {
		t.Errorf("not running %q", h.out.String())
	}
	h = newHarness(t, nil)
	if code := h.run("daemon", "status", "-O", "jsonl"); code != 1 {
		t.Errorf("exit %d", code)
	}
	if !strings.HasSuffix(h.out.String(), `"type":"daemon-status","running":false}`+"\n") {
		t.Errorf("json not running %q", h.out.String())
	}
	h = newHarness(t, nil)
	h.d.running = true
	if code := h.run("daemon"); code != 0 { // status is the group's default
		t.Errorf("exit %d", code)
	}
	for _, want := range []string{
		"\njk: > Daemon > Daemon is running (pid 4242)\n",
		" Version....: " + version + " - commit abcdef012345\n",
		" Uptime.....: 1m 0s\n",
		" Live Jobs..: 1\n",
		"   #7 build /w/shop live 1m\n",
		" Memory.....: 64 MiB resident, 1.0 GiB of 8.0 GiB budget leased\n",
		// One row per running host: an out-of-process host serves one workspace (ticket JK-4FR0Y).
		" Pack go....: ready\n",
		" Pack java..: jk-java busy (pid 501, 300 MiB) /w/shop\n",
		" Pack java..: jk-java ready (pid 502, 150 MiB) /w/tools\n",
		" Web UI.....: http://127.0.0.1:8910/\n",
		" Background.: graph pass of /w/shop, running 3s, unasked: yields to builds\n",
		" Background.: graph pass of /w/shop (member lib), queued\n",
	} {
		if !strings.Contains(h.out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, h.out.String())
		}
	}
	h = newHarness(t, nil)
	h.d.running = true
	h.run("status", "-O", "jsonl")
	var row map[string]any
	line := strings.TrimSpace(h.out.String())
	if err := json.Unmarshal([]byte(line), &row); err != nil || row["running"] != true || row["pid"] != float64(4242) || row["type"] != "daemon-status" {
		t.Errorf("json status %q", line)
	}
}

func TestDaemonLifecycle(t *testing.T) {
	h := newHarness(t, nil)
	if code := h.run("daemon", "start"); code != 0 || h.out.String() != "\njk: + Daemon > JumpKick daemon started (pid 4242)\n\n" {
		t.Errorf("start %d %q", code, h.out.String())
	}
	h.out.b.Reset()
	if code := h.run("daemon", "start"); code != 0 || !strings.Contains(h.out.String(), "Daemon already running (pid 4242)") {
		t.Errorf("start again %d %q", code, h.out.String())
	}
	h.out.b.Reset()
	if code := h.run("daemon", "stop", "-n"); code != 0 || !strings.Contains(h.out.String(), "jk: o Daemon > Daemon stopped. Ran for 1m 0s.") {
		t.Errorf("stop %d %q", code, h.out.String())
	}
	if len(h.d.shutdowns) != 1 || h.d.shutdowns[0].Mode != "now" {
		t.Errorf("shutdowns %+v", h.d.shutdowns)
	}
	h.out.b.Reset()
	if code := h.run("daemon", "stop"); code != 0 || !strings.Contains(h.out.String(), "jk: + Daemon > not running") {
		t.Errorf("stop when stopped %d %q", code, h.out.String())
	}
	h.out.b.Reset()
	h.d.running = true
	if code := h.run("daemon", "restart"); code != 0 || !strings.Contains(h.out.String(), "Daemon restarted (pid 4242)") {
		t.Errorf("restart %d %q", code, h.out.String())
	}
	if h.d.shutdowns[1].Mode != "drain" {
		t.Errorf("restart drains: %+v", h.d.shutdowns)
	}
	h.out.b.Reset()
	if code := h.run("ping"); code != 0 || !strings.Contains(h.out.String(), "jk: + Ping > Daemon answered (pid 4242) in 0.00ms") {
		t.Errorf("ping %d %q", code, h.out.String())
	}
}

// jk build against a daemon replaying the build-stream transcript, on a pipe.
func TestBuildRendersTheStream(t *testing.T) {
	h := newHarness(t, nil)
	code := h.run("build", "-j", "2", "-m", "app,lib")
	if code != 4 {
		t.Errorf("exit %d, want 4", code)
	}
	if len(h.d.submits) != 1 {
		t.Fatalf("submits %+v", h.d.submits)
	}
	s := h.d.submits[0]
	if s.Verb != "build" || s.Dir != "/contract/ws" || s.Trigger != "cli" || s.Build == nil || s.Build.Workers != 2 ||
		strings.Join(s.Build.Members, ",") != "app,lib" || !strings.HasPrefix(s.Origin, "jk-") {
		t.Errorf("submit %+v / %+v", s, s.Build)
	}
	if h.d.envAnswer.Vars["DB_URL"] != "jdbc:h2:mem:t" || len(h.d.envAnswer.Vars) != 1 {
		t.Errorf("env/ask answered %+v", h.d.envAnswer)
	}
	out := h.out.String()
	for _, want := range []string{
		"+ [1 of 2] lib - took 631ms\n",
		"x [2 of 2] app -- failed\n",
		"Test Failure in app > 1 test failed\n",
		"\njk: x Build > Failed to build app - took 2.6s\n\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// -a: the run report starts at its first line and ends at its last, with no blank-line envelope.
func TestAgentReportHasNoEnvelope(t *testing.T) {
	h := newHarness(t, nil)
	if code := h.run("build", "-a"); code != 4 {
		t.Errorf("exit %d", code)
	}
	out := h.out.String()
	if out == "" || strings.HasPrefix(out, "\n") || strings.HasSuffix(out, "\n\n") {
		t.Errorf("agent report %q", out)
	}
}

func TestBuildMachineOutput(t *testing.T) {
	h := newHarness(t, nil)
	if code := h.run("build", "-O", "jsonl"); code != 4 {
		t.Errorf("exit %d", code)
	}
	lines := strings.Split(strings.TrimSuffix(h.out.String(), "\n"), "\n")
	if len(lines) != 29 {
		t.Fatalf("%d lines:\n%s", len(lines), h.out.String())
	}
	for i, l := range lines {
		var v struct {
			Schema int    `json:"schema"`
			Type   string `json:"type"`
			Seq    int    `json:"seq"`
		}
		if err := json.Unmarshal([]byte(l), &v); err != nil || v.Schema != 1 || v.Seq != i+1 {
			t.Errorf("line %d %q", i, l)
		}
	}
	if !strings.Contains(lines[28], `"type":"job-finished"`) || h.err.String() != "" {
		t.Errorf("terminal line %q, stderr %q", lines[28], h.err.String())
	}
}

func TestSubmitRefused(t *testing.T) {
	h := newHarness(t, nil)
	h.d.submit = func(context.Context, *rpc.Request, protocol.SubmitParams) (any, error) {
		return nil, rpc.Errorf(rpc.CodeUnsupported, "test jobs are not implemented yet")
	}
	if code := h.run("test"); code != 70 {
		t.Errorf("exit %d", code)
	}
	if h.out.String() != "\njk: x Test > Failed to test test jobs are not implemented yet\n\n" {
		t.Errorf("%q", h.out.String())
	}
	if !h.d.submits[0].Build.TestOnly {
		t.Error("test submits a test-only request")
	}
	// No daemon can be reached at all.
	h = newHarness(t, nil)
	h.c.dial = func(context.Context, DialRequest) (Daemon, *protocol.HelloResult, error) {
		return nil, nil, errors.New("jkd exited: bad flag")
	}
	if code := h.run("build", "-O", "jsonl"); code != 70 {
		t.Errorf("exit %d", code)
	}
	if !strings.Contains(h.out.String(), `"type":"job-finished","job":0,"seq":1,"outcome":{"job":0,"status":"failed","exitCode":70,"error":{"code":-32603,"message":"jkd exited: bad flag"}}`) {
		t.Errorf("%q", h.out.String())
	}
}

func TestSelftestAndRun(t *testing.T) {
	h := newHarness(t, nil)
	h.d.submit = func(ctx context.Context, req *rpc.Request, p protocol.SubmitParams) (any, error) {
		seq := int64(0)
		send := func(e protocol.JobEvent) {
			seq++
			_ = req.Conn().Notify(ctx, protocol.MethodJobEvent, protocol.Stamp(e, 9, seq))
		}
		send(&protocol.JobStarted{Origin: p.Origin, Verb: p.Verb, Dir: p.Dir})
		send(&protocol.Plan{Weight: 1, Members: []protocol.PlanMember{{Member: ".", Name: "ws", Weight: 1}}})
		send(&protocol.MemberStarted{Member: "."})
		send(&protocol.StepStarted{StepRef: protocol.StepRef{Member: ".", Step: "probe"}, Kind: "core:selftest"})
		send(&protocol.StepFinished{StepRef: protocol.StepRef{Member: ".", Step: "probe"}, Status: "succeeded", DurationMs: 3})
		send(&protocol.MemberFinished{Member: ".", Status: "succeeded", DurationMs: 4})
		o := protocol.JobOutcome{Job: 9, Status: protocol.JobSucceeded, DurationMs: 12}
		if p.Verb == "run" {
			o.Run = &protocol.RunCommand{Member: ".", Program: ".", Argv: []string{"/out/app", "-v"}, Hint: "not on its class path: x"}
		}
		send(&protocol.JobFinished{Outcome: o})
		return o, nil
	}
	var started []string
	h.c.startProgram = func(argv []string) int { started = argv; return 3 }
	if code := h.run("selftest"); code != 0 {
		t.Errorf("exit %d", code)
	}
	if h.out.String() != "\njk: + Selftest > Selftest passed - took 12ms\n\n" {
		t.Errorf("%q", h.out.String())
	}
	if h.d.submits[0].Verb != "selftest" {
		t.Errorf("%+v", h.d.submits[0])
	}
	h.out.b.Reset()
	if code := h.run("run", "--", "--port", "8080"); code != 3 {
		t.Errorf("run exit %d, want the program's 3", code)
	}
	if want := "  note: not on its class path: x\n"; !strings.Contains(h.out.String()+h.err.String(), want) {
		t.Errorf("the hint of a program that failed is not shown: %q %q", h.out.String(), h.err.String())
	}
	if strings.Join(started, " ") != "/out/app -v --port 8080" {
		t.Errorf("started %q", started)
	}
	// The program's arguments may be its secrets, and jkd has no use for them.
	if h.d.submits[1].Args != nil || !strings.Contains(h.out.String(), "jk: > Run > Build successful. Built project - took 12ms") {
		t.Errorf("run %s %q", h.d.submits[1].Args, h.out.String())
	}
}

// Ctrl-C cancels the job on the daemon, which settles it cancelled; the exit is 130.
func TestInterruptCancelsTheJob(t *testing.T) {
	h := newHarness(t, nil)
	started := make(chan struct{})
	h.d.submit = func(ctx context.Context, req *rpc.Request, p protocol.SubmitParams) (any, error) {
		_ = req.Conn().Notify(ctx, protocol.MethodJobEvent, protocol.Stamp(&protocol.JobStarted{Origin: p.Origin, Verb: "build", Dir: p.Dir}, 5, 1))
		close(started)
		for {
			h.d.mu.Lock()
			n := len(h.d.cancels)
			h.d.mu.Unlock()
			if n > 0 {
				break
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(5 * time.Millisecond):
			}
		}
		o := protocol.JobOutcome{Job: 5, Status: protocol.JobCancelled, DurationMs: 1500}
		_ = req.Conn().Notify(ctx, protocol.MethodJobEvent, protocol.Stamp(&protocol.JobFinished{Outcome: o}, 5, 2))
		return o, nil
	}
	go func() {
		<-started
		time.Sleep(20 * time.Millisecond) // let the client learn the job id from the event
		h.sigs <- syscall.SIGINT
	}()
	if code := h.run("build"); code != 130 {
		t.Errorf("exit %d", code)
	}
	if len(h.d.cancels) != 1 || h.d.cancels[0].Job != 5 {
		t.Errorf("cancels %+v", h.d.cancels)
	}
	if !strings.Contains(h.out.String(), "jk: o Build > job was cancelled by user - took 1.5s") {
		t.Errorf("%q", h.out.String())
	}
}

// closedPipe is a stdout whose reader went away: every write fails with EPIPE.
type closedPipe struct {
	mu     sync.Mutex
	writes int
}

func (p *closedPipe) Write([]byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.writes++
	return 0, syscall.EPIPE
}

// `jk build | head`: a stdout that breaks mid-job neither cancels the build nor changes its exit
// status; jk stops writing to it after the first failure and follows the job to its end.
func TestBrokenStdoutLetsTheBuildFinish(t *testing.T) {
	for _, mode := range [][]string{{"build"}, {"build", "-O", "jsonl"}} {
		t.Run(strings.Join(mode, " "), func(t *testing.T) {
			h := newHarness(t, nil)
			pipe := &closedPipe{}
			h.c.stdout = pipe
			pipes := 0
			h.c.pipes = func() func() { pipes++; return func() { pipes-- } }
			if code := h.run(mode...); code != 4 {
				t.Errorf("exit %d, want the build's 4", code)
			}
			if len(h.d.cancels) != 0 {
				t.Errorf("the broken pipe cancelled the job: %+v", h.d.cancels)
			}
			if pipe.writes != 1 {
				t.Errorf("%d writes to the broken stdout, want 1 then none", pipe.writes)
			}
			if pipes != 0 {
				t.Errorf("the broken-pipe signal was not given back (%d)", pipes)
			}
			if h.c.stdout != pipe {
				t.Errorf("stdout not restored after the job")
			}
		})
	}
}
