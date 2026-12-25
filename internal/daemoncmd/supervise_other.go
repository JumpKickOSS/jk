//go:build !windows

package daemoncmd

// endWithParent does nothing: a service manager here signals the supervisor itself.
func endWithParent() error { return nil }
