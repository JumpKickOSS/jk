package graph

import (
	"cmp"
	"path"
	"slices"
	"sort"
	"strings"
	"sync"
	"unsafe"
)

// Node is one node of a [Graph].
type Node struct {
	ID   string
	Type NodeType
	// Name is a symbol's name as declared (or the last descriptor's name when
	// it is not declared in the workspace), an anchor's display name, a file's
	// base name.
	Name string
	// Kind is empty for a symbol no workspace file declares (a library symbol).
	Kind       DeclKind
	Subkind    string
	Visibility string
	Signature  string
	Doc        string
	// File is the declaring file's path, or the file's own path for a file node.
	File   string
	Span   Span
	Extent Span
	// Parent is the enclosing declaration's id.
	Parent string
	// Tier is the tier of a symbol's winning declaration (0 for a symbol no
	// workspace file declares); for a file, Exact when a current exact-tier
	// fragment covers it, Outline when only outline-tier fragments do, else
	// Syntactic.
	Tier Tier
	// Partial marks a file whose extractor stopped before reading all of it, and a symbol whose
	// uses may be missing from the facts ([Decl.Partial]).
	Partial bool
}

// Declared reports whether a workspace file declares the node (always true for
// files and anchors).
func (n Node) Declared() bool { return n.Type != SymbolNode || n.Kind != "" }

// Label is the short form an answer shows: a symbol's [Symbol.Display], an
// anchor's id, a file's path.
func (n Node) Label() string {
	switch n.Type {
	case SymbolNode:
		if s, err := ParseSymbol(n.ID); err == nil {
			return s.Display()
		}
		if _, local, ok := ParseLocalNodeID(n.ID); ok {
			if n.Name != "" {
				return n.Name
			}
			return "local " + local
		}
	case FileNode:
		return n.File
	}
	return n.ID
}

// Edge is one edge of a [Graph]: an occurrence (a reference at a span) or a
// relation between declarations.
type Edge struct {
	From  string
	To    string
	Rel   string
	Grade Grade
	// File and Span say where the edge was found; empty for one found nowhere
	// in particular (a binding the linker inferred).
	File    string
	Span    Span
	Context string
}

// StaleUnit is an exact fragment the linker did not use for one file, because
// it was read from other contents than the file's syntactic fragment.
type StaleUnit struct {
	Unit string
	Path string
}

const none = ^uint32(0)

// nodeRec and edgeRec hold only uint32 fields, so a snapshot section is the
// array's bytes (little-endian).
type nodeRec struct {
	ID, Name, Fold, Kind, Subkind, Vis, Sig, Doc uint32 // string indices
	Type                                         uint32
	File                                         uint32 // node index of the file, none
	Parent                                       uint32 // node index, none
	Span                                         [4]uint32
	Extent                                       [4]uint32
	Flags                                        uint32 // tier in bits 0-1, partial in bit 2
}

type edgeRec struct {
	From, To, Rel, File, Ctx, Grade uint32 // From, To, File: node indices; Rel, Ctx: strings
	Span                            [4]uint32
}

// A Graph is an immutable, linked code graph with the indices queries need.
// It is safe for concurrent use. Build one with a [Linker] or read one with
// [ReadSnapshot].
type Graph struct {
	key     string
	blob    []byte   // every string's bytes
	offs    []uint32 // string i is blob[offs[i]:offs[i+1]]; string 0 is ""
	nodes   []nodeRec
	edges   []edgeRec // sorted by From, To, Rel, File, Span
	outOff  []uint32  // edges[outOff[n]:outOff[n+1]] leave node n
	inOff   []uint32  // inIdx[inOff[n]:inOff[n+1]] arrive at node n
	inIdx   []uint32
	fileOff []uint32 // fileIdx[fileOff[n]:fileOff[n+1]] were found in file node n, by span
	fileIdx []uint32
	byName  []uint32 // node indices by folded name, then id
	stale   []uint32 // pairs of string indices: unit, path
	// File summaries (filesum.go): sumEnt[sumOff[k]:sumOff[k+1]] are file node sumNode[k]'s
	// entries, kind<<sumShift | name; name i is sumBlob[sumOffs[i]:sumOffs[i+1]].
	sumNode []uint32
	sumOff  []uint32
	sumEnt  []uint32
	sumOffs []uint32
	sumBlob []byte
	backing []byte // a snapshot's bytes, kept alive
	sum     uint32 // the checksum of the snapshot it was read from (hasSum), which a delta names
	hasSum  bool
	file    string   // the file a linker built it in (Linker.BuildOnDisk)
	mapped  *mapping // set when backing is a mapped file: strings leave the graph as copies
	lk      uint64   // the id of the linker that built it, and at which epoch (Linker.AdoptBase)
	epoch   uint64
	ov      *overlay // files changed since this base was built; nil for a plain graph
	memo    *graphMemo
	unread  []UnreadFile
	noBuild map[string]bool
	// apart reports that the code of two files is never in one program ([Graph.WithApart]); nil: not known.
	apart func(a, b string) bool
	// aside finds the source files outside the graph that write a declaration ([Graph.WithAside]).
	aside func(ids []string) []string
	// elsewhere finds uses in the files no extractor reads ([Graph.WithElsewhere]).
	elsewhere Elsewhere
}

