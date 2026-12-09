package daemon

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

const testVersion = "9.9.9"

type harness struct {
	t    *testing.T
	home string
	d    *Daemon
	ln   transport.Listener
	done chan error
}

// startDaemon serves a daemon on a fresh home in t.TempDir. edit adjusts the config.
func startDaemon(t *testing.T, edit func(*Config)) *harness {
	t.Helper()
	return startDaemonOn(t, t.TempDir(), "", edit)
}

func startDaemonOn(t *testing.T, home, kind string, edit func(*Config)) *harness {
	t.Helper()
	ln, err := transport.Listen(transport.ListenOptions{Home: home, Transport: kind})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	cfg := Config{Listener: ln, Version: testVersion}
	if edit != nil {
		edit(&cfg)
	}
	d, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, home: home, d: d, ln: ln, done: make(chan error, 1)}
	go func() { h.done <- d.Serve(context.Background()) }()
	select {
	case <-d.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("daemon not ready")
	}
	t.Cleanup(func() {
		d.Shutdown(ModeNow, 0)
		select {
		case <-d.Done():
		case <-time.After(10 * time.Second):
			t.Error("daemon did not stop")
		}
	})
	return h
}

// waitDone waits for Serve to return.
func (h *harness) waitDone(within time.Duration) {
	h.t.Helper()
	select {
	case <-h.d.Done():
	case <-time.After(within):
		h.t.Fatalf("daemon still running after %s", within)
	}
}

// client is a connected test client recording every job event it receives.
type client struct {
	conn *rpc.Conn
	mu   sync.Mutex
	evs  []protocol.JobEvent
	env  map[string]string
	got  chan struct{} // signalled on every event
	// pace, when set, is called before each event is taken (a slow or stopped client).
	pace func()
}

func (h *harness) dial(opts ...func(*transport.DialOptions)) *client {
	h.t.Helper()
	c := &client{got: make(chan struct{}, 1024)}
	o := transport.DialOptions{Home: h.home, Version: testVersion, Handler: c.handler(),
		Capabilities: &protocol.ClientCapabilities{EnvAsk: true}}
	for _, f := range opts {
		f(&o)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := transport.Dial(ctx, o)
	if err != nil {
		h.t.Fatalf("dial: %v", err)
	}
	c.conn = conn
	h.t.Cleanup(func() { conn.Close() })
	return c
}

func (c *client) handler() rpc.Handler {
	m := rpc.NewMux()
	m.Register(protocol.MethodJobEvent, rpc.HandlerFunc(func(ctx context.Context, req *rpc.Request) (any, error) {
		e, err := protocol.DecodeJobEvent(req.Params)
		if err != nil {
			return nil, err
		}
		if c.pace != nil {
			c.pace()
		}
		c.mu.Lock()
		c.evs = append(c.evs, e)
		c.mu.Unlock()
		select {
		case c.got <- struct{}{}:
		default:
		}
		return nil, nil
	}))
	m.Register("env/ask", rpc.Typed(func(ctx context.Context, p protocol.EnvAskParams) (protocol.EnvAskResult, error) {
		c.mu.Lock()
		defer c.mu.Unlock()
		vars := map[string]string{}
		for _, n := range p.Names {
			if v, ok := c.env[n]; ok {
				vars[n] = v
			}
		}
		return protocol.EnvAskResult{Vars: vars}, nil
	}))
	return m
}

func (c *client) events(job int64) []protocol.JobEvent {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []protocol.JobEvent
	for _, e := range c.evs {
		if e.Header().Job == job {
			out = append(out, e)
		}
	}
	return out
}

// waitEvent waits until the client has an event of job matching pred.
func (c *client) waitEvent(t *testing.T, job int64, pred func(protocol.JobEvent) bool) protocol.JobEvent {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		for _, e := range c.events(job) {
			if pred(e) {
				return e
			}
		}
		select {
		case <-c.got:
		case <-deadline:
			t.Fatalf("no matching event for job %d; have %s", job, types(c.events(job)))
		}
	}
}

func ofType(typ string) func(protocol.JobEvent) bool {
	return func(e protocol.JobEvent) bool { return e.Header().Type == typ }
}

func types(evs []protocol.JobEvent) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.Header().Type
	}
	return out
}

