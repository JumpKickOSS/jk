//go:build !linux && !darwin && !windows

package proc

import (
	"errors"
	"os"
	"syscall"
	"time"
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

// startWord is unknown on this OS.
func startWord(int) string { return "" }

// ProcessStart is unknown on this OS.
func ProcessStart(int) (time.Time, bool) { return time.Time{}, false }

// ownSpace is "": the processes of this OS see each other by one set of numbers.
func ownSpace() string { return "" }
