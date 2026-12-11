//go:build !windows

package proc

import "os/exec"

// prepareBatch does nothing: only Windows runs batch files through an interpreter of its own.
func prepareBatch(*exec.Cmd) {}
