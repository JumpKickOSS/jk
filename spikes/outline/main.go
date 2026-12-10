// Command outline measures the pure-Go tree-sitter grammars the outline tier could use (time,
// allocation and peak heap per megabyte, trees with errors), for docs/spikes/outline.md. The
// scanners it is compared with are the outline extractors themselves
// (internal/graph/extract/outline, BenchmarkOutline over the same corpus).
//
//	go run . <corpus dir> [format ...]   # one directory per format, as the note's corpus
//	go run . load                        # first Language() per grammar: time and retained heap
//
// Run one format per process for a clean peak heap.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"time"

	ts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/bash"
	"github.com/odvcencio/gotreesitter/grammars/dockerfile"
	"github.com/odvcencio/gotreesitter/grammars/hcl"
	"github.com/odvcencio/gotreesitter/grammars/json"
	mk "github.com/odvcencio/gotreesitter/grammars/make"
	"github.com/odvcencio/gotreesitter/grammars/markdown"
	"github.com/odvcencio/gotreesitter/grammars/properties"
	"github.com/odvcencio/gotreesitter/grammars/proto"
	"github.com/odvcencio/gotreesitter/grammars/sql"
	"github.com/odvcencio/gotreesitter/grammars/toml"
	"github.com/odvcencio/gotreesitter/grammars/yaml"
)

var langs = map[string]func() *ts.Language{
	"yaml": yaml.Language, "json": json.Language, "bash": bash.Language,
	"dockerfile": dockerfile.Language, "make": mk.Language, "markdown": markdown.Language,
	"proto": proto.Language, "hcl": hcl.Language, "toml": toml.Language,
	"properties": properties.Language, "sql": sql.Language,
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "load" {
		load()
		return
	}
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: outline <corpus dir> [format ...] | load")
		os.Exit(2)
	}
	dir := os.Args[1]
	formats := os.Args[2:]
	if len(formats) == 0 {
		for f := range langs {
			formats = append(formats, f)
		}
		slices.Sort(formats)
	}
	for _, f := range formats {
		parse(dir, f)
	}
}

func load() {
	names := make([]string, 0, len(langs))
	for n := range langs {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		runtime.GC()
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		t := time.Now()
		l := langs[n]()
		dt := time.Since(t)
		runtime.GC()
		runtime.ReadMemStats(&b)
		fmt.Printf("%-10s first Language() %6.2f ms, retained %.2f MB\n", n, float64(dt.Microseconds())/1000, float64(int64(b.HeapAlloc)-int64(a.HeapAlloc))/1e6)
		runtime.KeepAlive(l)
	}
}

func parse(dir, format string) {
	mk := langs[format]
	if mk == nil {
		fmt.Fprintln(os.Stderr, "no grammar", format)
		os.Exit(2)
	}
	files, _ := filepath.Glob(filepath.Join(dir, format, "*"))
	var srcs [][]byte
	total := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		srcs = append(srcs, b)
		total += len(b)
	}
	lang := mk()
	p := ts.NewParser(lang)
	p.SetTimeoutMicros(3_000_000)
	debug.SetGCPercent(100)
	// Warm once, then the best of three passes for time; allocation from the last pass; peak
	// heap as the largest live heap seen with one tree held (one file at a time, as an
	// extractor would parse and release).
	best := time.Duration(1 << 62)
	var alloc uint64
	errs := 0
	var peak uint64
	for pass := range 4 {
		runtime.GC()
		var a runtime.MemStats
		runtime.ReadMemStats(&a)
		t := time.Now()
		errs = 0
		for _, src := range srcs {
			tree, err := p.Parse(src)
			if err != nil || tree == nil {
				errs++
				continue
			}
			if tree.RootNode().HasError() {
				errs++
			}
			if pass == 3 {
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				peak = max(peak, m.HeapAlloc)
			}
			tree.Release()
		}
		dt := time.Since(t)
		var b runtime.MemStats
		runtime.ReadMemStats(&b)
		if pass > 0 && pass < 3 && dt < best {
			best = dt
		}
		if pass == 2 {
			alloc = b.TotalAlloc - a.TotalAlloc
		}
	}
	mb := float64(total) / 1e6
	fmt.Printf("%-10s %4d files %6.2f MB  %7.2f MB/s  %6.1f MB alloc/MB  peak heap %6.1f MB  trees with errors %d\n",
		format, len(srcs), mb, mb/best.Seconds(), float64(alloc)/1e6/mb, float64(peak)/1e6, errs)
}
