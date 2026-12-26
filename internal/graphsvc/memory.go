package graphsvc

import (
	"slices"
	"time"
	"unsafe"

	"jumpkick.build/jk/internal/graph"
)

// Graphs across workspaces under a memory budget
//
// Every loaded workspace keeps a tally of what its graph holds (measure): the heap it owns (the
// file table, the linker, the graph's arrays outside its mapped files, the overlay and the indexes
// questions memoized) and the resident pages of the files it maps (snapshot, delta, the frozen
// linker's tables), from graph.Footprint and the table's own lengths. The loaded workspaces stay
// in memory while their tallies fit Config.MemoryBudget together; when loading or growing one
// would pass it, the least recently used others are unloaded first (makeRoom): never the one
// being asked about or refreshed, nor one whose state is not on disk yet, whose exact pass runs,
// that a request is using or whose lock a refresh holds. One that alone passes the budget still
// loads, and the log says so. Config.MaxLoaded can also cap their count, or unload each graph as
// soon as its request is answered (PerRequest). A graph unused for Config.IdleUnload (the TTL) is
// unloaded whatever the budget: a question, and a refresh or exact pass that updated the graph,
// are uses.

// PerRequest is Config.MaxLoaded's value for no graph staying loaded between requests: a graph
// is loaded for a request and unloaded when it is answered, once its state is on disk and no
// exact pass of it runs (else when they end).
const PerRequest = -1

// DefaultMemoryShare is the share of the daemon's soft memory limit its graphs may hold together
// unless configured (the daemon's front sets Config.MemoryBudget from it).
const DefaultMemoryShare = 0.5

// Tally is what one loaded workspace's graph holds in memory.
type Tally struct {
	// Heap is the Go heap it owns; Mapped the resident pages of its mapped files (not counted by
	// the runtime's soft limit; read on Linux only).
	Heap, Mapped int64
}

// Bytes is the whole tally.
func (t Tally) Bytes() int64 { return t.Heap + t.Mapped }

// footKey is what a measured tally was measured of: the same key, the same heap (the mapped
// pages are read again after footFresh).
type footKey struct {
	g, l  uintptr // the graph and linker, by address (a key must not keep them alive)
	gen   uint64
	files int
	memo  int
}

// footFresh is how long a measured tally's mapped pages stand before they are read again.
const footFresh = time.Second

// measure brings the workspace's tally up to date and returns it. Caller holds st.mu.
func (st *wsState) measure() Tally {
	if !st.loaded || st.graph == nil && st.linker == nil {
		st.heldHeap.Store(0)
		st.heldMapped.Store(0)
		st.foot = footprint{}
		return Tally{}
	}
	if h := st.svc.tallyHook.Load(); h != nil {
		t := (*h)(st)
		st.heldHeap.Store(t.Heap)
		st.heldMapped.Store(t.Mapped)
		return t
	}
	key := footKey{g: uintptr(unsafe.Pointer(st.graph)), l: uintptr(unsafe.Pointer(st.linker)), gen: st.gen, files: len(st.files),
		memo: st.graph.MemoCount()}
	now := time.Now()
	if key == st.foot.key && st.foot.f != nil {
		if now.Sub(st.foot.at) >= footFresh {
			st.foot.mapped, st.foot.at = st.foot.f.Remeasure(), now
		}
	} else {
		f := &graph.Footprint{}
		f.AddGraph(st.graph)
		f.AddLinker(st.linker)
		f.Done()
		st.foot = footprint{key: key, f: f, heap: f.Heap + st.tableBytes(), mapped: f.Mapped, at: now}
	}
	st.heldHeap.Store(st.foot.heap)
	st.heldMapped.Store(st.foot.mapped)
	return Tally{Heap: st.foot.heap, Mapped: st.foot.mapped}
}

// footprint is a workspace's last measured tally.
type footprint struct {
	key          footKey
	f            *graph.Footprint
	heap, mapped int64
	at           time.Time
}

// held is the workspace's last measured tally, without its lock.
func (st *wsState) held() Tally {
	return Tally{Heap: st.heldHeap.Load(), Mapped: st.heldMapped.Load()}
}

