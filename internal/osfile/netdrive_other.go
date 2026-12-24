//go:build !windows

package osfile

// NetworkDrive is about Windows' drive letters: false elsewhere.
func NetworkDrive(string) bool { return false }
