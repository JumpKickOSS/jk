package graphsvc

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph/query"
)

// rootsSource is reportSource's workspace with the member's source roots as its pack names them.
type rootsSource struct {
	reportSource
	roots []string
}

func (r *rootsSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	w, err := r.reportSource.Workspace(ctx, dir)
	w.Members[0].SourceRoots = r.roots
	return w, err
}

// A code file outside every source root its member's pack named (a fixture under a resources
// folder) is one no build compiles: it does not wait for exact facts, does not keep an answer
// from being complete, and is named as read by a parser only. Without roots it counts against
// the answer, as before. A later daemon not told the roots again keeps them.
func TestNoBuildFiles(t *testing.T) {
	const fixture = "package p;\nclass C {\n  void use() { new A().run(); }\n}\n"
	for _, tc := range []struct {
		name     string
		roots    []string
		complete bool
		noBuild  int
		never    int // files awaiting a compile (View.Uncompiled)
	}{
		{"no roots named", nil, false, 0, 1},
		{"src only", []string{"src"}, true, 1, 0},
		{"the fixture's folder too", []string{"src", "./res/"}, false, 0, 1},
		{"a root outside the workspace", []string{"src", "../../elsewhere"}, true, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			writeFile(t, root, "m/src/A.java", srcA)
			writeFile(t, root, "m/src/B.java", srcB)
			writeFile(t, root, "m/res/p/C.java", fixture)
			report := filepath.Join(root, "target", "m", "compile-graph.jsonl")
			writeReport(t, report, map[string]string{"src/A.java": srcA, "src/B.java": srcB})
			src := &rootsSource{reportSource: reportSource{root: root, report: report, listed: true}, roots: tc.roots}
			s := newService(t, state, src, nil)
			ctx := context.Background()
			check := func(when string) {
				t.Helper()
				v, err := s.Graph(ctx, root)
				if err != nil {
					t.Fatal(err)
				}
				r := query.Usages(v.Graph, "A.run()")
				if r.Complete != tc.complete || r.Coverage.NoBuild != tc.noBuild {
					t.Errorf("%s: complete %v no-build %d, want %v %d (coverage %+v)\n%s", when, r.Complete, r.Coverage.NoBuild, tc.complete, tc.noBuild, r.Coverage, r.Text(0))
				}
				if n := len(v.Uncompiled["m"]); n != tc.never {
					t.Errorf("%s: %d files awaiting a compile, want %d: %v", when, n, tc.never, v.Uncompiled)
				}
				if tc.noBuild > 0 && !strings.Contains(r.Text(0), "1 file no build compiles") {
					t.Errorf("%s: the answer does not name the file no build compiles:\n%s", when, r.Text(0))
				}
				if v.Graph.NoBuild("m/src/A.java") || (tc.noBuild > 0) != v.Graph.NoBuild("m/res/p/C.java") {
					t.Errorf("%s: NoBuild(A) %v NoBuild(C) %v", when, v.Graph.NoBuild("m/src/A.java"), v.Graph.NoBuild("m/res/p/C.java"))
				}
			}
			check("first daemon")
			s.Close()
			src.roots = nil
			s = newService(t, state, src, nil)
			check("a later daemon not told the roots")
		})
	}
}
