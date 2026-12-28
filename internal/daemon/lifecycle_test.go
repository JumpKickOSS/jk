package daemon

import (
	"context"
	"errors"
	"net"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

func TestSuspendResume(t *testing.T) {
	h := startDaemon(t, nil)
	owner, watcher := h.dial(), h.dial()
	job := call[protocol.JobOutcome](t, owner, "job/submit", selftest("s", SelftestArgs{Steps: 1, Block: true}, true)).Job
	attached := make(chan protocol.JobOutcome, 1)
	go func() {
		attached <- call[protocol.JobOutcome](t, watcher, "job/attach", protocol.AttachParams{Job: job})
	}()
	watcher.waitEvent(t, job, ofType(protocol.EvStepStarted))

	tests := []struct {
		method  string
		job     int64
		applied bool
		note    string
		event   string
	}{
		{"job/suspend", 99, false, "", ""},
		{"job/resume", job, false, "not suspended", ""},
		{"job/suspend", job, true, "", protocol.EvJobSuspended},
		{"job/suspend", job, false, "already suspended", ""},
		{"job/resume", job, true, "", protocol.EvJobResumed},
	}
	for _, tt := range tests {
		got := call[protocol.ControlResult](t, watcher, tt.method, protocol.ControlParams{Job: tt.job})
		if got.Applied != tt.applied || got.Note != tt.note || got.Job != tt.job {
			t.Fatalf("%s %d: %+v", tt.method, tt.job, got)
		}
		if tt.event != "" {
			// The answer came after this connection's stream wrote the event.
			evs := watcher.events(job)
			if last := evs[len(evs)-1]; last.Header().Type != tt.event {
				t.Fatalf("%s answered before its event; last is %s", tt.method, last.Header().Type)
			}
		}
	}
	if !func() bool { j := h.d.job(job); return j != nil && !j.Suspended() }() {
		t.Fatal("job still suspended")
	}
	call[protocol.CancelResult](t, owner, "job/cancel", protocol.CancelParams{Job: job})
	// The outcome says who cancelled the job.
	if out := <-attached; out.Status != protocol.JobCancelled || out.Error == nil || out.Error.Message != errJobCancel.Error() {
		t.Fatalf("outcome %+v", out)
	}
	checkStream(t, watcher.events(job), "s")
}

func TestSuspendHoldsCooperativeRunner(t *testing.T) {
	h := startDaemon(t, nil)
	c := h.dial()
	job := call[protocol.JobOutcome](t, c, "job/submit", selftest("s", SelftestArgs{Steps: 3, StepMs: 50}, true)).Job
	call[protocol.ControlResult](t, c, "job/suspend", protocol.ControlParams{Job: job})
	time.Sleep(300 * time.Millisecond) // three 50 ms steps would have finished by now
	if _, done := h.d.job(job).Outcome(); done {
		t.Fatal("suspended job finished")
	}
	call[protocol.ControlResult](t, c, "job/resume", protocol.ControlParams{Job: job})
	out := call[protocol.JobOutcome](t, c, "job/attach", protocol.AttachParams{Job: job, FromSeq: 1 << 40})
	if out.Status != protocol.JobSucceeded {
		t.Fatalf("outcome %+v", out)
	}
}

func TestEnvAsk(t *testing.T) {
	h := startDaemon(t, nil)
	c := h.dial()
	c.env = map[string]string{"DB_URL": "secret-value"}
	out := call[protocol.JobOutcome](t, c, "job/submit", selftest("e", SelftestArgs{Steps: 1, AskEnv: []string{"DB_URL", "UNSET_ONE"}}, false))
	if out.Status != protocol.JobSucceeded {
		t.Fatalf("outcome %+v", out)
	}
	var lines []string
	for _, e := range c.events(out.Job) {
		if o, ok := e.(*protocol.Output); ok {
			lines = append(lines, o.Line)
		}
	}
	want := []string{"DB_URL is set", "UNSET_ONE is unset"}
	if len(lines) != 2 || lines[0] != want[0] || lines[1] != want[1] {
		t.Fatalf("output %q, want %q", lines, want)
	}

	// A client without the capability is not asked.
	plain := h.dial(func(o *transport.DialOptions) { o.Capabilities = nil })
	out = call[protocol.JobOutcome](t, plain, "job/submit", selftest("e2", SelftestArgs{Steps: 1, AskEnv: []string{"X"}}, false))
	for _, e := range plain.events(out.Job) {
		if o, ok := e.(*protocol.Output); ok && o.Stream != "stderr" {
			t.Fatalf("asked a client without envAsk: %q", o.Line)
		}
	}
}

// A daemon that restarts is the same daemon, which a dashboard goes on showing; that of another home
// is another.
func TestIdentityIsTheHomes(t *testing.T) {
	home := t.TempDir()
	identity := func(home string) string {
		h := startDaemonOn(t, home, "", nil)
		id := call[protocol.StatusResult](t, h.dial(), "daemon/status", nil).Identity.ID
		h.d.Shutdown(ModeNow, 0)
		h.waitDone()
		return id
	}
	first := identity(home)
	if again := identity(home); again != first {
		t.Errorf("the next process of the home is %q, was %q", again, first)
	}
	if other := identity(t.TempDir()); other == first {
		t.Errorf("another home's daemon is %q too", other)
	}
}

func TestStatus(t *testing.T) {
	h := startDaemon(t, func(c *Config) { c.BuildID = "b1"; c.LogPath = "/nonexistent/jkd.log" })
	c := h.dial()
	job := call[protocol.JobOutcome](t, c, "job/submit", selftest("st", SelftestArgs{Steps: 1, Block: true}, true)).Job
	st := call[protocol.StatusResult](t, c, "daemon/status", nil)
	if st.Version != testVersion || st.PID != os.Getpid() || st.Draining || st.BuildID != "b1" || st.Identity.ID == "" {
		t.Fatalf("status %+v", st)
	}
	if st.ActiveRequests != 1 {
		t.Fatalf("active requests %d, want 1 (this one)", st.ActiveRequests)
	}
	if len(st.Jobs) != 1 || st.Jobs[0].Job != job || st.Jobs[0].State != protocol.JobLive || st.Jobs[0].Verb != VerbSelftest {
		t.Fatalf("jobs %+v", st.Jobs)
	}
	if st.Memory.RSSBytes <= 0 || st.Host.Cores <= 0 || st.Log == nil || st.Log.Path == "" {
		t.Fatalf("vitals %+v %+v %+v", st.Memory, st.Host, st.Log)
	}
	call[protocol.ControlResult](t, c, "job/suspend", protocol.ControlParams{Job: job})
	st = call[protocol.StatusResult](t, c, "daemon/status", nil)
	if st.Jobs[0].State != protocol.JobSuspendedState {
		t.Fatalf("state %s", st.Jobs[0].State)
	}
}

// Nothing here races the drain. The job runs until the test lets it finish, and the attach that
// waits for its outcome is in flight before then: a drain ends when its jobs settle, and the daemon
// then answers the requests it holds and closes its connections, so a call sent after that point
// is answered "connection closed". The test once ran a 300 ms step instead: a loaded Windows
// desktop ended the drain before the status call, which failed so, and the successor the test never
// closed after that failure held jkd.lock against TempDir's cleanup (JK-E864V).
func TestDrainLetsJobsFinishAndFreesTheHome(t *testing.T) {
	release := make(chan struct{})
	h := startDaemon(t, func(c *Config) {
		c.Runner = RunnerFunc(func(ctx context.Context, j *Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
			select {
			case <-release:
				return protocol.JobOutcome{}, nil
			case <-ctx.Done():
				return protocol.JobOutcome{Status: protocol.JobCancelled}, nil
			}
		})
	})
	c := h.dial()
	job := call[protocol.JobOutcome](t, c, "job/submit", protocol.SubmitParams{Origin: "d", Verb: "build", Dir: "/work/app", Detach: true}).Job
	attached := make(chan protocol.JobOutcome, 1)
	go func() {
		var out protocol.JobOutcome
		if err := c.conn.Call(context.Background(), "job/attach", protocol.AttachParams{Job: job, FromSeq: 1 << 40}, &out); err != nil {
			t.Errorf("job/attach: %v", err)
		}
		attached <- out
	}()
	waitUntil(t, "attach reaching the daemon", func() bool { return h.d.active.Load() == 1 })
	res := call[protocol.ShutdownResult](t, c, "daemon/shutdown", protocol.ShutdownParams{Mode: ModeDrain})
	if !res.Draining || res.Jobs != 1 {
		t.Fatalf("shutdown %+v", res)
	}
	// New jobs are refused on an existing connection.
	err := c.conn.Call(context.Background(), "job/submit", selftest("late", SelftestArgs{}, false), nil)
	if !rpc.IsCode(err, rpc.CodeShuttingDown) {
		t.Fatalf("submit while draining: %v", err)
	}
	// The election is already free: a successor binds while the predecessor drains.
	succ, err := transport.Listen(transport.ListenOptions{Home: h.home})
	if err != nil {
		t.Fatalf("successor listen while draining: %v", err)
	}
	// Closed however the test ends: an open lock file stops TempDir's cleanup on Windows.
	t.Cleanup(func() { succ.Close() })
	// The predecessor still serves the connections it has.
	st := call[protocol.StatusResult](t, c, "daemon/status", nil)
	if !st.Draining || len(st.Jobs) != 1 || st.ActiveRequests != 2 {
		t.Fatalf("status while draining %+v", st)
	}
	close(release)
	if out := <-attached; out.Status != protocol.JobSucceeded {
		t.Fatalf("drained job outcome %+v", out)
	}
	h.waitDone()
	// The predecessor's exit did not remove the successor's files.
	if _, err := os.Stat(transport.Paths(h.home).PID); err != nil {
		t.Fatalf("successor pid file gone: %v", err)
	}
}

// The countdowns run on a clock the test drives, and the jobs run until the test releases them:
// nothing here waits on real time.
func TestShutdownWaitAndForce(t *testing.T) {
	tests := []struct {
		name   string
		params protocol.ShutdownParams
		want   protocol.JobStatus
		// why is the cancelled outcome's error: who cancelled the job ("" none).
		why string
	}{
		{"now cancels running jobs", protocol.ShutdownParams{Mode: ModeNow}, protocol.JobCancelled, sched.ErrForced.Error()},
		{"drain deadline forces", protocol.ShutdownParams{Mode: ModeDrain, DeadlineMs: 100, Wait: true}, protocol.JobCancelled, sched.ErrForced.Error()},
		{"drain and wait", protocol.ShutdownParams{Mode: ModeDrain, Wait: true}, protocol.JobSucceeded, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clock := newFakeClock()
			started := make(chan int64, 1)
			release := make(chan struct{})
			h := startDaemon(t, func(c *Config) {
				c.afterFunc = clock.afterFunc
				c.Runner = blockingRunner(started, release)
			})
			c := h.dial()
			watch := h.dial()
			job := call[protocol.JobOutcome](t, c, "job/submit", protocol.SubmitParams{Origin: "f", Verb: "build", Dir: "/work/app", Detach: true}).Job
			attached := make(chan protocol.JobOutcome, 1)
			go func() {
				var o protocol.JobOutcome
				_ = watch.conn.Call(context.Background(), "job/attach", protocol.AttachParams{Job: job}, &o)
				attached <- o
			}()
			recv(t, started, "job start")
			// The attach waiting for the outcome has reached the daemon: it streams the job's events.
			watch.waitEvent(t, job, ofType(protocol.EvJobStarted))
			shut := make(chan protocol.ShutdownResult, 1)
			go func() {
				res, err := rpc.CallResult[protocol.ShutdownResult](context.Background(), c.conn, "daemon/shutdown", tt.params)
				if err != nil {
					t.Errorf("daemon/shutdown: %v", err)
				}
				shut <- res
			}()
			switch {
			case tt.params.DeadlineMs > 0:
				dl := clock.nextArmed(t)
				if dl.d != time.Duration(tt.params.DeadlineMs)*time.Millisecond {
					t.Fatalf("drain deadline %s, want %dms", dl.d, tt.params.DeadlineMs)
				}
				dl.fire()
			case tt.want == protocol.JobSucceeded:
				// The waited drain holds its answer while the job runs: release the job once the stop
				// has begun.
				recv(t, h.d.Stopping(), "stop")
				select {
				case res := <-shut:
					t.Fatalf("waited shutdown answered %+v before its job settled", res)
				default:
				}
				close(release)
			}
			res := recv(t, shut, "shutdown answer")
			if !res.Draining {
				t.Fatalf("shutdown %+v", res)
			}
			if tt.params.Wait && res.Jobs != 0 {
				t.Fatalf("waited shutdown reports %d jobs", res.Jobs)
			}
			out := recv(t, attached, "job outcome")
			if out.Status != tt.want {
				t.Fatalf("job outcome %+v, want %s", out, tt.want)
			}
			if why := ""; out.Error != nil || tt.why != "" {
				if out.Error != nil {
					why = out.Error.Message
				}
				if why != tt.why {
					t.Errorf("outcome error %q, want %q", why, tt.why)
				}
			}
			h.waitDone()
		})
	}
}

