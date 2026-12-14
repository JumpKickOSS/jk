package pack

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/protocol"
)

// TestTreeInputKey: a tree input is digested when the action is prepared, whole: a file's content
// or modification time moves the key; an in-tree output of the plan under it (a web member's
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
	fi, err := os.Stat(golden)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(golden, fi.ModTime(), fi.ModTime().Add(-3600e9)); err != nil {
		t.Fatal(err)
	}
	if key() == b {
		t.Error("a modification time alone did not move the key")
	}
}
