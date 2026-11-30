//go:build unix

package e2e

import (
	"syscall"
	"time"
)

// childrenCPU is the user and system time of this process's reaped children so far.
func childrenCPU() time.Duration {
	var ru syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_CHILDREN, &ru) != nil {
		return 0
	}
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}
