package graph

import (
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// Flags a segment's nodes carry beside the tier and partial bits (see [overlay]).
const (
	flagVersion = 1 << 3 // the overlay's version of the node: it replaces the base's
	flagGone    = 1 << 4 // with flagVersion: the node is no more
	flagChanged = 1 << 5 // a changed file: its base edges are replaced by the segment's
	flagsOv     = flagVersion | flagGone | flagChanged
)

// An overlay is the files changed since a base graph was built, laid over it:
// the base's edges found in those files are hidden, the files' current edges
// added, and every node they touched replaced by what the linker holds now (a
// tombstone when it is gone). Every query merges the two in the base's own
// orders, so an overlaid graph answers exactly as a graph built from scratch.
//
// The overlay itself is a graph, its segment, in the same arrays as a base (so it
// is written as a small file and mapped like one: [WriteDeltaFile]): the changed
// files' edges, and a node for every id they name. A node flagged flagVersion is
// the overlay's version of that id (flagGone: none any more); one flagged
// flagChanged is a changed file; any other node is only an edge's endpoint, and
// the base (or the segment's version) holds what it is.
type overlay struct {
	base        *Graph
	seg         *Graph
	hidden      bitset   // base file nodes whose edges the overlay replaces
	shadow      bitset   // base nodes the overlay has a version of
	shadowFolds []uint32 // their folded names (base string indices, so in string order)
	hiddenEdges int
	live        []uint32 // segment nodes that are live versions, in id order
	liveByName  []uint32 // the same, by folded name then id
	changed     int      // changed files
	xOnce       sync.Once
	x           atomic.Pointer[overlayIndex] // made by index, for walks
}

type bitset []uint64

func newBitset(n int) bitset           { return make(bitset, (n+63)/64) }
func (b bitset) set(i uint32)          { b[i/64] |= 1 << (i % 64) }
func (b bitset) has(i uint32) bool     { return int(i/64) < len(b) && b[i/64]&(1<<(i%64)) != 0 }
func (s *Graph) flags(i uint32) uint32 { return s.nodes[i].Flags }

// newOverlay lays seg over base; it derives the indices queries need (a bit per
// base node, and the segment's live versions).
func newOverlay(base, seg *Graph) *overlay {
	o := &overlay{base: base, seg: seg, hidden: newBitset(len(base.nodes)), shadow: newBitset(len(base.nodes))}
	for i := range seg.nodes {
		f := seg.nodes[i].Flags
		if f&flagsOv == 0 {
			continue
		}
		id := seg.str(seg.nodes[i].ID)
		bi, inBase := base.index(id)
		if f&flagChanged != 0 {
			o.changed++
			if inBase {
				o.hidden.set(bi)
				o.hiddenEdges += int(base.fileOff[bi+1] - base.fileOff[bi])
			}
		}
		if f&flagVersion == 0 {
			continue
		}
		if inBase {
			o.shadow.set(bi)
			o.shadowFolds = append(o.shadowFolds, base.nodes[bi].Fold)
		}
		if f&flagGone == 0 {
			o.live = append(o.live, uint32(i))
		}
	}
	slices.Sort(o.shadowFolds)
	for _, i := range seg.byName {
		if f := seg.nodes[i].Flags; f&flagVersion != 0 && f&flagGone == 0 {
			o.liveByName = append(o.liveByName, i)
		}
	}
	return o
}

// version is the segment's node index of the overlay's version of id.
func (o *overlay) version(id string) (uint32, bool) {
	j, ok := o.seg.index(id)
	if !ok || o.seg.nodes[j].Flags&flagVersion == 0 {
		return 0, false
	}
	return j, true
}

// changedFile is the segment's node of p when p is a changed file.
func (o *overlay) changedFile(p string) (uint32, bool) {
	j, ok := o.seg.index(FileID(p))
	if !ok || o.seg.nodes[j].Flags&flagChanged == 0 {
		return 0, false
	}
	return j, true
}

func (o *overlay) edgeCount() int { return len(o.seg.edges) }

// withKey is g's base with another key and no overlay.
func (g *Graph) withKey(key string) *Graph {
	c := *g
	c.key = key
	c.ov = nil
	c.memo = newMemo()
	return &c
}

// Overlaid reports whether g is a base with changed files laid over it (and
// how many of its edges come from the overlay); [WriteSnapshot] writes such a
// graph as one built from scratch.
func (g *Graph) Overlaid() (bool, int) {
	if g.ov == nil {
		return false, 0
	}
	return true, g.ov.edgeCount()
}

// Overlay is how many files the overlay of g replaces and how many edges it holds (zeros for a
// plain graph).
func (g *Graph) Overlay() (files, edges int) {
	if g.ov == nil {
		return 0, 0
	}
	return g.ov.changed, len(g.ov.seg.edges)
}

func (g *Graph) baseEdgeHidden(e uint32) bool {
	f := g.edges[e].File
	return f != none && g.ov.hidden.has(f)
}

func (g *Graph) shadowedAt(i uint32) bool { return g.ov.shadow.has(i) }

// segEdge is segment edge e as an Edge.
func (o *overlay) segEdge(e uint32) Edge { return o.seg.edge(e) }

func (g *Graph) ovNames(prefix string, exact bool, limit int) ([]Node, int) {
	f := Fold(prefix)
	lo, hi := g.nameRange(prefix, exact)
	o, s := g.ov, g.ov.seg
	match := func(x string) bool {
		if exact {
			return x == f
		}
		return strings.HasPrefix(x, f)
	}
	shadowedIn := 0
	for i := sort.Search(len(o.shadowFolds), func(i int) bool { return g.str(o.shadowFolds[i]) >= f }); i < len(o.shadowFolds) && match(g.str(o.shadowFolds[i])); i++ {
		shadowedIn++
	}
	fold := func(k int) string { return s.str(s.nodes[o.liveByName[k]].Fold) }
	olo := sort.Search(len(o.liveByName), func(i int) bool { return fold(i) >= f })
	ohi := olo
	for ohi < len(o.liveByName) && match(fold(ohi)) {
		ohi++
	}
	total := hi - lo - shadowedIn + ohi - olo
	var out []Node
	i, j := lo, olo
	for (limit <= 0 || len(out) < limit) && (i < hi || j < ohi) {
		for i < hi && g.shadowedAt(g.byName[i]) {
			i++
		}
		if i >= hi && j >= ohi {
			break
		}
		takeBase := j >= ohi
		if i < hi && j < ohi {
			bn := &g.nodes[g.byName[i]]
			on := &s.nodes[o.liveByName[j]]
			takeBase = cmpOr(strings.Compare(g.str(bn.Fold), s.str(on.Fold)), strings.Compare(g.str(bn.ID), s.str(on.ID))) < 0
		}
		if takeBase {
			if i >= hi {
				break
			}
			out = append(out, g.node(g.byName[i]))
			i++
		} else {
			out = append(out, s.node(o.liveByName[j]))
			j++
		}
	}
	return out, total
}

func (g *Graph) ovOutgoing(id string, keep func(string) bool) []Edge {
	var base []Edge
	if i, ok := g.index(id); ok {
		for e := g.outOff[i]; e < g.outOff[i+1]; e++ {
			if !g.baseEdgeHidden(e) && keep(g.str(g.edges[e].Rel)) {
				base = append(base, g.edge(e))
			}
		}
	}
	var ov []Edge
	s := g.ov.seg
	if j, ok := s.index(id); ok {
		for e := s.outOff[j]; e < s.outOff[j+1]; e++ {
			if keep(s.str(s.edges[e].Rel)) {
				ov = append(ov, s.edge(e))
			}
		}
	}
	return mergeEdges(base, ov, cmpEdgeGraph)
}

func (g *Graph) ovIncoming(id string, keep func(string) bool) []Edge {
	var base []Edge
	if i, ok := g.index(id); ok {
		for _, e := range g.inIdx[g.inOff[i]:g.inOff[i+1]] {
			if !g.baseEdgeHidden(e) && keep(g.str(g.edges[e].Rel)) {
				base = append(base, g.edge(e))
			}
		}
	}
	var ov []Edge
	s := g.ov.seg
	if j, ok := s.index(id); ok {
		for _, e := range s.inIdx[s.inOff[j]:s.inOff[j+1]] {
			if keep(s.str(s.edges[e].Rel)) {
				ov = append(ov, s.edge(e))
			}
		}
	}
	return mergeEdges(base, ov, cmpEdgeSite)
}

func mergeEdges(a, b []Edge, cmp func(x, y Edge) int) []Edge {
	if len(b) == 0 {
		return a
	}
	if len(a) == 0 {
		return b
	}
	out := make([]Edge, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if cmp(a[i], b[j]) <= 0 {
			out = append(out, a[i])
			i++
		} else {
			out = append(out, b[j])
			j++
		}
	}
	out = append(out, a[i:]...)
	return append(out, b[j:]...)
}

// ovFile is the segment's edges found in p, by site, when p is a changed file.
func (g *Graph) ovFile(p string) ([]uint32, bool) {
	j, ok := g.ov.changedFile(p)
	if !ok {
		return nil, false
	}
	s := g.ov.seg
	return s.fileIdx[s.fileOff[j]:s.fileOff[j+1]], true
}

func (g *Graph) ovFileEdges(p string) ([]Edge, bool) {
	es, ok := g.ovFile(p)
	if !ok {
		return nil, false
	}
	var out []Edge
	for _, e := range es {
		out = append(out, g.ov.seg.edge(e))
	}
	return out, true
}

type ovStep struct {
	e   Edge
	rev bool // reached by following e against its direction
}

// ovShortestPath is ShortestPath over node ids, following the merged edges
// in the order the base would.
func (g *Graph) ovShortestPath(from, to string, opt PathOptions) ([]Edge, bool) {
	if !g.Has(from) || !g.Has(to) {
		return nil, false
	}
	if from == to {
		return []Edge{}, true
	}
	maxHops := opt.MaxHops
	if maxHops <= 0 {
		maxHops = 8
	}
	keep := relFilter(opt.Rels)
	follow := func(r string) bool { return keep(r) && !(opt.SkipContains && r == RelContains) }
	via := map[string]ovStep{from: {}}
	frontier := []string{from}
	for hop := 0; hop < maxHops && len(frontier) > 0; hop++ {
		var next []string
		for _, n := range frontier {
			for _, e := range g.ovOutgoing(n, follow) {
				if _, seen := via[e.To]; !seen {
					via[e.To] = ovStep{e, false}
					next = append(next, e.To)
					if e.To == to {
						return ovPath(via, from, to), true
					}
				}
			}
			if opt.Undirected {
				for _, e := range g.ovIncoming(n, follow) {
					if _, seen := via[e.From]; !seen {
						via[e.From] = ovStep{e, true}
						next = append(next, e.From)
						if e.From == to {
							return ovPath(via, from, to), true
						}
					}
				}
			}
		}
		frontier = next
	}
	return nil, false
}

func ovPath(via map[string]ovStep, from, to string) []Edge {
	var rev []Edge
	for n := to; n != from; {
		s := via[n]
		rev = append(rev, s.e)
		if s.rev {
			n = s.e.To
		} else {
			n = s.e.From
		}
	}
	slices.Reverse(rev)
	return rev
}

func (g *Graph) ovReach(id string, dir Direction, maxHops int, keep func(string) bool) map[string]int {
	if !g.Has(id) {
		return nil
	}
	dist := map[string]int{id: 0}
	frontier := []string{id}
	for hop := 1; hop <= maxHops && len(frontier) > 0; hop++ {
		var next []string
		add := func(other string) {
			if _, seen := dist[other]; !seen {
				dist[other] = hop
				next = append(next, other)
			}
		}
		for _, n := range frontier {
			if dir&Out != 0 {
				for _, e := range g.ovOutgoing(n, keep) {
					add(e.To)
				}
			}
			if dir&In != 0 {
				for _, e := range g.ovIncoming(n, keep) {
					add(e.From)
				}
			}
		}
		frontier = next
	}
	delete(dist, id)
	return dist
}

// ovNodesFrom yields the merged nodes from base index i and live position j on, while
// ok(id) holds.
func (g *Graph) ovNodesFrom(i, j int, ok func(string) bool, yield func(Node) bool) {
	g.ovIndicesFrom(i, j, ok, func(inSeg bool, k uint32) bool {
		if inSeg {
			return yield(g.ov.seg.node(k))
		}
		return yield(g.node(k))
	})
}

// ovIndicesFrom is ovNodesFrom yielding each node's index: in the segment (inSeg) or the base.
func (g *Graph) ovIndicesFrom(i, j int, ok func(string) bool, yield func(inSeg bool, k uint32) bool) {
	o, s := g.ov, g.ov.seg
	for {
		for i < len(g.nodes) && g.shadowedAt(uint32(i)) {
			i++
		}
		baseOK := i < len(g.nodes) && ok(g.str(g.nodes[i].ID))
		ovOK := j < len(o.live) && ok(s.str(s.nodes[o.live[j]].ID))
		var more bool
		switch {
		case baseOK && (!ovOK || g.str(g.nodes[i].ID) < s.str(s.nodes[o.live[j]].ID)):
			more = yield(false, uint32(i))
			i++
		case ovOK:
			more = yield(true, o.live[j])
			j++
		default:
			return
		}
		if !more {
			return
		}
	}
}

func (g *Graph) ovNodes(yield func(Node) bool) {
	g.ovNodesFrom(0, 0, func(string) bool { return true }, yield)
}

func (g *Graph) ovIDPrefix(lo int, prefix string, yield func(Node) bool) {
	o, s := g.ov, g.ov.seg
	j := sort.Search(len(o.live), func(k int) bool { return s.str(s.nodes[o.live[k]].ID) >= prefix })
	g.ovNodesFrom(lo, j, func(id string) bool { return strings.HasPrefix(id, prefix) }, yield)
}

func (g *Graph) ovEdges(yield func(Edge) bool) {
	s := g.ov.seg
	i, j := 0, 0
	for {
		for i < len(g.edges) && g.baseEdgeHidden(uint32(i)) {
			i++
		}
		var e Edge
		switch {
		case i < len(g.edges) && j < len(s.edges):
			be, oe := g.edge(uint32(i)), s.edge(uint32(j))
			if cmpEdgeGraph(be, oe) <= 0 {
				e = be
				i++
			} else {
				e = oe
				j++
			}
		case i < len(g.edges):
			e = g.edge(uint32(i))
			i++
		case j < len(s.edges):
			e = s.edge(uint32(j))
			j++
		default:
			return
		}
		if !yield(e) {
			return
		}
	}
}

// materialize is g built from scratch (a base with no overlay).
func (g *Graph) materialize() *Graph {
	if g.ov == nil {
		return g
	}
	var nodes []nodeSpec
	g.Nodes(func(n Node) bool {
		nodes = append(nodes, nodeSpec{ID: n.ID, Type: n.Type, Name: n.Name, Kind: n.Kind, Subkind: n.Subkind,
			Visibility: n.Visibility, Signature: n.Signature, Doc: n.Doc, File: n.File, Parent: n.Parent,
			Span: n.Span, Extent: n.Extent, Tier: n.Tier, Partial: n.Partial})
		return true
	})
	var edges []edgeSpec
	g.Edges(func(e Edge) bool { edges = append(edges, edgeSpec(e)); return true })
	return buildGraph(g.key, nodes, edges, g.Stale())
}
