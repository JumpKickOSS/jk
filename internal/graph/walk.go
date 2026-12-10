package graph

import (
	"runtime"
	"sync"
)

// A Walk is what a breadth-first walk from some nodes meets within a number of hops: each
// connection at a node it walks through once, and the nodes at their ends. It walks the graph's
// indices (an overlaid graph's base and segment merged as [Graph.Outgoing] and
// [Graph.Incoming] merge them) and reads each node it meets once and no edge: [Walk.Edge]
// reads one.
type Walk struct {
	// Nodes are the nodes the walk's edges end at: the seeds first, then in the order met.
	Nodes []WalkNode
	// Edges are the connections in the order met, one per edge (from, to, relation, file and
	// line): From and To index Nodes.
	Edges []WalkEdge
	g     *Graph
}

// WalkNode is a node a walk met.
type WalkNode struct {
	// Node is the node but its Doc, which a walk does not read (it is most of a documented
	// node's bytes): [Graph.Node] reads it whole.
	Node
	// Hop is how far from a seed the walk met it, 0 for a seed; -1 for a node that is no
	// declaration ([Node.Declared]), which the walk lists and does not walk through.
	Hop int
	// Degree is how many edges it has ([Graph.Degree]), for a node with a Hop of 0 or more.
	Degree int
}

// WalkEdge is a connection a walk met: From and To index [Walk.Nodes].
type WalkEdge struct {
	From, To int
	Grade    Grade
	ref      uint32 // the edge's place (walker)
}

// WalkOptions say how far a walk goes.
type WalkOptions struct {
	Hops int
	// Skip is a relation the walk neither follows nor lists (RelContains, say); "" for none.
	Skip string
	// HubDegree, when above 0, is the degree from which a node met past the seeds is listed
	// and not walked through.
	HubDegree int
}

// Edge is the walk's k-th connection.
func (w *Walk) Edge(k int) Edge {
	g, r := w.g, w.Edges[k].ref
	if r >= uint32(len(g.edges)) {
		return g.ov.seg.edge(r - uint32(len(g.edges)))
	}
	return g.edge(r)
}

// A walker names a node and an edge by place: base node i is i and an overlay's segment node j
// is len(base nodes)+j; edges likewise. A node's place is always that of the node [Graph.Node]
// reads for its id: a segment's version over a shadowed base node, the base node under a segment
// node that only ends an edge.
type walker struct {
	g, s   *Graph // the base, and the overlay's segment (nil for a plain graph)
	o      *overlay
	x      *overlayIndex
	nb, eb uint32
	// skip and sskp are the skipped relation's string in the base and in the segment, where
	// skipB and skipS say it has one.
	skip, sskp   uint32
	skipB, skipS bool
	rels         map[uint32]uint32 // a segment relation string -> its part of a walkKey
}

// overlayIndex pairs an overlay's segment nodes with the base's nodes of the same ids, and
// counts the base edges the overlay hides at each base node.
type overlayIndex struct {
	baseOf []uint32          // segment node -> base node, or none
	segOf  map[uint32]uint32 // base node -> segment node
	hidden map[uint32]int    // base node -> its edges found in a changed file
}

// index is o's overlayIndex, made once.
func (o *overlay) index() *overlayIndex {
	o.xOnce.Do(func() {
		b := o.base
		x := &overlayIndex{baseOf: make([]uint32, len(o.seg.nodes)), segOf: map[uint32]uint32{}, hidden: map[uint32]int{}}
		for j := range o.seg.nodes {
			x.baseOf[j] = none
			i, ok := b.index(o.seg.str(o.seg.nodes[j].ID))
			if !ok {
				continue
			}
			x.baseOf[j] = i
			x.segOf[i] = uint32(j)
			if o.hidden.has(i) {
				for _, e := range b.fileIdx[b.fileOff[i]:b.fileOff[i+1]] {
					x.hidden[b.edges[e].From]++
					x.hidden[b.edges[e].To]++
				}
			}
		}
		o.x.Store(x)
	})
	return o.x.Load()
}

// liveBase is the place of the node [Graph.Node] reads for base node i.
func (k *walker) liveBase(i uint32) (uint32, bool) {
	if k.o != nil && k.o.shadow.has(i) {
		return k.liveSeg(k.x.segOf[i])
	}
	return i, true
}

// liveSeg is the place of the node [Graph.Node] reads for segment node j.
func (k *walker) liveSeg(j uint32) (uint32, bool) {
	f := k.s.nodes[j].Flags
	if f&flagVersion != 0 {
		return k.nb + j, f&flagGone == 0
	}
	if i := k.x.baseOf[j]; i != none {
		return i, true
	}
	return 0, false
}

