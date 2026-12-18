//go:build !windows

package proc

import (
	"errors"
	"syscall"
)

// killTree kills pid's process group, which a worker this package started leads, then pid itself
// in case it does not lead one.
func killTree(pid int) error {
	if pid <= 1 {
		return errNoPID
	}
	gerr := signalGroup(pid, syscall.SIGKILL)
	perr := syscall.Kill(pid, syscall.SIGKILL)
	if gerr == nil || perr == nil {
		return nil
	}
	if errors.Is(perr, syscall.ESRCH) {
		return perr
	}
	return errors.Join(gerr, perr)
}

// groupsSupported: children lead process groups of their own here (Setpgid).
const groupsSupported = true

// killGroup sends SIGKILL to process group pgid; true when some member took it.
func killGroup(pgid int) bool { return signalGroup(pgid, syscall.SIGKILL) == nil }

// errNoPID is a pid that names no one process: 0 and below, or 1 (init).
var errNoPID = errors.New("proc: no such pid")

// errOwnGroup is a group signal refused because it could reach this process.
var errOwnGroup = errors.New("proc: refusing to signal this process's own group")

// signalGroup sends sig to process group pgid, unless pgid could name more than a group this
// package started: 0 and below or 1 (kill(2) reads -0 as the caller's own group and -1 as every
// process it may signal), or this process's own group.
func signalGroup(pgid int, sig syscall.Signal) error {
	if pgid <= 1 {
		return errNoPID
	}
	if pgid == syscall.Getpgrp() {
		return errOwnGroup
	}
	return syscall.Kill(-pgid, sig)
}
