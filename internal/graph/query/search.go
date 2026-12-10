package query

import (
	"cmp"
	"math"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unsafe"

	"jumpkick.build/jk/internal/graph"
)

// Search ranks a graph's declarations against a question written in plain words ("where is the
// weekend uplift applied"), the way a person asks before knowing the code's names. A question's
// word meets a declaration's name whole, as its prefix, as one of its words (claimFreeRoom has
// claim, free and room; WEEKEND_PERCENT has weekend and percent) or inside it, and it meets the
// words of its doc summary, of the annotations on it and of its file's path; each match counts by
// how rare the word is among the names. A declaration in a test source is no seed unless the
// question is about tests. Aliases (a term and the outside words that mean it, a project's
// [graph.aliases]) add the term to a question that says one of its words. No embeddings.
//
// A Search is one question's view of an index kept per graph contents (Graph.Memo): a graph's
// base builds it once (or reads it back from beside its snapshot: [ReadSearch]); an overlaid
// graph lays the entries of what its overlay changed over its base's index, so an edit costs
// its own files, not the graph.
type Search struct {
	*searchIndex
	g *graph.Graph
	// scored is the last terms' scores: Seeds and Rank of one question score once.
	scored struct {
		terms  []string
		ranked []ranked
		best   map[string]ranked
	}
}

// searchIndex is what a Search reads: no pointer but the arena's and the maps' a layer keeps,
// so the collector does not walk it, and no string of the graph's own (a mapped graph's bytes go
// with it). A flat index holds every entry; a layer (an overlaid graph's) holds base's entries
// but those hide marks, then its own.
type searchIndex struct {
	arena   string        // every string its entries and files name
	entries []searchEntry // by id
	files   []searchFile  // by path
	byFile  []uint32      // entries by file then id: files[k].first, files[k].n
	// df counts the entries each word is a name's word or a doc's word of, sorted by word; a
	// layer's dfDelta is what to add to its base's counts.
	df      []dfWord
	dfDelta map[string]int32
	n       int // the entries it holds
	// hub is the edge count from which a node is a hub: the 99th percentile of a sample of the
	// graph's nodes, and 50 at least (a layer keeps its base's).
	hub  int
	base *searchIndex
	hide bitset // base's entries a layer drops
}

// HeapBytes is graph.HeapSizer: the arena, the arrays and the counts (not the base a layer lies
// over, which is memoized on its own graph).
func (ix *searchIndex) HeapBytes() int64 {
	n := int64(len(ix.arena)) + int64(cap(ix.entries))*int64(unsafe.Sizeof(searchEntry{})) +
		int64(cap(ix.files))*int64(unsafe.Sizeof(searchFile{})) + int64(cap(ix.byFile))*4 +
		int64(cap(ix.df))*int64(unsafe.Sizeof(dfWord{})) + int64(cap(ix.hide))*8
	for w := range ix.dfDelta {
		n += int64(len(w)) + 40
	}
	return n
}

// span is a string of the index's arena.
type span struct{ off, n uint32 }

func (s span) in(arena string) string { return arena[s.off : s.off+s.n] }

type dfWord struct {
	word  span
	count int32
}

type bitset []uint64

func newBitset(n int) bitset    { return make(bitset, (n+63)/64) }
func (b bitset) set(i int)      { b[i/64] |= 1 << (i % 64) }
func (b bitset) has(i int) bool { return i/64 < len(b) && b[i/64]&(1<<(i%64)) != 0 }

// The weights of a match: a whole name, a prefix of one, one of its words, a substring; the words
// of the doc summary, of the annotations on it, of its file's path.
const (
	matchExact     = 1000.0
	matchPrefix    = 100.0
	matchWord      = matchPrefix / 2
	matchSubstring = 1.0
	matchDoc       = 0.6
	matchAttr      = 0.75
	matchPath      = 0.5
)

