package graphsvc

import (
	"context"
	"runtime/metrics"
	"slices"
	"sync"
	"time"
)

// Heavy refreshes take turns
//
// A loaded graph is small beside what refreshing one costs for a moment: a first index or a bulk
// read (a branch switch) links thousands of files, an exact pass type-checks a member (in this
// process for the Go pack), a refresh applies the facts of thousands of files turning exact. Each
// holds a few hundred MiB for seconds, and several workspaces refreshing at once stack them. So
// such work takes a turn (heavyGate.turn): it starts at once when nothing else heavy runs (one
// workspace never waits) or when the graphs' tallies, the bursts the running ones are expected to
// reach and its own fit the memory budget together; else it waits in a queue, a question's work
// before work no question asked for, then in order of arrival, and only the head starts (a small
// one never overtakes it, so none waits forever). A burst is expected at what the workspace's last
// work of the same kind reached (the heap the process held above what it held when the work
// started, sampled while heavy work runs), else at a default by kind and size. With no budget
// nothing waits.
//
// The lock order: a refresh waits for its turn with its workspace's lock (wsState.mu) held, and an
// exact pass takes that lock while its turn runs (to take in its fragments and to apply them). So a
// refresh never waits while work of its own workspace runs: it is admitted at once, past the budget
// if need be, and so is one already waiting when a pass of its workspace is admitted. Otherwise each
// would wait for the other, and every question about the workspace for both. A workspace has one
// refresh at a time (the lock), so what runs goes past the budget by at most one refresh's burst for
// each workspace with a pass running. Nothing else may wait for a turn with that lock held.

// heavyGate is the service's queue of heavy work.
type heavyGate struct {
	mu      sync.Mutex
	running []*heavyTicket
	queue   []*heavyTicket
	seq     uint64
	bursts  map[burstKey]int64 // the last burst of each workspace's work of each kind
	sample  bool               // the sampler runs
	waits   int                // turns that waited (tests)
}

type burstKey struct {
	st   *wsState
	kind string
}

// heavyTicket is one piece of heavy work, waiting or running.
type heavyTicket struct {
	st         *wsState
	kind       string
	expect     int64
	asked      bool
	seq        uint64
	ready      chan struct{}
	base, peak int64
}

// Heavy work kinds: a refresh that reads or applies many files, and a member's exact pass.
const (
	heavyRefresh = "refresh"
	heavyExact   = "exact:"
)

// Default bursts when a workspace has none of its own yet: per file a refresh reads or applies
// (the linker's tables and the fragments in flight; a first index of a 7,500-file tree
// peaked ~230 MiB over its idle heap), and for an exact pass.
const (
	burstPerFile      = 32 << 10
	minBurst          = 32 << 20
	defaultExactBurst = 256 << 20
)

// expected is the burst work of kind on st is expected to reach: its last one, else the default
// for files files.
func (g *heavyGate) expected(st *wsState, kind string, files int) int64 {
	g.mu.Lock()
	b, ok := g.bursts[burstKey{st, kind}]
	g.mu.Unlock()
	if ok {
		return b
	}
	if kind != heavyRefresh {
		return defaultExactBurst
	}
	return max(minBurst, int64(files)*burstPerFile)
}

// turn waits for heavy work's turn under the budget and returns the func that ends it, and how
// long it waited. ctx or the service ending stops the wait (the error). asked: a question waits
// for it.
func (s *Service) turn(ctx context.Context, st *wsState, kind string, files int, asked bool) (func(), time.Duration, error) {
	budget := s.cfg.MemoryBudget
	if budget <= 0 {
		return func() {}, 0, nil
	}
	g := &s.heavy
	t := &heavyTicket{st: st, kind: kind, expect: g.expected(st, kind, files), asked: asked, ready: make(chan struct{})}
	g.mu.Lock()
	g.seq++
	t.seq = g.seq
	g.queue = append(g.queue, t)
	slices.SortStableFunc(g.queue, func(a, b *heavyTicket) int {
		if a.asked != b.asked {
			if a.asked {
				return -1
			}
			return 1
		}
		return int(a.seq - b.seq)
	})
	s.admitLocked()
	g.mu.Unlock()
	start := time.Now()
	waited := time.Duration(0)
	select {
	case <-t.ready:
	default:
		g.mu.Lock()
		g.waits++
		g.mu.Unlock()
		s.log.Info("graph: a heavy refresh waits for memory", "root", st.root, "kind", kind, "expectMiB", t.expect>>20,
			"heldMiB", s.heldTotal()>>20, "budgetMiB", budget>>20)
		select {
		case <-t.ready:
		case <-ctx.Done():
			s.leave(t)
			return func() {}, time.Since(start), ctx.Err()
		case <-s.ctx.Done():
			s.leave(t)
			return func() {}, time.Since(start), ErrClosed
		}
		waited = time.Since(start)
	}
	var once sync.Once
	return func() { once.Do(func() { s.done(t) }) }, waited, nil
}

