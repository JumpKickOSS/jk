package sched

import (
	"cmp"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"time"
)

// DefaultStarveAfter is how many times a waiting node may be passed over for later, smaller ones
// before what it needs is reserved for it (reserve.go).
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
	// Headroom is how many slots a running step keeps from the steps of its job whose remaining
	// chain is far shorter than its own (leadOver); zero keeps none.
	Headroom int
	Clock    Clock
}

// Scheduler owns one resource budget and runs any number of graphs against it at once.
//
// What a request was granted belongs to its job's share until it is released: by the job as each
// node ends (exchange), by withdraw for a grant whose node never started, and by leave for
// whatever is left when the job returns. A job that stops withdraws all it waits for at once and
// asks for nothing after, so nothing is granted to it from then on.
//
// Lock order: Scheduler.mu, then jobRun.mu (a grant is posted to its job's inbox under
// Scheduler.mu). Nothing takes Scheduler.mu while it holds a jobRun.mu, and neither is held while
// a runner, a cache or an event sink runs.
type Scheduler struct {
	cfg Config

	mu        sync.Mutex
	usedSlots int
	usedMem   int64
	locks     map[string]*request
	waiting   []*request
	seq       uint64
	jobSeq    uint64
	grants    uint64 // how many requests were ever granted
	looking   bool   // a look at the queue is due without an event (reconsiderLater)
	shares    map[*jobRun]*share
}

type share struct {
	seq     uint64
	running int // nodes holding resources
	slots   int
	grants  uint64
	// held are the job's requests holding resources, in grant order.
	held []*request
	// ready are the remaining chains of the job's nodes that are ready and hold nothing yet (in
	// their cache check, or waiting), by node: a lead whose step just ended keeps its headroom for
	// the next step of its chain while that one is checked.
	ready map[int]int64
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
	// cost is how long the node is expected to run, 0 when nothing says.
	cost time.Duration
	// order and taken are when it was granted: after how many grants, and the time.
	order uint64
	taken time.Time
	// starvedAt is how many grants there had been when it was reserved for, 0 while it is not: what
	// was granted later did not hold it back then. patience and turns are the reservation's
	// (reserve.go).
	starvedAt uint64
	patience  time.Time
	turns     int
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
	s.shares[j] = &share{seq: s.jobSeq, ready: map[int]int64{}}
}

// leave ends j's share: what it still holds or waits for goes back to the budget.
func (s *Scheduler) leave(j *jobRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropWaiting(j)
	for _, r := range slices.Clone(s.shares[j].held) {
		s.releaseLocked(r)
	}
	delete(s.shares, j)
	s.dispatch()
}

// newRequest normalizes a node's needs against the budget: a need larger than the budget is
// lowered to it, so the node runs alone rather than never.
func (s *Scheduler) newRequest(j *jobRun, node int, n *Node, prio int64) *request {
	r := &request{job: j, node: node, prio: prio}
	if j.priced {
		r.cost = time.Duration(j.costs[node]) * time.Millisecond
	}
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

// withdraw takes everything j waits for out of the queue and gives back unstarted, those of its
// requests whose nodes had not started (granted ones among them: their grant is still in j's
// inbox). One pass, so the room it frees goes to other jobs and never to the job that is stopping.
func (s *Scheduler) withdraw(j *jobRun, unstarted []*request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropWaiting(j)
	for _, r := range unstarted {
		s.releaseLocked(r)
	}
	s.dispatch()
}

// dropWaiting takes j's requests out of the queue. Under the lock.
func (s *Scheduler) dropWaiting(j *jobRun) {
	s.waiting = slices.DeleteFunc(s.waiting, func(r *request) bool { return r.job == j })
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
		if i := slices.Index(sh.held, r); i >= 0 {
			sh.held = slices.Delete(sh.held, i, i+1)
		}
	}
}

