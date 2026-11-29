package refactor

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
)

func TestBareNames(t *testing.T) {
	for _, c := range []struct {
		address, to string
		want        []string
	}{
		{"Hashing.sha256Hex(Path)", "sha256HexOf", []string{"sha256Hex", "sha256HexOf"}},
		{"cc.jumpkick.Hashing#fileHex", "Hashing.hexOf", []string{"fileHex", "hexOf"}},
		{"@Guard", "Guarded", []string{"Guard", "Guarded"}},
		{"store.PutBytes", "PutBytes", []string{"PutBytes"}},
	} {
		if got := bareNames(c.address, c.to); !slices.Equal(got, c.want) {
			t.Errorf("bareNames(%q, %q) = %v, want %v", c.address, c.to, got, c.want)
		}
	}
}

// overlapGraphs answers Settled only once released, and lists a tree's files without indexing.
type overlapGraphs struct {
	root    string
	members []graphsvc.Member
	paths   []string
	release chan struct{}
	mu      sync.Mutex
	order   []string
}

func (g *overlapGraphs) note(s string) {
	g.mu.Lock()
	g.order = append(g.order, s)
	g.mu.Unlock()
}

func (g *overlapGraphs) Settled(ctx context.Context, dir string) (graphsvc.View, error) {
	<-g.release
	g.note("indexed")
	return graphsvc.View{Root: g.root, Members: g.members}, nil
}

func (g *overlapGraphs) Files(ctx context.Context, dir string) (string, []graphsvc.Member, []string, error) {
	return g.root, g.members, g.paths, nil
}

type overlapJobs struct {
	tools.Jobs
	g     *overlapGraphs
	specs []tools.JobSpec
}

func (j *overlapJobs) Submit(ctx context.Context, spec tools.JobSpec) (int64, error) {
	j.specs = append(j.specs, spec)
	j.g.note("build")
	if len(j.specs) == 1 {
		close(j.g.release) // the index finishes only after the first build started
	}
	return int64(len(j.specs)), nil
}

func (j *overlapJobs) Wait(ctx context.Context, id int64) error { return nil }

type overlapJournal struct{ tools.Journal }

func (overlapJournal) FindJob(ctx context.Context, id int64) (tools.Run, bool, error) {
	return tools.Run{BuildNumber: id, Status: "succeeded"}, true, nil
}

// A rename starts building the members whose files spell the bare names before the graph has
// answered (an index of a large tree takes seconds), then builds what the graph's scope adds.
func TestRenameBuildsWhileIndexing(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"a/A.java": "class A { String h = Hashing.sha256Hex(p); }",
		"b/B.java": "class B {}",
		"c/C.java": "class C { void sha256HexOf() {} }",
		"d/D.java": "class D {}",
	}
	var paths []string
	for p, body := range files {
		if err := os.MkdirAll(filepath.Join(root, filepath.Dir(p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	slices.Sort(paths)
	g := &overlapGraphs{root: root, paths: paths, release: make(chan struct{}),
		members: []graphsvc.Member{{Dir: "a"}, {Dir: "b"}, {Dir: "c"}, {Dir: "d"}}}
	jobs := &overlapJobs{g: g}
	e := New(Config{Graphs: g, Jobs: jobs, Journal: overlapJournal{}})
	_, _, err := e.exactView(context.Background(), tools.RefactorRequest{Op: "rename", Dir: root, Address: "Hashing.sha256Hex(Path)", To: "sha256HexOf"}, "sha256HexOf")
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs.specs) == 0 || !slices.Equal(jobs.specs[0].Members, []string{"a", "c"}) {
		t.Fatalf("first build: %+v, want members a and c", jobs.specs)
	}
	if len(g.order) < 2 || g.order[0] != "build" || g.order[1] != "indexed" {
		t.Fatalf("order %v: the build did not start before the index answered", g.order)
	}
	// The graph gave no scope (no declaration): every member is built after.
	if len(jobs.specs) != 2 || jobs.specs[1].Members != nil {
		t.Fatalf("builds %+v, want a second one of every member", jobs.specs)
	}
}
