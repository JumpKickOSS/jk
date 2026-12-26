package pack

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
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
	// CodeMemoryRetry is the info diagnostic a retry leaves on its step: the run went on with more,
	// and the size that worked is remembered. A retry that does not work fails the step, which says
	// what to do.
	CodeMemoryRetry = "core:memory-retry"
	// CodeInputChanged is the warning of a step whose input was edited while it ran. It stays a
	// warning: what the run answered may be of neither the old content nor the new, so the person
	// must build again.
	CodeInputChanged = "core:input-changed"
	// CodeWorkerReplay is the warning of an execution run again because its worker died of
	// something other than memory, or an exec action's process was killed while within its own.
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

// diedOfMemory reports whether a process that ended as exit, with tail its last lines,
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

// memoryDeath is how a process's end reads as far as memory goes: of its ceiling, which a larger
// one cures (the retry ladder), of a limit apart from it (protocol.MemoryLimit), at its cgroup cap,
// which no retry cures, killed while within its own memory, which a run at the same size may
// survive, or none of these.
type memoryDeath struct {
	ceiling bool
	limit   *protocol.MemoryLimit
	atCap   bool
	killed  bool
}

// readMemoryDeath reads how a process that ended as exit, killed as kill says, with tail its last
// lines, died by spec: at its cap when the kernel counted it so; else a limit one of the lines names,
// whatever the exit (the runtime's own words say what ran out: a runtime may exit alike whatever ran
// out); else its ceiling when diedOfMemory. A kill known to come of something other than the
// process's own memory (the host out of it, somebody's kill -9) is no death of its ceiling, though
// spec names the signal: a larger one does not help, and would be remembered.
func readMemoryDeath(spec *protocol.OutOfMemory, exit *proc.Exit, kill proc.MemoryKill, tail []string) memoryDeath {
	if kill.Cause == proc.KillAtCap {
		return memoryDeath{atCap: true}
	}
	if spec == nil {
		return memoryDeath{}
	}
	for i := range spec.Limits {
		l := &spec.Limits[i]
		for _, line := range tail {
			for _, want := range l.Lines {
				if want != "" && strings.Contains(line, want) {
					return memoryDeath{limit: l}
				}
			}
		}
	}
	if kill.Cause == proc.KillByKernel || kill.Cause == proc.KillOutside {
		return memoryDeath{ceiling: diedOfMemory(spec, nil, tail), killed: diedOfMemory(spec, exit, nil)}
	}
	return memoryDeath{ceiling: diedOfMemory(spec, exit, tail)}
}

// MemoryDeath reads a process's end by spec, as jkd reads a worker's or an exec's: exit code
// code or signal (as proc names them, who sent it not known), tail its last lines. ceiling: it died of its ceiling, which
// jkd retries on twice the size; limit: the limit apart from the ceiling it ran out of, nil for
// none. For a pack's tests of its own declarations.
func MemoryDeath(spec *protocol.OutOfMemory, code int, signal string, tail []string) (ceiling bool, limit *protocol.MemoryLimit) {
	d := readMemoryDeath(spec, &proc.Exit{Code: code, Signal: signal}, proc.MemoryKill{}, tail)
	return d.ceiling, d.limit
}

// limitArg finds the one argument of argv that sets a limit (arg, a size after it): its index
// and size. ok is false when arg is empty, when no argument or more than one sets it (one a
// person added beside the pack's: theirs, not jk's to raise), or when the size does not parse.
func limitArg(argv []string, arg string) (at int, size int64, ok bool) {
	if arg == "" {
		return 0, 0, false
	}
	at = -1
	for i, a := range argv {
		if strings.HasPrefix(a, arg) {
			if at >= 0 {
				return 0, 0, false
			}
			at = i
		}
	}
	if at < 0 {
		return 0, 0, false
	}
	size, ok = parseSize(argv[at][len(arg):])
	return at, size, ok
}

// parseSize reads a size: bytes, or KiB, MiB, GiB or TiB with a suffix k, m, g or t (either case).
func parseSize(s string) (int64, bool) {
	shift := 0
	if n := len(s); n > 0 {
		switch s[n-1] {
		case 'k', 'K':
			shift = 10
		case 'm', 'M':
			shift = 20
		case 'g', 'G':
			shift = 30
		case 't', 'T':
			shift = 40
		}
		if shift > 0 {
			s = s[:n-1]
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v <= 0 || v > math.MaxInt64>>shift {
		return 0, false
	}
	return v << shift, true
}

// formatSize writes n bytes as parseSize reads it, in the largest unit that holds it whole.
func formatSize(n int64) string {
	for _, u := range []struct {
		shift  int
		suffix string
	}{{40, "t"}, {30, "g"}, {20, "m"}, {10, "k"}} {
		if n >= 1<<u.shift && n%(1<<u.shift) == 0 {
			return strconv.FormatInt(n>>u.shift, 10) + u.suffix
		}
	}
	return strconv.FormatInt(n, 10)
}

// limitKey is the key under which raised holds what a retry raised limit arg of the process or
// run whose memory key is key to.
func limitKey(key, arg string) string { return key + " " + arg }

// withRaisedLimits is argv with each limit a retry raised for key (in r) set to the raised size,
// where argv's own argument sets it alone (limitArg). argv itself is not changed.
func withRaisedLimits(argv []string, key string, r *raised) []string {
	out := argv
	cloned := false
	for arg, to := range r.limits(key) {
		if at, size, ok := limitArg(out, arg); ok && to > size {
			if !cloned {
				out, cloned = slices.Clone(argv), true
			}
			out[at] = arg + formatSize(to)
		}
	}
	return out
}

// limitRetry decides what to do with a run of action by who that ran out of limit l, the run's
// argv setting it as limitArg reads (at its size, 0 when not jk's to raise), under key: run it
// again once with the limit doubled (to > 0, and line the warning), or fail with err. A limit a
// retry raised already, in this run or an earlier one of this daemon, is not raised again.
func limitRetry(who, action string, l *protocol.MemoryLimit, size int64, key string, r *raised) (to int64, line string, err error) {
	if size > 0 && r.get(limitKey(key, l.Arg)) == 0 {
		to = 2 * size
		r.raise(limitKey(key, l.Arg), to)
		return to, fmt.Sprintf("%s ran out of %s at %s running %s; ran it again with %s%s (a larger memory ceiling does not cure it)",
			who, l.Name, proc.FormatBytes(size), action, l.Arg, formatSize(to)), nil
	}
	msg := fmt.Sprintf("%s ran out of %s running %s; not run again: a larger memory ceiling does not cure it", who, l.Name, action)
	if size > 0 {
		msg += fmt.Sprintf(", and it ran out again at %s, raised once already", proc.FormatBytes(size))
	}
	if l.Remedy != "" {
		msg += " (" + l.Remedy + ")"
	}
	return 0, "", errors.New(msg)
}

// retryLine is what a retry leaves: who ran out at from running action, and runs it at to.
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

// limits are the limits retries raised for key (limitKey): argument to size.
func (r *raised) limits(key string) map[string]int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out map[string]int64
	for k, v := range r.m {
		if arg, ok := strings.CutPrefix(k, key+" "); ok {
			if out == nil {
				out = map[string]int64{}
			}
			out[arg] = v
		}
	}
	return out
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
