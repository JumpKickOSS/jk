package sched

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

// A reservation is what a request that was passed over too often (Config.StarveAfter) gets, one
// request at a time, the longest starved first. It makes two promises:
//
//   - The request starts. What it waits for once it is reserved for is what was running then (its
//     blockers); nothing granted after may put off its start for long.
//   - The host is not idle for it meanwhile. While its blockers run, a later request still gets what
//     is free where it is expected to end before the blockers do, or fits beside the reserved
//     request once that starts.
//
// Expected ends are estimates: a run past its estimate, or with none, is expected to take as long
// again as it has. A later request with no estimate is let through while a blocker holds the
// reserved request back. Once every blocker is gone, only what was let through is in the way, and
// nothing more is; should that run far past what was expected of it, it counts as a blocker in its
// turn, and each such turn waits twice as long as the one before, so turns end.

const (
	// unknownRun is the least a run without an estimate, or past it, is expected to take still.
	unknownRun = 10 * time.Second
	// reconsider is how often a reservation that keeps something back is looked at again: what a
	// run is expected to take still changes with time alone.
	reconsider = time.Second
)

// starved is the request to reserve for: the longest starved one that resources alone hold back,
// or that can start now. Under the lock.
func (s *Scheduler) starved() *request {
	var out *request
	for _, r := range s.waiting {
		if r.starvedAt == 0 || out != nil && out.starvedAt <= r.starvedAt {
			continue
		}
		if h, _ := s.fit(r); h.Reason != HoldNone && s.room(nil).holds(r) {
			continue // its job's limit or a headroom: what is kept for it would help nobody
		}
		out = r
	}
	return out
}

// room is a budget: what is free of it, and the locks held.
type room struct {
	slots  int
	mem    int64
	memory bool // whether there is a memory bound
	locks  map[string]*request
}

// room is what would be free if gone (nil for none) of what is held had ended.
func (s *Scheduler) room(gone func(*request) bool) room {
	out := room{slots: s.cfg.Slots - s.usedSlots, mem: s.cfg.Memory - s.usedMem, memory: s.cfg.Memory > 0, locks: map[string]*request{}}
	for l, r := range s.locks {
		out.locks[l] = r
	}
	if gone != nil {
		for _, h := range s.running() {
			if gone(h) {
				out.end(h)
			}
		}
	}
	return out
}

func (o *room) end(h *request) {
	o.slots += h.slots
	o.mem += h.mem
	for _, l := range h.locks {
		delete(o.locks, l)
	}
}

func (o *room) start(r *request) {
	o.slots -= r.slots
	o.mem -= r.mem
	for _, l := range r.locks {
		o.locks[l] = r
	}
}

func (o room) holds(r *request) bool {
	return r.slots <= o.slots && (!o.memory || r.mem <= o.mem) &&
		!slices.ContainsFunc(r.locks, func(l string) bool { return o.locks[l] != nil })
}

// running are the requests of every job that hold resources, in grant order.
func (s *Scheduler) running() []*request {
	var out []*request
	for _, sh := range s.shares {
		out = append(out, sh.held...)
	}
	slices.SortFunc(out, func(a, b *request) int { return cmp.Compare(a.order, b.order) })
	return out
}

// left is how long r, which runs, is expected to run still.
func (r *request) left(now time.Time) time.Duration {
	ran := now.Sub(r.taken)
	if r.cost > ran {
		return r.cost - ran
	}
	return max(unknownRun, ran)
}

// reservation is what one dispatch pass keeps for a starved request that cannot start yet.
type reservation struct {
	of      *request
	blocked bool          // something that ran before it was reserved for is still in its way
	in      time.Duration // when it is expected to start
	beside  room          // what is free then, beside it
	after   *request      // what it is expected to wait for longest
}

// reserve works out the reservation of r. Under the lock.
func (s *Scheduler) reserve(r *request, now time.Time) *reservation {
	v := &reservation{of: r}
	running := s.running()
	slices.SortStableFunc(running, func(a, b *request) int { return cmp.Compare(a.left(now), b.left(now)) })
	v.beside = s.room(nil)
	for _, h := range running {
		if v.beside.holds(r) {
			break
		}
		v.after = h
		v.beside.end(h)
		v.in = h.left(now)
	}
	v.beside.start(r)
	blocked := func() bool { return !s.room(func(h *request) bool { return h.order > r.starvedAt }).holds(r) }
	if v.blocked = blocked(); v.blocked {
		r.patience = time.Time{}
		return v
	}
	switch {
	case r.patience.IsZero():
		r.patience = now.Add(max(v.in, unknownRun<<min(r.turns, 16)))
	case !now.Before(r.patience):
		r.starvedAt, r.patience = s.grants, time.Time{}
		r.turns++
		v.blocked = blocked()
	}
	return v
}

// admits reports whether r, which fits what is free, may start before the reserved request does.
func (v *reservation) admits(r *request) bool {
	if v.beside.holds(r) {
		return true
	}
	if !v.blocked {
		return false
	}
	if r.cost == 0 {
		return !slices.ContainsFunc(r.locks, func(l string) bool { return slices.Contains(v.of.locks, l) })
	}
	return r.cost <= v.in
}

// hold is what a request says that the reservation keeps back.
func (v *reservation) hold() Hold {
	why := fmt.Sprintf("kept for %s, which waited longer", v.of.job.g.nodes[v.of.node].ID)
	if v.after != nil {
		why += fmt.Sprintf(" and starts after %s", v.after.job.g.nodes[v.after.node].ID)
	}
	return Hold{HoldSlots, why}
}

// reconsiderLater looks at the queue again in a while, though nothing ends or is asked for until then.
// Under the lock.
func (s *Scheduler) reconsiderLater() {
	if s.looking {
		return
	}
	s.looking = true
	c, _ := s.cfg.Clock.Timer(reconsider)
	go func() {
		<-c
		s.mu.Lock()
		defer s.mu.Unlock()
		s.looking = false
		s.dispatch()
	}()
}