func TestBadShutdownMode(t *testing.T) {
	h := startDaemon(t, nil)
	c := h.dial()
	err := c.conn.Call(context.Background(), "daemon/shutdown", protocol.ShutdownParams{Mode: "later"}, nil)
	if !rpc.IsCode(err, rpc.CodeInvalidParams) {
		t.Fatalf("err = %v", err)
	}
	if h.d.Draining() {
		t.Fatal("a bad request began a stop")
	}
}

// A running job keeps the daemon alive with no client connected; the countdown starts when it
// settles. The clock is the test's.
func TestIdleExit(t *testing.T) {
	clock := newFakeClock()
	started := make(chan int64, 1)
	release := make(chan struct{})
	h := startDaemon(t, func(c *Config) {
		c.IdleTimeout = time.Hour
		c.afterFunc = clock.afterFunc
		c.Runner = blockingRunner(started, release)
	})
	c := h.dial()
	job := call[protocol.JobOutcome](t, c, "job/submit", protocol.SubmitParams{Origin: "i", Verb: "build", Dir: "/work/app", Detach: true}).Job
	recv(t, started, "job start")
	c.conn.Close()
	h.waitSessions(0)
	if clock.anyLive() {
		t.Fatal("an idle countdown runs while a job does")
	}
	// Every countdown started so far fires, as stale timers would: none may stop the daemon.
	clock.fireAll()
	select {
	case <-h.d.Stopping():
		t.Fatal("stopped while a job ran")
	default:
	}
	if _, done := h.d.job(job).Outcome(); done {
		t.Fatal("job finished too early for this test")
	}
	// Drain what was armed before the job (the countdown at start).
	for len(clock.armed) > 0 {
		<-clock.armed
	}
	close(release)
	idle := clock.nextArmed(t)
	if idle.d != time.Hour {
		t.Fatalf("idle countdown %s, want 1h", idle.d)
	}
	idle.fire()
	h.waitDone()
}

