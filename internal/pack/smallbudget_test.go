package pack

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/pack/internal/toypack"
	"jumpkick.build/jk/internal/proc"
)

// A group root's first build under a small memory budget (ticket JK-VEZWM): every workspace's job
// runs at once under one ledger, and an execution holds its worker (or the host serving its pool)
// while it waits for the lease of the processes it starts. That worker's room comes back only once
// the execution ends. At jk-examples' root at 4 GiB a host start at the head of the line waited for
// a busy host it had asked to yield, while that host's executions' children waited behind the
// start; and two workers whose executions each wait for room the other holds wait for good. Here
// the toy hosts run in process (no lease) and each workspace's toy worker is its own process under
// the shared ledger; the budget holds one worker and its execution's processes, or two workers.
func TestWorkersWaitingForTheirExecutionsChildrenUnderASmallBudgetFinish(t *testing.T) {
	const workerBytes, childMiB = 64 << 20, 32 // the toy worker's declared memory; the compile's cost.childBytes
	for _, tc := range []struct {
		name   string
		budget int64
		// together: both workspaces' workers are leased before either execution asks for its
		// processes; else the second workspace's worker start waits in line first.
		together bool
	}{
		{"a worker start ahead of a busy worker's processes", workerBytes + childMiB<<20, false},
		{"two busy workers, each short of what the other holds", 2 * workerBytes, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logMu sync.Mutex
			var lines []string
			leases := proc.NewLeases(proc.LeaseConfig{
				Capacity: func() int64 { return tc.budget }, Slots: func() int { return 16 },
				WaitAtMost: time.Hour,
				Log: func(s string) {
					logMu.Lock()
					lines = append(lines, s)
					logMu.Unlock()
				},
			})
			var wss []*ws
			var members []Member
			for range 2 {
				w := newWS(t, nil, withConfig(func(c *Config) { c.Leases = leases }))
				opt := toypack.Options{Pack: "toy", Log: w.log}
				if err := w.m.RegisterInProcess(InProcess{
					Pack: "toy",
					Host: func(ctx context.Context, rwc ioRWC) error { return toypack.ServeHost(ctx, rwc, opt) },
				}); err != nil {
					t.Fatal(err)
				}
				wss = append(wss, w)
				members = append(members, w.member("lib", "toy", fmt.Sprintf(`{"childMiB":%d}`, childMiB), map[string]string{"src/a.txt": "x\n"}))
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan string, 2)
			run := func(i int) {
				r, err := wss[i].m.Run(ctx, wss[i].s, "job", wss[i].plan(members[i]), RunOptions{Sink: wss[i]}, nil, 0)
				switch {
				case err != nil:
					done <- fmt.Sprintf("workspace %d: %v", i, err)
				case !r.Success:
					done <- fmt.Sprintf("workspace %d: %v", i, statuses(r))
				default:
					done <- fmt.Sprintf("workspace %d: ok", i)
				}
			}
			var mu sync.Mutex
			leased := 0
			both := make(chan struct{})
			afterWorkerLease = func(*worker) {
				mu.Lock()
				leased++
				n := leased
				mu.Unlock()
				switch {
				case tc.together && n == 2:
					close(both)
				case tc.together:
					select {
					case <-both:
					case <-time.After(hungAfter):
						t.Error(hung("second worker lease"))
					}
				case n == 1:
					// The other workspace's worker start waits for room this worker holds.
					go run(1)
					for deadline := time.Now().Add(hungAfter); leases.Queued() == 0; time.Sleep(5 * time.Millisecond) {
						if time.Now().After(deadline) {
							t.Error(hung("lease waiting for the room this worker holds"))
							break
						}
					}
				}
			}
			t.Cleanup(func() { afterWorkerLease = nil })
			go run(0)
			if tc.together {
				go run(1)
			}
			timeout := time.After(hungAfter)
			for range 2 {
				select {
				case got := <-done:
					if !strings.HasSuffix(got, ": ok") {
						t.Error(got)
					}
				case <-timeout:
					logMu.Lock()
					t.Fatalf("%s, each execution's processes behind room only it frees; ledger: %+v; log: %q",
						hung("end of the workspaces' builds"), leases.Snapshot(), lines)
				}
			}
		})
	}
}