// UnreadFile is a file an extractor would read that the graph has no facts for, because the
// walk that fed it skipped the file, and why ("over the size bound", "ignored by .gitignore, but
// a build compiles it").
// A Path ending in "/" is a directory the walk did not look inside: any file may be there.
type UnreadFile struct {
	Path, Reason string
	// Schemes, when set, are the symbol schemes whose uses the file can hold whatever its
	// extension (a source of another language compiled with them): an answer about a symbol of
	// one of them counts the file as unread.
	Schemes []string
	// Unsearched: no answer searched the file, and no code extractor would read it, so it does
	// not count against an answer's completeness about code: a text file of a kind no extractor
	// claims, or one over the size bound that only a file-format extractor would read. Counted as
	// [Coverage.Unsearched], not Unread.
	Unsearched bool
}

// UnreadOf is the unread entry of the file at p, if the walk left it unread.
func (g *Graph) UnreadOf(p string) (UnreadFile, bool) {
	for _, u := range g.unread {
		if u.Path == p {
			return u, true
		}
	}
	return UnreadFile{}, false
}

// WithUnread is g with files that were skipped, sharing g's indices: answers count them against
// their coverage ([Coverage.Unread]).
func (g *Graph) WithUnread(files []UnreadFile) *Graph {
	if len(files) == 0 && len(g.unread) == 0 {
		return g
	}
	c := *g
	c.unread = slices.Clone(files)
	return &c
}

// Unread is the files the graph holds no facts for because the walk skipped them.
func (g *Graph) Unread() []UnreadFile { return g.unread }

// WithNoBuild is g with the code files no build compiles (outside every source root of their
// member, as its pack named them), sharing g's indices: their syntactic facts are all they will
// ever have, so answers count them as [Coverage.NoBuild], not against completeness. files is
// not copied: the caller hands it over.
func (g *Graph) WithNoBuild(files map[string]bool) *Graph {
	if len(files) == 0 && len(g.noBuild) == 0 {
		return g
	}
	c := *g
	c.noBuild = files
	return &c
}

// WithApart is g with what tells whether the code of two files (workspace-relative paths) is never in
// one program, sharing g's indices: a use by name in one is then none of a declaration in the other.
func (g *Graph) WithApart(apart func(a, b string) bool) *Graph {
	c := *g
	c.apart = apart
	return &c
}

// WithAside is g with what finds the source files no build compiles, and so no graph holds, that
// write one of the declarations ids (a directory a build passes over), sharing g's indices.
func (g *Graph) WithAside(aside func(ids []string) []string) *Graph {
	c := *g
	c.aside = aside
	return &c
}

// Aside are the source files outside the graph that write one of the declarations ids and that
// no build compiles; their text is read now.
func (g *Graph) Aside(ids []string) []string {
	if g.aside == nil {
		return nil
	}
	return g.aside(ids)
}

// NoBuild reports whether p (workspace-relative, slash-separated) is a code file no build compiles.
func (g *Graph) NoBuild(p string) bool { return g.noBuild[p] }

