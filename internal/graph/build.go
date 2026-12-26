package graph

import (
	"path"
	"slices"
	"strings"
	"sync"
)

// Graph is the linked graph of every fragment put so far: the last base with
// the files changed since laid over it (see [Linker]).
func (l *Linker) Graph() *Graph {
	l.resolve()
	l.adoptCompaction()
	changed := l.changedPaths()
	// A base built from nothing, or an overlay too large to lay in the heap (diskRatio), is built
	// on disk in segments when the linker builds there: never a whole graph in the heap.
	if l.tune.diskDir != "" && (l.base == nil || l.overlayTooBig(changed, diskRatio)) {
		if g, err := l.compactOnDisk(); err == nil {
			return g
		} else {
			l.noteDiskErr(err)
		}
	}
	if l.base == nil || l.tune.syncRatio > 0 && l.overlayTooBig(changed, l.tune.syncRatio) {
		if l.base != nil {
			l.syncCompactions++
		}
		return l.Compact()
	}
	if len(changed) == 0 {
		return l.stamp(l.base.withKey(l.key))
	}
	ov := l.buildOverlay(changed)
	g := l.stamp(l.base.withKey(l.key))
	g.ov = ov
	if l.tune.background && l.bg == nil && ov.hiddenEdges+ov.edgeCount() > max(l.tune.minOverlay, l.baseEdges()/l.tune.overlayRatio) {
		l.startCompaction()
	}
	return g
}

// diskRatio: an overlay estimated past 1/diskRatio of its base's edges is built as a new base
// on disk instead (Linker.BuildOnDisk), while the question waits. Its owner merges a much smaller
// one into its base off the question's path (the graph service: past an eighth); this bounds what
// the heap holds when changes outrun that merge. At an eighth too, the reports of a background
// compile won the race every second or third refresh, and a question waited 3 to 5 s for it.
const diskRatio = 2

// stamp records on g that it is l's graph as of now (see [Linker.AdoptBase]).
func (l *Linker) stamp(g *Graph) *Graph {
	g.lk, g.epoch = l.id, l.epoch
	return g
}

// Compact builds a new base from every file now and returns it.
func (l *Linker) Compact() *Graph {
	l.resolve()
	l.bg = nil
	view := l.view()
	l.base = view.build()
	l.baseEpoch = l.epoch
	l.noteErr(view.rd.err)
	l.ovc = nil
	clear(l.changedAt)
	clear(l.orphans)
	return l.stamp(l.base.withKey(l.key))
}

// AssumeBase makes g the linker's base: the caller vouches that g is the graph of exactly the
// fragments put so far (a snapshot written when another linker held them, read back, possibly
// with a delta over it: [MapDeltaFile]), so a linker rebuilt from a cache does not build its base
// again. The next Graph lays only later changes over g's base, with the files g's overlay
// changed still changed. It reports false, changing nothing, for nil.
func (l *Linker) AssumeBase(g *Graph) bool {
	if g == nil {
		return false
	}
	l.resolve()
	snap := g
	if g.ov != nil {
		snap = g.ov.base
	}
	base := *snap
	// The base holds snap's contents: what was computed from them (Memo) is its too, so the
	// next overlaid graph's indices lie over the base's rather than build them again.
	base.memo, base.unread, base.lk, base.ov = memoOf(snap), nil, 0, nil
	l.base, l.baseEpoch = &base, l.epoch
	l.ovc, l.bg = nil, nil
	clear(l.changedAt)
	clear(l.orphans)
	if g.ov != nil {
		l.epoch++
		seg := g.ov.seg
		for i := range seg.nodes {
			if seg.nodes[i].Flags&flagChanged != 0 {
				p, _ := PathOfFileID(seg.str(seg.nodes[i].ID))
				l.changedAt[l.strs.id(strings.Clone(p))] = l.epoch
			}
		}
		l.ovc = &ovCache{base: &base, epoch: l.epoch, ov: newOverlay(&base, seg)}
	}
	return true
}

// AdoptDelta makes delta, the overlay of built read back from the delta file its owner wrote
// ([WriteDeltaFile], [MapDeltaFile] over built's base), the overlay the linker carries into its
// next graphs, so the one it built can go (a mapped delta is page cache, not heap). It reports
// false, changing nothing, when built is not the linker's last overlaid graph.
func (l *Linker) AdoptDelta(delta, built *Graph) bool {
	if delta == nil || built == nil || delta.ov == nil || built.ov == nil || built.lk != l.id {
		return false
	}
	c := l.ovc
	if c == nil || c.ov != built.ov || c.base != l.base {
		return false
	}
	l.ovc = &ovCache{base: c.base, epoch: c.epoch, ov: newOverlay(c.base, delta.ov.seg)}
	return true
}

