package pack

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/protocol"
)

// WorkerMemoryEnv sets per-pool memory budgets for jkd's workers: a comma-separated list of
// <pool>=<size> or <pack>/<pool>=<size>, size in bytes or with a k, m, g suffix (powers of 1024),
// such as "javac=4g" or "java/javac=4g,junit=1g". A pool's workers together stay within it: a
// worker is offered no more slots than its budget pays for, and starts no larger than it.
const WorkerMemoryEnv = "JK_WORKER_MEMORY"

// ParsePoolMemory reads a WorkerMemoryEnv value.
func ParsePoolMemory(s string) (map[string]int64, error) {
	out := map[string]int64{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, fmt.Errorf("%s: %q is not <pool>=<size>", WorkerMemoryEnv, part)
		}
		n, err := parseBytes(strings.TrimSpace(v))
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", WorkerMemoryEnv, k, err)
		}
		out[k] = n
	}
	return out, nil
}

// ParseSize reads a size in bytes or with a k, m, g suffix (powers of 1024).
func ParseSize(s string) (int64, error) { return parseBytes(strings.TrimSpace(s)) }

func parseBytes(s string) (int64, error) {
	mult := int64(1)
	if s != "" {
		switch s[len(s)-1] {
		case 'k', 'K':
			mult = 1 << 10
		case 'm', 'M':
			mult = proc.MiB
		case 'g', 'G':
			mult = proc.GiB
		}
		if mult > 1 {
			s = s[:len(s)-1]
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%q is not a positive size", s)
	}
	return n * mult, nil
}

// hostReserve is what a new worker leaves free on the host: a tenth of its memory, at least 2 GiB.
func hostReserve(total int64) int64 { return max(2*proc.GiB, total/10) }

// offerFor sizes a new worker of launch for a run that needs base bytes, with running bytes already
// held by the pool's live workers: up to launch.Concurrency slots (one for a single-use pool), at
// most cpus, each slot past the first adding PerSlotBytes, the whole held to MaxBytes; then as many
// slots as the pool's budget (0 for none) less running, and the host's free memory less
// hostReserve, and half the lease ledger's capacity (0 for unknown: the host and other pools'
// workers fit beside it), allow, never fewer than one. The size never goes below base or MinBytes.
// false when the budget has no room for even a one-slot worker beside the running ones.
//
// need is what the process is remembered to need (rememberedNeed; 0 for nothing remembered). Free
// memory short now (memory others hold) never sizes it under need, nor under what it would be
// offered with the memory free if that is less: a ceiling is a cap, not memory taken, and a
// process launched under what its work needs dies of it and is run again larger, having held as
// much in the end (JK-91EC0). The pool's budget and the ledger's capacity still bound it.
func offerFor(launch protocol.WorkerLaunch, base int64, cpus int, budget, running, capacity, need int64, host proc.HostMemory) (proc.Offer, bool) {
	slots := max(1, launch.Concurrency)
	if launch.Reuse == "single" {
		slots = 1
	}
	slots = min(slots, max(1, cpus))
	per := max(0, launch.Memory.PerSlotBytes)
	size := func(n int) int64 {
		b := base + int64(n-1)*per
		if launch.Memory.MaxBytes > 0 {
			b = min(b, max(base, launch.Memory.MaxBytes))
		}
		return max(b, launch.Memory.MinBytes)
	}
	room := int64(-1)
	if budget > 0 {
		room = budget - max(0, running)
	}
	if capacity > 0 && (room < 0 || capacity/2 < room) {
		room = capacity / 2
	}
	fit := func(room int64) int {
		n := slots
		if room >= 0 {
			for n > 1 && size(n) > room {
				n--
			}
		}
		return n
	}
	// What it is offered with the host's memory free, and the least the host's free memory now
	// may size it at: what it is remembered to need, never more than that offer.
	floor := min(max(0, need), size(fit(room)))
	if host.Available > 0 {
		free := max(0, host.Available-hostReserve(host.Total), floor)
		if room < 0 || free < room {
			room = free
		}
	}
	slots = fit(room)
	ok := budget <= 0 || size(1) <= budget-max(0, running)
	return proc.Offer{Slots: slots, Size: max(size(slots), floor)}, ok
}

// hostMemory is a host process's memory (its lease and ${memoryBytes}): its spec's default, or
// DefaultHostMemory. A host whose spec has perSlotBytes serves pools on its own slots (servedBy
// host) and is sized as a worker of them would be: a slot per core, each past the first adding
// perSlotBytes, within maxBytes, the host's free memory and the ledger's capacity, never under
// need, what the host is remembered to need, because free memory is short (offerFor).
func hostMemory(spec protocol.MemorySpec, cpus int, capacity, need int64, host proc.HostMemory) int64 {
	mem := spec.DefaultBytes
	if mem <= 0 {
		mem = DefaultHostMemory
	}
	if spec.PerSlotBytes <= 0 {
		return mem
	}
	o, _ := offerFor(protocol.WorkerLaunch{Concurrency: max(1, cpus), Memory: spec}, mem, cpus, 0, 0, capacity, need, host)
	return max(mem, o.Size)
}

// poolBudget is the budget configured for pool of pack: "<pack>/<pool>" first, then "<pool>".
func (m *Manager) poolBudget(pack, pool string) int64 {
	if b, ok := m.cfg.PoolMemory[pack+"/"+pool]; ok {
		return b
	}
	return m.cfg.PoolMemory[pool]
}

// machineRoom waits, before who is launched at size bytes, until the machine has what it is
// remembered to need (need, at most size: it is capped there) beside its reserve (Config.Machine;
// nothing remembered, need 0, never waits).
// What it waits for is logged and told to onWait, as a lease's wait is.
func (m *Manager) machineRoom(ctx context.Context, who string, need, size int64, onWait func(proc.Wait)) error {
	need = min(need, size)
	if m.cfg.Machine == nil || need <= 0 {
		return nil
	}
	shed := m.cfg.ShedIdle
	if shed == nil {
		shed = func() int { return m.ShedFor(proc.PressureCritical) }
	}
	waited := false
	_, err := m.cfg.Machine.WaitRoom(ctx, need, shed, func(s string) {
		m.logf("%s: %s", who, s)
		if onWait != nil {
			waited = true
			onWait(proc.Wait{Reason: proc.HoldMemory, Need: need, Line: who + ": " + s})
		}
	})
	if waited {
		onWait(proc.Wait{Reason: proc.HoldNone})
	}
	return err
}
