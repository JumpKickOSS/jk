//go:build !linux

package toolchain

import "testing"

// queuedOnLock has no portable source off Linux: the kernel's queue of blocked lock waiters is
// not listed there.
func queuedOnLock(*testing.T, string) (queued, known bool) { return false, false }
