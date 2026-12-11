//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || windows)

package syntactic

import "time"

// threadCPU cannot say on this platform: a parse's limit is its wall time.
func threadCPU() (time.Duration, bool) { return 0, false }