// sides is the base node and the segment node of the id at place p (none where it has none).
func (k *walker) sides(p uint32) (bi, sj uint32) {
	if p >= k.nb {
		sj = p - k.nb
		return k.x.baseOf[sj], sj
	}
	if k.o != nil {
		if j, ok := k.x.segOf[p]; ok {
			return p, j
		}
	}
	return p, none
}

// rec is the record of the node at place p.
func (k *walker) rec(p uint32) *nodeRec {
	if p >= k.nb {
		return &k.s.nodes[p-k.nb]
	}
	return &k.g.nodes[p]
}

func (k *walker) node(p uint32) Node {
	if p >= k.nb {
		return k.s.nodeNoDoc(p - k.nb)
	}
	return k.g.nodeNoDoc(p)
}

// degree is [Graph.Degree] of the node at place p.
func (k *walker) degree(p uint32) int {
	g, n := k.g, 0
	bi, sj := k.sides(p)
	if bi != none {
		n = int(g.outOff[bi+1]-g.outOff[bi]) + int(g.inOff[bi+1]-g.inOff[bi])
		if k.o != nil {
			n -= k.x.hidden[bi]
		}
	}
	if sj != none {
		n += int(k.s.outOff[sj+1]-k.s.outOff[sj]) + int(k.s.inOff[sj+1]-k.s.inOff[sj])
	}
	return n
}

// edgeRec is the record of the edge at place e and the graph it is in.
func (k *walker) edgeRec(e uint32) (*Graph, *edgeRec) {
	if e >= k.eb {
		return k.s, &k.s.edges[e-k.eb]
	}
	return k.g, &k.g.edges[e]
}

// ends is the places of the edge at place e's ends; false when one is a node gone.
func (k *walker) ends(e uint32) (from, to uint32, ok bool) {
	if e >= k.eb {
		r := &k.s.edges[e-k.eb]
		if from, ok = k.liveSeg(r.From); ok {
			to, ok = k.liveSeg(r.To)
		}
		return
	}
	r := &k.g.edges[e]
	if from, ok = k.liveBase(r.From); ok {
		to, ok = k.liveBase(r.To)
	}
	return
}

// key is the edge at place e's identity, the same for equal edges of the base and the segment.
func (k *walker) key(e, from, to uint32) walkKey {
	if e < k.eb {
		r := &k.g.edges[e]
		return walkKey{from, to, r.Rel, r.File, r.Span[0]}
	}
	r := &k.s.edges[e-k.eb]
	file := none
	if r.File != none {
		if file = k.x.baseOf[r.File]; file == none {
			file = k.nb + r.File
		}
	}
	rel, ok := k.rels[r.Rel]
	if !ok {
		if i, inBase := k.g.strIndex(k.s.str(r.Rel)); inBase {
			rel = i
		} else {
			rel = uint32(len(k.g.offs)) + r.Rel
		}
		k.rels[r.Rel] = rel
	}
	return walkKey{from, to, rel, file, r.Span[0]}
}

// walkKey is a connection's identity: its ends' places, its relation and file, and its line.
type walkKey struct{ from, to, rel, file, line uint32 }

// adjacent calls visit with the place of each edge leaving the node at place p, in
// [Graph.Outgoing]'s order, then of each arriving, in [Graph.Incoming]'s, but the skipped
// relation's.
func (k *walker) adjacent(p uint32, buf *[2][]uint32, visit func(e uint32)) {
	g, s := k.g, k.s
	bi, sj := k.sides(p)
	for dir := range 2 {
		base, seg := buf[0][:0], buf[1][:0]
		keepBase := func(e uint32) {
			if !(k.skipB && g.edges[e].Rel == k.skip) && !(k.o != nil && g.baseEdgeHidden(e)) {
				base = append(base, e)
			}
		}
		keepSeg := func(e uint32) {
			if !(k.skipS && s.edges[e].Rel == k.sskp) {
				seg = append(seg, k.eb+e)
			}
		}
		if bi != none {
			if dir == 0 {
				for e := g.outOff[bi]; e < g.outOff[bi+1]; e++ {
					keepBase(e)
				}
			} else {
				for _, e := range g.inIdx[g.inOff[bi]:g.inOff[bi+1]] {
					keepBase(e)
				}
			}
		}
		if sj != none {
			if dir == 0 {
				for e := s.outOff[sj]; e < s.outOff[sj+1]; e++ {
					keepSeg(e)
				}
			} else {
				for _, e := range s.inIdx[s.inOff[sj]:s.inOff[sj+1]] {
					keepSeg(e)
				}
			}
		}
		buf[0], buf[1] = base, seg
		cmp := cmpEdgeGraph
		if dir == 1 {
			cmp = cmpEdgeSite
		}
		i, j := 0, 0
		for i < len(base) || j < len(seg) {
			if j == len(seg) || i < len(base) && cmp(g.peekEdge(base[i]), s.peekEdge(seg[j]-k.eb)) <= 0 {
				visit(base[i])
				i++
			} else {
				visit(seg[j])
				j++
			}
		}
	}
}

