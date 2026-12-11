//go:build !windows

package proc

import (
	"os"
	"os/exec"
	"runtime"
	"sync/atomic"
	"syscall"
)

// sysProc puts the child in a process group of its own, which it leads, so one signal reaches the
// whole tree it starts (unless a descendant leaves the group on purpose).
type sysProc struct {
	pid  atomic.Int64
	keep bool
}

func newSysProc(cmd *exec.Cmd, keep bool) *sysProc {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	setDeathSignal(cmd.SysProcAttr)
	return &sysProc{keep: keep}
}

func (s *sysProc) afterStart(pid int) { s.pid.Store(int64(pid)) }

func (s *sysProc) terminate() { s.signal(syscall.SIGTERM) }

func (s *sysProc) kill() { s.signal(syscall.SIGKILL) }

func (s *sysProc) signal(sig syscall.Signal) {
	pid := int(s.pid.Load())
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, sig)
	_ = syscall.Kill(pid, sig)
}

func (s *sysProc) release() {}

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
