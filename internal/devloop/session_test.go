package devloop

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// fakeProc is a process the test drives: it prints through its spec's Out and exits on demand.
type fakeProc struct {
	h     *harness
	pid   int
	spec  ProcSpec
	done  chan struct{}
	once  sync.Once
	code  int
	label string
}

func (p *fakeProc) PID() int              { return p.pid }
func (p *fakeProc) Done() <-chan struct{} { return p.done }
func (p *fakeProc) ExitCode() int         { return p.code }
func (p *fakeProc) Stop(time.Duration) {
	p.exit(-1, "stopped")
}
func (p *fakeProc) exit(code int, how string) {
	p.once.Do(func() {
		p.code = code
		p.h.record(how + " " + p.label)
		close(p.done)
	})
}
func (p *fakeProc) say(line string) { p.spec.Out("stdout", line) }

// harness collects a session's events and processes.
type harness struct {
	t       *testing.T
	mu      sync.Mutex
	events  []protocol.JobEvent
	log     []string // started / stopped / exited, in order
	procs   []*fakeProc
	nextPID int
	builds  chan BuildResult // what each build answers, in order
	built   chan []string    // each build's changed paths
	changes chan []string
	failAt  map[string]bool // labels whose launch fails
	onStart func(p *fakeProc)
}

func newHarness(t *testing.T) *harness {
	return &harness{t: t, nextPID: 100, builds: make(chan BuildResult, 8), built: make(chan []string, 8), changes: make(chan []string, 8)}
}

func (h *harness) record(s string) {
	h.mu.Lock()
	h.log = append(h.log, s)
	h.mu.Unlock()
}

func (h *harness) emit(e protocol.JobEvent) {
	h.mu.Lock()
	h.events = append(h.events, e)
	h.mu.Unlock()
}

func (h *harness) launch(spec ProcSpec) (Process, error) {
	if h.failAt[spec.Label] {
		return nil, errors.New("no such file")
	}
	h.mu.Lock()
	h.nextPID++
	p := &fakeProc{h: h, pid: h.nextPID, spec: spec, done: make(chan struct{}), label: spec.Label}
	h.procs = append(h.procs, p)
	h.log = append(h.log, "started "+spec.Label)
	h.mu.Unlock()
	if h.onStart != nil {
		go h.onStart(p)
	}
	return p, nil
}

func (h *harness) build(ctx context.Context, changed []string) BuildResult {
	h.built <- changed
	select {
	case r := <-h.builds:
		return r
	case <-ctx.Done():
		return BuildResult{Failure: "cancelled"}
	}
}

type chanWatch chan []string

