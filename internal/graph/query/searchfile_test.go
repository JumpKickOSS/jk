package query

import (
	"bytes"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// mappedSearchGraph is searchFrags' graph written as a snapshot and mapped back, as a service
// holds a base.
func mappedSearchGraph(t *testing.T, frags []*graph.Fragment) *graph.Graph {
	t.Helper()
	p := filepath.Join(t.TempDir(), "snapshot.bin")
	if err := graph.WriteSnapshotFile(p, build(t, frags...)); err != nil {
		t.Fatal(err)
	}
	g, err := graph.MapSnapshotFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// The index read back from beside a snapshot is the index built from the graph; a torn, flipped
// or other snapshot's file is refused, and a graph with no snapshot of its own keeps none.
func TestSearchFile(t *testing.T) {
	g := mappedSearchGraph(t, searchFrags())
	var buf bytes.Buffer
	if err := WriteSearch(&buf, g); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()

	again := mappedSearchGraph(t, searchFrags())
	if err := ReadSearch(bytes.NewReader(data), int64(len(data)), again); err != nil {
		t.Fatal(err)
	}
	read, built := SearchOf(again), SearchOf(g)
	if read.searchIndex == built.searchIndex {
		t.Fatal("the graphs share a memo")
	}
	for _, terms := range [][]string{{"weekend", "rate"}, {"handles", "exception"}, {"weekend", "test"}, {"holiday"}} {
		a, ab := read.scoreAll(terms)
		b, bb := built.scoreAll(terms)
		if !slices.Equal(a, b) || !maps.Equal(ab, bb) || len(a) == 0 {
			t.Errorf("%q: read %v, built %v", terms, a, b)
		}
	}
	if read.hub != built.hub || read.n != built.n {
		t.Errorf("hub %d/%d, entries %d/%d", read.hub, built.hub, read.n, built.n)
	}

	for name, bad := range map[string][]byte{
		"torn":    data[:len(data)-8],
		"flipped": func() []byte { b := slices.Clone(data); b[len(b)/2] ^= 1; return b }(),
		"empty":   nil,
	} {
		if err := ReadSearch(bytes.NewReader(bad), int64(len(bad)), mappedSearchGraph(t, searchFrags())); err == nil {
			t.Errorf("%s: read", name)
		}
	}
	other := searchFrags()
	other[0].Decls[0].Doc = "Another snapshot."
	if err := ReadSearch(bytes.NewReader(data), int64(len(data)), mappedSearchGraph(t, other)); err == nil {
		t.Error("another snapshot's index was read")
	}
	if err := WriteSearch(&buf, build(t, searchFrags()...)); !errors.Is(err, ErrNoSearchFile) {
		t.Errorf("a graph built in memory: %v", err)
	}
}
