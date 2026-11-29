package e2e

import (
	"os/exec"
	"runtime"
	"syscall"
)

// dieWithTest has the kernel kill cmd when the test binary dies, so a jk it runs cannot outlive
// it and spawn a daemon after the reaper has looked. The signal follows the thread that started
// the child, so the caller's goroutine stays on it until unlock (after Wait).
func dieWithTest(cmd *exec.Cmd) (unlock func()) {
	runtime.LockOSThread()
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
	return runtime.UnlockOSThread
}
