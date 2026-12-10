package outline

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// BenchmarkOutline reads the corpus of docs/spikes/outline.md (one directory per format, each
// file named <n>-<name>, read as <name>) with the format's scanner: throughput (MB/s), bytes
// allocated per byte read, the most one file's reading allocated, and the files with a gap.
//
//	JK_OUTLINE_CORPUS=/var/tmp/<corpus> go test -run '^$' -bench Outline ./internal/graph/extract/outline
func BenchmarkOutline(b *testing.B) {
	dir := os.Getenv("JK_OUTLINE_CORPUS")
	if dir == "" {
		b.Skip("JK_OUTLINE_CORPUS names no corpus")
	}
	dirs, err := os.ReadDir(dir)
	if err != nil {
		b.Fatal(err)
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		type file struct {
			path string
			src  []byte
		}
		var files []file
		var total int64
		es, _ := os.ReadDir(filepath.Join(dir, d.Name()))
		for _, e := range es {
			src, err := os.ReadFile(filepath.Join(dir, d.Name(), e.Name()))
			if err != nil {
				b.Fatal(err)
			}
			_, name, _ := strings.Cut(e.Name(), "-")
			files = append(files, file{name, src})
			total += int64(len(src))
		}
		b.Run(d.Name(), func(b *testing.B) {
			var r = registry(b)
			b.SetBytes(total)
			b.ReportAllocs()
			gaps, maxAlloc := 0, uint64(0)
			var ms runtime.MemStats
			for i := 0; b.Loop(); i++ {
				for _, f := range files {
					xs := r.For(f.path)
					if len(xs) == 0 {
						continue
					}
					if i == 0 {
						runtime.ReadMemStats(&ms)
						before := ms.TotalAlloc
						fr, _ := xs[0].Extract(f.path, f.src)
						runtime.ReadMemStats(&ms)
						maxAlloc = max(maxAlloc, ms.TotalAlloc-before)
						if len(fr.Files[0].Gaps) > 0 {
							gaps++
						}
						continue
					}
					_, _ = xs[0].Extract(f.path, f.src)
				}
			}
			b.ReportMetric(float64(maxAlloc)/(1<<20), "maxMB/file")
			b.ReportMetric(float64(gaps), "gapfiles")
			b.ReportMetric(float64(len(files)), "files")
		})
	}
}
