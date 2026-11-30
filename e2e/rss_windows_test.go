package e2e

import (
	"time"

	"jumpkick.build/jk/internal/proc"
)

// pidRSS is a process's working set in bytes (proc.LiveRSS: K32GetProcessMemoryInfo); 0 when
// unknown.
func pidRSS(pid int) int64 {
	v, err := proc.LiveRSS{}.TreeRSS(pid)
	if err != nil || v < 0 {
		return 0
	}
	return v
}

// pidCPU is unknown on Windows here.
func pidCPU(int) time.Duration { return 0 }
