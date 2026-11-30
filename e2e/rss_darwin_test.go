package e2e

import (
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// pidRSS is a process's resident set in bytes, as ps reports it (macOS has no /proc, and
// proc_pid_rusage needs cgo); 0 when unknown.
func pidRSS(pid int) int64 {
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	kb, _ := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	return kb << 10
}

// pidCPU is unknown on macOS without cgo.
func pidCPU(int) time.Duration { return 0 }
