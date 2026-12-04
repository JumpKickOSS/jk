package pack

import (
	"sort"
	"sync"
	"time"
)

// DefaultIdleHosts is how many idle out-of-process hosts of one pack a daemon keeps across its
// workspaces when nothing else is said: the workspace built last and the one before it, so going
// back and forth between two keeps both warm. A host is one process per workspace (the workspace
// root is part of pack/describe), so without a bound every workspace a daemon ever built kept a
// JVM until its idle-out (ticket JK-4FR0Y: 51 idle hosts, 7.4 GiB, after 49 builds of 46 examples).
const DefaultIdleHosts = 2

// HostSet is every out-of-process host of the managers that share it (one per workspace, of one
// daemon), so that the idle ones of a pack stay within a bound: past it, the least recently used
// idle host is shut down (its workspace's next use starts it again). Busy hosts never count
// against the bound and are never stopped by it.
type HostSet struct {
	maxIdle int

	mu    sync.Mutex
	hosts map[*Host]struct{}

	retireMu sync.Mutex // one retirement pass at a time, whichever manager's reap loop runs it
}

// NewHostSet returns an empty set keeping at most maxIdle idle hosts of each pack; 0 or less
// keeps every one (each until its own idle bound).
func NewHostSet(maxIdle int) *HostSet {
	return &HostSet{maxIdle: maxIdle, hosts: map[*Host]struct{}{}}
}

// MaxIdle is the bound on idle hosts per pack (0: none).
func (s *HostSet) MaxIdle() int { return max(0, s.maxIdle) }

func (s *HostSet) add(h *Host) {
	s.mu.Lock()
	s.hosts[h] = struct{}{}
	s.mu.Unlock()
}

func (s *HostSet) remove(h *Host) {
	s.mu.Lock()
	delete(s.hosts, h)
	s.mu.Unlock()
}

// Running counts the out-of-process hosts of the set that run, busy or idle.
func (s *HostSet) Running() (idle, busy int) {
	for _, h := range s.all() {
		st := h.Status()
		switch {
		case !st.Running:
		case st.Inflight > 0:
			busy++
		default:
			idle++
		}
	}
	return idle, busy
}

func (s *HostSet) all() []*Host {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Host, 0, len(s.hosts))
	for h := range s.hosts {
		out = append(out, h)
	}
	return out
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
		h    *Host
		used time.Time
	}
	byPack := map[string][]idleHost{}
	for _, h := range s.all() {
		h.mu.Lock()
		if h.ep != nil && h.ep.alive() && h.inflight == 0 && h.starting == nil {
			byPack[h.name] = append(byPack[h.name], idleHost{h, h.lastUsed})
		}
		h.mu.Unlock()
	}
	n := 0
	for pack, idle := range byPack {
		if len(idle) <= s.maxIdle {
			continue
		}
		sort.Slice(idle, func(i, j int) bool { return idle[i].used.After(idle[j].used) })
		for _, x := range idle[s.maxIdle:] {
			if x.h.stopIdle(now, 0, "%s of %s: %d idle hosts of pack %s, %d kept: shutting the least recently used down",
				x.h.label(), x.h.m.cfg.WorkspaceRoot, len(idle), pack, s.maxIdle) {
				n++
			}
		}
	}
	return n
}
