package pack

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/protocol"
)

// Memory that learns (docs/design/leases.md): a lease has a ceiling, what its runtime is capped
// at (${memoryBytes}, the worker's cgroup cap, Demand.Ceiling), and a reservation, what admission
// sets aside (Demand.Bytes). The reservation starts from the peak remembered for the same work and
// follows what is resident while it runs (the ledger charges the larger); the ceiling is the
// pack's, raised when a run died of memory and ran again with more.

// MemoryBook remembers memory figures across runs, per key: the journal's, for the manager's
// workspace (what one action's processes held) or for the daemon (what a host or worker process
// held: HostSet). Recall answers newest first.
type MemoryBook interface {
	Recall(key string) []journal.MemorySample
	Remember(key string, s journal.MemorySample)
}

// Reservation and retry constants.
const (
	// memoryMargin is the share of a remembered peak a reservation adds, at least
	// memoryMarginFloor: what a run like the last may hold beyond it.
	memoryMargin      = 0.15
	memoryMarginFloor = 64 * proc.MiB
	// MemoryRetries is how many times a run that died of memory runs again, each on twice the
	// ceiling of the one before (h, 2h, 4h, 8h).
	MemoryRetries = 3
	// CodeMemoryRetry is the warning a retry leaves on its step.
	CodeMemoryRetry = "core:memory-retry"
	// CodeWorkerReplay is the warning of an execution run again because its worker died of
	// something other than memory.
	CodeWorkerReplay = "core:worker-replay"
)

// reservation is what to set aside for a run declared at declared bytes under ceiling: declared
// with nothing remembered; else the largest remembered peak plus memoryMargin, held between floor
// and ceiling. While no remembered run was at least this run's scale, each peak is scaled up by
// how much larger this run is than its own (a smaller run keeps the peak); once one was, what was
// measured is the evidence and the prediction from smaller runs is dropped: a suite split over six
// test JVMs on its second run was reserved six times its one JVM's peak for as long as that
// sample was remembered.
func reservation(declared, ceiling, floor int64, samples []journal.MemorySample, scale int64) int64 {
	var peak, predicted int64
	measured := false
	for _, s := range samples {
		if s.Peak <= 0 {
			continue
		}
		peak = max(peak, s.Peak)
		if scale > 0 && s.Scale > 0 && scale > s.Scale {
			predicted = max(predicted, int64(float64(s.Peak)*float64(scale)/float64(s.Scale)))
		} else {
			measured = true
		}
	}
	if peak <= 0 {
		return declared
	}
	if !measured {
		peak = max(peak, predicted)
	}
	want := peak + max(memoryMarginFloor, int64(float64(peak)*memoryMargin))
	if ceiling > 0 {
		want = min(want, ceiling)
	}
	return max(want, floor, 1)
}

// demandGrowthMax is the most a remembered demand is grown by for a larger run (cost.childSize);
// a run larger than that against a sample is not like it, and that sample is not used.
const demandGrowthMax = 2.0

// childDemand is what one of the processes a run of size under basis starts is predicted to need
// of the memory its worker sizes them by (ExecuteParams.childDemandBytes): the largest demand
// remembered under the same basis, each grown by how much larger this run is than its own (a
// smaller run keeps it: what one process needs does not shrink with fewer classes), 0 when nothing
// usable is remembered. A sample under another basis (another runtime line, other memory flags),
// or one this run outgrows past demandGrowthMax, is not used: the worker then starts as it would
// with nothing remembered, its ladder behind it.
func childDemand(samples []journal.MemorySample, size int64, basis string) int64 {
	var out int64
	for _, s := range samples {
		if s.Demand <= 0 || s.Basis != basis {
			continue
		}
		d := float64(s.Demand)
		if size > 0 && s.Size > 0 && size > s.Size {
			g := float64(size) / float64(s.Size)
			if g > demandGrowthMax {
				continue
			}
			d *= g
		}
		out = max(out, int64(d))
	}
	return out
}

