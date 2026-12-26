//go:build !linux && !darwin && !windows

package proc

// waitUnreaped: not known on this OS.
func waitUnreaped(int) bool { return false }