func (c chanWatch) Wait(ctx context.Context) ([]string, error) {
	select {
	case v := <-c:
		return v, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c chanWatch) Changed() ([]string, error) {
	select {
	case v := <-c:
		return v, nil
	default:
		return nil, nil
	}
}

func (h *harness) config(spec Spec) Config {
	return Config{
		Spec: spec, Env: []string{"PATH=/bin", "JK_GITHUB_TOKEN=sekrit", "KEEP=1"}, Dir: "/w", AppName: "api",
		Debounce: 5 * time.Millisecond, Build: h.build, Watch: chanWatch(h.changes), Emit: h.emit, Launch: h.launch,
		AppGrace: time.Millisecond, SidecarGrace: time.Millisecond, quiet: 5 * time.Millisecond,
		every: tick, settle: tick, loggedTick: tick,
	}
}

// waitFor polls until cond holds.
func (h *harness) waitFor(what string, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(hungAfter)
	for !cond() {
		if time.Now().After(deadline) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.t.Fatalf("%s; log %q; events %s", hung(what), h.log, h.describe())
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (h *harness) describe() string {
	var b strings.Builder
	for _, e := range h.events {
		fmt.Fprintf(&b, "\n  %s %+v", e.EventType(), e)
	}
	return b.String()
}

func (h *harness) count(typ string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, e := range h.events {
		if e.EventType() == typ {
			n++
		}
	}
	return n
}

func (h *harness) noted(sub string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, e := range h.events {
		switch n := e.(type) {
		case *protocol.Note:
			if strings.Contains(n.Text, sub) {
				return true
			}
		case *protocol.DiagnosticEvent:
			if strings.Contains(n.Diagnostic.Message, sub) {
				return true
			}
		}
	}
	return false
}

func (h *harness) proc(label string, nth int) *fakeProc {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, p := range h.procs {
		if p.label == label {
			if nth == 0 {
				return p
			}
			nth--
		}
	}
	return nil
}

func (h *harness) logged() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.log)
}

func program() *protocol.RunCommand {
	return &protocol.RunCommand{Member: "api", Program: ".", Argv: []string{"/jdk/bin/java", "-jar", "api.jar"}, CapturedArgs: []string{"-utf8"}}
}

func patternCar(name, pat string, before bool) Sidecar {
	return Sidecar{Name: name, Argv: []string{name + "-server"}, Dir: "/w", Probe: Probe{Pattern: regexp.MustCompile(pat), Timeout: hungAfter}, Before: before, Restart: RestartNever}
}

func run(h *harness, ctx context.Context, c Config) chan error {
	done := make(chan error, 1)
	go func() { done <- Run(ctx, c) }()
	return done
}

// A run-before sidecar holds the app back until its probe passes; the app gets the environment
// (without jk's secrets, with the sidecars' URLs); dev-ready follows; cancelling stops the app
// first and then the sidecars in reverse start order, and Run returns the cause.
func TestSessionStartsInOrderAndStopsInReverse(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	spec := Spec{Sidecars: []Sidecar{
		patternCar("db", "listening", true),
		{Name: "web", Argv: []string{"vite"}, Dir: "/w/web", Probe: Probe{Pattern: regexp.MustCompile("ready"), Timeout: hungAfter}, Front: true, Env: map[string]string{"PORT": "5173"}},
	}}
	spec.Sidecars[1].Probe = Probe{Pattern: regexp.MustCompile("VITE ready"), Timeout: hungAfter, URL: ""}
	c := h.config(spec)
	ctx, cancel := context.WithCancel(context.Background())
	done := run(h, ctx, c)
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("both sidecars", func() bool { return h.proc("sidecar web", 0) != nil && h.proc("sidecar db", 0) != nil })
	time.Sleep(20 * time.Millisecond)
	if h.proc("the app", 0) != nil {
		t.Fatal("the app started before the run-before sidecar was ready")
	}
	h.proc("sidecar db", 0).say("2026 db-1 | listening on IPv4 address")
	h.waitFor("the app", func() bool { return h.proc("the app", 0) != nil })
	app := h.proc("the app", 0)
	if slices.Contains(app.spec.Env, "JK_GITHUB_TOKEN=sekrit") || !slices.Contains(app.spec.Env, "KEEP=1") {
		t.Fatalf("app env %q", app.spec.Env)
	}
	if !slices.Equal(app.spec.Argv, []string{"/jdk/bin/java", "-utf8", "-jar", "api.jar"}) || app.spec.Dir != "/w" {
		t.Fatalf("app %q in %s", app.spec.Argv, app.spec.Dir)
	}
	if !slices.Contains(h.proc("sidecar web", 0).spec.Env, "PORT=5173") {
		t.Fatal("the sidecar's env was not laid over")
	}
	if h.count(protocol.EvDevReady) != 0 {
		t.Fatal("dev-ready before every sidecar was ready")
	}
	h.proc("sidecar web", 0).say("  VITE ready in 200 ms")
	h.waitFor("dev-ready", func() bool { return h.count(protocol.EvDevReady) == 1 })
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v", err)
	}
	want := []string{"started sidecar db", "started sidecar web", "started the app", "stopped the app", "stopped sidecar web", "stopped sidecar db"}
	if got := h.logged(); !slices.Equal(got, want) {
		t.Fatalf("order %q, want %q", got, want)
	}
	if h.count(protocol.EvSidecarExited) != 0 {
		t.Fatal("a sidecar the session stopped was reported as exited")
	}
}

