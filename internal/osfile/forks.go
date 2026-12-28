package osfile

import "syscall"

// ForksDone waits until no process this one is starting still holds a file closed before the call.
// A program written and at once started, by jk or by whoever finds it, is otherwise now and then
// refused as "text file busy": a process started meanwhile on another goroutine holds a copy of the
// writer's descriptor from its fork to its exec. Call it after the last file is closed and before
// the program is where someone looks for it.
func ForksDone() {
	syscall.ForkLock.Lock() // for the wait alone: it guards nothing
	syscall.ForkLock.Unlock()
}
