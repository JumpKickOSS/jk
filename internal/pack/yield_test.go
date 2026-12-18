package pack

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/protocol"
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

// A plan holds every host it calls from its first call to its end: a yield asked between two of
// its calls (the host idle for an instant between member/read and plan/actions, as when a group
// root's members plan at once and their hosts' leases fill the budget) stops the host only once
// the plan ends, so the plan's later calls find what its earlier ones told the host. Outside a
// plan the same yield stops the idle host at once.
func TestAPlanHoldsTheHostsItCalls(t *testing.T) {
	for _, tc := range []struct {
		name     string
		plan     bool
		wantStop bool // the yield between the calls stops the host before the second call
	}{
		{"in a plan", true, false},
		{"outside a plan", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWS(t, nil)
			w.register("toy", 600_000)
			m := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
			host, err := w.m.Host("toy")
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			holds := &planHolds{}
			if tc.plan {
				ctx = withPlanHolds(ctx, holds)
			}
			read := func() {
				t.Helper()
				if _, err := host.ReadMember(ctx, protocol.MemberReadParams{Member: m.ID, Dir: m.Dir, Tables: m.Tables}); err != nil {
					t.Fatal(err)
				}
			}
			read()
			hostResident{host.current()}.Yield()
			if stopped := !host.Status().Running; stopped != tc.wantStop {
				t.Fatalf("after a yield between two calls the host stopped: %v, want %v", stopped, tc.wantStop)
			}
			read()
			if got, want := host.Status().Starts, map[bool]int{true: 1, false: 2}[tc.plan]; got != want {
				t.Errorf("host started %d times, want %d", got, want)
			}
			holds.end()
			if tc.plan {
				deadline := time.Now().Add(10 * time.Second)
				for host.Status().Running && time.Now().Before(deadline) {
					time.Sleep(5 * time.Millisecond)
				}
				if host.Status().Running {
					t.Error("the host asked to yield during the plan still runs after the plan ended")
				}
			}
			if read(); host.Status().Inflight != 0 {
				t.Errorf("a call after the plan ended left %d in flight", host.Status().Inflight)
			}
		})
	}
}

// A yield the ledger asks of a host whose lease is granted but whose start has not ended (its
// describe unanswered) takes effect as one asked while busy: the host exits when the request that
// started it ends. The ledger asks each lease once, so a yield dropped while the host started kept
// its room until the idle bound (ticket JK-ZTP8N: a group root's warm-up waited on it).
func TestYieldAskedOfAStartingHostTakesEffectWhenItGoesIdle(t *testing.T) {
	for _, tc := range []struct {
		name     string
		yield    bool
		wantStop bool
	}{
		{"asked while starting", true, true},
		{"not asked", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate := filepath.Join(t.TempDir(), "describe")
			w := newWS(t, nil, withEnv("JK_TOY_DESCRIBE_GATE="+gate))
			w.register("toy", 600_000)
			m := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
			host, err := w.m.Host("toy")
			if err != nil {
				t.Fatal(err)
			}
			read := make(chan error, 1)
			go func() {
				_, err := host.ReadMember(context.Background(), protocol.MemberReadParams{Member: m.ID, Dir: m.Dir, Tables: m.Tables})
				read <- err
			}()
			starting := func() bool {
				p := host.current()
				if p == nil {
					return false
				}
				p.mu.Lock()
				defer p.mu.Unlock()
				return p.starting != nil
			}
			for deadline := time.Now().Add(10 * time.Second); !starting(); time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the host never started")
				}
			}
			if tc.yield {
				hostResident{host.current()}.Yield()
			}
			if err := os.WriteFile(gate, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := <-read; err != nil {
				t.Fatal(err)
			}
			var stopped bool
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
				if stopped = !host.Status().Running; stopped {
					break
				}
				if !tc.wantStop && time.Now().After(deadline.Add(-4500*time.Millisecond)) {
					break // half a second still running is enough for the host not asked
				}
			}
			if stopped != tc.wantStop {
				t.Fatalf("after its first request ended the host stopped: %v, want %v", stopped, tc.wantStop)
			}
		})
	}
}

// A host asked to yield while busy stops on its own once idle; the manager's Shutdown that comes
// while that stop is under way returns only when the process is gone. Before, the stop ran on a
// goroutine nobody waited for, and Shutdown found no process to stop and returned with the host
// still answering pack/shutdown (a test's directory then could not be removed on Windows, and
// jkd's Close could return with a child alive). The host here never answers pack/shutdown, so the
// stop ends at its grace with a kill.
func TestShutdownWaitsForAHostStoppingAfterItsYield(t *testing.T) {
	dir := t.TempDir()
	gate := filepath.Join(dir, "describe")
	w := newWS(t, nil, withEnv("JK_TOY_DESCRIBE_GATE="+gate, "JK_TOY_SHUTDOWN_GATE="+filepath.Join(dir, "never")))
	w.register("toy", 600_000)
	m := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
	host, err := w.m.Host("toy")
	if err != nil {
		t.Fatal(err)
	}
	read := make(chan error, 1)
	go func() {
		_, err := host.ReadMember(context.Background(), protocol.MemberReadParams{Member: m.ID, Dir: m.Dir, Tables: m.Tables})
		read <- err
	}()
	var p *hostProc
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		if p = host.current(); p != nil {
			p.mu.Lock()
			starting := p.starting != nil
			p.mu.Unlock()
			if starting {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the host never started")
		}
	}
	hostResident{p}.Yield()
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := <-read; err != nil {
		t.Fatal(err)
	}
	if host.Status().Running {
		t.Fatal("the host asked to yield still runs after its request ended")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := w.m.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if pids := toyProcesses(w.log); len(pids) > 0 {
		t.Fatalf("Shutdown returned with the yielded host still running: pids %v", pids)
	}
}