// A session holds a lease for each process it runs and none once it has ended: stopped while a
// sidecar is still being probed, or ended by a sidecar that never was ready.
func TestSessionReleasesEveryLease(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"stopped during the probe", "a failed probe", "stopped while it runs"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			car := patternCar("db", "listening", false)
			if how == "a failed probe" {
				car.Probe.Timeout = 30 * time.Millisecond
			}
			c := h.config(Spec{Sidecars: []Sidecar{car}})
			var held, taken atomic.Int64
			c.Lease = func(context.Context, string) (func(int), func(), error) {
				held.Add(1)
				taken.Add(1)
				return func(int) {}, func() { held.Add(-1) }, nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := run(h, ctx, c)
			<-h.built
			switch how {
			case "stopped during the probe":
				h.waitFor("the sidecar", func() bool { return h.proc("sidecar db", 0) != nil })
				cancel()
			case "stopped while it runs":
				h.builds <- BuildResult{Program: program()}
				h.waitFor("the app", func() bool { return h.count(protocol.EvAppStarted) == 1 })
				h.proc("sidecar db", 0).say("listening")
				h.waitFor("dev-ready", func() bool { return h.count(protocol.EvDevReady) == 1 })
				cancel()
			}
			<-done
			if taken.Load() == 0 || held.Load() != 0 {
				t.Fatalf("%d leases taken, %d still held after the session", taken.Load(), held.Load())
			}
		})
	}
}

// A sidecar whose probe times out fails the session with its last lines; the app never starts,
// and the sidecar is stopped.
func TestSidecarNotReadyFailsTheSession(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	car := patternCar("db", "never", true)
	car.Probe.Timeout = 30 * time.Millisecond
	h.onStart = func(p *fakeProc) { p.say("initdb: starting") }
	done := run(h, context.Background(), h.config(Spec{Sidecars: []Sidecar{car}}))
	<-h.built
	h.builds <- BuildResult{Program: program()}
	err := <-done
	var f *Failure
	if !errors.As(err, &f) || !strings.Contains(f.Msg, "sidecar `db` was not ready after 30ms") || !strings.Contains(f.Msg, "initdb: starting") {
		t.Fatalf("Run = %v", err)
	}
	if h.proc("the app", 0) != nil {
		t.Fatal("the app started")
	}
	if got := h.logged(); got[len(got)-1] != "stopped sidecar db" {
		t.Fatalf("log %q", got)
	}
}

// A sidecar that exits before its probe passes fails the session, saying so; one whose command
// cannot start fails it at once.
func TestSidecarExitBeforeReady(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.onStart = func(p *fakeProc) { p.say("port 5432 in use"); p.exit(1, "exited") }
	done := run(h, context.Background(), h.config(Spec{Sidecars: []Sidecar{patternCar("db", "listening", true)}}))
	<-h.built
	h.builds <- BuildResult{Program: program()}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "exited (1) before it was ready") || !strings.Contains(err.Error(), "port 5432 in use") {
		t.Fatalf("Run = %v", err)
	}

	h = newHarness(t)
	h.failAt = map[string]bool{"sidecar db": true}
	err := Run(context.Background(), h.config(Spec{Sidecars: []Sidecar{patternCar("db", "x", false)}}))
	if err == nil || !strings.Contains(err.Error(), "sidecar `db`: cannot start db-server") {
		t.Fatalf("Run = %v", err)
	}
}

