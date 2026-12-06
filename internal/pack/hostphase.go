package pack

import (
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/proc"
)

// A pack host that serves pools itself (servedBy host) holds what each phase of its work needs:
// a host that compiles and then only drives test processes holds the compile's peak while it
// compiles, and much less after. One reservation remembered from its overall peak would hold the
// compile's figure through the test phase. So jkd keeps the host's peak per phase, a phase being
// the set of served pools with executions in flight ("" while it only plans), remembers each under
// "<host key>@<phase>", and moves the host's reservation to the phase's as the phase changes. A
// phase with nothing remembered keeps the host's whole reservation; the ledger charges what is
// resident when that is more, so a lower reservation is never less than the host holds.

// hostPhases tracks one host process's phases.
type hostPhases struct {
	m       *Manager
	grant   *proc.Grant
	key     string // the host's memory key
	base    int64  // the host's whole reservation (hostLease)
	ceiling int64
	floor   int64
	mem     *workerMemory // the host's: the other workspaces it served learn its phases too

	mu       sync.Mutex
	inflight map[string]int   // pool -> executions in flight
	cur      string           // the current phase
	peaks    map[string]int64 // phase -> the most the host held of its own during it
}

func newHostPhases(m *Manager, g *proc.Grant, key string, base, ceiling, floor int64) *hostPhases {
	return &hostPhases{m: m, grant: g, key: key, base: base, ceiling: ceiling, floor: floor,
		inflight: map[string]int{}, peaks: map[string]int64{}}
}

// phaseMemoryKey is the memory key of phase of the host whose key is key.
func phaseMemoryKey(key, phase string) string { return key + "@" + phase }

// enter counts an execution of pool in flight; the func it answers ends it.
func (hp *hostPhases) enter(pool string) func() {
	if hp == nil {
		return func() {}
	}
	hp.mu.Lock()
	hp.inflight[pool]++
	hp.moveLocked()
	hp.mu.Unlock()
	return func() {
		hp.mu.Lock()
		if hp.inflight[pool]--; hp.inflight[pool] <= 0 {
			delete(hp.inflight, pool)
		}
		hp.moveLocked()
		hp.mu.Unlock()
	}
}

// phaseLocked is the set of pools in flight, sorted and joined.
func (hp *hostPhases) phaseLocked() string {
	pools := make([]string, 0, len(hp.inflight))
	for p := range hp.inflight {
		pools = append(pools, p)
	}
	slices.Sort(pools)
	return strings.Join(pools, "+")
}

// moveLocked closes the current phase when the set of pools in flight changed, and moves the
// reservation to the new phase's.
func (hp *hostPhases) moveLocked() {
	next := hp.phaseLocked()
	if next == hp.cur {
		return
	}
	hp.peaks[hp.cur] = max(hp.peaks[hp.cur], hp.grant.MarkPeak())
	hp.cur = next
	hp.grant.Resize(hp.reservationLocked(next))
}

// reservationLocked is what phase reserves: from its remembered peaks as any reservation, the
// host's whole reservation when none is remembered, never above it.
func (hp *hostPhases) reservationLocked(phase string) int64 {
	samples := hp.m.recall(phaseMemoryKey(hp.key, phase))
	if len(samples) == 0 {
		return hp.base
	}
	return min(hp.base, reservation(hp.base, hp.ceiling, hp.floor, samples, hp.ceiling))
}

// remember records each phase's peak, as the host's lease goes back.
func (hp *hostPhases) remember() {
	if hp == nil {
		return
	}
	hp.mu.Lock()
	defer hp.mu.Unlock()
	hp.peaks[hp.cur] = max(hp.peaks[hp.cur], hp.grant.MarkPeak())
	for phase, peak := range hp.peaks {
		if peak > 0 {
			key, sample := phaseMemoryKey(hp.key, phase), journal.MemorySample{Peak: peak, Ceiling: hp.ceiling, Scale: hp.ceiling}
			hp.m.remember(key, sample)
			if hp.mem != nil {
				hp.mem.mu.Lock()
				hp.mem.alsoRemember(hp.m, key, sample)
				hp.mem.mu.Unlock()
			}
		}
	}
	hp.peaks = map[string]int64{}
}
