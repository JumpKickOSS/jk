package e2e

import "time"

// childrenCPU is unknown on Windows.
func childrenCPU() time.Duration { return 0 }
