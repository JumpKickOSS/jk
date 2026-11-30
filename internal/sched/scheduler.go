package sched

import (
	"cmp"
	"fmt"
	"runtime"
	"slices"
	"sync"
)

// DefaultStarveAfter is how many times a waiting node may be passed over for later, smaller ones
// before it reserves what it needs and nothing else may take that.
const DefaultStarveAfter = 8

// Config builds a Scheduler.
type Config struct {
	// Slots is how many slots all jobs share; runtime.GOMAXPROCS(0) when zero: the CPUs this
	// process may use (a container's or cgroup's CPU quota, which the Go runtime reads), not
	// every CPU the host shows.
	Slots int
	// Memory is the bytes all jobs share; zero is no memory bound.
	Memory int64
	// StarveAfter: see DefaultStarveAfter. Negative never reserves.
	StarveAfter int
	Clock       Clock
}

// Scheduler owns one resource budget and runs any number of graphs against it at once.
type Scheduler struct {
	cfg Config

	mu        sync.Mutex
	usedSlots int
	usedMem   int64
	locks     map[string]*request
	waiting   []*request
	seq       uint64
	jobSeq    uint64
	shares    map[*jobRun]*share
}

type share struct {
	seq     uint64
	running int // nodes holding resources
	slots   int
	grants  uint64
}

type request struct {
	job      *jobRun
	node     int
	slots    int
	mem      int64
	locks    []string
	prio     int64
	seq      uint64
	bypassed int
	hold     Hold
	granted  bool
}

// New returns a scheduler.
func New(cfg Config) *Scheduler {
	if cfg.Slots <= 0 {
		cfg.Slots = runtime.GOMAXPROCS(0)
	}
	if cfg.StarveAfter == 0 {
		cfg.StarveAfter = DefaultStarveAfter
	}
	if cfg.Clock == nil {
		cfg.Clock = SystemClock()
	}
	return &Scheduler{cfg: cfg, locks: map[string]*request{}, shares: map[*jobRun]*share{}}
}

// Usage is the budget as a status line reads it.
type Usage struct {
	Slots, SlotsUsed int
	Memory, MemUsed  int64
	Waiting          int
	Jobs             int
	Locks            map[string]string // lock name -> "job/node" holding it
}

// Usage reads the budget.
func (s *Scheduler) Usage() Usage {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := Usage{Slots: s.cfg.Slots, SlotsUsed: s.usedSlots, Memory: s.cfg.Memory, MemUsed: s.usedMem,
		Waiting: len(s.waiting), Jobs: len(s.shares), Locks: map[string]string{}}
	for name, r := range s.locks {
		u.Locks[name] = r.job.job.ID + "/" + r.job.g.nodes[r.node].ID
	}
	return u
}

func (s *Scheduler) join(j *jobRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobSeq++
	s.shares[j] = &share{seq: s.jobSeq}
}

func (s *Scheduler) leave(j *jobRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.shares, j)
	s.dispatch()
}

// newRequest normalizes a node's needs against the budget: a need larger than the budget is
// lowered to it, so the node runs alone rather than never.
func (s *Scheduler) newRequest(j *jobRun, node int, n *Node, prio int64) *request {
	r := &request{job: j, node: node, prio: prio}
	r.slots = min(max(1, n.Needs.Slots), s.cfg.Slots)
	if s.cfg.Memory > 0 {
		r.mem = min(max(0, n.Needs.Memory), s.cfg.Memory)
	}
	r.locks = slices.Compact(slices.Sorted(slices.Values(n.Needs.Locks)))
	return r
}

// exchange releases done, when set, and queues every request of add, then grants what fits: one
// pass, so a node that a finished one unblocks competes with the waiting nodes for the slot that
// node frees, rather than finding it already given away.
func (s *Scheduler) exchange(done *request, add []*request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if done != nil {
		s.releaseLocked(done)
	}
	for _, r := range add {
		s.seq++
		r.seq = s.seq
		s.waiting = append(s.waiting, r)
	}
	s.dispatch()
}

// withdraw takes r out of the queue. False when it was already granted: the grant is on its way to
// the job, which must release it.
func (s *Scheduler) withdraw(r *request) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.granted {
		return false
	}
	if i := slices.Index(s.waiting, r); i >= 0 {
		s.waiting = slices.Delete(s.waiting, i, i+1)
	}
	s.dispatch()
	return true
}

func (s *Scheduler) release(r *request) { s.exchange(r, nil) }

