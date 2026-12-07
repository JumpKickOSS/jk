package graph

// Degree is how many edges leave and arrive at id: len(Outgoing(id)) + len(Incoming(id)),
// counted from the indices rather than read (an overlay's: the base's edges it does not hide,
// then the segment's).
func (g *Graph) Degree(id string) int {
	n := 0
	if i, ok := g.index(id); ok {
		if g.ov == nil {
			return int(g.outOff[i+1]-g.outOff[i]) + int(g.inOff[i+1]-g.inOff[i])
		}
		for e := g.outOff[i]; e < g.outOff[i+1]; e++ {
			if !g.baseEdgeHidden(e) {
				n++
			}
		}
		for _, e := range g.inIdx[g.inOff[i]:g.inOff[i+1]] {
			if !g.baseEdgeHidden(e) {
				n++
			}
		}
	}
	if g.ov != nil {
		s := g.ov.seg
		if j, ok := s.index(id); ok {
			n += int(s.outOff[j+1]-s.outOff[j]) + int(s.inOff[j+1]-s.inOff[j])
		}
	}
	return n
}

// EdgesIn calls yield with every edge whose Context is context, in edge order, until yield
// returns false. A plain graph compares one string index per edge and reads only the edges it
// yields; an overlaid graph reads every edge ([Graph.Edges]).
func (g *Graph) EdgesIn(context string, yield func(Edge) bool) {
	if g.ov != nil {
		g.ovEdges(func(e Edge) bool { return e.Context != context || yield(e) })
		return
	}
	ci, ok := g.strIndex(context)
	if !ok {
		return
	}
	for i := range g.edges {
		if g.edges[i].Ctx == ci && !yield(g.edge(uint32(i))) {
			return
		}
	}
}

// Changes calls file with each file whose facts g's overlay replaces and node with the id of
// each node it has a version of (one gone included), each in id order: what differs from g's
// base ([Graph.Base]). A graph with no overlay calls neither.
func (g *Graph) Changes(file func(path string), node func(id string)) {
	if g.ov == nil {
		return
	}
	s := g.ov.seg
	for i := range s.nodes {
		f := s.nodes[i].Flags
		if f&flagChanged != 0 {
			if p, ok := PathOfFileID(s.str(s.nodes[i].ID)); ok {
				file(p)
			}
		}
		if f&flagVersion != 0 {
			node(s.str(s.nodes[i].ID))
		}
	}
}