// basisDigest is the remembered form of an action's cost.childBasis: short, and the same for the
// same words.
func basisDigest(basis string) string {
	if basis == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(basis))
	return hex.EncodeToString(sum[:6])
}

// firstReservation is what a process declared by spec and sized at ceiling is reserved while
// nothing of it is remembered: the size it declares for one slot (defaultBytes, at least
// minBytes), or estimate when positive (the cost.reserveBytes of the action that starts it: the
// pack's figure from that action's size, under a ceiling it declares generously), at most
// ceiling. The slots it is offered beyond the first are room to grow into: a ceiling, not a
// reservation; the ledger charges what it holds when that is more. A ceiling a retry raised
// (raised) is reserved whole: the run before died needing more than it had.
func firstReservation(spec protocol.MemorySpec, ceiling, estimate int64, raised bool) int64 {
	if raised || spec.DefaultBytes <= 0 && estimate <= 0 {
		return ceiling
	}
	want := spec.DefaultBytes
	if estimate > 0 {
		want = estimate
	}
	return min(ceiling, max(want, spec.MinBytes))
}

// rememberedNeed is what a process whose samples these are is remembered to need: its largest
// remembered peak with memoryMargin, at least floor (reservation with no ceiling); 0 with no peak
// remembered. Free memory short at launch never sizes it under this (offerFor).
func rememberedNeed(samples []journal.MemorySample, floor int64) int64 {
	return reservation(0, 0, floor, samples, 0)
}

// raisedCeiling is the ceiling a retry raised that the newest sample remembers, 0 for none.
func raisedCeiling(samples []journal.MemorySample) int64 {
	if len(samples) > 0 && samples[0].Raised {
		return samples[0].Ceiling
	}
	return 0
}

// nextCeiling is the ceiling to run on after retries runs at cur died of memory: twice cur, held
// to limit (0 for none); false when the retries are spent or the limit gives no more.
func nextCeiling(cur, limit int64, retries int) (int64, bool) {
	if retries >= MemoryRetries || cur <= 0 {
		return 0, false
	}
	next := cur * 2
	if limit > 0 {
		next = min(next, limit)
	}
	return next, next > cur
}

// diedOfMemory reports whether a process that ended as exit, with tail its last stderr lines,
// died the way spec says its runtime dies of memory.
func diedOfMemory(spec *protocol.OutOfMemory, exit *proc.Exit, tail []string) bool {
	if spec == nil {
		return false
	}
	if exit != nil {
		if exit.Signal != "" && slices.Contains(spec.Signals, exit.Signal) {
			return true
		}
		if exit.Signal == "" && exit.Code != 0 && slices.Contains(spec.ExitCodes, exit.Code) {
			return true
		}
	}
	for _, l := range tail {
		for _, want := range spec.Lines {
			if want != "" && strings.Contains(l, want) {
				return true
			}
		}
	}
	return false
}

// retryLine is the warning a retry leaves: who ran out at from running action, and runs it at to.
func retryLine(who, action string, from, to int64, retry int) string {
	return fmt.Sprintf("%s ran out of memory at %s running %s; ran it again at %s (retry %d of %d)",
		who, proc.FormatBytes(from), action, proc.FormatBytes(to), retry, MemoryRetries)
}

// spentLine says a run that died of memory at every ceiling in tried is not run again.
func spentLine(who, action string, tried []int64, limit int64) string {
	sizes := make([]string, len(tried))
	for i, t := range tried {
		sizes[i] = proc.FormatBytes(t)
	}
	why := fmt.Sprintf("the retries are spent (%d)", MemoryRetries)
	if len(tried) <= MemoryRetries {
		why = "the most this machine's memory budget leases is " + proc.FormatBytes(limit)
	}
	return fmt.Sprintf("%s ran out of memory running %s at %s; not run again: %s", who, action, strings.Join(sizes, ", "), why)
}

// raised holds the ceilings retries raised in this daemon, per memory key, until the book has them.
type raised struct {
	mu sync.Mutex
	m  map[string]int64
}