// A change rebuilds; a failed build leaves the running app up and says so; a successful one stops
// it and starts the new one, and dev-ready is said again (the app is the front door); a no-op
// build restarts nothing.
func TestRebuildRestartsOnlyOnSuccess(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := run(h, ctx, h.config(Spec{}))
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("dev-ready", func() bool { return h.count(protocol.EvDevReady) == 1 })

	h.changes <- []string{"src/A.java"}
	if got := <-h.built; !slices.Equal(got, []string{"src/A.java"}) {
		t.Fatalf("build for %q", got)
	}
	h.builds <- BuildResult{Failure: "1 error: A.java:3: ';' expected"}
	h.waitFor("the failure note", func() bool { return h.noted("build failed: 1 error") && h.noted("the app keeps running") })
	if h.proc("the app", 1) != nil || h.count(protocol.EvAppExited) != 0 {
		t.Fatal("a failed build restarted the app")
	}

	h.changes <- []string{"src/A.java"}
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("the restart", func() bool { return h.proc("the app", 1) != nil && h.count(protocol.EvDevReady) == 2 })
	if h.count(protocol.EvAppExited) != 1 || h.count(protocol.EvAppStarted) != 2 {
		t.Fatalf("events %s", h.describe())
	}

	h.changes <- []string{"README.md"}
	<-h.built
	h.builds <- BuildResult{Program: program(), Fingerprint: "fp-1"}
	h.waitFor("a restart for an unknown fingerprint", func() bool { return h.proc("the app", 2) != nil })
	h.changes <- []string{"README.md"}
	<-h.built
	h.builds <- BuildResult{Program: program(), Fingerprint: "fp-1"}
	h.waitFor("the unchanged note", func() bool { return h.noted("nothing the app runs changed") })
	if h.proc("the app", 3) != nil {
		t.Fatal("a build with the running app's fingerprint restarted it")
	}
	// An edit undone: everything cached, but not what the app runs.
	h.changes <- []string{"src/A.java"}
	<-h.built
	h.builds <- BuildResult{Program: program(), Fingerprint: "fp-0"}
	h.waitFor("the restart", func() bool { return h.proc("the app", 3) != nil })
	cancel()
	<-done
}

// The first build failing starts nothing until a build succeeds; the sidecars keep running.
func TestFirstBuildFailsThenSucceeds(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	car := patternCar("db", "up", false)
	h.onStart = func(p *fakeProc) {
		if p.label == "sidecar db" {
			p.say("up")
		}
	}
	done := run(h, ctx, h.config(Spec{Sidecars: []Sidecar{car}}))
	<-h.built
	h.builds <- BuildResult{Failure: "2 errors"}
	h.waitFor("the note", func() bool { return h.noted("nothing runs until a build succeeds") })
	h.changes <- []string{"src/A.java"}
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("dev-ready", func() bool { return h.count(protocol.EvDevReady) == 1 })
	if h.proc("sidecar db", 1) != nil {
		t.Fatal("the sidecar was restarted")
	}
	cancel()
	<-done
}

// Changes during a build are built once it ends.
func TestChangeDuringBuildBuildsAgain(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := run(h, ctx, h.config(Spec{}))
	<-h.built
	h.changes <- []string{"src/B.java"}
	time.Sleep(30 * time.Millisecond)
	h.builds <- BuildResult{Program: program()}
	if got := <-h.built; !slices.Equal(got, []string{"src/B.java"}) {
		t.Fatalf("second build for %q", got)
	}
	h.builds <- BuildResult{Program: program()}
	cancel()
	<-done
}

// jkd stopping ends the session as a cancel does, every process stopped.
func TestDaemonStoppingEndsTheSession(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	stopping := make(chan struct{})
	c := h.config(Spec{Sidecars: []Sidecar{patternCar("db", "up", false)}})
	c.Stopping = stopping
	h.onStart = func(p *fakeProc) { p.say("up") }
	done := run(h, context.Background(), c)
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("dev-ready", func() bool { return h.count(protocol.EvDevReady) == 1 })
	close(stopping)
	if err := <-done; !errors.Is(err, ErrStopping) {
		t.Fatalf("Run = %v", err)
	}
	got := h.logged()
	if !slices.Equal(got[len(got)-2:], []string{"stopped the app", "stopped sidecar db"}) {
		t.Fatalf("log %q", got)
	}
}

// A client gone mid-build (the request cancelled) cancels the build and stops the sidecars: Run
// returns only once the build has ended.
func TestCancelDuringFirstBuild(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	h.onStart = func(p *fakeProc) { p.say("up") }
	done := run(h, ctx, h.config(Spec{Sidecars: []Sidecar{patternCar("db", "up", false)}}))
	<-h.built
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v", err)
	}
	if got := h.logged(); !slices.Equal(got, []string{"started sidecar db", "stopped sidecar db"}) {
		t.Fatalf("log %q", got)
	}
}