// A daemon that still holds something a successor could not read back (Config.Holds: a running
// host, a graph in memory, an open request) starts its countdown over instead of stopping, and
// stops at the first countdown that ends with nothing held. Touch starts the countdown over too.
func TestIdleExitWaitsForWhatIsHeld(t *testing.T) {
	clock := newFakeClock()
	var mu sync.Mutex
	held := []string{"1 pack host(s) running"}
	h := startDaemon(t, func(c *Config) {
		c.IdleTimeout = 10 * time.Minute
		c.afterFunc = clock.afterFunc
		c.Holds = func() []string {
			mu.Lock()
			defer mu.Unlock()
			return held
		}
	})
	first := clock.nextArmed(t)
	first.fire()
	select {
	case <-h.d.Stopping():
		t.Fatal("stopped while something was held")
	default:
	}
	second := clock.nextArmed(t)
	if second.d != 10*time.Minute {
		t.Fatalf("the countdown started over with %s, want 10m", second.d)
	}
	h.d.Touch()
	third := clock.nextArmed(t)
	second.fire() // stale: Touch replaced it
	select {
	case <-h.d.Stopping():
		t.Fatal("a countdown Touch replaced stopped the daemon")
	default:
	}
	mu.Lock()
	held = nil
	mu.Unlock()
	third.fire()
	h.waitDone()
}

