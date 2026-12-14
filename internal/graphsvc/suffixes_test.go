package graphsvc

import (
	"context"
	"slices"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/protocol"
)

// A file's exact pass is the nearest member's holding it that has a pack taking its name; a code
// file no member holding it takes, each of their packs saying what it takes, is one no build
// compiles.
func TestExactMemberOf(t *testing.T) {
	sfx := map[string][]string{"gopk": {".go"}, "web": {".ts", ".vue"}}
	members := []Member{{Dir: ".", Packs: []string{"gopk"}}, {Dir: "web", Packs: []string{"web"}},
		{Dir: "lib", Packs: []string{"any"}}, {Dir: "web/sub", Packs: []string{"web", "any"}}}
	for _, tc := range []struct {
		name     string
		suffixes map[string][]string
		path     string
		member   string
		untaken  bool
	}{
		{"the member's own language", sfx, "web/src/a.ts", "web", false},
		{"another language in a member: the member around it that builds it", sfx, "web/web.go", ".", false},
		{"a language no member holding it builds", sfx, "docs/site.ts", ".", true},
		{"a pack that says nothing of its sources takes every file", sfx, "lib/x.py", "lib", false},
		{"one pack of the member taking it is enough", sfx, "web/sub/x.py", "web/sub", false},
		{"no pack says what it takes: the member holding it", nil, "web/web.go", "web", false},
		{"outside every member", sfx, "../x.go", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ms := members
			if tc.path == "../x.go" {
				ms = members[1:2]
			}
			w := Workspace{Members: ms, Suffixes: tc.suffixes}
			if got := exactMemberOf(w, tc.path); got != tc.member {
				t.Errorf("exactMemberOf(%s) = %q, want %q", tc.path, got, tc.member)
			}
			if got := untaken(w, tc.path); got != tc.untaken {
				t.Errorf("untaken(%s) = %v, want %v", tc.path, got, tc.untaken)
			}
		})
	}
}

// suffixSource is fakeSource's workspace with a member of another language nested in it, as
// Woodpecker CI's web UI (a node member) holds the Go files that embed it, and the packs saying
// what they build.
type suffixSource struct {
	fakeSource
	suffixes map[string][]string
}

func (s *suffixSource) Workspace(ctx context.Context, dir string) (Workspace, error) {
	w, err := s.fakeSource.Workspace(ctx, dir)
	w.Members = append(w.Members, Member{Dir: "web", Packs: []string{"node"}})
	w.Suffixes = s.suffixes
	return w, err
}

// A Go file inside a member another pack builds is read by the exact pass of the member around it
// that builds Go, so an answer about a Go symbol is complete; a TypeScript file outside every
// member that builds it is one no build compiles. Without the packs saying what they take, the
// Go file is the nested member's, which no exact pass reads it for.
func TestExactPassFollowsTheFilesLanguage(t *testing.T) {
	for _, tc := range []struct {
		name     string
		suffixes map[string][]string
		complete bool
	}{
		{"packs say what they take", map[string][]string{"go": {".go"}, "node": {".ts"}}, true},
		{"packs say nothing", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, state := t.TempDir(), t.TempDir()
			writeFile(t, root, "go.mod", "module example.com/m\n")
			writeFile(t, root, "a.go", "package m\n\nfunc Target() {}\n")
			writeFile(t, root, "web/web.go", "package web\n\nfunc Embed() {}\n")
			writeFile(t, root, "web/src/app.ts", "export function app(): number { return 1 }\n")
			writeFile(t, root, "docs/site.ts", "export const site = 1\n")
			src := &suffixSource{fakeSource: fakeSource{root: root, exact: true, typed: true}, suffixes: tc.suffixes}
			s := newService(t, state, src, nil)
			v, err := s.Settled(context.Background(), root)
			if err != nil {
				t.Fatal(err)
			}
			src.mu.Lock()
			asked := slices.ContainsFunc(src.calls, func(p protocol.ExtractParams) bool { return slices.Contains(p.Files, "web/web.go") })
			src.mu.Unlock()
			if asked != tc.complete {
				t.Errorf("the Go pass was asked for web/web.go: %v, want %v", asked, tc.complete)
			}
			r := query.Usages(v.Graph, "Target")
			if r.Complete != tc.complete {
				t.Errorf("complete %v, want %v (coverage %+v)\n%s", r.Complete, tc.complete, r.Coverage, r.Text(0))
			}
			if n, ok := v.Graph.Node("file:web/web.go"); !ok || (n.Tier == graph.Exact) != tc.complete {
				t.Errorf("web/web.go: %+v %v", n, ok)
			}
			if got := v.Graph.NoBuild("docs/site.ts"); got != tc.complete {
				t.Errorf("NoBuild(docs/site.ts) = %v, want %v", got, tc.complete)
			}
			if v.Graph.NoBuild("web/src/app.ts") {
				t.Error("a file of the node member is one no build compiles")
			}
		})
	}
}
