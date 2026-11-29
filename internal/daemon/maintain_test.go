package daemon

import (
	"context"
	"fmt"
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
