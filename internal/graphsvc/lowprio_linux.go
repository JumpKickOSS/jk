package graphsvc

import (
	"runtime"

	"golang.org/x/sys/unix"
)

// lowPriority runs f on an operating-system thread of its own at the lowest CPU priority (nice
// 19), so work nobody waits for (merging an overlay into a new base) yields to builds and
// answers. An unprivileged thread cannot raise its priority again, so the thread is not given
// back to the runtime: it ends with the goroutine.
func lowPriority(f func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread() // never unlocked: the runtime retires the thread when this returns
		_ = unix.Setpriority(unix.PRIO_PROCESS, unix.Gettid(), 19)
		f()
	}()
	<-done
}