// graphMemo holds values derived from one graph's contents ([Graph.Memo]), shared by every graph
// with the same contents: the copies WithUnread and WithNoBuild make, and a mapped file standing
// in for the graph it was written from ([Graph.StandIn]).
type graphMemo struct {
	mu sync.Mutex
	m  map[string]*memoEntry
}

// memoEntry is one key's value; done is closed once it is computed.
type memoEntry struct {
	done chan struct{}
	v    any
	ok   bool // computed (false after a compute that panicked: the next call computes again)
}

func newMemo() *graphMemo { return &graphMemo{m: map[string]*memoEntry{}} }

// memoOf is g's memo, or a new one when g has none.
func memoOf(g *Graph) *graphMemo {
	if g.memo == nil {
		return newMemo()
	}
	return g.memo
}

// Memo is the value computed for key on this graph's contents, computing it once: an index a
// query builds over the whole graph (every file's schemes, say) is paid once per contents, not per
// question, nor again on the mapped file that stands in for the graph once it is written. A call
// while another computes the same key waits for its value; compute runs with no lock held. The
// value outlives this graph (a stand-in keeps it): it must hold none of the graph's strings or
// arrays, only copies.
func (g *Graph) Memo(key string, compute func() any) any {
	if g.memo == nil {
		return compute()
	}
	for {
		g.memo.mu.Lock()
		e, ok := g.memo.m[key]
		if !ok {
			e = &memoEntry{done: make(chan struct{})}
			g.memo.m[key] = e
			g.memo.mu.Unlock()
			return g.memo.compute(key, e, compute)
		}
		g.memo.mu.Unlock()
		<-e.done
		if e.ok {
			return e.v
		}
	}
}

// compute fills e, the entry for key this call made; a panic leaves the key to the next call.
func (m *graphMemo) compute(key string, e *memoEntry, compute func() any) any {
	defer func() {
		if !e.ok {
			m.mu.Lock()
			delete(m.m, key)
			m.mu.Unlock()
		}
		close(e.done)
	}()
	e.v = compute()
	e.ok = true
	return e.v
}

func (g *Graph) str(i uint32) string {
	a, b := g.offs[i], g.offs[i+1]
	if a == b {
		return ""
	}
	return unsafe.String(&g.blob[a], int(b-a))
}

// out is string i for a caller to keep: a copy when the graph's bytes are a mapped file, which
// is unmapped once the graph is unreachable.
func (g *Graph) out(i uint32) string {
	if g.mapped != nil {
		return strings.Clone(g.str(i))
	}
	return g.str(i)
}

// Key is what the graph was built from, as its builder recorded it.
func (g *Graph) Key() string { return g.key }

// Size is the number of nodes and edges.
func (g *Graph) Size() (nodes, edges int) {
	if o := g.ov; o != nil {
		return len(g.nodes) - len(o.shadowFolds) + len(o.live), len(g.edges) - o.hiddenEdges + len(o.seg.edges)
	}
	return len(g.nodes), len(g.edges)
}

// Stale lists the exact fragments the linker left out.
func (g *Graph) Stale() []StaleUnit {
	if g.ov != nil {
		return g.ov.seg.Stale()
	}
	out := make([]StaleUnit, 0, len(g.stale)/2)
	for i := 0; i+1 < len(g.stale); i += 2 {
		out = append(out, StaleUnit{Unit: g.out(g.stale[i]), Path: g.out(g.stale[i+1])})
	}
	return out
}

func (g *Graph) index(id string) (uint32, bool) {
	i := sort.Search(len(g.nodes), func(i int) bool { return g.str(g.nodes[i].ID) >= id })
	if i < len(g.nodes) && g.str(g.nodes[i].ID) == id {
		return uint32(i), true
	}
	return 0, false
}

func (g *Graph) node(i uint32) Node {
	n := g.nodeNoDoc(i)
	n.Doc = g.out(g.nodes[i].Doc)
	return n
}

