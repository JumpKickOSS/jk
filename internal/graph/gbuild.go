package graph

import (
	"cmp"
	"path"
	"slices"
	"strings"
)

// gbuild builds a Graph from facts named by string ids, so a base build holds
// integers, not strings, per node and edge: an id below len(base) is
// base[id] (the linker's string table, read only, so a background
// compaction may use it while the linker appends), an id at or above it is
// one the build added (ext). Two ids may name one string (a string the build
// added that the linker also holds); finish treats them as one.
//
// While building, a nodeRec's string fields hold string ids, File the string
// id of the file's node id and Parent the parent's; an edgeRec's From, To and
// File hold node-id string ids. finish turns them into the Graph's indices.
type gbuild struct {
	key   string
	base  strView
	nbase int
	ext   []string
	extIx map[string]uint32
	nodes []nodeRec
	edges []edgeRec
	stale []uint32 // pairs: unit, path
	// lookup, when set, is the base id of a string, if the base holds it: finish asks it for
	// the strings the build added instead of scanning the whole base (an overlay's build adds
	// a few strings to a base of millions).
	lookup func(string) (uint32, bool)
}

func newGBuild(key string, base strView) *gbuild {
	if base.len() == 0 {
		base = strView{heap: []string{""}}
	}
	return &gbuild{key: key, base: base, nbase: base.len(), extIx: map[string]uint32{}}
}

func (b *gbuild) str(i uint32) string {
	if int(i) < b.nbase {
		return b.base.at(i)
	}
	return b.ext[int(i)-b.nbase]
}

// intern is an id for s ("" is 0); a string the base holds may get a second id.
func (b *gbuild) intern(s string) uint32 {
	if s == "" {
		return 0
	}
	if i, ok := b.extIx[s]; ok {
		return i
	}
	i := uint32(b.nbase + len(b.ext))
	b.ext = append(b.ext, s)
	b.extIx[s] = i
	return i
}

func (b *gbuild) node(id, name, kind uint32, typ NodeType, file uint32) *nodeRec {
	b.nodes = append(b.nodes, nodeRec{ID: id, Name: name, Kind: kind, Type: uint32(typ), File: file, Parent: 0})
	return &b.nodes[len(b.nodes)-1]
}

func (b *gbuild) edge(from, to, rel uint32, g Grade, file uint32, span pspan, ctx uint32) {
	b.edges = append(b.edges, edgeRec{From: from, To: to, Rel: rel, File: file, Ctx: ctx, Grade: uint32(g), Span: span})
}

// fileFacts adds one file's nodes and edges, as segmenter.specs does with strings. labels
// collects anchor display labels (anchor id -> label id).
func (b *gbuild) fileFacts(fs *fileState, ff *fileFacts, res [2]*fileRes, declared func(uint32) bool, labels map[uint32]uint32) {
	str := b.base.at
	p := str(fs.path)
	fid := b.intern(FileID(p))
	tier := fs.tier()
	fn := b.node(fid, b.intern(path.Base(p)), fs.kind, FileNode, fid)
	// A file node's signature is its order in a series, its doc the gaps its extractor left.
	fn.Sig, fn.Doc = fs.order, fs.gaps
	fn.Flags = nodeFlags(tier, fs.partial || fs.gaps != 0)
	src := func(id uint32) uint32 {
		if id != 0 && declared(id) {
			return id
		}
		return fid
	}
	contains := b.intern(RelContains)
	for i := range ff.decls {
		d := &ff.decls[i]
		n := b.node(d.sym, d.name, d.kind, SymbolNode, fid)
		n.Subkind, n.Vis, n.Sig, n.Doc, n.Parent = d.sub, d.vis, b.intern(ff.txt(d.sig)), b.intern(ff.txt(d.doc)), d.parent
		n.Span, n.Extent, n.Flags = d.span, d.extent, nodeFlags(d.tier, d.partial)
		b.edge(src(d.parent), d.sym, contains, d.tier.DefaultGrade(), fid, d.span, 0)
	}
	for i := range ff.refs {
		r := &ff.refs[i]
		from := src(r.from)
		g := r.grade
		if g == 0 {
			g = r.tier.DefaultGrade()
		}
		// A reference from a declaration to itself (a recursive call, a method calling itself
		// on another receiver) is a use: a rename edits it. Only a file naming itself is dropped.
		if from != fid || str(r.to) != FileID(p) {
			b.edge(from, r.to, r.rel, g, fid, r.span, r.ctx)
		}
	}
	for i := range ff.anchors {
		a := &ff.anchors[i]
		if a.id == 0 {
			continue
		}
		disp := str(a.label)
		if had, ok := labels[a.id]; ok {
			if pref := preferredAnchorLabel(str(had), disp); pref != str(had) {
				labels[a.id] = a.label
			}
		} else {
			labels[a.id] = a.label
		}
		ctx := uint32(0)
		if name := str(a.name); strings.TrimSpace(name) != disp {
			if w := strings.TrimSpace(name); w == name {
				ctx = a.name
			} else {
				ctx = b.intern(w)
			}
		}
		b.edge(src(a.from), a.id, a.rel, a.grade, fid, a.span, ctx)
	}
	for _, r := range res {
		list := r.edges
		for i := range list {
			e := &list[i]
			from := fid
			if e.from != 0 {
				from = e.from
			}
			b.edge(from, e.to, e.rel, e.grade, fid, e.span, e.ctx)
		}
	}
}