// The app exiting on its own is reported; the next successful build starts it again.
func TestAppExitIsReported(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := run(h, ctx, h.config(Spec{}))
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("the app", func() bool { return h.proc("the app", 0) != nil })
	h.proc("the app", 0).exit(3, "exited")
	h.waitFor("app-exited", func() bool { return h.count(protocol.EvAppExited) == 1 && h.noted("the app exited (3)") })
	h.changes <- []string{"src/A.java"}
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("the restart", func() bool { return h.proc("the app", 1) != nil })
	cancel()
	<-done
}

// The app's own probe gates dev-ready, after every restart; a probe that fails is said, the
// session goes on.
func TestAppProbe(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The probe's deadline is the test's to fire: the first run's never comes (on CI's Windows
	// runner a real 50 ms ran out before the test's line, run 47573996695), the second's at once.
	spec := Spec{App: Probe{Pattern: regexp.MustCompile(`Started \w+`), Timeout: 500 * time.Millisecond}}
	c := h.config(spec)
	var deadlines atomic.Int32
	c.after = func(d time.Duration) <-chan time.Time {
		if d != spec.App.Timeout {
			return time.After(d)
		}
		if deadlines.Add(1) == 1 {
			return nil
		}
		fired := make(chan time.Time, 1)
		fired <- time.Now()
		return fired
	}
	done := run(h, ctx, c)
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("the app", func() bool { return h.proc("the app", 0) != nil })
	time.Sleep(10 * time.Millisecond)
	if h.count(protocol.EvDevReady) != 0 {
		t.Fatal("dev-ready before the app's probe passed")
	}
	h.proc("the app", 0).say("Started Api in 1.2 s")
	h.waitFor("dev-ready", func() bool { return h.count(protocol.EvDevReady) == 1 })
	h.changes <- []string{"src/A.java"}
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("the probe's failure", func() bool { return h.noted("the app was not ready after 500ms") })
	if h.count(protocol.EvDevReady) != 1 {
		t.Fatal("dev-ready without the probe")
	}
	cancel()
	<-done
}

// restart = "on-exit" restarts with backoff and gives up after MaxRestarts failures in a row.
func TestSidecarRestartOnExit(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	car := Sidecar{Name: "docs", Argv: []string{"mkdocs"}, Dir: "/w", Probe: Probe{Pattern: regexp.MustCompile("serving"), Timeout: time.Hour}, Restart: RestartOnExit}
	c := h.config(Spec{Sidecars: []Sidecar{car}})
	c.after = func(d time.Duration) <-chan time.Time {
		if d <= 30*time.Second {
			return time.After(time.Millisecond) // a backoff, compressed
		}
		return time.After(d)
	}
	var runs sync.Mutex
	first := true
	h.onStart = func(p *fakeProc) {
		runs.Lock()
		defer runs.Unlock()
		if p.label == "sidecar docs" && first {
			first = false
			p.say("serving on :8001") // only the first run passes its probe
		}
	}
	done := run(h, ctx, c)
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("ready", func() bool { return h.count(protocol.EvDevReady) == 1 })
	for i := 0; i <= MaxRestarts; i++ {
		h.waitFor("run", func() bool { return h.proc("sidecar docs", i) != nil })
		h.proc("sidecar docs", i).exit(1, "exited")
	}
	h.waitFor("gave up", func() bool { return h.noted("gave up") })
	h.mu.Lock()
	var restarts []int64
	gaveUp := false
	for _, e := range h.events {
		if x, ok := e.(*protocol.SidecarExited); ok {
			restarts = append(restarts, x.RestartInMs)
			gaveUp = gaveUp || x.GaveUp
		}
	}
	h.mu.Unlock()
	// The first run passed its probe (stable): the count starts at one.
	if !slices.Equal(restarts, []int64{500, 1000, 2000, 4000, 8000, 0}) || !gaveUp {
		t.Fatalf("restarts %v gaveUp %v", restarts, gaveUp)
	}
	cancel()
	<-done
}

