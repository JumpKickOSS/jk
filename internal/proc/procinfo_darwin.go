package proc

import (
	"errors"
	"os"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

func selfPID() int { return os.Getpid() }

// ProcessAlive reports whether pid names a live process.
func ProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// startWord is pid's start instant in microseconds, as the kernel noted it when the process
// started; "" when unknown.
func startWord(pid int) string {
	t, ok := ProcessStart(pid)
	if !ok {
		return ""
	}
	return strconv.FormatInt(t.UnixMicro(), 10)
}

// ProcessStart reports when pid started.
func ProcessStart(pid int) (time.Time, bool) {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || k == nil || k.Proc.P_pid != int32(pid) {
		return time.Time{}, false
	}
	tv := k.Proc.P_starttime
	return time.Unix(int64(tv.Sec), int64(tv.Usec)*1000), true
}

// ownSpace is "": the processes of this OS see each other by one set of numbers.
func ownSpace() string { return "" }
