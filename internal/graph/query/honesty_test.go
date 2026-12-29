package query

import (
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// A file the walk skipped (gitignored generated code, a file over the size bound, a directory
// it did not look inside) keeps an all-exact answer from saying complete (G1).
func TestUnreadFilesBreakCompleteness(t *testing.T) {
	g := build(t, fixture(true)...)
	if r := Usages(g, "Shop.total"); !r.Complete {
		t.Fatalf("all exact, nothing skipped: not complete\n%s", r.Text(0))
	}
	tests := []struct {
		name     string
		unread   []graph.UnreadFile
		complete bool
	}{
		{"same extension", []graph.UnreadFile{{Path: "gen/zz_generated.x", Reason: "ignored by .gitignore"}}, false},
		{"directory", []graph.UnreadFile{{Path: "out/", Reason: "ignored directory, not scanned"}}, false},
		{"another language", []graph.UnreadFile{{Path: "web/app.js", Reason: "over the size bound"}}, true},
		// A source of another language compiled with the symbol's (Kotlin calling Java): no
		// extractor read it, and it can use the symbol, so the answer is not complete.
		{"another language that can use it", []graph.UnreadFile{{Path: "src/Use.kt", Reason: "compiled, but no graph extractor reads its language", Schemes: []string{"lang"}}}, false},
		{"another language of other schemes", []graph.UnreadFile{{Path: "src/Use.kt", Reason: "compiled, but no graph extractor reads its language", Schemes: []string{"other"}}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := Usages(g.WithUnread(tt.unread), "Shop.total")
			if r.Complete != tt.complete {
				t.Fatalf("complete %v, want %v\n%s", r.Complete, tt.complete, r.Text(0))
			}
			if !tt.complete && (r.Coverage.Unread != 1 || !strings.Contains(r.Text(0), tt.unread[0].Path+" ("+tt.unread[0].Reason+")")) {
				t.Errorf("coverage %+v\n%s", r.Coverage, r.Text(0))
			}
		})
	}
	// With no scheme to filter by (find, impact), every unread file counts.
	gu := g.WithUnread([]graph.UnreadFile{{Path: "web/app.js", Reason: "over the size bound"}})
	if r := Find(gu, "Shop"); r.Complete || r.Coverage.Unread != 1 {
		t.Errorf("find over an unread file: %+v %v", r.Coverage, r.Complete)
	}
	if r := Impact(gu, 0, sTotal1); r.Complete || strings.Contains(r.Text(0), "every one") {
		t.Errorf("impact over an unread file:\n%s", r.Text(0))
	}
}

// An interface fixture: Store.put implements Putter.put; Use.run calls Putter.put; Other.put
// implements it too (G2).
const (
	sPutter    = "lang . . . i/Putter#"
	sPutterPut = "lang . . . i/Putter#put()."
	sStore     = "lang . . . i/Store#"
	sStorePut  = "lang . . . i/Store#put()."
	sOther     = "lang . . . i/Other#"
	sOtherPut  = "lang . . . i/Other#put()."
	sUse       = "lang . . . i/Use#"
	sUseRun    = "lang . . . i/Use#run()."
	sTop       = "lang . . . i/Top#"
	sTopMain   = "lang . . . i/Top#main()."
)

func ifaceFixture() []*graph.Fragment {
	f := frag("i/all.x", graph.Exact, "code")
	f.Decls = []graph.Decl{
		{Symbol: sPutter, Kind: graph.KindInterface, Name: "Putter", Span: graph.SpanOn(1, 6, 12)},
		{Symbol: sPutterPut, Kind: graph.KindMethod, Name: "put", Parent: sPutter, Span: graph.SpanOn(2, 2, 5)},
		{Symbol: sStore, Kind: graph.KindType, Name: "Store", Span: graph.SpanOn(4, 6, 11)},
		{Symbol: sStorePut, Kind: graph.KindMethod, Name: "put", Parent: sStore, Span: graph.SpanOn(5, 2, 5)},
		{Symbol: sOther, Kind: graph.KindType, Name: "Other", Span: graph.SpanOn(7, 6, 11)},
		{Symbol: sOtherPut, Kind: graph.KindMethod, Name: "put", Parent: sOther, Span: graph.SpanOn(8, 2, 5)},
		{Symbol: sUse, Kind: graph.KindType, Name: "Use", Span: graph.SpanOn(10, 6, 9)},
		{Symbol: sUseRun, Kind: graph.KindMethod, Name: "run", Parent: sUse, Span: graph.SpanOn(11, 2, 5)},
		{Symbol: sTop, Kind: graph.KindType, Name: "Top", Span: graph.SpanOn(14, 6, 9)},
		{Symbol: sTopMain, Kind: graph.KindMethod, Name: "main", Parent: sTop, Span: graph.SpanOn(15, 2, 6)},
	}
	f.Refs = []graph.Ref{
		{From: sStore, To: sPutter, Rel: graph.RelImplements, Span: graph.SpanOn(4, 6, 11)},
		{From: sStorePut, To: sPutterPut, Rel: graph.RelOverrides, Span: graph.SpanOn(5, 2, 5)},
		{From: sOther, To: sPutter, Rel: graph.RelImplements, Span: graph.SpanOn(7, 6, 11)},
		{From: sOtherPut, To: sPutterPut, Rel: graph.RelOverrides, Span: graph.SpanOn(8, 2, 5)},
		{From: sUseRun, To: sPutterPut, Rel: graph.RelCall, Span: graph.SpanOn(12, 4, 7)},
		{From: sTopMain, To: sUseRun, Rel: graph.RelCall, Span: graph.SpanOn(16, 4, 7)},
	}
	return []*graph.Fragment{f}
}

func TestUsagesThroughInterface(t *testing.T) {
	g := build(t, ifaceFixture()...)
	r := Usages(g, sStorePut)
	if len(r.Through) != 1 || r.Through[0].ID != sPutterPut || len(r.Sites) != 1 || !r.Rows[0].Through {
		t.Fatalf("through %v sites %v rows %+v", r.Through, r.Sites, r.Rows)
	}
	check(t, "usages through an interface", r.Text(0), `Usages of Store.put(): 1 site in 1 file (all verified); 1 holder: 1 in main sources, 0 in tests.
Complete: a type checker read every file that could use it, and every edge counted is bound or declared.
Declared at i/all.x:5.
through Putter.put() (an interface or supertype method it implements; such a call may dispatch here):
  Use.run()  i/all.x:12
Searched: 1 file that could use it (1 .x).`)
	// The interface method's answer names the declarations that implement it: a change of its
	// signature edits them.
	if got := Usages(g, sPutterPut).Text(0); !strings.Contains(got, "Declared at i/all.x:2; implemented by 2: Store.put() i/all.x:5, Other.put() i/all.x:8.") {
		t.Errorf("an interface method's implementations:\n%s", got)
	}
	im := Impact(g, 0, sStorePut)
	var got []string
	for _, d := range im.Dependents {
		got = append(got, d.Node.Label())
	}
	if strings.Join(got, ",") != "Use.run(),Top.main()" {
		t.Fatalf("impact dependents %v", got)
	}
	if !strings.Contains(im.Text(0), "Use.run()  i/all.x:11  -> Putter.put() (through the interface)") {
		t.Errorf("impact text:\n%s", im.Text(0))
	}
}

// A bare method name that matches methods of different owners is not "overloads" (G5).
func TestSameNameMethodsOfOtherOwners(t *testing.T) {
	g := build(t, ifaceFixture()...)
	r := Usages(g, "put")
	if len(r.Targets) != 3 {
		t.Fatalf("targets %v", r.Targets)
	}
	text := r.Text(0)
	if strings.Contains(text, "overloads") || !strings.Contains(text, "put (3 declarations of that name") ||
		!strings.Contains(text, "Use.run()  i/all.x:12  -> Putter.put()") {
		t.Errorf("text:\n%s", text)
	}
}

func TestCoverageTier(t *testing.T) {
	tests := []struct {
		c    graph.Coverage
		want string
	}{
		{graph.Coverage{}, ""},
		{graph.Coverage{Files: 3}, "exact"},
		{graph.Coverage{Files: 3, Syntactic: 3}, "syntactic"},
		{graph.Coverage{Files: 3, Syntactic: 1}, "mixed"},
		{graph.Coverage{Files: 3, Partial: 1}, "mixed"},
		{graph.Coverage{Files: 3, Syntactic: 2, Unread: 1}, "syntactic"},
		{graph.Coverage{Files: 3, Unread: 1}, "mixed"},
	}
	for _, tt := range tests {
		if got := tt.c.Tier(); got != tt.want {
			t.Errorf("%+v.Tier() = %q, want %q", tt.c, got, tt.want)
		}
	}
}

// An exact fragment the checker reported problems in counts as not read whole (G4).
func TestExactPartialFile(t *testing.T) {
	frags := fixture(true)
	frags[2].Files[0].Partial = true // a/Cart.x, exact
	r := Usages(build(t, frags...), "Shop.total")
	if r.Complete || r.Coverage.Partial != 1 {
		t.Errorf("an exact file with problems: complete %v coverage %+v", r.Complete, r.Coverage)
	}
	// The answer names it, as it names a syntactic file.
	if c := r.Completeness(); !strings.Contains(c, "1 file was not read whole (") || !strings.Contains(c, "there): a/Cart.x") {
		t.Errorf("the partial file is not named: %s", c)
	}
}

// places is a graph.Elsewhere of set places.
type places struct {
	names, paths []graph.Place
	asked        []string
}

func (p *places) Names(_ string, names []string) []graph.Place { p.asked = names; return p.names }
func (p *places) Paths([]string) []graph.Place                 { return p.paths }

// Code no extractor reads that writes the name, or the file's path, keeps an answer from being
// complete and from saying that nothing uses it, and the answer names its lines.
func TestCodeElsewhereBreaksCompleteness(t *testing.T) {
	at := []graph.Place{{File: "web/App.weave", Line: 3}, {File: "web/App.weave", Line: 9}}
	g := build(t, fixture(true)...)
	const said = "2 lines in files whose code jk does not read name it and may use it: web/App.weave:3,9"
	p := &places{names: at}
	r := Usages(g.WithElsewhere(p), "Shop.total")
	if r.Complete || !strings.Contains(r.Text(0), said) || !strings.Contains(r.Completeness(), said) || len(r.Elsewhere) != 2 || !slices.Equal(p.asked, []string{"total"}) {
		t.Errorf("usages, complete %v, asked %v:\n%s", r.Complete, p.asked, r.Text(0))
	}
	if r := Usages(g.WithElsewhere(&places{}), "Shop.total"); !r.Complete {
		t.Errorf("no such line:\n%s", r.Text(0))
	}
	if r := Impact(g.WithElsewhere(p), 0, sTotal1); r.Complete || !strings.Contains(r.Text(0), said) {
		t.Errorf("impact:\n%s", r.Text(0))
	}
	n, _ := g.Node(sTotal1)
	if r := FileUsages(g.WithElsewhere(&places{paths: at[:1]}), n.File); r.Complete || !strings.Contains(r.Text(0), "1 line in files whose code jk does not read names it and may use it: web/App.weave:3") || len(r.Elsewhere) != 1 {
		t.Errorf("a file's:\n%s", r.Text(0))
	}
}
