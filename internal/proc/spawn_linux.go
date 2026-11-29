package proc

import (
	"os/exec"
	"runtime"
	"sync"
	"syscall"
)

// setDeathSignal has the kernel kill the child when the thread that started it ends. Every
// child is started from one thread, which never ends, so that is when this process ends,
// however it ends.
func setDeathSignal(a *syscall.SysProcAttr) { a.Pdeathsig = syscall.SIGKILL }

// spawns carries starts to the spawn thread, started on first use.
var (
	spawns     = make(chan func())
	spawnStart sync.Once
)

func startSpawnThread() {
	go func() {
		// Locked and never unlocked: Go ends a thread whose locked goroutine returns, and the
		// parent-death signal follows the thread, not the process.
		runtime.LockOSThread()
		for f := range spawns {
			f()
		}
	}()
}

// startCmd starts cmd on the spawn thread.
func startCmd(cmd *exec.Cmd) error {
	spawnStart.Do(startSpawnThread)
	done := make(chan error, 1)
	spawns <- func() { done <- cmd.Start() }
	return <-done
}