// A sidecar's exit with restart = "never" is reported once and the session goes on.
func TestSidecarExitNever(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.onStart = func(p *fakeProc) {
		if p.label == "sidecar db" {
			p.say("up")
		}
	}
	done := run(h, ctx, h.config(Spec{Sidecars: []Sidecar{patternCar("db", "up", false)}}))
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("ready", func() bool { return h.count(protocol.EvDevReady) == 1 })
	h.proc("sidecar db", 0).exit(2, "exited")
	h.waitFor("reported", func() bool { return h.count(protocol.EvSidecarExited) == 1 && h.noted("goes on without it") })
	cancel()
	<-done
}

// Every exported URL reaches every other process: JK_DEV_<NAME>_URL.
func TestURLExports(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	spec := Spec{
		App:      Probe{URL: "http://localhost:1/", Timeout: time.Hour},
		Sidecars: []Sidecar{{Name: "web-ui", Argv: []string{"vite"}, Dir: "/w", Probe: Probe{Timeout: time.Hour, URL: "http://localhost:5173"}}},
	}
	done := run(h, ctx, h.config(spec))
	<-h.built
	h.waitFor("sidecar", func() bool { return h.proc("sidecar web-ui", 0) != nil })
	env := h.proc("sidecar web-ui", 0).spec.Env
	if !slices.Contains(env, "JK_DEV_API_URL=http://localhost:1/") || slices.ContainsFunc(env, func(s string) bool { return strings.HasPrefix(s, "JK_DEV_WEB_UI_URL=") }) {
		t.Fatalf("sidecar env %q", env)
	}
	cancel()
	<-done
}

// The environment: .env files beneath the shell (the shell wins), the overlay on top, jk's own
// secrets never, from any of them.
func TestEnv(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	root, mod := filepath.Join(dir, ".env"), filepath.Join(dir, "m.env")
	_ = os.WriteFile(root, []byte("A=root\nB=root\nJK_CACHE_REMOTE_TOKEN=x\n"), 0o600)
	_ = os.WriteFile(mod, []byte("B=mod\nC=mod\n"), 0o600)
	got := env([]string{"C=shell", "PATH=/bin"}, []string{root, mod}, map[string]string{"D": "over", "JK_GPG_PASSPHRASE": "p"})
	want := []string{"A=root", "B=mod", "JK_CACHE_REMOTE_TOKEN=x", "C=shell", "PATH=/bin", "D=over"}
	_ = want
	for _, w := range []string{"A=root", "B=mod", "C=shell", "PATH=/bin", "D=over"} {
		if !slices.Contains(got, w) {
			t.Errorf("missing %s in %q", w, got)
		}
	}
	for _, kv := range got {
		if strings.HasPrefix(kv, "JK_") {
			t.Errorf("secret %s reached a process", kv)
		}
	}
	if urlKey("web-ui.2") != "JK_DEV_WEB_UI_2_URL" {
		t.Error(urlKey("web-ui.2"))
	}
	if collapse("10%\r50%\r100%\r") != "100%" || collapse("plain") != "plain" {
		t.Error("collapse")
	}
}

// With no [dev] probe the app is ready once a port it logs answers, and that address is the front
// door: http://localhost:<port>.
func TestAppURLFromLoggedPort(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := h.config(Spec{})
	c.quiet = time.Hour // only the port can make it ready
	done := run(h, ctx, c)
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("the app", func() bool { return h.proc("the app", 0) != nil })
	h.proc("the app", 0).say(fmt.Sprintf("Tomcat started on port %d (http) with context path '/'", port))
	h.proc("the app", 0).say("Started Api in 2.1 seconds")
	h.waitFor("dev-ready", func() bool { return h.count(protocol.EvDevReady) == 1 })
	h.mu.Lock()
	var url string
	for _, e := range h.events {
		if d, ok := e.(*protocol.DevReady); ok {
			url = d.URL
		}
	}
	h.mu.Unlock()
	if url != fmt.Sprintf("http://localhost:%d", port) {
		t.Fatalf("dev-ready url %q", url)
	}
	cancel()
	<-done
}

