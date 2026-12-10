package graph

import (
	"bufio"
	"cmp"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"io"
	"slices"
	"sort"
	"strings"
)

// errMerge says an overlay does not fit its base as writeMerged expects (a node an edge needs
// is gone); WriteSnapshot then writes the graph materialised instead.
var errMerge = errors.New("graph: overlay does not merge with its base")

// writeMerged writes the snapshot of g, a base with changed files laid over it, byte for byte as
// WriteSnapshot of g materialised, without building it: the base's sections are read in order
// and merged with the overlay's, holding one integer per base string, node and edge and the
// overlay itself (jk's Java tree: about 20 MB, against some 300 MB for a materialised copy). It
// returns errMerge when the overlay does not fit its base, possibly after writing part.
func writeMerged(w io.Writer, g *Graph) error {
	m, err := newMerge(g)
	if err != nil {
		return err
	}
	return m.write(&dropping{w: w, g: g})
}

// dropping lets go of a mapped base's resident pages every 8 MiB written: a merge reads the
// whole base once, and those pages would otherwise count against the process until the kernel
// needs them (they stay in the page cache; a page read again faults back in).
type dropping struct {
	w io.Writer
	g *Graph
	n int
}

func (d *dropping) Write(b []byte) (int, error) {
	if d.n += len(b); d.n >= dropBytes {
		d.n = 0
		d.g.DropResident()
	}
	return d.w.Write(b)
}

type merge struct {
	g   *Graph
	ov  *overlay
	seg *Graph
	ovs []StaleUnit

	// Nodes: the merged order as base index or overlay position (ovBit set).
	nodes   []uint32
	nodeMap []uint32          // base node -> new index; none when gone
	ovNode  map[string]uint32 // live overlay node id -> new index
	segNew  map[uint32]uint32 // live segment node -> new index
	// Strings: kept base strings and the overlay's new ones, in order.
	perm    []uint32 // base string -> new index; none when unused
	newStrs []string
	newIx   map[string]uint32
	blobLen int
	nstr    int
	// Edges: the merged order as base index or overlay position (ovBit set).
	edges    []uint32
	baseEdge []uint32  // base edge -> new index; none when hidden
	ovEdge   []uint32  // segment edge -> new index
	ovRec    []edgeRec // segment edges in new indices
	ovIn     map[uint32][]uint32
}

const ovBit = 1 << 31

