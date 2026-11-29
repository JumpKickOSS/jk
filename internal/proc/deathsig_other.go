//go:build unix && !linux

package proc

import "syscall"

// setDeathSignal: no parent-death signal outside Linux.
func setDeathSignal(*syscall.SysProcAttr) {}