// searchEntry is one declaration. name is the name lower-cased with its separators dropped
// ("weekendpercent"); nameLen the declared name's length, which breaks ties. words, doc and attrs
// are the folded (stem) words of the name, of the doc summary and of the annotations on it, each
// between spaces (" rate rule "), or empty.
type searchEntry struct {
	id, name, words, doc, attrs span
	file                        uint32
	nameLen                     uint32
	// grams has a bit for each pair of adjacent bytes in name, words and attrs, docGrams in doc
	// (gramsOf): a term none of whose forms has all its pairs in one matches nothing there.
	grams, docGrams uint64
}

// gramsOf adds to m a bit for each pair of adjacent bytes of s.
func gramsOf(m uint64, s string) uint64 {
	for i := 1; i < len(s); i++ {
		m |= 1 << ((uint32(s[i-1])*0x9E3779B1 ^ uint32(s[i])*0x85EBCA77) >> 26)
	}
	return m
}

// gramsIn reports whether every bit of g is in m.
func gramsIn(g, m uint64) bool { return g&^m == 0 }

// searchFile is a file entries are declared in: its path, lower-cased (lower), and whether it
// is a test source.
type searchFile struct {
	path, lower span
	test        bool
	first, n    uint32
}

// searchKey is the index's Graph.Memo key.
const searchKey = "query.search"

// SearchOf is the search over g's declarations; its index is built once per graph contents.
func SearchOf(g *graph.Graph) *Search {
	return &Search{searchIndex: indexOf(g), g: g}
}

func indexOf(g *graph.Graph) *searchIndex {
	return g.Memo(searchKey, func() any {
		if base, over := g.Base(); over {
			return newSearchLayer(g, flatOf(base))
		}
		return newSearchIndex(g)
	}).(*searchIndex)
}

// searchFlatKey is the Graph.Memo key of a base's index as one flat piece, when its own is a
// layer (flatOf).
const searchFlatKey = "query.search.flat"

// flatOf is g's index in one flat piece: g's own, or, for a base written from an overlaid graph
// (a merge: the base shares that graph's memo, and so its layer over the old base), that layer
// merged with what it lies over, once per contents and without reading the graph.
func flatOf(g *graph.Graph) *searchIndex {
	ix := indexOf(g)
	if ix.base == nil {
		return ix
	}
	return g.Memo(searchFlatKey, func() any { return ix.flatten() }).(*searchIndex)
}

// flatten is a layer's entries (its base's but those it hides, then its own) in one flat index.
func (ix *searchIndex) flatten() *searchIndex {
	b := newIndexBuilder()
	for i := range ix.base.entries {
		if !ix.hide.has(i) {
			b.copyEntry(ix.base, &ix.base.entries[i])
		}
	}
	for i := range ix.entries {
		b.copyEntry(ix, &ix.entries[i])
	}
	flat := b.finish(true)
	flat.hub = ix.hub
	return flat
}

// hubSample is one node in how many whose degree the hub threshold is taken from.
const hubSample = 64

// indexed reports whether n is a declaration the index holds.
func indexed(n graph.Node) bool {
	if n.Type != graph.SymbolNode || !n.Declared() || isLocal(n.ID) || n.File == "" || normName(n.Name) == "" {
		return false
	}
	switch n.Kind {
	case graph.KindParameter, graph.KindVariable, graph.KindModule:
		return false
	}
	return true
}

// attrEdge reports whether e is an annotation's use on the declaration it leaves, n: found in
// n's file before it.
func attrEdge(e graph.Edge, n graph.Node) bool {
	switch e.Rel {
	case graph.RelReference, graph.RelRead, graph.RelTypeRef:
	default:
		return false
	}
	return e.Context == ContextAnnotation && e.File == n.File && e.Span.Less(n.Span)
}