func (s *Scheduler) releaseLocked(r *request) {
	if !r.granted {
		return
	}
	r.granted = false
	s.usedSlots -= r.slots
	s.usedMem -= r.mem
	for _, l := range r.locks {
		if s.locks[l] == r {
			delete(s.locks, l)
		}
	}
	if sh := s.shares[r.job]; sh != nil {
		sh.running--
		sh.slots -= r.slots
	}
}

// dispatch grants every waiting request that fits, one at a time, fairest first. Under the lock.
func (s *Scheduler) dispatch() {
	for {
		order := slices.Clone(s.waiting)
		slices.SortStableFunc(order, s.fairer)
		freeSlots := s.cfg.Slots - s.usedSlots
		freeMem := s.cfg.Memory - s.usedMem
		reserved := map[string]bool{}
		var grant *request
		var passed []*request
		for _, r := range order {
			h, own := s.fit(r, freeSlots, freeMem, reserved)
			if h.Reason == HoldNone {
				grant = r
				break
			}
			s.setHold(r, h)
			if own {
				continue // its own job's limit: nothing another job could give it
			}
			passed = append(passed, r)
			if s.cfg.StarveAfter > 0 && r.bypassed >= s.cfg.StarveAfter {
				freeSlots -= r.slots
				freeMem -= r.mem
				for _, l := range r.locks {
					reserved[l] = true
				}
			}
		}
		if grant == nil {
			return
		}
		for _, p := range passed {
			p.bypassed++
		}
		s.take(grant)
	}
}

// fairer orders a before b: the job with fewer slots in use, then fewer grants so far, then the
// older job; inside a job the higher node, then the one declared first.
func (s *Scheduler) fairer(a, b *request) int {
	if a.job != b.job {
		sa, sb := s.shares[a.job], s.shares[b.job]
		if sa != nil && sb != nil {
			if c := cmp.Compare(sa.slots, sb.slots); c != 0 {
				return c
			}
			if c := cmp.Compare(sa.grants, sb.grants); c != 0 {
				return c
			}
			return cmp.Compare(sa.seq, sb.seq)
		}
	}
	if c := cmp.Compare(b.prio, a.prio); c != 0 {
		return c
	}
	if a.job == b.job {
		if c := cmp.Compare(a.node, b.node); c != 0 {
			return c
		}
	}
	return cmp.Compare(a.seq, b.seq)
}

// fit says what holds r back, if anything; own is true when that is its own job's parallelism
// limit.
func (s *Scheduler) fit(r *request, freeSlots int, freeMem int64, reserved map[string]bool) (h Hold, own bool) {
	sh := s.shares[r.job]
	if sh != nil && r.job.limited(sh) {
		return Hold{HoldSlots, fmt.Sprintf("job limit (%d/%d running)", sh.running, r.job.job.MaxParallel)}, true
	}
	if r.slots > freeSlots {
		return Hold{HoldSlots, fmt.Sprintf("%d/%d slots in use", s.usedSlots, s.cfg.Slots)}, false
	}
	if s.cfg.Memory > 0 && r.mem > freeMem {
		return Hold{HoldMemory, fmt.Sprintf("needs %s (%s free of %s)", formatBytes(r.mem), formatBytes(max(0, s.cfg.Memory-s.usedMem)), formatBytes(s.cfg.Memory))}, false
	}
	for _, l := range r.locks {
		if h := s.locks[l]; h != nil {
			return Hold{HoldLock, fmt.Sprintf("%s held by %s/%s", l, h.job.job.ID, h.job.g.nodes[h.node].ID)}, false
		}
		if reserved[l] {
			return Hold{HoldLock, l + " reserved for a node waiting longer"}, false
		}
	}
	return Hold{}, false
}

func (s *Scheduler) setHold(r *request, h Hold) {
	if r.hold == h {
		return
	}
	r.hold = h
	r.job.post(msg{kind: msgHold, node: r.node, hold: h})
}

func (s *Scheduler) take(r *request) {
	if i := slices.Index(s.waiting, r); i >= 0 {
		s.waiting = slices.Delete(s.waiting, i, i+1)
	}
	r.granted = true
	s.usedSlots += r.slots
	s.usedMem += r.mem
	for _, l := range r.locks {
		s.locks[l] = r
	}
	if sh := s.shares[r.job]; sh != nil {
		sh.running++
		sh.slots += r.slots
		sh.grants++
	}
	r.job.post(msg{kind: msgGranted, node: r.node})
}

func formatBytes(b int64) string {
	const mib, gib = 1 << 20, 1 << 30
	if b >= gib {
		return fmt.Sprintf("%.1f GiB", float64(b)/gib)
	}
	return fmt.Sprintf("%d MiB", b/mib)
}
