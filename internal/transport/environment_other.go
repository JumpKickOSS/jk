//go:build !linux

package transport

// environmentFor is the zero environment: the OS runs no containers that see its processes' files
// as their own. (Those of a Linux virtual machine on it are the Linux build's to tell apart.)
func environmentFor(string) environment { return environment{} }
