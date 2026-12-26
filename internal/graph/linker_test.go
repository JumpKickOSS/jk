package graph

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

func TestLinkerResolvesMentions(t *testing.T) {
	g := link(t, shopFragment(), baseFragment(), cartFragment())
	got := edgeLines(g.FileEdges("shop/Cart.x"))
	want := []string{
		"file:shop/Cart.x -contains-> " + symCart + " declared shop/Cart.x:1:7-11",
		"file:shop/Cart.x -import-> file:shop/Base.x declared shop/Cart.x:11:1-7",
		"file:shop/Cart.x -reference-> file:shop/Shop.x declared shop/Cart.x:10:1-7",
		symCart + " -contains-> " + symCheckout + " declared shop/Cart.x:2:7-15",
		symCheckout + " -call-> " + symRun + " declared shop/Cart.x:5:10-13",
		symCheckout + " -call-> " + symTotal1 + " ambiguous shop/Cart.x:3:10-15",
		symCheckout + " -call-> " + symTotal2 + " ambiguous shop/Cart.x:3:10-15",
		symCheckout + " -call-> " + symTotal2 + " declared shop/Cart.x:4:10-15",
		symCheckout + " -reference-> " + symShop + " inferred shop/Cart.x:6:1-5",
		symCheckout + " -reference-> " + symTotal1 + " ambiguous shop/Cart.x:7:1-6",
		symCheckout + " -reference-> " + symTotal2 + " ambiguous shop/Cart.x:7:1-6",
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("Cart edges:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if e := g.Supertypes(symShop); len(e) != 1 || e[0].To != symBase || e[0].Grade != Declared {
		t.Errorf("Shop's supertypes: %v", e)
	}
	lib, ok := g.Node(symLib)
	if !ok || lib.Declared() || lib.Name != "Money" {
		t.Errorf("library node: %+v %v", lib, ok)
	}
}

// The exact tier supersedes the syntactic one for the same occurrence, keeps
// what only the syntactic tier saw, and its grade is bound.
func TestLinkerExactSupersedesSyntactic(t *testing.T) {
	g := link(t, shopFragment(), baseFragment(), cartFragment(), cartExact())
	calls := edgeLines(g.Callers(symTotal1))
	want := []string{symCheckout + " -call-> " + symTotal1 + " bound shop/Cart.x:3:10-15"}
	if !slices.Equal(calls, want) {
		t.Errorf("callers of total(+1): %v", calls)
	}
	if c := edgeLines(g.Callers(symTotal2)); len(c) != 1 || !strings.Contains(c[0], "declared shop/Cart.x:4:") {
		t.Errorf("callers of total(+2): the syntactic call only the scanner saw stays: %v", c)
	}
	n, _ := g.Node(symCheckout)
	if n.Signature != "void checkout()" {
		t.Errorf("checkout's declaration is the exact one: %+v", n)
	}
	if contains := g.Incoming(symCart, RelContains); len(contains) != 1 || contains[0].Grade != Bound {
		t.Errorf("Cart is declared once, bound: %v", contains)
	}
}

// A syntactic declaration whose id differs from the exact one at the same
// name span is replaced, and facts from it follow the exact id.
func TestLinkerRemapsSupersededDeclarations(t *testing.T) {
	syn := &Fragment{Unit: "a.x", Tier: Syntactic, Extractor: "scan", Version: "1", Files: file("a.x"),
		Decls:   []Decl{{Symbol: "lang . . . A#f().", Kind: KindMethod, Name: "f", Span: SpanOn(2, 3, 4)}},
		Anchors: []AnchorFact{{From: "lang . . . A#f().", Kind: AnchorEnv, Name: "HOME_DIR", Rel: RelUses, Grade: Declared, Span: SpanOn(3, 1, 9)}},
	}
	ex := &Fragment{Unit: "u", Tier: Exact, Extractor: "c", Version: "1", Files: file("a.x"),
		Decls: []Decl{{Symbol: "lang . . . A#f(+1).", Kind: KindMethod, Name: "f", Span: SpanOn(2, 3, 4)}},
	}
	g := link(t, syn, ex)
	if g.Has("lang . . . A#f().") {
		t.Error("the superseded syntactic id is still a node")
	}
	uses := g.Incoming("env:HOME_DIR")
	if len(uses) != 1 || uses[0].From != "lang . . . A#f(+1)." {
		t.Errorf("the anchor use follows the exact id: %v", uses)
	}
}

// An exact fragment read from other contents than the file's syntactic
// fragment is left out and listed as stale.
func TestLinkerIgnoresStaleExactFacts(t *testing.T) {
	ex := cartExact()
	ex.Files[0].Digest = "sha256:older"
	g := link(t, shopFragment(), baseFragment(), cartFragment(), ex)
	if got := g.Stale(); len(got) != 1 || got[0] != (StaleUnit{Unit: "shop", Path: "shop/Cart.x"}) {
		t.Errorf("Stale() = %v", got)
	}
	for _, e := range g.Callers(symTotal1) {
		if e.Grade == Bound {
			t.Errorf("a stale exact call was used: %v", e)
		}
	}
	// Without a syntactic fragment there is nothing to be stale against.
	g = link(t, shopFragment(), baseFragment(), ex)
	if len(g.Stale()) != 0 || len(g.Callers(symTotal1)) != 1 {
		t.Errorf("exact alone: stale %v, callers %v", g.Stale(), g.Callers(symTotal1))
	}
}

// A type checker's facts at the place of a syntactic anchor mention (a string key the checker
// reads as a property) supersede a name mention there, not the anchor mention: only an exact
// anchor mention at the same place does.
func TestLinkerExactKeepsSyntacticAnchorMentions(t *testing.T) {
	defs := &Fragment{Unit: "api.go", Tier: Syntactic, Extractor: "scan", Version: "1", Files: file("api.go"),
		Anchors: []AnchorFact{{Kind: AnchorRoute, Name: "GET /orders", Rel: RelDefines, Grade: Declared, Span: LineSpan(1)},
			{Kind: AnchorEnv, Name: "TOKEN", Rel: RelDefines, Grade: Declared, Span: LineSpan(2)}}}
	syn := &Fragment{Unit: "t.ts", Tier: Syntactic, Extractor: "scan", Version: "1", Files: file("t.ts"),
		Mentions: []Mention{
			{Kind: MentionAnchor, AnchorKind: AnchorRoute, Text: "GET /orders", Span: SpanOn(2, 5, 20)},
			{Kind: MentionAnchor, AnchorKind: AnchorEnv, Text: "TOKEN", Span: SpanOn(3, 5, 10)},
			{Kind: MentionName, Text: "orders", Span: SpanOn(4, 5, 11)},
		}}
	ex := &Fragment{Unit: "u", Tier: Exact, Extractor: "c", Version: "1", Files: file("t.ts"),
		Refs: []Ref{{From: "", To: "lang . . . T#key.", Rel: RelReference, Grade: Bound, Span: SpanOn(2, 5, 20)},
			{From: "", To: "lang . . . T#orders.", Rel: RelReference, Grade: Bound, Span: SpanOn(4, 5, 11)}},
		Mentions: []Mention{{Kind: MentionAnchor, AnchorKind: AnchorEnv, Text: "TOKEN", Span: SpanOn(3, 5, 10)}},
	}
	g := link(t, defs, syn, ex)
	var got []string
	for _, e := range g.FileEdges("t.ts") {
		if AnchorKindOf(e.To) != "" {
			got = append(got, e.To+" "+e.Grade.String())
		}
	}
	slices.Sort(got)
	if want := []string{"env:TOKEN inferred", "route:GET /orders inferred"}; !slices.Equal(got, want) {
		t.Errorf("anchor edges of t.ts = %v, want %v", got, want)
	}
}

func TestLinkerAnchorMentions(t *testing.T) {
	defs := &Fragment{Unit: "app.yml", Tier: Syntactic, Extractor: "cfg", Version: "1", Files: file("app.yml"),
		Anchors: []AnchorFact{
			{Kind: AnchorConfig, Name: "shop.max-items", Rel: RelDefines, Grade: Declared, Span: LineSpan(1)},
			{Kind: AnchorConfig, Name: "shop.currency", Rel: RelDefines, Grade: Declared, Span: LineSpan(2)},
			{Kind: AnchorConfig, Name: "server.port", Rel: RelDefines, Grade: Declared, Span: LineSpan(3)},
			{Kind: AnchorRoute, Name: "GET /orders/{id}", Rel: RelDefines, Grade: Declared, Span: LineSpan(4)},
			{Kind: AnchorRoute, Name: "GET /orders/new", Rel: RelDefines, Grade: Declared, Span: LineSpan(5)},
			{Kind: AnchorRoute, Name: "GET /{x}", Rel: RelDefines, Grade: Declared, Span: LineSpan(6)},
			{Kind: AnchorColumn, Name: "orders.status", Rel: RelDefines, Grade: Declared, Span: LineSpan(7)},
			{Kind: AnchorColumn, Name: "items.status", Rel: RelDefines, Grade: Declared, Span: LineSpan(8)},
			{Kind: AnchorColumn, Name: "items.sku", Rel: RelDefines, Grade: Declared, Span: LineSpan(9)},
			{Kind: AnchorEnv, Name: "TOKEN", Rel: RelDefines, Grade: Declared, Span: LineSpan(10)},
		},
	}
	uses := &Fragment{Unit: "use.txt", Tier: Syntactic, Extractor: "txt", Version: "1", Files: file("use.txt"),
		Mentions: []Mention{
			{Kind: MentionAnchor, AnchorKind: AnchorConfig, Text: "shop.*", Span: LineSpan(1)},
			{Kind: MentionAnchor, AnchorKind: AnchorConfig, Text: "shop.maxItems", Span: LineSpan(2)},
			{Kind: MentionAnchor, AnchorKind: AnchorConfig, Text: "never.set", Span: LineSpan(3)},
			{Kind: MentionAnchor, AnchorKind: AnchorRoute, Text: "GET /orders/42", Span: LineSpan(4)},
			{Kind: MentionAnchor, AnchorKind: AnchorRoute, Text: "GET /orders/new", Span: LineSpan(5)},
			{Kind: MentionAnchor, AnchorKind: AnchorRoute, Text: "GET /orders/{id}", Literal: true, Span: LineSpan(6)},
			{Kind: MentionAnchor, AnchorKind: AnchorRoute, Text: "GET /anything", Span: LineSpan(7)},
			{Kind: MentionAnchor, AnchorKind: AnchorColumn, Text: "status@orders,items", Span: LineSpan(8)},
			{Kind: MentionAnchor, AnchorKind: AnchorColumn, Text: "sku@orders,items", Span: LineSpan(9)},
			{Kind: MentionAnchor, AnchorKind: AnchorEnv, Text: "TOKEN", Span: LineSpan(10)},
			{Kind: MentionAnchor, AnchorKind: AnchorEnv, Text: "MISSING", Span: LineSpan(11)},
		},
	}
	g := link(t, defs, uses)
	got := edgeLines(g.FileEdges("use.txt"))
	want := []string{
		"file:use.txt -uses-> config:shop.currency inferred use.txt:1 ctx=shop.*",
		"file:use.txt -uses-> config:shop.maxitems inferred use.txt:1 ctx=shop.*",
		"file:use.txt -uses-> config:shop.maxitems inferred use.txt:2 ctx=shop.maxItems",
		"file:use.txt -uses-> route:GET /orders/{} inferred use.txt:4 ctx=/orders/42",
		"file:use.txt -uses-> route:GET /orders/new inferred use.txt:5",
		"file:use.txt -uses-> route:GET /orders/{} declared use.txt:6 ctx=/orders/{id}",
		"file:use.txt -uses-> column:orders.status ambiguous use.txt:8",
		"file:use.txt -uses-> column:items.status ambiguous use.txt:8",
		"file:use.txt -uses-> column:items.sku inferred use.txt:9",
		"file:use.txt -uses-> env:TOKEN inferred use.txt:10",
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("anchor uses:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if g.Has("config:never.set") || g.Has("env:MISSING") {
		t.Error("a mention made an anchor")
	}
	if n, _ := g.Node("config:shop.maxitems"); n.Name != "shop.max-items" || n.Type != AnchorNode {
		t.Errorf("anchor node: %+v", n)
	}
}

// Linking incrementally, fragment by fragment with replacements and removals,
// gives the graph a fresh linker gives for the same fragments.
func TestLinkerIncrementalMatchesFull(t *testing.T) {
	pool := func(r *rand.Rand, i int) *Fragment { return randomFragment(r, i) }
	r := rand.New(rand.NewPCG(1, 2))
	l := NewLinker("k")
	live := map[string]*Fragment{}
	for step := 0; step < 900; step++ {
		unit := fmt.Sprintf("f%d.x", r.IntN(12))
		if r.IntN(5) == 0 {
			l.Remove(unit, Syntactic)
			delete(live, unit)
		} else {
			f := pool(r, step)
			f.Unit = unit
			f.Files[0].Path = unit
			if err := l.Put(f); err != nil {
				t.Fatal(err)
			}
			live[unit] = f
		}
		if step%3 != 0 {
			continue
		}
		inc := l.Graph()
		fresh := NewLinker("k")
		for _, u := range sortedKeys(live) {
			if err := fresh.Put(live[u]); err != nil {
				t.Fatal(err)
			}
		}
		full := fresh.Graph()
		if a, b := allEdges(inc), allEdges(full); !slices.Equal(a, b) {
			t.Fatalf("step %d: incremental edges differ:\n%s\nfull:\n%s", step, strings.Join(a, "\n"), strings.Join(b, "\n"))
		}
		if a, b := allNodes(inc), allNodes(full); !slices.Equal(a, b) {
			t.Fatalf("step %d: nodes differ:\n%v\n%v", step, a, b)
		}
	}
}

// randomFragment declares a few names from a small pool and mentions others,
// so declarations moving between files change what mentions resolve to.
func randomFragment(r *rand.Rand, seed int) *Fragment {
	names := []string{"A", "B", "C", "D"}
	f := &Fragment{Unit: "x", Tier: Syntactic, Extractor: "rand", Version: "1",
		Files: []File{{Path: "x", Digest: fmt.Sprint(seed)}}}
	typ := names[r.IntN(len(names))]
	tsym := "lang . . . " + strings.ToLower(typ) + fmt.Sprint(r.IntN(2)) + "/" + typ + "#"
	f.Decls = append(f.Decls, Decl{Symbol: tsym, Kind: KindType, Name: typ, Span: SpanOn(1, 1, 2)})
	msym := strings.TrimSuffix(tsym, "#") + "#m()."
	if r.IntN(2) == 0 {
		f.Decls = append(f.Decls, Decl{Symbol: msym, Kind: KindMethod, Name: "m", Parent: tsym, Span: SpanOn(2, 1, 2)})
	}
	for i := 0; i < 4; i++ {
		other := names[r.IntN(len(names))]
		line := 3 + i
		switch r.IntN(5) {
		case 0:
			f.Mentions = append(f.Mentions, Mention{From: tsym, Kind: MentionName, Text: other, Span: LineSpan(line)})
		case 1:
			q := strings.ToLower(other) + fmt.Sprint(r.IntN(2)) + "." + other
			f.Mentions = append(f.Mentions, Mention{From: tsym, Kind: MentionQualified, Text: q, Rel: RelInherits, Span: LineSpan(line)})
		case 2:
			q := strings.ToLower(other) + fmt.Sprint(r.IntN(2)) + "." + other
			f.Mentions = append(f.Mentions, Mention{From: tsym, Kind: MentionMember, Text: q + "#m", Span: LineSpan(line)})
		case 3:
			f.Mentions = append(f.Mentions, Mention{Kind: MentionAnchor, AnchorKind: AnchorEnv, Text: other, Span: LineSpan(line)})
		default:
			f.Anchors = append(f.Anchors, AnchorFact{Kind: AnchorEnv, Name: other, Rel: RelDefines, Grade: Declared, Span: LineSpan(line)})
		}
	}
	return f
}

func TestLinkerRejectsInvalidFragments(t *testing.T) {
	l := NewLinker("")
	bad := shopFragment()
	bad.Decls[0].File = 3
	if err := l.Put(bad); err == nil {
		t.Error("an out-of-range file index was accepted")
	}
	if l.Fragments() != 0 {
		t.Error("a rejected fragment was kept")
	}
}

func TestLinkerRemoveFile(t *testing.T) {
	l := NewLinker("")
	for _, f := range []*Fragment{shopFragment(), baseFragment(), cartFragment()} {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	l.Graph()
	l.Remove("shop/Base.x", Syntactic)
	g := l.Graph()
	if g.Has(symBase) || g.Has(FileID("shop/Base.x")) {
		t.Error("removed file's nodes remain")
	}
	if c := g.Callers(symRun); len(c) != 0 {
		t.Errorf("a call to a removed method remains: %v", c)
	}
	for _, e := range g.FileEdges("shop/Cart.x") {
		if e.Rel == RelImport {
			t.Errorf("the module mention still resolves: %v", e)
		}
	}
	if err := l.Put(baseFragment()); err != nil {
		t.Fatal(err)
	}
	if c := l.Graph().Callers(symRun); len(c) != 1 {
		t.Errorf("the call came back: %v", c)
	}
}

func TestRelativePath(t *testing.T) {
	for _, tt := range []struct{ from, link, want string }{
		{"docs/a.md", "b.md", "docs/b.md"},
		{"docs/a.md", "../src/x.go#L3", "src/x.go"},
		{"docs/a.md", "/README.md?x", "README.md"},
		{"a.md", "../../x", "x"},
		{"a.md", "#top", ""},
	} {
		if got := relativePath(tt.from, tt.link); got != tt.want {
			t.Errorf("relativePath(%q, %q) = %q, want %q", tt.from, tt.link, got, tt.want)
		}
	}
}

// A Unique name mention with several candidates is narrowed, never dropped while a plausible
// candidate is left: for a call, to what can be called; then to the file's own package and its
// imports. One left is inferred; a few are ambiguous; with none plausible it links to none.
func TestLinkerNarrowsUniqueNames(t *testing.T) {
	const (
		cas      = "go gomod m . `m/cas`/"
		prog     = "go gomod m . `m/prog`/"
		other    = "go gomod m . `m/other`/"
		put      = cas + "Store#PutBytes()."
		putField = prog + "Stats#PutBytes."
		closeA   = cas + "Store#Close()."
		closeB   = other + "File#Close()."
		closeC   = prog + "Conn#Close()."
	)
	decl := func(path, pkg string, ds ...Decl) *Fragment {
		f := &Fragment{Unit: path, Tier: Syntactic, Extractor: "scan", Version: "1", Files: file(path)}
		f.Decls = append(f.Decls, Decl{Symbol: "go gomod m . `" + pkg + "`/", Kind: KindModule, Name: pkg, Span: SpanOn(1, 9, 12)})
		f.Decls = append(f.Decls, ds...)
		return f
	}
	casF := decl("cas/store.go", "m/cas",
		Decl{Symbol: put, Kind: KindMethod, Name: "PutBytes", Span: SpanOn(3, 18, 26)},
		Decl{Symbol: closeA, Kind: KindMethod, Name: "Close", Span: SpanOn(4, 18, 23)})
	progF := decl("prog/stats.go", "m/prog",
		Decl{Symbol: putField, Kind: KindField, Name: "PutBytes", Span: SpanOn(3, 2, 10)},
		Decl{Symbol: closeC, Kind: KindMethod, Name: "Close", Span: SpanOn(4, 18, 23)})
	otherF := decl("other/file.go", "m/other",
		Decl{Symbol: closeB, Kind: KindMethod, Name: "Close", Span: SpanOn(3, 18, 23)})
	from := "go gomod m . `m/app`/run()."
	user := decl("app/run.go", "m/app", Decl{Symbol: from, Kind: KindFunction, Name: "run", Span: SpanOn(5, 6, 9)})
	name := func(n string, rel string, line int) Mention {
		return Mention{From: from, Kind: MentionName, Text: n, Rel: rel, Span: SpanOn(line, 3, 3+len(n)), Scheme: "go",
			DeclKinds: []DeclKind{KindMethod, KindField}, Unique: true}
	}
	user.Mentions = []Mention{
		{Kind: MentionQualified, Text: "m/cas", Rel: RelImport, Span: SpanOn(3, 8, 15)},
		name("PutBytes", RelCall, 6), // a method and a field: the call takes the method
		name("Close", RelCall, 7),    // three methods, one in an imported package
		name("PutBytes", RelRead, 8), // not a call: method and field, both in... cas only is imported
	}
	g := link(t, casF, progF, otherF, user)
	got := edgeLines(g.Outgoing(from, RelCall, RelRead))
	want := []string{
		from + " -call-> " + put + " inferred app/run.go:6:3-11",
		from + " -call-> " + closeA + " inferred app/run.go:7:3-8",
		from + " -read-> " + put + " inferred app/run.go:8:3-11",
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("narrowed edges:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// Without the import, Close has three candidates and none is plausible: no edge. With two
	// imported, both are linked, ambiguous.
	user.Mentions[0] = Mention{Kind: MentionQualified, Text: "m/zzz", Rel: RelImport, Span: SpanOn(3, 8, 15)}
	g = link(t, casF, progF, otherF, user)
	for _, e := range g.Outgoing(from, RelCall) {
		if strings.Contains(e.To, "Close") {
			t.Errorf("an implausible unique name linked: %v", e)
		}
	}
	user.Mentions[0] = Mention{Kind: MentionQualified, Text: "m/cas", Rel: RelImport, Span: SpanOn(3, 8, 15)}
	user.Mentions = append(user.Mentions, Mention{Kind: MentionQualified, Text: "m/other", Rel: RelImport, Span: SpanOn(4, 8, 15)})
	g = link(t, casF, progF, otherF, user)
	var closes []string
	for _, e := range g.Outgoing(from, RelCall) {
		if strings.Contains(e.To, "Close") {
			closes = append(closes, e.To+" "+e.Grade.String())
		}
	}
	slices.Sort(closes)
	if want := []string{closeA + " ambiguous", closeB + " ambiguous"}; !slices.Equal(closes, want) {
		t.Errorf("two plausible candidates: %v, want %v", closes, want)
	}
}

// A file whose facts are dropped and laid in again unchanged (a refresh replaces its syntactic
// parse before its new exact facts arrive) changes only that file: the files whose name-matched
// mentions link ambiguous to its overloads keep their edges and are not laid over the base
// again, over a heap or a frozen linker.
func TestLinkerRelinkChangesOnlyTheFile(t *testing.T) {
	const ta, tb, tc = "lang . . . shop/Shop#total(A).", "lang . . . shop/Shop#total(B).", "lang . . . shop/Shop#total(C)."
	shop := func(digest string, tier Tier) *Fragment {
		f := &Fragment{Unit: "shop/Shop.x", Tier: tier, Extractor: "scan", Version: "1",
			Files: []File{{Path: "shop/Shop.x", Digest: digest, Kind: "code"}}}
		if tier == Exact {
			f.Unit, f.Extractor = "exact:shop/Shop.x", "c"
			f.Decls = []Decl{
				{Symbol: symShop, Kind: KindType, Name: "Shop", Span: SpanOn(1, 7, 11)},
				{Symbol: ta, Kind: KindMethod, Name: "total", Parent: symShop, Span: SpanOn(3, 7, 12)},
				{Symbol: tb, Kind: KindMethod, Name: "total", Parent: symShop, Span: SpanOn(6, 7, 12)},
				{Symbol: tc, Kind: KindMethod, Name: "total", Parent: symShop, Span: SpanOn(9, 7, 12)},
			}
		}
		return f
	}
	var users []*Fragment
	for i := range 40 {
		p := fmt.Sprintf("shop/U%02d.x", i)
		from := fmt.Sprintf("lang . . . shop/U%02d#run().", i)
		users = append(users, &Fragment{Unit: p, Tier: Syntactic, Extractor: "scan", Version: "1", Files: file(p),
			Decls: []Decl{
				{Symbol: fmt.Sprintf("lang . . . shop/U%02d#", i), Kind: KindType, Name: fmt.Sprintf("U%02d", i), Span: SpanOn(1, 7, 10)},
				{Symbol: from, Kind: KindMethod, Name: "run", Parent: fmt.Sprintf("lang . . . shop/U%02d#", i), Span: SpanOn(2, 7, 10)},
			},
			Mentions: []Mention{{From: from, Kind: MentionMember, Text: "shop.Shop#total", Span: SpanOn(3, 10, 15)}},
		})
	}
	for _, frozen := range []bool{false, true} {
		t.Run(fmt.Sprintf("frozen=%v", frozen), func(t *testing.T) {
			store := map[unitKey]*Fragment{}
			l := NewLinker("test")
			l.SetLoader(func(unit string, tier Tier) (*Fragment, error) {
				if f := store[unitKey{unit, tier}]; f != nil {
					return f, nil
				}
				return nil, fmt.Errorf("not in the store: %s", unit)
			})
			put := func(f *Fragment) {
				t.Helper()
				store[unitKey{f.Unit, f.Tier}] = f
				if err := l.Put(f); err != nil {
					t.Fatal(err)
				}
			}
			for _, f := range append([]*Fragment{shop("sha256:1", Syntactic), shop("sha256:1", Exact)}, users...) {
				put(f)
			}
			l.Compact()
			if frozen {
				if err := l.Freeze(t.TempDir(), "t"); err != nil {
					t.Fatal(err)
				}
			}
			want := edgeLines(l.Graph().Callers(ta))
			if len(want) != 40 {
				t.Fatalf("callers of total(A): %d, want 40", len(want))
			}
			for round := range 3 {
				// The body edit: the new parse first (the old exact facts no longer apply), then the
				// exact facts of the new content.
				d := fmt.Sprintf("sha256:%d", round+2)
				put(shop(d, Syntactic))
				put(shop(d, Exact))
				l.resolve()
				var changed []string
				for _, p := range l.changedPaths() {
					changed = append(changed, l.strs.str(p))
				}
				if !slices.Equal(changed, []string{"shop/Shop.x"}) {
					t.Fatalf("round %d: changed files %v, want only shop/Shop.x", round, changed)
				}
				if got := edgeLines(l.Graph().Callers(ta)); !slices.Equal(got, want) {
					t.Fatalf("round %d: callers changed:\n%v\nwant\n%v", round, got, want)
				}
			}
		})
	}
}

// A reference bound to the declaration it sits in (a recursive call, a call of the method on
// another receiver of its type, one from a closure in its body) is a use of it: an edge from the
// declaration to itself, in a base and in an overlay over one.
func TestLinkerKeepsSelfReferences(t *testing.T) {
	const walk = "lang . . . shop/Tree#walk()."
	tree := func(digest string, lines ...int) *Fragment {
		f := &Fragment{Unit: "shop/Tree.x", Tier: Exact, Extractor: "c", Version: "1",
			Files: []File{{Path: "shop/Tree.x", Digest: digest, Kind: "code"}},
			Decls: []Decl{
				{Symbol: "lang . . . shop/Tree#", Kind: KindType, Name: "Tree", Span: SpanOn(1, 7, 11)},
				{Symbol: walk, Kind: KindMethod, Name: "walk", Parent: "lang . . . shop/Tree#", Span: SpanOn(2, 3, 7)},
			},
		}
		for _, l := range lines {
			f.Refs = append(f.Refs, Ref{From: walk, To: walk, Rel: RelCall, Span: SpanOn(l, 10, 14)})
		}
		return f
	}
	user := &Fragment{Unit: "shop/Use.x", Tier: Exact, Extractor: "c", Version: "1", Files: file("shop/Use.x"),
		Refs: []Ref{{To: walk, Rel: RelCall, Span: SpanOn(1, 1, 5)}}}
	lines := func(g *Graph) []string {
		var out []string
		for _, e := range g.Occurrences(walk) {
			out = append(out, e.From+" "+e.File+":"+e.Span.String())
		}
		slices.Sort(out)
		return out
	}
	l := NewLinker("test")
	for _, f := range []*Fragment{tree("sha256:1", 3, 4), user} {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	base := l.Compact()
	if err := l.Put(tree("sha256:2", 3, 5, 6)); err != nil {
		t.Fatal(err)
	}
	over := l.Graph()
	for _, c := range []struct {
		name string
		g    *Graph
		want []string
	}{
		{"base", base, []string{"file:shop/Use.x shop/Use.x:1:1-5", walk + " shop/Tree.x:3:10-14", walk + " shop/Tree.x:4:10-14"}},
		{"overlay", over, []string{"file:shop/Use.x shop/Use.x:1:1-5", walk + " shop/Tree.x:3:10-14", walk + " shop/Tree.x:5:10-14", walk + " shop/Tree.x:6:10-14"}},
	} {
		if got := lines(c.g); !slices.Equal(got, c.want) {
			t.Errorf("%s: uses of walk:\n%s\nwant:\n%s", c.name, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// A use by name nothing checked (Hidden, Unique) that links to some of its candidates, or to none,
// says so on every declaration of the name: calls on what is called, reads on the rest.
func TestUnlistedUsesByName(t *testing.T) {
	from := "java . . . app/Run#go()."
	frag := func(p string) *Fragment {
		return &Fragment{Unit: p, Tier: Exact, Extractor: "t", Version: "1", Files: []File{{Path: p, Digest: "sha256:" + p, Kind: "code"}}}
	}
	var fs []*Fragment
	for i := range 6 {
		pkg := fmt.Sprintf("p%d", i)
		ty := "java . . . " + pkg + "/T#"
		f := frag(pkg + "/T.x")
		f.Decls = []Decl{{Symbol: ty, Kind: KindType, Name: "T", Span: SpanOn(1, 1, 2)},
			{Symbol: ty + "code.", Kind: KindField, Name: "code", Parent: ty, Span: SpanOn(2, 1, 5)},
			{Symbol: ty + "send().", Kind: KindMethod, Name: "send", Parent: ty, Span: SpanOn(3, 1, 5)}}
		fs = append(fs, f)
	}
	user := frag("app/Run.x")
	user.Decls = []Decl{{Symbol: "java . . . app/", Kind: KindModule, Name: "app", Span: SpanOn(1, 9, 12)}, {Symbol: from, Kind: KindMethod, Name: "go", Span: SpanOn(2, 1, 3)}}
	mention := func(line int, hidden bool) Mention {
		return Mention{From: from, Kind: MentionName, Text: "code", Rel: RelRead, Span: SpanOn(line, 3, 7), Scheme: "java",
			DeclKinds: []DeclKind{KindField}, Unique: true, Hidden: hidden, Context: "dynamic x"}
	}
	user.Mentions = []Mention{mention(4, true), mention(5, false)}
	g := link(t, append(fs, user)...)
	node := func(id string) Node {
		n, ok := g.Node(id)
		if !ok {
			t.Fatalf("no node %s", id)
		}
		return n
	}
	for i := range 6 {
		es := g.Unlisted(node(fmt.Sprintf("java . . . p%d/T#code.", i)))
		if len(es) != 1 || es[0].Span.Line() != 4 || es[0].From != from {
			t.Errorf("p%d: unlisted %v, want the hidden read alone", i, es)
		}
		if es := g.Unlisted(node(fmt.Sprintf("java . . . p%d/T#send().", i))); len(es) != 0 {
			t.Errorf("a read is listed for a method: %v", es)
		}
	}
	// With two declarations in the file's own package they are linked, and the others still told of.
	user.Mentions = append(user.Mentions, Mention{Kind: MentionQualified, Text: "p0", Rel: RelImport, Span: SpanOn(1, 1, 2)})
	g = link(t, append(fs, user)...)
	if in := g.Incoming("java . . . p0/T#code.", RelRead); len(in) != 2 {
		t.Errorf("the imported package's: %v", in)
	}
	if es := g.Unlisted(node("java . . . p5/T#code.")); len(es) != 1 {
		t.Errorf("the others: %v", es)
	}
	// One declaration alone is listed, and nothing is left over.
	g = link(t, fs[0], user)
	if es := g.Unlisted(node("java . . . p0/T#code.")); len(es) != 0 {
		t.Errorf("an only candidate is listed and unlisted: %v", es)
	}
}
