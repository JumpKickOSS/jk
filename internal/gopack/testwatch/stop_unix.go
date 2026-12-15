//go:build !windows

package testwatch

import "syscall"

// quitDumps: SIGQUIT makes a Go binary dump every goroutine's stack before it exits.
const quitDumps = true

func quit(pid int) error { return syscall.Kill(pid, syscall.SIGQUIT) }

func kill(pid int) error { return syscall.Kill(pid, syscall.SIGKILL) }
