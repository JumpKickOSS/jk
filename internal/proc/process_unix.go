//go:build !windows

package proc

import (
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
)

// sysProc puts the child in a process group of its own, which it leads, so one signal reaches the
// whole tree it starts (unless a descendant leaves the group on purpose).
type sysProc struct {
	mu        sync.Mutex // held while a signal is sent, so release waits for it
	pid       int        // the child's pid and group; 0 before it runs and once released
	groupOnly bool       // the child is reaped already: only its group may still be its own
	send      func(pid int, sig syscall.Signal) error
}

func newSysProc(cmd *exec.Cmd, _ bool) *sysProc {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	setDeathSignal(cmd.SysProcAttr)
	return &sysProc{send: syscall.Kill}
}

func (s *sysProc) afterStart(pid int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pid = pid
}

func (s *sysProc) terminate() { s.signal(syscall.SIGTERM) }

func (s *sysProc) kill() { s.signal(syscall.SIGKILL) }

func (s *sysProc) signal(sig syscall.Signal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pid <= 1 {
		return
	}
	if s.pid != syscall.Getpgrp() { // as signalGroup: never this process's own group
		_ = s.send(-s.pid, sig)
	}
	if !s.groupOnly {
		_ = s.send(s.pid, sig)
	}
}

// awaitExit blocks until the child has ended and leaves it unreaped, so its pid and group are
// still its own; false when the OS cannot do that.
func (s *sysProc) awaitExit() bool {
	s.mu.Lock()
	pid := s.pid
	s.mu.Unlock()
	return waitUnreaped(pid)
}

// reaped says the child was reaped before release: from here only its group is signalled, whose id
// the OS keeps from reuse while a member lives.
func (s *sysProc) reaped() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.groupOnly = true
}

// release lets go of the pid and the group: nothing is signalled after it returns.
func (s *sysProc) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pid = 0
}

// peak is the largest resident set of the child and the descendants it waited for.
func (s *sysProc) peak(st *os.ProcessState) int64 {
	ru, ok := st.SysUsage().(*syscall.Rusage)
	if !ok || ru == nil {
		return 0
	}
	if runtime.GOOS == "darwin" || runtime.GOOS == "ios" {
		return int64(ru.Maxrss) // bytes
	}
	return int64(ru.Maxrss) * 1024 // kilobytes elsewhere
}

// signalName is the name Exit.Signal gives the signal that ended st, empty when none did.
func signalName(st *os.ProcessState) string {
	ws, ok := st.Sys().(syscall.WaitStatus)
	if !ok || !ws.Signaled() {
		return ""
	}
	if n, ok := signalNames[ws.Signal()]; ok {
		return n
	}
	return ws.Signal().String()
}

// signalNames are the signals' names on every Unix: Go's differ by OS (SIGABRT is "aborted" on
// Linux and "abort trap" on macOS), and a pack's outOfMemory names the signals its runtime dies
// of by these (protocol.OutOfMemory).
var signalNames = map[syscall.Signal]string{
	syscall.SIGABRT: "aborted",
	syscall.SIGBUS:  "bus error",
	syscall.SIGFPE:  "floating point exception",
	syscall.SIGHUP:  "hangup",
	syscall.SIGILL:  "illegal instruction",
	syscall.SIGINT:  "interrupt",
	syscall.SIGKILL: "killed",
	syscall.SIGPIPE: "broken pipe",
	syscall.SIGQUIT: "quit",
	syscall.SIGSEGV: "segmentation fault",
	syscall.SIGTERM: "terminated",
	syscall.SIGTRAP: "trace/breakpoint trap",
	syscall.SIGXCPU: "CPU time limit exceeded",
}
