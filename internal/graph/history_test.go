package graph

import (
	"slices"
	"testing"
)

// A file's order and gaps reach the graph, through the binary form and a frozen linker alike.
func TestFileOrderAndGaps(t *testing.T) {
	f := &Fragment{Unit: "db/V2__x.sql", Tier: Syntactic, Extractor: "t", Version: "1",
		Files: []File{{Path: "db/V2__x.sql", Kind: "sql", Order: "db\x0002", Gaps: []Gap{{Line: 3, Text: "DO $$ BEGIN …", Why: "a DO block"}}}}}
	b, err := f.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	var back Fragment
	if err := back.UnmarshalBinary(b); err != nil {
		t.Fatal(err)
	}
	j, _ := back.MarshalJSON()
	var viaJSON Fragment
	if err := viaJSON.UnmarshalJSON(j); err != nil {
		t.Fatal(err)
	}
	l := NewLinker("k")
	if err := l.Put(&viaJSON); err != nil {
		t.Fatal(err)
	}
	g := l.Compact()
	if s, p, ok := g.FileOrder("db/V2__x.sql"); !ok || s != "db" || p != "02" {
		t.Errorf("order: %q %q %v", s, p, ok)
	}
	if got := g.FileGaps("db/V2__x.sql"); !slices.Equal(got, f.Files[0].Gaps) {
		t.Errorf("gaps: %+v", got)
	}
	if n, _ := g.Node(FileID("db/V2__x.sql")); !n.Partial {
		t.Error("a file with gaps is not read whole")
	}
}

// History: the last word in each series decides; a holder's drop ends its columns; a file in no
// series always stands.
func TestAnchorHistory(t *testing.T) {
	frag := func(p, order string, anchors ...AnchorFact) *Fragment {
		return &Fragment{Unit: p, Tier: Syntactic, Extractor: "t", Version: "1", Files: []File{{Path: p, Order: order}}, Anchors: anchors}
	}
	def := func(kind, name string, line int) AnchorFact {
		return AnchorFact{Kind: kind, Name: name, Rel: RelDefines, Grade: Declared, Span: LineSpan(line)}
	}
	drop := func(kind, name string, line int) AnchorFact {
		return AnchorFact{Kind: kind, Name: name, Rel: RelDrops, Grade: Declared, Span: LineSpan(line)}
	}
	l := NewLinker("k")
	for _, f := range []*Fragment{
		frag("m/1.sql", "m\x001", def(AnchorTable, "t", 1), def(AnchorColumn, "t.a", 2), def(AnchorColumn, "t.b", 3)),
		frag("m/2.sql", "m\x002", drop(AnchorColumn, "t.a", 1), def(AnchorColumn, "t.c", 1)),
		frag("m/3.sql", "m\x003", drop(AnchorTable, "t", 1), def(AnchorTable, "t", 2), def(AnchorColumn, "t.c", 2)),
		frag("other/schema.sql", "", def(AnchorColumn, "u.x", 1)),
		frag("other/drop.sql", "", drop(AnchorColumn, "u.x", 1)),
	} {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	g := l.Compact()
	for id, want := range map[string]bool{"column:t.a": false, "column:t.b": false, "column:t.c": true, "table:t": true, "column:u.x": true} {
		if got := g.AnchorHistory(id).Current(); got != want {
			t.Errorf("%s current %v, want %v", id, got, want)
		}
	}
	h := g.AnchorHistory("column:t.a")
	if len(h.Ends) != 1 || h.Ends[0].File != "m/2.sql" {
		t.Fatalf("ends of t.a: %+v", h.Ends)
	}
	if s := g.Successor("column:t.a", h.Ends[0]); s != "column:t.c" {
		t.Errorf("successor of t.a: %q", s)
	}
	if hb := g.AnchorHistory("column:t.b"); len(hb.Ends) != 1 || hb.Ends[0].To != "table:t" {
		t.Errorf("t.b ended by its table: %+v", hb.Ends)
	}
	if got := g.Held("table:t"); !slices.Equal(got, []string{"column:t.a", "column:t.b", "column:t.c"}) {
		t.Errorf("held: %v", got)
	}
}