// dispatch grants every waiting request that fits, one at a time, fairest first, but what a
// reservation keeps for a request that waited too long. Under the lock.
func (s *Scheduler) dispatch() {
	for {
		now := s.cfg.Clock.Now()
		order := slices.Clone(s.waiting)
		slices.SortStableFunc(order, s.fairer)
		var kept *reservation
		if first := s.starved(); first != nil {
			if h, _ := s.fit(first); h.Reason == HoldNone {
				s.take(first, now)
				continue
			}
			kept = s.reserve(first, now)
		}
		var grant *request
		var passed []*request
		for _, r := range order {
			h, own := s.fit(r)
			if h.Reason == HoldNone && kept != nil && !kept.admits(r) {
				h = kept.hold()
				s.reconsiderLater()
			}
			if h.Reason == HoldNone {
				grant = r
				break
			}
			s.setHold(r, h)
			if !own { // its own job's limit is nothing another job could give it
				passed = append(passed, r)
			}
		}
		if grant == nil {
			return
		}
		s.take(grant, now)
		for _, p := range passed {
			p.bypassed++
			if s.cfg.StarveAfter > 0 && p.bypassed >= s.cfg.StarveAfter && p.starvedAt == 0 {
				p.starvedAt = s.grants
			}
		}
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
func (s *Scheduler) fit(r *request) (h Hold, own bool) {
	freeSlots, freeMem := s.cfg.Slots-s.usedSlots, s.cfg.Memory-s.usedMem
	sh := s.shares[r.job]
	if sh != nil && r.job.limited(sh) {
		return Hold{HoldSlots, fmt.Sprintf("job limit (%d/%d running)", sh.running, r.job.job.MaxParallel)}, true
	}
	if r.slots > freeSlots {
		return Hold{HoldSlots, fmt.Sprintf("%d/%d slots in use", s.usedSlots, s.cfg.Slots)}, false
	}
	if lead := s.leadOver(sh, r); lead != nil {
		if kept := s.headroom(lead); r.slots > freeSlots-kept {
			return Hold{HoldSlots, fmt.Sprintf("%d/%d slots in use, %d kept for %s's chain", s.usedSlots, s.cfg.Slots, kept, lead.job.g.nodes[lead.node].ID)}, false
		}
	}
	if s.cfg.Memory > 0 && r.mem > freeMem {
		return Hold{HoldMemory, fmt.Sprintf("needs %s (%s free of %s)", formatBytes(r.mem), formatBytes(max(0, s.cfg.Memory-s.usedMem)), formatBytes(s.cfg.Memory))}, false
	}
	for _, l := range r.locks {
		if h := s.locks[l]; h != nil {
			return Hold{HoldLock, fmt.Sprintf("%s held by %s/%s", l, h.job.job.ID, h.job.g.nodes[h.node].ID)}, false
		}
	}
	return Hold{}, false
}

// LeadRatio is how many times longer the remaining chain of a running node (its lead) must be than
// a waiting node's of the same job for the lead to keep headroom from it.
const LeadRatio = 2

// ready notes that j's nodes are ready, with their remaining chains, until each is granted or
// settles (settled).
func (s *Scheduler) ready(j *jobRun, nodes []int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sh := s.shares[j]; sh != nil {
		for _, i := range nodes {
			sh.ready[i] = j.heights[i]
		}
	}
}

// settled notes that j's node i ended, ran (it held a grant) or not (a cache hit, a skip): its work
// leaves the job's offWork, and a ready one's headroom, if it kept any, is given back.
func (s *Scheduler) settled(j *jobRun, i int, ran bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !j.settledWork[i] {
		j.settledWork[i] = true
		j.offWork -= j.costs[i] * int64(j.slotsOf(i))
	}
	if sh := s.shares[j]; sh != nil && !ran {
		if _, ok := sh.ready[i]; ok {
			delete(sh.ready, i)
			s.dispatch()
		}
	}
}

// leadOver is the running node of r's job whose remaining chain is at least LeadRatio times r's,
// the longest such; nil when there is none or the scheduler keeps no headroom.
//
// The job's wall is its longest chain. A step on it that keeps more of the machine busy than the
// one slot it is charged (a compiler in a runtime with its own JIT and collector threads) runs
// slower beside work that could wait: steps far off the chain run beside it in all but the
// headroom, and take it once the lead ends. At least one slot is always left to them, and a step
// whose chain nears the lead's is never held, so nothing waits for more than the lead's run. A job
// whose chains count nodes (no step priced, no weight declared) keeps no headroom.
func (s *Scheduler) leadOver(sh *share, r *request) *request {
	if sh == nil || s.cfg.Headroom <= 0 || !r.job.estimated {
		return nil
	}
	var lead *request
	for _, h := range sh.held {
		if h.prio >= LeadRatio*r.prio && (lead == nil || h.prio > lead.prio) {
			lead = h
		}
	}
	// The chain's next step, ready but not yet granted, keeps the headroom its lead kept: the
	// longest chain leads, held or not.
	for i, prio := range sh.ready {
		if i != r.node && prio >= LeadRatio*r.prio && (lead == nil || prio > lead.prio || prio == lead.prio && !lead.granted && i < lead.node) {
			lead = &request{job: r.job, node: i, prio: prio, slots: r.job.slotsOf(i)}
		}
	}
	if lead == nil || !s.fitsBeside(r.job, lead) {
		return nil
	}
	return lead
}

// fitsBeside reports whether the job's work off lead's chain fits in the slots the headroom leaves
// it, within the lead's remaining chain: held back, it still ends before the chain does, so the
// headroom costs the job nothing by its estimates. Otherwise the steps off the chain are the
// longer part of the job and take every slot.
func (s *Scheduler) fitsBeside(j *jobRun, lead *request) bool {
	beside := int64(s.cfg.Slots - max(1, lead.slots) - s.headroom(lead))
	if beside <= 0 {
		return false
	}
	off := j.offWork - lead.prio*int64(max(1, lead.slots))
	return off <= beside*lead.prio
}

// headroom is how many slots lead keeps from steps far off its chain: Config.Headroom, at most
// what leaves one slot beside the lead's own.
func (s *Scheduler) headroom(lead *request) int {
	return max(0, min(s.cfg.Headroom, s.cfg.Slots-max(1, lead.slots)-1))
}

func (s *Scheduler) setHold(r *request, h Hold) {
	if r.hold == h {
		return
	}
	r.hold = h
	r.job.post(msg{kind: msgHold, node: r.node, hold: h})
}

func (s *Scheduler) take(r *request, now time.Time) {
	if i := slices.Index(s.waiting, r); i >= 0 {
		s.waiting = slices.Delete(s.waiting, i, i+1)
	}
	s.grants++
	r.granted, r.order, r.taken = true, s.grants, now
	s.usedSlots += r.slots
	s.usedMem += r.mem
	for _, l := range r.locks {
		s.locks[l] = r
	}
	if sh := s.shares[r.job]; sh != nil {
		sh.running++
		sh.slots += r.slots
		sh.grants++
		sh.held = append(sh.held, r)
		delete(sh.ready, r.node)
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