// newSearchIndex is the flat index of g: its declarations from one walk of the nodes, the
// annotations on them from one pass over the annotation edges.
func newSearchIndex(g *graph.Graph) *searchIndex {
	type use struct {
		to, file string
		span     graph.Span
	}
	uses := map[string][]use{}
	g.EdgesIn(ContextAnnotation, func(e graph.Edge) bool {
		switch e.Rel {
		case graph.RelReference, graph.RelRead, graph.RelTypeRef:
			uses[e.From] = append(uses[e.From], use{e.To, e.File, e.Span})
		}
		return true
	})
	b := newIndexBuilder()
	var degrees []int
	i := 0
	g.Nodes(func(n graph.Node) bool {
		if i++; i%hubSample == 0 {
			degrees = append(degrees, g.Degree(n.ID))
		}
		if !indexed(n) {
			return true
		}
		var attrs []string
		for _, u := range uses[n.ID] {
			if u.file != n.File || !u.span.Less(n.Span) {
				continue
			}
			if a, ok := g.Node(u.to); ok {
				attrs = append(attrs, nameWords(a.Name)...)
			}
		}
		b.add(n, attrs, 1)
		return true
	})
	ix := b.finish(true)
	slices.Sort(degrees)
	ix.hub = 50
	if len(degrees) > 0 {
		ix.hub = max(50, degrees[min(len(degrees)-1, len(degrees)*99/100)])
	}
	return ix
}

// newSearchLayer is the index of g, an overlaid graph, over bix, its base's: bix's entries but
// those of the files the overlay replaces and of the nodes it has a version of, then an entry
// for each of those as g has it now (a changed file's unchanged declarations are no version, but
// the annotations on them are the file's edges).
func newSearchLayer(g *graph.Graph, bix *searchIndex) *searchIndex {
	hide := newBitset(len(bix.entries))
	var again []string
	mark := func(i int) {
		if !hide.has(i) {
			hide.set(i)
			again = append(again, strings.Clone(bix.entries[i].id.in(bix.arena)))
		}
	}
	g.Changes(func(p string) {
		if k, ok := bix.fileIndex(p); ok {
			f := bix.files[k]
			for _, e := range bix.byFile[f.first : f.first+f.n] {
				mark(int(e))
			}
		}
	}, func(id string) {
		if i, ok := bix.entryIndex(id); ok {
			mark(i)
		} else {
			again = append(again, strings.Clone(id))
		}
	})
	b := newIndexBuilder()
	hidden := 0
	for i := range bix.entries {
		if hide.has(i) {
			hidden++
			b.countWords(bix.entryWords(&bix.entries[i]), -1)
		}
	}
	slices.Sort(again)
	for _, id := range slices.Compact(again) {
		n, ok := g.Node(id)
		if !ok || !indexed(n) {
			continue
		}
		var attrs []string
		for _, e := range g.Outgoing(n.ID, graph.RelReference, graph.RelRead, graph.RelTypeRef) {
			if !attrEdge(e, n) {
				continue
			}
			if a, ok := g.Node(e.To); ok {
				attrs = append(attrs, nameWords(a.Name)...)
			}
		}
		b.add(n, attrs, 1)
	}
	ix := b.finish(false)
	ix.base, ix.hide, ix.hub = bix, hide, bix.hub
	ix.n = bix.n - hidden + len(ix.entries)
	return ix
}

// indexBuilder writes entries and their strings into one arena.
type indexBuilder struct {
	arena   strings.Builder
	entries []searchEntry
	files   []searchFile
	fileOf  map[string]uint32
	df      map[string]int32
	seen    map[string]bool
	words   []string
}

func newIndexBuilder() *indexBuilder {
	return &indexBuilder{fileOf: map[string]uint32{}, df: map[string]int32{}, seen: map[string]bool{}}
}

func (b *indexBuilder) put(s string) span {
	sp := span{uint32(b.arena.Len()), uint32(len(s))}
	b.arena.WriteString(s)
	return sp
}

// spaced writes words between spaces (" a b "), or nothing for none.
func (b *indexBuilder) spaced(words []string) span {
	if len(words) == 0 {
		return span{uint32(b.arena.Len()), 0}
	}
	off := b.arena.Len()
	for _, w := range words {
		b.arena.WriteByte(' ')
		b.arena.WriteString(w)
	}
	b.arena.WriteByte(' ')
	return span{uint32(off), uint32(b.arena.Len() - off)}
}