// nodeNoDoc is node i but its Doc, most of a documented node's bytes.
func (g *Graph) nodeNoDoc(i uint32) Node {
	r := &g.nodes[i]
	n := Node{
		ID: g.out(r.ID), Type: NodeType(r.Type), Name: g.out(r.Name), Kind: DeclKind(g.out(r.Kind)),
		Subkind: g.out(r.Subkind), Visibility: g.out(r.Vis), Signature: g.out(r.Sig),
		Span: unpackSpan(r.Span), Extent: unpackSpan(r.Extent),
		Tier: Tier(r.Flags & 3), Partial: r.Flags&4 != 0,
	}
	if r.File != none {
		n.File, _ = PathOfFileID(g.out(g.nodes[r.File].ID))
	}
	if r.Parent != none {
		n.Parent = g.out(g.nodes[r.Parent].ID)
	}
	return n
}

func (g *Graph) edge(i uint32) Edge {
	r := &g.edges[i]
	e := Edge{
		From: g.out(g.nodes[r.From].ID), To: g.out(g.nodes[r.To].ID), Rel: g.out(r.Rel),
		Grade: Grade(r.Grade), Span: unpackSpan(r.Span), Context: g.out(r.Ctx),
	}
	if r.File != none {
		e.File, _ = PathOfFileID(g.out(g.nodes[r.File].ID))
	}
	return e
}

// Node is the node with id.
func (g *Graph) Node(id string) (Node, bool) {
	if g.ov != nil {
		if j, ok := g.ov.version(id); ok {
			return g.ov.seg.node(j), g.ov.seg.nodes[j].Flags&flagGone == 0
		}
	}
	i, ok := g.index(id)
	if !ok {
		return Node{}, false
	}
	return g.node(i), true
}

// Has reports whether the graph has a node with id.
func (g *Graph) Has(id string) bool { _, ok := g.Node(id); return ok }

// Fold is how names are compared by [Graph.Find] and [Graph.Prefix].
func Fold(name string) string { return strings.ToLower(name) }

func (g *Graph) nameRange(prefix string, exact bool) (lo, hi int) {
	f := Fold(prefix)
	lo = sort.Search(len(g.byName), func(i int) bool { return g.str(g.nodes[g.byName[i]].Fold) >= f })
	hi = lo
	for hi < len(g.byName) {
		s := g.str(g.nodes[g.byName[hi]].Fold)
		if exact && s != f || !exact && !strings.HasPrefix(s, f) {
			break
		}
		hi++
	}
	return lo, hi
}

// Find is up to limit nodes named name (folded), and how many there are.
// limit <= 0 means all.
func (g *Graph) Find(name string, limit int) ([]Node, int) {
	if g.ov != nil {
		return g.ovNames(name, true, limit)
	}
	lo, hi := g.nameRange(name, true)
	return g.nodeRange(lo, hi, limit), hi - lo
}

// Prefix is up to limit nodes whose folded name starts with prefix, in name
// order, and how many there are.
func (g *Graph) Prefix(prefix string, limit int) ([]Node, int) {
	if g.ov != nil {
		return g.ovNames(prefix, false, limit)
	}
	lo, hi := g.nameRange(prefix, false)
	return g.nodeRange(lo, hi, limit), hi - lo
}

func (g *Graph) nodeRange(lo, hi, limit int) []Node {
	if limit > 0 && hi-lo > limit {
		hi = lo + limit
	}
	out := make([]Node, 0, hi-lo)
	for _, i := range g.byName[lo:hi] {
		out = append(out, g.node(i))
	}
	return out
}

func relFilter(rels []string) func(string) bool {
	if len(rels) == 0 {
		return func(string) bool { return true }
	}
	return func(r string) bool { return slices.Contains(rels, r) }
}

// Outgoing is every edge leaving id with one of rels (any when none).
func (g *Graph) Outgoing(id string, rels ...string) []Edge {
	if g.ov != nil {
		return g.ovOutgoing(id, relFilter(rels))
	}
	i, ok := g.index(id)
	if !ok {
		return nil
	}
	keep := relFilter(rels)
	var out []Edge
	for e := g.outOff[i]; e < g.outOff[i+1]; e++ {
		if keep(g.str(g.edges[e].Rel)) {
			out = append(out, g.edge(e))
		}
	}
	return out
}

