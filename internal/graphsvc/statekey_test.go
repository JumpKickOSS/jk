package graphsvc

import (
	"path/filepath"
	"testing"
)

// Two daemons of one home keep a workspace's graph state apart by their state keys: each rewrites
// and deletes the files of the state it serves. Without a key the directory is the workspace's
// alone; the fragments, key index and blobs stay shared under graph/.
func TestStateKeyKeepsDaemonsApart(t *testing.T) {
	home := t.TempDir()
	plain := &Service{cfg: Config{StateDir: home}}
	elevated := &Service{cfg: Config{StateDir: home, StateKey: "elevated"}}
	root := filepath.Join(home, "w")
	a, b := plain.stateDirOf(root), elevated.stateDirOf(root)
	if a == b {
		t.Fatalf("one state directory for both daemons: %s", a)
	}
	for _, d := range []string{a, b} {
		if filepath.Dir(d) != filepath.Join(home, "graph") {
			t.Errorf("%s is not a workspace state directory under graph/", d)
		}
	}
	if plain.stateDirOf(root) != a || elevated.stateDirOf(filepath.Join(home, "v")) == b {
		t.Error("a state directory is not the workspace's and the key's alone")
	}
}