// An app whose first line comes later than the quiet time (a loaded machine) is not read as one
// that serves nothing: before its first line it gets SilentFactor times as long, and the port it
// then logs is its address.
func TestSilentStartIsNotQuiet(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := h.config(Spec{})
	c.quiet = 5 * time.Second
	// The session's clock is the test's: it stands still until the app has started, then jumps
	// past the quiet time (short of SilentFactor times it and of the ready timeout). Each reading is
	// counted, so the test knows the readiness check has judged the silent app at the later time.
	var clock struct {
		sync.Mutex
		at    time.Time
		reads int
	}
	clock.at = time.Now()
	c.now = func() time.Time {
		clock.Lock()
		defer clock.Unlock()
		clock.reads++
		return clock.at
	}
	reads := func() int {
		clock.Lock()
		defer clock.Unlock()
		return clock.reads
	}
	done := run(h, ctx, c)
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("the app", func() bool { return h.proc("the app", 0) != nil })
	h.waitFor("the app's start time", func() bool { return reads() >= 1 }) // its first reading
	clock.Lock()
	clock.at = clock.at.Add(2 * c.quiet)
	from := clock.reads
	clock.Unlock()
	// Three readings at the later time: one of the first two judged the app (the check reads the
	// clock once or twice a round) and a round followed it, so that judgement was "not started".
	h.waitFor("the readiness check at the later time", func() bool {
		return reads() >= from+3 || h.count(protocol.EvDevReady) > 0
	})
	if h.count(protocol.EvDevReady) != 0 {
		t.Fatal("a silent app past the quiet time was read as started")
	}
	h.proc("the app", 0).say(fmt.Sprintf("listening on 127.0.0.1:%d", port))
	h.waitFor("dev-ready", func() bool { return h.count(protocol.EvDevReady) == 1 })
	h.mu.Lock()
	var url string
	for _, e := range h.events {
		if d, ok := e.(*protocol.DevReady); ok {
			url = d.URL
		}
	}
	h.mu.Unlock()
	if url != fmt.Sprintf("http://localhost:%d", port) {
		t.Fatalf("dev-ready url %q: a silent start was read as quiet", url)
	}
	cancel()
	<-done
}

func TestStartedWithoutPort(t *testing.T) {
	t.Parallel()
	t0 := time.Unix(1000, 0)
	q := time.Second
	for _, c := range []struct {
		last time.Time
		now  time.Duration
		want bool
	}{
		{time.Time{}, 2 * q, false},           // silent, past quiet: a late first line is still awaited
		{time.Time{}, SilentFactor * q, true}, // silent this long: started
		{t0.Add(q), 2 * q, true},              // quiet for q since its last line
		{t0.Add(q), q + q/2, false},
	} {
		if got := StartedWithoutPort(t0, c.last, t0.Add(c.now), q); got != c.want {
			t.Errorf("last %v now +%v: %v, want %v", c.last, c.now, got, c.want)
		}
	}
}

// A first build that fails on the project's configuration ends the session (no save would mend
// it); a later one is a failed build like any other.
func TestConfigFailure(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.onStart = func(p *fakeProc) { p.say("up") }
	done := run(h, context.Background(), h.config(Spec{Sidecars: []Sidecar{patternCar("db", "up", false)}}))
	<-h.built
	h.builds <- BuildResult{Failure: "1 error (nothing to run: the node pack planned no program)", Config: true}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "jk dev cannot start: 1 error (nothing to run") {
		t.Fatalf("Run = %v", err)
	}
	if got := h.logged(); got[len(got)-1] != "stopped sidecar db" {
		t.Fatalf("log %q", got)
	}

	h = newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done = run(h, ctx, h.config(Spec{}))
	<-h.built
	h.builds <- BuildResult{Program: program()}
	h.waitFor("ready", func() bool { return h.count(protocol.EvDevReady) == 1 })
	h.changes <- []string{"jk.toml"}
	<-h.built
	h.builds <- BuildResult{Failure: "1 error (jk.toml: unknown key)", Config: true}
	h.waitFor("the note", func() bool { return h.noted("the app keeps running") })
	cancel()
	<-done
}
