package query

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// A workspace in the made-up language "lang" whose files import each other three ways:
//
//	m/dates.x       function fmt, constant ZERO; imported as a file (a module path) by m/a.x,
//	                re-exported by m/index.x, imported by m/test/dates_test.x; fmt called by
//	                m/b.x through m/index.x (a use without an import of it)
//	p/one.x         package p (its declaration), type One; q/main.x imports the package
//	p/two.x         type Two in package p (no package declaration of its own); One uses it
//	r/Lone.x        type Lone, nothing imports or uses it
//	r/Typed.x       type Typed, imported by name (a declaration's import) from s/User.x
//	app.env         an anchor file: no declarations, nothing imports it
const (
	sFmt   = "lang . . . m/dates/fmt()."
	sZero  = "lang . . . m/dates/ZERO."
	sPkg   = "lang . . . p/"
	sOne   = "lang . . . p/One#"
	sTwo   = "lang . . . p/Two#"
	sLone  = "lang . . . r/Lone#"
	sTyped = "lang . . . r/Typed#"
)

func importsFixture() []*graph.Fragment {
	mod := func(f *graph.Fragment, text, rel string, line int) {
		f.Mentions = append(f.Mentions, graph.Mention{Kind: graph.MentionModule, Text: text, Rel: rel, Span: graph.LineSpan(line), Suffixes: []string{".x"}})
	}
	dates := frag("m/dates.x", graph.Syntactic, "code")
	dates.Decls = []graph.Decl{
		{Symbol: sFmt, Kind: graph.KindFunction, Name: "fmt", Span: graph.SpanOn(1, 17, 20)},
		{Symbol: sZero, Kind: graph.KindConstant, Name: "ZERO", Span: graph.SpanOn(2, 14, 18)},
	}
	a := frag("m/a.x", graph.Syntactic, "code")
	mod(a, "m/dates", graph.RelImport, 1)
	index := frag("m/index.x", graph.Syntactic, "code")
	mod(index, "m/dates", graph.RelExports, 1)
	tst := frag("m/test/dates_test.x", graph.Syntactic, "code")
	mod(tst, "m/dates", graph.RelImport, 1)
	mod(tst, "m/dates", graph.RelImport, 3)
	b := frag("m/b.x", graph.Syntactic, "code")
	b.Refs = []graph.Ref{{To: sFmt, Rel: graph.RelCall, Span: graph.SpanOn(4, 3, 6)}}

	one := frag("p/one.x", graph.Exact, "code")
	one.Decls = []graph.Decl{
		{Symbol: sPkg, Kind: graph.KindModule, Name: "p", Span: graph.SpanOn(1, 9, 10)},
		{Symbol: sOne, Kind: graph.KindType, Name: "One", Span: graph.SpanOn(3, 6, 9)},
	}
	one.Refs = []graph.Ref{{From: sOne, To: sTwo, Rel: graph.RelTypeRef, Span: graph.SpanOn(4, 3, 6)}}
	two := frag("p/two.x", graph.Exact, "code")
	two.Decls = []graph.Decl{{Symbol: sTwo, Kind: graph.KindType, Name: "Two", Span: graph.SpanOn(3, 6, 9)}}
	main := frag("q/main.x", graph.Exact, "code")
	main.Refs = []graph.Ref{{To: sPkg, Rel: graph.RelImport, Span: graph.SpanOn(3, 2, 5)}, {To: sTwo, Rel: graph.RelCall, Span: graph.SpanOn(6, 2, 5)}}

	lone := frag("r/Lone.x", graph.Exact, "code")
	lone.Decls = []graph.Decl{{Symbol: sLone, Kind: graph.KindType, Name: "Lone", Span: graph.SpanOn(1, 7, 11)}}
	typed := frag("r/Typed.x", graph.Exact, "code")
	typed.Decls = []graph.Decl{{Symbol: sTyped, Kind: graph.KindType, Name: "Typed", Span: graph.SpanOn(1, 7, 12)}}
	user := frag("s/User.x", graph.Exact, "code")
	user.Refs = []graph.Ref{{To: sTyped, Rel: graph.RelImport, Span: graph.SpanOn(2, 8, 13)}, {To: sTyped, Rel: graph.RelTypeRef, Span: graph.SpanOn(5, 3, 8)}}

	env := frag("app.env", graph.Syntactic, "env")
	env.Anchors = []graph.AnchorFact{{Kind: graph.AnchorEnv, Name: "TOKEN", Rel: graph.RelDefines, Grade: graph.Declared, Span: graph.LineSpan(1)}}
	return []*graph.Fragment{dates, a, index, tst, b, one, two, main, lone, typed, user, env}
}

