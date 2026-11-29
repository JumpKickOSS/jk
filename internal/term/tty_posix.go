//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package term

import (
	"errors"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// sliceDuration is the pause after a spurious readiness: never spin on a descriptor that says it
// is readable and then has nothing.
const sliceDuration = 50 * time.Millisecond

// fdSetSize is the descriptors an fd_set holds.
const fdSetSize = int(unsafe.Sizeof(unix.FdSet{})) * 8

// posixTTY is /dev/tty: open, termios, poll or select, non-blocking read and write. It never
// touches file descriptors 0, 1 or 2.
type posixTTY struct {
	fd       int
	original unix.Termios
	open     atomic.Bool
	// selectWait: poll on this descriptor answered POLLNVAL (Darwin does for /dev/tty), so waits
	// use select from then on.
	selectWait atomic.Bool
	closeOnce  sync.Once
}

func newPosixTTY(fd int, original unix.Termios) *posixTTY {
	t := &posixTTY{fd: fd, original: original}
	t.open.Store(true)
	return t
}

func openDevice() device {
	if t := openControllingTTY(); t != nil {
		return t
	}
	return nil
}

func openControllingTTY() *posixTTY {
	fd, err := unix.Open("/dev/tty", unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil
	}
	if fd == 0 {
		// Never own descriptor 0, even if stdin was closed and /dev/tty landed there.
		unix.Close(fd)
		return nil
	}
	// Non-blocking for the session's life: a read after a spurious POLLIN must not block.
	_ = unix.SetNonblock(fd, true)
	tio, err := unix.IoctlGetTermios(fd, ioctlGetTermios)
	if err != nil {
		unix.Close(fd)
		return nil
	}
	if !ownsForeground(fd) {
		// A background job of this terminal (under timeout, nohup, &, or an ssh pipeline):
		// setting the terminal's modes from there stops the whole process with SIGTTOU. Such a
		// process has no right to the terminal's modes, so it gets no live session.
		unix.Close(fd)
		return nil
	}
	return newPosixTTY(fd, *tio)
}

// ownsForeground reports whether this process's group is fd's foreground process group: the
// only one a terminal lets set its modes without stopping it.
func ownsForeground(fd int) bool {
	pgrp, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP)
	if err != nil {
		return false
	}
	return isForeground(pgrp, unix.Getpgrp())
}

// isForeground: terminalGroup is the terminal's foreground group (<= 0: unknown).
func isForeground(terminalGroup, ownGroup int) bool {
	return terminalGroup > 0 && terminalGroup == ownGroup
}

// applyTermiosMode sets mode's bits on t, which starts as the original settings. Cooked and
// inherit-child leave the original. The output flags (OPOST, ONLCR) are never touched, so a
// newline written to the terminal still returns the carriage.
func applyTermiosMode(t *unix.Termios, mode Mode) {
	if !mode.raw() {
		return
	}
	t.Lflag &^= unix.ECHO | unix.ICANON | unix.IEXTEN
	if mode == ModePrompt {
		t.Lflag &^= unix.ISIG
	} else {
		t.Lflag |= unix.ISIG
	}
	t.Iflag &^= unix.IXON | unix.IXOFF | unix.ICRNL | unix.INLCR
	t.Cc[unix.VMIN] = 1
	t.Cc[unix.VTIME] = 0
}

func (t *posixTTY) apply(mode Mode) {
	if !t.open.Load() {
		return
	}
	tio := t.original
	applyTermiosMode(&tio, mode)
	t.setTermios(&tio)
}

func (t *posixTTY) restore() {
	if !t.open.Load() {
		return
	}
	tio := t.original
	t.setTermios(&tio)
}

func (t *posixTTY) setTermios(tio *unix.Termios) {
	for range 3 {
		if err := unix.IoctlSetTermios(t.fd, ioctlSetTermios, tio); !errors.Is(err, unix.EINTR) {
			return
		}
	}
}