// add writes n's entry, with attrs the words of the annotations on it, counting its words by d.
func (b *indexBuilder) add(n graph.Node, attrs []string, d int32) {
	k, ok := b.fileOf[n.File]
	if !ok {
		k = uint32(len(b.files))
		b.fileOf[n.File] = k
		b.files = append(b.files, searchFile{path: b.put(n.File), lower: b.put(strings.ToLower(n.File)), test: TestPath(n.File)})
	}
	e := searchEntry{id: b.put(n.ID), name: b.put(normName(n.Name)), nameLen: uint32(len(n.Name)), file: k}
	words := foldWords(b.words[:0], nameWords(n.Name))
	e.words = b.spaced(words)
	nw := len(words)
	words = foldWords(words, plainWords(n.Doc))
	e.doc = b.spaced(words[nw:])
	e.attrs = b.spaced(foldWords(nil, attrs))
	e.grams, e.docGrams = b.grams(&e)
	b.countWords(words, d)
	b.words = words
	b.entries = append(b.entries, e)
}

// foldWords appends to dst the stem of each of words a term can meet (three letters or more:
// a question's terms are, and stem keeps them so) that the words appended since dst's length do
// not hold yet.
func foldWords(dst, words []string) []string {
	from := len(dst)
	for _, w := range words {
		if len(w) < 3 {
			continue
		}
		if w = stem(w); !slices.Contains(dst[from:], w) {
			dst = append(dst, w)
		}
	}
	return dst
}

// copyEntry writes e, an entry of ix, counting its words.
func (b *indexBuilder) copyEntry(ix *searchIndex, e *searchEntry) {
	f := &ix.files[e.file]
	p := f.path.in(ix.arena)
	k, ok := b.fileOf[p]
	if !ok {
		k = uint32(len(b.files))
		b.fileOf[p] = k
		b.files = append(b.files, searchFile{path: b.put(p), lower: b.put(f.lower.in(ix.arena)), test: f.test})
	}
	in := func(s span) span { return b.put(s.in(ix.arena)) }
	b.entries = append(b.entries, searchEntry{id: in(e.id), name: in(e.name), words: in(e.words), doc: in(e.doc),
		attrs: in(e.attrs), file: k, nameLen: e.nameLen, grams: e.grams, docGrams: e.docGrams})
	b.countWords(ix.entryWords(e), 1)
}

// grams is e's grams and docGrams, from what the builder's arena holds of it so far.
func (b *indexBuilder) grams(e *searchEntry) (grams, docGrams uint64) {
	a := b.arena.String()
	return gramsOf(gramsOf(gramsOf(0, e.name.in(a)), e.words.in(a)), e.attrs.in(a)), gramsOf(0, e.doc.in(a))
}

// countWords adds d to the count of each distinct word of words.
func (b *indexBuilder) countWords(words []string, d int32) {
	clear(b.seen)
	for _, w := range words {
		if !b.seen[w] {
			b.seen[w] = true
			b.df[w] += d
		}
	}
}

