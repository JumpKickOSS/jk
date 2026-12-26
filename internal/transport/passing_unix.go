//go:build unix

package transport

import "syscall"

// passing are the reasons an accept fails for that pass (passes).
var passing = []syscall.Errno{syscall.EMFILE, syscall.ENFILE, syscall.ENOBUFS, syscall.ENOMEM, syscall.ECONNABORTED}
