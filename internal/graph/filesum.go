package graph

import (
	"errors"
	"slices"
	"sort"
	"strings"
	"unsafe"
)

// A graph's file summaries: per file node, the symbol schemes and packages ([PackageOf]) its
// edges name. They are derived once, when a graph is built in the heap (from its own arrays), and
// written with the snapshot; the on-disk merges carry them over from the segments and the overlay.
// So a question that needs every file's schemes (an answer's coverage) reads a few words a file,
// not every file's edges and the ids they name, scattered over a mapped base.
//
// A summary entry is kind<<sumShift | name: name indexes the graph's summary names, its own small
// string table (sorted, distinct; not the graph's strings, so the merges need not touch those).

// SummaryKind is what a summary name is to its file.
type SummaryKind uint8

const (
	// DeclScheme is the scheme of a symbol the file declares (a [RelContains] edge).
	DeclScheme SummaryKind = iota
	// RefScheme is the scheme of a symbol the file refers to by any other edge ("local" left out).
	RefScheme
	// OwnPackage is the package of a symbol the file declares.
	OwnPackage
	// UsedPackage is the package of a symbol the file refers to by a grounded edge (bound or
	// declared): a name the linker matched is a lead, not a use (an answer's coverage counts the
	// packages that can use a target's by it, and a method call the checker could not type, matched
	// by name into a module the file cannot import, made a whole module count).
	UsedPackage
)

const (
	sumShift = 30
	sumMask  = 1<<sumShift - 1
)

// FileSummary is one file node, as [Graph.FileSummaries] yields it. Its strings and slices are
// valid during the call only.
type FileSummary struct {
	Path    string
	Kind    DeclKind
	Tier    Tier
	Partial bool
	// Names: per kind, in the order the file's edges (by site) first name them.
	Names [4][]string
}

// PackageOf is a symbol id's package ("<scheme> <manager> <name>"); "" for a local symbol and
// for one whose package is not named ("." in place of the name: an unresolved import).
func PackageOf(id string) string {
	sc, rest, ok := strings.Cut(id, " ")
	if !ok || sc == "local" {
		return ""
	}
	mgr, rest, ok := strings.Cut(rest, " ")
	if !ok {
		return ""
	}
	name, _, ok := strings.Cut(rest, " ")
	if !ok || name == "." || name == "" {
		return ""
	}
	return id[:len(sc)+1+len(mgr)+1+len(name)]
}

// summarize derives g's file summaries from its arrays: a graph built in the heap (gbuild).
func (g *Graph) summarize() {
	names := map[string]uint32{}
	var list []string
	var stamp []int32 // per name and kind, the last file (+1) that has the entry
	id := func(s string) uint32 {
		if k, ok := names[s]; ok {
			return k
		}
		k := uint32(len(list))
		names[s] = k
		list = append(list, s)
		stamp = append(stamp, 0, 0, 0, 0)
		return k
	}
	// Per target node, its scheme's and package's ids (+1; 0: none), filled as first met; local:
	// the scheme is "local".
	type named struct {
		sc, pkg uint32
		local   bool
	}
	const unset = ^uint32(0)
	seen := make([]named, len(g.nodes))
	for i := range seen {
		seen[i].sc = unset
	}
	contains := ^uint32(0)
	if k, ok := g.strIndex(RelContains); ok {
		contains = k
	}
	g.sumNode, g.sumOff, g.sumEnt = nil, []uint32{0}, nil
	for f := range g.nodes {
		es := g.fileIdx[g.fileOff[f]:g.fileOff[f+1]]
		if len(es) == 0 {
			continue
		}
		start := len(g.sumEnt)
		mark := int32(f) + 1
		add := func(kind SummaryKind, k uint32) {
			if s := &stamp[k*4+uint32(kind)]; *s != mark {
				*s = mark
				g.sumEnt = append(g.sumEnt, uint32(kind)<<sumShift|k)
			}
		}
		for _, e := range es {
			r := &g.edges[e]
			t := &seen[r.To]
			if t.sc == unset {
				*t = named{}
				to := g.str(g.nodes[r.To].ID)
				if TypeOf(to) == SymbolNode {
					if sc, _, ok := strings.Cut(to, " "); ok {
						t.sc, t.local = id(sc)+1, sc == "local"
					}
					if p := PackageOf(to); p != "" {
						t.pkg = id(p) + 1
					}
				}
			}
			if t.sc == 0 {
				continue // not a symbol, or no scheme
			}
			if r.Rel == contains {
				add(DeclScheme, t.sc-1)
				if t.pkg != 0 {
					add(OwnPackage, t.pkg-1)
				}
				continue
			}
			if !t.local {
				add(RefScheme, t.sc-1)
			}
			if t.pkg != 0 && Grade(r.Grade).Grounded() {
				add(UsedPackage, t.pkg-1)
			}
		}
		if len(g.sumEnt) > start {
			g.sumNode = append(g.sumNode, uint32(f))
			g.sumOff = append(g.sumOff, uint32(len(g.sumEnt)))
		}
	}
	// The names its entries use, sorted: every graph with the same summaries has the same table.
	used := make([]bool, len(list))
	for _, ent := range g.sumEnt {
		used[ent&sumMask] = true
	}
	order := make([]uint32, 0, len(list))
	for k, u := range used {
		if u {
			order = append(order, uint32(k))
		}
	}
	slices.SortFunc(order, func(a, b uint32) int { return strings.Compare(list[a], list[b]) })
	perm := make([]uint32, len(list))
	g.sumOffs = make([]uint32, 1, len(order)+1)
	g.sumBlob = nil
	for k, o := range order {
		perm[o] = uint32(k)
		g.sumBlob = append(g.sumBlob, list[o]...)
		g.sumOffs = append(g.sumOffs, uint32(len(g.sumBlob)))
	}
	for i, ent := range g.sumEnt {
		g.sumEnt[i] = ent&^sumMask | perm[ent&sumMask]
	}
	g.sumNode, g.sumOff, g.sumEnt = slices.Clip(g.sumNode), slices.Clip(g.sumOff), slices.Clip(g.sumEnt)
}