// finish is the index of what was added: entries by id, files by path; with flat, the word
// counts as a flat index keeps them (sorted, in the arena), else as a layer's dfDelta.
func (b *indexBuilder) finish(flat bool) *searchIndex {
	ix := &searchIndex{entries: b.entries}
	if flat {
		words := make([]string, 0, len(b.df))
		for w, c := range b.df {
			if c > 0 {
				words = append(words, w)
			}
		}
		slices.Sort(words)
		ix.df = make([]dfWord, len(words))
		for i, w := range words {
			ix.df[i] = dfWord{b.put(w), b.df[w]}
		}
	} else {
		ix.dfDelta = b.df
	}
	// The builder grows by doubling: the arena keeps only its bytes.
	ix.arena = strings.Clone(b.arena.String())
	slices.SortFunc(ix.entries, func(x, y searchEntry) int { return strings.Compare(x.id.in(ix.arena), y.id.in(ix.arena)) })
	order := make([]uint32, len(b.files))
	for i := range order {
		order[i] = uint32(i)
	}
	slices.SortFunc(order, func(x, y uint32) int {
		return strings.Compare(b.files[x].path.in(ix.arena), b.files[y].path.in(ix.arena))
	})
	renum := make([]uint32, len(b.files))
	ix.files = make([]searchFile, len(b.files))
	for k, old := range order {
		renum[old] = uint32(k)
		ix.files[k] = b.files[old]
	}
	for i := range ix.entries {
		e := &ix.entries[i]
		e.file = renum[e.file]
		ix.files[e.file].n++
	}
	var at uint32
	for k := range ix.files {
		ix.files[k].first = at
		at += ix.files[k].n
		ix.files[k].n = 0
	}
	ix.byFile = make([]uint32, len(ix.entries))
	for i, e := range ix.entries {
		f := &ix.files[e.file]
		ix.byFile[f.first+f.n] = uint32(i)
		f.n++
	}
	ix.n = len(ix.entries)
	return ix
}

// fileIndex is the index in ix.files of the file at p.
func (ix *searchIndex) fileIndex(p string) (int, bool) {
	return slices.BinarySearchFunc(ix.files, p, func(f searchFile, p string) int { return strings.Compare(f.path.in(ix.arena), p) })
}

// entryIndex is the index in ix.entries of the declaration id.
func (ix *searchIndex) entryIndex(id string) (int, bool) {
	return slices.BinarySearchFunc(ix.entries, id, func(e searchEntry, id string) int { return strings.Compare(e.id.in(ix.arena), id) })
}

// entryWords are the words e counts in df: its name's and its doc's.
func (ix *searchIndex) entryWords(e *searchEntry) []string {
	return append(strings.Fields(e.words.in(ix.arena)), strings.Fields(e.doc.in(ix.arena))...)
}

// count is how many entries w is a name's or a doc's word of.
func (ix *searchIndex) count(w string) int {
	if ix.base != nil {
		return ix.base.count(w) + int(ix.dfDelta[w])
	}
	if i, ok := slices.BinarySearchFunc(ix.df, w, func(d dfWord, w string) int { return strings.Compare(d.word.in(ix.arena), w) }); ok {
		return int(ix.df[i].count)
	}
	return 0
}

// HubDegree is the degree from which a node is more connected than all but about a hundredth of
// the graph's nodes (and 50 at least): a walk lists it and does not go through it
// ([graph.WalkOptions]).
func (s *Search) HubDegree() int { return s.hub }

// idf is how much a match on word w says: rare words more.
func (ix *searchIndex) idf(w string) float64 {
	return math.Log(1 + float64(ix.n)/float64(1+ix.count(w)))
}

// ranked is a declaration (its id and folded name) and its score.
type ranked struct {
	id, name string
	nameLen  int
	score    float64
}

// testWords make a question about tests, where tests are seeds too.
var testWords = map[string]bool{"test": true, "tests": true, "spec": true, "specs": true, "tested": true, "testing": true}

// questionStopWords are a question's words that name nothing in code.
var questionStopWords = map[string]bool{
	"how": true, "what": true, "why": true, "when": true, "where": true, "which": true, "who": true, "whom": true,
	"whose": true, "does": true, "did": true, "are": true, "was": true, "were": true, "been": true, "being": true,
	"can": true, "could": true, "should": true, "would": true, "will": true, "shall": true, "may": true,
	"might": true, "must": true, "has": true, "have": true, "had": true, "the": true, "and": true, "but": true,
	"not": true, "for": true, "from": true, "with": true, "without": true, "into": true, "onto": true, "off": true,
	"that": true, "this": true, "these": true, "those": true, "there": true, "here": true, "its": true,
	"their": true, "them": true, "they": true, "about": true, "any": true, "all": true, "some": true, "more": true,
	"same": true, "one": true, "our": true, "your": true, "his": true, "her": true, "get": true, "gets": true,
}

