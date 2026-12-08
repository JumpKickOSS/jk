package pack

import (
	"context"
	"sort"
	"sync"
	"time"

	"jumpkick.build/jk/internal/journal"
)

// DefaultIdleHosts is how many idle out-of-process hosts of one pack a daemon keeps when nothing
// else is said. One host serves every workspace of its identity, so a pack has more than one only
// when its workspaces need other toolchain homes or launches; the bound keeps the last two of
// those warm and shuts the rest down (ticket JK-4FR0Y, from when each workspace had its own: 51
// idle hosts, 7.4 GiB, after 49 builds of 46 examples).
const DefaultIdleHosts = 2

// HostSet is the out-of-process pack hosts of one daemon, one process per identity (the pack, its
// directory, the toolchain home it runs on, its launch: hostIdentity), which every workspace's
// manager that shares the set reaches through its own handle (Host). It keeps the idle ones of a
// pack within a bound: past it, the least recently used idle host is shut down (its next use
// starts it again); busy hosts never count against the bound and are never stopped by it. It also
// holds what jkd learns of its processes' memory (a host's, a shared worker process's): the
// process is the daemon's, whichever workspace's job launches it.
type HostSet struct {
	maxIdle int

	mu    sync.Mutex
	procs map[string]*hostProc

	// memory remembers the processes' figures across daemons (nil: nothing across them); raised
	// holds the ceilings retries raised in this daemon until the book has them.
	memory MemoryBook
	raised raised

	retireMu sync.Mutex // one retirement pass at a time, whichever manager's reap loop runs it
	reapMu   sync.Mutex
	reaped   time.Time // the last idle pass, so many managers' reap loops make one pass a tick
}

// NewHostSet returns an empty set keeping at most maxIdle idle hosts of each pack; 0 or less
// keeps every one (each until its own idle bound).
func NewHostSet(maxIdle int) *HostSet {
	return &HostSet{maxIdle: maxIdle, procs: map[string]*hostProc{}}
}

// SetMemory gives the set the book its processes' memory figures are remembered in (the daemon's:
// journal.Journal's process memory).
func (s *HostSet) SetMemory(b MemoryBook) { s.memory = b }

// MaxIdle is the bound on idle hosts per pack (0: none).
func (s *HostSet) MaxIdle() int { return max(0, s.maxIdle) }

// procFor is the process of identity key, made by mk when the set has none.
func (s *HostSet) procFor(key string, mk func() *hostProc) *hostProc {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.procs[key]; ok {
		return p
	}
	p := mk()
	s.procs[key] = p
	return p
}

// Running counts the out-of-process hosts of the set that run, busy or idle.
func (s *HostSet) Running() (idle, busy int) {
	for _, p := range s.all() {
		p.mu.Lock()
		switch {
		case p.ep == nil || !p.ep.alive():
		case p.inflight > 0:
			busy++
		default:
			idle++
		}
		p.mu.Unlock()
	}
	return idle, busy
}

// Starts is how many times the set's hosts started, all identities together.
func (s *HostSet) Starts() int {
	n := 0
	for _, p := range s.all() {
		p.mu.Lock()
		n += p.starts
		p.mu.Unlock()
	}
	return n
}

func (s *HostSet) all() []*hostProc {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*hostProc, 0, len(s.procs))
	for _, p := range s.procs {
		out = append(out, p)
	}
	return out
}

// detach forgets m as a user of every process (its manager shut down): one that serves other
// workspaces goes on serving them; one m alone used is dropped and stopped, as a manager's own host
// was when each workspace had one.
func (s *HostSet) detach(ctx context.Context, m *Manager) {
	var wg sync.WaitGroup
	for _, p := range s.all() {
		if !p.detach(m) {
			continue
		}
		s.mu.Lock()
		if s.procs[p.key] == p {
			delete(s.procs, p.key)
		}
		s.mu.Unlock()
		wg.Add(1)
		go func() { defer wg.Done(); p.stop(ctx) }()
	}
	wg.Wait()
}

// Shutdown stops every host of the set (pack/shutdown, then a stop): the daemon's drain, after
// its managers refused new work.
func (s *HostSet) Shutdown(ctx context.Context) {
	var wg sync.WaitGroup
	for _, p := range s.all() {
		wg.Add(1)
		go func() { defer wg.Done(); p.stop(ctx) }()
	}
	wg.Wait()
}

// reap stops the hosts idle past their bound, then the idle ones past the set's bound per pack;
// once per every, whichever manager's reap loop calls it.
func (s *HostSet) reap(now time.Time, every time.Duration) {
	s.reapMu.Lock()
	if !s.reaped.IsZero() && now.Sub(s.reaped) < every/2 {
		s.reapMu.Unlock()
		return
	}
	s.reaped = now
	s.reapMu.Unlock()
	for _, p := range s.all() {
		p.reapIdle(now)
	}
	s.retireIdle(now)
}

// retireIdle shuts down, per pack, the idle hosts past the bound, least recently used first; it
// says how many it stopped.
func (s *HostSet) retireIdle(now time.Time) int {
	if s == nil || s.maxIdle <= 0 {
		return 0
	}
	s.retireMu.Lock()
	defer s.retireMu.Unlock()
	type idleHost struct {
		p    *hostProc
		used time.Time
	}
	byPack := map[string][]idleHost{}
	for _, p := range s.all() {
		p.mu.Lock()
		if p.ep != nil && p.ep.alive() && p.inflight == 0 && p.starting == nil {
			byPack[p.name] = append(byPack[p.name], idleHost{p, p.lastUsed})
		}
		p.mu.Unlock()
	}
	n := 0
	for pack, idle := range byPack {
		if len(idle) <= s.maxIdle {
			continue
		}
		sort.Slice(idle, func(i, j int) bool { return idle[i].used.After(idle[j].used) })
		for _, x := range idle[s.maxIdle:] {
			if x.p.stopIdle(now, 0, "%s %s: %d idle hosts of pack %s, %d kept: shutting the least recently used down",
				x.p.label(), x.p.identityLine(), len(idle), pack, s.maxIdle) {
				n++
			}
		}
	}
	return n
}

// recall is the book's samples for a process's key; none without a book.
func (s *HostSet) recall(key string) []journal.MemorySample {
	if s.memory == nil {
		return nil
	}
	return s.memory.Recall(key)
}

// remember records s under a process's key, when there is a book.
func (s *HostSet) remember(key string, sample journal.MemorySample) {
	if s.memory != nil {
		s.memory.Remember(key, sample)
	}
}
