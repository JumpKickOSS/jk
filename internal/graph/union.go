package graph

import (
	"bufio"
	"cmp"
	"container/heap"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"slices"
)

// writeUnion writes the snapshot of the graph that segs make together: segments over nothing
// (Linker.segment with no base), each holding the edges of its own files and a version of every
// node they name, so a node may be in several (the same version in each, and endpoint-only
// copies). The sections are merged as they are written, k ways, never building the graph: the
// heap holds a few integers per string, node and edge of the segments. Every pass reads the
// segments in order (a scattered read faults back in every page a drop lets go) and is paced
// (budgetPacer: drop lets their pages go), so the merge holds MappedBudget of them resident, not
// what it read. It writes byte for byte what WriteSnapshot of the graph built at once from the
// same facts writes; stale is the linker's stale list. pace is newBudgetPacer(drop).
func writeUnion(w io.Writer, key string, segs []*Graph, stale []StaleUnit, pace *budgetPacer, drop func()) error {
	u := &union{segs: segs, pace: pace}
	u.mergeNodes()
	u.mergeStrings(stale)
	return u.write(w, key, stale, drop)
}

type union struct {
	segs []*Graph
	// pace holds the segments' pages read within the budget (nil: nothing mapped).
	pace *budgetPacer
	// nodes: per segment node, its global index; per global node, the segment and node chosen.
	nodeMap  [][]uint32
	pickSeg  []uint16
	pickNode []uint32
	// strings: per segment string, its global index (none: unused); the stale list's strings
	// no segment has, sorted; the global count and blob length.
	strMap  [][]uint32
	extra   []string
	extraIx map[string]uint32
	nstr    int
	blobLen int
}

// cursor heap: the k-way merges below order the segments' next items by a key.
type kway struct {
	cur  []int
	less func(a, b int) bool // segment a's current item before segment b's
	ids  []int               // segments with items left, a heap
}

func (k *kway) Len() int           { return len(k.ids) }
func (k *kway) Less(i, j int) bool { return k.less(k.ids[i], k.ids[j]) }
func (k *kway) Swap(i, j int)      { k.ids[i], k.ids[j] = k.ids[j], k.ids[i] }
func (k *kway) Push(x any)         { k.ids = append(k.ids, x.(int)) }
func (k *kway) Pop() any {
	x := k.ids[len(k.ids)-1]
	k.ids = k.ids[:len(k.ids)-1]
	return x
}

// run merges: n(s) items per segment s, less ordering two segments' current items; visit is
// called with each segment whose current item is next, in order. Each item visited is one read
// for pace.
func run(pace *budgetPacer, nseg int, n func(s int) int, less func(sa, ia, sb, ib int) bool, visit func(s, i int)) {
	k := &kway{cur: make([]int, nseg)}
	k.less = func(a, b int) bool {
		if less(a, k.cur[a], b, k.cur[b]) {
			return true
		}
		if less(b, k.cur[b], a, k.cur[a]) {
			return false
		}
		return a < b
	}
	for s := range nseg {
		if n(s) > 0 {
			k.ids = append(k.ids, s)
		}
	}
	heap.Init(k)
	for len(k.ids) > 0 {
		s := k.ids[0]
		visit(s, k.cur[s])
		pace.read(1)
		k.cur[s]++
		if k.cur[s] < n(s) {
			heap.Fix(k, 0)
		} else {
			heap.Pop(k)
		}
	}
}

func (u *union) mergeNodes() {
	segs := u.segs
	u.nodeMap = make([][]uint32, len(segs))
	for s, g := range segs {
		u.nodeMap[s] = make([]uint32, len(g.nodes))
	}
	last := ""
	have := false
	run(u.pace, len(segs), func(s int) int { return len(segs[s].nodes) },
		func(sa, ia, sb, ib int) bool {
			return segs[sa].str(segs[sa].nodes[ia].ID) < segs[sb].str(segs[sb].nodes[ib].ID)
		},
		func(s, i int) {
			g := segs[s]
			id := g.str(g.nodes[i].ID)
			if !have || id != last {
				u.pickSeg = append(u.pickSeg, uint16(s))
				u.pickNode = append(u.pickNode, uint32(i))
				last, have = id, true
			} else if k := len(u.pickSeg) - 1; segs[u.pickSeg[k]].nodes[u.pickNode[k]].Flags&flagVersion == 0 && g.nodes[i].Flags&flagVersion != 0 {
				u.pickSeg[k], u.pickNode[k] = uint16(s), uint32(i) // a version over an endpoint's copy
			}
			u.nodeMap[s][i] = uint32(len(u.pickSeg) - 1)
		})
}

