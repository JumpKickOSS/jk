package daemon

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// Housekeeping (the cache's retention, review C10) runs at idle boundaries, yields to a job
// that arrives, and after maintainYields yields in a row runs to the end.
func TestHousekeepingRunsWhenIdleAndYieldsToJobs(t *testing.T) {
	type pass struct {
		cancelled bool
	}
	started := make(chan context.Context, 16)
	ended := make(chan pass, 16)
	release := make(chan struct{})
	h := startDaemon(t, func(c *Config) {
		c.MaintainAfter = 20 * time.Millisecond
		c.Maintain = func(ctx context.Context) {
			started <- ctx
			select {
			case <-ctx.Done():
			case <-release:
			}
			ended <- pass{cancelled: ctx.Err() != nil}
		}
	})
	c := h.dial()
	wait := func(what string) context.Context {
		t.Helper()
		select {
		case ctx := <-started:
			return ctx
		case <-time.After(5 * time.Second):
			t.Fatalf("no housekeeping pass %s", what)
		}
		return nil
	}
	for i := 0; i < maintainYields; i++ {
		wait(fmt.Sprintf("%d after the daemon went idle", i))
		// A job arrives: the pass yields.
		out := call[protocol.JobOutcome](t, c, "job/submit", selftest("m", SelftestArgs{Steps: 1}, false))
		if out.Status != protocol.JobSucceeded {
			t.Fatalf("job %+v", out)
		}
		if p := <-ended; !p.cancelled {
			t.Fatalf("pass %d did not yield to the job", i)
		}
	}
	// The next pass must finish: a job does not cancel it.
	ctx := wait("after the yields")
	call[protocol.JobOutcome](t, c, "job/submit", selftest("m", SelftestArgs{Steps: 1}, false))
	if ctx.Err() != nil {
		t.Fatal("a pass that must finish was cancelled by a job")
	}
	close(release)
	if p := <-ended; p.cancelled {
		t.Fatal("the must-finish pass was cancelled")
	}
	// And the cycle starts over at the next boundary.
	wait("after the job settled")
}

// A pass that is slow to yield (it returns well after its job settled and the quiet after it
// passed) is still the only pass: the next starts after it has returned, and yields to a job in
// its turn. Before, the countdown started a second pass beside the first, and the first, ending,
// cleared the second's cancel: a job no longer made the second yield.
func TestHousekeepingPassSlowToYieldIsTheOnlyPass(t *testing.T) {
	var running, most atomic.Int32
	started := make(chan struct{}, 16)
	ended := make(chan bool, 16)
	var slow atomic.Bool
	slow.Store(true)
	h := startDaemon(t, func(c *Config) {
		c.MaintainAfter = 10 * time.Millisecond
		c.Maintain = func(ctx context.Context) {
			if n := running.Add(1); n > most.Load() {
				most.Store(n)
			}
			started <- struct{}{}
			<-ctx.Done()
			if slow.CompareAndSwap(true, false) {
				time.Sleep(300 * time.Millisecond) // the job settles and the quiet passes meanwhile
			}
			running.Add(-1)
			ended <- true
		}
	})
	c := h.dial()
	next := func(what string) {
		t.Helper()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatalf("no housekeeping pass %s", what)
		}
	}
	yields := func(what string) {
		t.Helper()
		select {
		case <-ended:
		case <-time.After(5 * time.Second):
			t.Fatalf("the pass %s did not yield to the job", what)
		}
	}
	next("after the daemon went idle")
	call[protocol.JobOutcome](t, c, "job/submit", selftest("m", SelftestArgs{Steps: 1}, false))
	yields("that is slow")
	next("after the slow pass returned")
	call[protocol.JobOutcome](t, c, "job/submit", selftest("m", SelftestArgs{Steps: 1}, false))
	yields("after the slow one")
	if n := most.Load(); n != 1 {
		t.Fatalf("%d housekeeping passes ran at once", n)
	}
}