// Terms are a question's searchable words: lower-cased, three letters or more, the question's
// stop words dropped (unless that leaves none), then each alias term one of whose outside words
// or phrases the question says.
func Terms(question string, aliases map[string][]string) []string {
	words := plainWords(question)
	var terms, all []string
	for _, w := range words {
		w = normName(w)
		if len(w) < 3 || slices.Contains(all, w) {
			continue
		}
		all = append(all, w)
		if !questionStopWords[w] {
			terms = append(terms, w)
		}
	}
	if len(terms) == 0 {
		terms = all
	}
	said := " " + strings.Join(words, " ") + " "
	names := make([]string, 0, len(aliases))
	for term := range aliases {
		names = append(names, term)
	}
	slices.Sort(names)
	for _, term := range names {
		for _, outside := range aliases[term] {
			phrase := strings.Join(plainWords(outside), " ")
			if phrase != "" && strings.Contains(said, " "+phrase+" ") {
				if t := normName(term); t != "" && !slices.Contains(terms, t) {
					terms = append(terms, t)
				}
				break
			}
		}
	}
	return terms
}

// Rank is the id of every declaration terms match, best first.
func (s *Search) Rank(terms []string) []string {
	r, _ := s.score(terms)
	ids := make([]string, len(r))
	for i, x := range r {
		ids[i] = x.id
	}
	return ids
}

// Seeds are where an answer to terms starts: up to three declarations within a fifth of the top
// score, then the best match of each term in turn, one declaration per name.
func (s *Search) Seeds(terms []string) []graph.Node {
	order, best := s.score(terms)
	if len(order) == 0 {
		return nil
	}
	var seeds []graph.Node
	names := map[string]bool{}
	add := func(r ranked) {
		if names[r.name] {
			return
		}
		if n, ok := s.g.Node(r.id); ok {
			names[r.name] = true
			seeds = append(seeds, n)
		}
	}
	top := order[0].score
	for _, r := range order {
		if len(seeds) >= 3 || len(seeds) > 0 && r.score < top*0.2 {
			break
		}
		add(r)
	}
	for _, t := range terms {
		if b, ok := best[t]; ok {
			add(b)
		}
	}
	return seeds
}

func (s *Search) score(terms []string) ([]ranked, map[string]ranked) {
	if s.scored.best != nil && slices.Equal(s.scored.terms, terms) {
		return s.scored.ranked, s.scored.best
	}
	out, best := s.scoreAll(terms)
	s.scored.terms, s.scored.ranked, s.scored.best = slices.Clone(terms), out, best
	return out, best
}

// term is a question's term as scoring reads it: t, its stem st between spaces (" st ", as an
// entry's words are written) and its weight.
type term struct {
	t, st, spaced string
	w             float64
	// grams are t's pairs of bytes and spacedGrams spaced's (gramsOf): a name lacking the first
	// does not hold t, words, a doc or attrs lacking the second do not hold spaced.
	grams, spacedGrams uint64
}

// scoreStretch is the fewest entries a goroutine of scoreAll scores.
var scoreStretch = 8192