// AdoptBase makes snap the linker's base in place of the one it built: snap must hold what
// built does (a snapshot of built, read back, typically mapped: [MapSnapshotFile]), and built
// must be a graph this linker returned. A base read from a mapped file keeps the linker's
// graph out of the heap. It reports false, changing nothing, when built is not this linker's
// or is older than the base the linker has.
func (l *Linker) AdoptBase(snap, built *Graph) bool {
	if snap == nil || built == nil || built.lk != l.id || snap.ov != nil {
		return false
	}
	l.adoptCompaction()
	if built.epoch < l.baseEpoch || l.base == nil {
		return false
	}
	base := *snap
	base.memo, base.unread, base.lk = memoOf(snap), nil, 0
	l.base, l.baseEpoch = &base, built.epoch
	l.ovc = nil
	for p, e := range l.changedAt {
		if e <= built.epoch {
			delete(l.changedAt, p)
		}
	}
	for id, e := range l.orphans {
		if e <= built.epoch {
			delete(l.orphans, id)
		}
	}
	if l.bg != nil && l.bg.epoch <= built.epoch {
		l.bg = nil // its base would be no newer
	}
	return true
}

// WaitCompaction blocks until a background compaction, if one is running,
// has finished; the next [Linker.Graph] adopts its base.
func (l *Linker) WaitCompaction() {
	if l.bg != nil {
		<-l.bg.done
	}
}

func (l *Linker) baseEdges() int {
	if l.base == nil {
		return 0
	}
	return len(l.base.edges)
}

func (l *Linker) changedPaths() []uint32 {
	var out []uint32
	for p, e := range l.changedAt {
		if e > l.baseEpoch {
			out = append(out, p)
		}
	}
	sortByString(out, l.strs)
	return out
}

// overlayTooBig estimates the overlay's edges by the changed files' facts.
func (l *Linker) overlayTooBig(changed []uint32, ratio int) bool {
	n := 0
	for _, p := range changed {
		if fs := l.files[p]; fs != nil {
			n += int(fs.nFacts + fs.nTypes + fs.nMembers)
		}
	}
	return n > max(l.tune.minOverlay, l.baseEdges()/ratio)
}

func (l *Linker) startCompaction() {
	c := &compaction{epoch: l.epoch, done: make(chan struct{})}
	l.bg = c
	l.compactions++
	view := l.view()
	go func() {
		g := view.build()
		c.mu.Lock()
		c.g, c.err = g, view.rd.err
		c.mu.Unlock()
		close(c.done)
	}()
}

func (l *Linker) adoptCompaction() {
	c := l.bg
	if c == nil {
		return
	}
	select {
	case <-c.done:
	default:
		return
	}
	c.mu.Lock()
	g, err := c.g, c.err
	c.mu.Unlock()
	l.bg = nil
	if err != nil {
		l.noteErr(err)
		return
	}
	if c.epoch < l.baseEpoch {
		return // the linker adopted a newer base meanwhile
	}
	l.base, l.baseEpoch = g, c.epoch
	l.ovc = nil
	for p, e := range l.changedAt {
		if e <= c.epoch {
			delete(l.changedAt, p)
		}
	}
	for id, e := range l.orphans {
		if e <= c.epoch {
			delete(l.orphans, id)
		}
	}
}

// linkView is an immutable view of the linker's facts: what a base is built
// from, on any goroutine.
type linkView struct {
	key      string
	strs     strView
	files    []*fileState // by path
	declared []bool       // by string id
	rd       factReader   // the view's own reads
}

func (l *Linker) view() *linkView {
	v := &linkView{key: l.key, strs: l.strs.view()}
	for _, fs := range l.files {
		v.files = append(v.files, fs)
	}
	slices.SortFunc(v.files, func(a, b *fileState) int { return strings.Compare(v.strs.at(a.path), v.strs.at(b.path)) })
	v.declared = make([]bool, v.strs.len())
	for i := range v.declared {
		v.declared[i] = l.declCount.at(uint32(i)) > 0
	}
	return v
}