// tableBytes is the heap the workspace's own tables hold: tracked files and their fragments, the
// linker units' blobs, members, reports, and what the last walk found. Caller holds st.mu.
func (st *wsState) tableBytes() int64 {
	const ptr, str = 8, int64(unsafe.Sizeof(""))
	var n int64
	n += mapBytes(len(st.files), str+ptr)
	for p, r := range st.files {
		n += int64(len(p)) + int64(unsafe.Sizeof(*r)) + int64(len(r.Digest))
		for _, refs := range [][]fragRef{r.Syn, r.Exact} {
			n += int64(cap(refs)) * int64(unsafe.Sizeof(fragRef{}))
			for _, f := range refs {
				n += int64(len(f.Unit) + len(f.Key) + len(f.Digest) + len(f.Blob) + len(f.Basis))
				for _, p := range f.RawMore {
					n += int64(unsafe.Sizeof(p)) + int64(len(p))
				}
			}
		}
	}
	n += mapBytes(len(st.units), 2*str)
	for u, b := range st.units {
		n += int64(len(u) + len(b))
	}
	for _, m := range st.members {
		n += int64(unsafe.Sizeof(*m)) + int64(len(m.Dir)+len(m.FirstDiag)+len(m.Err)) + mapBytes(len(m.Env), 2*str)
	}
	for k, r := range st.reports {
		n += int64(len(k)) + int64(unsafe.Sizeof(*r)) + mapBytes(len(r.Lines), 2*str)
		for p, d := range r.Lines {
			n += int64(len(p) + len(d))
		}
	}
	n += mapBytes(len(st.sniffed), str+int64(unsafe.Sizeof(sniffed{})))
	n += mapBytes(len(st.tried), str+int64(unsafe.Sizeof(time.Time{})))
	n += mapBytes(len(st.covered), 2*str)
	n += mapBytes(len(st.leftDirs), str+int64(unsafe.Sizeof(time.Time{})))
	n += mapBytes(len(st.noBuildFiles), str+1)
	n += int64(cap(st.unread)) * int64(unsafe.Sizeof(graph.UnreadFile{}))
	for _, u := range st.unread {
		n += int64(len(u.Path) + len(u.Reason))
	}
	return n
}

// mapBytes is a map of n entries of kv bytes each (graph.Footprint's rule: a control byte a slot,
// tables two thirds full on average).
func mapBytes(n int, kv int64) int64 {
	if n == 0 {
		return 0
	}
	return int64(n) * (kv + 1) * 3 / 2
}

// isLoaded reports whether the workspace's graph is in memory. Caller holds st.mu.
func (st *wsState) isLoaded() bool { return st.loaded && (st.graph != nil || st.linker != nil) }

// states is every workspace the service knows.
func (s *Service) states() []*wsState {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*wsState, 0, len(s.ws))
	for _, st := range s.ws {
		out = append(out, st)
	}
	return out
}

// makeRoom unloads the least recently used other workspaces (not keep) until keep's graph, at
// its tally (or, unloaded, at what it held when it was last unloaded), fits the memory budget
// beside the rest, and fewer than Config.MaxLoaded others are loaded. A workspace that is busy
// (its lock held), working (an exact pass), in use by a request or not on disk is never unloaded.
// When keep alone does not fit after that, it says so once until it fits again.
func (s *Service) makeRoom(keep *wsState) {
	budget, limit := s.cfg.MemoryBudget, s.cfg.MaxLoaded
	if budget <= 0 && limit <= 0 {
		return
	}
	type cand struct {
		st   *wsState
		used time.Time
		size int64
	}
	var loaded []cand
	var total int64
	for _, st := range s.states() {
		if st == keep {
			continue
		}
		if !st.mu.TryLock() {
			// A refresh holds it: counted at its last tally, and not unloaded.
			total += st.held().Bytes()
			continue
		}
		if st.isLoaded() {
			size := st.measure().Bytes()
			total += size
			loaded = append(loaded, cand{st, st.touched, size})
		}
		st.mu.Unlock()
	}
	need := keep.held().Bytes()
	if keep.mu.TryLock() {
		if keep.isLoaded() {
			need = keep.measure().Bytes()
		}
		keep.mu.Unlock()
	}
	if need == 0 {
		need = keep.lastTally.Load()
	}
	over := func() bool {
		return budget > 0 && total+need > budget || limit > 0 && len(loaded) >= limit
	}
	if !over() {
		return
	}
	slices.SortFunc(loaded, func(a, b cand) int { return a.used.Compare(b.used) })
	freed := false
	for i := 0; i < len(loaded) && over(); {
		c := loaded[i]
		if !c.st.mu.TryLock() {
			i++
			continue
		}
		if c.st.isLoaded() && !c.st.working && c.st.inUse == 0 && c.st.onDisk() {
			c.st.unload("room")
			freed = true
			total -= c.size
			loaded = slices.Delete(loaded, i, i+1)
		} else {
			i++
		}
		c.st.mu.Unlock()
	}
	if freed {
		s.freeMemory(true)
	}
	if budget > 0 && total+need > budget {
		if !keep.overSaid.Swap(true) {
			s.log.Info("graph: over the memory budget", "root", keep.root, "mib", need>>20, "othersMiB", total>>20, "budgetMiB", budget>>20)
		}
	} else {
		keep.overSaid.Store(false)
	}
}

