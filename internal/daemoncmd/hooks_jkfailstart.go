//go:build jkfailstart

package daemoncmd

// A test release whose daemon cannot start (build tag jkfailstart).
func init() { refuseStart = true }