func newMerge(g *Graph) (*merge, error) {
	m := &merge{g: g, ov: g.ov, seg: g.ov.seg, ovs: g.ov.seg.Stale()}
	if len(g.nodes) >= ovBit || len(g.edges) >= ovBit {
		return nil, errMerge
	}
	m.mergeNodes()
	m.mergeStrings()
	if err := m.mergeEdges(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *merge) mergeNodes() {
	g, o, seg := m.g, m.ov, m.seg
	live := func(j int) string { return seg.str(seg.nodes[o.live[j]].ID) }
	m.nodeMap = make([]uint32, len(g.nodes))
	m.ovNode = make(map[string]uint32, len(o.live))
	m.segNew = make(map[uint32]uint32, len(o.live))
	m.nodes = make([]uint32, 0, len(g.nodes)+len(o.live))
	i, j := 0, 0
	for i < len(g.nodes) || j < len(o.live) {
		if i < len(g.nodes) && g.shadowedAt(uint32(i)) {
			m.nodeMap[i] = none
			i++
			continue
		}
		if i < len(g.nodes) && (j >= len(o.live) || g.str(g.nodes[i].ID) < live(j)) {
			m.nodeMap[i] = uint32(len(m.nodes))
			m.nodes = append(m.nodes, uint32(i))
			i++
			continue
		}
		m.ovNode[live(j)] = uint32(len(m.nodes))
		m.segNew[o.live[j]] = uint32(len(m.nodes))
		m.nodes = append(m.nodes, ovBit|uint32(j))
		j++
	}
	// A base node the overlay replaces keeps the base edges of unchanged files: they arrive at
	// its new version.
	for i := range g.nodes {
		if m.nodeMap[i] == none {
			if k, ok := m.ovNode[g.str(g.nodes[i].ID)]; ok {
				m.nodeMap[i] = k
			}
		}
	}
}

// ovStrings calls f with every string the overlay's live nodes, edges and stale list name.
func (m *merge) ovStrings(f func(string)) {
	seg := m.seg
	for _, j := range m.ov.live {
		r := &seg.nodes[j]
		for _, s := range [...]uint32{r.ID, r.Name, r.Fold, r.Kind, r.Subkind, r.Vis, r.Sig, r.Doc} {
			f(seg.str(s))
		}
	}
	for i := range seg.edges {
		f(seg.str(seg.edges[i].Rel))
		f(seg.str(seg.edges[i].Ctx))
	}
	for _, s := range m.ovs {
		f(s.Unit)
		f(s.Path)
	}
}

// foldOf is a node's folded name as a graph stores it.
func foldOf(name string) string {
	if strings.ContainsFunc(name, func(r rune) bool { return r >= 'A' && r <= 'Z' || r >= 0x80 }) {
		return Fold(name)
	}
	return name
}

// baseString is the index of s in the base's sorted string table.
func (m *merge) baseString(s string) (uint32, bool) {
	g := m.g
	n := len(g.offs) - 1
	i := sort.Search(n, func(i int) bool { return g.str(uint32(i)) >= s })
	return uint32(i), i < n && g.str(uint32(i)) == s
}

func (m *merge) mergeStrings() {
	g := m.g
	nstr := len(g.offs) - 1
	used := make([]bool, nstr)
	used[0] = true
	for _, k := range m.nodes {
		if k&ovBit != 0 {
			continue
		}
		r := &g.nodes[k]
		for _, f := range [...]uint32{r.ID, r.Name, r.Fold, r.Kind, r.Subkind, r.Vis, r.Sig, r.Doc} {
			used[f] = true
		}
	}
	for i := range g.edges {
		if !g.baseEdgeHidden(uint32(i)) {
			used[g.edges[i].Rel], used[g.edges[i].Ctx] = true, true
		}
	}
	fresh := map[string]bool{}
	m.ovStrings(func(s string) {
		if i, ok := m.baseString(s); ok {
			used[i] = true
		} else {
			fresh[s] = true
		}
	})
	for s := range fresh {
		m.newStrs = append(m.newStrs, s)
	}
	slices.Sort(m.newStrs)
	m.perm = make([]uint32, nstr)
	m.newIx = make(map[string]uint32, len(m.newStrs))
	k, j := 0, 0
	for i := 0; i < nstr || j < len(m.newStrs); {
		if i < nstr && !used[i] {
			m.perm[i] = none
			i++
			continue
		}
		if i < nstr && (j >= len(m.newStrs) || g.str(uint32(i)) < m.newStrs[j]) {
			m.perm[i] = uint32(k)
			m.blobLen += len(g.str(uint32(i)))
			i++
		} else {
			m.newIx[m.newStrs[j]] = uint32(k)
			m.blobLen += len(m.newStrs[j])
			j++
		}
		k++
	}
	m.nstr = k
}

// strID is the new index of an overlay string.
func (m *merge) strID(s string) uint32 {
	if i, ok := m.baseString(s); ok {
		return m.perm[i]
	}
	return m.newIx[s]
}

// nodeID is the new index of the node with id ("" none), and false when there is none.
func (m *merge) nodeID(id string) (uint32, bool) {
	if id == "" {
		return none, true
	}
	if k, ok := m.ovNode[id]; ok {
		return k, true
	}
	if i, ok := m.g.index(id); ok && !m.g.shadowedAt(i) && m.nodeMap[i] != none {
		return m.nodeMap[i], true
	}
	return none, false
}

func (m *merge) fileNode(p string) (uint32, bool) {
	if p == "" {
		return none, true
	}
	return m.nodeID(FileID(p))
}

func ekey(r *edgeRec) [9]uint32 {
	return [9]uint32{r.From, r.To, r.Rel, r.File, r.Span[0], r.Span[1], r.Span[2], r.Span[3], r.Ctx}
}

func (m *merge) mergeEdges() error {
	g, seg := m.g, m.seg
	m.ovRec = make([]edgeRec, len(seg.edges))
	for j := range seg.edges {
		e := seg.edge(uint32(j))
		from, ok1 := m.nodeID(e.From)
		to, ok2 := m.nodeID(e.To)
		file, ok3 := m.fileNode(e.File)
		if !ok1 || !ok2 || !ok3 || from == none || to == none {
			return errMerge
		}
		m.ovRec[j] = edgeRec{From: from, To: to, Rel: m.strID(e.Rel), File: file, Ctx: m.strID(e.Context),
			Grade: uint32(e.Grade), Span: packSpan(e.Span)}
	}
	// The overlay's edges in the order a base keeps them.
	order := make([]uint32, len(seg.edges))
	for j := range order {
		order[j] = uint32(j)
	}
	slices.SortFunc(order, func(a, b uint32) int {
		ka, kb := ekey(&m.ovRec[a]), ekey(&m.ovRec[b])
		return cmp.Or(slices.Compare(ka[:], kb[:]), cmp.Compare(m.ovRec[a].Grade, m.ovRec[b].Grade))
	})
	m.baseEdge = make([]uint32, len(g.edges))
	m.ovEdge = make([]uint32, len(seg.edges))
	m.edges = make([]uint32, 0, len(g.edges)+len(seg.edges))
	m.ovIn = map[uint32][]uint32{}
	base := func(i int) (edgeRec, bool) {
		r := g.edges[i]
		r.From, r.To = m.nodeMap[r.From], m.nodeMap[r.To]
		if r.File != none {
			r.File = m.nodeMap[r.File]
			if r.File == none {
				return r, false
			}
		}
		r.Rel, r.Ctx = m.perm[r.Rel], m.perm[r.Ctx]
		return r, r.From != none && r.To != none
	}
	i, j := 0, 0
	for i < len(g.edges) || j < len(order) {
		if i < len(g.edges) && g.baseEdgeHidden(uint32(i)) {
			m.baseEdge[i] = none
			i++
			continue
		}
		takeBase := j >= len(order)
		var br edgeRec
		if i < len(g.edges) {
			var ok bool
			if br, ok = base(i); !ok {
				return errMerge
			}
			if !takeBase {
				kb, ko := ekey(&br), ekey(&m.ovRec[order[j]])
				switch c := slices.Compare(kb[:], ko[:]); {
				case c < 0:
					takeBase = true
				case c == 0:
					return errMerge // a base and an overlay edge on one site: their files differ, always
				}
			}
		}
		k := uint32(len(m.edges))
		if takeBase {
			m.baseEdge[i] = k
			m.edges = append(m.edges, uint32(i))
			i++
		} else {
			m.ovEdge[order[j]] = k
			m.edges = append(m.edges, ovBit|order[j])
			j++
		}
	}
	// Overlay edges by the node they arrive at (each list by site, as the segment has them).
	for j := range seg.nodes {
		es := seg.inIdx[seg.inOff[j]:seg.inOff[j+1]]
		if len(es) == 0 {
			continue
		}
		to, ok := m.nodeID(seg.str(seg.nodes[j].ID))
		if !ok || to == none {
			return errMerge
		}
		list := make([]uint32, 0, len(es))
		for _, e := range es {
			list = append(list, m.ovEdge[e])
		}
		m.ovIn[to] = list
	}
	return nil
}

// rec is merged edge k in new indices.
func (m *merge) rec(k uint32) edgeRec {
	s := m.edges[k]
	var r edgeRec
	if s&ovBit != 0 {
		r = m.ovRec[s&^ovBit]
	} else {
		r = m.g.edges[s]
		r.From, r.To = m.nodeMap[r.From], m.nodeMap[r.To]
		if r.File != none {
			r.File = m.nodeMap[r.File]
		}
		r.Rel, r.Ctx = m.perm[r.Rel], m.perm[r.Ctx]
	}
	return r
}

func (m *merge) nodeRec(k uint32) (nodeRec, error) {
	s := m.nodes[k]
	if s&ovBit == 0 {
		r := m.g.nodes[s]
		r.ID, r.Name, r.Fold, r.Kind = m.perm[r.ID], m.perm[r.Name], m.perm[r.Fold], m.perm[r.Kind]
		r.Subkind, r.Vis, r.Sig, r.Doc = m.perm[r.Subkind], m.perm[r.Vis], m.perm[r.Sig], m.perm[r.Doc]
		if r.File != none {
			if r.File = m.nodeMap[r.File]; r.File == none {
				return r, errMerge
			}
		}
		if r.Parent != none {
			if r.Parent = m.nodeMap[r.Parent]; r.Parent == none {
				return r, errMerge
			}
		}
		return r, nil
	}
	n := m.seg.node(m.ov.live[s&^ovBit])
	file, ok1 := m.fileNode(n.File)
	parent, ok2 := m.nodeID(n.Parent)
	if !ok1 || !ok2 {
		return nodeRec{}, errMerge
	}
	return nodeRec{ID: m.strID(n.ID), Name: m.strID(n.Name), Fold: m.strID(foldOf(n.Name)), Kind: m.strID(string(n.Kind)),
		Subkind: m.strID(n.Subkind), Vis: m.strID(n.Visibility), Sig: m.strID(n.Signature), Doc: m.strID(n.Doc),
		Type: uint32(n.Type), File: file, Parent: parent, Span: packSpan(n.Span), Extent: packSpan(n.Extent),
		Flags: nodeFlags(n.Tier, n.Partial)}, nil
}

func (m *merge) write(w io.Writer) error {
	g := m.g
	n, e := len(m.nodes), len(m.edges)
	recs := make([]nodeRec, 0, 1024)
	// Check every node first: nothing is written for an overlay that does not fit.
	for k := range m.nodes {
		if _, err := m.nodeRec(uint32(k)); err != nil {
			return err
		}
	}
	h := crc32.New(castagnoli())
	bw := bufio.NewWriterSize(io.MultiWriter(w, h), 1<<16)
	sw := snapWriter{w: bw}
	sw.raw([]byte(snapshotMagic))
	sw.u32(snapshotLayout)
	sw.u32(uint32(len(g.key)))
	sw.raw([]byte(g.key))
	sw.pad(len(g.key))
	// Strings: the kept base strings and the new ones, merged in order.
	strs := func(yield func(string)) {
		nstr := len(g.offs) - 1
		i, j := 0, 0
		for i < nstr || j < len(m.newStrs) {
			if i < nstr && m.perm[i] == none {
				i++
				continue
			}
			if i < nstr && (j >= len(m.newStrs) || g.str(uint32(i)) < m.newStrs[j]) {
				yield(g.str(uint32(i)))
				i++
			} else {
				yield(m.newStrs[j])
				j++
			}
		}
	}
	sw.u32(uint32(m.nstr))
	off := uint32(0)
	sw.u32(0)
	strs(func(s string) { off += uint32(len(s)); sw.u32(off) })
	sw.u32(uint32(m.blobLen))
	strs(func(s string) { sw.raw([]byte(s)) })
	sw.pad(m.blobLen)
	sw.u32(uint32(n))
	for k := range m.nodes {
		r, _ := m.nodeRec(uint32(k))
		recs = append(recs, r)
		if len(recs) == cap(recs) {
			sw.words(recWords(recs, nodeWords))
			recs = recs[:0]
		}
	}
	sw.words(recWords(recs, nodeWords))
	sw.u32(uint32(e))
	outOff := make([]uint32, n+1)
	inOff := make([]uint32, n+1)
	fileOff := make([]uint32, n+1)
	erecs := make([]edgeRec, 0, 2048)
	for k := range m.edges {
		r := m.rec(uint32(k))
		outOff[r.From+1]++
		inOff[r.To+1]++
		if r.File != none {
			fileOff[r.File+1]++
		}
		erecs = append(erecs, r)
		if len(erecs) == cap(erecs) {
			sw.words(recWords(erecs, edgeWords))
			erecs = erecs[:0]
		}
	}
	sw.words(recWords(erecs, edgeWords))
	for i := 0; i < n; i++ {
		outOff[i+1] += outOff[i]
		inOff[i+1] += inOff[i]
		fileOff[i+1] += fileOff[i]
	}
	sw.words(outOff)
	sw.words(inOff)
	// inIdx: per node, its base edges that stay and the overlay's, by site.
	site := func(k uint32) (uint32, pspan) {
		r := m.rec(k)
		return r.File, r.Span
	}
	bySite := func(a, b uint32) int {
		fa, sa := site(a)
		fb, sb := site(b)
		return cmp.Or(cmp.Compare(fa, fb), slices.Compare(sa[:], sb[:]), cmp.Compare(a, b))
	}
	buf := make([]uint32, 0, 1024)
	var list []uint32
	for k := range m.nodes {
		list = list[:0]
		if s := m.nodes[k]; s&ovBit == 0 {
			for _, be := range g.inIdx[g.inOff[s]:g.inOff[s+1]] {
				if ne := m.baseEdge[be]; ne != none {
					list = append(list, ne)
				}
			}
		} else if bi, ok := g.index(m.seg.str(m.seg.nodes[m.ov.live[s&^ovBit]].ID)); ok {
			for _, be := range g.inIdx[g.inOff[bi]:g.inOff[bi+1]] {
				if ne := m.baseEdge[be]; ne != none {
					list = append(list, ne)
				}
			}
		}
		if ov := m.ovIn[uint32(k)]; len(ov) > 0 {
			list = append(list, ov...)
			slices.SortFunc(list, bySite)
		}
		buf = flushWords(&sw, append(buf, list...))
	}
	sw.words(buf)
	buf = buf[:0]
	sw.words(fileOff)
	sw.u32(fileOff[n])
	// fileIdx: an unchanged file's base list; a changed file's overlay edges.
	for k := range m.nodes {
		if fileOff[k+1] == fileOff[k] {
			continue
		}
		list = list[:0]
		s := m.nodes[k]
		var path string
		if s&ovBit != 0 {
			path, _ = PathOfFileID(m.seg.str(m.seg.nodes[m.ov.live[s&^ovBit]].ID))
		} else {
			path, _ = PathOfFileID(g.str(g.nodes[s].ID))
		}
		if es, ok := g.ovFile(path); ok {
			for _, ed := range es {
				list = append(list, m.ovEdge[ed])
			}
		}
		if s&ovBit == 0 && !g.ov.hidden.has(s) {
			for _, be := range g.fileIdx[g.fileOff[s]:g.fileOff[s+1]] {
				if ne := m.baseEdge[be]; ne != none {
					list = append(list, ne)
				}
			}
		}
		slices.SortFunc(list, bySite)
		if uint32(len(list)) != fileOff[k+1]-fileOff[k] {
			return errMerge // part written: WriteSnapshotFile starts the file again
		}
		buf = flushWords(&sw, append(buf, list...))
	}
	sw.words(buf)
	buf = buf[:0]
	// byName: the base's order with the overlay's nodes merged in.
	foldAt := func(k uint32) string {
		s := m.nodes[k]
		if s&ovBit != 0 {
			return m.seg.str(m.seg.nodes[m.ov.live[s&^ovBit]].Fold)
		}
		return g.str(g.nodes[s].Fold)
	}
	ovByName := make([]uint32, 0, len(m.ov.liveByName))
	for _, j := range m.ov.liveByName {
		ovByName = append(ovByName, m.segNew[j])
	}
	bi, oj := 0, 0
	for bi < len(g.byName) || oj < len(ovByName) {
		if bi < len(g.byName) {
			b := g.byName[bi]
			if nb := m.nodeMap[b]; nb == none || m.nodes[nb]&ovBit != 0 {
				bi++ // gone, or replaced: the overlay's list has it
				continue
			}
		}
		take := oj >= len(ovByName)
		if !take && bi < len(g.byName) {
			nb, no := m.nodeMap[g.byName[bi]], ovByName[oj]
			take = cmp.Or(strings.Compare(foldAt(nb), foldAt(no)), cmp.Compare(nb, no)) < 0
		}
		if take {
			buf = flushWords(&sw, append(buf, m.nodeMap[g.byName[bi]]))
			bi++
		} else {
			buf = flushWords(&sw, append(buf, ovByName[oj]))
			oj++
		}
	}
	sw.words(buf)
	sw.u32(uint32(2 * len(m.ovs)))
	for _, s := range m.ovs {
		sw.u32(m.strID(s.Unit))
		sw.u32(m.strID(s.Path))
	}
	// File summaries: a changed file's from the overlay, any other's from the base (as fileIdx).
	// The merged nodes are in id order: the file nodes are one run of them.
	idAt := func(k int) string {
		if s := m.nodes[k]; s&ovBit != 0 {
			return m.seg.str(m.seg.nodes[m.ov.live[s&^ovBit]].ID)
		} else {
			return g.str(g.nodes[s].ID)
		}
	}
	var sums sumSection
	for k := sort.Search(n, func(k int) bool { return idAt(k) >= "file:" }); k < n; k++ {
		p, ok := PathOfFileID(idAt(k))
		if !ok {
			break
		}
		src, ents := g.fileEntries(p)
		sums.add(uint32(k), src, ents)
	}
	sums.write(&sw)
	if sw.err != nil {
		return sw.err
	}
	if err := bw.Flush(); err != nil {
		return err
	}
	var sum [4]byte
	binary.LittleEndian.PutUint32(sum[:], h.Sum32())
	_, err := w.Write(sum[:])
	return err
}

// flushWords writes buf once it is large and returns it emptied, else as is.
func flushWords(sw *snapWriter, buf []uint32) []uint32 {
	if len(buf) >= 4096 {
		sw.words(buf)
		return buf[:0]
	}
	return buf
}