func (s *Search) scoreAll(terms []string) ([]ranked, map[string]ranked) {
	aboutTests := slices.ContainsFunc(terms, func(t string) bool { return testWords[t] })
	joined := strings.Join(terms, "")
	joinedWeight := 1.0
	ts := make([]term, len(terms))
	for i, t := range terms {
		st := stem(t)
		ts[i] = term{t: t, st: st, spaced: " " + st + " ", w: s.idf(st), grams: gramsOf(0, t), spacedGrams: gramsOf(0, " "+st+" ")}
		joinedWeight = max(joinedWeight, ts[i].w)
	}
	joinedGrams := gramsOf(0, joined)
	// part is one stretch of an index's entries scored on its own goroutine: its matches and the
	// best match of each term; the parts merge in order, and better is a total order, so the
	// answer is the same however the entries were split.
	type part struct {
		out  []ranked
		best map[string]ranked
	}
	// scoreRange scores ix's entries lo to hi but those hide marks; inPath says whether each
	// file's path holds each term.
	scoreRange := func(ix *searchIndex, hide bitset, inPath []bool, lo, hi int, p *part) {
		for i := lo; i < hi; i++ {
			if hide.has(i) {
				continue
			}
			e := &ix.entries[i]
			if ix.files[e.file].test && !aboutTests {
				continue
			}
			// No term can match an entry whose pairs of bytes hold none of its forms and whose
			// path holds none: it scores nothing.
			maybe := len(ts) > 1 && gramsIn(joinedGrams, e.grams)
			for j := 0; j < len(ts) && !maybe; j++ {
				t := &ts[j]
				maybe = gramsIn(t.grams, e.grams) || gramsIn(t.spacedGrams, e.grams) || gramsIn(t.spacedGrams, e.docGrams) ||
					inPath[int(e.file)*len(ts)+j]
			}
			if !maybe {
				continue
			}
			name, words, doc, attrs := e.name.in(ix.arena), e.words.in(ix.arena), e.doc.in(ix.arena), e.attrs.in(ix.arena)
			score, tiered, matched := 0.0, 0.0, 0
			if len(ts) > 1 {
				if name == joined {
					score += matchExact * 10 * joinedWeight
				} else if strings.HasPrefix(name, joined) {
					score += matchPrefix * 10 * joinedWeight
				}
			}
			for j := range ts {
				t := &ts[j]
				tier, flat := 0.0, 0.0
				switch {
				case name == t.t:
					tier = matchExact * t.w
				case strings.HasPrefix(name, t.t):
					tier = matchPrefix * t.w
				case len(t.st) >= 3 && strings.Contains(words, t.spaced):
					tier = matchWord * t.w
				case strings.Contains(name, t.t):
					flat += matchSubstring * t.w
				}
				if tier > 0 || flat > 0 {
					matched++
				}
				if doc != "" && gramsIn(t.spacedGrams, e.docGrams) && strings.Contains(doc, t.spaced) {
					flat += matchDoc * t.w
				}
				if attrs != "" && strings.Contains(attrs, t.spaced) {
					flat += matchAttr * t.w
				}
				if inPath[int(e.file)*len(ts)+j] {
					flat += matchPath * t.w
				}
				score += flat
				tiered += tier
				if single := tier + flat; single > 0 {
					r := ranked{e.id.in(ix.arena), name, int(e.nameLen), single}
					if b, ok := p.best[t.t]; !ok || better(r, b) {
						p.best[t.t] = r
					}
				}
			}
			if tiered > 0 {
				share := float64(matched) / float64(len(ts))
				score += tiered * share * share
			}
			if score > 0 {
				p.out = append(p.out, ranked{e.id.in(ix.arena), name, int(e.nameLen), score})
			}
		}
		slices.SortFunc(p.out, cmpRanked)
	}
	var parts []*part
	// scoreIndex scores ix's entries but those hide marks, a stretch of scoreStretch or more
	// on each of up to GOMAXPROCS goroutines.
	scoreIndex := func(ix *searchIndex, hide bitset) {
		// Whether each file's path holds each term, once per file.
		inPath := make([]bool, len(ix.files)*len(ts))
		for k := range ix.files {
			if ix.files[k].test && !aboutTests {
				continue
			}
			lower := ix.files[k].lower.in(ix.arena)
			for j := range ts {
				inPath[k*len(ts)+j] = strings.Contains(lower, ts[j].t)
			}
		}
		n := len(ix.entries)
		workers := max(1, min(runtime.GOMAXPROCS(0), n/scoreStretch))
		var wg sync.WaitGroup
		for w := range workers {
			p := &part{best: map[string]ranked{}}
			parts = append(parts, p)
			lo, hi := n*w/workers, n*(w+1)/workers
			if w == workers-1 {
				scoreRange(ix, hide, inPath, lo, hi, p)
				continue
			}
			wg.Go(func() { scoreRange(ix, hide, inPath, lo, hi, p) })
		}
		wg.Wait()
	}
	if s.base != nil {
		scoreIndex(s.base, s.hide)
	}
	scoreIndex(s.searchIndex, nil)
	best := map[string]ranked{}
	outs := make([][]ranked, len(parts))
	for i, p := range parts {
		outs[i] = p.out
		for t, r := range p.best {
			if b, ok := best[t]; !ok || better(r, b) {
				best[t] = r
			}
		}
	}
	// The parts' sorted matches merged a pair at a time.
	for len(outs) > 1 {
		var next [][]ranked
		for i := 0; i < len(outs); i += 2 {
			if i+1 == len(outs) {
				next = append(next, outs[i])
				break
			}
			next = append(next, mergeRanked(outs[i], outs[i+1]))
		}
		outs = next
	}
	var out []ranked
	if len(outs) == 1 {
		out = outs[0]
	}
	return out, best
}

