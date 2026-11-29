//go:build !linux && !windows

package daemon

// selfRSS is unknown here without cgo; status falls back to the runtime's own figure.
func selfRSS() int64 { return -1 }
