package e2e

import "time"

// threadCPU is not measured on Windows: cpuShare reports nothing, and the limits it scales stay
// as they are.
func threadCPU() (time.Duration, bool) { return 0, false }
