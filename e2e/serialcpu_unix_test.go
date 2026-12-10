//go:build unix

package e2e

import (
	"syscall"
	"time"
)

// processCPU is the CPU this process and its children that have been waited for have spent, user
// and system: a child's (a go build, a jk run, a child test binary) counts once it has ended.
func processCPU() time.Duration {
	var total time.Duration
	for _, who := range []int{syscall.RUSAGE_SELF, syscall.RUSAGE_CHILDREN} {
		var ru syscall.Rusage
		if syscall.Getrusage(who, &ru) == nil {
			total += time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
		}
	}
	return total
}
