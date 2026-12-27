package refactor

import (
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/templates"
	"jumpkick.build/jk/internal/graph/textuse"
)

// template adds the template file p, read by the templates extractor, to tr.
func (tr *tree) template(p, body string) {
	tr.file(p, body, graph.Outline) // writes it
	tr.frags = tr.frags[:len(tr.frags)-1]
	f, err := templates.Extractor.Extract(p, []byte(body))
	if err != nil {
		tr.t.Fatal(err)
	}
	tr.frags = append(tr.frags, f)
}

// outlined adds file p as one only an outline-tier extractor reads (a document).
func (tr *tree) outlined(p, body string) { tr.file(p, body, graph.Outline) }

func candidateSummary(cs []Candidate) []string {
	var out []string
	for _, c := range cs {
		out = append(out, fmt.Sprintf("%s:%d %s>%s %s named=%v", c.Path, c.Span.Start.Line, c.Old, c.New, c.Where, c.Named))
	}
	return out
}

// A template's expression reading a renamed field, or its accessor in the property form, is a use
// matched by name: listed, never refused as a file without exact facts though its member builds,
// and taken with the edits (named) only when read off a value named for the field's type.
func TestPlanTemplateUses(t *testing.T) {
	const page = "<p th:text=\"${sq.side}\">x</p>\n<p th:text=\"${shape.side}\">y</p>\n<p th:text=\"#{side.label}\">z</p>\n"
	cases := []struct {
		address, to string
		want        []string
	}{
		{"Sq.side", "edge", []string{
			"web/sq.html:1 side>edge template named=true",
			"web/sq.html:2 side>edge template named=false",
		}},
		{"Sq.getSide", "getEdge", []string{
			"web/sq.html:1 side>edge template named=true",
			"web/sq.html:2 side>edge template named=false",
		}},
		// No property form: a method renamed out of its accessor's shape leaves the page alone.
		{"Sq.getSide", "edgeOf", nil},
	}
	for _, c := range cases {
		t.Run(c.address+">"+c.to, func(t *testing.T) {
			tr, _ := shapes(t)
			tr.template("web/sq.html", page)
			p, err := planRename(tr.graph(), tr.root, langRules, c.address, c.to, func(string) bool { return true }, callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			if got := candidateSummary(p.Candidates); !slices.Equal(got, c.want) {
				t.Errorf("candidates\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(c.want, "\n  "))
			}
		})
	}
}

// Code that reads a property by its name at run time (sq.side for getSide) is a use matched by
// name, as a template's is; one that no answer lists under a declaration is told, and refuses a
// delete.
func TestPlanUsesByNameInCode(t *testing.T) {
	const src = "package q\nq.side\n"
	tr, _ := shapes(t)
	f := tr.file("q/Loose.x", src, graph.Exact)
	mention := func(text, rel string, kind graph.DeclKind) graph.Mention {
		return graph.Mention{Kind: graph.MentionName, Text: text, Rel: rel, Span: span(src, 2, "side", 0), Scheme: "lang",
			DeclKinds: []graph.DeclKind{kind}, Unique: true, Hidden: true, Context: "dynamic x"}
	}
	f.Mentions = []graph.Mention{mention("getSide", graph.RelCall, graph.KindMethod)}
	p, err := planRename(tr.graph(), tr.root, langRules, "Sq.getSide", "getEdge", noneBuilt, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if got := candidateSummary(p.Candidates); len(got) != 1 || !strings.HasPrefix(got[0], "q/Loose.x:2 side>edge ") || len(p.Left) != 0 {
		t.Errorf("candidates %v, left %v", got, p.Left)
	}

	// Too many declarations of the name to list the use under each.
	f.Mentions = []graph.Mention{mention("grow", graph.RelCall, graph.KindMethod)}
	for i := range 5 {
		body := fmt.Sprintf("package r%d\nclass T { grow }\n", i)
		ty := fmt.Sprintf("lang . . . r%d/T#", i)
		o := tr.file(fmt.Sprintf("r%d/T.x", i), body, graph.Exact)
		o.Decls = []graph.Decl{{Symbol: ty, Kind: graph.KindType, Name: "T", Span: span(body, 2, "T", 0)},
			{Symbol: ty + "grow().", Kind: graph.KindMethod, Name: "grow", Parent: ty, Span: span(body, 2, "grow", 0)}}
	}
	g := tr.graph()
	if p, err = planRename(g, tr.root, langRules, "Sq.grow", "swell", noneBuilt, callform.MCP); err != nil {
		t.Fatal(err)
	}
	if len(p.Left) != 1 || p.Left[0].In != "q/Loose.x:2" {
		t.Errorf("left %v, want the use by name", p.Left)
	}
	if _, err := planDelete(g, tr.root, langRules, "Sq.grow", "", noneBuilt); err == nil || !strings.Contains(err.Error(), "q/Loose.x:2") {
		t.Errorf("a delete of a method a use by name may be of: %v", err)
	}
}

// A use whose name is made at run time ("get" and what a value says) may be of any member of that
// start: a rename says so, and a delete is refused, of those alone.
func TestPlanUsesByANameMadeAtRunTime(t *testing.T) {
	const src = "package q\nq.side\n"
	tr, _ := shapes(t)
	f := tr.file("q/Loose.x", src, graph.Exact)
	f.Refs = []graph.Ref{{To: "lang . . . `*`/`get*`.", Rel: graph.RelCall, Span: span(src, 2, "side", 0), Grade: graph.Ambiguous, Context: "dynamic x"}}
	g := tr.graph()
	for _, c := range []struct {
		address, to string
		left        int
	}{{"Sq.getSide", "getEdge", 1}, {"Sq.setSide", "setEdge", 0}} {
		p, err := planRename(g, tr.root, langRules, c.address, c.to, noneBuilt, callform.MCP)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Left) != c.left || c.left > 0 && (p.Left[0].In != "q/Loose.x:2" || !strings.Contains(p.Left[0].Why, "made at run time")) {
			t.Errorf("%s: left %v, want %d", c.address, p.Left, c.left)
		}
		_, err = planDelete(g, tr.root, langRules, c.address, "", noneBuilt)
		if refused := err != nil && strings.Contains(err.Error(), "q/Loose.x:2"); refused != (c.left > 0) {
			t.Errorf("a delete of %s: %v", c.address, err)
		}
	}
}

// A comment or a document writing a renamed member as a use (Owner.name, owner.name, Owner#name,
// #name in its own file) is a candidate in comments; the name alone, another type's member of the
// name and the code are not. A declaration's own doc comment opening with its name is edited.
func TestPlanInComments(t *testing.T) {
	const docSrc = "package p\n// Use Sq.area or sq#area, not Use.area; /* Shape.area */\nclass Doc {\n  int area = 1; // area alone, Sq.areas\n}\n"
	const boxSrc = "package p\nclass Box {\n  // fill fills the box: Box.fill.\n  // It calls fill again.\n  void fill() { fill(); }\n}\n"
	tr, _ := shapes(t)
	f := tr.file("p/Doc.x", docSrc, graph.Exact)
	f.Decls = []graph.Decl{{Symbol: "lang . . . p/Doc#", Kind: graph.KindType, Name: "Doc", Span: span(docSrc, 3, "Doc", 0)}}
	tr.outlined("README.md", "Call `Sq.area()`; an area is a size.\n")
	f = tr.file("p/Box.x", boxSrc, graph.Exact)
	const sBox, sFill = "lang . . . p/Box#", "lang . . . p/Box#fill()."
	f.Decls = []graph.Decl{
		{Symbol: sBox, Kind: graph.KindType, Name: "Box", Span: span(boxSrc, 2, "Box", 0)},
		{Symbol: sFill, Kind: graph.KindMethod, Name: "fill", Parent: sBox, Span: span(boxSrc, 5, "fill", 0)},
	}
	f.Refs = []graph.Ref{{From: sFill, To: sFill, Rel: graph.RelCall, Span: span(boxSrc, 5, "fill", 1)}}
	g := tr.graph()

	p, err := planRename(g, tr.root, langRules, "Sq.area", "surface", noneBuilt, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"README.md:1 area>surface comment named=false",
		"p/Doc.x:2 area>surface comment named=false",
		"p/Doc.x:2 area>surface comment named=false",
		"p/Doc.x:2 area>surface comment named=false",
	}
	if got := candidateSummary(p.Candidates); !slices.Equal(got, want) {
		t.Errorf("candidates\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	if p.docs != 0 {
		t.Errorf("doc edits %d, want none", p.docs)
	}

	p, err = planRename(g, tr.root, langRules, "Box.fill", "load", noneBuilt, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	wantEdits := []string{"p/Box.x:3:6-10 fill>load", "p/Box.x:5:17-21 fill>load", "p/Box.x:5:8-12 fill>load"}
	if got := editLines(p); !slices.Equal(got, wantEdits) || p.docs != 1 {
		t.Errorf("edits (%d doc)\n  %s\nwant\n  %s", p.docs, strings.Join(got, "\n  "), strings.Join(wantEdits, "\n  "))
	}
	want = []string{"p/Box.x:3 fill>load comment named=false"} // Box.fill in its own doc
	if got := candidateSummary(p.Candidates); !slices.Equal(got, want) {
		t.Errorf("candidates\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	if s := strings.Join(p.summaryLines(nil), "\n"); !strings.Contains(s, "1 doc comment opening with the name") || !strings.Contains(s, "Left as written: 1 mention in a comment or doc (c1: p/Box.x:3)") {
		t.Errorf("answer:\n%s", s)
	}
}

func TestProseUses(t *testing.T) {
	cases := []struct {
		name, body, word, owner string
		own, doc, called        bool
		want                    []string
	}{
		{"line comment", "x(); // see Ledger.post\n", "post", "Ledger", false, false, false, []string{"1:20"}},
		{"lower-case owner", "// does not call ledger.post\n", "post", "Ledger", false, false, false, []string{"1:25"}},
		{"doc link", " * {@link Account#getOwner} and {@link #getOwner}\n", "getOwner", "Account", true, false, false, []string{"1:19", "1:41"}},
		{"#name outside its file", "// {@link #getOwner}\n", "getOwner", "Account", false, false, false, nil},
		{"go doc link", "// See [Statement.Total].\n", "Total", "Statement", false, false, false, []string{"1:19"}},
		{"code is no comment", "ledger.post(e); s = \"// Ledger.post\"\n", "post", "Ledger", false, false, false, nil},
		{"block comment", "/*\n Ledger.post\n*/ Ledger.post()\n", "post", "Ledger", false, false, false, []string{"2:9"}},
		{"another owner", "// Journal.post\n", "post", "Ledger", false, false, false, nil},
		{"the name alone", "// post it\n", "post", "Ledger", false, false, false, nil},
		{"a type's name as a word", "// A Statement, Statements.\nStatement s;\n", "Statement", "", false, false, false, []string{"1:6"}},
		{"a document", "Ledger.post records it.\n", "post", "Ledger", false, true, false, []string{"1:8"}},
		{"a function: called or qualified by its package, never alone", "// Reserve(n) takes n; shop.Reserve too; Reserve alone; other.Reserve(1)\n", "Reserve", "shop", false, false, true, []string{"1:4", "1:29"}},
		{"a function with no package: called only", "// Reserve(n), Reserve, x.Reserve(1)\n", "Reserve", "", false, false, true, []string{"1:4"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for _, s := range proseUses([]byte(c.body), c.word, c.owner, c.own, c.doc, c.called, []string{"/**", "*", "//"}, nil) {
				got = append(got, fmt.Sprintf("%d:%d", s.Start.Line, s.Start.Col))
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

// A mention names the declaration: qualified by its type (or a function's package), which may
// follow its own package's path, or a type's name as a word; never one segment of a longer dotted,
// dashed, slashed or underscored token (a configuration key, a path, a constant), in a document or
// in a string alike. A method, a field and a type each.
func TestMentionIsNoSegment(t *testing.T) {
	const method, field, typ = "reserve", "limit", "Inventory"
	cases := []struct {
		word, owner, text string
		want              bool
	}{
		{method, typ, "Inventory.reserve", true},
		{method, typ, "Inventory.reserve()", true},
		{method, typ, "Inventory#reserve(int)", true},
		{method, typ, "Inventory::reserve", true},
		{method, typ, "calls `Inventory.reserve` first.", true},
		{method, typ, "ends with Inventory.reserve.", true},
		{method, typ, "inventory.reserve", true},
		{method, typ, "com.shop.Inventory.reserve", true},
		{method, typ, "com.shop.Inventory#reserve", true},
		{method, typ, "`inventory.reserve.max` caps a line", false},
		{method, typ, "Inventory.reserve.max", false},
		{method, typ, "app.inventory.reserve", false},
		{method, typ, "Inventory.reserve-timeout", false},
		{method, typ, "path/Inventory.reserve/x", false},
		{method, typ, "Inventory.reserved", false},
		{method, typ, "Inventory::reserve::max", false},
		{method, typ, "INVENTORY.RESERVE_MAX", false},
		{method, typ, "Inventory.reserve_max", false},
		{field, typ, "Inventory.limit", true},
		{field, typ, "Inventory#limit", true},
		{field, typ, "inventory.limit.max", false},
		{field, typ, "app-inventory.limit", false},
		{field, typ, "Inventory.limits", false},
		{typ, "", "an Inventory holds stock", true},
		{typ, "", "`Inventory`", true},
		{typ, "", "com.shop.Inventory", true},
		{typ, "", "Inventory.reserve", true},
		{typ, "", "Inventory::reserve", true},
		{typ, "", "an InventoryItem", false},
		{typ, "", "Inventory-service", false},
		{typ, "", "docs/Inventory/x.md", false},
		{typ, "", "the Inventory_MAX", false},
		{typ, "", "shop-Inventory", false},
	}
	for _, c := range cases {
		t.Run(c.word+" in "+c.text, func(t *testing.T) {
			prose := proseUses([]byte(c.text+"\n"), c.word, c.owner, false, true, false, nil, nil)
			if got := len(prose) == 1; got != c.want {
				t.Errorf("in a document: %d mentions, want %v", len(prose), c.want)
			}
			strs := textuse.InStrings([]byte(`"`+c.text+`"`), c.word, c.owner, c.owner == "", false, nil)
			got := slices.ContainsFunc(strs, func(u textuse.Use) bool { return u.Qualified || u.Bare || c.owner == "" })
			if got != c.want {
				t.Errorf("in a string: %v, want %v", strs, c.want)
			}
		})
	}
}

// A path to the file the rename itself moves (a type's, named after it) is a mention of the type:
// its whole path or a tail holding the file's base name, with or without the extension, so
// renaming the name in it writes the file's new path. A path to another file that holds the name
// is none, and so is the same path when the rename moves no file.
func TestMentionPathOfMovedFile(t *testing.T) {
	moved := []string{"src/main/java/shop/Inventory.java"}
	cases := []struct {
		text  string
		moved []string
		want  bool
	}{
		{"src/main/java/shop/Inventory.java", moved, true},
		{"see `src/main/java/shop/Inventory.java`.", moved, true},
		{"in shop/Inventory.java.", moved, true},
		{"./src/main/java/shop/Inventory.java", moved, true},
		{"src/main/java/shop/Inventory", moved, true},
		{"src/main/java/other/Inventory.java", moved, false},
		{"lib/Inventory.java", moved, false},
		{"docs/Inventory/x.md", moved, false},
		{"src/main/java/shop/Inventory.java/x", moved, false},
		{"src/main/java/shop/InventoryTest.java", moved, false},
		{"src/main/java/shop/Inventory.java", nil, false},
	}
	for _, c := range cases {
		t.Run(c.text, func(t *testing.T) {
			prose := proseUses([]byte(c.text+"\n"), "Inventory", "", false, true, false, nil, c.moved)
			if got := len(prose) == 1; got != c.want {
				t.Errorf("in a document: %v, want %v", prose, c.want)
			}
			if got := len(textuse.InStrings([]byte(`"`+c.text+`"`), "Inventory", "", true, false, c.moved)) == 1; got != c.want {
				t.Errorf("in a string: %v, want %v", got, c.want)
			}
		})
	}
}

func TestPropertyForm(t *testing.T) {
	r := langRules["lang"]
	cases := []struct {
		text, old, to string
		o, n          string
		ok            bool
	}{
		{"side", "getSide", "getEdge", "side", "edge", true},
		{"side", "setSide", "setEdge", "side", "edge", true},
		{"side", "getSide", "edge", "", "", false},
		{"Side", "getSide", "getEdge", "", "", false},
		{"get", "get", "getX", "", "", false},
	}
	for _, c := range cases {
		o, n, ok := propertyForm(r, c.text, c.old, c.to)
		if o != c.o || n != c.n || ok != c.ok {
			t.Errorf("%s %s>%s: %q %q %v", c.text, c.old, c.to, o, n, ok)
		}
	}
	if _, _, ok := propertyForm(nil, "side", "getSide", "getEdge"); ok {
		t.Error("no rules took a property form")
	}
}

// A rename lists the old name written as a use in a string literal of a file whose language jk
// parses (a case each: plain, raw, text block, template, format string) as a candidate in strings:
// not a comment, an identifier, a template's substitution or a regular expression; not inside a
// longer word; not another type's member; in a file declaring another post, only qualified. A
// file whose strings no reader reads is said unread.
func TestPlanInStrings(t *testing.T) {
	const ledgerSrc = "package p\nclass Ledger {\n  void post() {}\n}\n"
	const sLedger, sPost = "lang . . . p/Ledger#", "lang . . . p/Ledger#post()."
	cases := []struct {
		name, path, body string
		others           bool // the file declares another post
		want             []string
		unread           bool
	}{
		{"go", "shop/shop_test.go",
			"package shop\n\n// Ledger.post in a comment\nfunc TestX(t *testing.T) {\n\tt.Fatalf(\"post(%d) = %v\", 1, nil)\n\t_ = `raw\nLedger.post here`\n\t_ = \"postal\"\n\t_ = \"Journal.post(1)\"\n\t_ = \"post it\"\n\tpost := 'p'\n\t_ = post\n}\n",
			false, []string{"shop/shop_test.go:5 post>record string named=false", "shop/shop_test.go:7 post>record string named=false", "shop/shop_test.go:3 post>record comment named=false"}, false},
		{"go, a file declaring another post", "shop/journal.go",
			"package shop\n\nfunc (j Journal) post(n int) error { return fmt.Errorf(\"post(%d): full; Ledger.post(%d) is not\", n, n) }\n",
			true, []string{"shop/journal.go:3 post>record string named=false"}, false},
		{"go, a test of each post: the call's message in the test of Ledger.post only", "shop/both_test.go",
			"package shop\n\nfunc TestLedger(t *testing.T) {\n\tl.post(1)\n\tt.Fatal(\"post(1) failed\")\n}\n\nfunc TestJournal(t *testing.T) {\n\tj.post(1)\n\tt.Fatal(\"post(1) failed\")\n}\n",
			true, []string{"shop/both_test.go:5 post>record string named=false"}, false},
		{"java", "src/LedgerTest.java",
			"class LedgerTest {\n  void t() {\n    assertEquals(\"post(1)\", log);\n    String b = \"\"\"\n      Ledger.post\n      \"\"\";\n    String f = String.format(\"%s.post\", x);\n    char c = 'p'; // \"post(\" in a comment is none\n    String l = \"Ledger.postal\";\n  }\n}\n",
			false, []string{"src/LedgerTest.java:3 post>record string named=false", "src/LedgerTest.java:5 post>record string named=false"}, false},
		{"typescript", "src/ledger.test.ts",
			"const a = `calls ${ledger.post(1)} then Ledger.post(`;\nconst b = 'post(';\nconst r = /Ledger.post(/;\n// post( in a comment\nconst c = \"repost(\";\n",
			false, []string{"src/ledger.test.ts:1 post>record string named=false", "src/ledger.test.ts:2 post>record string named=false"}, false},
		{"a language jk does not parse", "src/ledger.kt", "val s = \"Ledger.post\"\n", false, nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tr := &tree{t: t, root: t.TempDir()}
			f := tr.file("p/Ledger.x", ledgerSrc, graph.Exact)
			f.Decls = []graph.Decl{
				{Symbol: sLedger, Kind: graph.KindType, Name: "Ledger", Span: span(ledgerSrc, 2, "Ledger", 0)},
				{Symbol: sPost, Kind: graph.KindMethod, Name: "post", Parent: sLedger, Span: span(ledgerSrc, 3, "post", 0)},
			}
			f = tr.file(c.path, c.body, graph.Exact)
			const sJPost = "lang . . . shop/Journal#post()."
			switch {
			case c.others && strings.Contains(c.body, "TestJournal"):
				// Two tests, each calling one post: the extents and references say which.
				const sTL, sTJ = "lang . . . shop/TestLedger().", "lang . . . shop/TestJournal()."
				f.Decls = []graph.Decl{
					{Symbol: sTL, Kind: graph.KindFunction, Name: "TestLedger", Span: span(c.body, 3, "TestLedger", 0), Extent: graph.Span{Start: graph.Pos{Line: 3, Col: 1}, End: graph.Pos{Line: 6, Col: 2}}},
					{Symbol: sTJ, Kind: graph.KindFunction, Name: "TestJournal", Span: span(c.body, 8, "TestJournal", 0), Extent: graph.Span{Start: graph.Pos{Line: 8, Col: 1}, End: graph.Pos{Line: 11, Col: 2}}},
				}
				f.Refs = []graph.Ref{
					{From: sTL, To: sPost, Rel: graph.RelCall, Span: span(c.body, 4, "post", 0)},
					{From: sTJ, To: sJPost, Rel: graph.RelCall, Span: span(c.body, 9, "post", 0)},
				}
				j := tr.file("shop/journal.x", "package shop\nfunc (j Journal) post() {}\n", graph.Exact)
				j.Decls = []graph.Decl{{Symbol: sJPost, Kind: graph.KindMethod, Name: "post", Span: graph.SpanOn(2, 18, 22)}}
			case c.others:
				f.Decls = []graph.Decl{{Symbol: sJPost, Kind: graph.KindMethod, Name: "post", Span: span(c.body, 3, "post", 0)}}
			}
			p, err := planRename(tr.graph(), tr.root, langRules, "Ledger.post", "record", noneBuilt, callform.MCP)
			if err != nil {
				t.Fatal(err)
			}
			if got := candidateSummary(p.Candidates); !slices.Equal(got, c.want) {
				t.Errorf("candidates\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(c.want, "\n  "))
			}
			if got := len(p.unread) > 0; got != c.unread {
				t.Errorf("unread %v, want %v", p.unread, c.unread)
			}
			if !p.strs || !p.prose {
				t.Errorf("searched strings %v, comments %v", p.strs, p.prose)
			}
		})
	}
}

// The answer lists strings apart, after the uses and before the comments, numbered in that order;
// a type's name alone after its spellings as a use; also=strings takes them, never a grade.
func TestStringCandidatesListedApart(t *testing.T) {
	cs := []Candidate{
		{Path: "b.x", Span: graph.SpanOn(1, 1, 2), Where: inComment},
		{Path: "a.x", Span: graph.SpanOn(9, 1, 2), Where: inString, Bare: true},
		{Path: "z.x", Span: graph.SpanOn(1, 1, 2), Where: inString},
		{Path: "c.x", Span: graph.SpanOn(1, 1, 2), Grade: graph.Inferred},
	}
	numberCandidates(cs)
	got := strings.Join(candidateLinesMore(cs, true, false, callform.MCP), "\n")
	want := "Matched by name only, not edited (1):\n  c1 inferred c.x:1  \nIn strings, not edited (the first 2; more not listed):\n  c2 string z.x:1  \n  c3 string a.x:9  \n" +
		`Left as written: 1 mention in a comment or doc (c4: b.x:1); also="comments" renames it.`
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	// Prose is one line of information, however many mentions: their ids, the first places.
	prose := make([]Candidate, 5)
	for i := range prose {
		prose[i] = Candidate{ID: fmt.Sprintf("c%d", i+3), Path: fmt.Sprintf("docs/%c.md", 'a'+i), Span: graph.SpanOn(i+1, 1, 2), Where: inComment}
	}
	for _, c := range []struct {
		cs   []Candidate
		more bool
		want string
	}{
		{prose[:2], false, `Left as written: 2 mentions in comments or docs (c3-c4: docs/a.md:1, docs/b.md:2); also="comments" renames them.`},
		{prose, false, `Left as written: 5 mentions in comments or docs (c3-c7: docs/a.md:1, docs/b.md:2, docs/c.md:3, …); also="comments" renames them.`},
		{prose, true, `Left as written: 5+ mentions in comments or docs (c3-c7: docs/a.md:1, docs/b.md:2, docs/c.md:3, …); also="comments" renames them.`},
		{[]Candidate{prose[0], prose[3]}, false, `Left as written: 2 mentions in comments or docs (c3,c6: docs/a.md:1, docs/d.md:4); also="comments" renames them.`},
	} {
		if got := proseLine(c.cs, c.more, callform.MCP); got != c.want {
			t.Errorf("got  %s\nwant %s", got, c.want)
		}
	}
	if got := proseLine(prose[:1], false, callform.CLI); !strings.HasSuffix(got, "; --also comments renames it.") {
		t.Errorf("CLI: %s", got)
	}
	for also, ids := range map[string]string{"strings": "c2,c3", "inferred": "c1", "comments": "c4", "all": "c1,c2,c3,c4"} {
		chosen, err := chooseAlso(cs, also)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range chosen {
			got = append(got, c.ID)
		}
		if strings.Join(got, ",") != ids {
			t.Errorf("also=%s took %v, want %s", also, got, ids)
		}
	}
	form := callform.MCP
	for _, c := range []struct {
		left []Candidate
		want string
	}{
		{cs[1:3], `Not done: the strings listed above still spell the old name; apply them with also="strings" (or ids).`},
		{[]Candidate{cs[1], cs[3]}, `Not done: the strings listed above still spell the old name; apply them with also="strings" (or ids).`},
		{[]Candidate{cs[3]}, ""}, // prose alone is information, not work left
		{cs, `Not done: the uses listed above as c… were matched by name only and not edited`},
	} {
		if got := notDone(c.left, form, ""); !strings.HasPrefix(got, c.want) || c.want == "" && got != "" {
			t.Errorf("got  %s\nwant %s", got, c.want)
		}
	}
}

// A candidate kept for a later also reads as the files do after the rename: on a line the rename
// edited its columns move and its line is the new one; in a moved file its path is the new one.
func TestSettledCandidates(t *testing.T) {
	tr := &tree{t: t, root: t.TempDir()}
	tr.file("p/T.x", "check(x.welcome(1), \"Greeter.greet(1)\")\n", graph.Exact)
	tr.file("p/New.x", "// Old.greet\n", graph.Exact)
	cs := []Candidate{
		{Path: "p/T.x", Span: graph.SpanOn(1, 30, 35), Line: "check(x.greet(1), \"Greeter.greet(1)\")"},
		{Path: "p/Old.x", Span: graph.SpanOn(1, 8, 13), Line: "// Old.greet"},
	}
	edits := map[string][]Edit{"p/T.x": {{Path: "p/T.x", Span: graph.SpanOn(1, 9, 14), Old: "greet", New: "welcome"}}}
	got := settled(tr.root, cs, edits, []Move{{From: "p/Old.x", To: "p/New.x"}})
	want := []Candidate{
		{Path: "p/T.x", Span: graph.SpanOn(1, 32, 37), Line: "check(x.welcome(1), \"Greeter.greet(1)\")"},
		{Path: "p/New.x", Span: graph.SpanOn(1, 8, 13), Line: "// Old.greet"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if cs[0].Span.Start.Col != 30 {
		t.Error("settled changed its argument")
	}
}

// A rename asked again lists what is left to apply, and its prose in one line apart, as the
// first answer did.
func TestAgainKeepsProseApart(t *testing.T) {
	str := Candidate{ID: "c1", Path: "a.x", Span: graph.SpanOn(2, 1, 2), Where: inString, Line: `say("Box.fill")`}
	doc := Candidate{ID: "c2", Path: "README.md", Span: graph.SpanOn(12, 1, 2), Where: inComment, Line: "Box.fill fills it"}
	for _, c := range []struct {
		cands []Candidate
		want  []string
		not   []string
	}{
		{[]Candidate{str, doc}, []string{"Left to apply with also:\n  c1 string a.x:2", `Left as written: 1 mention in a comment or doc (c2: README.md:12); also="comments" renames it.`}, []string{"c2 comment"}},
		{[]Candidate{doc}, []string{"It left nothing to apply.\nLeft as written: 1 mention"}, []string{"Left to apply"}},
		{nil, []string{"It left nothing to apply."}, []string{"Left as written"}},
	} {
		p := &pending{Address: "Box.fill", To: "load", Candidates: c.cands, Said: []string{"Renamed Box.fill to load: 2 edits.", "Left as written: stale"}}
		got := p.again(callform.MCP)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%d candidates: lacks %q:\n%s", len(c.cands), w, got)
			}
		}
		for _, w := range append(c.not, "stale") {
			if strings.Contains(got, w) {
				t.Errorf("%d candidates: holds %q:\n%s", len(c.cands), w, got)
			}
		}
	}
}
