package graph

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func fixtureGraph(t *testing.T) *Graph {
	t.Helper()
	anchors := &Fragment{Unit: "shop/app.yml", Tier: Syntactic, Extractor: "cfg", Version: "1", Files: file("shop/app.yml"),
		Anchors: []AnchorFact{{Kind: AnchorEnv, Name: "TOKEN", Rel: RelDefines, Grade: Declared, Span: SpanOn(1, 1, 6)}}}
	cart := cartFragment()
	cart.Anchors = []AnchorFact{{From: symCheckout, Kind: AnchorEnv, Name: "TOKEN", Rel: RelUses, Grade: Declared, Span: SpanOn(13, 3, 8)}}
	return link(t, shopFragment(), baseFragment(), cart, cartExact(), anchors)
}

func ids[T any](items []T, id func(T) string) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, id(it))
	}
	slices.Sort(out)
	return out
}

func nodeID(n Node) string { return n.ID }
func fromOf(e Edge) string { return e.From }
func toOf(e Edge) string   { return e.To }

func TestGraphQueries(t *testing.T) {
	g := fixtureGraph(t)
	tests := []struct {
		name string
		got  []string
		want []string
	}{
		{"find total", ids(first(g.Find("TOTAL", 0)), nodeID), []string{symTotal1, symTotal2}},
		{"prefix ca", ids(first(g.Prefix("ca", 0)), nodeID), []string{"file:shop/Cart.x", symCart}},
		{"prefix ch", ids(first(g.Prefix("ch", 0)), nodeID), []string{symCheckout}},
		{"callers of run", ids(g.Callers(symRun), fromOf), []string{symCheckout}},
		{"callees of checkout", ids(g.Callees(symCheckout), toOf), []string{symRun, symTotal1, symTotal2}},
		{"implementations of Base", ids(g.Implementations(symBase), fromOf), []string{symShop}},
		{"supertypes of Shop", ids(g.Supertypes(symShop), toOf), []string{symBase}},
		{"members of Shop", ids(g.Members(symShop), nodeID), []string{symTotal1, symTotal2}},
		{"decls of Shop.x", ids(g.FileDecls("shop/Shop.x"), nodeID), []string{symShop, symTotal1, symTotal2}},
		{"anchors of Cart.x", ids(g.FileAnchors("shop/Cart.x"), toOf), []string{"env:TOKEN"}},
		{"anchors of app.yml", ids(g.FileAnchors("shop/app.yml"), toOf), []string{"env:TOKEN"}},
		{"occurrences of TOKEN", ids(g.Occurrences("env:TOKEN"), fromOf), []string{"file:shop/app.yml", symCheckout}},
		{"neighbors of Base", ids(g.Neighbors(symBase, Both), func(e Edge) string { return e.From + ">" + e.To }),
			[]string{"file:shop/Base.x>" + symBase, symBase + ">" + symRun, symShop + ">" + symBase}},
		{"neighbors out, contains", ids(g.Neighbors(symShop, Out, RelContains), toOf), []string{symTotal1, symTotal2}},
		{"unknown node", ids(g.Callers("lang . . . Nope#"), fromOf), []string{}},
	}
	for _, tt := range tests {
		if !slices.Equal(tt.got, tt.want) {
			t.Errorf("%s = %v, want %v", tt.name, tt.got, tt.want)
		}
	}
	if _, n := g.Find("total", 1); n != 2 {
		t.Errorf("Find counts every match: %d", n)
	}
	if got, n := g.Prefix("", 3); len(got) != 3 || n < 10 {
		t.Errorf("Prefix limit: %d of %d", len(got), n)
	}
	n, ok := g.Node(symTotal1)
	if !ok || n.Parent != symShop || n.File != "shop/Shop.x" || n.Span != SpanOn(3, 7, 12) || n.Label() != "Shop.total(+1)" {
		t.Errorf("Node: %+v", n)
	}
	if f, _ := g.Node(FileID("shop/Cart.x")); f.Label() != "shop/Cart.x" || f.Name != "Cart.x" || f.Kind != "code" {
		t.Errorf("file node: %+v", f)
	}
	edges := g.FileEdges("shop/Cart.x")
	if !slices.IsSortedFunc(edges, func(a, b Edge) int { return cmpSpan(a.Span, b.Span) }) {
		t.Error("FileEdges not by span")
	}
	tally := TallyOf(g.Callers(symTotal1))
	if !tally.Complete() {
		t.Errorf("callers of total(+1) are all bound: %v", tally)
	}
	if TallyOf(g.Occurrences(symTotal2)).Complete() {
		t.Error("occurrences of total(+2) include an ambiguous name match and are not complete")
	}
}