func call[R any](t *testing.T, c *client, method string, params any) R {
	t.Helper()
	// A minute, not ten seconds: under the race detector on a small CI runner a job that emits
	// tens of thousands of cases takes longer than ten, and a real hang still fails the test.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	r, err := rpc.CallResult[R](ctx, c.conn, method, params)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return r
}

func selftest(origin string, a SelftestArgs, detach bool) protocol.SubmitParams {
	b, _ := json.Marshal(a)
	return protocol.SubmitParams{Origin: origin, Verb: VerbSelftest, Dir: "/work/app", Args: b, Detach: detach}
}

// checkStream checks one job's events: consecutive seq from 1, job-started first with the origin,
// job-finished last.
func checkStream(t *testing.T, evs []protocol.JobEvent, origin string) {
	t.Helper()
	if len(evs) < 2 {
		t.Fatalf("stream too short: %s", types(evs))
	}
	for i, e := range evs {
		if got := e.Header().Seq; got != int64(i+1) {
			t.Fatalf("event %d has seq %d; stream %s", i, got, types(evs))
		}
	}
	st, ok := evs[0].(*protocol.JobStarted)
	if !ok || st.Origin != origin {
		t.Fatalf("first event %#v, want job-started with origin %q", evs[0], origin)
	}
	if _, ok := evs[len(evs)-1].(*protocol.JobFinished); !ok {
		t.Fatalf("last event is %s", evs[len(evs)-1].Header().Type)
	}
}

// fakeClock stands in for the daemon's countdowns (Config.afterFunc): nothing fires until the test
// fires it, and every countdown started is sent on armed.
type fakeClock struct {
	mu     sync.Mutex
	timers []*fakeTimer
	armed  chan *fakeTimer
}

type fakeTimer struct {
	c       *fakeClock
	d       time.Duration
	f       func()
	stopped bool
	fired   bool
}

func newFakeClock() *fakeClock { return &fakeClock{armed: make(chan *fakeTimer, 64)} }

func (c *fakeClock) afterFunc(d time.Duration, f func()) stopper {
	t := &fakeTimer{c: c, d: d, f: f}
	c.mu.Lock()
	c.timers = append(c.timers, t)
	c.mu.Unlock()
	c.armed <- t
	return t
}

func (t *fakeTimer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	was := !t.stopped && !t.fired
	t.stopped = true
	return was
}

// live reports whether the countdown is neither stopped nor fired.
func (t *fakeTimer) live() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	return !t.stopped && !t.fired
}

// fire runs the countdown's function now, as a timer whose Stop came too late would.
func (t *fakeTimer) fire() {
	t.c.mu.Lock()
	t.fired = true
	t.c.mu.Unlock()
	t.f()
}

// fireAll fires every countdown started so far, stopped ones included: what each guards against a
// stale firing is then proven.
func (c *fakeClock) fireAll() {
	c.mu.Lock()
	ts := append([]*fakeTimer(nil), c.timers...)
	c.mu.Unlock()
	for _, t := range ts {
		t.fire()
	}
}

// anyLive reports whether a countdown is running.
func (c *fakeClock) anyLive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, t := range c.timers {
		if !t.stopped && !t.fired {
			return true
		}
	}
	return false
}

// nextArmed waits for the next countdown the daemon starts.
func (c *fakeClock) nextArmed(t *testing.T) *fakeTimer {
	t.Helper()
	select {
	case ft := <-c.armed:
		return ft
	case <-time.After(5 * time.Second):
		t.Fatal("no countdown started")
		return nil
	}
}

// sessions counts the daemon's connections.
func (h *harness) sessions() int {
	h.d.mu.Lock()
	defer h.d.mu.Unlock()
	return len(h.d.sessions)
}

// waitSessions waits until the daemon holds n connections.
func (h *harness) waitSessions(n int) {
	h.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); h.sessions() != n; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			h.t.Fatalf("sessions = %d, want %d", h.sessions(), n)
		}
	}
}

// blockingRunner runs every job until release is closed or the job is cancelled; started gets
// each job as it begins.
func blockingRunner(started chan<- int64, release <-chan struct{}) JobRunner {
	return RunnerFunc(func(ctx context.Context, j *Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
		started <- j.ID
		select {
		case <-release:
			return protocol.JobOutcome{}, nil
		case <-ctx.Done():
			return protocol.JobOutcome{Status: protocol.JobCancelled}, nil
		}
	})
}

// recv takes one value from ch, failing the test after five seconds.
func recv[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("no %s", what)
		var zero T
		return zero
	}
}
