package graph

import (
	"fmt"
	"math/rand/v2"
	"sync/atomic"
	"testing"
)

// The merge of a base built on disk lets its segments' pages go as it reads them, through every
// pass: its pacer counts at least one item for each node of the base, and, set to drop every
// paceEvery items whatever the resident set says, it drops that often. The count does not depend
// on the machine, so it runs under -short, where the resident-set measurement below does not.
func TestUnionPacesItsReads(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 8))
	const files, refs, every = 300, 40, 256
	sym := func(i int) string { return fmt.Sprintf("lang . . . p%d/T%d#", i%17, i) }
	l := NewLinker("k")
	l.BuildOnDisk(t.TempDir())
	l.tune.diskBatch = 2000
	l.tune.paceEvery = every
	for f := range files {
		path := fmt.Sprintf("src/p%d/F%d.x", f%17, f)
		fr := &Fragment{Unit: path, Tier: Syntactic, Extractor: "t", Version: "1",
			Files: []File{{Path: path, Digest: "sha256:0", Kind: "code"}},
			Decls: []Decl{{Symbol: sym(f), Kind: KindType, Name: fmt.Sprint("T", f), Span: SpanOn(1, 1, 2)}}}
		for i := range refs {
			fr.Refs = append(fr.Refs, Ref{From: sym(f), To: sym(r.IntN(files)), Rel: RelInherits, Span: SpanOn(2+i, 1, 2)})
		}
		if err := l.Put(fr); err != nil {
			t.Fatal(err)
		}
	}
	g := l.Graph()
	if err := l.DiskErr(); err != nil || g.SnapshotFile() == "" {
		t.Fatalf("not built on disk: %v", err)
	}
	if l.diskBuilds != 1 {
		t.Fatalf("%d bases built on disk, want 1", l.diskBuilds)
	}
	t.Logf("%d nodes, %d edges: the merge counted %d items and dropped %d times", len(g.nodes), len(g.edges), l.unionRead, l.unionDrops)
	if l.unionRead < len(g.nodes) {
		t.Fatalf("the merge's pacer counted %d items for %d nodes: a pass reads unpaced", l.unionRead, len(g.nodes))
	}
	if want := l.unionRead/every - 1; l.unionDrops < want || l.unionDrops == 0 {
		t.Fatalf("the merge let its pages go %d times over %d items, want at least %d", l.unionDrops, l.unionRead, max(want, 1))
	}
}

// A base built on disk holds its segments' pages within the budget while they are merged. The
// passes that wrote each node's edges read every segment's edge records scattered (a node's
// edges come from every file), writing four bytes an edge, and let pages go only every 8 MiB
// written: the merge of these segments held 18 MiB of them at once against a 4 MiB budget. Now
// every pass reads in order and is paced by what is resident.
func TestUnionHoldsSegmentsWithinBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: measures the resident set over a 400,000-edge build")
	}
	if !residentReadable() {
		t.Skip("the file-backed resident set is read on Linux only")
	}
	// The trimmer reads the budget under the registry's lock, and one of an earlier test may
	// still be running: set and restore it under that lock.
	setBudget := func(b int64) (was int64) {
		maps.mu.Lock()
		defer maps.mu.Unlock()
		was, MappedBudget = MappedBudget, b
		return was
	}
	defer setBudget(setBudget(4 << 20))
	const slack = 8 << 20

	// 2,000 files of 200 references each to types declared anywhere: every type's incoming
	// edges are in every segment.
	r := rand.New(rand.NewPCG(5, 8))
	const files, refs = 2000, 200
	sym := func(i int) string { return fmt.Sprintf("lang . . . p%d/T%d#", i%37, i) }
	l := NewLinker("k")
	l.BuildOnDisk(t.TempDir())
	for f := range files {
		path := fmt.Sprintf("src/p%d/F%d.x", f%37, f)
		fr := &Fragment{Unit: path, Tier: Syntactic, Extractor: "t", Version: "1",
			Files: []File{{Path: path, Digest: "sha256:0", Kind: "code"}},
			Decls: []Decl{{Symbol: sym(f), Kind: KindType, Name: fmt.Sprint("T", f), Span: SpanOn(1, 1, 2)}}}
		for i := range refs {
			fr.Refs = append(fr.Refs, Ref{From: sym(f), To: sym(r.IntN(files)), Rel: RelInherits, Span: SpanOn(2+i, 1, 2)})
		}
		if err := l.Put(fr); err != nil {
			t.Fatal(err)
		}
	}

	TrimResident()
	base, _ := fileResident()
	var peak atomic.Int64
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-done:
				return
			default:
			}
			if v, ok := fileResident(); ok && v > peak.Load() {
				peak.Store(v)
			}
		}
	}()
	g := l.Graph()
	close(done)
	<-stopped
	if err := l.DiskErr(); err != nil || g.SnapshotFile() == "" {
		t.Fatalf("not built on disk: %v", err)
	}
	if l.diskBuilds != 1 {
		t.Fatalf("%d bases built on disk, want 1", l.diskBuilds)
	}
	over := peak.Load() - base
	t.Logf("%d edges; mapped pages at most %.1f MiB over the base while it was built (budget %d MiB)", len(g.edges), float64(over)/(1<<20), MappedBudget>>20)
	if over > MappedBudget+slack {
		t.Fatalf("the merge held %.1f MiB of mapped pages, over the budget %d MiB + %d", float64(over)/(1<<20), MappedBudget>>20, slack>>20)
	}
}