func first[A, B any](a A, _ B) A { return a }

func TestGraphPaths(t *testing.T) {
	g := fixtureGraph(t)
	p, ok := g.ShortestPath(symCart, symRun, PathOptions{})
	if !ok || len(p) != 2 || p[0].To != symCheckout || p[1].To != symRun {
		t.Errorf("Cart -> run: %v %v", ok, edgeLines(p))
	}
	if _, ok := g.ShortestPath(symRun, symCart, PathOptions{}); ok {
		t.Error("a directed path against the edges")
	}
	p, ok = g.ShortestPath(symRun, symCart, PathOptions{Undirected: true})
	if !ok || len(p) != 2 {
		t.Errorf("undirected: %v %v", ok, edgeLines(p))
	}
	if _, ok := g.ShortestPath(symCart, symRun, PathOptions{MaxHops: 1}); ok {
		t.Error("MaxHops ignored")
	}
	if _, ok := g.ShortestPath(symCart, symRun, PathOptions{SkipContains: true}); ok {
		t.Error("SkipContains ignored")
	}
	if p, ok := g.ShortestPath(symCart, symCart, PathOptions{}); !ok || len(p) != 0 {
		t.Error("a node reaches itself in zero hops")
	}
	reach := g.Reach(symRun, In, 3, RelCall, RelContains)
	if reach[symCheckout] != 1 || reach[symCart] != 2 || reach["file:shop/Cart.x"] != 3 {
		t.Errorf("Reach = %v", reach)
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	g := fixtureGraph(t)
	var buf bytes.Buffer
	if err := WriteSnapshot(&buf, g); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	back, err := ReadSnapshot(slices.Clone(data))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(allEdges(back), allEdges(g)) || !slices.Equal(allNodes(back), allNodes(g)) {
		t.Error("snapshot changed the graph")
	}
	if back.Key() != "test" {
		t.Errorf("Key() = %q", back.Key())
	}
	if c := back.Callers(symRun); len(c) != 1 || c[0].File != "shop/Cart.x" {
		t.Errorf("queries on a loaded snapshot: %v", c)
	}
	var again bytes.Buffer
	if err := WriteSnapshot(&again, back); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again.Bytes(), data) {
		t.Error("a snapshot of a loaded snapshot differs")
	}
	// The same fragments linked in another order write the same bytes.
	g2 := link(t, fixtureFragmentsReversed(t)...)
	var other bytes.Buffer
	if err := WriteSnapshot(&other, g2); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(other.Bytes(), data) {
		t.Error("snapshot bytes depend on fragment order")
	}
	// An unaligned buffer is copied, not rejected.
	odd := make([]byte, len(data)+1)
	copy(odd[1:], data)
	if _, err := ReadSnapshot(odd[1:]); err != nil {
		t.Errorf("unaligned: %v", err)
	}
	p := filepath.Join(t.TempDir(), "graph.bin")
	if err := WriteSnapshotFile(p, g); err != nil {
		t.Fatal(err)
	}
	if f, err := ReadSnapshotFile(p); err != nil || !slices.Equal(allEdges(f), allEdges(g)) {
		t.Errorf("file round trip: %v", err)
	}
}