func (r *raised) get(key string) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.m[key]
}

func (r *raised) raise(key string, to int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = map[string]int64{}
	}
	r.m[key] = max(r.m[key], to)
}

// InheritRaised takes the ceilings retries raised in old, a manager m replaces for the same
// workspace, so m starts where old's retries ended even when no book remembers them (no journal,
// or a retry still running in old). A process's (a host's, a worker's) are the daemon's (HostSet)
// and need no taking.
func (m *Manager) InheritRaised(old *Manager) {
	if old == nil || old == m {
		return
	}
	old.raised.mu.Lock()
	from := make(map[string]int64, len(old.raised.m))
	for k, v := range old.raised.m {
		from[k] = v
	}
	old.raised.mu.Unlock()
	for k, v := range from {
		m.raised.raise(k, v)
	}
}

// recall is the book's samples for key; none without a book.
func (m *Manager) recall(key string) []journal.MemorySample {
	if m.cfg.Memory == nil {
		return nil
	}
	return m.cfg.Memory.Recall(key)
}

// remember records s under key, when there is a book.
func (m *Manager) remember(key string, s journal.MemorySample) {
	if m.cfg.Memory == nil {
		return
	}
	m.cfg.Memory.Remember(key, s)
}

// recallProcess is the daemon's samples for a process's key (a host's, a worker's: HostSet).
func (m *Manager) recallProcess(key string) []journal.MemorySample { return m.cfg.Hosts.recall(key) }

// rememberProcess records s under a process's key in the daemon's book.
func (m *Manager) rememberProcess(key string, s journal.MemorySample) { m.cfg.Hosts.remember(key, s) }

// ceilingForProcess is ceilingFor for a process's key: what a retry raised in this daemon, else
// the daemon's book.
func (m *Manager) ceilingForProcess(key string, declared int64, samples []journal.MemorySample) (int64, bool) {
	r := max(m.cfg.Hosts.raised.get(key), raisedCeiling(samples))
	if r > declared {
		return r, true
	}
	return declared, false
}

// ceilingFor is the ceiling a run of key declared at declared bytes starts under: the larger of
// declared and what a retry raised (this daemon's, else the book's).
func (m *Manager) ceilingFor(key string, declared int64, samples []journal.MemorySample) (int64, bool) {
	r := max(m.raised.get(key), raisedCeiling(samples))
	if r > declared {
		return r, true
	}
	return declared, false
}

// workerMemoryKey is the memory key of a worker process of pack: "<pack>/<process>".
func workerMemoryKey(pack, process string) string { return pack + "/" + process }

// workspaceMemoryKey is the memory key of a workspace-scoped worker process (WorkerLaunch.Scope):
// the process's key, then the workspace's digest. It lives in the daemon's book with the other
// processes' keys, and a retry raises it as theirs; no other workspace reads it.
func workspaceMemoryKey(pack, process, root string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(root)))
	return workerMemoryKey(pack, process) + "@" + hex.EncodeToString(sum[:6])
}

// processOf is the worker process launch's pool runs in: its shared process, else the pool.
func processOf(launch *protocol.WorkerLaunch) string {
	if launch.Process != "" {
		return launch.Process
	}
	return launch.Pool
}

// childMemoryKey is the memory key of the processes one action's execution starts.
func childMemoryKey(pack, pool, action string) string {
	return pack + "/" + pool + "/children/" + action
}

// memoryLimit is the most a retry may raise a ceiling to: the ledger's budget, the pool's own
// budget when it has one, and the pool's maxBytes.
func (m *Manager) memoryLimit(pack string, launch *protocol.WorkerLaunch) int64 {
	limit := m.cfg.Leases.CapacityBytes()
	if launch != nil {
		if b := m.poolBudget(pack, launch.Pool); b > 0 && (limit <= 0 || b < limit) {
			limit = b
		}
		if mx := launch.Memory.MaxBytes; mx > 0 && (limit <= 0 || mx < limit) {
			limit = mx
		}
	}
	return limit
}
