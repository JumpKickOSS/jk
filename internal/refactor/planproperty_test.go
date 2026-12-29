package refactor

import (
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
)

// A property is renamed with the ones it implements and those that implement it, from either side,
// the two accessors of one among them, and a method one of them holds a function for.
func TestPlanPropertyFamily(t *testing.T) {
	const (
		shape, label, area = "lang . . . p/Shape#", "lang . . . p/Shape#label.", "lang . . . p/Shape#area()."
		sq, sqLabel        = "lang . . . p/Sq#", "lang . . . p/Sq#label."
		c, cArea           = "lang . . . p/C#", "lang . . . p/C#area."
		sqWide             = "lang . . . p/Sq#wide."
		src                = "interface Shape { label; area() }\nclass Sq : Shape { get label; set label; wide }\nclass C : Shape { area = fn }\nuse(s.label, q.label, s.area())\n"
	)
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("p/all.x", src, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: shape, Kind: graph.KindInterface, Name: "Shape", Span: span(src, 1, "Shape", 0)},
		{Symbol: label, Kind: graph.KindProperty, Name: "label", Parent: shape, Span: span(src, 1, "label", 0)},
		{Symbol: area, Kind: graph.KindMethod, Name: "area", Parent: shape, Span: span(src, 1, "area", 0)},
		{Symbol: sq, Kind: graph.KindType, Name: "Sq", Span: span(src, 2, "Sq", 0)},
		{Symbol: sqLabel, Kind: graph.KindProperty, Subkind: "getter", Name: "label", Parent: sq, Span: span(src, 2, "label", 0)},
		{Symbol: sqLabel, Kind: graph.KindProperty, Subkind: "setter", Name: "label", Parent: sq, Span: span(src, 2, "label", 1)},
		{Symbol: sqWide, Kind: graph.KindProperty, Name: "wide", Parent: sq, Span: span(src, 2, "wide", 0)},
		{Symbol: c, Kind: graph.KindType, Name: "C", Span: span(src, 3, "C", 0)},
		{Symbol: cArea, Kind: graph.KindProperty, Name: "area", Parent: c, Span: span(src, 3, "area", 0)},
	}
	f.Refs = []graph.Ref{
		{From: sq, To: shape, Rel: graph.RelImplements, Span: span(src, 2, "Shape", 0)},
		{From: c, To: shape, Rel: graph.RelImplements, Span: span(src, 3, "Shape", 0)},
		{From: sqLabel, To: label, Rel: graph.RelOverrides, Span: span(src, 2, "label", 0)},
		{From: cArea, To: area, Rel: graph.RelOverrides, Span: span(src, 3, "area", 0)},
		{To: label, Rel: graph.RelRead, Span: span(src, 4, "label", 0)},
		{To: sqLabel, Rel: graph.RelRead, Span: span(src, 4, "label", 1)},
		{To: area, Rel: graph.RelCall, Span: span(src, 4, "area", 0)},
	}
	g := tr.graph()
	for _, tc := range []struct {
		address, to string
		edits       int
	}{
		{"Shape.label", "title", 5}, {"Sq.label", "title", 5}, {"Shape.area", "size", 3}, {"C.area", "size", 3},
	} {
		p, err := planRename(g, tr.root, langRules, nil, tc.address, tc.to, noneBuilt, callform.MCP)
		if err != nil {
			t.Fatalf("%s: %v", tc.address, err)
		}
		if got := editLines(p); len(got) != tc.edits || slices.ContainsFunc(got, func(l string) bool { return !strings.HasSuffix(l, ">"+tc.to) }) {
			t.Errorf("%s: edits %q, want %d", tc.address, got, tc.edits)
		}
	}
	// The new name is one a type that implements it has already.
	if _, err := planRename(g, tr.root, langRules, nil, "Shape.label", "wide", noneBuilt, callform.MCP); err == nil || !strings.Contains(err.Error(), "already declares wide") {
		t.Errorf("a taken name: %v", err)
	}
}