func (v *linkView) build() *Graph {
	b := newGBuild(v.key, v.strs)
	labels := map[uint32]uint32{}
	declared := func(s uint32) bool { return int(s) < len(v.declared) && v.declared[s] }
	for _, fs := range v.files {
		b.fileFacts(fs, v.rd.factsOf(fs), [2]*fileRes{v.rd.resOf(fs.types), v.rd.resOf(fs.members)}, declared, labels)
		b.staleUnits(fs)
	}
	b.anchorNodes(labels)
	return b.finish()
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// ovCache is the last overlay the linker built, kept so the next one costs
// only the files changed since (the others' edges and node versions are
// carried over from its segment).
type ovCache struct {
	base  *Graph
	epoch uint64
	ov    *overlay
}

// buildOverlay lays the changed files over the base as a segment: their base
// edges are hidden, their current edges added, and every node they touched
// (then or now) is looked up again in the linker. Files changed before the
// previous overlay was built are carried over from its segment as they were.
// The segment is built as a base is, from the linker's string ids, so its heap
// is a few words per edge.
func (l *Linker) buildOverlay(changed []uint32) *overlay {
	c := l.ovc
	if c != nil && c.base != l.base {
		c = nil
	}
	ov := newOverlay(l.base, l.segment(&l.rd, l.base, changed, c, true))
	l.ovc = &ovCache{base: l.base, epoch: l.epoch, ov: ov}
	return ov
}

// segment builds the segment of the files changed over base b (nil: over nothing, so every
// node the files name is a version), carrying over from c's what has not changed since, with
// the linker's stale list when stale is set. It reads facts through rd and changes nothing of
// the linker's, so segments over nothing (compactOnDisk) may be built at once, each with a reader
// of its own.
func (l *Linker) segment(rd *factReader, b *Graph, changed []uint32, c *ovCache, stale bool) *Graph {
	if b == nil {
		b = emptyGraph()
	}
	view := l.strs.view()
	gb := newGBuild(l.key, view)
	nbase := uint32(view.len())
	gb.lookup = func(s string) (uint32, bool) {
		i, ok := l.strs.lookup(s)
		return i, ok && i < nbase
	}
	recheck := map[string]struct{}{}
	if b != emptyGraph() {
		for id := range l.orphans {
			recheck[view.at(id)] = struct{}{}
		}
	}
	touchBase := func(fid string) {
		recheck[fid] = struct{}{}
		if fi, ok := b.index(fid); ok {
			for _, e := range b.fileIdx[b.fileOff[fi]:b.fileOff[fi+1]] {
				r := &b.edges[e]
				recheck[b.str(b.nodes[r.From].ID)] = struct{}{}
				to := &b.nodes[r.To]
				recheck[b.str(to.ID)] = struct{}{}
				if to.Parent != none {
					recheck[b.str(b.nodes[to.Parent].ID)] = struct{}{}
				}
			}
		}
	}
	var prev *Graph
	if c != nil {
		prev = c.ov.seg
	}
	// prevEdges calls f with every edge of p's part of the previous segment.
	prevEdges := func(fid string, f func(r *edgeRec)) {
		if prev == nil {
			return
		}
		j, ok := prev.index(fid)
		if !ok || prev.nodes[j].Flags&flagChanged == 0 {
			return
		}
		for _, e := range prev.fileIdx[prev.fileOff[j]:prev.fileOff[j+1]] {
			f(&prev.edges[e])
		}
	}
	labels := map[uint32]uint32{}
	for _, p := range changed {
		ps := view.at(p)
		fid := FileID(ps)
		if c != nil && l.changedAt[p] <= c.epoch {
			// Unchanged since the previous overlay: its edges as they were.
			prevEdges(fid, func(r *edgeRec) {
				gb.edge(gb.intern(prev.str(prev.nodes[r.From].ID)), gb.intern(prev.str(prev.nodes[r.To].ID)), gb.intern(prev.str(r.Rel)),
					Grade(r.Grade), gb.intern(fid), r.Span, gb.intern(prev.str(r.Ctx)))
			})
			continue
		}
		touchBase(fid)
		prevEdges(fid, func(r *edgeRec) {
			recheck[prev.str(prev.nodes[r.From].ID)] = struct{}{}
			to := &prev.nodes[r.To]
			recheck[prev.str(to.ID)] = struct{}{}
			if to.Parent != none {
				recheck[prev.str(prev.nodes[to.Parent].ID)] = struct{}{}
			}
		})
		fs := l.files[p]
		if fs == nil {
			continue
		}
		n0, e0 := len(gb.nodes), len(gb.edges)
		gb.fileFacts(fs, rd.factsOf(fs), [2]*fileRes{rd.resOf(fs.types), rd.resOf(fs.members)}, l.declared, labels)
		for _, n := range gb.nodes[n0:] {
			recheck[gb.str(n.ID)] = struct{}{}
			if n.Parent != 0 {
				recheck[gb.str(n.Parent)] = struct{}{}
			}
		}
		for _, e := range gb.edges[e0:] {
			recheck[gb.str(e.From)] = struct{}{}
			recheck[gb.str(e.To)] = struct{}{}
		}
		gb.nodes = gb.nodes[:n0] // the overlay's nodes are the linker's versions, below
	}
	clear(labels)
	at := map[uint32]int{} // node id -> its position in gb.nodes
	addNode := func(n Node, flags uint32) {
		id := gb.intern(n.ID)
		file := uint32(0)
		if n.File != "" {
			file = gb.intern(FileID(n.File))
		}
		r := gb.node(id, gb.intern(n.Name), gb.intern(string(n.Kind)), n.Type, file)
		r.Subkind, r.Vis, r.Sig, r.Doc = gb.intern(n.Subkind), gb.intern(n.Visibility), gb.intern(n.Signature), gb.intern(n.Doc)
		r.Parent, r.Span, r.Extent, r.Flags = gb.intern(n.Parent), packSpan(n.Span), packSpan(n.Extent), nodeFlags(n.Tier, n.Partial)|flags
		at[id] = len(gb.nodes) - 1
	}
	addGone := func(id string) {
		r := gb.node(gb.intern(id), 0, 0, TypeOf(id), 0)
		r.Flags = flagVersion | flagGone
		at[r.ID] = len(gb.nodes) - 1
	}
	if prev != nil {
		for j := range prev.nodes {
			f := prev.nodes[j].Flags
			if f&flagVersion == 0 {
				continue
			}
			id := prev.str(prev.nodes[j].ID)
			if _, again := recheck[id]; again {
				continue
			}
			if f&flagGone != 0 {
				addGone(id)
			} else {
				addNode(prev.node(uint32(j)), flagVersion)
			}
		}
	}
	// The ids in the order of the files whose facts say what they are (a declared symbol's
	// winning file), so each file's facts are decoded once, not once per id. Over nothing (a
	// base built in segments), a declared symbol's version is in the segment of its winning
	// file only; elsewhere it is an endpoint's copy.
	type idAt struct {
		id   string
		file string
	}
	var inBatch map[uint32]bool
	if b == emptyGraph() {
		inBatch = make(map[uint32]bool, len(changed))
		for _, p := range changed {
			inBatch[p] = true
		}
	}
	order := make([]idAt, 0, len(recheck))
	for id := range recheck {
		f := uint32(0)
		if TypeOf(id) == SymbolNode {
			if sid, ok := l.strs.lookup(id); ok && l.declared(sid) {
				f = l.winnerFile(sid)
				if inBatch != nil && !inBatch[f] {
					continue
				}
			}
		}
		order = append(order, idAt{id, view.at(f)})
	}
	slices.SortFunc(order, func(a, b idAt) int { return cmpOr(strings.Compare(a.file, b.file), strings.Compare(a.id, b.id)) })
	for _, x := range order {
		id := x.id
		n, alive := l.nodeNow(rd, id)
		bi, inBase := b.index(id)
		// Only a difference from the base is kept, so the overlay stays the
		// size of what changed, however many edits touched it.
		if !alive && !inBase || alive && inBase && n == b.node(bi) {
			continue
		}
		if alive {
			addNode(n, flagVersion)
		} else {
			addGone(id)
		}
	}
	for _, p := range changed {
		ps := view.at(p)
		fid := gb.intern(FileID(ps))
		if k, ok := at[fid]; ok {
			gb.nodes[k].Flags |= flagChanged
			continue
		}
		r := gb.node(fid, gb.intern(path.Base(ps)), 0, FileNode, fid)
		r.Flags = flagChanged
		at[fid] = len(gb.nodes) - 1
	}
	if stale {
		for _, fs := range sortedFileStates(l) {
			gb.staleUnits(fs)
		}
	}
	return gb.finish()
}

// emptyGraph is the graph of nothing, which a first base's segments lie over.
var emptyGraph = sync.OnceValue(func() *Graph {
	g := &Graph{offs: []uint32{0, 0}, outOff: []uint32{0}, inOff: []uint32{0}, fileOff: []uint32{0}, memo: newMemo()}
	g.emptySummaries()
	return g
})

func sortedFileStates(l *Linker) []*fileState {
	var out []*fileState
	for _, fs := range l.files {
		if len(fs.stale) > 0 {
			out = append(out, fs)
		}
	}
	slices.SortFunc(out, func(a, b *fileState) int { return strings.Compare(l.strs.str(a.path), l.strs.str(b.path)) })
	return out
}

// nodeNow is the node a graph built from scratch now would hold for id, and
// whether it would hold one, reading facts through rd.
func (l *Linker) nodeNow(rd *factReader, id string) (Node, bool) {
	switch TypeOf(id) {
	case FileNode:
		p, _ := PathOfFileID(id)
		pid, ok := l.strs.lookup(p)
		fs := l.files[pid]
		if !ok || fs == nil {
			return Node{}, false
		}
		tier := fs.tier()
		v := l.strs.view()
		return Node{ID: id, Type: FileNode, Name: path.Base(p), Kind: DeclKind(v.keep(fs.kind)), File: p,
			Signature: v.keep(fs.order), Doc: v.keep(fs.gaps), Tier: tier, Partial: fs.partial || fs.gaps != 0}, true
	case AnchorNode:
		aid, ok := l.strs.lookup(id)
		if !ok || l.anchorCount.at(aid) <= 0 {
			return Node{}, false
		}
		label := ""
		for lb := range l.anchorLabels[aid] {
			s := l.strs.view().keep(lb)
			if label == "" {
				label = s
			} else {
				label = preferredAnchorLabel(label, s)
			}
		}
		return Node{ID: id, Type: AnchorNode, Name: label, Kind: DeclKind(AnchorKindOf(id))}, true
	}
	sid, ok := l.strs.lookup(id)
	if !ok {
		return Node{}, false
	}
	if d, ff := l.winner(rd, sid); d != nil && l.declared(sid) {
		str := l.strs.view().keep
		return Node{ID: id, Type: SymbolNode, Name: str(d.name), Kind: DeclKind(str(d.kind)), Subkind: str(d.sub),
			Visibility: str(d.vis), Signature: ff.txt(d.sig), Doc: ff.txt(d.doc), File: str(l.winnerFile(sid)),
			Parent: str(d.parent), Span: unpackSpan(d.span), Extent: unpackSpan(d.extent), Tier: d.tier, Partial: d.partial}, true
	}
	if l.toRefs.at(sid) > 0 {
		spec := bareSpec(id)
		return Node{ID: id, Type: spec.Type, Name: spec.Name}, true
	}
	return Node{}, false
}

func (l *Linker) winnerFile(s uint32) uint32 {
	best := uint32(0)
	for _, p := range l.declaring(s) {
		if best == 0 || strings.Compare(l.strs.str(p), l.strs.str(best)) < 0 {
			best = p
		}
	}
	return best
}

// dedupeEdges sorts one file's edges by site and keeps the strongest of
// edges equal but for grade, as a base build does.
func dedupeEdges(es []Edge) []Edge {
	slices.SortFunc(es, func(a, b Edge) int {
		return cmpOr(cmpEdgeSite(a, b), int(a.Grade)-int(b.Grade))
	})
	return slices.CompactFunc(es, func(a, b Edge) bool { return cmpEdgeSite(a, b) == 0 })
}

func cmpOr(c ...int) int {
	for _, x := range c {
		if x != 0 {
			return x
		}
	}
	return 0
}

// cmpEdgeGraph is the graph's edge order: from, to, relation, file, span,
// context.
func cmpEdgeGraph(a, b Edge) int {
	return cmpOr(strings.Compare(a.From, b.From), strings.Compare(a.To, b.To), strings.Compare(a.Rel, b.Rel),
		cmpFile(a.File, b.File), cmpSpan(a.Span, b.Span), strings.Compare(a.Context, b.Context))
}

// cmpEdgeSite is the order of a node's incoming edges and a file's edges:
// file, span, then the graph's order.
func cmpEdgeSite(a, b Edge) int {
	return cmpOr(cmpFile(a.File, b.File), cmpSpan(a.Span, b.Span), strings.Compare(a.From, b.From),
		strings.Compare(a.To, b.To), strings.Compare(a.Rel, b.Rel), strings.Compare(a.Context, b.Context))
}

// cmpFile orders paths as a base orders file nodes, an edge with no file last.
func cmpFile(a, b string) int {
	switch {
	case a == b:
		return 0
	case a == "":
		return 1
	case b == "":
		return -1
	}
	return strings.Compare(a, b)
}