// staleUnits records the units of fs left out as read from other contents.
func (b *gbuild) staleUnits(fs *fileState) {
	for _, u := range fs.stale {
		b.stale = append(b.stale, b.intern(u), fs.path)
	}
}

// specs adds nodes and edges given as strings (a graph read back through its API).
func (b *gbuild) specs(nodes []nodeSpec, edges []edgeSpec, stale []StaleUnit) {
	file := func(p string) uint32 {
		if p == "" {
			return 0
		}
		return b.intern(FileID(p))
	}
	for _, n := range nodes {
		r := b.node(b.intern(n.ID), b.intern(n.Name), b.intern(string(n.Kind)), n.Type, file(n.File))
		r.Subkind, r.Vis, r.Sig, r.Doc = b.intern(n.Subkind), b.intern(n.Visibility), b.intern(n.Signature), b.intern(n.Doc)
		r.Parent, r.Span, r.Extent, r.Flags = b.intern(n.Parent), packSpan(n.Span), packSpan(n.Extent), nodeFlags(n.Tier, n.Partial)
	}
	for _, e := range edges {
		b.edge(b.intern(e.From), b.intern(e.To), b.intern(e.Rel), e.Grade, file(e.File), packSpan(e.Span), b.intern(e.Context))
	}
	for _, s := range stale {
		b.stale = append(b.stale, b.intern(s.Unit), b.intern(s.Path))
	}
}

// anchorNodes adds a node for every anchor with its label, in id order.
func (b *gbuild) anchorNodes(labels map[uint32]uint32) {
	ids := make([]uint32, 0, len(labels))
	for id := range labels {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(x, y uint32) int { return strings.Compare(b.str(x), b.str(y)) })
	for _, id := range ids {
		b.node(id, labels[id], b.intern(AnchorKindOf(b.str(id))), AnchorNode, 0)
	}
}

