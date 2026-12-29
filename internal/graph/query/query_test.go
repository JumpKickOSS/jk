package query

import (
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// A workspace in a made-up language "lang":
//
//	a/Shop.x      type Shop (inherits Base), total(+1), total(+2), field items
//	a/Base.x      type Base, run()
//	a/Cart.x      type Cart, checkout() calling Shop#total twice and run; reads env TOKEN
//	a/Job.x       type Job, go() calling Cart#checkout
//	README.md     prose naming Shop (a document)
//	app.env       defines TOKEN
const (
	sShop     = "lang . . . a/Shop#"
	sTotal1   = "lang . . . a/Shop#total(+1)."
	sTotal2   = "lang . . . a/Shop#total(+2)."
	sItems    = "lang . . . a/Shop#items."
	sBase     = "lang . . . a/Base#"
	sRun      = "lang . . . a/Base#run()."
	sCart     = "lang . . . a/Cart#"
	sCheckout = "lang . . . a/Cart#checkout()."
	sJob      = "lang . . . a/Job#"
	sGo       = "lang . . . a/Job#go()."
)

func frag(p string, tier graph.Tier, kind string) *graph.Fragment {
	return &graph.Fragment{Unit: p, Tier: tier, Extractor: "t", Version: "1",
		Files: []graph.File{{Path: p, Digest: "sha256:" + strings.ReplaceAll(p, "/", "_"), Kind: kind}}}
}

func fixture(exactAll bool) []*graph.Fragment {
	syn := graph.Syntactic
	if exactAll {
		syn = graph.Exact
	}
	shop := frag("a/Shop.x", graph.Exact, "code")
	shop.Decls = []graph.Decl{
		{Symbol: sShop, Kind: graph.KindType, Subkind: "class", Name: "Shop", Visibility: "public", Span: graph.SpanOn(1, 7, 11),
			Extent: graph.Span{Start: graph.Pos{Line: 1, Col: 1}, End: graph.Pos{Line: 12, Col: 2}}, Signature: "public class Shop extends Base"},
		{Symbol: sTotal1, Kind: graph.KindMethod, Name: "total", Parent: sShop, Span: graph.SpanOn(3, 7, 12), Signature: "int total()"},
		{Symbol: sTotal2, Kind: graph.KindMethod, Name: "total", Parent: sShop, Span: graph.SpanOn(6, 7, 12), Signature: "int total(int)"},
		{Symbol: sItems, Kind: graph.KindField, Name: "items", Parent: sShop, Span: graph.SpanOn(9, 7, 12)},
	}
	shop.Refs = []graph.Ref{{From: sShop, To: sBase, Rel: graph.RelInherits, Span: graph.SpanOn(1, 20, 24)}}
	base := frag("a/Base.x", graph.Exact, "code")
	base.Decls = []graph.Decl{
		{Symbol: sBase, Kind: graph.KindType, Name: "Base", Span: graph.SpanOn(1, 7, 11)},
		{Symbol: sRun, Kind: graph.KindMethod, Name: "run", Parent: sBase, Span: graph.SpanOn(2, 7, 10)},
	}
	cart := frag("a/Cart.x", syn, "code")
	cart.Decls = []graph.Decl{
		{Symbol: sCart, Kind: graph.KindType, Name: "Cart", Span: graph.SpanOn(1, 7, 11)},
		{Symbol: sCheckout, Kind: graph.KindMethod, Name: "checkout", Parent: sCart, Span: graph.SpanOn(2, 7, 15)},
		{Symbol: "local 0", Kind: graph.KindVariable, Name: "n", Parent: sCheckout, Span: graph.SpanOn(3, 5, 6)},
	}
	cart.Mentions = []graph.Mention{
		{From: sCheckout, Kind: graph.MentionMember, Text: "a.Shop#total", Disambiguator: "+1", Span: graph.SpanOn(4, 10, 15)},
		{From: sCheckout, Kind: graph.MentionMember, Text: "a.Shop#total", Disambiguator: "+1", Span: graph.SpanOn(5, 10, 15)},
		{From: sCheckout, Kind: graph.MentionMember, Text: "a.Shop#run", Span: graph.SpanOn(6, 10, 13)},
		{From: sCheckout, Kind: graph.MentionAnchor, AnchorKind: graph.AnchorEnv, Text: "TOKEN", Span: graph.SpanOn(7, 3, 8)},
	}
	job := frag("a/Job.x", syn, "code")
	job.Decls = []graph.Decl{
		{Symbol: sJob, Kind: graph.KindType, Name: "Job", Span: graph.SpanOn(1, 7, 10)},
		{Symbol: sGo, Kind: graph.KindMethod, Name: "go", Parent: sJob, Span: graph.SpanOn(2, 7, 9)},
	}
	job.Mentions = []graph.Mention{{From: sGo, Kind: graph.MentionMember, Text: "a.Cart#checkout", Span: graph.SpanOn(3, 5, 13)}}
	readme := frag("README.md", graph.Syntactic, "document")
	readme.Mentions = []graph.Mention{{Kind: graph.MentionName, Text: "Shop", Unique: true, Span: graph.SpanOn(3, 1, 5)}}
	env := frag("app.env", graph.Syntactic, "env")
	env.Anchors = []graph.AnchorFact{{Kind: graph.AnchorEnv, Name: "TOKEN", Rel: graph.RelDefines, Grade: graph.Declared, Span: graph.LineSpan(1)}}
	return []*graph.Fragment{shop, base, cart, job, readme, env}
}

func build(t *testing.T, frags ...*graph.Fragment) *graph.Graph {
	t.Helper()
	l := graph.NewLinker("q")
	for _, f := range frags {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	return l.Graph()
}

func check(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s:\n%s\nwant:\n%s", what, got, want)
	}
}

func TestUsages(t *testing.T) {
	g := build(t, fixture(false)...)
	r := Usages(g, "Shop.total")
	if len(r.Targets) != 2 || r.Complete || r.Tally[graph.Declared] != 2 {
		t.Fatalf("targets %v complete %v tally %v", r.Targets, r.Complete, r.Tally)
	}
	check(t, "usages of an overloaded method", r.Text(0), `Usages of Shop.total() (2 overloads): 2 sites in 1 file (all verified); 1 holder: 1 in main sources, 0 in tests.
Not complete: 2 of 4 files have only syntactic facts (no type checker read them), so a use there may be missed or matched by name: a/Cart.x, a/Job.x; interface calls need type-checked facts.
Declared at a/Shop.x:3, a/Shop.x:6.
  Cart.checkout()  a/Cart.x:4,5
Searched: 4 files that could use it (4 .x).`)
	check(t, "usages of a type", Usages(g, sShop).Text(0), `Usages of Shop: 1 site in 1 file (0 verified, 1 unverified: matched by name only).
Not complete: 2 of 4 files have only syntactic facts (no type checker read them), so a use there may be missed or matched by name: a/Cart.x, a/Job.x; lines marked (inferred) or (ambiguous) were matched by name.
Declared at a/Shop.x:1.
inferred:
  README.md  README.md:3 (inferred)
Searched: 4 files that could use it (4 .x).`)
	check(t, "unused", Usages(g, "Shop#items").Text(0), `Usages of Shop.items: 0 sites in 0 files.
Not complete: 2 of 4 files have only syntactic facts (no type checker read them), so a use there may be missed or matched by name: a/Cart.x, a/Job.x.
Declared at a/Shop.x:9.
No use found.
Searched: 4 files that could use it (4 .x).`)
	check(t, "unknown", Usages(g, "Shop.totl").Text(0), `No node matching 'Shop.totl' found.
Closest names:
  Shop.total(+1)  a/Shop.x:3
  Shop.total(+2)  a/Shop.x:6`)
	check(t, "anchor", Usages(g, "env:TOKEN").Text(0), `env:TOKEN: 1 definition, 1 use (0 declared, 1 inferred).
Not complete: anchors match by literal name; scripts and computed names are not searched; 1 of 1 files have only syntactic facts (no type checker read them), so a use there may be missed or matched by name: a/Cart.x; lines marked (inferred) or (ambiguous) were matched by name.
defined:
  app.env:1
used:
  Cart.checkout()  a/Cart.x:7 (inferred)
An inferred use was matched by text and nothing checked it; declared ones are read from annotations and definition files.`)
}

// Complete needs grounded edges AND an exact tier for every code file AND
// no partial file: grades alone are not enough.
func TestUsagesCompleteness(t *testing.T) {
	g := build(t, fixture(true)...)
	r := Usages(g, "Shop.total")
	if !r.Complete || !strings.Contains(r.Text(0), "\nComplete: a type checker read every file") {
		t.Errorf("all exact: %v\n%s", r.Complete, r.Text(0))
	}
	if Usages(g, sShop).Complete {
		t.Error("an inferred prose use counted as complete")
	}
	frags := fixture(true)
	frags[2].Tier = graph.Syntactic // the grades stay declared: a member mention resolves declared in the syntactic tier
	r = Usages(build(t, frags...), "Shop.total")
	if r.Tally.Grounded() != true || r.Complete {
		t.Errorf("grounded grades over a syntactic file must not be complete: %v %v", r.Tally, r.Complete)
	}
	frags = fixture(true)
	frags[1].Files[0].Partial = true
	frags[1].Tier = graph.Syntactic
	r = Usages(build(t, frags...), "Shop.total")
	if r.Complete || !strings.Contains(r.Text(0), "1 file was not read whole") {
		t.Errorf("a partial file: %v\n%s", r.Complete, r.Text(0))
	}
	// A declaration whose uses its compiler may leave no trace of: no answer about it is complete,
	// nor one that goes through it.
	frags = fixture(true)
	frags[0].Decls[1].Partial, frags[0].Decls[2].Partial = true, true
	hg := build(t, frags...)
	for _, h := range []struct {
		complete bool
		text     string
	}{
		{Usages(hg, "Shop.total").Complete, Usages(hg, "Shop.total").Text(0)},
		{Impact(hg, 5, "Shop.total").Complete, Impact(hg, 5, "Shop.total").Text(0)},
	} {
		if h.complete || !strings.Contains(h.text, "the compiler may leave no trace of a use of Shop.total") {
			t.Errorf("uses that may be missing: %v\n%s", h.complete, h.text)
		}
	}
	// The completeness line on its own (the jsonl summary's), as the text says it.
	if c := r.Completeness(); !strings.HasPrefix(c, "Not complete: ") || !strings.Contains(r.Text(0), "\n"+c) {
		t.Errorf("Completeness %q is not the text's line:\n%s", c, r.Text(0))
	}
	if c := Usages(g, "Shop.total").Completeness(); !strings.HasPrefix(c, "Complete: ") {
		t.Errorf("Completeness of a complete answer: %q", c)
	}
	if c := Usages(g, "NoSuchThing.atAll").Completeness(); c != "" {
		t.Errorf("Completeness of an answer with no target: %q", c)
	}
}

func TestFind(t *testing.T) {
	g := build(t, fixture(false)...)
	check(t, "glob over types", Find(g, "*", graph.KindType).Text(0), `4 matches
Not complete: 2 of 4 files have only syntactic facts (no type checker read them), so a use there may be missed or matched by name: a/Cart.x, a/Job.x.
type  Base  a/Base.x:1
type  Cart  a/Cart.x:1
type  Job  a/Job.x:1
class public  Shop  a/Shop.x:1-12`)
	check(t, "exact name, with anchors", Find(g, "token").Text(0), `1 match
Not complete: 2 of 4 files have only syntactic facts (no type checker read them), so a use there may be missed or matched by name: a/Cart.x, a/Job.x.
env  env:TOKEN  1 definition, 1 use  app.env:1`)
	if r := Find(g, "n"); len(r.Decls) != 0 {
		t.Errorf("a local matched: %v", r.Decls)
	}
	if r := Find(g, "TOT?L"); len(r.Decls) != 2 {
		t.Errorf("'?' and case: %v", r.Decls)
	}
	check(t, "none", Find(g, "zzz").Text(0), "0 matches\n"+`Not complete: 2 of 4 files have only syntactic facts (no type checker read them), so a use there may be missed or matched by name: a/Cart.x, a/Job.x.`)
}

func TestFileOutline(t *testing.T) {
	g := build(t, fixture(false)...)
	check(t, "outline", FileOutline(g, "a/Shop.x").Text(0), `a/Shop.x  (4 declarations)
Complete: a type checker read every file that could hold one, and every edge counted is bound or declared.
1| public class Shop extends Base  a/Shop.x:1-12
3|   int total()
6|   int total(int)
9|   field items`)
	check(t, "syntactic file, local left out", FileOutline(g, "a/Cart.x").Text(0), `a/Cart.x  (2 declarations)
Not complete: 1 of 1 files have only syntactic facts (no type checker read them), so a use there may be missed or matched by name: a/Cart.x.
1| type Cart  a/Cart.x:1
2|   method checkout`)
	check(t, "missing", FileOutline(g, "nope.x").Text(0), "No file nope.x in the graph.")
	check(t, "no decls", FileOutline(g, "app.env").Text(0), "app.env has no declarations.")
}

func TestFileAnchors(t *testing.T) {
	g := build(t, fixture(false)...)
	check(t, "definitions", FileAnchors(g, "app.env").Text(0), `app.env: 1 anchor, each with the other places that name it:
  L1 env:TOKEN (defined here): a/Cart.x:7 (inferred)`)
	check(t, "uses", FileAnchors(g, "a/Cart.x").Text(0), `a/Cart.x: 1 anchor, each with the other places that name it:
  L7 env:TOKEN: app.env:1`)
	check(t, "none", FileAnchors(g, "a/Shop.x").Text(0), "No anchor in a/Shop.x: no route, SQL table or column, config key, environment variable, port, image, service, CI job or page global is named there.")
}

func TestImpact(t *testing.T) {
	g := build(t, fixture(false)...)
	r := Impact(g, 0, "Shop.total")
	check(t, "impact", r.Text(0), `Everything that reaches Shop.total(+1): 2 dependents in 2 files, as far as the facts reach: the chain ends after 2 hops.
Not complete: 2 of 4 files have only syntactic facts (no type checker read them), so a use there may be missed or matched by name: a/Cart.x, a/Job.x; interface calls need type-checked facts.
  hop 1 (uses it directly):
  Cart.checkout()  a/Cart.x:2
  hop 2:
  Job.go()  a/Job.x:2  -> Cart.checkout()`)
	check(t, "impact of a file", Impact(g, 0, "a/Base.x").Text(0), `Everything that reaches a/Base.x: 4 dependents in 4 files, as far as the facts reach: the chain ends after 2 hops.
Not complete: 2 of 4 files have only syntactic facts (no type checker read them), so a use there may be missed or matched by name: a/Cart.x, a/Job.x; interface calls need type-checked facts; lines marked (inferred) or (ambiguous) were matched by name.
  hop 1 (uses it directly):
  Shop  a/Shop.x:1
  Cart.checkout()  a/Cart.x:2
  hop 2:
  Job.go()  a/Job.x:2  -> Cart.checkout()
  README.md  README.md  -> Shop (inferred)`)
	cut := Impact(g, 1, "a/Shop.x")
	if !cut.Cut || cut.Complete {
		t.Errorf("a walk stopped by max hops is cut and not complete: %+v", cut)
	}
	if !strings.Contains(cut.Text(0), "stopped at 1 hops") {
		t.Error(cut.Text(0))
	}
	var sawReadme bool
	for _, d := range Impact(g, 0, "Shop").Dependents {
		if d.Node.File == "README.md" && d.Grade == graph.Inferred {
			sawReadme = true
		}
	}
	if !sawReadme {
		t.Error("the prose use of Shop is an inferred dependent")
	}
}

func TestBudget(t *testing.T) {
	g := build(t, fixture(false)...)
	out := Find(g, "*", graph.KindMethod, graph.KindType, graph.KindField).Text(30)
	if !strings.HasPrefix(out, "[!] TRUNCATED: showing") || !strings.Contains(out, "Narrow with a longer name or a kind.") {
		t.Errorf("a cut answer must say so:\n%s", out)
	}
}

// Answers over an overlaid graph (a base with changed files laid over it)
// are the answers over the same graph built from scratch.
func TestAnswersOnOverlay(t *testing.T) {
	l := graph.NewLinker("q")
	for _, f := range fixture(false) {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	l.Graph()
	edited := fixture(false)[2]
	edited.Mentions = edited.Mentions[1:] // one total call fewer
	edited.Decls = append(edited.Decls, graph.Decl{Symbol: sCart + "total().", Kind: graph.KindMethod, Name: "total", Parent: sCart, Span: graph.SpanOn(9, 7, 12)})
	if err := l.Put(edited); err != nil {
		t.Fatal(err)
	}
	over := l.Graph()
	if ok, _ := over.Overlaid(); !ok {
		t.Fatal("expected an overlaid graph")
	}
	scratch := l.Compact()
	for _, q := range []func(g *graph.Graph) string{
		func(g *graph.Graph) string { return Usages(g, "Shop.total").Text(0) },
		func(g *graph.Graph) string { return Usages(g, "total").Text(0) },
		func(g *graph.Graph) string { return Find(g, "t*").Text(0) },
		func(g *graph.Graph) string { return FileOutline(g, "a/Cart.x").Text(0) },
		func(g *graph.Graph) string { return FileAnchors(g, "app.env").Text(0) },
		func(g *graph.Graph) string { return Impact(g, 0, "a/Shop.x").Text(0) },
	} {
		if a, b := q(over), q(scratch); a != b {
			t.Errorf("overlay answer:\n%s\nscratch:\n%s", a, b)
		}
	}
}

// Another language's file (its declarations of another scheme) cannot hold a use, so its
// syntactic tier does not stand in the way of a complete answer; a same-scheme syntactic file
// does, and so does a file that names no symbol at all when it is of the symbol's language (by
// extension), but not one of another language (a config script of one default export).
func TestUsagesCoverageBySchemes(t *testing.T) {
	other := frag("web/app.js", graph.Syntactic, "code")
	other.Decls = []graph.Decl{{Symbol: "js npm web 1 app/main().", Kind: graph.KindFunction, Name: "main", Span: graph.SpanOn(1, 10, 14)}}
	for _, c := range []struct {
		name      string
		f         *graph.Fragment
		complete  bool
		syntactic int
	}{
		{"another scheme's syntactic file", other, true, 0},
		{"another language's file naming nothing", frag("web/vite.config.js", graph.Syntactic, "code"), true, 0},
		{"the symbol's language's file naming nothing", frag("a/Empty.x", graph.Syntactic, "code"), false, 1},
	} {
		r := Usages(build(t, append(fixture(true), c.f)...), "Shop.total")
		if r.Complete != c.complete || r.Coverage.Syntactic != c.syntactic {
			t.Errorf("%s: complete %v, coverage %+v\n%s", c.name, r.Complete, r.Coverage, r.Text(0))
		}
	}
}

// The files a checker here should have read and did not are those an answer counts so: another
// language's files are not among them, unless their member's own checker gave nothing, nor are files
// no build compiles.
func TestUnchecked(t *testing.T) {
	js := func(p string) *graph.Fragment {
		f := frag(p, graph.Syntactic, "code")
		f.Decls = []graph.Decl{
			{Symbol: "js npm web 1 app/main().", Kind: graph.KindFunction, Name: "main", Span: graph.SpanOn(1, 10, 14)},
			{Symbol: "local 1", Kind: graph.KindVariable, Name: "x", Span: graph.SpanOn(2, 10, 11)},
		}
		return f
	}
	page := frag("README.md", graph.Outline, "text")
	exact := fixture(true)
	for _, f := range exact {
		if f.Tier == graph.Exact {
			f.Decls = append(f.Decls, graph.Decl{Symbol: "local 1", Kind: graph.KindVariable, Name: "y", Span: graph.SpanOn(90, 1, 2)})
		}
	}
	for _, c := range []struct {
		name    string
		files   []*graph.Fragment
		silent  string // the directory of a member whose checker gave nothing
		noBuild map[string]bool
		want    []string
	}{
		{"all exact", nil, "", nil, nil},
		{"another language's", []*graph.Fragment{js("web/app.js"), page}, "", nil, nil},
		{"another language's, naming nothing", []*graph.Fragment{frag("web/vite.config.js", graph.Syntactic, "code")}, "", nil, nil},
		{"the language's, naming nothing", []*graph.Fragment{frag("a/Empty.x", graph.Syntactic, "code")}, "", nil, []string{"a/Empty.x"}},
		{"the same, not built", []*graph.Fragment{frag("a/Empty.x", graph.Syntactic, "code")}, "", map[string]bool{"a/Empty.x": true}, nil},
		{"a member whose checker gave nothing", []*graph.Fragment{js("web/app.js"), page}, "web/", nil, []string{"web/app.js"}},
		{"the same, not built", []*graph.Fragment{js("web/app.js")}, "web/", map[string]bool{"web/app.js": true}, nil},
		{"a language exact elsewhere", []*graph.Fragment{func() *graph.Fragment { f := js("web/a.js"); f.Tier = graph.Exact; return f }(), js("web/b.js")}, "", nil, []string{"web/b.js"}},
	} {
		g := build(t, append(slices.Clone(exact), c.files...)...).WithNoBuild(c.noBuild)
		got := Unchecked(g, func(p string) bool { return c.silent != "" && strings.HasPrefix(p, c.silent) })
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// A parameter list in the question picks overloads by the types an exact tier disambiguates them
// with, written in full or by their last names; "Type.Type(…)" names constructors; a list no
// overload has finds none and offers the overloads there are.
func TestResolveBySignature(t *testing.T) {
	const (
		sArea   = "java . . . a/Area#"
		sOf1    = "java . . . a/Area#of(Shape)."
		sOf2    = "java . . . a/Area#of(`Shape,Shape`)."
		sOfList = "java . . . a/Area#of(List)."
		sCtor   = "java . . . a/Area#`<init>`(`int,java.util.Map.Entry`)."
	)
	f := frag("a/Area.java", graph.Exact, "code")
	f.Decls = []graph.Decl{
		{Symbol: sArea, Kind: graph.KindType, Name: "Area", Span: graph.SpanOn(1, 7, 11)},
		{Symbol: sOf1, Kind: graph.KindMethod, Name: "of", Parent: sArea, Span: graph.SpanOn(2, 7, 9)},
		{Symbol: sOf2, Kind: graph.KindMethod, Name: "of", Parent: sArea, Span: graph.SpanOn(3, 7, 9)},
		{Symbol: sOfList, Kind: graph.KindMethod, Name: "of", Parent: sArea, Span: graph.SpanOn(4, 7, 9)},
		{Symbol: sCtor, Kind: graph.KindConstructor, Name: "Area", Parent: sArea, Span: graph.SpanOn(5, 7, 11)},
	}
	g := build(t, f)
	for _, c := range []struct {
		q    string
		want []string
	}{
		{"Area.of", []string{sOfList, sOf1, sOf2}},
		{"Area.of()", []string{sOfList, sOf1, sOf2}},
		{"Area.of(Shape)", []string{sOf1}},
		{"Area#of(Shape, Shape)", []string{sOf2}},
		{"a.Area.of(java.util.List)", []string{sOfList}},
		{"Area.Area(int, Map.Entry)", []string{sCtor}},
		{"Area.Area(int,java.util.Map.Entry)", []string{sCtor}},
		{"Area.of(int)", nil},
	} {
		nodes, closest := Resolve(g, c.q)
		var got []string
		for _, n := range nodes {
			got = append(got, n.ID)
		}
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("Resolve(%q) = %q, want %q", c.q, got, c.want)
		}
		if c.want == nil && len(closest) != 3 {
			t.Errorf("Resolve(%q): closest %d names, want the 3 overloads", c.q, len(closest))
		}
	}
}

// "@Tag" asks for the uses of an annotation type as an annotation (not its import); Annotated
// finds the declarations carrying it; a library symbol (no workspace declaration) is found by
// its qualified name and its answer names the artifact.
func TestAnnotationsAndLibraries(t *testing.T) {
	const (
		sTag = "java . . . a/Tag#"
		sC   = "java . . . a/C#"
		sLib = "java maven org.x:lib 1.2 org/x/Lib#"
		sGet = "java maven org.x:lib 1.2 org/x/Lib#get()."
	)
	tag := frag("a/Tag.java", graph.Exact, "code")
	tag.Decls = []graph.Decl{{Symbol: sTag, Kind: graph.KindInterface, Subkind: "annotation", Name: "Tag", Span: graph.SpanOn(1, 12, 15)}}
	c := frag("a/C.java", graph.Exact, "code")
	c.Decls = []graph.Decl{{Symbol: sC, Kind: graph.KindType, Subkind: "class", Name: "C", Span: graph.SpanOn(4, 7, 8)}}
	c.Refs = []graph.Ref{
		{To: sTag, Rel: graph.RelImport, Span: graph.SpanOn(2, 8, 11)},
		{From: sC, To: sTag, Rel: graph.RelReference, Context: ContextAnnotation, Span: graph.SpanOn(3, 2, 5)},
		{From: sC, To: sLib, Rel: graph.RelTypeRef, Span: graph.SpanOn(5, 3, 6)},
		{From: sC, To: sGet, Rel: graph.RelCall, Span: graph.SpanOn(6, 3, 6)},
	}
	g := build(t, tag, c)
	if r := Usages(g, "Tag"); len(r.Sites) != 2 {
		t.Errorf("usages of Tag: %d sites, want the import and the annotation", len(r.Sites))
	}
	r := Usages(g, "@Tag")
	if len(r.Sites) != 1 || r.Sites[0].From != sC {
		t.Errorf("usages of @Tag: %+v, want C's annotation only", r.Sites)
	}
	if !Annotated(g, sC, map[string]bool{sTag: true}) || Annotated(g, sTag, map[string]bool{sTag: true}) {
		t.Error("Annotated: C carries @Tag, Tag does not")
	}
	r = Usages(g, "org.x.Lib.get")
	if len(r.Targets) != 1 || r.Targets[0].ID != sGet || len(r.Sites) != 1 {
		t.Fatalf("usages of a library method: targets %v sites %d", r.Targets, len(r.Sites))
	}
	if txt := r.Text(0); !strings.Contains(txt, "(maven org.x:lib 1.2)") {
		t.Errorf("the answer does not name the artifact:\n%s", txt)
	}
}

// An implementation of an interface method is not one of its uses: usages lists the calls, and
// a use of the implementation lists the interface's calls through it.
func TestImplementationIsNotAUse(t *testing.T) {
	const (
		sI   = "java . . . a/I#"
		sIM  = "java . . . a/I#m()."
		sC   = "java . . . a/C#"
		sCM  = "java . . . a/C#m()."
		sU   = "java . . . a/U#"
		sUGo = "java . . . a/U#go()."
	)
	f := frag("a/All.java", graph.Exact, "code")
	f.Decls = []graph.Decl{
		{Symbol: sI, Kind: graph.KindInterface, Name: "I", Span: graph.SpanOn(1, 1, 2)},
		{Symbol: sIM, Kind: graph.KindMethod, Name: "m", Parent: sI, Span: graph.SpanOn(2, 1, 2)},
		{Symbol: sC, Kind: graph.KindType, Name: "C", Span: graph.SpanOn(3, 1, 2)},
		{Symbol: sCM, Kind: graph.KindMethod, Name: "m", Parent: sC, Span: graph.SpanOn(4, 1, 2)},
		{Symbol: sU, Kind: graph.KindType, Name: "U", Span: graph.SpanOn(5, 1, 2)},
		{Symbol: sUGo, Kind: graph.KindMethod, Name: "go", Parent: sU, Span: graph.SpanOn(6, 1, 3)},
	}
	f.Refs = []graph.Ref{
		{From: sCM, To: sIM, Rel: graph.RelOverrides, Span: graph.SpanOn(4, 1, 2)},
		{From: sUGo, To: sIM, Rel: graph.RelCall, Span: graph.SpanOn(7, 5, 6)},
	}
	g := build(t, f)
	if r := Usages(g, "I.m"); len(r.Sites) != 1 || r.Sites[0].From != sUGo {
		t.Errorf("usages of I.m: %+v, want only U.go's call", r.Sites)
	}
	if r := Usages(g, "C.m"); len(r.Rows) != 1 || !r.Rows[0].Through || r.Rows[0].Holder.ID != sUGo {
		t.Errorf("usages of C.m: %+v, want U.go's call through I.m", r.Rows)
	}
}

// A declaration is annotated by what stands on it, before its name: not by a use of the
// annotation type inside its body (getAnnotation(Guard.class), Guard g = …), nor by an annotation
// on one of its parameters or locals. These were the 6 extra answers of find annotated=Guard on
// jk's tree (GuardExtension's five methods, exact; GuardApiTest's, syntactic).
func TestAnnotatedOnlyOnTheDeclaration(t *testing.T) {
	const (
		sTag  = "java . . . a/Tag#"
		sOn   = "java . . . a/C#on()."
		sBody = "java . . . a/C#body()."
		sPar  = "java . . . a/C#param(int)."
		sSyn  = "java . . . a/T#syn()."
		sSynB = "java . . . a/T#synBody()."
	)
	tag := frag("a/Tag.java", graph.Exact, "code")
	tag.Decls = []graph.Decl{{Symbol: sTag, Kind: graph.KindInterface, Subkind: "annotation", Name: "Tag", Span: graph.SpanOn(1, 12, 15)}}
	c := frag("a/C.java", graph.Exact, "code")
	c.Decls = []graph.Decl{
		{Symbol: sOn, Kind: graph.KindMethod, Name: "on", Span: graph.SpanOn(3, 8, 10)},
		{Symbol: sBody, Kind: graph.KindMethod, Name: "body", Span: graph.SpanOn(5, 8, 12)},
		{Symbol: sPar, Kind: graph.KindMethod, Name: "param", Span: graph.SpanOn(8, 8, 13)},
	}
	c.Refs = []graph.Ref{
		{From: sOn, To: sTag, Rel: graph.RelReference, Context: ContextAnnotation, Span: graph.SpanOn(2, 2, 5)},
		// Tag t = m.getAnnotation(Tag.class): type uses, no annotation context.
		{From: sBody, To: sTag, Rel: graph.RelTypeRef, Span: graph.SpanOn(6, 3, 6)},
		{From: sBody, To: sTag, Rel: graph.RelTypeRef, Span: graph.SpanOn(6, 30, 33)},
		// void param(@Tag int x): an annotation on the parameter, after the method's name.
		{From: sPar, To: sTag, Rel: graph.RelReference, Context: ContextAnnotation, Span: graph.SpanOn(8, 15, 18)},
	}
	// A syntactic file whose extractor marks annotations: one on syn, a type use in synBody.
	tf := frag("a/T.java", graph.Syntactic, "code")
	tf.Decls = []graph.Decl{
		{Symbol: sSyn, Kind: graph.KindMethod, Name: "syn", Span: graph.SpanOn(3, 8, 11)},
		{Symbol: sSynB, Kind: graph.KindMethod, Name: "synBody", Span: graph.SpanOn(5, 8, 15)},
	}
	tf.Refs = []graph.Ref{
		{From: sSyn, To: sTag, Rel: graph.RelTypeRef, Context: ContextAnnotation, Span: graph.SpanOn(2, 2, 5)},
		{From: sSynB, To: sTag, Rel: graph.RelTypeRef, Span: graph.SpanOn(6, 20, 23)},
	}
	g := build(t, tag, c, tf)
	set := map[string]bool{sTag: true}
	for id, want := range map[string]bool{sOn: true, sBody: false, sPar: false, sSyn: true, sSynB: false} {
		if got := Annotated(g, id, set); got != want {
			t.Errorf("Annotated(%s) = %v, want %v", id, got, want)
		}
	}
	// Found from the annotation's incoming edges, the same declarations as a scan of every node.
	keep := func(ds []graph.Node) []string {
		var out []string
		for _, d := range ds {
			if Annotated(g, d.ID, set) {
				out = append(out, d.ID)
			}
		}
		return out
	}
	scan := keep(Find(g, "*").Decls)
	among := keep(FindAmong(g, "*", Referrers(g, set, graph.RelReference, graph.RelRead, graph.RelTypeRef)).Decls)
	if strings.Join(scan, ",") != strings.Join(among, ",") || len(scan) != 2 {
		t.Errorf("annotated: from the edges %v, by a scan %v", among, scan)
	}
}

// Referrers finds a supertype's subtypes from its incoming edges, by id and by name.
func TestReferrersBySupertype(t *testing.T) {
	g := build(t, fixture(true)...)
	for _, set := range []map[string]bool{{sBase: true}, {"name:base": true}} {
		r := FindAmong(g, "*", Referrers(g, set, graph.RelInherits))
		if len(r.Decls) != 1 || r.Decls[0].ID != sShop {
			t.Errorf("%v: %v, want [%s]", set, r.Decls, sShop)
		}
		if r := FindAmong(g, "C*", Referrers(g, set, graph.RelInherits)); len(r.Decls) != 0 {
			t.Errorf("%v named C*: %v, want none", set, r.Decls)
		}
	}
	if r := FindAmong(g, "*", nil); len(r.Decls) != 0 {
		t.Errorf("no candidates: %v", r.Decls)
	}
}

// A method's transitive usages follow calls only, as the old engine's did: what calls it, what
// calls those, and so on. A method that only names it (a method reference read as a value, a
// type use of its owner) is a dependent for impact, not a caller. Holders are split into main
// and test sources by path.
func TestCallersFollowCallsOnly(t *testing.T) {
	const (
		sT  = "lang . . . a/T#"
		sM  = "lang . . . a/T#m()."
		sA  = "lang . . . a/A#a()."
		sB  = "lang . . . a/B#b()."
		sC  = "lang . . . a/C#c()."
		sTT = "lang . . . a/TTest#t()."
	)
	mk := func(p string, decls []graph.Decl, refs ...graph.Ref) *graph.Fragment {
		f := frag(p, graph.Exact, "code")
		f.Decls, f.Refs = decls, refs
		return f
	}
	g := build(t,
		mk("a/T.x", []graph.Decl{{Symbol: sT, Kind: graph.KindType, Name: "T", Span: graph.SpanOn(1, 7, 8)},
			{Symbol: sM, Kind: graph.KindMethod, Name: "m", Parent: sT, Span: graph.SpanOn(2, 7, 8)}}),
		mk("a/A.x", []graph.Decl{{Symbol: sA, Kind: graph.KindMethod, Name: "a", Span: graph.SpanOn(2, 7, 8)}},
			graph.Ref{From: sA, To: sM, Rel: graph.RelCall, Span: graph.SpanOn(3, 5, 6)}),
		mk("a/B.x", []graph.Decl{{Symbol: sB, Kind: graph.KindMethod, Name: "b", Span: graph.SpanOn(2, 7, 8)}},
			graph.Ref{From: sB, To: sM, Rel: graph.RelRead, Span: graph.SpanOn(3, 5, 6)},
			graph.Ref{From: sB, To: sT, Rel: graph.RelTypeRef, Span: graph.SpanOn(4, 5, 6)}),
		mk("a/C.x", []graph.Decl{{Symbol: sC, Kind: graph.KindMethod, Name: "c", Span: graph.SpanOn(2, 7, 8)}},
			graph.Ref{From: sC, To: sA, Rel: graph.RelCall, Span: graph.SpanOn(3, 5, 6)},
			graph.Ref{From: sC, To: sB, Rel: graph.RelCall, Span: graph.SpanOn(4, 5, 6)}),
		mk("src/test/a/TTest.x", []graph.Decl{{Symbol: sTT, Kind: graph.KindMethod, Name: "t", Span: graph.SpanOn(2, 7, 8)}},
			graph.Ref{From: sTT, To: sC, Rel: graph.RelCall, Span: graph.SpanOn(3, 5, 6)}),
	)
	check(t, "callers", Callers(g, 0, "T.m").Text(0), `Every caller that reaches T.m(): 3 in 3 files (2 in main sources, 1 in tests), every one: the chain ends after 3 hops.
Complete: a type checker read every file that could call it, and every edge counted is bound or declared.
  hop 1 (calls it directly):
  A.a()  a/A.x:2
  hop 2:
  C.c()  a/C.x:2  -> A.a()
  tests, hop 3:
  TTest.t()  src/test/a/TTest.x:2  -> C.c()`)
	if n := len(Impact(g, 0, "T.m").Dependents); n != 4 {
		t.Errorf("impact follows every use: %d dependents, want a, b, c and t", n)
	}
}

// A transitive answer past its budget gives every caller in the main sources and the tests' by
// count, with the budget that lists them too; under the budget, both; with no main caller, the
// tests are the answer and are cut as any answer is.
func TestCallersBudgetPutsMainSourcesFirst(t *testing.T) {
	const (
		sT = "lang . . . a/T#"
		sM = "lang . . . a/T#m()."
		sA = "lang . . . a/A#a()."
	)
	mk := func(p string, decls []graph.Decl, refs ...graph.Ref) *graph.Fragment {
		f := frag(p, graph.Exact, "code")
		f.Decls, f.Refs = decls, refs
		return f
	}
	frags := []*graph.Fragment{mk("a/T.x", []graph.Decl{{Symbol: sT, Kind: graph.KindType, Name: "T", Span: graph.SpanOn(1, 7, 8)},
		{Symbol: sM, Kind: graph.KindMethod, Name: "m", Parent: sT, Span: graph.SpanOn(2, 7, 8)}})}
	tests := func(n int, callee string) []*graph.Fragment {
		var out []*graph.Fragment
		for i := range n {
			s := fmt.Sprintf("lang . . . a/T%dTest#testSomethingLong%d().", i, i)
			out = append(out, mk(fmt.Sprintf("src/test/a/T%dTest.x", i), []graph.Decl{{Symbol: s, Kind: graph.KindMethod, Name: fmt.Sprintf("testSomethingLong%d", i), Span: graph.SpanOn(2, 7, 8)}},
				graph.Ref{From: s, To: callee, Rel: graph.RelCall, Span: graph.SpanOn(3, 5, 6)}))
		}
		return out
	}
	mainA := mk("a/A.x", []graph.Decl{{Symbol: sA, Kind: graph.KindMethod, Name: "a", Span: graph.SpanOn(2, 7, 8)}},
		graph.Ref{From: sA, To: sM, Rel: graph.RelCall, Span: graph.SpanOn(3, 5, 6)})
	beyond := mk("src/test/a/BeyondTest.x", []graph.Decl{{Symbol: "lang . . . a/BeyondTest#t().", Kind: graph.KindMethod, Name: "t", Span: graph.SpanOn(2, 7, 8)}},
		graph.Ref{From: "lang . . . a/BeyondTest#t().", To: sA, Rel: graph.RelCall, Span: graph.SpanOn(3, 5, 6)})
	for _, c := range []struct {
		name   string
		frags  []*graph.Fragment
		hops   int
		budget int
		want   []string
		absent []string
	}{
		{"only tests beyond max_hops: the main sources' part is whole", slices.Concat(frags, []*graph.Fragment{mainA, beyond}, tests(40, sM)), 1, 300,
			[]string{"stopped at 1 hops: more tests lie beyond", "Shown in part: the 1 in main sources, every one (each edge to them bound or declared, the chain ends after 1 hop); the 40 callers"},
			[]string{"TRUNCATED"}},
		{"fits: both", slices.Concat(frags, []*graph.Fragment{mainA}, tests(3, sA)), 0, 0,
			[]string{"(1 in main sources, 3 in tests)", "  A.a()  a/A.x:2", "  tests, hop 2:", "T2Test.testSomethingLong2()"},
			[]string{"Shown in part", "TRUNCATED"}},
		{"past the budget: main first, tests counted", slices.Concat(frags, []*graph.Fragment{mainA}, tests(40, sA)), 0, 300,
			[]string{"(1 in main sources, 40 in tests), every one", "Complete: ", "  A.a()  a/A.x:2",
				"Shown in part: the 1 in main sources; the 40 callers in tests (40 files) are left out for the 300-token budget: token_budget="},
			[]string{"tests, hop", "Test.testSomethingLong", "TRUNCATED"}},
		{"tests only: cut as any answer", slices.Concat(frags, tests(40, sM)), 0, 300,
			[]string{"(0 in main sources, 40 in tests)", "TRUNCATED", "  hop 1 (calls it directly):"},
			[]string{"Shown in part"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := Callers(build(t, c.frags...), c.hops, "T.m")
			out := r.Text(c.budget)
			for _, w := range c.want {
				if !strings.Contains(out, w) {
					t.Errorf("missing %q in:\n%s", w, out)
				}
			}
			for _, w := range c.absent {
				if strings.Contains(out, w) {
					t.Errorf("unexpected %q in:\n%s", w, out)
				}
			}
			// The budget it names lists every caller, uncut.
			if i := strings.Index(out, "token_budget="); i >= 0 {
				var n int
				fmt.Sscanf(out[i+len("token_budget="):], "%d", &n)
				full := r.Text(n)
				if strings.Contains(full, "Shown in part") || strings.Contains(full, "TRUNCATED") || strings.Count(full, "Test.testSomethingLong") != 40 && c.hops == 0 {
					t.Errorf("token_budget=%d does not list them all:\n%s", n, full)
				}
			}
		})
	}
}

// A name matched to several overloads is one site, not one per overload: a syntactic file's
// Shop.total(…) links ambiguous to both. The holders split by path into main and tests.
func TestUsagesCountsPlacesAndHolders(t *testing.T) {
	frags := fixture(false)
	tf := frag("src/test/a/ShopTest.x", graph.Syntactic, "code")
	const sT = "lang . . . a/ShopTest#t()."
	tf.Decls = []graph.Decl{{Symbol: sT, Kind: graph.KindMethod, Name: "t", Span: graph.SpanOn(2, 7, 8)}}
	tf.Mentions = []graph.Mention{{From: sT, Kind: graph.MentionMember, Text: "a.Shop#total", Span: graph.SpanOn(3, 10, 15)}}
	g := build(t, append(frags, tf)...)
	r := Usages(g, "Shop.total")
	if len(r.Sites) != 4 {
		t.Fatalf("%d edges, want the two calls in Cart and the test's one call linked to both overloads", len(r.Sites))
	}
	if head, _, _ := strings.Cut(r.Text(0), "\n"); head != "Usages of Shop.total() (2 overloads): 3 sites in 2 files (2 verified, 1 unverified: matched by name only); 2 holders: 1 in main sources, 1 in tests." {
		t.Errorf("head: %s", head)
	}
	// The test's member mention matched two overloads by name: unverified.
	if r.Verified != 2 || r.Unverified != 1 {
		t.Errorf("verified %d, unverified %d; want 2 and 1", r.Verified, r.Unverified)
	}
}

// A test file whose top-level code uses the symbol (describe and it callbacks: no declaration
// holds the call) is a holder in tests; a document naming it is none.
func TestUsagesCountsTopLevelTestCode(t *testing.T) {
	frags := fixture(false)
	tf := frag("test/run.test.x", graph.Syntactic, "code")
	tf.Mentions = []graph.Mention{{Kind: graph.MentionMember, Text: "a.Base#run", Span: graph.SpanOn(4, 3, 6)}}
	g := build(t, append(frags, tf)...)
	head, _, _ := strings.Cut(Usages(g, "Base.run").Text(0), "\n")
	if want := "; 2 holders: 1 in main sources, 1 in tests."; !strings.HasSuffix(head, want) {
		t.Errorf("head %q, want it to end %q", head, want)
	}
}

// A Go package is named by its import path's last segments: calc.Add is
// example.com/tiny/calc.Add, as Go code spells the call.
func TestResolveByPackageSegment(t *testing.T) {
	const sAdd = "go gomod example.com/tiny v0 `example.com/tiny/calc`/Add()."
	f := frag("calc/calc.go", graph.Exact, "code")
	f.Decls = []graph.Decl{{Symbol: sAdd, Kind: graph.KindFunction, Name: "Add", Span: graph.SpanOn(5, 6, 9)}}
	g := build(t, f)
	for _, q := range []string{"calc.Add", "tiny/calc.Add", "example.com/tiny/calc.Add", "Add"} {
		if nodes, _ := Resolve(g, q); len(nodes) != 1 || nodes[0].ID != sAdd {
			t.Errorf("Resolve(%q) = %v", q, nodes)
		}
	}
	if nodes, _ := Resolve(g, "alc.Add"); len(nodes) != 0 {
		t.Errorf("a partial segment matched: %v", nodes)
	}
}

// A declaration is named by the name its module gives itself too, where the module's path ends in another
// (a version, a folder's name): code that uses it writes that one. The names its path gives stay.
func TestResolveByTheModulesOwnName(t *testing.T) {
	const (
		two   = "lang mgr example.com/lib v0 `example.com/lib/v2`/"
		three = "lang mgr gopkg.in/yaml v0 `gopkg.in/yaml.v3`/"
		other = "lang mgr example.com/other v0 `example.com/other/lib`/"
		none  = "lang mgr example.com/none v0 `example.com/none/v2`/"
	)
	decl := func(sym string, kind graph.DeclKind, name string, line int) graph.Decl {
		return graph.Decl{Symbol: sym, Kind: kind, Name: name, Span: graph.SpanOn(line, 1, 4)}
	}
	file := func(path string, ds ...graph.Decl) *graph.Fragment {
		f := frag(path, graph.Exact, strings.Repeat("code code\n", 9))
		f.Decls = ds
		return f
	}
	module, fn, typ, method := graph.KindModule, graph.KindFunction, graph.KindType, graph.KindMethod
	g := build(t, file("lib.x", decl(two, module, "lib", 1), decl(two+"Foo().", fn, "Foo", 2), decl(two+"Box#", typ, "Box", 3), decl(two+"Box#Get(int).", method, "Get", 4)),
		file("yaml.x", decl(three, module, "yaml", 1), decl(three+"Load().", fn, "Load", 2)),
		file("other/lib/o.x", decl(other, module, "lib", 1), decl(other+"Only().", fn, "Only", 2), decl(other+"Foo().", fn, "Foo", 3)),
		file("none.x", decl(none+"Bare().", fn, "Bare", 2)))
	for q, want := range map[string][]string{
		"lib.Foo":                {two + "Foo().", other + "Foo()."},
		"lib/v2.Foo":             {two + "Foo()."},
		"v2.Foo":                 {two + "Foo()."},
		"example.com/lib/v2.Foo": {two + "Foo()."},
		"lib.Foo()":              {two + "Foo().", other + "Foo()."},
		"lib.Box":                {two + "Box#"},
		"lib.Box.Get":            {two + "Box#Get(int)."},
		"lib.Box.Get(int)":       {two + "Box#Get(int)."},
		"Box.Get":                {two + "Box#Get(int)."},
		"yaml.Load":              {three + "Load()."},
		"yaml.v3.Load":           {three + "Load()."},
		"lib.Only":               {other + "Only()."},
		"none.Bare":              nil,
		"ib.Foo":                 nil,
		"lib.Get":                nil,
		"lib.Load":               nil,
	} {
		nodes, _ := Resolve(g, q)
		var got []string
		for _, n := range nodes {
			got = append(got, n.ID)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("Resolve(%q) = %v, want %v", q, got, want)
		}
	}
}

// A file that defines an anchor and uses it too (a table and a foreign key to it) answers with
// a definition row and a use row, not one use row.
func TestUsagesDefinesAndUsesInOneFile(t *testing.T) {
	f := frag("db/schema.x", graph.Syntactic, "schema")
	f.Anchors = []graph.AnchorFact{
		{Kind: graph.AnchorTable, Name: "customers", Rel: graph.RelDefines, Grade: graph.Declared, Span: graph.SpanOn(1, 14, 23)},
		{Kind: graph.AnchorTable, Name: "customers", Rel: graph.RelUses, Grade: graph.Declared, Span: graph.SpanOn(5, 30, 39)},
	}
	got := Usages(build(t, f), "table:customers").Text(0)
	if !strings.Contains(got, "1 definition, 1 use") || !strings.Contains(got, "defined:\n  db/schema.x:1\n") ||
		!strings.Contains(got, "used:\n  db/schema.x:5") {
		t.Errorf("got:\n%s", got)
	}
}

// A dotted name finds what it obviously names: Owner.member, a qualified name, '#' for '.', a
// trailing parameter list ignored, a glob in any part, and a namespace by its declared name.
func TestFindDotted(t *testing.T) {
	ns := "lang . . . `m/go-thing`/"
	thing := frag("m/conn.x", graph.Exact, "code")
	thing.Decls = []graph.Decl{
		{Symbol: ns, Kind: graph.KindModule, Subkind: "package", Name: "thing", Span: graph.SpanOn(1, 1, 5)},
		{Symbol: ns + "Conn#", Kind: graph.KindType, Name: "Conn", Span: graph.SpanOn(2, 6, 10)},
		{Symbol: ns + "Conn#Close().", Kind: graph.KindMethod, Name: "Close", Parent: ns + "Conn#", Span: graph.SpanOn(3, 6, 11)},
	}
	g := build(t, append(fixture(false), thing)...)
	for _, tc := range []struct {
		pattern string
		want    []string
	}{
		{"Shop.total", []string{sTotal1, sTotal2}},
		{"shop.TOTAL", []string{sTotal1, sTotal2}},
		{"Shop#total", []string{sTotal1, sTotal2}},
		{"Shop.total()", []string{sTotal1, sTotal2}},
		{"Shop.total(int)", []string{sTotal1, sTotal2}},
		{"a.Shop", []string{sShop}},
		{"a.Shop.items", []string{sItems}},
		{"a.Shop.*", []string{sTotal1, sTotal2, sItems}},
		{"Cart.check*", []string{sCheckout}},
		{"*.run", []string{sRun}},
		{"Base.total", nil},
		{"b.Shop", nil},
		{"hop.total", nil},
		{"thing.Conn", []string{ns + "Conn#"}},
		{"thing.Conn.Close", []string{ns + "Conn#Close()."}},
		{"go-thing.Conn", []string{ns + "Conn#"}},
		{"m/go-thing.Conn", []string{ns + "Conn#"}},
		{"Conn.Close", []string{ns + "Conn#Close()."}},
	} {
		var got []string
		for _, d := range Find(g, tc.pattern).Decls {
			got = append(got, d.ID)
		}
		slices.Sort(got)
		want := slices.Clone(tc.want)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("Find(%q) = %v, want %v", tc.pattern, got, want)
		}
	}
	// A dotted anchor name is still found by its whole name.
	if r := Find(g, "token"); len(r.Anchors) != 1 {
		t.Errorf("anchors: %v", r.Anchors)
	}
}

// A package that cannot use the target's (no type-checked file of it refers to a symbol of the
// target's package) does not count against an answer's completeness, even when its own files did
// not type-check (jk's e2e/agentbench/tasks, a nested Go module that compiles only in a task's
// sandbox, made every Go answer of the workspace "not complete"). A package that uses the
// target's still counts, broken files and all.
func TestUsagesCompletenessPerPackage(t *testing.T) {
	const (
		sRun  = "go gomod example.com/app . `example.com/app/run`/Run()."
		sMain = "go gomod example.com/app . `example.com/app`/main()."
		sTask = "go gomod example.com/tasks . `example.com/tasks`/Task()."
		sUser = "go gomod example.com/user . `example.com/user`/Use()."
		sStd  = "go gomod std . `fmt`/Println()."
	)
	run := frag("run/run.go", graph.Exact, "code")
	run.Decls = []graph.Decl{{Symbol: sRun, Kind: graph.KindFunction, Name: "Run", Span: graph.SpanOn(3, 6, 9)}}
	main := frag("main.go", graph.Exact, "code")
	main.Decls = []graph.Decl{{Symbol: sMain, Kind: graph.KindFunction, Name: "main", Span: graph.SpanOn(3, 6, 10)}}
	main.Refs = []graph.Ref{{From: sMain, To: sRun, Rel: graph.RelCall, Span: graph.SpanOn(4, 6, 9)}}
	task := frag("tasks/task.go", graph.Exact, "code")
	task.Files[0].Partial = true // type errors: it compiles only elsewhere
	task.Decls = []graph.Decl{{Symbol: sTask, Kind: graph.KindFunction, Name: "Task", Span: graph.SpanOn(3, 6, 10)}}
	task.Refs = []graph.Ref{{From: sTask, To: sStd, Rel: graph.RelCall, Span: graph.SpanOn(4, 6, 13)}}
	r := Usages(build(t, run, main, task), "Run")
	if !r.Complete || r.Coverage.Partial != 0 || r.Coverage.Files != 2 {
		t.Errorf("a broken package that does not use the target's: complete %v, coverage %+v\n%s", r.Complete, r.Coverage, r.Text(0))
	}

	user := frag("user/use.go", graph.Exact, "code")
	user.Decls = []graph.Decl{{Symbol: sUser, Kind: graph.KindFunction, Name: "Use", Span: graph.SpanOn(3, 6, 9)}}
	user.Refs = []graph.Ref{{From: sUser, To: sRun, Rel: graph.RelCall, Span: graph.SpanOn(4, 6, 9)}}
	broken := frag("user/broken.go", graph.Exact, "code")
	broken.Files[0].Partial = true
	broken.Decls = []graph.Decl{{Symbol: "go gomod example.com/user . `example.com/user`/Broken().", Kind: graph.KindFunction, Name: "Broken", Span: graph.SpanOn(3, 6, 12)}}
	r = Usages(build(t, run, main, task, user, broken), "Run")
	if r.Complete || r.Coverage.Partial != 1 {
		t.Errorf("a broken file of a package that uses the target's: complete %v, coverage %+v", r.Complete, r.Coverage)
	}

	// A name match is no use: a broken package whose only edge into the target's package is one
	// the linker inferred by name (jk's e2e/agentbench/ts/tasks: a method call on a value the
	// checker could not type, matched to a method of jk's own module) still cannot use the target's.
	guess := frag("tasks/guess.go", graph.Exact, "code")
	guess.Files[0].Partial = true
	guess.Decls = []graph.Decl{{Symbol: "go gomod example.com/tasks . `example.com/tasks`/Guess().", Kind: graph.KindFunction, Name: "Guess", Span: graph.SpanOn(3, 6, 11)}}
	for _, g := range []graph.Grade{graph.Inferred, graph.Ambiguous} {
		guess.Refs = []graph.Ref{{From: "go gomod example.com/tasks . `example.com/tasks`/Guess().", To: sMain, Rel: graph.RelCall, Grade: g, Span: graph.SpanOn(4, 6, 10)}}
		r = Usages(build(t, run, main, task, guess), "Run")
		if !r.Complete || r.Coverage.Partial != 0 {
			t.Errorf("a broken package whose only use of the target's package is %v: complete %v, coverage %+v\n%s", g, r.Complete, r.Coverage, r.Text(0))
		}
	}

	// A syntactic file counts whatever package it names: no type checker said what it uses.
	syn := frag("tasks/other.go", graph.Syntactic, "code")
	syn.Decls = []graph.Decl{{Symbol: "go gomod example.com/tasks . `example.com/tasks`/Other().", Kind: graph.KindFunction, Name: "Other", Span: graph.SpanOn(3, 6, 11)}}
	r = Usages(build(t, run, main, task, syn), "Run")
	if r.Complete || r.Coverage.Syntactic != 1 {
		t.Errorf("a syntactic file of another package: complete %v, coverage %+v", r.Complete, r.Coverage)
	}
}

// Calls a language dispatches at run time by name (a pack's context "dynamic <language>"), which
// no compiler bound, are named in the completeness line by count and language: the answer is not
// complete, and the line says why instead of only "matched by name". A marked site of another
// kind beside them keeps that line too; once every call is bound the answer is complete.
func TestUsagesNamesDynamicCalls(t *testing.T) {
	frags := func(ctx []string, grades []graph.Grade) []*graph.Fragment {
		fs := fixture(true)
		spec := frag("a/Spec.x", graph.Exact, "code")
		spec.Decls = []graph.Decl{{Symbol: "lang . . . a/Spec#", Kind: graph.KindType, Name: "Spec", Span: graph.SpanOn(1, 7, 11)}}
		for i := range ctx {
			spec.Refs = append(spec.Refs, graph.Ref{From: "lang . . . a/Spec#", To: sRun, Rel: graph.RelCall, Grade: grades[i], Context: ctx[i], Span: graph.SpanOn(3+i, 5, 8)})
		}
		return append(fs, spec)
	}
	for _, tc := range []struct {
		name     string
		ctx      []string
		grades   []graph.Grade
		complete bool
		want     []string
		not      []string
	}{
		{"three dynamic", []string{"dynamic Groovy", "dynamic Groovy", "dynamic Groovy"}, []graph.Grade{graph.Inferred, graph.Inferred, graph.Ambiguous}, false,
			[]string{"3 calls are dynamic Groovy (resolved at run time), listed as inferred"}, []string{"matched by name"}},
		{"one dynamic, one name match", []string{"dynamic Groovy", ""}, []graph.Grade{graph.Inferred, graph.Inferred}, false,
			[]string{"1 call is dynamic Groovy (resolved at run time)", "lines marked (inferred) or (ambiguous) were matched by name"}, nil},
		{"dynamic but bound", []string{"dynamic Groovy"}, []graph.Grade{graph.Bound}, true, []string{"Complete:"}, []string{"dynamic"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := Usages(build(t, frags(tc.ctx, tc.grades)...), "Base.run")
			c := r.Completeness()
			if r.Complete != tc.complete {
				t.Errorf("complete %v, want %v: %s", r.Complete, tc.complete, c)
			}
			for _, w := range tc.want {
				if !strings.Contains(c, w) {
					t.Errorf("the completeness line does not say %q: %s", w, c)
				}
			}
			for _, w := range tc.not {
				if strings.Contains(c, w) {
					t.Errorf("the completeness line says %q: %s", w, c)
				}
			}
		})
	}
}

// A module's default export answers to its file's name, as its importers call it: a single-file
// component StepList.vue is StepList; a name some declaration has is that declaration.
func TestResolveDefaultExportByFileName(t *testing.T) {
	comp := frag("web/StepList.vue", graph.Exact, "code")
	comp.Decls = []graph.Decl{{Symbol: "web . . . web/StepList#default.", Kind: graph.KindVariable, Subkind: "component", Name: "default", Span: graph.SpanOn(1, 1, 2)}}
	page := frag("web/Page.vue", graph.Exact, "code")
	page.Decls = []graph.Decl{{Symbol: "web . . . web/Page#default.", Kind: graph.KindVariable, Subkind: "component", Name: "default", Span: graph.SpanOn(1, 1, 2)}}
	page.Refs = []graph.Ref{{From: "web . . . web/Page#default.", To: "web . . . web/StepList#default.", Rel: graph.RelReference, Span: graph.SpanOn(4, 8, 16)}}
	g := build(t, comp, page)
	for q, want := range map[string]string{"StepList": "web . . . web/StepList#default.", "steplist": "web . . . web/StepList#default.", "Nothing": "", "StepList.x": ""} {
		nodes, _ := Resolve(g, q)
		got := ""
		if len(nodes) == 1 {
			got = nodes[0].ID
		}
		if got != want || len(nodes) > 1 {
			t.Errorf("Resolve(%q) = %v, want %q", q, nodes, want)
		}
	}
	if got := Usages(g, "StepList").Text(0); !strings.Contains(got, "web/Page.vue:4") {
		t.Errorf("usages of a component by its file's name:\n%s", got)
	}
}

// A listing past its budget is counted by kind, each with the call that lists it (JK-9YS9K: an
// unfiltered find on a large tree showed its first lines and said to raise the budget past the
// most an answer may be asked for).
func TestFindPastItsBudgetCountsByKind(t *testing.T) {
	big := frag("a/Big.x", graph.Exact, "code")
	big.Decls = []graph.Decl{{Symbol: "lang . . . a/Big#", Kind: graph.KindType, Name: "Big", Span: graph.SpanOn(1, 7, 10)}}
	for i := range 60 {
		big.Decls = append(big.Decls, graph.Decl{Symbol: fmt.Sprintf("lang . . . a/Big#m%d().", i), Kind: graph.KindMethod,
			Name: fmt.Sprintf("m%d", i), Parent: "lang . . . a/Big#", Span: graph.SpanOn(i+2, 7, 9)})
	}
	g := build(t, append(fixture(true), big)...)
	r := Find(g, "*")
	r.Filters = []callform.Arg{{Name: "visibility", Value: "public"}}
	check(t, "past its budget", r.Text(300), `72 matches: listed they take ~755 tokens, past this answer's 300, so they are counted by kind; each kind's call lists it:
Complete: a type checker read every file that could declare it, and every edge counted is bound or declared.
  method  65: find(visibility="public", kind=method)
  type  4: find(visibility="public", kind=type)
  class  1: find(visibility="public", kind=class)
  env anchor  1: find(name="env:*", visibility="public")
  field  1: find(visibility="public", kind=field)
Narrow further with name (a glob: Shop*, or Owner.member), visibility, extends, implements or annotated. Every one: raise the token budget to 755.`)
	r.Form = callform.CLI
	if got := r.Text(300); !strings.Contains(got, "  method  65: jk code find '*' --visibility public --kind method\n") ||
		!strings.Contains(got, "  env anchor  1: jk code find 'env:*' --visibility public\n") || strings.Contains(got, "find(") {
		t.Errorf("in the command line's form: %s", got)
	}
	if got := r.Text(1000); strings.Contains(got, "counted by kind") {
		t.Errorf("within its budget, counted: %s", got)
	}
	if got := Find(g, "m*").Text(100); strings.Contains(got, "counted by kind") || !strings.Contains(got, "TRUNCATED") {
		t.Errorf("one kind is cut, not counted: %s", got)
	}
}

// A usages answer past its budget lists every file first, with its count of sites and their lines
// while they fit, main sources before tests, then the rows while they fit; its first line says
// what was cut and the call that gives all of it. The head's counts are the whole answer's.
func TestUsagesCutListsEveryFile(t *testing.T) {
	var frags []*graph.Fragment
	frags = append(frags, fixture(false)...)
	for i := range 40 {
		p := fmt.Sprintf("src/a/User%02d.x", i)
		if i%10 == 9 {
			p = fmt.Sprintf("src/test/a/User%02dTest.x", i)
		}
		f := frag(p, graph.Exact, "code")
		for j := range 3 {
			sym := fmt.Sprintf("lang . . . a/User%02d#m%d().", i, j)
			f.Decls = append(f.Decls, graph.Decl{Symbol: sym, Kind: graph.KindMethod, Name: fmt.Sprintf("m%d", j), Span: graph.SpanOn(10*j+1, 7, 9)})
			f.Refs = append(f.Refs, graph.Ref{From: sym, To: sRun, Rel: graph.RelCall, Span: graph.SpanOn(10*j+2, 3, 8)})
		}
		frags = append(frags, f)
	}
	g := build(t, frags...)
	r := Usages(g, "Base.run")
	whole := r.Text(100_000)
	tests := []struct {
		name   string
		budget int
		form   callform.Form
		want   []string // lines or parts of the answer
		lacks  []string
	}{
		{name: "uncut", budget: 100_000, lacks: []string{"[!] CUT", "Files ("}},
		{name: "every file with its lines, then some rows", budget: 900, form: callform.CLI,
			want: []string{"[!] CUT to the ~900-token budget: every file is listed; left out: ", " of 121 rows (holder, file, lines). All of it, ~",
				" tokens: jk code usages Base.run --budget ", "\nFiles (41):\n", "\n  src/a/User00.x  3 sites: 2,12,22\n",
				"\n  src/test/a/User39Test.x  3 sites: 2,12,22\n", "\nBy holder:\n", "more rows cut\nSearched: "}},
		{name: "every file, lines while they fit, no row", budget: 500,
			want: []string{"left out: the lines of 32 files and 121 of 121 rows (holder, file, lines). All of it, ~",
				`usages(address="Base.run", token_budget=`, "\n  src/a/User00.x  3 sites: 2,12,22\n", "\n  src/test/a/User39Test.x  3 sites\n",
				"\n... 121 more rows cut\n"},
			lacks: []string{"By holder:"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r.Form = tc.form
			out := r.Text(tc.budget)
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("lacks %q:\n%s", w, out)
				}
			}
			for _, w := range tc.lacks {
				if strings.Contains(out, w) {
					t.Errorf("has %q:\n%s", w, out)
				}
			}
			head, _, _ := strings.Cut(whole, "\n")
			if !strings.Contains(out, head+"\n") {
				t.Errorf("the head %q is not the whole answer's:\n%s", head, out)
			}
			if n := strings.Count(out, ".x  "); n < 41 && tc.budget < 100_000 {
				t.Errorf("%d files listed, want 41:\n%s", n, out)
			}
			// The files come in order: main sources, then tests.
			if i, j := strings.Index(out, "src/test/a/User09Test.x  "), strings.Index(out, "src/a/User38.x  "); tc.budget < 100_000 && (i < 0 || j < 0 || i < j) {
				t.Errorf("tests are not after main sources:\n%s", out)
			}
		})
	}
	// The call it names gives the whole answer.
	r.Form = callform.MCP
	out := r.Text(500)
	tokens, err := strconv.Atoi(out[strings.Index(out, "token_budget=")+len("token_budget=") : strings.Index(out, ")\n")])
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Text(tokens); got != whole {
		t.Errorf("token_budget=%d does not give the whole answer:\n%s", tokens, got)
	}
}

