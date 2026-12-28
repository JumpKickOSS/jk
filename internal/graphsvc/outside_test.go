package graphsvc

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
)

// TestCompiledOutsideTheWalk: a file the walk leaves out (below testdata, or ignored) is one of the
// graph's when a pack's answer gives facts of it, with what is written beside it later, through an
// edit and a restart, until a whole answer gives none; a file there nothing compiles is named by an
// answer about a name it writes.
func TestCompiledOutsideTheWalk(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, fixture)
	plug, gen, bad := "testdata/plug/p.go", "gen/g_test.go", "testdata/bad/bad.go"
	writeTree(t, root, map[string]string{
		plug: "package plug\n\nfunc Plugged() {}\n",
		gen:  "package gen\n\nfunc Generated() {}\n",
		bad:  "package bad\n\nimport \"example.com/m\"\n\nfunc { m.Hello(\n",
	})
	src := &fakeSource{root: root, exact: true, also: []string{plug, gen}}
	s := newService(t, state, src, nil)
	settled := func() View {
		t.Helper()
		v, err := s.Settled(context.Background(), root)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	exact := func(v View, name, file string) {
		t.Helper()
		if n, ok := findDecl(t, v.Graph, name); !ok || n.File != file || n.Tier != graph.Exact {
			t.Errorf("%s: %+v, want its exact declaration in %s", name, n, file)
		}
	}
	v := settled()
	exact(v, "Plugged", plug)
	exact(v, "Generated", gen)
	if !v.Ignored(gen) || v.Ignored(plug) {
		t.Error("the ignored file is not said to be, or the other is")
	}
	if u := v.Graph.Unread(); slices.ContainsFunc(u, func(u graph.UnreadFile) bool { return !u.Unsearched }) {
		t.Errorf("unread: %+v", u)
	}
	if got := query.Usages(v.Graph, "Hello").Text(0); !strings.Contains(got, bad+" ("+"it writes the name, but nothing a build compiles imports it)") {
		t.Errorf("usages of a name an uncompiled file writes:\n%s", got)
	}
	if got := query.Usages(v.Graph, "World").Text(0); strings.Contains(got, "testdata") {
		t.Errorf("usages of a name no uncompiled file writes:\n%s", got)
	}

	// An edit of one, and a new file beside it, are read as any other file's.
	src.set(func(f *fakeSource) { f.also = append(f.also, "testdata/plug/q.go") })
	writeTree(t, root, map[string]string{plug: "package plug\n\nfunc Replugged() {}\n", "testdata/plug/q.go": "package plug\n\nfunc Beside() {}\n"})
	v = settled()
	exact(v, "Replugged", plug)
	exact(v, "Beside", "testdata/plug/q.go")

	// A restart keeps them.
	waitPersisted(t, s)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = newService(t, state, src, nil)
	v = settled()
	exact(v, "Beside", "testdata/plug/q.go")
	exact(v, "Generated", gen)

	// Gone, or no longer compiled: no more a file of the graph.
	if err := os.Remove(filepath.Join(root, gen)); err != nil {
		t.Fatal(err)
	}
	src.set(func(f *fakeSource) { f.also, f.silent = nil, []string{plug, "testdata/plug/q.go"} })
	writeTree(t, root, map[string]string{"a.go": fixture["a.go"] + "\n// edited\n"})
	settled()
	v = settled()
	for _, name := range []string{"Replugged", "Beside", "Generated"} {
		if n, ok := findDecl(t, v.Graph, name); ok {
			t.Errorf("%s is still declared: %+v", name, n)
		}
	}
}

// TestUnaskedOutlivesARestart: a file a build compiles that the graph has no facts of keeps answers
// from being complete after the daemon starts again too.
func TestUnaskedOutlivesARestart(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeTree(t, root, fixture)
	writeTree(t, root, map[string]string{"gen/skip.go": "package gen\n"})
	src := &fakeSource{root: root, exact: true, unasked: []string{"gen/skip.go"}}
	for _, when := range []string{"first", "after a restart"} {
		s := newService(t, state, src, nil)
		v, err := s.Settled(context.Background(), root)
		if err != nil {
			t.Fatal(err)
		}
		if u := query.Usages(v.Graph, "Hello"); u.Complete || u.Coverage.Unread != 1 {
			t.Errorf("%s: complete %v, coverage %+v", when, u.Complete, u.Coverage)
		}
		waitPersisted(t, s)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// TestProblemWithTheSameFacts: a problem that comes to a file whose facts are the ones it had (a
// caller of what another file changed) marks it as not read whole, and its going away unmarks it.
func TestProblemWithTheSameFacts(t *testing.T) {
	for _, typed := range []bool{false, true} {
		root := t.TempDir()
		writeTree(t, root, fixture)
		src := &fakeSource{root: root, exact: true, byDigest: !typed, typed: typed}
		s := newService(t, t.TempDir(), src, nil)
		for i, problem := range []string{"", "b.go", "b.go", ""} {
			src.set(func(f *fakeSource) { f.diagAt = problem })
			writeTree(t, root, map[string]string{"a.go": fixture["a.go"] + strings.Repeat("\n// edited\n", i)})
			v, err := s.Settled(context.Background(), root)
			if err != nil {
				t.Fatal(err)
			}
			if n, ok := v.Graph.Node(graph.FileID("b.go")); !ok || n.Partial != (problem != "") {
				t.Errorf("typed %v, pass %d, a problem in %q: b.go partial %v", typed, i, problem, n.Partial)
			}
		}
	}
}