// finish links what was added into a Graph, as buildGraph defines it: nodes with one id
// merge (the first that is declared wins), endpoints, files and parents with no node get a
// bare one, edges equal but for grade keep the strongest, strings in string order.
func (b *gbuild) finish() *Graph {
	// One id per string: an added string the base also holds takes the base's id.
	canon := make([]uint32, len(b.ext))
	for i := range canon {
		canon[i] = uint32(b.nbase + i)
	}
	if len(b.ext) > 0 && b.lookup != nil {
		for j, s := range b.ext {
			if i, ok := b.lookup(s); ok && i != 0 && int(i) < b.nbase {
				canon[j] = i
			}
		}
	} else if len(b.ext) > 0 {
		for i := 1; i < b.nbase; i++ {
			if j, ok := b.extIx[b.base.at(uint32(i))]; ok {
				canon[int(j)-b.nbase] = uint32(i)
			}
		}
	}
	c := func(id uint32) uint32 {
		if int(id) >= b.nbase {
			return canon[int(id)-b.nbase]
		}
		return id
	}
	total := b.nbase + len(b.ext)
	// nodeOf: string id -> node index + 1, as nodes are added.
	nodeOf := make([]uint32, total, total+total/8)
	keep := b.nodes[:0]
	var dropped []uint32 // files and parents of nodes merged away: they get a node too
	for _, n := range b.nodes {
		n.ID, n.File, n.Parent = c(n.ID), c(n.File), c(n.Parent)
		if i := nodeOf[n.ID]; i != 0 {
			prev := &keep[i-1]
			if b.str(prev.Kind) == "" && b.str(n.Kind) != "" && n.Type == uint32(SymbolNode) {
				*prev, n = n, *prev
			}
			dropped = append(dropped, n.File, n.Parent)
			continue
		}
		keep = append(keep, n)
		nodeOf[n.ID] = uint32(len(keep))
	}
	b.nodes = keep
	ensure := func(id uint32) {
		if id == 0 || nodeOf[id] != 0 {
			return
		}
		s := bareSpec(b.str(id))
		file := uint32(0)
		if s.Type == FileNode {
			file = id
		}
		b.nodes = append(b.nodes, nodeRec{ID: id, Name: b.intern(s.Name), Type: uint32(s.Type), File: file})
		for int(id) >= len(nodeOf) {
			nodeOf = append(nodeOf, 0)
		}
		nodeOf[id] = uint32(len(b.nodes))
	}
	for i := range b.edges {
		e := &b.edges[i]
		e.From, e.To, e.File = c(e.From), c(e.To), c(e.File)
		ensure(e.From)
		ensure(e.To)
		ensure(e.File)
	}
	for i := 0; i < len(b.nodes); i++ {
		n := b.nodes[i]
		ensure(n.File)
		ensure(n.Parent)
	}
	for _, id := range dropped {
		ensure(id)
	}
	// Folded names, then every string a node or edge names, in string order.
	for i := range b.nodes {
		n := &b.nodes[i]
		n.Fold = n.Name
		if name := b.str(n.Name); strings.ContainsFunc(name, func(r rune) bool { return r >= 'A' && r <= 'Z' || r >= 0x80 }) {
			n.Fold = b.intern(Fold(name))
		}
	}
	total = b.nbase + len(b.ext)
	used := make([]bool, total)
	for i := range b.nodes {
		n := &b.nodes[i]
		for _, f := range [...]uint32{n.ID, n.Name, n.Fold, n.Kind, n.Subkind, n.Vis, n.Sig, n.Doc} {
			used[f] = true
		}
	}
	for i := range b.edges {
		used[b.edges[i].Rel], used[b.edges[i].Ctx] = true, true
	}
	for _, s := range b.stale {
		used[s] = true
	}
	used[0] = true
	order := make([]uint32, 0, len(b.nodes)*2)
	for i, u := range used {
		if u {
			order = append(order, uint32(i))
		}
	}
	used = nil
	slices.SortFunc(order, func(x, y uint32) int { return strings.Compare(b.str(x), b.str(y)) })
	perm := make([]uint32, total)
	g := &Graph{key: b.key, memo: newMemo()}
	size := 0
	for _, id := range order {
		size += len(b.str(id))
	}
	g.blob = make([]byte, 0, size)
	g.offs = make([]uint32, 1, len(order)+1)
	for k, id := range order {
		s := b.str(id)
		if k > 0 && s == b.str(order[k-1]) {
			perm[id] = uint32(len(g.offs) - 2)
			continue
		}
		perm[id] = uint32(len(g.offs) - 1)
		g.blob = append(g.blob, s...)
		g.offs = append(g.offs, uint32(len(g.blob)))
	}
	order = nil
	// Nodes in id order; string ids become string indices and node ids node indices.
	slices.SortFunc(b.nodes, func(x, y nodeRec) int { return cmp.Compare(perm[x.ID], perm[y.ID]) })
	for i := range b.nodes {
		nodeOf[b.nodes[i].ID] = uint32(i)
	}
	ref := func(id uint32) uint32 {
		if id == 0 {
			return none
		}
		return nodeOf[id]
	}
	for i := range b.nodes {
		n := &b.nodes[i]
		n.File, n.Parent = ref(n.File), ref(n.Parent)
		n.ID, n.Name, n.Fold, n.Kind = perm[n.ID], perm[n.Name], perm[n.Fold], perm[n.Kind]
		n.Subkind, n.Vis, n.Sig, n.Doc = perm[n.Subkind], perm[n.Vis], perm[n.Sig], perm[n.Doc]
	}
	for i := range b.edges {
		e := &b.edges[i]
		e.From, e.To, e.File = nodeOf[e.From], nodeOf[e.To], ref(e.File)
		e.Rel, e.Ctx = perm[e.Rel], perm[e.Ctx]
	}
	for i := range b.stale {
		b.stale[i] = perm[b.stale[i]]
	}
	g.nodes, g.stale = slices.Clip(b.nodes), b.stale
	nodeOf, perm = nil, nil
	ekey := func(r *edgeRec) [9]uint32 {
		return [9]uint32{r.From, r.To, r.Rel, r.File, r.Span[0], r.Span[1], r.Span[2], r.Span[3], r.Ctx}
	}
	slices.SortFunc(b.edges, func(a, b edgeRec) int {
		ka, kb := ekey(&a), ekey(&b)
		if c := slices.Compare(ka[:], kb[:]); c != 0 {
			return c
		}
		return cmp.Compare(a.Grade, b.Grade)
	})
	g.edges = slices.Clip(slices.CompactFunc(b.edges, func(a, b edgeRec) bool { return ekey(&a) == ekey(&b) }))
	b.nodes, b.edges, b.ext, b.extIx = nil, nil, nil, nil
	g.index2()
	g.summarize()
	return g
}

// buildGraph links specs into a Graph. Nodes with one id merge (the first that
// is declared wins); endpoints and files that have no spec get a bare node.
// Edges identical but for grade keep the strongest grade.
func buildGraph(key string, nodes []nodeSpec, edges []edgeSpec, stale []StaleUnit) *Graph {
	b := newGBuild(key, strView{})
	b.specs(nodes, edges, stale)
	return b.finish()
}
