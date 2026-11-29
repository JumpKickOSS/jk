//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly && !windows

package term

// openDevice: no controlling-terminal support on this platform; every session is non-live.
func openDevice() device { return nil }
