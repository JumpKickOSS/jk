//go:build linux || darwin

package proc

import (
	"syscall"
	"unsafe"
)

// waitUnreaped blocks until this process's child pid has ended, leaving it to be reaped; false
// when that could not be waited for. As os.Process.Wait does before it reaps: the call is the same
// on both systems, and only its result is of use (siginfo's layout differs, its size does not).
func waitUnreaped(pid int) bool {
	if pid <= 0 {
		return false
	}
	const pPID = 1
	var siginfo [16]uint64 // 128 bytes on Linux, 104 on macOS
	for {
		_, _, errno := syscall.Syscall6(syscall.SYS_WAITID, pPID, uintptr(pid),
			uintptr(unsafe.Pointer(&siginfo)), syscall.WEXITED|syscall.WNOWAIT, 0, 0)
		if errno != syscall.EINTR {
			return errno == 0
		}
	}
}