// emptySummaries are a graph's summaries when it has none.
func (g *Graph) emptySummaries() {
	g.sumNode, g.sumOff, g.sumEnt, g.sumOffs, g.sumBlob = nil, []uint32{0}, nil, []uint32{0}, nil
}

// sumName is summary name k.
func (g *Graph) sumName(k uint32) string {
	a, b := g.sumOffs[k], g.sumOffs[k+1]
	if a == b {
		return ""
	}
	return unsafe.String(&g.sumBlob[a], int(b-a))
}

// summaryAt is node i's summary entries (none when it has none).
func (g *Graph) summaryAt(i uint32) []uint32 {
	k, ok := slices.BinarySearch(g.sumNode, i)
	if !ok {
		return nil
	}
	return g.sumEnt[g.sumOff[k]:g.sumOff[k+1]]
}

// fileEntries is the summary of the file at p where FileEdges reads its edges: an overlay's
// changed file from the overlay's segment, any other from the base; and the graph that holds it.
func (g *Graph) fileEntries(p string) (*Graph, []uint32) {
	if g.ov != nil {
		if j, ok := g.ov.changedFile(p); ok {
			return g.ov.seg, g.ov.seg.summaryAt(j)
		}
	}
	i, ok := g.index(FileID(p))
	if !ok {
		return g, nil
	}
	return g, g.summaryAt(i)
}

// FileSummaries calls yield with every file node in id order and what its edges name, until yield
// returns false. It reads the file nodes and the summaries, not the files' edges: on a mapped
// graph, some words a file in order.
func (g *Graph) FileSummaries(yield func(FileSummary) bool) {
	const prefix = "file:"
	var fs FileSummary
	var bufs [4][]string
	emit := func(src *Graph, ents []uint32, id string, kind DeclKind, flags uint32) bool {
		for k := range bufs {
			bufs[k] = bufs[k][:0]
		}
		for _, ent := range ents {
			k := ent >> sumShift
			bufs[k] = append(bufs[k], src.sumName(ent&sumMask))
		}
		fs.Path, _ = PathOfFileID(id)
		fs.Kind, fs.Tier, fs.Partial = kind, Tier(flags&3), flags&4 != 0
		for k := range bufs {
			fs.Names[k] = bufs[k]
		}
		return yield(fs)
	}
	lo := sort.Search(len(g.nodes), func(i int) bool { return g.str(g.nodes[i].ID) >= prefix })
	if g.ov == nil {
		k, _ := slices.BinarySearch(g.sumNode, uint32(lo))
		for i := lo; i < len(g.nodes); i++ {
			id := g.str(g.nodes[i].ID)
			if !strings.HasPrefix(id, prefix) {
				return
			}
			for k < len(g.sumNode) && g.sumNode[k] < uint32(i) {
				k++
			}
			var ents []uint32
			if k < len(g.sumNode) && g.sumNode[k] == uint32(i) {
				ents = g.sumEnt[g.sumOff[k]:g.sumOff[k+1]]
			}
			r := &g.nodes[i]
			if !emit(g, ents, id, DeclKind(g.str(r.Kind)), r.Flags) {
				return
			}
		}
		return
	}
	o, s := g.ov, g.ov.seg
	j := sort.Search(len(o.live), func(k int) bool { return s.str(s.nodes[o.live[k]].ID) >= prefix })
	g.ovIndicesFrom(lo, j, func(id string) bool { return strings.HasPrefix(id, prefix) }, func(inSeg bool, i uint32) bool {
		src := g
		if inSeg {
			src = s
		}
		r := &src.nodes[i]
		id := src.str(r.ID)
		p, _ := PathOfFileID(id)
		from, ents := g.fileEntries(p)
		return emit(from, ents, id, DeclKind(src.str(r.Kind)), r.Flags)
	})
}

