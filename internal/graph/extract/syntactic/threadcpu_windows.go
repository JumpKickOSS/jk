package syntactic

import (
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procGetThreadTimes = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetThreadTimes")

// threadCPU is the CPU time (kernel and user) the calling OS thread has used; ok false when the
// platform cannot say. Windows counts it in clock ticks (about 15.6 ms). The caller keeps its
// goroutine on one thread (runtime.LockOSThread) between two reads.
func threadCPU() (time.Duration, bool) {
	var created, exited, kernel, user windows.Filetime
	r, _, _ := procGetThreadTimes.Call(uintptr(windows.CurrentThread()),
		uintptr(unsafe.Pointer(&created)), uintptr(unsafe.Pointer(&exited)),
		uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user)))
	if r == 0 {
		return 0, false
	}
	return time.Duration(filetime100ns(kernel) + filetime100ns(user)), true
}

// filetime100ns is a FILETIME duration (100-nanosecond units) in nanoseconds.
func filetime100ns(ft windows.Filetime) int64 {
	return (int64(ft.HighDateTime)<<32 | int64(ft.LowDateTime)) * 100
}
