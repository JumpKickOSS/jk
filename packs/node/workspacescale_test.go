package nodepack

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/protocol"
)

// scaledWorkspace is an npm workspace of n packages, in chains of ten that depend on the one before, whose
// files were written longer ago than their stamps' racy window.
func scaledWorkspace(t testing.TB, n int) (string, []protocol.WorkspaceMember) {
	t.Helper()
	root := t.TempDir()
	put := func(rel, text string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("package.json", `{"name":"root","workspaces":["packages/*"]}`)
	put("package-lock.json", `{"lockfileVersion":3}`)
	ws := []protocol.WorkspaceMember{{Member: ".", Dir: root, Packs: []string{PackName}}}
	for i := range n {
		id := fmt.Sprintf("packages/p%03d", i)
		put(id+"/package.json", fmt.Sprintf(`{"name":"@acme/p%03d","version":"1.0.0","type":"module",
"scripts":{"build":"tsc -p .","test":"vitest run"},"dependencies":{"@acme/p%03d":"*","react":"^19.0.0"},"devDependencies":{"typescript":"^5","vitest":"^3"}}`, i, i/10*10+max(0, i%10-1)))
		ws = append(ws, protocol.WorkspaceMember{Member: id, Dir: filepath.Join(root, filepath.FromSlash(id)), Packs: []string{PackName}})
	}
	time.Sleep(fstamp.Probe(root) + 20*time.Millisecond)
	return root, ws
}

var rounds atomic.Int64

// readAll reads every member in one round, as a job does.
func readAll(t testing.TB, p *Pack, root string, ws []protocol.WorkspaceMember) map[string]protocol.MemberReadResult {
	t.Helper()
	out := map[string]protocol.MemberReadResult{}
	round := fmt.Sprint("p", rounds.Add(1))
	for _, w := range ws {
		r, err := p.memberRead(context.Background(), protocol.MemberReadParams{Root: root, Member: w.Member, Dir: w.Dir, Workspace: ws, Round: round})
		if err != nil || len(r.Diagnostics) > 0 {
			t.Fatalf("%s: %v %+v", w.Member, err, r.Diagnostics)
		}
		out[w.Member] = r
	}
	return out
}

// BenchmarkReadWorkspace reads every member of a workspace, as each job does.
func BenchmarkReadWorkspace(b *testing.B) {
	for _, n := range []int{50, 100, 200} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			root, ws := scaledWorkspace(b, n)
			p := New(Options{})
			for b.Loop() {
				readAll(b, p, root, ws)
			}
		})
	}
}

// BenchmarkPlanWorkspaceTests plans every member's tests, as jk test does once they are read.
func BenchmarkPlanWorkspaceTests(b *testing.B) {
	for _, n := range []int{50, 100, 200} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			root, ws := scaledWorkspace(b, n)
			p := New(Options{})
			p.cacheDir = b.TempDir()
			readAll(b, p, root, ws)
			in := protocol.PlanParams{Root: root, Verb: "test", Request: &protocol.BuildRequest{}}
			for _, w := range ws {
				in.Members = append(in.Members, protocol.PlanInput{Member: w.Member, Dir: w.Dir})
				in.Toolchains = append(in.Toolchains, protocol.BoundToolchain{Member: w.Member, Toolchain: "toolchain:node:24", Home: "/node"})
			}
			if r, err := p.plan(in); err != nil || len(r.Actions) < n {
				b.Fatalf("%d actions, %v: %+v", len(r.Actions), err, r.Diagnostics)
			}
			for b.Loop() {
				if _, err := p.plan(in); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// A package.json is read once while its stamp holds, whichever member or job asks, and again
// once it changed: what the workspace's packages build on follows an edit at once.
func TestPackageJSONIsReadOnceWhileItsStampHolds(t *testing.T) {
	root, ws := scaledWorkspace(t, 3)
	p := New(Options{})
	uses := func() []string { return readAll(t, p, root, ws)["packages/p002"].DependsOn }
	if got := uses(); len(got) != 2 || got[1] != "packages/p001" {
		t.Fatalf("p002 depends on %v, want the root and packages/p001", got)
	}
	dir := ws[2].Dir
	first, err := readPackageJSON(dir)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := readPackageJSON(dir); again != first {
		t.Error("an unchanged package.json was read again")
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"@acme/other","version":"1.0.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := uses(); len(got) != 1 {
		t.Errorf("p002 depends on %v after p001 was renamed, want the root alone", got)
	}
}