func (u *union) mergeStrings(stale []StaleUnit) {
	segs := u.segs
	used := make([][]bool, len(segs))
	for s, g := range segs {
		used[s] = make([]bool, len(g.offs)-1)
		used[s][0] = true
		for i := range g.edges {
			used[s][g.edges[i].Rel], used[s][g.edges[i].Ctx] = true, true
			u.pace.read(1)
		}
	}
	for k := range u.pickSeg {
		s := u.pickSeg[k]
		r := &segs[s].nodes[u.pickNode[k]]
		for _, f := range [...]uint32{r.ID, r.Name, r.Fold, r.Kind, r.Subkind, r.Vis, r.Sig, r.Doc} {
			used[s][f] = true
		}
		u.pace.read(1)
	}
	// The stale list's strings: a segment's where one has it, else extra.
	fresh := map[string]bool{}
	for _, st := range stale {
		for _, x := range [...]string{st.Unit, st.Path} {
			found := false
			for s, g := range segs {
				if i, ok := g.strIndex(x); ok {
					used[s][i], found = true, true
					break
				}
			}
			if !found {
				fresh[x] = true
			}
		}
	}
	for x := range fresh {
		u.extra = append(u.extra, x)
	}
	slices.Sort(u.extra)
	u.extraIx = make(map[string]uint32, len(u.extra))
	u.strMap = make([][]uint32, len(segs))
	for s, g := range segs {
		u.strMap[s] = make([]uint32, len(g.offs)-1)
		for i := range u.strMap[s] {
			u.strMap[s][i] = none
		}
	}
	// The extra strings are a segment of their own, past the others.
	ne := len(segs)
	str := func(s, i int) string {
		if s == ne {
			return u.extra[i]
		}
		return segs[s].str(uint32(i))
	}
	n := func(s int) int {
		if s == ne {
			return len(u.extra)
		}
		return len(segs[s].offs) - 1
	}
	k, last, have := 0, "", false
	run(u.pace, ne+1, n, func(sa, ia, sb, ib int) bool { return str(sa, ia) < str(sb, ib) }, func(s, i int) {
		if s < ne && !used[s][i] {
			return
		}
		x := str(s, i)
		if !have || x != last {
			k++
			u.blobLen += len(x)
			last, have = x, true
		}
		if s == ne {
			u.extraIx[x] = uint32(k - 1)
		} else {
			u.strMap[s][i] = uint32(k - 1)
		}
	})
	u.nstr = k
}

// strIndex is s's index in g's sorted string table.
func (g *Graph) strIndex(s string) (uint32, bool) {
	n := len(g.offs) - 1
	lo, hi := 0, n
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		if g.str(uint32(m)) < s {
			lo = m + 1
		} else {
			hi = m
		}
	}
	return uint32(lo), lo < n && g.str(uint32(lo)) == s
}

// edgeKey is segment s's edge e in global indices, in the graph's edge order.
func (u *union) edgeKey(s int, e uint32) ([9]uint32, uint32) {
	r := &u.segs[s].edges[e]
	nm, sm := u.nodeMap[s], u.strMap[s]
	file := none
	if r.File != none {
		file = nm[r.File]
	}
	return [9]uint32{nm[r.From], nm[r.To], sm[r.Rel], file, r.Span[0], r.Span[1], r.Span[2], r.Span[3], sm[r.Ctx]}, r.Grade
}

