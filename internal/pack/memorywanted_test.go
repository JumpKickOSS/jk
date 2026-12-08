package pack

import (
	"bytes"
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/pack/internal/toypack"
	"jumpkick.build/jk/internal/proc"
)

// An execution that starts processes asks its worker to give back what it keeps warm only for
// speed (worker/trim with memoryWanted) before they start, when the budget is short for them, and
// never when it is roomy: an idle or run-ended trim keeps that state, because closing it costs the
// edits that follow (the Java pack's idle plugin loaders: e2e/BENCH.md, "Branch host-rest").
func TestAWorkerGivesBackWhatItKeepsWarmOnlyWhenItsExecutionsProcessesAreShortOfMemory(t *testing.T) {
	const workerMiB, childMiB, reserveMiB = 64, 32, 8 // the toy worker's declared memory; the compile's cost
	for _, tc := range []struct {
		name   string
		budget int64
		want   bool
	}{
		{"roomy: the worker keeps its warm state", 1 << 30, false},
		{"the processes fit at their reservation, not at their ceiling", (workerMiB + 2*reserveMiB) << 20, true},
		{"the processes get less than their reservation", (workerMiB + reserveMiB/2) << 20, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var order []string // "wanted" for a memory-wanted trim, "execute" for worker/execute, as jkd sent them
			var lines []string
			leases := proc.NewLeases(proc.LeaseConfig{
				Capacity: func() int64 { return tc.budget }, Slots: func() int { return 16 },
				WaitAtMost: time.Minute,
			})
			w := newWS(t, nil, withConfig(func(c *Config) {
				c.Leases = leases
				c.TrimAfter = time.Hour
				c.Tap = func(_ string, fromJkd bool, line []byte) {
					if !fromJkd {
						return
					}
					mu.Lock()
					defer mu.Unlock()
					switch {
					case bytes.Contains(line, []byte(`"worker/trim"`)) && bytes.Contains(line, []byte(`"memoryWanted":true`)):
						order = append(order, "wanted")
					case bytes.Contains(line, []byte(`"worker/execute"`)):
						order = append(order, "execute")
					}
				}
				logf := c.Logf
				c.Logf = func(f string, a ...any) {
					mu.Lock()
					lines = append(lines, fmt.Sprintf(f, a...))
					mu.Unlock()
					logf(f, a...)
				}
			}))
			opt := toypack.Options{Pack: "toy", Log: w.log}
			if err := w.m.RegisterInProcess(InProcess{
				Pack: "toy",
				Host: func(ctx context.Context, rwc ioRWC) error { return toypack.ServeHost(ctx, rwc, opt) },
			}); err != nil {
				t.Fatal(err)
			}
			lib := w.member("lib", "toy", fmt.Sprintf(`{"childMiB":%d,"childReserveMiB":%d}`, childMiB, reserveMiB), map[string]string{"src/a.txt": "x\n"})
			if r := w.run(context.Background(), w.plan(lib)); !r.Success {
				t.Fatalf("run: %v", statuses(r))
			}
			mu.Lock()
			defer mu.Unlock()
			wanted, firstExec := 0, -1
			for i, o := range order {
				if o == "wanted" {
					wanted++
					if firstExec >= 0 {
						t.Errorf("the memory-wanted trim came after the execution it was for: %q", order)
					}
				} else if firstExec < 0 {
					firstExec = i
				}
			}
			switch {
			case tc.want && wanted != 1:
				t.Errorf("%d memory-wanted trims, want 1 before the execution (budget %s): %q; log: %q", wanted, proc.FormatBytes(tc.budget), order, lines)
			case !tc.want && wanted != 0:
				t.Errorf("%d memory-wanted trims under a roomy budget, want none: %q; log: %q", wanted, order, lines)
			}
		})
	}
}