// Uses by name on values of unknown type, too many declarations having the name to list them,
// keep every answer about one from saying complete or that nothing uses it.
func TestUnlistedUsesAreNotComplete(t *testing.T) {
	var fs []*graph.Fragment
	for i := range 6 {
		ty := fmt.Sprintf("java . . . p%d/T#", i)
		f := frag(fmt.Sprintf("p%d/T.x", i), graph.Exact, "code")
		f.Decls = []graph.Decl{{Symbol: ty, Kind: graph.KindType, Name: "T", Span: graph.SpanOn(1, 1, 2)},
			{Symbol: ty + "code.", Kind: graph.KindField, Name: "code", Parent: ty, Span: graph.SpanOn(2, 1, 5)}}
		fs = append(fs, f)
	}
	user := frag("app/Run.x", graph.Exact, "code")
	user.Decls = []graph.Decl{{Symbol: "java . . . app/Run#", Kind: graph.KindType, Name: "Run", Span: graph.SpanOn(1, 1, 4)}}
	if r := Usages(build(t, append(fs, user)...), "p0.T.code"); !r.Complete {
		t.Fatalf("without a use by name: %s", r.Text(0))
	}
	user.Mentions = []graph.Mention{{From: "java . . . app/Run#", Kind: graph.MentionName, Text: "code", Rel: graph.RelWrite, Span: graph.SpanOn(4, 3, 7),
		Scheme: "java", DeclKinds: []graph.DeclKind{graph.KindField}, Unique: true, Hidden: true, Context: "dynamic x"}}
	g := build(t, append(fs, user)...)
	r := Usages(g, "p0.T.code")
	if text := r.Text(0); r.Complete || !strings.Contains(text, "Not complete: 1 use by name") || !strings.Contains(text, "app/Run.x:4") || strings.Contains(text, "Nothing uses it") {
		t.Errorf("complete %v:\n%s", r.Complete, text)
	}
}

