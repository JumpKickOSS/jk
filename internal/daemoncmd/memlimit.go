package daemoncmd

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"strings"
)

// The daemon's soft memory limit (runtime/debug.SetMemoryLimit). Most of jkd's memory is the code
// graph: a first index and an exact pass (type-checking in this process for the Go pack) allocate
// hundreds of megabytes that are garbage moments later. With no limit the collector lets the heap
// double before it runs (GOGC 100), so a large pass's peak is twice its live set; with a limit it
// works harder as the heap nears it. The limit is soft: live memory above it is never refused,
// and the runtime caps the collector's share of CPU, so a limit below the live set slows jkd
// rather than failing it.
//
// Policy, first that applies:
//
//  1. GOMEMLIMIT in the environment: the runtime already applied it; jkd leaves it.
//  2. --memory-limit: "off" (no limit), "auto" (step 3), or a size (bytes, or with a KiB, MiB,
//     GiB, KB, MB or GB suffix: "1.5GiB").
//  3. A sixteenth of the host's memory (MemTotal; an enclosing cgroup's limit is not read), at
//     least 768 MiB and at most 2 GiB; 1 GiB when the host's memory is unknown. On a 32 GiB machine:
//     2 GiB, which a full index of a 600-file repository (peak under 1 GiB) never reaches; on an
//     8 GiB laptop: 768 MiB, where it keeps a large pass's garbage from doubling the heap.
const (
	minAutoLimit     = 768 << 20
	maxAutoLimit     = 2 << 30
	unknownHostLimit = 1 << 30
)

// memoryLimit is the soft limit to set in bytes, and why; limit < 0 sets none.
func memoryLimit(getenv func(string) string, flagValue string, hostTotal int64) (limit int64, why string, err error) {
	if v := getenv("GOMEMLIMIT"); v != "" {
		return -1, "GOMEMLIMIT=" + v + " (applied by the runtime)", nil
	}
	switch v := strings.TrimSpace(strings.ToLower(flagValue)); v {
	case "off", "none", "0":
		return -1, "off (--memory-limit)", nil
	case "", "auto":
	default:
		n, err := parseSize(v)
		if err != nil {
			return -1, "", fmt.Errorf("--memory-limit %q: %w", flagValue, err)
		}
		return n, "--memory-limit", nil
	}
	if hostTotal <= 0 {
		return unknownHostLimit, "host memory unknown", nil
	}
	return min(max(hostTotal/16, minAutoLimit), maxAutoLimit), fmt.Sprintf("a sixteenth of %d MiB, within 768 MiB..2 GiB", hostTotal>>20), nil
}

// parseSize reads "1073741824", "800MiB", "1.5GiB", "2GB".
func parseSize(s string) (int64, error) {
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

// returnFreed gives the heap's free pages back to the operating system once the daemon is idle
// (the housekeeping pass, MaintainAfter after the last job settled), unless a job arrived. A
// job's garbage is gone by then, but the runtime keeps the pages its peak needed mapped (up to
// twice the live heap, GOGC 100) and returns them only slowly: after three whole-tree test runs
// of jk's own tree, a live heap near 60 MB sat in 160-250 MiB resident. One forced collection
// of an idle heap costs milliseconds; the next job maps again what it needs.
func returnFreed(ctx context.Context, log *slog.Logger) {
	if ctx.Err() != nil {
		return
	}
	before := mappedHeap()
	debug.FreeOSMemory()
	log.Info("idle: heap returned to the system", "mappedMiB", before>>20, "nowMiB", mappedHeap()>>20)
}

// mappedHeap is the heap memory the runtime holds from the system and has not returned.
func mappedHeap() int64 {
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}, {Name: "/memory/classes/heap/unused:bytes"},
		{Name: "/memory/classes/heap/free:bytes"}}
	metrics.Read(s)
	var n uint64
	for _, x := range s {
		if x.Value.Kind() == metrics.KindUint64 {
			n += x.Value.Uint64()
		}
	}
	return int64(n)
}