// A connection stops the countdown and its close starts a fresh one; a countdown that fires after
// it was stopped changes nothing.
func TestIdleTimerRearms(t *testing.T) {
	clock := newFakeClock()
	h := startDaemon(t, func(c *Config) {
		c.IdleTimeout = time.Hour
		c.afterFunc = clock.afterFunc
	})
	armed := clock.nextArmed(t) // at start: nothing connected
	for range 3 {
		c := h.dial()
		// The dial returns once the transport answered; the daemon stops the countdown when
		// it has the session, a moment later on a busy machine.
		waitUntil(t, "stop of the idle countdown by a connection", func() bool { return !armed.live() })
		clock.fireAll()
		select {
		case <-h.d.Stopping():
			t.Fatal("stopped while a client was connected")
		default:
		}
		c.conn.Close()
		armed = clock.nextArmed(t)
		if armed.d != time.Hour {
			t.Fatalf("idle countdown %s, want 1h", armed.d)
		}
	}
	armed.fire()
	h.waitDone()
}

// A stop that asks for the service manager's restart ends Serve with ErrRestart, a drained job's
// too, unless a later stop asked for none.
func TestShutdownForARestart(t *testing.T) {
	restart, stop := protocol.ShutdownParams{Mode: ModeDrain, Restart: true}, protocol.ShutdownParams{Mode: ModeNow}
	for _, tt := range []struct {
		name  string
		job   bool
		stops []protocol.ShutdownParams
		want  error
	}{
		{"a stop", false, []protocol.ShutdownParams{{Mode: ModeDrain}}, nil},
		{"a restart", false, []protocol.ShutdownParams{restart}, ErrRestart},
		{"a restart, its job ended", true, []protocol.ShutdownParams{restart, {Mode: ModeNow, Restart: true}}, ErrRestart},
		{"a stop after it", true, []protocol.ShutdownParams{restart, stop}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := startDaemon(t, nil)
			c := h.dial()
			if tt.job {
				call[protocol.JobOutcome](t, c, "job/submit", selftest("x", SelftestArgs{Steps: 1, Block: true}, true))
			}
			for _, p := range tt.stops {
				call[protocol.ShutdownResult](t, c, "daemon/shutdown", p)
			}
			if err := recv(t, h.done, "return of Serve"); !errors.Is(err, tt.want) {
				t.Errorf("Serve ended with %v, want %v", err, tt.want)
			}
		})
	}
}

