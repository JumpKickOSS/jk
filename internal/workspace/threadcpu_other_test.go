//go:build !linux && !darwin

package workspace

import "time"

var clockStart = time.Now()

// threadCPU is the wall clock where the thread's CPU clock is not read: a busy machine moves it.
func threadCPU() time.Duration { return time.Since(clockStart) }
