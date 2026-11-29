package graphsvc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"runtime/pprof"
	"strconv"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graph/query"
)

// TestMemoryPhases measures the service's memory phase by phase on a directory (BENCH.md, "The
// graph's memory"):
//
//	JK_GRAPHSVC_DIR=<copy> [JK_GRAPHSVC_EXACT=1] [JK_GOCACHE=<dir>] [JK_GRAPHSVC_EDIT=<rel path>]
//	[JK_GRAPHSVC_QUERY=<name>] [JK_GRAPHSVC_PEAKS=<dir>] go test ./internal/graphsvc -run TestMemoryPhases -v
//
// Phases: the first question (index), the exact pass, settled with the graph usable, an edit's
// refresh with the linker in memory, the idle linker drop, and an edit after it. With
// JK_GRAPHSVC_PEAKS a heap profile is written at each new high of the heap, per phase.
func TestMemoryPhases(t *testing.T) {
	dir := os.Getenv("JK_GRAPHSVC_DIR")
	if dir == "" || testing.Short() {
		t.Skip("set JK_GRAPHSVC_DIR to a copy of a tree to measure")
	}
	exact := os.Getenv("JK_GRAPHSVC_EXACT") == "1"
	edit := os.Getenv("JK_GRAPHSVC_EDIT")
	q := envOr("JK_GRAPHSVC_QUERY", "Store.PutBytes")
	src := &dirSource{root: dir, exact: exact, t: t}
	if c := os.Getenv("JK_GOCACHE"); c != "" {
		src.env = append(src.env, "GOCACHE="+c)
	}
	if edit != "" {
		fn := filepath.Join(dir, filepath.FromSlash(edit))
		orig, err := os.ReadFile(fn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.WriteFile(fn, orig, 0o644) })
	}
	if v := os.Getenv("JK_GRAPHSVC_WINDOW"); v != "" {
		readWindowPerProc, _ = strconv.Atoi(v)
	}
	if v := os.Getenv("JK_GRAPHSVC_PARSES"); v != "" {
		syntactic.MaxParses, _ = strconv.Atoi(v)
	}
	if v := os.Getenv("JK_GRAPHSVC_PARSEBYTES"); v != "" {
		syntactic.ParseBytes, _ = strconv.Atoi(v)
	}
	peaks := os.Getenv("JK_GRAPHSVC_PEAKS")
	ctx := context.Background()
	limit := int64(0)
	if v := os.Getenv("JK_GRAPHSVC_INDEXLIMIT"); v != "" {
		limit, _ = strconv.ParseInt(v, 10, 64)
	}
	s := New(Config{StateDir: t.TempDir(), IdleUnload: -1, LinkerIdle: time.Hour, SweepEvery: -1, BackgroundFiles: -1, IndexMemoryLimit: limit}, src)
	defer s.Close()

	phase := func(name string, f func() string) {
		stop := make(chan struct{})
		rss := peakRSS(stop)
		anon := peakAnon(stop)
		heap := heapPeak(stop, peaks, name)
		start := time.Now()
		what := f()
		wall := time.Since(start)
		close(stop)
		t.Logf("%-34s %9v  peak RSS %4d MiB (anon %4d), peak heap %4d MiB  %s", name, wall.Round(time.Millisecond), <-rss, <-anon, <-heap>>20, what)
	}
	answer := func() string {
		v, err := s.Answer(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		u := query.Usages(v.Graph, q)
		n, e := v.Graph.Size()
		return fmt.Sprintf("tier %s, %d nodes %d edges, usages %s: %d sites %v", v.Tier, n, e, q, len(u.Sites), u.Tally)
	}
	settle := func() string {
		time.Sleep(freeDelay + 500*time.Millisecond)
		return memFigures()
	}
	t.Logf("GOMAXPROCS %d, exact %v; start: %s", runtime.GOMAXPROCS(0), exact, memFigures())
	phase("first question (index)", answer)
	if exact {
		phase("exact pass (Settled)", func() string {
			if _, err := s.Settled(ctx, dir); err != nil {
				t.Fatal(err)
			}
			return answer()
		})
	}
	waitIdle(t, s, dir)
	if out := os.Getenv("JK_GRAPHSVC_SNAPOUT"); out != "" {
		// The graph as linked, for comparing two builds of the linker byte for byte.
		v, err := s.Graph(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := graph.WriteSnapshotFile(out, v.Graph); err != nil {
			t.Fatal(err)
		}
	}
	phase("settled, linker held", settle)
	if p := os.Getenv("JK_GRAPHSVC_HEAPPROF"); p != "" {
		writeHeap(t, p)
	}
	phase("answer, nothing changed", answer)
	if edit != "" {
		phase("edit, linker held", func() string {
			appendLine(t, filepath.Join(dir, filepath.FromSlash(edit)), "\n// graphsvc memory bench edit 1\n")
			r := answer()
			if exact {
				s.Settled(ctx, dir)
			}
			return r
		})
		waitIdle(t, s, dir)
		phase("settled after the edit", settle)
	}
	s.dropIdleLinkers(time.Now().Add(time.Hour), time.Minute)
	phase("settled, linker dropped", settle)
	if p := os.Getenv("JK_GRAPHSVC_HEAPPROF_DROPPED"); p != "" {
		writeHeap(t, p)
	}
	if edit != "" {
		// The stale-anchor refresh after a build on a tree nobody asked about lately.
		st := wsOf(s, dir)
		st.mu.Lock()
		st.used = time.Time{}
		st.mu.Unlock()
		phase("background refresh, linker dropped", func() string {
			appendLine(t, filepath.Join(dir, filepath.FromSlash(edit)), "\n// graphsvc memory bench edit 2\n")
			v, ran, err := s.Background(ctx, dir)
			if err != nil || !ran {
				t.Fatalf("background: ran %v, err %v", ran, err)
			}
			n, e := v.Graph.Size()
			return fmt.Sprintf("tier %s, %d nodes %d edges", v.Tier, n, e)
		})
		for range 1000 { // on disk, without asking (a question would keep the linker)
			st.mu.Lock()
			ok := st.onDisk() && st.linker == nil
			st.mu.Unlock()
			if ok {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		phase("settled after it", func() string {
			r := settle()
			st.mu.Lock()
			defer st.mu.Unlock()
			return fmt.Sprintf("%s; linker kept %v", r, st.linker != nil)
		})
	}
}

// peakAnon is peakRSS of anonymous memory only (the heap, stacks, the runtime's own), without
// the mapped files' pages (snapshots, a frozen linker) the kernel may take back at any time.
func peakAnon(stop <-chan struct{}) <-chan int {
	out := make(chan int, 1)
	go func() {
		peak := 0
		t := time.NewTicker(20 * time.Millisecond)
		defer t.Stop()
		for {
			peak = max(peak, statusMiB("RssAnon:"))
			select {
			case <-stop:
				out <- peak
				return
			case <-t.C:
			}
		}
	}()
	return out
}

// heapPeak samples the heap's object bytes every 20 ms until stop is closed and returns the
// highest; with dir set it writes a heap profile at each high 15 % over the last one written.
func heapPeak(stop <-chan struct{}, dir, name string) <-chan uint64 {
	out := make(chan uint64, 1)
	go func() {
		sample := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
		var peak, last uint64
		last = 32 << 20
		n := 0
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for {
			metrics.Read(sample)
			v := sample[0].Value.Uint64()
			peak = max(peak, v)
			if dir != "" && v > last+last*15/100 {
				last = v
				n++
				if f, err := os.Create(filepath.Join(dir, fmt.Sprintf("%s-%02d-%dMiB.pb.gz", slug(name), n, v>>20))); err == nil {
					pprof.Lookup("heap").WriteTo(f, 0)
					f.Close()
				}
			}
			select {
			case <-stop:
				out <- peak
				return
			case <-tick.C:
			}
		}
	}()
	return out
}

func slug(s string) string {
	b := []byte(s)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			b[i] = '-'
		}
	}
	return string(b)
}

func writeHeap(t *testing.T, p string) {
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	runtime.GC()
	if err := pprof.WriteHeapProfile(f); err != nil {
		t.Fatal(err)
	}
	debug.FreeOSMemory()
}
