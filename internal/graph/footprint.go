package graph

import (
	"unsafe"
)

// Footprint tallies what graphs and linkers hold in memory: Heap, the bytes of the Go heap they own
// (arrays, maps and strings, from their lengths and capacities and a fixed cost per map entry), and
// Mapped, the resident pages of the files they map (a snapshot, a delta, a frozen linker's tables:
// page cache that the Go runtime's soft limit does not count, and that the trimmer holds within
// MappedBudget). An array that lies inside a mapped file is counted by the file's resident pages,
// not as heap. Each graph, overlay, linker and mapping is counted once however many of the added
// values share it (a graph's linker holds the same base and overlay). Mapped is read on Linux
// (/proc/self/pagemap); elsewhere it is 0.
//
// It is an estimate: what it does not see (an allocation's rounding up to its size class, a map's
// slack beyond the average) is what TestFootprintMatchesTheHeap measures it against.
type Footprint struct {
	Heap, Mapped int64
	seen         map[unsafe.Pointer]bool
	maps         [][]byte // the mappings counted, for Remeasure
}

// Done lets go of what the tally saw (it would keep the values counted alive); Remeasure still
// reads the mappings.
func (f *Footprint) Done() { f.seen = nil }

// Remeasure reads again the resident pages of the mappings counted, sets Mapped and returns it.
// The values added must still be alive (they keep their mappings).
func (f *Footprint) Remeasure() int64 {
	f.Mapped = 0
	for _, m := range f.maps {
		f.Mapped += residentBytes(m)
	}
	return f.Mapped
}

// MemoCount is how many values are memoized on g's contents (0 for nil): a tally of g is current
// while it and the graph stay the same.
func (g *Graph) MemoCount() int {
	if g == nil || g.memo == nil {
		return 0
	}
	g.memo.mu.Lock()
	defer g.memo.mu.Unlock()
	return len(g.memo.m)
}

// HeapSizer is a value that says how many heap bytes it holds: a graph's memoized values (the
// query package's indexes) implement it to be counted.
type HeapSizer interface{ HeapBytes() int64 }

// mapEntry is the cost of one map entry beyond its key and value: Go's swiss tables hold a control
// byte a slot, are at most 7/8 full and double when they grow, so a table is on average about two
// thirds full.
func mapCost(n int, kv uintptr) int64 {
	if n == 0 {
		return 0
	}
	return int64(n) * (int64(kv) + 1) * 3 / 2
}

const (
	strHeader   = int64(unsafe.Sizeof(""))
	sliceHeader = int64(unsafe.Sizeof([]byte(nil)))
)

func (f *Footprint) first(p unsafe.Pointer) bool {
	if p == nil {
		return false
	}
	if f.seen == nil {
		f.seen = map[unsafe.Pointer]bool{}
	}
	if f.seen[p] {
		return false
	}
	f.seen[p] = true
	return true
}

// array counts an array of n bytes at p: heap, unless it lies in a live mapping, whose resident
// pages are counted (once) instead.
func (f *Footprint) array(p unsafe.Pointer, n int64) {
	if p == nil || n <= 0 {
		return
	}
	if m := mappingOf(p); m != nil {
		if f.first(unsafe.Pointer(&m[0])) {
			f.Mapped += residentBytes(m)
			f.maps = append(f.maps, m)
		}
		return
	}
	if f.first(p) {
		f.Heap += n
	}
}

func sliceOf[T any](f *Footprint, s []T) {
	if cap(s) == 0 {
		return
	}
	var z T
	f.array(unsafe.Pointer(unsafe.SliceData(s[:1])), int64(cap(s))*int64(unsafe.Sizeof(z)))
}

func (f *Footprint) str(s string) {
	if len(s) > 0 {
		f.array(unsafe.Pointer(unsafe.StringData(s)), int64(len(s)))
	}
}

