//go:build !windows

package osfile

// ElevatedOwner is "" outside Windows: POSIX has no split-token UAC elevation.
func ElevatedOwner(string) string { return "" }