// A use bound to a declaration that a build wrote, whose source nothing tells, may be of any
// declaration of the name: an answer about one says so and where. The same use with no such mark is
// of something else (a library's), and so is one of another name.
func TestUsesOfABuiltDeclarationAreNotComplete(t *testing.T) {
	ask := func(to, context string) UsagesResult {
		lib := frag("lib/T.x", graph.Exact, "code")
		lib.Decls = []graph.Decl{{Symbol: "java . . . lib/T#", Kind: graph.KindType, Name: "T", Span: graph.SpanOn(1, 1, 2)},
			{Symbol: "java . . . lib/T#start().", Kind: graph.KindMethod, Name: "start", Parent: "java . . . lib/T#", Span: graph.SpanOn(2, 1, 6)}}
		user := frag("app/Run.x", graph.Exact, "code")
		user.Decls = []graph.Decl{{Symbol: "java . . . app/Run#", Kind: graph.KindType, Name: "Run", Span: graph.SpanOn(1, 1, 4)}}
		user.Refs = []graph.Ref{{From: "java . . . app/Run#", To: "java . . . " + to, Rel: graph.RelCall, Span: graph.SpanOn(4, 3, 8), Context: context}}
		return Usages(build(t, lib, user), "lib.T.start")
	}
	for name, r := range map[string]UsagesResult{"no mark": ask("lib/out/T#start().", ""), "another name": ask("lib/out/T#stop().", graph.UseBuilt)} {
		if text := r.Text(0); !r.Complete || !strings.Contains(text, "Nothing uses it") {
			t.Errorf("%s: complete %v:\n%s", name, r.Complete, text)
		}
	}
	r := ask("lib/out/T#start().", graph.UseBuilt)
	if text := r.Text(0); r.Complete || !strings.Contains(text, "Not complete: 1 use through a declaration of the name that a build wrote") || !strings.Contains(text, "app/Run.x:4") || !strings.Contains(text, "No use found") || strings.Contains(text, "Nothing uses it") {
		t.Errorf("complete %v:\n%s", r.Complete, text)
	}
}