// Walk walks the graph from seeds, which are nodes of g, breadth first.
func (g *Graph) Walk(seeds []Node, opt WalkOptions) *Walk {
	w := &Walk{g: g}
	k := &walker{g: g, o: g.ov, nb: uint32(len(g.nodes)), eb: uint32(len(g.edges))}
	if opt.Skip != "" {
		k.skip, k.skipB = g.strIndex(opt.Skip)
	}
	if g.ov != nil {
		k.s, k.x, k.rels = g.ov.seg, g.ov.index(), map[uint32]uint32{}
		if opt.Skip != "" {
			k.sskp, k.skipS = k.s.strIndex(opt.Skip)
		}
	}
	// at is a node's index in w.Nodes plus one, by place (0: not met).
	nplaces := k.nb
	if k.s != nil {
		nplaces += uint32(len(k.s.nodes))
	}
	at := make([]int32, nplaces)
	var frontier []uint32
	for _, s := range seeds {
		s.Doc = ""
		wn := WalkNode{Node: s}
		if p, ok := g.place(s.ID); ok {
			if at[p] == 0 {
				at[p] = int32(len(w.Nodes)) + 1
				frontier = append(frontier, p)
			}
			wn.Degree = k.degree(p)
		}
		w.Nodes = append(w.Nodes, wn)
	}
	drawn := map[walkKey]bool{}
	var buf [2][]uint32
	// places are the places of the nodes met past the seeds, read once the walk is done.
	var places []uint32
	for d := 1; d <= opt.Hops && len(frontier) > 0; d++ {
		var next []uint32
		meet := func(p uint32) int {
			if i := at[p]; i > 0 {
				return int(i) - 1
			}
			wn := WalkNode{Hop: -1}
			if r := k.rec(p); NodeType(r.Type) != SymbolNode || r.Kind != 0 {
				wn.Hop, wn.Degree = d, k.degree(p)
				next = append(next, p)
			}
			at[p] = int32(len(w.Nodes)) + 1
			w.Nodes = append(w.Nodes, wn)
			places = append(places, p)
			return len(w.Nodes) - 1
		}
		for _, p := range frontier {
			if d > 1 && opt.HubDegree > 0 && w.Nodes[at[p]-1].Degree >= opt.HubDegree {
				continue
			}
			k.adjacent(p, &buf, func(e uint32) {
				from, to, ok := k.ends(e)
				if !ok {
					return
				}
				fi, ti := meet(from), meet(to)
				key := k.key(e, from, to)
				if drawn[key] {
					return
				}
				drawn[key] = true
				_, r := k.edgeRec(e)
				w.Edges = append(w.Edges, WalkEdge{From: fi, To: ti, Grade: Grade(r.Grade), ref: e})
			})
		}
		frontier = next
	}
	k.read(w.Nodes[len(seeds):], places)
	return w
}

// walkReadStretch is the fewest nodes a goroutine of walker.read reads.
var walkReadStretch = 256

// read fills each of nodes with the node at its place, on up to GOMAXPROCS goroutines: a mapped
// graph's pages a walk's nodes are on are mostly let go (resident.go), and faulting them back in
// is most of a walk's time, which goroutines overlap.
func (k *walker) read(nodes []WalkNode, places []uint32) {
	n := len(nodes)
	parts := max(1, min(runtime.GOMAXPROCS(0), n/walkReadStretch))
	var wg sync.WaitGroup
	for w := range parts {
		lo, hi := n*w/parts, n*(w+1)/parts
		fill := func() {
			for i := lo; i < hi; i++ {
				nodes[i].Node = k.node(places[i])
			}
		}
		if w == parts-1 {
			fill()
		} else {
			wg.Go(fill)
		}
	}
	wg.Wait()
}

// place is the walker's place of the node [Graph.Node] reads for id.
func (g *Graph) place(id string) (uint32, bool) {
	if g.ov != nil {
		if j, ok := g.ov.version(id); ok {
			return uint32(len(g.nodes)) + j, g.ov.seg.nodes[j].Flags&flagGone == 0
		}
	}
	return g.index(id)
}

// peekEdge is edge i with the graph's own strings, not copies: for comparing edges while the
// graph is in hand, never to keep.
func (g *Graph) peekEdge(i uint32) Edge {
	r := &g.edges[i]
	e := Edge{
		From: g.str(g.nodes[r.From].ID), To: g.str(g.nodes[r.To].ID), Rel: g.str(r.Rel),
		Grade: Grade(r.Grade), Span: unpackSpan(r.Span), Context: g.str(r.Ctx),
	}
	if r.File != none {
		e.File, _ = PathOfFileID(g.str(g.nodes[r.File].ID))
	}
	return e
}