// A peeked snapshot answers names as the verified one does, and a file that is no snapshot is
// still refused by its layout.
func TestPeekSnapshotFile(t *testing.T) {
	g := fixtureGraph(t)
	p := filepath.Join(t.TempDir(), "graph.bin")
	if err := WriteSnapshotFile(p, g); err != nil {
		t.Fatal(err)
	}
	peek, err := PeekSnapshotFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(allNodes(peek), allNodes(g)) || !slices.Equal(allEdges(peek), allEdges(g)) {
		t.Error("a peeked snapshot differs from the graph")
	}
	for _, name := range []string{"Cart", "nothing"} {
		want, _ := g.Find(name, 0)
		got, _ := peek.Find(name, 0)
		if name == "Cart" && len(want) == 0 || !slices.Equal(got, want) {
			t.Errorf("Find(%s): %v, want %v", name, got, want)
		}
	}
	bad := filepath.Join(t.TempDir(), "bad.bin")
	if err := os.WriteFile(bad, []byte("XXXXnot a snapshot"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PeekSnapshotFile(bad); !errors.Is(err, ErrSnapshot) {
		t.Errorf("a file of another kind: %v", err)
	}
}

func fixtureFragmentsReversed(t *testing.T) []*Fragment {
	anchors := &Fragment{Unit: "shop/app.yml", Tier: Syntactic, Extractor: "cfg", Version: "1", Files: file("shop/app.yml"),
		Anchors: []AnchorFact{{Kind: AnchorEnv, Name: "TOKEN", Rel: RelDefines, Grade: Declared, Span: SpanOn(1, 1, 6)}}}
	cart := cartFragment()
	cart.Anchors = []AnchorFact{{From: symCheckout, Kind: AnchorEnv, Name: "TOKEN", Rel: RelUses, Grade: Declared, Span: SpanOn(13, 3, 8)}}
	return []*Fragment{anchors, cartExact(), cart, baseFragment(), shopFragment()}
}

func TestSnapshotRejectsDamage(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteSnapshot(&buf, fixtureGraph(t)); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	cases := map[string][]byte{
		"empty":     nil,
		"magic":     append([]byte("XXXX"), data[4:]...),
		"truncated": data[:len(data)-9],
		"flipped":   flip(data, len(data)/2),
		"trailing":  append(slices.Clone(data), 0),
	}
	for name, b := range cases {
		if _, err := ReadSnapshot(b); err == nil || !errors.Is(err, ErrSnapshot) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func flip(b []byte, i int) []byte {
	c := slices.Clone(b)
	c[i] ^= 0x40
	return c
}

func TestEmptyGraph(t *testing.T) {
	g := NewLinker("").Graph()
	if n, e := g.Size(); n != 0 || e != 0 {
		t.Fatalf("size %d %d", n, e)
	}
	var buf bytes.Buffer
	if err := WriteSnapshot(&buf, g); err != nil {
		t.Fatal(err)
	}
	back, err := ReadSnapshot(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := back.Node("x"); ok || len(back.FileEdges("a")) != 0 {
		t.Error("empty graph answers")
	}
	if got, n := back.Prefix("", 5); len(got) != 0 || n != 0 {
		t.Error("empty prefix")
	}
}

// Graphs are immutable: concurrent queries are safe (run with -race).
func TestGraphConcurrentReads(t *testing.T) {
	g := fixtureGraph(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				g.Callers(symRun)
				g.FileEdges("shop/Cart.x")
				g.Prefix("s", 10)
				g.ShortestPath(symCart, symRun, PathOptions{})
			}
		}()
	}
	wg.Wait()
}

func TestRegistry(t *testing.T) {
	mk := func(name string) Extractor {
		return ExtractorFunc{ExtractorName: name, ExtractorVersion: "1", ExtractorTier: Syntactic,
			Func: func(p string, src []byte) (*Fragment, error) { return nil, nil }}
	}
	var r Registry
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(r.Register(mk("yaml"), Rule{Glob: "*.yml", Fold: true}, Rule{Glob: "*.yaml", Fold: true}))
	must(r.Register(mk("workflow"), Rule{Glob: ".github/workflows/*.yml"}))
	must(r.Register(mk("docker"), Rule{Glob: "Dockerfile"}, Rule{Match: func(p string) bool { return strings.HasSuffix(p, ".dockerfile") }}))
	if err := r.Register(mk("yaml"), Rule{Glob: "*.x"}); err == nil {
		t.Error("duplicate name accepted")
	}
	if err := r.Register(mk("bad"), Rule{Glob: "[x"}); err == nil {
		t.Error("bad glob accepted")
	}
	if err := r.Register(mk("none")); err == nil {
		t.Error("no rules accepted")
	}
	names := func(p string) string {
		var out []string
		for _, x := range r.For(p) {
			out = append(out, x.Name())
		}
		return strings.Join(out, ",")
	}
	for p, want := range map[string]string{
		"a/b/app.yml":              "yaml",
		"APP.YML":                  "yaml",
		".github/workflows/ci.yml": "yaml,workflow",
		"deploy/Dockerfile":        "docker",
		"app.dockerfile":           "docker",
		"main.go":                  "",
	} {
		if got := names(p); got != want {
			t.Errorf("For(%q) = %q, want %q", p, got, want)
		}
	}
	fp := r.Fingerprint()
	if fp == "" || fp != r.Fingerprint() {
		t.Error("Fingerprint unstable")
	}
	x := mk("k")
	if CacheKey(x, "a", "sha256:1") == CacheKey(x, "b", "sha256:1") || CacheKey(x, "a", "sha256:1") != CacheKey(x, "a", "sha256:1") {
		t.Error("CacheKey")
	}
}
