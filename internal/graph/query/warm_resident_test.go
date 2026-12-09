package query

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"sync/atomic"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// fileResident is the process's file-backed resident bytes (/proc/self/statm's third field).
func fileResident(f *os.File) (int64, bool) {
	var buf [128]byte
	n, _ := f.ReadAt(buf[:], 0)
	fs := bytes.Fields(buf[:n])
	if len(fs) < 3 {
		return 0, false
	}
	v, err := strconv.ParseInt(string(fs[2]), 10, 64)
	return v * int64(os.Getpagesize()), err == nil
}

// The code-file index of a base mapped from disk (what the first usages question asks for, and
// a service warms on every new graph) reads the file summaries the base was written with, not
// every file's edges and the ids they name: it held 29 MiB of this base's pages at once when it
// did (letting them go every 512 files), and about 3 now (the file nodes, the summaries, code
// pages). On jk's Java tree that scan held 75-139 MiB for 0.2 s after every new base. The gate
// holds the cause structurally (internal/graph's TestCodeFilesReadNoEdgesOfAMappedBase: the index
// is computed with the edge sections unreadable); this measures the resident set.
func TestCodeFilesHoldFewPagesOfAMappedBase(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: measures the resident set over a 450,000-edge base")
	}
	statm, err := os.Open("/proc/self/statm")
	if err != nil {
		t.Skip("the file-backed resident set is read on Linux only")
	}
	defer statm.Close()
	if _, ok := fileResident(statm); !ok {
		t.Skip("no statm")
	}
	// 3,000 files of 20 declarations with long ids, each referring to 150 of them anywhere.
	const files, decls, refs = 3000, 20, 150
	sym := func(i int) string {
		return fmt.Sprintf("java maven com.example:artifact-%d 1.0.0 com/example/pkg%d/sub/Type%05dWithALongName#member%d().", i%41, i%97, i/decls, i%decls)
	}
	r := rand.New(rand.NewPCG(7, 1))
	l := graph.NewLinker("k")
	l.BuildOnDisk(t.TempDir())
	for f := range files {
		p := fmt.Sprintf("src/p%d/F%05d.java", f%97, f)
		fr := &graph.Fragment{Unit: p, Tier: graph.Syntactic, Extractor: "t", Version: "1",
			Files: []graph.File{{Path: p, Digest: "sha256:0", Kind: FileKindCode}}}
		for d := range decls {
			fr.Decls = append(fr.Decls, graph.Decl{Symbol: sym(f*decls + d), Kind: graph.KindMethod, Name: fmt.Sprint("member", d), Span: graph.SpanOn(1+d, 1, 2)})
		}
		for i := range refs {
			fr.Refs = append(fr.Refs, graph.Ref{From: sym(f * decls), To: sym(r.IntN(files * decls)), Rel: graph.RelCall, Span: graph.SpanOn(100+i, 1, 2)})
		}
		if err := l.Put(fr); err != nil {
			t.Fatal(err)
		}
	}
	g := l.Graph()
	if g.SnapshotFile() == "" {
		t.Fatalf("not built on disk: %v", l.DiskErr())
	}
	if !graph.TrimResident() {
		g.DropResident()
	}
	base, _ := fileResident(statm)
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
			if v, ok := fileResident(statm); ok && v > peak.Load() {
				peak.Store(v)
			}
		}
	}()
	computed := Warm(g)
	close(done)
	<-stopped
	if !computed {
		t.Fatal("the index was not computed")
	}
	cf := codeFilesOf(g)
	if len(cf) != files || len(cf[0].schemes) != 1 || cf[0].schemes[0] != "java" || len(cf[0].uses) == 0 {
		t.Fatalf("%d code files, the first %+v", len(cf), cf[0])
	}
	over := peak.Load() - base
	t.Logf("the code-file index held at most %.1f MiB of the mapped base's pages", float64(over)/(1<<20))
	if over > 8<<20 {
		t.Fatalf("the code-file index held %.1f MiB of the mapped base's pages at once (limit 8)", float64(over)/(1<<20))
	}
}
