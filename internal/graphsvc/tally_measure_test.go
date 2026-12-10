//go:build linux

package graphsvc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"testing"
	"time"
)

// TestTallyAgainstTheProcess measures the tally of a loaded graph against what unloading it gives
// back to the process (BENCH.md, "The tally against the process"): for a graph loaded from disk
// with no linker, and with its linker after an edit, it collects and returns freed memory to the
// system, reads the process's resident set and live heap, unloads the graph, does the same again,
// and logs the tally beside the differences.
//
//	JK_GRAPHSVC_TALLY=<a copy of a tree> [JK_GRAPHSVC_EXACT=1] go test ./internal/graphsvc -run TestTallyAgainstTheProcess -v
//
// The tree is edited (a line appended to JK_GRAPHSVC_EDIT, default internal/graph/linker.go): point
// it at a copy.
func TestTallyAgainstTheProcess(t *testing.T) {
	dir := os.Getenv("JK_GRAPHSVC_TALLY")
	if dir == "" {
		t.Skip("set JK_GRAPHSVC_TALLY to a copy of a tree to measure")
	}
	ctx := context.Background()
	state := t.TempDir()
	src := &dirSource{root: dir, exact: os.Getenv("JK_GRAPHSVC_EXACT") == "1"}
	cfg := Config{StateDir: state, IdleUnload: -1, SweepEvery: -1, QuietDrop: -1, LinkerIdle: -1}
	s1 := New(cfg, src)
	if _, err := s1.Settled(ctx, dir); err != nil {
		t.Fatal(err)
	}
	waitState(t, wsOf(s1, dir), "persisted", func() bool { return wsOf(s1, dir).inFlight.Load() == 0 })
	s1.Close()

	s := New(cfg, src)
	defer s.Close()
	edit := filepath.Join(dir, filepath.FromSlash(envOr("JK_GRAPHSVC_EDIT", "internal/graph/linker.go")))
	for round := range 3 {
		for _, linker := range []bool{false, true} {
			if linker {
				appendLine(t, edit, fmt.Sprintf("\nfunc tallyEdit%d() {}\n", round))
			}
			if _, err := s.Settled(ctx, dir); err != nil {
				t.Fatal(err)
			}
			st := wsOf(s, dir)
			waitState(t, st, "persisted", func() bool { return st.inFlight.Load() == 0 })
			time.Sleep(freeDelay + 200*time.Millisecond) // the service's own collection after a write
			st.mu.Lock()
			if !linker && st.linker != nil {
				st.dropLinker() // as after Config.LinkerIdle
			}
			if linker && st.linker == nil {
				st.mu.Unlock()
				t.Fatalf("round %d: no linker after an edit", round)
			}
			st.mu.Unlock()
			rss0, live0 := settledFigures()
			st.mu.Lock()
			tally := st.measure()
			files := len(st.files)
			_, edges := st.graph.Size()
			st.unload("test")
			st.mu.Unlock()
			rss1, live1 := settledFigures()
			freed := rss0 - rss1
			t.Logf("%d files, %d edges; round %d, linker %-5v: tally %4d MiB (heap %d, mapped %d); unloading gave back %4d MiB of resident set (%+.0f%%), %d MiB of live heap",
				files, edges, round, linker, tally.Bytes()>>20, tally.Heap>>20, tally.Mapped>>20, freed>>20, 100*float64(tally.Bytes()-freed)/float64(max(freed, 1)), (live0-live1)>>20)
		}
	}
}

// settledFigures collects, returns freed memory to the system and reads the resident set and the
// live heap.
func settledFigures() (rss, live int64) {
	runtime.GC()
	debug.FreeOSMemory()
	b, _ := os.ReadFile("/proc/self/statm")
	var size, res int64
	fmt.Sscan(string(b), &size, &res)
	sm := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	metrics.Read(sm)
	return res * int64(os.Getpagesize()), int64(sm[0].Value.Uint64())
}
