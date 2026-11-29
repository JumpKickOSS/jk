//go:build !windows

package daemon

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// hangup is SIGHUP, ignored: a detached daemon has no terminal to lose.
func hangup() os.Signal { return syscall.SIGHUP }

// redirectStdio points this process's stdout and stderr at f (the rolled log).
func redirectStdio(f *os.File) {
	_ = unix.Dup2(int(f.Fd()), 1)
	_ = unix.Dup2(int(f.Fd()), 2)
}
