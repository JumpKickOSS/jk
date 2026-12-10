package e2e

import (
	"time"

	"golang.org/x/sys/windows"
)

// processCPU is the CPU this process has spent, user and kernel. Windows keeps no total for a
// process's ended children, so a child's work alone is not counted here; the Unix gates count it.
func processCPU() time.Duration {
	var creation, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(windows.CurrentProcess(), &creation, &exit, &kernel, &user) != nil {
		return 0
	}
	// A FILETIME counts 100 ns intervals.
	ticks := func(f windows.Filetime) int64 { return int64(f.HighDateTime)<<32 | int64(f.LowDateTime) }
	return time.Duration((ticks(kernel) + ticks(user)) * 100)
}
