package query

import (
	"bytes"
	"os"
	"runtime"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
)

// TestSearchIndexCost times the search index over a real snapshot: JK_SEARCH_SNAPSHOT=<file>.
func TestSearchIndexCost(t *testing.T) {
	p := os.Getenv("JK_SEARCH_SNAPSHOT")
	if p == "" {
		t.Skip("JK_SEARCH_SNAPSHOT not set")
	}
	for round := 0; round < 3; round++ {
		g, err := graph.MapSnapshotFile(p)
		if err != nil {
			t.Fatal(err)
		}
		runtime.GC()
		var m0, m1 runtime.MemStats
		runtime.ReadMemStats(&m0)
		start := time.Now()
		n := 0
		g.Nodes(func(graph.Node) bool { n++; return true })
		walk := time.Since(start)
		start = time.Now()
		s := SearchOf(g)
		build := time.Since(start)
		runtime.GC()
		runtime.ReadMemStats(&m1)
		terms := Terms("how does the scheduler give slots to jobs", nil)
		start = time.Now()
		s.Seeds(terms)
		score := time.Since(start)
		var sz [5]int
		for _, e := range s.entries {
			sz[0] += int(e.id.n)
			sz[1] += int(e.name.n)
			sz[2] += int(e.words.n)
			sz[3] += int(e.doc.n)
			sz[4] += int(e.attrs.n)
		}
		t.Logf("arena %d entries %d files %d df %d", len(s.arena), len(s.entries), len(s.files), len(s.df))
		t.Logf("nodes %d walk %v build %v score %v entries %d heap +%.1f MiB objs +%d", n, walk, build, score,
			len(s.entries), float64(m1.HeapAlloc-m0.HeapAlloc)/(1<<20), m1.HeapObjects-m0.HeapObjects)
		var buf bytes.Buffer
		start = time.Now()
		if err := WriteSearch(&buf, g); err != nil {
			t.Fatal(err)
		}
		wrote := time.Since(start)
		g2, _ := graph.MapSnapshotFile(p)
		start = time.Now()
		if err := ReadSearch(bytes.NewReader(buf.Bytes()), int64(len(buf.Bytes())), g2); err != nil {
			t.Fatal(err)
		}
		SearchOf(g2)
		t.Logf("file %.1f MiB write %v read %v", float64(buf.Len())/(1<<20), wrote, time.Since(start))
		runtime.KeepAlive(s)
	}
}
