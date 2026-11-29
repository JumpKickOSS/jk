//go:build !linux

package e2e

import "os/exec"

// dieWithTest is a no-op where the kernel cannot tie a child's life to its parent's; the reaper
// looks twice for a daemon a surviving jk spawned.
func dieWithTest(*exec.Cmd) (unlock func()) { return func() {} }
