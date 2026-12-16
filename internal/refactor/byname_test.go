package refactor

import (
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/templates"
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
	if s := strings.Join(p.summaryLines(nil), "\n"); !strings.Contains(s, "1 doc comment opening with the name") || !strings.Contains(s, "In comments, not edited (1):\n  c1 comment p/Box.x:3") {
		t.Errorf("answer:\n%s", s)
	}
}

func TestProseUses(t *testing.T) {
	cases := []struct {
		name, body, word, owner string
		own, doc                bool
		want                    []string
	}{
		{"line comment", "x(); // see Ledger.post\n", "post", "Ledger", false, false, []string{"1:20"}},
		{"lower-case owner", "// does not call ledger.post\n", "post", "Ledger", false, false, []string{"1:25"}},
		{"doc link", " * {@link Account#getOwner} and {@link #getOwner}\n", "getOwner", "Account", true, false, []string{"1:19", "1:41"}},
		{"#name outside its file", "// {@link #getOwner}\n", "getOwner", "Account", false, false, nil},
		{"go doc link", "// See [Statement.Total].\n", "Total", "Statement", false, false, []string{"1:19"}},
		{"code is no comment", "ledger.post(e); s = \"// Ledger.post\"\n", "post", "Ledger", false, false, nil},
		{"block comment", "/*\n Ledger.post\n*/ Ledger.post()\n", "post", "Ledger", false, false, []string{"2:9"}},
		{"another owner", "// Journal.post\n", "post", "Ledger", false, false, nil},
		{"the name alone", "// post it\n", "post", "Ledger", false, false, nil},
		{"a type's name as a word", "// A Statement, Statements.\nStatement s;\n", "Statement", "", false, false, []string{"1:6"}},
		{"a document", "Ledger.post records it.\n", "post", "Ledger", false, true, []string{"1:8"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for _, s := range proseUses([]byte(c.body), c.word, c.owner, c.own, c.doc, []string{"/**", "*", "//"}) {
				got = append(got, fmt.Sprintf("%d:%d", s.Start.Line, s.Start.Col))
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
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
