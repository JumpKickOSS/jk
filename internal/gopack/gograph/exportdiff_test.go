package gograph

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"runtime/pprof"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestExportMatchesSource extracts every Go file of a tree twice, the platform and tag passes'
// dependencies from export data and (SourceDeps) from source, and requires the facts byte for
// byte equal; it logs each arm's wall and heap peak (BENCH.md, "The graph's memory"):
//
//	JK_GOGRAPH_DIFF=<tree> [JK_GOCACHE=<dir>] go test ./internal/gopack/gograph -run TestExportMatchesSource -v
func TestExportMatchesSource(t *testing.T) {
	root := os.Getenv("JK_GOGRAPH_DIFF")
	if root == "" {
		t.Skip("set JK_GOGRAPH_DIFF to a tree")
	}
	goBin := needGo(t)
	env := slices.Clone(offlineEnv)
	if c := os.Getenv("JK_GOCACHE"); c != "" {
		env = append(env, "GOCACHE="+c)
	}
	var files []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".go") {
			rel, _ := filepath.Rel(root, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	arms := map[bool]map[string][]byte{}
	for _, source := range []bool{true, false, true, false} {
		runtime.GC()
		m := &Member{GoBin: goBin, Env: env, Root: root, Dir: root, ExportDeps: !source}
		stop := make(chan struct{})
		peak := make(chan uint64, 1)
		go func() {
			s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
			var top, last uint64
			last = 64 << 20
			dir := os.Getenv("JK_GOGRAPH_PEAKS")
			tk := time.NewTicker(10 * time.Millisecond)
			defer tk.Stop()
			for {
				metrics.Read(s)
				v := s[0].Value.Uint64()
				top = max(top, v)
				if dir != "" && !source && v > last+last/10 {
					last = v
					if f, err := os.Create(filepath.Join(dir, fmt.Sprintf("export-%dMiB.pb.gz", v>>20))); err == nil {
						pprof.Lookup("heap").WriteTo(f, 0)
						f.Close()
					}
				}
				select {
				case <-stop:
					peak <- top
					return
				case <-tk.C:
				}
			}
		}()
		start := time.Now()
		res, err := m.Extract(context.Background(), files)
		wall := time.Since(start)
		close(stop)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("source deps %-5v wall %v, peak heap %d MiB, %d fragments", source, wall.Round(time.Millisecond), <-peak>>20, len(res.Fragments))
		for _, s := range m.LastPasses() {
			t.Logf("  %s", s)
		}
		arms[source] = byFile(t, res.Fragments)
	}
	src, exp := arms[true], arms[false]
	if !slices.Equal(keys2(src), keys2(exp)) {
		t.Fatalf("files differ:\nsource %v\nexport %v", keys2(src), keys2(exp))
	}
	for p := range src {
		if !bytes.Equal(src[p], exp[p]) {
			t.Errorf("%s: facts differ", p)
		}
	}
	t.Logf("%d files, facts equal", len(src))
}
