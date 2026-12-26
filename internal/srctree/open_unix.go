//go:build !windows

package srctree

import "syscall"

// nonblock keeps an open from waiting for the other end of a named pipe put where a file was.
const nonblock = syscall.O_NONBLOCK