// cmpRanked is better as a comparison: the better first.
func cmpRanked(a, b ranked) int {
	if better(a, b) {
		return -1
	}
	if better(b, a) {
		return 1
	}
	return 0
}

// mergeRanked is a and b, each sorted by better, merged in one sorted slice.
func mergeRanked(a, b []ranked) []ranked {
	out := make([]ranked, 0, len(a)+len(b))
	for len(a) > 0 && len(b) > 0 {
		if better(b[0], a[0]) {
			out, b = append(out, b[0]), b[1:]
		} else {
			out, a = append(out, a[0]), a[1:]
		}
	}
	return append(append(out, a...), b...)
}

// better orders matches: the higher score, then the shorter name, then the id.
func better(a, b ranked) bool {
	if a.score != b.score {
		return a.score > b.score
	}
	if c := cmp.Compare(a.nameLen, b.nameLen); c != 0 {
		return c < 0
	}
	return a.id < b.id
}

// normName is a name lower-cased with what is not a letter or digit dropped.
func normName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// nameWords are an identifier's words, lower-cased: claimFreeRoom is claim, free, room;
// WEEKEND_PERCENT is weekend, percent; HTTPServer is http, server.
func nameWords(name string) []string {
	var words []string
	rs := []rune(name)
	start := -1
	flush := func(end int) {
		if start >= 0 && end > start {
			words = append(words, strings.ToLower(string(rs[start:end])))
		}
		start = -1
	}
	for i, r := range rs {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush(i)
			continue
		}
		if start < 0 {
			start = i
			continue
		}
		prev := rs[i-1]
		switch {
		case unicode.IsUpper(r) && unicode.IsLower(prev),
			unicode.IsDigit(r) != unicode.IsDigit(prev),
			unicode.IsUpper(r) && unicode.IsUpper(prev) && i+1 < len(rs) && unicode.IsLower(rs[i+1]):
			flush(i)
			start = i
		}
	}
	flush(len(rs))
	return words
}

// plainWords are the lower-cased words of prose, split at anything but letters and digits.
func plainWords(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// stem folds a word to the form its inflections share, enough to meet a name's words: plurals
// (errors, passwords, queries) and the past tense (booked). Not a stemmer: it never shortens a word
// below four letters.
func stem(w string) string {
	n := len(w)
	switch {
	case n > 4 && strings.HasSuffix(w, "ies"):
		return w[:n-3] + "y"
	case n > 4 && (strings.HasSuffix(w, "sses") || strings.HasSuffix(w, "xes") || strings.HasSuffix(w, "ches") || strings.HasSuffix(w, "shes")):
		return w[:n-2]
	case n > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") && !strings.HasSuffix(w, "us"):
		return w[:n-1]
	case n > 5 && strings.HasSuffix(w, "ed"):
		return w[:n-2]
	}
	return w
}