func (u *union) write(w io.Writer, key string, stale []StaleUnit, drop func()) error {
	segs := u.segs
	h := crc32.New(castagnoli())
	bw := bufio.NewWriterSize(io.MultiWriter(w, h), 1<<16)
	sw := snapWriter{w: bw}
	sw.raw([]byte(snapshotMagic))
	sw.u32(snapshotLayout)
	sw.u32(uint32(len(key)))
	sw.raw([]byte(key))
	sw.pad(len(key))
	// Strings, in order: their offsets, then their bytes.
	ne := len(segs)
	strs := func(yield func(string)) {
		last, have := "", false
		n := func(s int) int {
			if s == ne {
				return len(u.extra)
			}
			return len(segs[s].offs) - 1
		}
		str := func(s, i int) string {
			if s == ne {
				return u.extra[i]
			}
			return segs[s].str(uint32(i))
		}
		run(u.pace, ne+1, n, func(sa, ia, sb, ib int) bool { return str(sa, ia) < str(sb, ib) }, func(s, i int) {
			if s < ne && u.strMap[s][i] == none {
				return
			}
			if x := str(s, i); !have || x != last {
				yield(x)
				last, have = x, true
			}
		})
	}
	sw.u32(uint32(u.nstr))
	off := uint32(0)
	sw.u32(0)
	strs(func(s string) { off += uint32(len(s)); sw.u32(off) })
	sw.u32(uint32(u.blobLen))
	strs(func(s string) { sw.raw([]byte(s)) })
	sw.pad(u.blobLen)
	if drop != nil {
		drop()
	}
	// Nodes.
	n := len(u.pickSeg)
	sw.u32(uint32(n))
	recs := make([]nodeRec, 0, 1024)
	for k := range n {
		s, j := int(u.pickSeg[k]), u.pickNode[k]
		r := segs[s].nodes[j]
		sm, nm := u.strMap[s], u.nodeMap[s]
		r.ID, r.Name, r.Fold, r.Kind = sm[r.ID], sm[r.Name], sm[r.Fold], sm[r.Kind]
		r.Subkind, r.Vis, r.Sig, r.Doc = sm[r.Subkind], sm[r.Vis], sm[r.Sig], sm[r.Doc]
		if r.File != none {
			r.File = nm[r.File]
		}
		if r.Parent != none {
			r.Parent = nm[r.Parent]
		}
		r.Flags &^= flagsOv
		recs = append(recs, r)
		u.pace.read(1)
		if len(recs) == cap(recs) {
			sw.words(recWords(recs, nodeWords))
			recs = recs[:0]
		}
	}
	sw.words(recWords(recs, nodeWords))
	// Edges, merged in the graph's order; equal ones (none across segments: their files
	// differ) keep the strongest grade.
	edgeMap := make([][]uint32, len(segs))
	for s, g := range segs {
		edgeMap[s] = make([]uint32, len(g.edges))
	}
	outOff := make([]uint32, n+1)
	inOff := make([]uint32, n+1)
	fileOff := make([]uint32, n+1)
	// Every edge is in one segment (its file's), each deduplicated already: the count is known
	// before they are merged. A merge that finds two equal is not a union of such segments.
	total := 0
	for _, g := range segs {
		total += len(g.edges)
	}
	sw.u32(uint32(total))
	erecs := make([]edgeRec, 0, 2048)
	k := 0
	var lastKey [9]uint32
	equal := false
	// Each segment's edges' files, global (none: no edge), and whether an edge has none.
	fileLo, fileHi := make([]uint32, len(segs)), make([]uint32, len(segs))
	for s := range segs {
		fileLo[s] = none
	}
	unfiled := false
	run(u.pace, len(segs), func(s int) int { return len(segs[s].edges) },
		func(sa, ia, sb, ib int) bool {
			ka, ga := u.edgeKey(sa, uint32(ia))
			kb, gb := u.edgeKey(sb, uint32(ib))
			if c := slices.Compare(ka[:], kb[:]); c != 0 {
				return c < 0
			}
			return ga < gb
		},
		func(s, i int) {
			key, g := u.edgeKey(s, uint32(i))
			if k > 0 && key == lastKey {
				equal = true
			}
			lastKey = key
			edgeMap[s][i] = uint32(k)
			k++
			outOff[key[0]+1]++
			inOff[key[1]+1]++
			if f := key[3]; f != none {
				fileOff[f+1]++
				fileLo[s], fileHi[s] = min(fileLo[s], f), max(fileHi[s], f)
			} else {
				unfiled = true
			}
			erecs = append(erecs, edgeRec{From: key[0], To: key[1], Rel: key[2], File: key[3], Ctx: key[8], Grade: g, Span: [4]uint32{key[4], key[5], key[6], key[7]}})
			if len(erecs) == cap(erecs) {
				sw.words(recWords(erecs, edgeWords))
				erecs = erecs[:0]
			}
		})
	sw.words(recWords(erecs, edgeWords))
	if equal {
		return errMerge
	}
	if drop != nil {
		drop()
	}
	for i := range n {
		outOff[i+1] += outOff[i]
		inOff[i+1] += inOff[i]
		fileOff[i+1] += fileOff[i]
	}
	sw.words(outOff)
	sw.words(inOff)
	// inIdx and fileIdx: per global node, the edges of every segment holding it, by site (file,
	// span, edge). Each segment's list is in that order already (every snapshot's is), and the
	// global indices keep it (nodeMap and edgeMap grow with the segment's own). Segments cut from
	// files in path order hold edges of ascending, disjoint ranges of file nodes ("file:" and the
	// path): then a node's list is its segments' lists one after another, read from their
	// indices in order. Otherwise each edge's site is read and the lists sorted; that reads edge
	// records scattered across every segment (a node's edges come from anywhere), and on jk's
	// Java tree held 60-80 MiB of them resident at once, faulted in faster than any drop.
	ordered := !unfiled
	prev := int64(-1)
	for s := range segs {
		if fileLo[s] != none {
			ordered = ordered && int64(fileLo[s]) > prev
			prev = int64(fileHi[s])
		}
	}
	type site struct {
		file uint32
		span pspan
		e    uint32
	}
	var list []site
	buf := make([]uint32, 0, 4096)
	perNode := func(lists func(g *Graph, j uint32) []uint32) {
		cur := make([]int, len(segs))
		for k := range n {
			list = list[:0]
			for s, g := range segs {
				for cur[s] < len(g.nodes) && u.nodeMap[s][cur[s]] < uint32(k) {
					cur[s]++
				}
				if cur[s] == len(g.nodes) || u.nodeMap[s][cur[s]] != uint32(k) {
					continue
				}
				es := lists(g, uint32(cur[s]))
				if ordered {
					for _, e := range es {
						buf = append(buf, edgeMap[s][e])
					}
					u.pace.read(1 + len(es)/16) // 16 indices a 64-byte line
					continue
				}
				for _, e := range es {
					r := &g.edges[e]
					f := none
					if r.File != none {
						f = u.nodeMap[s][r.File]
					}
					list = append(list, site{f, r.Span, edgeMap[s][e]})
				}
				u.pace.read(1 + len(es))
			}
			if ordered {
				buf = flushWords(&sw, buf)
				continue
			}
			slices.SortFunc(list, func(a, b site) int {
				return cmp.Or(cmp.Compare(a.file, b.file), slices.Compare(a.span[:], b.span[:]), cmp.Compare(a.e, b.e))
			})
			list = slices.CompactFunc(list, func(a, b site) bool { return a.e == b.e })
			for _, x := range list {
				buf = append(buf, x.e)
			}
			buf = flushWords(&sw, buf)
		}
		sw.words(buf)
		buf = buf[:0]
	}
	perNode(func(g *Graph, j uint32) []uint32 { return g.inIdx[g.inOff[j]:g.inOff[j+1]] })
	sw.words(fileOff)
	sw.u32(fileOff[n])
	perNode(func(g *Graph, j uint32) []uint32 { return g.fileIdx[g.fileOff[j]:g.fileOff[j+1]] })
	if drop != nil {
		drop()
	}
	// byName: the segments' orders merged, each node once (from the segment it was taken from),
	// keyed by its global fold string and index. The folds are read in node order, not in the
	// order of names (scattered across the segment's nodes).
	names := make([][][2]uint32, len(segs))
	var fold []uint32
	for s, g := range segs {
		fold = slices.Grow(fold[:0], len(g.nodes))[:len(g.nodes)]
		for j := range g.nodes {
			fold[j] = u.strMap[s][g.nodes[j].Fold]
			u.pace.read(1)
		}
		for _, j := range g.byName {
			if k := u.nodeMap[s][j]; int(u.pickSeg[k]) == s && u.pickNode[k] == j {
				names[s] = append(names[s], [2]uint32{fold[j], k})
			}
			u.pace.read(1)
		}
	}
	fold = nil
	nameKey := func(s, i int) (uint32, uint32) { return names[s][i][0], names[s][i][1] }
	run(u.pace, len(segs), func(s int) int { return len(names[s]) },
		func(sa, ia, sb, ib int) bool {
			fa, na := nameKey(sa, ia)
			fb, nb := nameKey(sb, ib)
			return cmp.Or(cmp.Compare(fa, fb), cmp.Compare(na, nb)) < 0
		},
		func(s, i int) {
			_, k := nameKey(s, i)
			buf = flushWords(&sw, append(buf, k))
		})
	sw.words(buf)
	sw.u32(uint32(2 * len(stale)))
	sid := func(x string) uint32 {
		if i, ok := u.extraIx[x]; ok {
			return i
		}
		for s, g := range segs {
			if i, ok := g.strIndex(x); ok && u.strMap[s][i] != none {
				return u.strMap[s][i]
			}
		}
		return 0
	}
	for _, st := range stale {
		sw.u32(sid(st.Unit))
		sw.u32(sid(st.Path))
	}
	// File summaries: a file's edges are all in the segment of its own facts, so each file node's
	// summary is that segment's, as it is.
	var sums sumSection
	for s, g := range segs {
		for k, i := range g.sumNode {
			sums.add(u.nodeMap[s][i], g, g.sumEnt[g.sumOff[k]:g.sumOff[k+1]])
		}
	}
	sums.sort()
	for k := 1; k < len(sums.nodes); k++ {
		if sums.nodes[k] == sums.nodes[k-1] {
			return fmt.Errorf("graph: two segments summarise file node %d", sums.nodes[k])
		}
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