// Incoming is every edge arriving at id with one of rels (any when none), by
// file and span.
func (g *Graph) Incoming(id string, rels ...string) []Edge {
	if g.ov != nil {
		return g.ovIncoming(id, relFilter(rels))
	}
	i, ok := g.index(id)
	if !ok {
		return nil
	}
	keep := relFilter(rels)
	var out []Edge
	for _, e := range g.inIdx[g.inOff[i]:g.inOff[i+1]] {
		if keep(g.str(g.edges[e].Rel)) {
			out = append(out, g.edge(e))
		}
	}
	return out
}

// Occurrences is every edge arriving at id except its containment and those that
// are no use of it ([RelSatisfies], [RelMayUse], [RelAlias]): its references, calls, reads,
// writes, imports, overrides and anchor uses.
func (g *Graph) Occurrences(id string) []Edge {
	var out []Edge
	for _, e := range g.Incoming(id) {
		if e.Rel != RelContains && e.Rel != RelSatisfies && e.Rel != RelMayUse && e.Rel != RelAlias {
			out = append(out, e)
		}
	}
	return out
}

// Callers is every call edge arriving at id; each From is the calling
// declaration (or file).
func (g *Graph) Callers(id string) []Edge { return g.Incoming(id, RelCall) }

// Callees is every call edge leaving id.
func (g *Graph) Callees(id string) []Edge { return g.Outgoing(id, RelCall) }

// Implementations is every type implementing or inheriting id and every
// method overriding it.
func (g *Graph) Implementations(id string) []Edge {
	return g.Incoming(id, RelImplements, RelInherits, RelOverrides)
}

// Supertypes is what id implements, inherits or overrides.
func (g *Graph) Supertypes(id string) []Edge {
	return g.Outgoing(id, RelImplements, RelInherits, RelOverrides)
}

// Members is every declaration directly inside id.
func (g *Graph) Members(id string) []Node {
	var out []Node
	for _, e := range g.Outgoing(id, RelContains) {
		if n, ok := g.Node(e.To); ok && n.Parent == id {
			out = append(out, n)
		}
	}
	return out
}

// FileEdges is every edge found in the file at p, by span.
func (g *Graph) FileEdges(p string) []Edge {
	if g.ov != nil {
		if es, ok := g.ovFileEdges(p); ok {
			return es
		}
	}
	i, ok := g.index(FileID(p))
	if !ok {
		return nil
	}
	out := make([]Edge, 0, g.fileOff[i+1]-g.fileOff[i])
	for _, e := range g.fileIdx[g.fileOff[i]:g.fileOff[i+1]] {
		out = append(out, g.edge(e))
	}
	return out
}

// FileDecls is every declaration in the file at p, by span.
func (g *Graph) FileDecls(p string) []Node {
	var out []Node
	for _, e := range g.FileEdges(p) {
		if e.Rel != RelContains {
			continue
		}
		if n, ok := g.Node(e.To); ok && n.File == p && n.Span == e.Span {
			out = append(out, n)
		}
	}
	return out
}

// FileAnchors is every anchor edge found in the file at p, by span.
func (g *Graph) FileAnchors(p string) []Edge {
	var out []Edge
	for _, e := range g.FileEdges(p) {
		if TypeOf(e.To) == AnchorNode {
			out = append(out, e)
		}
	}
	return out
}

// Direction selects edges by which end a node is on.
type Direction uint8

const (
	Out Direction = 1 << iota
	In
	Both = Out | In
)

// Neighbors is every edge at id in dir with one of rels (any when none):
// leaving edges first.
func (g *Graph) Neighbors(id string, dir Direction, rels ...string) []Edge {
	var out []Edge
	if dir&Out != 0 {
		out = append(out, g.Outgoing(id, rels...)...)
	}
	if dir&In != 0 {
		out = append(out, g.Incoming(id, rels...)...)
	}
	return out
}

// PathOptions shape [Graph.ShortestPath].
type PathOptions struct {
	// Undirected follows edges against their direction too.
	Undirected bool
	// MaxHops caps the path's length; 0 means 8.
	MaxHops int
	// Rels limits the edges followed (any when empty).
	Rels []string
	// SkipContains leaves containment edges out.
	SkipContains bool
}

