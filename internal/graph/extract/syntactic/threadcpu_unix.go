//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package syntactic

import (
	"time"

	"golang.org/x/sys/unix"
)

// threadCPU is the CPU time the calling OS thread has used; ok false when the platform cannot
// say. The caller keeps its goroutine on one thread (runtime.LockOSThread) between two reads.
func threadCPU() (time.Duration, bool) {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_THREAD_CPUTIME_ID, &ts); err != nil {
		return 0, false
	}
	return time.Duration(ts.Nano()), true
}
