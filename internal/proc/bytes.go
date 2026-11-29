package proc

import (
	"fmt"
	"math"
)

// Byte sizes.
const (
	MiB int64 = 1 << 20
	GiB int64 = 1 << 30
)

// FormatBytes renders a size as people read it in a status line: "512 MiB", "1.5 GiB".
func FormatBytes(b int64) string {
	if b >= GiB {
		return fmt.Sprintf("%.1f GiB", float64(b)/float64(GiB))
	}
	if b < 0 {
		b = 0
	}
	return fmt.Sprintf("%d MiB", b/MiB)
}

func satAdd(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}
