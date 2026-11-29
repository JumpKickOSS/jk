//go:build unix

package transport

import (
	"os"
	"runtime"
	"strconv"

	"golang.org/x/sys/unix"
)

// fdScanLimit bounds the descriptor numbers probed when the OS lists none.
const fdScanLimit = 1024

// strayFiles lists this process's descriptors above stderr that are not close-on-exec: ones it
// inherited, since Go opens everything of its own close-on-exec.
func strayFiles() []int {
	var fds []int
	dir := "/proc/self/fd"
	if runtime.GOOS != "linux" {
		dir = "/dev/fd"
	}
	if names, err := readDirNames(dir); err == nil {
		for _, n := range names {
			if fd, err := strconv.Atoi(n); err == nil && fd > 2 {
				fds = append(fds, fd)
			}
		}
	} else {
		for fd := 3; fd < fdScanLimit; fd++ {
			fds = append(fds, fd)
		}
	}
	var out []int
	for _, fd := range fds {
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err == nil && flags&unix.FD_CLOEXEC == 0 {
			out = append(out, fd)
		}
	}
	return out
}

func readDirNames(dir string) ([]string, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Readdirnames(-1)
}

// CloseInheritedFiles closes every descriptor above stderr this process inherited, and returns
// how many. jkd calls it first: a daemon outlives whatever started it, and a descriptor it kept
// would hold that starter's lock (flock), pipe (a CI step waiting for end of input) or terminal
// open for as long as the daemon runs.
func CloseInheritedFiles() int {
	fds := strayFiles()
	for _, fd := range fds {
		_ = unix.Close(fd)
	}
	return len(fds)
}

// withoutStrays runs start with every inherited descriptor marked close-on-exec, so the process
// it starts inherits none, then restores them: what this process passes to its other children
// is not changed.
func withoutStrays(start func() error) error {
	fds := strayFiles()
	for _, fd := range fds {
		_, _ = unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC)
	}
	defer func() {
		for _, fd := range fds {
			_, _ = unix.FcntlInt(uintptr(fd), unix.F_SETFD, 0)
		}
	}()
	return start()
}
