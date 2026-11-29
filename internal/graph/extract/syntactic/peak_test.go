package syntactic

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
)

// TestParsePeak parses every file of one suffix under JK_PARSE_DIR with GOMAXPROCS workers and
// reports the wall and the heap's peak (BENCH.md, "The graph's memory"):
//
//	JK_PARSE_DIR=<dir> [JK_PARSE_SUFFIX=.go] [JK_PARSE_DRAIN=<bytes>] go test ./internal/graph/extract/syntactic -run TestParsePeak -v
func TestParsePeak(t *testing.T) {
	root := os.Getenv("JK_PARSE_DIR")
	if root == "" {
		t.Skip("set JK_PARSE_DIR")
	}
	suffix := os.Getenv("JK_PARSE_SUFFIX")
	if suffix == "" {
		suffix = ".go"
	}
	if v := os.Getenv("JK_PARSE_DRAIN"); v != "" {
		n, _ := strconv.ParseInt(v, 10, 64)
		drainEvery = n
	}
	if v := os.Getenv("JK_PARSE_BYTES"); v != "" {
		ParseBytes, _ = strconv.Atoi(v)
	}
	var files []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, suffix) {
			files = append(files, p)
		}
		return nil
	})
	r := &graph.Registry{}
	if err := Register(r, Options{}); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	peak := make(chan uint64, 1)
	go func() {
		s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
		var m uint64
		tk := time.NewTicker(10 * time.Millisecond)
		defer tk.Stop()
		for {
			metrics.Read(s)
			m = max(m, s[0].Value.Uint64())
			select {
			case <-stop:
				peak <- m
				return
			case <-tk.C:
			}
		}
	}()
	start := time.Now()
	ch := make(chan string)
	var wg sync.WaitGroup
	var total int64
	var mu sync.Mutex
	for range runtime.GOMAXPROCS(0) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for p := range ch {
				src, _ := os.ReadFile(p)
				rel, _ := filepath.Rel(root, p)
				for _, x := range r.For(filepath.ToSlash(rel)) {
					x.Extract(filepath.ToSlash(rel), src)
				}
				mu.Lock()
				total += int64(len(src))
				mu.Unlock()
			}
		}()
	}
	for _, p := range files {
		ch <- p
	}
	close(ch)
	wg.Wait()
	wall := time.Since(start)
	close(stop)
	pk := <-peak
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	live := ms.HeapAlloc
	ReleaseMemory()
	runtime.GC()
	runtime.ReadMemStats(&ms)
	t.Logf("%d files, %d KiB, %v, peak heap %d MiB, live after %d MiB, after ReleaseMemory %d MiB", len(files), total>>10, wall.Round(time.Millisecond), pk>>20, live>>20, ms.HeapAlloc>>20)
}
