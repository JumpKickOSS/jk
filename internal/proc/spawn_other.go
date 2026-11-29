//go:build !linux

package proc

import "os/exec"

// startCmd starts cmd. Only Linux has a parent-death signal; elsewhere the child registry
// (TrackChildren) and, on Windows, the job object stand in.
func startCmd(cmd *exec.Cmd) error { return cmd.Start() }