func TestFileUsages(t *testing.T) {
	g := build(t, importsFixture()...)
	syntactic := "Not complete: 5 of 5 files have only syntactic facts (no type checker read them), so a use there may be missed or matched by name: m/a.x, m/b.x, m/dates.x, m/index.x, m/test/dates_test.x."
	for _, c := range []struct {
		name, path, move string
		want             []string // the text's lines
		sites            []string // file:line rel of every site
	}{
		{name: "a file imported by path, re-exported, and used through the re-export", path: "m/dates.x", move: "rename(address=\"file:m/dates.x\", to=\"<new path or package>\")",
			want: []string{
				"m/dates.x is imported by 3 files in 2 directories (2 in main sources, 1 in tests):",
				syntactic,
				"  m/a.x:1",
				"  m/index.x:1 (re-exports it)",
				"  m/test/dates_test.x:1,3",
				"Used without an import of it by 1 file in 1 directory (1 in main sources, 0 in tests):",
				"  m/b.x:4",
				`To move it and rewrite its importers: rename(address="file:m/dates.x", to="<new path or package>")`,
			},
			sites: []string{"m/a.x:1 import", "m/index.x:1 exports", "m/test/dates_test.x:1 import", "m/test/dates_test.x:3 import", "m/b.x:4 call"}},
		{name: "a file whose package declaration it holds: the package's importers", path: "p/one.x",
			want: []string{
				"p/one.x is in package p, imported by 1 file in 1 directory (1 in main sources, 0 in tests):",
				"Complete: a type checker read every file that could import it, and every edge counted is bound or declared.",
				"  q/main.x:3",
			},
			sites: []string{"q/main.x:3 import"}},
		{name: "another file of the package: the package's importers (their imports alone), and the package's other files that use it", path: "p/two.x",
			want: []string{
				"p/two.x is in package p, imported by 1 file in 1 directory (1 in main sources, 0 in tests):",
				"Complete: a type checker read every file that could import it, and every edge counted is bound or declared.",
				"  q/main.x:3",
				"Used without an import of it by 1 file in 1 directory (1 in main sources, 0 in tests):",
				"  p/one.x:4",
			},
			sites: []string{"q/main.x:3 import", "p/one.x:4 type"}},
		{name: "a declaration imported by name: its import, not the uses after it", path: "r/Typed.x",
			want: []string{
				"r/Typed.x is imported by 1 file in 1 directory (1 in main sources, 0 in tests):",
				"Complete: a type checker read every file that could import it, and every edge counted is bound or declared.",
				"  s/User.x:2",
			},
			sites: []string{"s/User.x:2 import"}},
		{name: "nothing imports it", path: "r/Lone.x", move: "jk code rename file:r/Lone.x '<new path or package>'",
			want: []string{
				"No file imports r/Lone.x, and it names no anchor.",
				"Complete: a type checker read every file that could import it, and every edge counted is bound or declared.",
				"To move it and rewrite its importers: jk code rename file:r/Lone.x '<new path or package>'",
			}},
		{name: "a file of anchors alone: the anchors' answer", path: "app.env",
			want: []string{"app.env: 1 anchor, each with the other places that name it:", "  L1 env:TOKEN (defined here): no other place names it"}},
		{name: "a file not in the graph", path: "nope.x", want: []string{"No file nope.x in the graph."}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := FileUsages(g, c.path)
			r.Move = c.move
			got := r.Text(0)
			if i := strings.Index(got, "\nSearched: "); i >= 0 {
				got = got[:i] // the searched line is usages' own (TestUsages)
			}
			check(t, "text", got, strings.Join(c.want, "\n"))
			var sites []string
			for _, e := range r.Sites() {
				sites = append(sites, e.File+":"+strconv.Itoa(e.Span.Line())+" "+e.Rel)
			}
			if !slices.Equal(sites, c.sites) {
				t.Errorf("sites %q, want %q", sites, c.sites)
			}
		})
	}
}

func TestFileUsagesCut(t *testing.T) {
	var frags []*graph.Fragment
	dates := frag("m/dates.x", graph.Exact, "code")
	dates.Decls = []graph.Decl{{Symbol: sFmt, Kind: graph.KindFunction, Name: "fmt", Span: graph.SpanOn(1, 17, 20)}}
	frags = append(frags, dates)
	for i := range 200 {
		f := frag("m/importer"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+strings.Repeat("y", i/26)+".x", graph.Exact, "code")
		f.Refs = []graph.Ref{{To: sFmt, Rel: graph.RelImport, Span: graph.SpanOn(1, 10, 13)}}
		frags = append(frags, f)
	}
	r := FileUsages(build(t, frags...), "m/dates.x")
	if len(r.Imports) != 200 {
		t.Fatalf("imports %d, want 200", len(r.Imports))
	}
	got := r.Text(100)
	if !strings.HasPrefix(got, "[!] TRUNCATED: showing ") || !strings.Contains(got, "m/dates.x is imported by 200 files in 1 directory (200 in main sources, 0 in tests):") ||
		len(got) > graph.BudgetBytes(100)+400 {
		t.Errorf("a cut answer (%d bytes):\n%s", len(got), got)
	}
}