// leave takes a ticket that will not run out of the queue (or ends it, if it was admitted as it
// gave up).
func (s *Service) leave(t *heavyTicket) {
	g := &s.heavy
	g.mu.Lock()
	if i := slices.Index(g.queue, t); i >= 0 {
		g.queue = slices.Delete(g.queue, i, i+1)
		s.admitLocked()
		g.mu.Unlock()
		return
	}
	g.mu.Unlock()
	s.done(t)
}

// done ends running work: its burst is remembered for its workspace and kind, and the queue's
// head is admitted if it now fits.
func (s *Service) done(t *heavyTicket) {
	g := &s.heavy
	now := heapHeld()
	g.mu.Lock()
	defer g.mu.Unlock()
	i := slices.Index(g.running, t)
	if i < 0 {
		return
	}
	g.running = slices.Delete(g.running, i, i+1)
	t.peak = max(t.peak, now)
	if g.bursts == nil {
		g.bursts = map[burstKey]int64{}
	}
	g.bursts[burstKey{t.st, t.kind}] = max(t.peak-t.base, 0)
	s.admitLocked()
}

// admitLocked starts the queue's head while it fits, and first, whatever its place and size, each
// refresh whose own workspace has work running: that work may be waiting for the lock the refresh
// holds (the lock order above). Caller holds g.mu.
func (s *Service) admitLocked() {
	g := &s.heavy
	for len(g.queue) > 0 {
		next := slices.IndexFunc(g.queue, func(t *heavyTicket) bool {
			return t.kind == heavyRefresh && slices.ContainsFunc(g.running, func(r *heavyTicket) bool { return r.st == t.st })
		})
		if next < 0 {
			next = 0
			if len(g.running) > 0 {
				sum := s.heldTotal() + g.queue[0].expect
				for _, r := range g.running {
					sum += r.expect
				}
				if sum > s.cfg.MemoryBudget {
					return
				}
			}
		}
		t := g.queue[next]
		g.queue = slices.Delete(g.queue, next, next+1)
		t.base = heapHeld()
		t.peak = t.base
		g.running = append(g.running, t)
		close(t.ready)
		if !g.sample {
			g.sample = true
			go s.sampleBursts()
		}
	}
}

// sampleBursts records the heap the process holds into every running ticket's peak, every
// burstEvery while heavy work runs.
func (s *Service) sampleBursts() {
	g := &s.heavy
	t := time.NewTicker(burstEvery)
	defer t.Stop()
	for {
		select {
		case <-t.C:
		case <-s.ctx.Done():
			g.mu.Lock()
			g.sample = false
			g.mu.Unlock()
			return
		}
		h := heapHeld()
		g.mu.Lock()
		if len(g.running) == 0 {
			g.sample = false
			g.mu.Unlock()
			return
		}
		for _, r := range g.running {
			r.peak = max(r.peak, h)
		}
		g.mu.Unlock()
	}
}

const burstEvery = 50 * time.Millisecond

// waiting reports whether heavy work of st waits for its turn.
func (g *heavyGate) waiting(st *wsState) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.ContainsFunc(g.queue, func(t *heavyTicket) bool { return t.st == st })
}

// waitingKinds are the kinds of st's heavy work waiting for a turn.
func (g *heavyGate) waitingKinds(st *wsState) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []string
	for _, t := range g.queue {
		if t.st == st {
			out = append(out, t.kind)
		}
	}
	return out
}

// heldTotal is what the loaded graphs hold together, at their last tallies.
func (s *Service) heldTotal() int64 {
	var n int64
	for _, st := range s.states() {
		n += st.held().Bytes()
	}
	return n
}

// heapHeld is the memory the Go runtime holds from the system and has not given back: what the
// heap adds to the resident set.
func heapHeld() int64 {
	sm := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	metrics.Read(sm)
	var n int64
	if sm[0].Value.Kind() == metrics.KindUint64 {
		n = int64(sm[0].Value.Uint64())
	}
	if sm[1].Value.Kind() == metrics.KindUint64 {
		n -= int64(sm[1].Value.Uint64())
	}
	return n
}
