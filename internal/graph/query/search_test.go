package query

import (
	"fmt"
	"maps"
	"slices"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

func TestNameWords(t *testing.T) {
	for in, want := range map[string][]string{
		"claimFreeRoom":   {"claim", "free", "room"},
		"WEEKEND_PERCENT": {"weekend", "percent"},
		"HTTPServer":      {"http", "server"},
		"ApiErrors":       {"api", "errors"},
		"price":           {"price"},
		"v2Client":        {"v", "2", "client"},
		"":                nil,
	} {
		if got := nameWords(in); !slices.Equal(got, want) {
			t.Errorf("nameWords(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStem(t *testing.T) {
	for in, want := range map[string]string{
		"errors": "error", "passwords": "password", "queries": "query", "booked": "book", "classes": "class",
		"matches": "match", "status": "status", "pass": "pass", "bus": "bus", "rate": "rate", "used": "used",
	} {
		if got := stem(in); got != want {
			t.Errorf("stem(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTerms(t *testing.T) {
	aliases := map[string][]string{"PricingPolicy": {"tariff", "nightly rate"}, "FrontDesk": {"check-in"}}
	for _, c := range []struct {
		question string
		want     []string
	}{
		{"where is the weekend uplift applied", []string{"weekend", "uplift", "applied"}},
		{"what is the tariff", []string{"tariff", "pricingpolicy"}},
		{"which nightly rate applies", []string{"nightly", "rate", "applies", "pricingpolicy"}},
		{"is the rate nightly", []string{"rate", "nightly"}}, // a phrase alias needs its words in order
		{"who handles check-in", []string{"handles", "check", "frontdesk"}},
		{"how is it", []string{"how"}}, // stop words only: kept, so the question still searches
		{"Shop.total and Cart", []string{"shop", "total", "cart"}},
	} {
		if got := Terms(c.question, aliases); !slices.Equal(got, c.want) {
			t.Errorf("Terms(%q) = %q, want %q", c.question, got, c.want)
		}
	}
}

// A graph's index is built once per contents; each question gets its own view.
func TestSearchOfIsPerGraph(t *testing.T) {
	a, b := graph.NewLinker("a").Graph(), graph.NewLinker("b").Graph()
	if SearchOf(a).searchIndex != SearchOf(a).searchIndex {
		t.Error("a second SearchOf built the index again")
	}
	if SearchOf(a) == SearchOf(a) {
		t.Error("two questions share one view")
	}
	if SearchOf(b).g != b {
		t.Error("the view is not of its graph")
	}
}

// searchFrags are three files with doc summaries, an annotation and a test source.
func searchFrags() []*graph.Fragment {
	const (
		rates   = "lang . . . p/Rates#"
		weekend = "lang . . . p/Rates#WEEKEND_PERCENT."
		apply   = "lang . . . p/Rates#applyWeekend()."
		errs    = "lang . . . p/Errors#"
		missing = "lang . . . p/Errors#notFound()."
		handler = "lang . . . p/ExceptionHandler#"
		rtest   = "lang . . . p/RatesTest#"
		rcase   = "lang . . . p/RatesTest#weekendRate()."
	)
	decl := func(sym string, kind graph.DeclKind, name, parent string, line int, doc string) graph.Decl {
		return graph.Decl{Symbol: sym, Kind: kind, Name: name, Parent: parent, Span: graph.SpanOn(line, 3, 3+len(name)), Doc: doc}
	}
	r := frag("p/Rates.x", graph.Exact, "code")
	r.Decls = []graph.Decl{decl(rates, graph.KindType, "Rates", "", 1, "The weekend and holiday rate rules."),
		decl(weekend, graph.KindConstant, "WEEKEND_PERCENT", rates, 2, ""),
		decl(apply, graph.KindMethod, "applyWeekend", rates, 3, "Applies the weekend uplift to a nightly rate.")}
	e := frag("p/Errors.x", graph.Exact, "code")
	e.Decls = []graph.Decl{decl(errs, graph.KindType, "Errors", "", 1, ""), decl(missing, graph.KindMethod, "notFound", errs, 3, "")}
	e.Refs = []graph.Ref{{From: missing, To: handler, Rel: graph.RelReference, Context: ContextAnnotation, Span: graph.SpanOn(2, 1, 2)}}
	h := frag("p/ExceptionHandler.x", graph.Exact, "code")
	h.Decls = []graph.Decl{decl(handler, graph.KindType, "ExceptionHandler", "", 1, "")}
	tst := frag("p/RatesTest.x", graph.Exact, "code")
	tst.Decls = []graph.Decl{decl(rtest, graph.KindType, "RatesTest", "", 1, ""), decl(rcase, graph.KindMethod, "weekendRate", rtest, 2, "")}
	return []*graph.Fragment{r, e, h, tst}
}

// An overlaid graph's search (its base's index with what the overlay changed laid over it)
// ranks and scores as the search of the same graph built from scratch, through edits that add,
// drop and change declarations, their docs and annotations, and remove a file.
func TestSearchOnOverlay(t *testing.T) {
	questions := [][]string{{"weekend", "rate"}, {"handles", "exception"}, {"weekend", "test"}, {"rate"}, {"holiday"},
		{"uplift", "nightly"}, {"missing"}, {"refund"}, {"surcharge"}}
	for _, c := range []struct {
		name string
		edit func(l *graph.Linker, frags []*graph.Fragment) error
	}{
		{"a doc changes", func(l *graph.Linker, f []*graph.Fragment) error {
			f[0].Decls[0].Doc = "The holiday surcharge rules."
			return l.Put(f[0])
		}},
		{"a declaration is added and one dropped", func(l *graph.Linker, f []*graph.Fragment) error {
			f[0].Decls = append(f[0].Decls[:1], graph.Decl{Symbol: "lang . . . p/Rates#refund().", Kind: graph.KindMethod,
				Name: "refund", Parent: f[0].Decls[0].Symbol, Span: graph.SpanOn(5, 3, 9), Doc: "Refunds a weekend stay."})
			return l.Put(f[0])
		}},
		{"an annotation goes", func(l *graph.Linker, f []*graph.Fragment) error {
			f[1].Refs = nil
			return l.Put(f[1])
		}},
		{"a file is removed", func(l *graph.Linker, f []*graph.Fragment) error {
			return l.RemoveUnit(f[0].Unit, f[0].Tier)
		}},
		{"a test file changes", func(l *graph.Linker, f []*graph.Fragment) error {
			f[3].Decls[1].Name, f[3].Decls[1].Doc = "missingRate", "A missing weekend rate."
			return l.Put(f[3])
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := graph.NewLinker("q")
			frags := searchFrags()
			for _, f := range frags {
				if err := l.Put(f); err != nil {
					t.Fatal(err)
				}
			}
			base := l.Graph()
			SearchOf(base) // the base's index, which the overlay's lies over
			if err := c.edit(l, frags); err != nil {
				t.Fatal(err)
			}
			over := l.Graph()
			if ok, _ := over.Overlaid(); !ok {
				t.Fatal("expected an overlaid graph")
			}
			if SearchOf(over).base == nil {
				t.Fatal("the overlay's index is not laid over its base's")
			}
			scratch := l.Compact()
			// A base written from the overlaid graph (a merge) shares its memo: its index is the
			// layer, merged into one flat piece for the layers laid over it next.
			flat := &Search{searchIndex: SearchOf(over).flatten(), g: scratch}
			if flat.base != nil {
				t.Fatal("flatten left a layer")
			}
			for _, terms := range questions {
				a, ab := SearchOf(over).scoreAll(terms)
				b, bb := SearchOf(scratch).scoreAll(terms)
				if !slices.Equal(a, b) || !maps.Equal(ab, bb) {
					t.Errorf("%q: overlay %v\nscratch %v", terms, a, b)
				}
				if f, fb := flat.scoreAll(terms); !slices.Equal(f, b) || !maps.Equal(fb, bb) {
					t.Errorf("%q: flattened %v\nscratch %v", terms, f, b)
				}
				for _, w := range terms {
					if x, y := SearchOf(over).idf(w), SearchOf(scratch).idf(w); x != y {
						t.Errorf("idf(%q): overlay %v, scratch %v", w, x, y)
					}
				}
			}
		})
	}
}

// Scoring split over goroutines (a stretch of entries each, merged) answers as one pass does,
// whatever the stretch: the matches in the same order and the same best match of each term.
func TestScoreInParts(t *testing.T) {
	words := []string{"weekend", "rate", "room", "claim", "free", "night", "refund", "holiday"}
	l := graph.NewLinker("q")
	for i := range 40 {
		f := frag(fmt.Sprintf("p/F%d.x", i), graph.Exact, "code")
		for j := range 9 {
			name := words[(i+j)%len(words)] + words[(i*j)%len(words)]
			f.Decls = append(f.Decls, graph.Decl{Symbol: fmt.Sprintf("lang . . . p/F%d#%s%d().", i, name, j), Kind: graph.KindMethod,
				Name: name, Span: graph.SpanOn(j+1, 3, 3+len(name)), Doc: "The " + words[j%len(words)] + " rule."})
		}
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	s := SearchOf(l.Graph())
	defer func(n int) { scoreStretch = n }(scoreStretch)
	for _, terms := range [][]string{{"weekend", "rate"}, {"room"}, {"claim", "free", "room"}, {"rule"}, {"absent"}} {
		scoreStretch = 1 << 20
		want, wantBest := s.scoreAll(terms)
		for _, stretch := range []int{1, 7, 50} {
			scoreStretch = stretch
			if got, best := s.scoreAll(terms); !slices.Equal(got, want) || !maps.Equal(best, wantBest) {
				t.Errorf("%q in stretches of %d: %v %v\nwant %v %v", terms, stretch, got, best, want, wantBest)
			}
		}
	}
}