// ShortestPath is the edges of a shortest path from one node to another, by
// breadth-first search, and false when none is within MaxHops. Ties go to the
// edge first in the graph's order, so the answer is deterministic.
func (g *Graph) ShortestPath(from, to string, opt PathOptions) ([]Edge, bool) {
	if g.ov != nil {
		return g.ovShortestPath(from, to, opt)
	}
	src, ok1 := g.index(from)
	dst, ok2 := g.index(to)
	if !ok1 || !ok2 {
		return nil, false
	}
	if src == dst {
		return []Edge{}, true
	}
	maxHops := opt.MaxHops
	if maxHops <= 0 {
		maxHops = 8
	}
	keep := relFilter(opt.Rels)
	follow := func(e uint32) bool {
		r := g.str(g.edges[e].Rel)
		return keep(r) && !(opt.SkipContains && r == RelContains)
	}
	via := map[uint32]uint32{src: none} // node -> edge that reached it
	frontier := []uint32{src}
	for hop := 0; hop < maxHops && len(frontier) > 0; hop++ {
		var next []uint32
		for _, n := range frontier {
			visit := func(e, other uint32) bool {
				if _, seen := via[other]; seen || !follow(e) {
					return false
				}
				via[other] = e
				next = append(next, other)
				return other == dst
			}
			for e := g.outOff[n]; e < g.outOff[n+1]; e++ {
				if visit(e, g.edges[e].To) {
					return g.pathTo(via, dst), true
				}
			}
			if opt.Undirected {
				for _, e := range g.inIdx[g.inOff[n]:g.inOff[n+1]] {
					if visit(e, g.edges[e].From) {
						return g.pathTo(via, dst), true
					}
				}
			}
		}
		frontier = next
	}
	return nil, false
}

func (g *Graph) pathTo(via map[uint32]uint32, dst uint32) []Edge {
	var rev []Edge
	for n := dst; via[n] != none; {
		e := via[n]
		rev = append(rev, g.edge(e))
		if g.edges[e].To == n {
			n = g.edges[e].From
		} else {
			n = g.edges[e].To
		}
	}
	slices.Reverse(rev)
	return rev
}

// Reach is every node reachable from id over edges with one of rels in dir,
// within maxHops, with its hop count; id itself is left out.
func (g *Graph) Reach(id string, dir Direction, maxHops int, rels ...string) map[string]int {
	if g.ov != nil {
		return g.ovReach(id, dir, maxHops, relFilter(rels))
	}
	start, ok := g.index(id)
	if !ok {
		return nil
	}
	keep := relFilter(rels)
	dist := map[uint32]int{start: 0}
	frontier := []uint32{start}
	for hop := 1; hop <= maxHops && len(frontier) > 0; hop++ {
		var next []uint32
		add := func(e, other uint32) {
			if _, seen := dist[other]; !seen && keep(g.str(g.edges[e].Rel)) {
				dist[other] = hop
				next = append(next, other)
			}
		}
		for _, n := range frontier {
			if dir&Out != 0 {
				for e := g.outOff[n]; e < g.outOff[n+1]; e++ {
					add(e, g.edges[e].To)
				}
			}
			if dir&In != 0 {
				for _, e := range g.inIdx[g.inOff[n]:g.inOff[n+1]] {
					add(e, g.edges[e].From)
				}
			}
		}
		frontier = next
	}
	out := make(map[string]int, len(dist)-1)
	for n, d := range dist {
		if n != start {
			out[g.out(g.nodes[n].ID)] = d
		}
	}
	return out
}

// Nodes calls yield for every node in id order until it returns false.
func (g *Graph) Nodes(yield func(Node) bool) {
	if g.ov != nil {
		g.ovNodes(yield)
		return
	}
	for i := range g.nodes {
		if !yield(g.node(uint32(i))) {
			return
		}
	}
}

// Edges calls yield for every edge in the graph's order until it returns false.
func (g *Graph) Edges(yield func(Edge) bool) {
	if g.ov != nil {
		g.ovEdges(yield)
		return
	}
	for i := range g.edges {
		if !yield(g.edge(uint32(i))) {
			return
		}
	}
}

func packSpan(s Span) [4]uint32 {
	return [4]uint32{uint32(max(s.Start.Line, 0)), uint32(max(s.Start.Col, 0)), uint32(max(s.End.Line, 0)), uint32(max(s.End.Col, 0))}
}