// use counts a request on st until the returned func is called; then, under PerRequest, the graph
// is unloaded if nothing else holds it. ok is false when st was deleted (expel): the caller
// resolves its workspace again.
func (s *Service) use(st *wsState) (release func(), ok bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.gone {
		return nil, false
	}
	st.inUse++
	return func() {
		st.mu.Lock()
		st.inUse--
		s.releaseIfDone(st)
		st.mu.Unlock()
	}, true
}

// releaseIfDone unloads st under PerRequest when no request uses it, no exact pass runs and its
// state is on disk; it is called again when each of those ends. Caller holds st.mu.
func (s *Service) releaseIfDone(st *wsState) {
	if s.cfg.MaxLoaded != PerRequest || st.inUse > 0 || st.working || !st.isLoaded() || !st.onDisk() {
		return
	}
	st.unload("answered")
	s.freeMemory(false)
}

// touch marks a use of the workspace (a question, or a refresh or exact pass that updated its
// graph): its TTL starts again, and it is the most recently used. Caller holds st.mu.
func (st *wsState) touch() {
	st.touched = time.Now()
	st.usedAt.Store(st.touched.UnixNano())
}

// GraphMemory is one loaded workspace's share of the graphs' memory.
type GraphMemory struct {
	Root string
	Tally
	// Used is the last use (the TTL counts from it); Loads how many times this process loaded the
	// graph from disk.
	Used  time.Time
	Loads int
	// Working: an exact pass runs; Waiting: a heavy refresh or pass waits for the budget.
	Working, Waiting bool
}

// Memory is the graphs' memory: the budget and its settings, and every loaded workspace's tally.
type Memory struct {
	// Budget is Config.MemoryBudget (0: none), Held what the loaded graphs hold together.
	Budget, Held int64
	// MaxLoaded is Config.MaxLoaded; TTL how long an unused graph stays loaded (0: forever).
	MaxLoaded int
	TTL       time.Duration
	Graphs    []GraphMemory
}

// Memory reports the graphs' memory. It never blocks on a workspace a refresh holds: that one is
// reported at its last tally.
func (s *Service) Memory() Memory {
	m := Memory{Budget: max(s.cfg.MemoryBudget, 0), MaxLoaded: s.cfg.MaxLoaded, TTL: max(s.idleUnload(), 0)}
	for _, st := range s.states() {
		g := GraphMemory{Root: st.root, Waiting: s.heavy.waiting(st)}
		if st.mu.TryLock() {
			if !st.isLoaded() {
				st.mu.Unlock()
				continue
			}
			g.Tally, g.Used, g.Loads, g.Working = st.measure(), st.touched, st.loads, st.working
			st.mu.Unlock()
		} else {
			g.Tally, g.Loads = st.held(), int(st.loadCount.Load())
			if g.Bytes() == 0 && !g.Waiting {
				continue
			}
			if at := st.usedAt.Load(); at != 0 {
				g.Used = time.Unix(0, at)
			}
		}
		m.Held += g.Bytes()
		m.Graphs = append(m.Graphs, g)
	}
	slices.SortFunc(m.Graphs, func(a, b GraphMemory) int { return b.Used.Compare(a.Used) })
	return m
}