// sumSection is the summaries of a graph written from parts (the union's segments; a base and the
// overlay over it), gathered as each new file node's entries in the part that holds them.
type sumSection struct {
	nodes []uint32
	srcs  []*Graph
	ents  [][]uint32
}

// add records new file node k's entries, held by src (nothing when there are none).
func (ss *sumSection) add(k uint32, src *Graph, ents []uint32) {
	if len(ents) == 0 {
		return
	}
	ss.nodes = append(ss.nodes, k)
	ss.srcs = append(ss.srcs, src)
	ss.ents = append(ss.ents, ents)
}

// sort orders the nodes added out of order.
func (ss *sumSection) sort() {
	ix := make([]int, len(ss.nodes))
	for i := range ix {
		ix[i] = i
	}
	slices.SortFunc(ix, func(a, b int) int { return int(ss.nodes[a]) - int(ss.nodes[b]) })
	nodes, srcs, ents := make([]uint32, len(ix)), make([]*Graph, len(ix)), make([][]uint32, len(ix))
	for i, k := range ix {
		nodes[i], srcs[i], ents[i] = ss.nodes[k], ss.srcs[k], ss.ents[k]
	}
	ss.nodes, ss.srcs, ss.ents = nodes, srcs, ents
}

// write writes the section as WriteSnapshot writes a graph's: the names the entries use, sorted
// and distinct, then the nodes (ascending), offsets and entries.
func (ss *sumSection) write(sw *snapWriter) {
	ix := map[string]uint32{}
	var list []string
	for i, ents := range ss.ents {
		for _, ent := range ents {
			s := ss.srcs[i].sumName(ent & sumMask)
			if _, ok := ix[s]; !ok {
				ix[s] = 0
				list = append(list, strings.Clone(s))
			}
		}
	}
	slices.Sort(list)
	offs := make([]uint32, 1, len(list)+1)
	size := 0
	for k, s := range list {
		ix[s] = uint32(k)
		size += len(s)
		offs = append(offs, uint32(size))
	}
	off := make([]uint32, 1, len(ss.nodes)+1)
	var ents []uint32
	for i, es := range ss.ents {
		for _, ent := range es {
			ents = append(ents, ent&^sumMask|ix[ss.srcs[i].sumName(ent&sumMask)])
		}
		off = append(off, uint32(len(ents)))
	}
	blob := make([]byte, 0, size)
	for _, s := range list {
		blob = append(blob, s...)
	}
	writeSums(sw, offs, blob, ss.nodes, off, ents)
}

// writeSums writes the summary sections (see WriteSnapshot's layout).
func writeSums(sw *snapWriter, offs []uint32, blob []byte, nodes, off, ents []uint32) {
	sw.u32(uint32(len(offs) - 1))
	sw.words(offs)
	sw.u32(uint32(len(blob)))
	sw.raw(blob)
	sw.pad(len(blob))
	sw.u32(uint32(len(nodes)))
	sw.words(nodes)
	sw.words(off)
	sw.u32(uint32(len(ents)))
	sw.words(ents)
}

// readSums reads the summary sections into g.
func (r *snapReader) readSums(g *Graph) {
	nnames := int(r.u32())
	g.sumOffs = r.words(nnames + 1)
	blen := int(r.u32())
	g.sumBlob = r.bytes(blen)
	r.skipPad(blen)
	k := int(r.u32())
	g.sumNode = r.words(k)
	g.sumOff = r.words(k + 1)
	g.sumEnt = r.words(int(r.u32()))
}

// checkSums bounds the summaries' indices, as check does the rest.
func (g *Graph) checkSums() error {
	prev := uint32(0)
	for _, o := range g.sumOffs {
		if o < prev || int(o) > len(g.sumBlob) {
			return errors.New("summary names")
		}
		prev = o
	}
	nn := uint32(len(g.sumOffs) - 1)
	for i, f := range g.sumNode {
		if int(f) >= len(g.nodes) || i > 0 && g.sumNode[i-1] >= f {
			return errors.New("summary nodes")
		}
	}
	prev = 0
	for _, o := range g.sumOff {
		if o < prev || int(o) > len(g.sumEnt) {
			return errors.New("summary offsets")
		}
		prev = o
	}
	if g.sumOff[len(g.sumOff)-1] != uint32(len(g.sumEnt)) {
		return errors.New("summary offsets")
	}
	for _, ent := range g.sumEnt {
		if ent>>sumShift > uint32(UsedPackage) || ent&sumMask >= nn {
			return errors.New("summary entries")
		}
	}
	return nil
}