// mappingOf is the live mapping holding p, nil when none does.
func mappingOf(p unsafe.Pointer) []byte {
	maps.mu.Lock()
	defer maps.mu.Unlock()
	a := uintptr(p)
	for _, d := range maps.live {
		if s := uintptr(unsafe.Pointer(&d[0])); a >= s && a < s+uintptr(len(d)) {
			return d
		}
	}
	return nil
}

// AddGraph counts g: its arrays (a mapped snapshot's by their resident pages), its overlay, its
// unread list and its memoized indexes.
func (f *Footprint) AddGraph(g *Graph) {
	if g == nil || !f.first(unsafe.Pointer(g)) {
		return
	}
	f.Heap += int64(unsafe.Sizeof(*g))
	f.graphArrays(g)
	for _, u := range g.unread {
		f.Heap += int64(unsafe.Sizeof(u)) + int64(len(u.Path)+len(u.Reason)) + int64(cap(u.Schemes))*strHeader
	}
	if g.noBuild != nil && f.first(unsafe.Pointer(&g.noBuild)) {
		f.Heap += mapCost(len(g.noBuild), unsafe.Sizeof("")+1)
		for p := range g.noBuild {
			f.Heap += int64(len(p))
		}
	}
	if m := g.memo; m != nil && f.first(unsafe.Pointer(m)) {
		m.mu.Lock()
		f.Heap += mapCost(len(m.m), unsafe.Sizeof("")+8)
		for _, e := range m.m {
			select {
			case <-e.done: // computed: e.v and e.ok are set
				if s, ok := e.v.(HeapSizer); ok && e.ok {
					f.Heap += s.HeapBytes()
				}
			default: // still computing: counted once it is done
			}
		}
		m.mu.Unlock()
	}
	f.overlay(g.ov)
}

func (f *Footprint) overlay(o *overlay) {
	if o == nil || !f.first(unsafe.Pointer(o)) {
		return
	}
	f.Heap += int64(unsafe.Sizeof(*o))
	f.AddGraph(o.base)
	f.AddGraph(o.seg)
	sliceOf(f, o.hidden)
	sliceOf(f, o.shadow)
	sliceOf(f, o.shadowFolds)
	sliceOf(f, o.live)
	sliceOf(f, o.liveByName)
	if x := o.x.Load(); x != nil {
		sliceOf(f, x.baseOf)
		f.Heap += mapCost(len(x.segOf), 8) + mapCost(len(x.hidden), 4+8)
	}
}

func (f *Footprint) graphArrays(g *Graph) {
	if g.mapped == nil {
		sliceOf(f, g.backing) // bytes read into the heap
	} else {
		f.array(unsafe.Pointer(unsafe.SliceData(g.backing)), int64(len(g.backing)))
	}
	sliceOf(f, g.blob)
	sliceOf(f, g.offs)
	sliceOf(f, g.nodes)
	sliceOf(f, g.edges)
	sliceOf(f, g.outOff)
	sliceOf(f, g.inOff)
	sliceOf(f, g.inIdx)
	sliceOf(f, g.fileOff)
	sliceOf(f, g.fileIdx)
	sliceOf(f, g.byName)
	sliceOf(f, g.stale)
	sliceOf(f, g.sumNode)
	sliceOf(f, g.sumOff)
	sliceOf(f, g.sumEnt)
	sliceOf(f, g.sumOffs)
	sliceOf(f, g.sumBlob)
}

