package graph

import (
	"hash/crc32"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A mapped snapshot is unmapped once no graph over it is reachable: what a caller took from it
// must not point into the mapping.
func TestMappedSnapshotStringsOutliveTheGraph(t *testing.T) {
	l := NewLinker("k")
	for _, f := range []*Fragment{
		{Unit: "a.x", Tier: Syntactic, Extractor: "x", Version: "1", Files: []File{{Path: "a.x", Digest: "sha256:1", Kind: "code"}},
			Decls: []Decl{{Symbol: "lang . . . p/Alpha#", Kind: KindType, Name: "Alpha", Span: SpanOn(1, 1, 6), Doc: strings.Repeat("d", 64)}},
			Refs:  []Ref{{From: "lang . . . p/Alpha#", To: "lang . . . p/Beta#", Rel: RelCall, Span: SpanOn(2, 1, 5), Context: "ctx"}}},
	} {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(t.TempDir(), "snap.bin")
	if err := WriteSnapshotFile(p, l.Graph()); err != nil {
		t.Fatal(err)
	}
	var nodes []Node
	var edges []Edge
	var stale []StaleUnit
	func() {
		g, err := MapSnapshotFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS != "windows" && g.mapped == nil {
			t.Fatal("not mapped")
		}
		g.Nodes(func(n Node) bool { nodes = append(nodes, n); return true })
		g.Edges(func(e Edge) bool { edges = append(edges, e); return true })
		stale = g.Stale()
		for id := range g.WithUnread([]UnreadFile{{Path: "u"}}).Reach("lang . . . p/Alpha#", Out, 2) {
			nodes = append(nodes, Node{ID: id})
		}
	}()
	for range 3 {
		runtime.GC() // runs the cleanup that unmaps the file
	}
	var b strings.Builder
	for _, n := range nodes {
		b.WriteString(n.ID + n.Name + string(n.Kind) + n.Doc + n.File + n.Parent)
	}
	for _, e := range edges {
		b.WriteString(e.From + e.To + e.Rel + e.File + e.Context)
	}
	_ = stale
	if !strings.Contains(b.String(), "lang . . . p/Beta#") || !strings.Contains(b.String(), strings.Repeat("d", 64)) {
		t.Fatalf("lost strings: %q", b.String())
	}
}

// A paced checksum (a mapped file's load, read dropBytes at a time with its pages let go between)
// is the plain one, at every size around the step. The pacer only ever drops a file's mapping:
// on the heap, letting pages go would zero them.
func TestPacedChecksum(t *testing.T) {
	b := make([]byte, 2*dropBytes+3)
	for i := range b {
		b[i] = byte(i * 7)
	}
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	data, release, err := mapFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if release != nil {
		defer release()
	}
	for _, n := range []int{0, 1, dropBytes - 1, dropBytes, dropBytes + 1, len(b)} {
		p := &pacer{data: data}
		if release == nil {
			p = nil // read into memory (no mapping): nothing to let go
		}
		if got, want := p.checksum(data[:n]), crc32.Checksum(b[:n], castagnoli); got != want {
			t.Errorf("%d bytes: paced %08x, plain %08x", n, got, want)
		}
	}
}
