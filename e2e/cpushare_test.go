package e2e

import (
	"runtime"
	"sync"
	"time"
)

// cpuShare is the share of a CPU a busy thread gets on this machine now: one spinning thread per
// processor the Go runtime runs on, each locked to its own operating-system thread, spin for d,
// and the mean of their CPU time over the wall is the answer. 1 on an idle machine, about
// CPUs/load on a loaded one (0.5 with as many busy loops beside it as CPUs). A wall limit on
// CPU-bound work, scaled by it, is held against the machine as it is at the same time, not as
// it was when the limit was set. ok false where a thread's CPU time is not measured.
func cpuShare(d time.Duration) (share float64, ok bool) {
	n := runtime.GOMAXPROCS(0)
	shares := make([]float64, n)
	measured := make([]bool, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			c0, ok := threadCPU()
			if !ok {
				return
			}
			t0 := time.Now()
			for time.Since(t0) < d {
			}
			c1, _ := threadCPU()
			shares[i], measured[i] = float64(c1-c0)/float64(time.Since(t0)), true
		})
	}
	wg.Wait()
	var sum float64
	for i, s := range shares {
		if !measured[i] {
			return 0, false
		}
		sum += s
	}
	// Never under a hundredth: a scaled limit stays finite, the test's timeout above it.
	return min(1, max(0.01, sum/float64(n))), true
}
