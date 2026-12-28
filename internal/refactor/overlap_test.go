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
		{"lang . . . p/Shop#total(+1).", "sum", []string{"total", "sum"}},
		{"lang . . . p/Shop#size.", "", []string{"size"}},
		{"lang . . . `a.b/c`/Shop#", "Store", []string{"Shop", "Store"}},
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

// A rename starts building the members whose test sources spell the bare names before the graph
// has answered (an index of a large tree takes seconds; a plain build leaves tests uncompiled),
// then builds what the graph's scope adds. A member whose main sources alone spell them (e) is
// not built first.
func TestRenameBuildsWhileIndexing(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"a/src/test/A.java": "class A { String h = Hashing.sha256Hex(p); }",
		"b/B.java":          "class B {}",
		"c/CTest.java":      "class CTest { void sha256HexOf() {} }",
		"d/D.java":          "class D {}",
		"e/E.java":          "class E { String h = Hashing.sha256Hex(p); }",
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
		members: []graphsvc.Member{{Dir: "a"}, {Dir: "b"}, {Dir: "c"}, {Dir: "d"}, {Dir: "e"}}}
	jobs := &overlapJobs{g: g}
	e := New(Config{Graphs: g, Jobs: jobs, Journal: overlapJournal{}}).newCall()
	_, _, err := e.exactView(context.Background(), tools.RefactorRequest{Op: "rename", Dir: root, Address: "Hashing.sha256Hex(Path)", To: "sha256HexOf"}, "sha256HexOf")
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs.specs) == 0 || !slices.Equal(jobs.specs[0].Members, []string{"a", "c"}) {
		t.Fatalf("first build: %+v, want members a and c", jobs.specs)
	}
	if !jobs.specs[0].MembersOnly {
		t.Errorf("first build %+v also builds what a and c do not consume of their dependencies", jobs.specs[0])
	}
	if len(g.order) < 2 || g.order[0] != "build" || g.order[1] != "indexed" {
		t.Fatalf("order %v: the build did not start before the index answered", g.order)
	}
	// The graph gave no scope (no declaration): every member is built after.
	if len(jobs.specs) != 2 || jobs.specs[1].Members != nil || jobs.specs[1].MembersOnly {
		t.Fatalf("builds %+v, want a second one of every member", jobs.specs)
	}
}

// A member's facts serve a rename's plan when nothing of it is stale and the sources no build
// compiled yet spell none of the names; a changed, pending, failed or unbuilt member, or one whose
// uncompiled tests spell a name, is built first.
func TestFreshForNames(t *testing.T) {
	root := t.TempDir()
	for p, body := range map[string]string{
		"m/src/test/UsesIt.java": "class UsesIt { void t() { Hashing.sha256Hex(p); } }",
		"m/src/test/Other.java":  "class Other {}",
	} {
		if err := os.MkdirAll(filepath.Join(root, filepath.Dir(p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	names := []string{"sha256Hex", "sha256HexOf"}
	for _, c := range []struct {
		name string
		v    graphsvc.View
		want bool
	}{
		{"fresh", graphsvc.View{}, true},
		{"uncompiled tests spell nothing", graphsvc.View{Uncompiled: map[string][]string{"m": {"m/src/test/Other.java"}}}, true},
		{"an uncompiled test spells a name", graphsvc.View{Uncompiled: map[string][]string{"m": {"m/src/test/Other.java", "m/src/test/UsesIt.java"}}}, false},
		{"changed", graphsvc.View{Changed: map[string][]string{"m": {"m/A.java"}}}, false},
		{"pending", graphsvc.View{Pending: []string{"m"}}, false},
		{"failed", graphsvc.View{Failed: map[string]string{"m": "no"}}, false},
		{"unbuilt", graphsvc.View{Unbuilt: []string{"m"}}, false},
		{"another member changed", graphsvc.View{Changed: map[string][]string{"x": {"x/A.java"}}}, true},
	} {
		c.v.Root = root
		if got := freshForNames(c.v, "m", names); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if freshForNames(graphsvc.View{Root: root}, "m", nil) {
		t.Errorf("fresh with no names to look for")
	}
}
