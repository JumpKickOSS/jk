package pack

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/proc"
)

// A lease that waits on room a busy host holds asks the host to yield; the host exits as soon as
// its last request ends, and the lease is granted then, not at the host's idle-out (ticket
// JK-XCSYW: assertj-core:java:test waited 593 s, the ten minutes of a host asked while it planned).
// A request that arrives after the ask keeps the host up until it too ends.
func TestYieldAskedOfABusyHostTakesEffectWhenItGoesIdle(t *testing.T) {
	for _, tc := range []struct {
		name  string
		holds int // requests in flight when the yield is asked, released one by one
	}{
		{"one request in flight", 1},
		{"two requests in flight", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var lines []string
			w := newWS(t, nil, withConfig(func(c *Config) {
				c.Leases = proc.NewLeases(proc.LeaseConfig{
					Capacity: func() int64 { return 64 << 20 }, Slots: func() int { return 4 },
					WaitAtMost: time.Minute,
					Log: func(s string) {
						mu.Lock()
						lines = append(lines, s)
						mu.Unlock()
					},
				})
			}))
			w.register("toy", 600_000) // a ten-minute idle-out, which the lease must not wait for
			host, err := w.m.Host("toy")
			if err != nil {
				t.Fatal(err)
			}
			var releases []func()
			for range tc.holds {
				release, err := host.Hold(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				releases = append(releases, release)
			}
			granted := make(chan time.Time, 1)
			go func() {
				g, err := w.m.cfg.Leases.Acquire(context.Background(), proc.Demand{Bytes: 48 << 20, Ceiling: 48 << 20, Owner: "step"})
				if err != nil {
					t.Error(err)
					granted <- time.Time{}
					return
				}
				granted <- time.Now()
				g.Release()
			}()
			asked := func() bool {
				mu.Lock()
				defer mu.Unlock()
				return strings.Contains(fmt.Sprint(lines), "asking ")
			}
			for deadline := time.Now().Add(10 * time.Second); !asked(); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the ledger never asked the busy host to yield")
				}
			}
			for i, release := range releases {
				select {
				case <-granted:
					t.Fatalf("the lease was granted with %d of the host's requests still in flight", len(releases)-i)
				case <-time.After(100 * time.Millisecond):
				}
				if !host.Status().Running {
					t.Fatalf("the host exited with %d requests in flight", len(releases)-i)
				}
				release()
			}
			idle := time.Now()
			select {
			case at := <-granted:
				if at.IsZero() {
					return
				}
				t.Logf("granted %s after the host went idle", at.Sub(idle).Round(time.Millisecond))
			case <-time.After(10 * time.Second):
				t.Fatal("the lease still waits 10 s after the host asked to yield went idle (it waits for the idle-out)")
			}
			if host.Status().Running {
				t.Error("the host asked to yield still runs")
			}
		})
	}
}
