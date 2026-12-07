package query

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"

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
// A Search is one question's view: the index is built once per graph contents (Graph.Memo), and
// the degrees a walk asks for are counted as it asks.
type Search struct {
	*searchIndex
	g      *graph.Graph
	degree map[string]int
	// scored is the last terms' scores: Seeds and Rank of one question score once.
	scored struct {
		terms  []string
		ranked []ranked
		best   map[string]ranked
	}
}

// searchIndex is what a Search reads, kept per graph contents: copies only, no string of the
// graph's own (a mapped graph's bytes go with it).
type searchIndex struct {
	entries []searchEntry
	// df counts the entries each word is a name's word or a doc's word of.
	df map[string]int
	// hub is the edge count from which a node is a hub: the 99th percentile of a sample of the
	// graph's nodes, and 50 at least.
	hub int
}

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

type searchEntry struct {
	id string
	// name is the name lower-cased with its separators dropped ("weekendpercent"); nameLen the
	// declared name's length, which breaks ties.
	name    string
	nameLen int
	words   []string // the name's words, folded (stem)
	// doc and attrs are the folded words of the doc summary and of the annotations on it, each
	// between spaces (" rate rule ").
	doc, attrs string
	path       string
	test       bool
}

// SearchOf is the search over g's declarations; the index is built once per graph contents.
func SearchOf(g *graph.Graph) *Search {
	ix := g.Memo("query.search", func() any { return newSearchIndex(g) }).(*searchIndex)
	return &Search{searchIndex: ix, g: g, degree: map[string]int{}}
}

// hubSample is one node in how many whose degree the hub threshold is taken from.
const hubSample = 64

func newSearchIndex(g *graph.Graph) *searchIndex {
	s := &searchIndex{df: map[string]int{}}
	var degrees []int
	seen := map[string]bool{}
	i := 0
	g.Nodes(func(n graph.Node) bool {
		if i++; i%hubSample == 0 {
			degrees = append(degrees, len(g.Outgoing(n.ID))+len(g.Incoming(n.ID)))
		}
		if n.Type != graph.SymbolNode || !n.Declared() || isLocal(n.ID) || n.File == "" {
			return true
		}
		switch n.Kind {
		case graph.KindParameter, graph.KindVariable, graph.KindModule:
			return true
		}
		e := searchEntry{id: strings.Clone(n.ID), name: normName(n.Name), nameLen: len(n.Name),
			path: strings.Clone(strings.ToLower(n.File)), test: TestPath(n.File)}
		if e.name == "" {
			return true
		}
		for _, w := range nameWords(n.Name) {
			e.words = append(e.words, stem(w))
		}
		var doc []string
		for _, w := range plainWords(n.Doc) {
			doc = append(doc, stem(w))
		}
		if len(doc) > 0 {
			e.doc = " " + strings.Join(doc, " ") + " "
		}
		var attrs []string
		for _, ed := range g.Outgoing(n.ID, graph.RelReference, graph.RelRead, graph.RelTypeRef) {
			if ed.Context != ContextAnnotation || ed.File != n.File || !ed.Span.Less(n.Span) {
				continue
			}
			if a, ok := g.Node(ed.To); ok {
				for _, w := range nameWords(a.Name) {
					attrs = append(attrs, stem(w))
				}
			}
		}
		if len(attrs) > 0 {
			e.attrs = " " + strings.Join(attrs, " ") + " "
		}
		clear(seen)
		for _, w := range e.words {
			seen[w] = true
		}
		for _, w := range doc {
			seen[w] = true
		}
		for w := range seen {
			s.df[w]++
		}
		s.entries = append(s.entries, e)
		return true
	})
	slices.Sort(degrees)
	s.hub = 50
	if len(degrees) > 0 {
		s.hub = max(50, degrees[min(len(degrees)-1, len(degrees)*99/100)])
	}
	return s
}

// Degree is how many edges a node has.
func (s *Search) Degree(id string) int {
	d, ok := s.degree[id]
	if !ok {
		d = len(s.g.Outgoing(id)) + len(s.g.Incoming(id))
		s.degree[id] = d
	}
	return d
}