// A use whose name is made at run time may be of any member its start allows: of any type, or of
// the one the pack names and those below it. An answer about one says so and where; one about a
// type such a use cannot be of, or whose code runs in no program with it, stays complete.
func TestNamesMadeAtRunTimeAreNotComplete(t *testing.T) {
	typed := func(dir, name, above string) *graph.Fragment {
		ty := "java . . . " + dir + "/" + name + "#"
		f := frag(dir+"/"+name+".x", graph.Exact, "code")
		f.Decls = []graph.Decl{{Symbol: ty, Kind: graph.KindType, Name: name, Span: graph.SpanOn(1, 1, 5)},
			{Symbol: ty + "code.", Kind: graph.KindField, Name: "code", Parent: ty, Span: graph.SpanOn(2, 1, 5)},
			{Symbol: ty + "getCode().", Kind: graph.KindMethod, Name: "getCode", Parent: ty, Span: graph.SpanOn(3, 1, 8)},
			{Symbol: ty + "send().", Kind: graph.KindMethod, Name: "send", Parent: ty, Span: graph.SpanOn(4, 1, 5)}}
		if above != "" {
			f.Refs = []graph.Ref{{From: ty, To: "java . . . " + above + "#", Rel: graph.RelInherits, Span: graph.SpanOn(1, 9, 12)}}
		}
		return f
	}
	const run = "java . . . app/Run#"
	use := func(to, rel string) *graph.Fragment {
		f := frag("app/Run.x", graph.Exact, "code")
		f.Decls = []graph.Decl{{Symbol: run, Kind: graph.KindType, Name: "Run", Span: graph.SpanOn(1, 1, 4)}}
		f.Refs = []graph.Ref{{From: run, To: "java . . . " + to, Rel: rel, Span: graph.SpanOn(7, 3, 9), Context: "dynamic x", Grade: graph.Ambiguous}}
		return f
	}
	for _, c := range []struct {
		name, to, rel string
		doubted       []string // of the eight members asked about
	}{
		{"none", "p/Part#send().", graph.RelCall, nil},
		{"any type's accessor", "`*`/`get*`.", graph.RelCall, []string{"Part.getCode", "Bolt.getCode", "Other.getCode"}},
		{"any type's field", "`*`/`*`.", graph.RelRead, []string{"Part.code", "Bolt.code", "Other.code"}},
		{"one that starts otherwise", "`*`/`getName*`.", graph.RelCall, nil},
		{"a type's, and those below it", "p/Part#`get*`.", graph.RelCall, []string{"Part.getCode", "Bolt.getCode"}},
		{"a type's below alone", "p/Bolt#`co*`.", graph.RelWrite, []string{"Bolt.code"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := build(t, typed("p", "Part", ""), typed("p", "Bolt", "p/Part"), typed("lib", "Other", ""), use(c.to, c.rel))
			for _, ty := range []string{"Part", "Bolt", "Other"} {
				for _, m := range []string{"code", "getCode", "send"} {
					q := ty + "." + m
					r := Usages(g, q)
					want := slices.Contains(c.doubted, q)
					text := r.Text(0)
					if q == "Part.send" && c.name == "none" {
						continue // listed
					}
					if r.Complete == want || strings.Contains(text, "made at run time may be of it: app/Run.x:7") != want || strings.Contains(text, "Nothing uses it") == want {
						t.Errorf("%s: doubted %v, want %v:\n%s", q, !r.Complete, want, text)
					}
				}
			}
			apart := g.WithApart(func(a, b string) bool { return strings.HasPrefix(a, "app/") && strings.HasPrefix(b, "lib/") })
			if r := Usages(apart, "Other.getCode"); !r.Complete {
				t.Errorf("a type whose code runs in no program with the use:\n%s", r.Text(0))
			}
			if r := Usages(apart, "Part.getCode"); r.Complete == slices.Contains(c.doubted, "Part.getCode") {
				t.Errorf("a type whose code does:\n%s", r.Text(0))
			}
		})
	}
}

