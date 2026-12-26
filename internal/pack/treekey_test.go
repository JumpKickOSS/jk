package pack

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// TestTreeInputKey: a tree input is digested when the action is prepared, whole: a file's content
// moves the key, writing it again with the same bytes does not; an in-tree output of the plan under it (a web member's
// bundle, keyed as that output) and .git do not; a tree too large to key keeps the action out of
// the cache.
func TestTreeInputKey(t *testing.T) {
	r := newMarkedRig(t)
	dir := filepath.Join(r.root, "mod")
	put := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("go.mod", "module m\n")
	put("testdata/golden.txt", "a\n")
	put("web/dist/index.html", "<p>1</p>\n")
	pa := &PlannedAction{Root: dir, Dir: dir, OutDir: filepath.Join(r.root, "home", "out", "mod"),
		skip: map[string]bool{filepath.Join(dir, "web", "dist"): true},
		Action: protocol.Action{ID: ".:go:test", Kind: "go:test", Member: ".",
			Inputs: []protocol.Input{{Role: "tree", Path: ".", Tree: true}},
			Key:    protocol.KeyMaterial{Version: "go-test"}}}
	key := func() string {
		t.Helper()
		p, err := r.m.Executor(&Plan{}, RunOptions{}).prepare(context.Background(), pa)
		if err != nil {
			t.Fatal(err)
		}
		if p.untreed != "" {
			t.Fatalf("not keyed: %s", p.untreed)
		}
		return p.spec.Key.String()
	}
	a := key()
	put("web/dist/index.html", "<p>2</p>\n")
	put("web/dist/assets/new-name.js", "x\n")
	put(".git/HEAD", "ref\n")
	if key() != a {
		t.Error("the bundle (another action's output) or .git moved the key")
	}
	put("testdata/golden.txt", "b\n")
	b := key()
	if b == a {
		t.Error("a file's content did not move the key")
	}
	golden := filepath.Join(dir, "testdata", "golden.txt")
	put("testdata/golden.txt", "b\n")
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(golden, old, old); err != nil {
		t.Fatal(err)
	}
	if key() != b {
		t.Error("a file written again with the same bytes moved the key")
	}
}

// TestNamesInputKey: a names input is taken when the action is prepared: a file made under it
// moves the key, its content does not, nor do an in-tree output of the plan, .git or an excluded
// directory.
func TestNamesInputKey(t *testing.T) {
	r := newMarkedRig(t)
	dir := filepath.Join(r.root, "mod")
	put := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("jk.toml", "name = \"m\"\n")
	put("data/keep.txt", "a\n")
	put("sub/keep.txt", "a\n")
	pa := &PlannedAction{Root: dir, Dir: dir, OutDir: filepath.Join(r.root, "home", "out", "mod"),
		skip: map[string]bool{filepath.Join(dir, "out"): true},
		Action: protocol.Action{ID: ".:lang:test", Kind: "lang:test", Member: ".",
			Inputs: []protocol.Input{{Role: "names", Path: ".", Names: true, Exclude: []string{"**/.cache/**"}}},
			Key:    protocol.KeyMaterial{Version: "lang-test"}}}
	key := func() string {
		t.Helper()
		p, err := r.m.Executor(&Plan{}, RunOptions{}).prepare(context.Background(), pa)
		if err != nil {
			t.Fatal(err)
		}
		if p.untreed != "" {
			t.Fatalf("not keyed: %s", p.untreed)
		}
		return p.spec.Key.String()
	}
	a := key()
	put("data/keep.txt", "b\n")
	put("out/report.txt", "x\n")
	put(".git/HEAD", "ref\n")
	put("sub/.cache/x", "x\n")
	if got := key(); got != a {
		t.Error("a content change, an output, .git or an excluded directory moved the key")
	}
	put("data/opt.conf", "x\n")
	if key() == a {
		t.Error("a file made under the member did not move the key")
	}
}

// TestDigestTreeJudgedByMarker: a store digest directory judged by its marker (a pnpm install's
// node_modules) has the marker's digest: a test runner's cache written under it later leaves it
// current, a new install (the marker rewritten) or a removed tree does not.
func TestDigestTreeJudgedByMarker(t *testing.T) {
	dir := t.TempDir()
	put := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("node_modules/.modules.yaml", "lock 1\n")
	put("node_modules/vitest/index.js", "x\n")
	o := protocol.OutputDecl{Name: "modules", Path: "node_modules", Kind: "dir", Base: protocol.BaseMember,
		Store: protocol.StoreDigest, Marker: "node_modules/.modules.yaml", Optional: true}
	pa := &PlannedAction{Dir: dir, Root: dir, Action: protocol.Action{ID: "web:node:install", Outputs: []protocol.OutputDecl{o}}}
	outs := map[string]OutputInfo{"modules": {Path: pa.outputPath(o), Kind: o.Kind}}
	if _, err := collect(context.Background(), pa, outs, nil, keeping{}); err != nil {
		t.Fatal(err)
	}
	got := outs["modules"]
	if got.Content != markerDigest(filepath.Join(dir, "node_modules", ".modules.yaml")) {
		t.Fatalf("the tree's digest %q is not its marker's", got.Content)
	}
	put("node_modules/.vite/vitest/results.json", "{}\n")
	put("node_modules/vitest/index.js", "y\n")
	if !pa.currentOne(o, got) {
		t.Error("a write under the tree, its marker unchanged, made it stale")
	}
	put("node_modules/.modules.yaml", "lock 2\n")
	if pa.currentOne(o, got) {
		t.Error("a new install (its marker rewritten) left it current")
	}
	if err := os.RemoveAll(filepath.Join(dir, "node_modules")); err != nil {
		t.Fatal(err)
	}
	if pa.currentOne(o, got) {
		t.Error("a removed tree is current")
	}
	// A tree the install did not make (a workspace package with nothing of its own) is absent
	// while it stays absent, whatever the marker beside it says.
	none := OutputInfo{Path: filepath.Join(dir, "packages", "a", "node_modules"), Content: absent}
	sub := protocol.OutputDecl{Name: "modules-1", Path: "packages/a/node_modules", Kind: "dir", Base: protocol.BaseMember,
		Store: protocol.StoreDigest, Marker: "node_modules/.modules.yaml", Optional: true}
	put("node_modules/.modules.yaml", "lock 2\n")
	if !pa.currentOne(sub, none) {
		t.Error("an absent tree with the marker present is not current")
	}
	put("packages/a/node_modules/x/index.js", "x\n")
	if pa.currentOne(sub, none) {
		t.Error("an absent tree that appeared is current")
	}
}