func unpackSpan(p [4]uint32) Span {
	return Span{Start: Pos{int(p[0]), int(p[1])}, End: Pos{int(p[2]), int(p[3])}}
}

// nodeSpec and edgeSpec are what the linker hands buildGraph.
type nodeSpec struct {
	ID         string
	Type       NodeType
	Name       string
	Kind       DeclKind
	Subkind    string
	Visibility string
	Signature  string
	Doc        string
	File       string // path
	Parent     string
	Span       Span
	Extent     Span
	Tier       Tier
	Partial    bool
}

type edgeSpec struct {
	From, To string
	Rel      string
	Grade    Grade
	File     string // path, "" for none
	Span     Span
	Context  string
}

// index2 derives the adjacency, file and name indices from nodes and edges.
func (g *Graph) index2() {
	n := len(g.nodes)
	g.outOff = make([]uint32, n+1)
	g.inOff = make([]uint32, n+1)
	g.fileOff = make([]uint32, n+1)
	for _, e := range g.edges {
		g.outOff[e.From+1]++
		g.inOff[e.To+1]++
		if e.File != none {
			g.fileOff[e.File+1]++
		}
	}
	for i := 0; i < n; i++ {
		g.outOff[i+1] += g.outOff[i]
		g.inOff[i+1] += g.inOff[i]
		g.fileOff[i+1] += g.fileOff[i]
	}
	g.inIdx = make([]uint32, len(g.edges))
	g.fileIdx = make([]uint32, g.fileOff[n])
	inFill := slices.Clone(g.inOff[:n])
	fileFill := slices.Clone(g.fileOff[:n])
	for i, e := range g.edges {
		g.inIdx[inFill[e.To]] = uint32(i)
		inFill[e.To]++
		if e.File != none {
			g.fileIdx[fileFill[e.File]] = uint32(i)
			fileFill[e.File]++
		}
	}
	bySite := func(a, b uint32) int {
		ea, eb := &g.edges[a], &g.edges[b]
		return cmp.Or(cmp.Compare(ea.File, eb.File), slices.Compare(ea.Span[:], eb.Span[:]), cmp.Compare(a, b))
	}
	for i := 0; i < n; i++ {
		slices.SortFunc(g.inIdx[g.inOff[i]:g.inOff[i+1]], bySite)
		slices.SortFunc(g.fileIdx[g.fileOff[i]:g.fileOff[i+1]], bySite)
	}
	g.byName = make([]uint32, n)
	for i := range g.byName {
		g.byName[i] = uint32(i)
	}
	slices.SortFunc(g.byName, func(a, b uint32) int {
		return cmp.Or(strings.Compare(g.str(g.nodes[a].Fold), g.str(g.nodes[b].Fold)), cmp.Compare(a, b))
	})
}

func nodeFlags(t Tier, partial bool) uint32 {
	f := uint32(t) & 3
	if partial {
		f |= 4
	}
	return f
}

// bareSpec is the node of an id nothing declares: an edge's endpoint, a
// declaration's parent.
func bareSpec(id string) nodeSpec {
	n := nodeSpec{ID: id, Type: TypeOf(id)}
	switch n.Type {
	case FileNode:
		n.File, _ = PathOfFileID(id)
		n.Name = path.Base(n.File)
	case SymbolNode:
		if s, err := ParseSymbol(id); err == nil {
			n.Name = s.Name()
		}
	default:
		n.Name = id
	}
	return n
}

// IDPrefix calls yield for every node whose id starts with prefix, in id
// order, until it returns false: every file ("file:"), every anchor of a kind
// ("env:"), every symbol of a scheme ("go ").
func (g *Graph) IDPrefix(prefix string, yield func(Node) bool) {
	lo := sort.Search(len(g.nodes), func(i int) bool { return g.str(g.nodes[i].ID) >= prefix })
	if g.ov != nil {
		g.ovIDPrefix(lo, prefix, yield)
		return
	}
	for i := lo; i < len(g.nodes) && strings.HasPrefix(g.str(g.nodes[i].ID), prefix); i++ {
		if !yield(g.node(uint32(i))) {
			return
		}
	}
}
