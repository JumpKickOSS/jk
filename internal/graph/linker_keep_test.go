package graph

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// A linker with a loader keeps none of a decoded binary fragment's strings: each is a view of
// one string of all the fragment's strings, so one kept (an entry's digest, kind, order, the
// unit) kept the whole table, docs and all, for the linker's life.
func TestLinkerKeepsNoFragmentTable(t *testing.T) {
	const n, docSize = 64, 256 << 10
	frag := func(i int) *Fragment {
		p := fmt.Sprintf("p/F%d.x", i)
		return &Fragment{Unit: p, Tier: Syntactic, Extractor: "scan", Version: "1", Files: file(p),
			Decls: []Decl{{Symbol: fmt.Sprintf("lang . . . p/F%d#", i), Kind: KindType, Name: fmt.Sprintf("F%d", i),
				Span: SpanOn(1, 7, 9), Doc: strings.Repeat("d", docSize)}}}
	}
	l := NewLinker("k")
	if err := l.SpillTo(t.TempDir()); err != nil { // the docs go to the file, not the heap
		t.Fatal(err)
	}
	l.SetLoader(func(unit string, _ Tier) (*Fragment, error) {
		var i int
		_, err := fmt.Sscanf(unit, "p/F%d.x", &i)
		return frag(i), err
	})
	heap := func() uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	before := heap()
	for i := range n {
		b, err := frag(i).MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		var f Fragment
		if err := f.UnmarshalBinary(b); err != nil {
			t.Fatal(err)
		}
		if err := l.Put(&f); err != nil {
			t.Fatal(err)
		}
	}
	if grown := int64(heap()) - int64(before); grown > n*docSize/4 {
		t.Errorf("the heap grew %d KiB over %d fragments of %d KiB of docs each: the linker keeps their tables", grown>>10, n, docSize>>10)
	}
	if l.Files() != n {
		t.Fatalf("%d files linked", l.Files())
	}
}
