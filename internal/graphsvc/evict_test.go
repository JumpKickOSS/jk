package graphsvc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// EvictLRU takes the least recently activated graphs first, only as many as the need asks, never
// one activated within the grace, and a question afterwards indexes a taken one again.
func TestEvictLRUTakesTheLeastRecentlyActivatedFirst(t *testing.T) {
	for _, c := range []struct {
		name  string
		need  int64
		grace time.Duration
		taken []bool // per root: oldest, middle, newest
	}{
		{"nothing needed", 0, time.Hour, []bool{false, false, false}},
		{"one byte: the oldest", 1, time.Hour, []bool{true, false, false}},
		{"everything, but not within the grace", 1 << 40, time.Hour, []bool{true, true, false}},
		{"everything, no grace", 1 << 40, 0, []bool{true, true, true}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			state := t.TempDir()
			now := time.Now()
			clock := func() time.Time { return now }
			srcs := rootSources{}
			var roots []string
			for _, name := range []string{"oldest", "middle", "newest"} {
				root := filepath.Join(t.TempDir(), name)
				writeFile(t, root, "m/src/A.java", srcA)
				report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
				writeReport(t, report, map[string]string{"src/A.java": srcA})
				srcs[root] = &reportSource{root: root, report: report, listed: true}
				roots = append(roots, root)
			}
			s := New(Config{StateDir: state, Now: clock, SweepEvery: -1}, srcs)
			t.Cleanup(func() { s.Close() })
			for i, root := range roots {
				if _, err := s.Graph(ctx, root); err != nil {
					t.Fatal(err)
				}
				waitWritten(t, s, root)
				at := now.Add(-time.Duration(3-i) * 24 * time.Hour)
				if i == 2 {
					at = now.Add(-time.Minute)
				}
				if err := os.Chtimes(filepath.Join(s.stateDirOf(root), activeFile), at, at); err != nil {
					t.Fatal(err)
				}
			}
			n, freed := s.EvictLRU(ctx, c.need, c.grace)
			want := 0
			for i, root := range roots {
				_, err := os.Stat(s.stateDirOf(root))
				if taken := err != nil; taken != c.taken[i] {
					t.Errorf("%s: taken %v, want %v", filepath.Base(root), taken, c.taken[i])
				}
				if c.taken[i] {
					want++
				}
			}
			if n != want || (want > 0) != (freed > 0) {
				t.Errorf("EvictLRU = %d, %d bytes; want %d graphs", n, freed, want)
			}
			if c.taken[0] {
				if _, err := s.Graph(ctx, roots[0]); err != nil {
					t.Fatalf("a question after the limit took the graph: %v", err)
				}
			}
		})
	}
}