func TestServeContextForces(t *testing.T) {
	home := t.TempDir()
	ln, err := transport.Listen(transport.ListenOptions{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := New(Config{Listener: ln, Version: testVersion})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Serve(ctx) }()
	<-d.Ready()
	h := &harness{t: t, home: home, d: d}
	c := h.dial()
	job := call[protocol.JobOutcome](t, c, "job/submit", selftest("x", SelftestArgs{Steps: 1, Block: true}, true)).Job
	cancel()
	if err := recv(t, done, "return of Serve"); err != nil {
		t.Fatal(err)
	}
	if out, _ := d.job(job).Outcome(); out.Status != protocol.JobCancelled {
		t.Fatalf("outcome %+v", out)
	}
}

func TestTCPTransport(t *testing.T) {
	home := t.TempDir()
	h := startDaemonOn(t, home, "tcp", nil)
	c := h.dial(func(o *transport.DialOptions) { o.Transport = "tcp" })
	out := call[protocol.JobOutcome](t, c, "job/submit", selftest("t", SelftestArgs{Steps: 2}, false))
	if out.Status != protocol.JobSucceeded {
		t.Fatalf("outcome %+v", out)
	}
	checkStream(t, c.events(out.Job), "t")

	// A client holding the wrong token learns nothing and is told no daemon answers there.
	p := transport.Paths(home)
	good, _ := os.ReadFile(p.Token)
	if err := os.WriteFile(p.Token, []byte("wrong\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
	defer cancel()
	_, _, err := transport.Dial(ctx, transport.DialOptions{Home: home, Version: testVersion, Transport: "tcp"})
	if !errors.Is(err, transport.ErrNoDaemon) {
		t.Fatalf("wrong token: %v", err)
	}
	_ = os.WriteFile(p.Token, good, 0o600)
}

func TestMainElection(t *testing.T) {
	home := t.TempDir()
	h := startDaemon(t, nil)
	_ = h
	ln, err := transport.Listen(transport.ListenOptions{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	err = Main(context.Background(), Options{Home: home, Version: testVersion})
	if !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("Main with the home taken: %v", err)
	}
	if _, err := os.Stat(transport.Paths(home).Log); !os.IsNotExist(err) {
		t.Fatalf("a losing Main touched the log: %v", err)
	}
}

// A connection that never says hello is closed after the hello deadline, so it cannot hold the
// daemon past its idle exit (review C15).
func TestSilentConnectionDoesNotBlockIdleExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("raw dial is a Unix socket here")
	}
	h := startDaemon(t, func(c *Config) {
		c.IdleTimeout = 100 * time.Millisecond
		c.HelloTimeout = 200 * time.Millisecond
	})
	nc, err := transport.Connect(context.Background(), h.home, "")
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	_ = nc.SetReadDeadline(time.Now().Add(hungAfter))
	if _, err := nc.Read(make([]byte, 1)); err == nil {
		t.Fatal("the daemon wrote to a connection that said nothing")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal(hung("close of the silent connection"))
	}
	h.waitDone()
}
