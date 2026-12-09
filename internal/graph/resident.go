package graph

import (
	"cmp"
	"sync"
	"time"
)

// Mapped pages under a budget. A mapped snapshot, delta or frozen linker is page cache, not heap,
// but every page a read touches stays in this process's resident set until it is let go
// (dropResident). Whole passes let their pages go as they read; scattered reads (an overlay's
// look at the base's edges of thousands of changed files, a frozen linker's string lookups while
// facts are put, a query's scan) do not, and on jk's Java tree they held 70–170 MiB of a
// 170 MiB snapshot and a 160 MiB frozen linker at once, on top of the heap.
//
// A trimmer holds the file-backed resident set of the process (RssFile, Linux) within
// MappedBudget of what it is with every graph mapping let go: past it, every live mapping's pages
// go; a read faults back in what it reads next, from the page cache. It checks every
// trimFast while graph work runs (Nudge, or the resident set growing), backs off to trimSlow
// when nothing grows, and stops when nothing is mapped. Where the resident set of file pages is
// not readable (not Linux) it does nothing and the passes' own drops remain.

// MappedBudget is the bytes of mapped graph files the process may hold resident beyond its
// other file pages (the binary's): 0 or less lets every read's pages go at the next check.
var MappedBudget int64 = 24 << 20

const (
	trimFast = 10 * time.Millisecond
	trimSlow = time.Second
	// trimHot is how long after a Nudge the trimmer checks at trimFast whatever it sees.
	trimHot = 2 * time.Second
)

var maps struct {
	mu      sync.Mutex
	live    map[*byte][]byte // every live mapping by its first byte
	running bool
	nudge   chan struct{}
	trims   int // how many times the budget was exceeded and the pages let go
}

// track registers data, a live mapping, with the trimmer and returns release wrapped so the
// mapping leaves the registry before it is unmapped: under the registry's lock, so the trimmer
// never advises a range that was unmapped (and possibly reused) meanwhile.
func track(data []byte, release func()) func() {
	if len(data) == 0 || release == nil {
		return release
	}
	k := &data[0]
	maps.mu.Lock()
	if maps.live == nil {
		maps.live = map[*byte][]byte{}
		maps.nudge = make(chan struct{}, 1)
	}
	maps.live[k] = data
	if !maps.running && residentReadable() {
		maps.running = true
		go trimmer()
	}
	maps.mu.Unlock()
	return func() {
		maps.mu.Lock()
		delete(maps.live, k)
		release()
		maps.mu.Unlock()
	}
}

// Nudge tells the trimmer graph work is starting (a refresh, a write, a question): it checks at
// its fast rate for the next moments, so a read's pages are let go as it goes rather than at the
// next slow check.
func Nudge() {
	maps.mu.Lock()
	ch := maps.nudge
	maps.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// TrimResident lets the pages of every live mapping go now when they are over MappedBudget, and
// reports whether it did.
func TrimResident() bool {
	maps.mu.Lock()
	defer maps.mu.Unlock()
	return trimLocked()
}

// budgetPacer holds a pass's reads of mapped files within MappedBudget as it reads, by what is
// resident rather than by what it counts or writes: a merge that reads every segment's strings
// while it writes four bytes a string, say, faults in far more pages than its output suggests,
// and faster than the trimmer's period (a sequential read faults ~200 MiB a millisecond). Every
// budgetPaceEvery items it looks at the clock, and every budgetPacePeriod it lets every mapping's
// pages go if they are over the budget (TrimResident), so it overshoots by what the pass faults
// in one period. It bounds a pass that reads its mappings in order; a pass that reads them
// scattered faults every page back in after a drop, so it must read in order to be bounded. Where
// the resident set is not readable it calls drop every budgetDropEvery items.
type budgetPacer struct {
	drop     func()
	readable bool
	n, items int
	last     time.Time
	// every, when set, calls drop every this many items whatever the resident set says (tests:
	// a count that does not depend on the machine).
	every int
	// total is the items counted at the checks.
	total int
}

const (
	budgetPaceEvery  = 64
	budgetPacePeriod = 200 * time.Microsecond
	budgetDropEvery  = 1 << 17
)

// newBudgetPacer paces a pass whose mappings drop lets go; nil (nothing mapped) paces nothing.
func newBudgetPacer(drop func()) *budgetPacer {
	if drop == nil {
		return nil
	}
	return &budgetPacer{drop: drop, readable: residentReadable()}
}

// read counts n items read from the pass's mappings (inlined: a merge calls it per item).
func (p *budgetPacer) read(n int) {
	if p != nil {
		if p.n += n; p.n >= budgetPaceEvery {
			p.check()
		}
	}
}

func (p *budgetPacer) check() {
	p.total += p.n
	if !p.readable || p.every > 0 {
		if p.items += p.n; p.items >= cmp.Or(p.every, budgetDropEvery) {
			p.items = 0
			p.drop()
		}
		p.n = 0
		return
	}
	p.n = 0
	if now := time.Now(); now.Sub(p.last) >= budgetPacePeriod {
		p.last = now
		TrimResident()
	}
}

// mappedBase is the file-backed resident bytes with every mapping's pages let go: the least of
// the last few readings right after a drop, so a reading a concurrent read had already faulted
// pages back into does not raise it for good, while the binary's own pages growing does.
var (
	mappedBase  int64 = -1
	afterDrops  [4]int64
	afterDropsN int
)

func trimLocked() bool {
	r, ok := fileResident()
	if !ok || len(maps.live) == 0 {
		return false
	}
	if mappedBase >= 0 && r-mappedBase <= MappedBudget {
		return false
	}
	for _, d := range maps.live {
		dropResident(d)
	}
	if after, ok := fileResident(); ok {
		afterDrops[afterDropsN%len(afterDrops)] = after
		afterDropsN++
		mappedBase = after
		for _, v := range afterDrops[:min(afterDropsN, len(afterDrops))] {
			mappedBase = min(mappedBase, v)
		}
	}
	maps.trims++
	return true
}

func trimmer() {
	period := trimFast
	hotUntil := time.Now().Add(trimHot)
	last := int64(-1)
	t := time.NewTimer(period)
	defer t.Stop()
	for {
		select {
		case <-t.C:
		case <-maps.nudge:
			hotUntil = time.Now().Add(trimHot)
		}
		maps.mu.Lock()
		if len(maps.live) == 0 {
			maps.running = false
			maps.mu.Unlock()
			return
		}
		trimLocked()
		r, _ := fileResident()
		maps.mu.Unlock()
		switch now := time.Now(); {
		case now.Before(hotUntil), last >= 0 && r > last+(1<<20):
			period = trimFast
		default:
			period = min(2*period, trimSlow)
		}
		last = r
		if !t.Stop() {
			select {
			case <-t.C:
			default:
			}
		}
		t.Reset(period)
	}
}

// trimCount is how many times the trimmer let pages go (tests).
func trimCount() int {
	maps.mu.Lock()
	defer maps.mu.Unlock()
	return maps.trims
}
