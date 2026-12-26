package proc

import (
	"golang.org/x/sys/unix"
)

// waitUnreaped blocks until this process's child pid has ended, leaving it to be reaped; false
// when that could not be waited for. By the kernel's exit event and not waitid, which on macOS
// answers for a child that was only stopped, even when asked for WEXITED alone (Go issue 19314):
// Pause then read as the child's end.
func waitUnreaped(pid int) bool {
	if pid <= 0 {
		return false
	}
	kq, err := unix.Kqueue()
	if err != nil {
		return false
	}
	defer func() { _ = unix.Close(kq) }()
	unix.CloseOnExec(kq)
	var exit unix.Kevent_t
	unix.SetKevent(&exit, pid, unix.EVFILT_PROC, unix.EV_ADD|unix.EV_ONESHOT)
	exit.Fflags = unix.NOTE_EXIT
	ask := []unix.Kevent_t{exit}
	got := make([]unix.Kevent_t, 1)
	for {
		n, err := unix.Kevent(kq, ask, got, nil)
		switch {
		case err == unix.EINTR:
			// The event is added before the wait begins, and adding it again changes nothing.
			continue
		case err == unix.ESRCH:
			return true // a child nobody reaped yet and that takes no event has ended
		case err != nil:
			return false
		case n == 0:
			continue
		}
		if got[0].Flags&unix.EV_ERROR != 0 {
			return unix.Errno(got[0].Data) == unix.ESRCH
		}
		return true
	}
}
