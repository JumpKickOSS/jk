package graph

import (
	"path/filepath"
	"runtime"
	"testing"
)

// A footprint counts what a graph and its linker hold, each array once however often it is
// reached, a mapped graph's arrays as mapped pages and not as heap.
func TestFootprint(t *testing.T) {
	heapGraph := func(t *testing.T) (*Graph, *Linker) {
		l := NewLinker("test")
		for _, f := range []*Fragment{shopFragment(), baseFragment(), cartFragment(), cartExact()} {
			if err := l.Put(f); err != nil {
				t.Fatal(err)
			}
		}
		return l.Graph(), l
	}
	cases := []struct {
		name string
		add  func(t *testing.T, f *Footprint)
		heap bool // some heap counted
	}{
		{"nothing", func(*testing.T, *Footprint) {}, false},
		{"a heap graph", func(t *testing.T, f *Footprint) { g, _ := heapGraph(t); f.AddGraph(g) }, true},
		{"a linker", func(t *testing.T, f *Footprint) { _, l := heapGraph(t); f.AddLinker(l) }, true},
		{"nil graph and linker", func(t *testing.T, f *Footprint) { f.AddGraph(nil); f.AddLinker(nil) }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var f Footprint
			c.add(t, &f)
			if (f.Heap > 0) != c.heap {
				t.Errorf("heap %d, want some: %v", f.Heap, c.heap)
			}
			f.Done()
		})
	}
	t.Run("counted once", func(t *testing.T) {
		g, l := heapGraph(t)
		var once, twice, both Footprint
		once.AddGraph(g)
		twice.AddGraph(g)
		twice.AddGraph(g)
		if once.Heap != twice.Heap {
			t.Errorf("the same graph twice: %d, once %d", twice.Heap, once.Heap)
		}
		both.AddLinker(l)
		lin := both.Heap
		both.AddGraph(g)
		if both.Heap < lin || both.Heap > lin+once.Heap {
			t.Errorf("linker %d then its graph: %d, want between %d and %d", lin, both.Heap, lin, lin+once.Heap)
		}
	})
	t.Run("a mapped snapshot is pages, not heap", func(t *testing.T) {
		g, _ := heapGraph(t)
		p := filepath.Join(t.TempDir(), "g.snap")
		if err := WriteSnapshotFile(p, g); err != nil {
			t.Fatal(err)
		}
		snap, err := MapSnapshotFile(p)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < len(snap.blob); i += 512 { // fault its pages in
			faultSink += snap.blob[i]
		}
		var h, m Footprint
		h.AddGraph(g)
		m.AddGraph(snap)
		if m.Heap >= h.Heap {
			t.Errorf("mapped graph's heap %d, the heap graph's %d: its arrays counted as heap", m.Heap, h.Heap)
		}
		if runtime.GOOS == "linux" && m.Mapped <= 0 {
			t.Errorf("no mapped pages counted for a read snapshot (%d)", m.Mapped)
		}
	})
}

// faultSink keeps the reads that fault a mapping's pages in from being compiled away.
var faultSink byte
