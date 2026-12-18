//go:build !windows

package main

import (
	"os"
	"os/signal"
	"syscall"
)

// exitStatus is a finished program's status as the shell reports it: its code, or 128+n when
// signal n ended it.
func exitStatus(st *os.ProcessState) int {
	if ws, ok := st.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return st.ExitCode()
}

func isInterrupt(s os.Signal) bool { return s == os.Interrupt }

// catchBrokenPipe makes a write to a closed pipe on stdout or stderr fail with EPIPE instead of
// ending the process with SIGPIPE, until the returned func gives the signal back its default
// action (an exec'd program gets the default either way: a caught signal resets on exec).
func catchBrokenPipe() (stop func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGPIPE)
	return func() { signal.Stop(ch) }
}

// rerunAs replaces this process with exe given argv (argv[0] kept), its environment as it is.
func rerunAs(exe string, argv []string) error {
	return syscall.Exec(exe, argv, os.Environ())
}
