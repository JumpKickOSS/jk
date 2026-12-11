//go:build !windows

package proc

// holdTree and endTree: here the child registry and, on Linux, the parent-death signal cover
// the daemon's children, and a running process holds no directory against its removal.
func holdTree() error { return nil }

func endTree() {}