// readByte is the clock-driven wait. The deadline is checked at the top of every pass; EINTR
// (a SIGWINCH, say) goes round again; a read that finds nothing after the descriptor said it was
// readable is not a timeout, and when the wait did not block it sleeps a slice instead of
// spinning.
func (t *posixTTY) readByte(timeout time.Duration, live func() bool) int {
	requireTimeout(timeout)
	forever := timeout == 0
	deadline := time.Now().Add(timeout)
	var buf [1]byte
	for live() && t.open.Load() {
		now := time.Now()
		if !forever && !now.Before(deadline) {
			return readTimeout
		}
		remaining := deadline.Sub(now)
		timeoutMs := -1
		if !forever {
			timeoutMs = int(remaining / time.Millisecond)
		}
		t0 := time.Now()
		switch t.awaitReadable(timeoutMs) {
		case 0:
			return readTimeout
		case -1:
			continue
		case -2:
			return readDead
		}
		n, err := unix.Read(t.fd, buf[:])
		switch {
		case n > 0:
			return int(buf[0])
		case err == nil:
			return readDead // end of file: a closed pty master reads as zero bytes
		case errors.Is(err, unix.EINTR):
			continue
		case errors.Is(err, unix.EAGAIN):
			if time.Since(t0) < time.Millisecond {
				slice := sliceDuration
				if !forever {
					slice = min(slice, remaining)
				}
				time.Sleep(slice)
			}
			continue
		}
		return readDead
	}
	return readTimeout
}

// awaitReadable waits up to timeoutMs (-1: forever): 1 readable, 0 timeout, -1 interrupted,
// -2 dead.
func (t *posixTTY) awaitReadable(timeoutMs int) int {
	if t.selectWait.Load() {
		return t.selectReady(timeoutMs, true)
	}
	fds := []unix.PollFd{{Fd: int32(t.fd), Events: unix.POLLIN}}
	n, err := unix.Poll(fds, timeoutMs)
	if n == 0 && err == nil {
		return 0
	}
	if err != nil {
		if errors.Is(err, unix.EINTR) {
			return -1
		}
		return -2
	}
	revents := fds[0].Revents
	if revents&unix.POLLNVAL != 0 {
		// Darwin poll answers POLLNVAL at once for /dev/tty, which it does not support; select waits.
		t.selectWait.Store(true)
		return t.selectReady(timeoutMs, true)
	}
	// Hang-up or error with nothing left to read: reading anyway answers 0 bytes and poll answers
	// again at once, so a prompt waiting forever would spin and never learn the terminal is gone.
	if revents&unix.POLLIN == 0 && revents&(unix.POLLHUP|unix.POLLERR|unix.POLLNVAL) != 0 {
		return -2
	}
	return 1
}

// selectReady is awaitReadable (or writable) through select.
func (t *posixTTY) selectReady(timeoutMs int, forRead bool) int {
	if t.fd < 0 || t.fd >= fdSetSize {
		return -2
	}
	var set, errSet unix.FdSet
	set.Set(t.fd)
	errSet.Set(t.fd)
	var tv *unix.Timeval
	if timeoutMs >= 0 {
		v := unix.NsecToTimeval(int64(timeoutMs) * int64(time.Millisecond))
		tv = &v
	}
	var n int
	var err error
	if forRead {
		n, err = unix.Select(t.fd+1, &set, nil, &errSet, tv)
	} else {
		n, err = unix.Select(t.fd+1, nil, &set, nil, tv)
	}
	switch {
	case err == nil && n > 0:
		return 1
	case err == nil:
		return 0
	case errors.Is(err, unix.EINTR):
		return -1
	}
	return -2
}

// write writes all of p: short writes continue, EINTR retries, EAGAIN waits up to a slice for
// the descriptor to drain. It gives up when the terminal is gone.
func (t *posixTTY) write(p []byte, live func() bool) {
	for len(p) > 0 && live() && t.open.Load() {
		n, err := unix.Write(t.fd, p)
		if n > 0 {
			p = p[n:]
			continue
		}
		switch {
		case errors.Is(err, unix.EINTR):
			continue
		case errors.Is(err, unix.EAGAIN):
			t.waitWritable()
			continue
		}
		return
	}
}

func (t *posixTTY) waitWritable() {
	ms := int(sliceDuration / time.Millisecond)
	if t.selectWait.Load() {
		t.selectReady(ms, false)
		return
	}
	fds := []unix.PollFd{{Fd: int32(t.fd), Events: unix.POLLOUT}}
	if n, err := unix.Poll(fds, ms); err == nil && n > 0 && fds[0].Revents&unix.POLLNVAL != 0 {
		t.selectWait.Store(true)
		t.selectReady(ms, false)
	}
}

func (t *posixTTY) close() {
	t.closeOnce.Do(func() {
		// Restore while still open: restore does nothing on a closed terminal.
		t.restore()
		t.open.Store(false)
		unix.Close(t.fd)
	})
}
