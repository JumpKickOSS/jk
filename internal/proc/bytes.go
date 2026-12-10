package proc

import (
	"fmt"
	"math"
	"strconv"
	"strings"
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

// ParseMemorySize reads a memory size as the daemon's settings take one: bytes, or with a KiB,
// MiB, GiB, KB, MB or GB suffix ("1073741824", "800MiB", "1.5GiB", "2GB"), at least 64 MiB.
func ParseMemorySize(s string) (int64, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	mult := float64(1)
	for _, u := range []struct {
		suffix string
		mult   float64
	}{{"kib", 1 << 10}, {"mib", 1 << 20}, {"gib", 1 << 30}, {"kb", 1e3}, {"mb", 1e6}, {"gb", 1e9}, {"b", 1}} {
		if num, ok := strings.CutSuffix(s, u.suffix); ok {
			s, mult = strings.TrimSpace(num), u.mult
			break
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f <= 0 || math.IsInf(f, 0) || math.IsNaN(f) {
		return 0, fmt.Errorf("not a size (bytes, or KiB, MiB, GiB, KB, MB, GB)")
	}
	n := f * mult
	if n < 64<<20 {
		return 0, fmt.Errorf("below 64 MiB")
	}
	if n > math.MaxInt64/2 {
		return 0, fmt.Errorf("too large")
	}
	return int64(n), nil
}