// AddLinker counts l: its string table, units, file states, symbol tables and indexes (a frozen
// linker's mapped tables by their resident pages), the facts it keeps in the heap, its base and
// its cached overlay.
func (f *Footprint) AddLinker(l *Linker) {
	if l == nil || !f.first(unsafe.Pointer(l)) {
		return
	}
	f.Heap += int64(unsafe.Sizeof(*l))
	if t := l.strs; t != nil {
		f.Heap += t.held
		sliceOf(f, t.strs)
		sliceOf(f, t.slots)
		if z := t.fz; z != nil {
			sliceOf(f, z.offs)
			sliceOf(f, z.bytes)
			sliceOf(f, z.slots)
		}
	}
	f.Heap += mapCost(len(l.units), unsafe.Sizeof(unitKey{})+8)
	for k, u := range l.units {
		f.Heap += int64(len(k.unit)) + int64(unsafe.Sizeof(*u)) + int64(cap(u.files))*4
	}
	f.Heap += mapCost(len(l.byFile), 4+uintptr(sliceHeader))
	for _, es := range l.byFile {
		f.Heap += int64(cap(es)) * int64(unsafe.Sizeof(unitEntry{}))
		for _, e := range es {
			f.Heap += int64(len(e.digest) + len(e.order) + len(e.gaps))
		}
	}
	f.Heap += mapCost(len(l.files), 4+8)
	for _, s := range l.files {
		f.Heap += int64(unsafe.Sizeof(*s)) + int64(cap(s.stale))*strHeader
		for _, x := range s.stale {
			f.Heap += int64(len(x))
		}
	}
	denseOf(f, &l.declCount)
	denseOf(f, &l.declKind)
	denseOf(f, &l.declFirst)
	denseOf(f, &l.toRefs)
	denseOf(f, &l.anchorCount)
	f.Heap += mapCost(len(l.declMore), 4+uintptr(sliceHeader))
	for _, v := range l.declMore {
		f.Heap += int64(cap(v)) * 4
	}
	f.Heap += mapCost(len(l.anchorLabels), 4+8)
	for _, s := range l.anchorLabels {
		f.Heap += 48 + mapCost(len(s), 8)
	}
	for _, x := range []*idIndex{&l.byName, &l.byQual, &l.children, &l.supers, &l.byKind, &l.dependents} {
		f.index(x)
	}
	f.Heap += mapCost(len(l.dirty), 4) + mapCost(len(l.changed), 8) + mapCost(len(l.pending), unsafe.Sizeof(pendKey{})+4) +
		mapCost(len(l.kindCheck), 4) + mapCost(len(l.changedAt), 4+8) + mapCost(len(l.orphans), 4+8)
	f.Heap += mapCost(len(l.lists), 4+uintptr(sliceHeader))
	for _, ws := range l.lists {
		f.Heap += int64(cap(ws)) * strHeader
		for _, w := range ws {
			f.Heap += int64(len(w))
		}
	}
	if fz := l.frozen; fz != nil {
		if fz.file != nil {
			f.array(unsafe.Pointer(unsafe.SliceData(fz.file.data)), int64(len(fz.file.data)))
		}
		for i := range fz.index {
			f.frozenIndex(&fz.index[i])
		}
		sliceOf(f, fz.declCount)
		sliceOf(f, fz.toRefs)
		sliceOf(f, fz.anchorCount)
		sliceOf(f, fz.declKind)
		sliceOf(f, fz.declFirst)
		sliceOf(f, fz.meta)
	}
	if b := l.blobs; b != nil {
		b.mu.Lock()
		for _, c := range b.chunks {
			sliceOf(f, c)
		}
		sliceOf(f, b.tail)
		for _, t := range b.lost {
			sliceOf(f, t.b)
		}
		b.mu.Unlock()
	}
	sliceOf(f, l.rd.buf)
	sliceOf(f, l.ebuf)
	f.AddGraph(l.base)
	if c := l.ovc; c != nil {
		f.overlay(c.ov)
	}
}

func denseOf[T int32 | uint32](f *Footprint, d *dense[T]) {
	sliceOf(f, d.fz)
	f.Heap += int64(cap(d.pages)) * sliceHeader
	for _, p := range d.pages {
		sliceOf(f, p)
	}
}

func (f *Footprint) frozenIndex(x *frozenIndex) {
	sliceOf(f, x.keys)
	sliceOf(f, x.ids)
	sliceOf(f, x.ns)
}

func (f *Footprint) index(x *idIndex) {
	f.frozenIndex(&x.fz)
	f.Heap += mapCost(len(x.one), 8+unsafe.Sizeof(member{}))
	f.Heap += mapCost(len(x.many), 8+8)
	for _, s := range x.many {
		f.Heap += 48 + mapCost(len(s), 8)
	}
}
