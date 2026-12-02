//go:build !linux

package e2e

import (
	"errors"
	"os"
	"time"
)

// The session series runs on Linux only (TestSessionSeries skips elsewhere).
func pidCPUAll(int) time.Duration { return 0 }

func rusageCPU(*os.ProcessState) time.Duration { return 0 }

func flockFile(string) (func(), error) { return nil, errors.New("flock: Linux only here") }
