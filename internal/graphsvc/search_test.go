package graphsvc

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
)

// The search index of a base is built at the first question in words and kept beside its
// snapshot; an edit lays its files over it rather than build it again; a restart reads it back;
// a merge into a new snapshot leaves only the new one's file, written at its first question.
// Every answer ranks as a fresh index of the same tree does.
func TestSearchKeptBesideSnapshot(t *testing.T) {
	oldMin := mergeMin
	mergeMin = 64
	t.Cleanup(func() { mergeMin = oldMin })
	root, state := t.TempDir(), t.TempDir()
	const n = 150
	writeTree(t, root, deltaTree(n))
	terms := query.Terms("which function calls the next", nil)
	fresh := func() []string {
		t.Helper()
		return mustGraph(t, newService(t, t.TempDir(), &fakeSource{root: root}, nil), root).Search().Rank(terms)
	}
	searches := func(s *Service) []string {
		t.Helper()
		files, _ := filepath.Glob(filepath.Join(s.stateDirOf(root), "search-*.bin"))
		for i, f := range files {
			files[i] = filepath.Base(f)
		}
		return files
	}
	counts := func(s *Service) (reads, builds int32) {
		st := wsOf(s, root)
		return st.searchReads.Load(), st.searchBuilds.Load()
	}

	s1 := newService(t, state, &fakeSource{root: root}, nil)
	mustGraph(t, s1, root)
	waitWritten(t, s1, root)
	if got := searches(s1); len(got) != 0 {
		t.Fatalf("an index no question asked of: %q", got)
	}
	ranked := mustGraph(t, s1, root).Search().Rank(terms)
	waitWritten(t, s1, root)
	sum, err := graphSum(t, s1, root)
	if err != nil {
		t.Fatal(err)
	}
	if got := searches(s1); !slices.Equal(got, []string{searchName(sum)}) {
		t.Fatalf("after the first question: %q, want %s", got, searchName(sum))
	}
	if len(ranked) == 0 || !slices.Equal(ranked, fresh()) {
		t.Fatalf("first question: %d ranked, differs from a fresh index", len(ranked))
	}

	writeFile(t, root, "p3/f0003.go", "package p3\n\n// F3 calls the helper.\nfunc F3() {\n\tH()\n}\n\nfunc H() {}\n")
	v := mustGraph(t, s1, root)
	waitWritten(t, s1, root)
	if files, _ := v.Graph.Overlay(); files != 1 {
		t.Fatalf("an edit: %d files over the base", files)
	}
	if got := mustGraph(t, s1, root).Search().Rank(terms); !slices.Equal(got, fresh()) {
		t.Error("after an edit: differs from a fresh index")
	}
	if reads, builds := counts(s1); reads != 0 || builds != 1 {
		t.Errorf("after an edit: %d reads, %d builds of a base's index, want 0 and 1", reads, builds)
	}
	waitPersisted(t, s1)

	s2 := newService(t, state, &fakeSource{root: root}, nil)
	if got := mustGraph(t, s2, root).Search().Rank(terms); !slices.Equal(got, fresh()) {
		t.Error("after a restart: differs from a fresh index")
	}
	if reads, builds := counts(s2); reads != 1 || builds != 0 {
		t.Errorf("after a restart: %d reads, %d builds, want 1 and 0", reads, builds)
	}

	for i := 0; i < n; i += 3 {
		writeFile(t, root, fmt.Sprintf("p%d/f%04d.go", i%7, i), fmt.Sprintf("package p%d\n\n// F%d calls K.\nfunc F%d() {\n\tK()\n}\n", i%7, i, i))
	}
	mustGraph(t, s2, root)
	waitWritten(t, s2, root)
	st := wsOf(s2, root)
	st.pmu.Lock()
	merges := st.merges
	st.pmu.Unlock()
	if merges != 1 {
		t.Fatalf("a wide change: %d merges, want 1", merges)
	}
	if got := searches(s2); len(got) != 0 {
		t.Errorf("after a merge, before a question: %q", got)
	}
	if got := mustGraph(t, s2, root).Search().Rank(terms); !slices.Equal(got, fresh()) {
		t.Error("after a merge: differs from a fresh index")
	}
	waitWritten(t, s2, root)
	sum, err = graphSum(t, s2, root)
	if err != nil {
		t.Fatal(err)
	}
	if got := searches(s2); !slices.Equal(got, []string{searchName(sum)}) {
		t.Errorf("after a merge's first question: %q, want %s", got, searchName(sum))
	}
	waitPersisted(t, s2)

	// A torn file is built again, not trusted.
	p := filepath.Join(s2.stateDirOf(root), searchName(sum))
	if err := os.Truncate(p, 64); err != nil {
		t.Fatal(err)
	}
	s3 := newService(t, state, &fakeSource{root: root}, nil)
	if got := mustGraph(t, s3, root).Search().Rank(terms); !slices.Equal(got, fresh()) {
		t.Error("over a torn file: differs from a fresh index")
	}
	if reads, builds := counts(s3); reads != 0 || builds != 1 {
		t.Errorf("over a torn file: %d reads, %d builds, want 0 and 1", reads, builds)
	}
	waitWritten(t, s3, root)
	waitPersisted(t, s3)
}

// graphSum is the checksum of the snapshot root's graph has as its base.
func graphSum(t *testing.T, s *Service, root string) (uint32, error) {
	t.Helper()
	tb := readTable(t, s, root)
	return graph.SnapshotSum(filepath.Join(s.stateDirOf(root), tb.Snapshot))
}
