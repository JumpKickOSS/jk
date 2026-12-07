package graph

import (
	"slices"
	"testing"
)

// Degree, EdgesIn and Changes answer as the edges and nodes they count or filter do, on a plain
// graph and on an overlaid one (a file edited, one removed).
func TestAccessors(t *testing.T) {
	const (
		a, b, c = "lang . . . p/A#", "lang . . . p/B#", "lang . . . p/C#"
		run     = "lang . . . p/A#run()."
	)
	file := func(p string, decls []Decl, refs ...Ref) *Fragment {
		return &Fragment{Unit: p, Tier: Exact, Extractor: "x", Version: "1", Files: []File{{Path: p, Digest: "sha256:" + p, Kind: "code"}},
			Decls: decls, Refs: refs}
	}
	fa := file("p/A.x", []Decl{{Symbol: a, Kind: KindType, Name: "A", Span: SpanOn(2, 1, 2)}, {Symbol: run, Kind: KindMethod, Name: "run", Parent: a, Span: SpanOn(3, 1, 4)}},
		Ref{From: a, To: b, Rel: RelReference, Context: "annotation", Span: SpanOn(1, 1, 2)}, Ref{From: run, To: c, Rel: RelCall, Span: SpanOn(4, 1, 2)})
	fb := file("p/B.x", []Decl{{Symbol: b, Kind: KindType, Name: "B", Span: SpanOn(1, 1, 2)}}, Ref{From: b, To: c, Rel: RelReference, Span: SpanOn(2, 1, 2)})
	fc := file("p/C.x", []Decl{{Symbol: c, Kind: KindType, Name: "C", Span: SpanOn(1, 1, 2)}})
	l := NewLinker("k")
	for _, f := range []*Fragment{fa, fb, fc} {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	check := func(g *Graph, wantFiles []string) {
		t.Helper()
		g.Nodes(func(n Node) bool {
			if got, want := g.Degree(n.ID), len(g.Outgoing(n.ID))+len(g.Incoming(n.ID)); got != want {
				t.Errorf("Degree(%s) = %d, want %d", n.ID, got, want)
			}
			return true
		})
		var in, all []Edge
		g.EdgesIn("annotation", func(e Edge) bool { in = append(in, e); return true })
		g.Edges(func(e Edge) bool {
			if e.Context == "annotation" {
				all = append(all, e)
			}
			return true
		})
		if !slices.Equal(in, all) {
			t.Errorf("EdgesIn = %v, want %v", in, all)
		}
		var files []string
		g.Changes(func(p string) { files = append(files, p) }, func(string) {})
		if !slices.Equal(files, wantFiles) {
			t.Errorf("Changes files %q, want %q", files, wantFiles)
		}
	}
	check(l.Graph(), nil)
	fa.Refs = fa.Refs[1:] // the annotation goes
	fa.Refs = append(fa.Refs, Ref{From: run, To: b, Rel: RelCall, Span: SpanOn(5, 1, 2)})
	if err := l.Put(fa); err != nil {
		t.Fatal(err)
	}
	l.Remove(fc.Unit, fc.Tier)
	over := l.Graph()
	if ok, _ := over.Overlaid(); !ok {
		t.Fatal("expected an overlaid graph")
	}
	check(over, []string{"p/A.x", "p/C.x"})
	var versions []string
	over.Changes(func(string) {}, func(id string) { versions = append(versions, id) })
	if !slices.Contains(versions, c) {
		t.Errorf("versions %q lack the removed file's type", versions)
	}
}