// Hub reports whether a node is more connected than all but about a hundredth of the graph's
// nodes (and has 50 edges or more): a walk lists it and does not go through it.
func (s *Search) Hub(id string) bool { return s.Degree(id) >= s.hub }

// idf is how much a match on word w says: rare words more.
func (s *searchIndex) idf(w string) float64 {
	return math.Log(1 + float64(len(s.entries))/float64(1+s.df[w]))
}

// ranked is a declaration (its entry) and its score.
type ranked struct {
	e     *searchEntry
	score float64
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
		ids[i] = x.e.id
	}
	return ids
}

// Seeds are where an answer to terms starts: up to three declarations within a fifth of the top
// score, then the best match of each term in turn, one declaration per name.
func (s *Search) Seeds(terms []string) []graph.Node {
	ranked, best := s.score(terms)
	if len(ranked) == 0 {
		return nil
	}
	var seeds []graph.Node
	names := map[string]bool{}
	add := func(e *searchEntry) {
		if names[e.name] {
			return
		}
		if n, ok := s.g.Node(e.id); ok {
			names[e.name] = true
			seeds = append(seeds, n)
		}
	}
	top := ranked[0].score
	for _, r := range ranked {
		if len(seeds) >= 3 || len(seeds) > 0 && r.score < top*0.2 {
			break
		}
		add(r.e)
	}
	for _, t := range terms {
		if b, ok := best[t]; ok {
			add(b.e)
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

func (s *Search) scoreAll(terms []string) ([]ranked, map[string]ranked) {
	aboutTests := slices.ContainsFunc(terms, func(t string) bool { return testWords[t] })
	joined := strings.Join(terms, "")
	joinedWeight := 1.0
	for _, t := range terms {
		joinedWeight = max(joinedWeight, s.idf(stem(t)))
	}
	var out []ranked
	best := map[string]ranked{}
	for i := range s.entries {
		e := &s.entries[i]
		if e.test && !aboutTests {
			continue
		}
		score, tiered, matched := 0.0, 0.0, 0
		if len(terms) > 1 {
			if e.name == joined {
				score += matchExact * 10 * joinedWeight
			} else if strings.HasPrefix(e.name, joined) {
				score += matchPrefix * 10 * joinedWeight
			}
		}
		for _, t := range terms {
			st := stem(t)
			w := s.idf(st)
			tier, flat := 0.0, 0.0
			switch {
			case e.name == t:
				tier = matchExact * w
			case strings.HasPrefix(e.name, t):
				tier = matchPrefix * w
			case len(st) >= 3 && slices.Contains(e.words, st):
				tier = matchWord * w
			case strings.Contains(e.name, t):
				flat += matchSubstring * w
			}
			if tier > 0 || flat > 0 {
				matched++
			}
			if e.doc != "" && strings.Contains(e.doc, " "+st+" ") {
				flat += matchDoc * w
			}
			if e.attrs != "" && strings.Contains(e.attrs, " "+st+" ") {
				flat += matchAttr * w
			}
			if strings.Contains(e.path, t) {
				flat += matchPath * w
			}
			score += flat
			tiered += tier
			if single := tier + flat; single > 0 {
				if b, ok := best[t]; !ok || better(ranked{e, single}, b) {
					best[t] = ranked{e, single}
				}
			}
		}
		if tiered > 0 {
			share := float64(matched) / float64(len(terms))
			score += tiered * share * share
		}
		if score > 0 {
			out = append(out, ranked{e, score})
		}
	}
	slices.SortFunc(out, func(a, b ranked) int {
		if better(a, b) {
			return -1
		}
		if better(b, a) {
			return 1
		}
		return 0
	})
	return out, best
}

// better orders matches: the higher score, then the shorter name, then the id.
func better(a, b ranked) bool {
	if a.score != b.score {
		return a.score > b.score
	}
	if c := cmp.Compare(a.e.nameLen, b.e.nameLen); c != 0 {
		return c < 0
	}
	return a.e.id < b.e.id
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