// Usages answers for every declaration of a name, and says that they are several: functions of two
// packages, whose parent is no declaration, are no overloads of each other.
func TestUsagesOfTwoPackagesFunctions(t *testing.T) {
	l := graph.NewLinker("t")
	for _, p := range []string{"a", "b"} {
		if err := l.Put(&graph.Fragment{Unit: p, Tier: graph.Exact, Extractor: "x", Version: "1", Files: []graph.File{{Path: p + "/f.x", Digest: graph.Digest([]byte(p)), Kind: "code"}},
			Decls: []graph.Decl{{Symbol: "lang . . . " + p + "/f().", Kind: graph.KindFunction, Name: "f", Span: graph.SpanOn(1, 1, 2)}}}); err != nil {
			t.Fatal(err)
		}
	}
	if got := Usages(l.Graph(), "f").Text(0); !strings.Contains(got, "f (2 declarations of that name, each use names its own)") {
		t.Errorf("says:\n%s", got)
	}
	if got := Impact(l.Graph(), 0, "f").Text(0); !strings.Contains(got, "f (2 declarations of that name, taken together)") {
		t.Errorf("transitive, says:\n%s", got)
	}
	if got := Impact(l.Graph(), 0, "a.f").Text(0); strings.Contains(got, "declarations of that name") {
		t.Errorf("a.f, transitive, says:\n%s", got)
	}
}
