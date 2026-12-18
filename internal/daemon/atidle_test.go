package daemon

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// AtIdle runs at an idle boundary and on RunAtIdle only while no job runs; a job submitted while
// it runs waits for it; asked to, the daemon then stops when no client holds a session.
func TestAtIdle(t *testing.T) {
	var runs, overlapped atomic.Int32
	var inJob atomic.Bool
	stop := atomic.Bool{}
	h := startDaemon(t, func(c *Config) {
		c.MaintainAfter = 20 * time.Millisecond
		c.Maintain = func(context.Context) {}
		c.AtIdle = func() bool {
			if inJob.Load() {
				overlapped.Add(1)
			}
			runs.Add(1)
			time.Sleep(50 * time.Millisecond)
			return stop.Load()
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for runs.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if runs.Load() == 0 {
		t.Fatal("AtIdle did not run at the first idle boundary")
	}
	c := h.dial()
	// A job that blocks: RunAtIdle does not run AtIdle beside it.
	before := runs.Load()
	sub := call[protocol.JobOutcome](t, c, "job/submit", selftest("m", SelftestArgs{Steps: 1, Block: true}, true))
	inJob.Store(true)
	if h.d.RunAtIdle() {
		t.Error("RunAtIdle ran while a job ran")
	}
	if runs.Load() != before {
		t.Error("AtIdle ran beside a job")
	}
	call[protocol.CancelResult](t, c, "job/cancel", protocol.CancelParams{Job: sub.Job})
	for h.d.live() > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	inJob.Store(false)
	if overlapped.Load() != 0 {
		t.Errorf("AtIdle overlapped a job %d times", overlapped.Load())
	}
	// Asked to stop with a session open: it keeps serving.
	stop.Store(true)
	if !h.d.RunAtIdle() || h.d.Draining() {
		t.Fatal("a daemon with a session stopped at AtIdle's request")
	}
	c.conn.Close()
	for h.d.sessionCount() > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	h.d.RunAtIdle()
	h.waitDone(5 * time.Second)
}

func (d *Daemon) live() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.liveJobs
}

func (d *Daemon) sessionCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.sessions)
}

// A job submitted while AtIdle runs waits for it, and starts after it.
func TestAtIdleHoldsTheNextJob(t *testing.T) {
	entered, ended := make(chan struct{}), atomic.Int64{}
	h := startDaemon(t, func(c *Config) {
		c.AtIdle = func() bool {
			close(entered)
			time.Sleep(200 * time.Millisecond)
			ended.Store(time.Now().UnixNano())
			return false
		}
	})
	c := h.dial()
	go h.d.RunAtIdle()
	<-entered
	out := call[protocol.JobOutcome](t, c, "job/submit", selftest("m", SelftestArgs{Steps: 1}, false))
	if out.Status != protocol.JobSucceeded {
		t.Fatalf("job %+v", out)
	}
	if ended.Load() == 0 || time.Now().UnixNano() < ended.Load() {
		t.Fatal("the job ran beside AtIdle")
	}
}

// A connected client's off switch holds the background update off while it is connected; CI=true
// first.
func TestUpdatesHeldBy(t *testing.T) {
	h := startDaemon(t, nil)
	if got := h.d.UpdatesHeldBy(); got != "" {
		t.Fatalf("no client: %q", got)
	}
	off := func(why string) func(*transport.DialOptions) {
		return func(o *transport.DialOptions) { o.UpdatesOff = why }
	}
	h.dial(off(""))
	a := h.dial(off("JK_AUTO_UPDATE=0"))
	if got := h.d.UpdatesHeldBy(); got != "JK_AUTO_UPDATE=0" {
		t.Errorf("one client off: %q", got)
	}
	b := h.dial(off("CI=true"))
	if got := h.d.UpdatesHeldBy(); got != "CI=true" {
		t.Errorf("a CI client: %q", got)
	}
	a.conn.Close()
	b.conn.Close()
	deadline := time.Now().Add(5 * time.Second)
	for h.d.UpdatesHeldBy() != "" && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := h.d.UpdatesHeldBy(); got != "" {
		t.Errorf("the clients that held it left: %q", got)
	}

	// A job holds its client's switch until it ends, the client gone or not.
	c := h.dial(off("JK_AUTO_UPDATE=0"))
	sub := call[protocol.JobOutcome](t, c, "job/submit", selftest("m", SelftestArgs{Steps: 1, Block: true}, true))
	c.conn.Close()
	time.Sleep(100 * time.Millisecond)
	if got := h.d.UpdatesHeldBy(); got != "JK_AUTO_UPDATE=0" {
		t.Errorf("a running job of a client that left: %q", got)
	}
	other := h.dial(off(""))
	call[protocol.CancelResult](t, other, "job/cancel", protocol.CancelParams{Job: sub.Job})
	for h.d.live() > 0 && time.Now().Before(deadline.Add(5*time.Second)) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := h.d.UpdatesHeldBy(); got != "" {
		t.Errorf("the job ended: %q", got)
	}
}
