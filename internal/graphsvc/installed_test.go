package graphsvc

import (
	"os"
	"path/filepath"
	"testing"
)

// The nearest file at or above a member's directory says which tools it is read with, none above
// the workspace's root; one that cannot be read is an error, never one that is not there.
func TestNearestInstalled(t *testing.T) {
	root := filepath.Join(t.TempDir(), "ws")
	for p, text := range map[string]string{"../tool/v": "above", "tool/v": "root", "packages/a/tool/v": "a", "packages/b/x": "", "packages/c/tool/v/dir": ""} {
		writeFile(t, root, p, text)
	}
	read := map[string]string{}
	at := func(dir, name string) string {
		t.Helper()
		d, err := nearest(root, dir, name, read)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if r := at(".", "tool/v"); r == "" || at("packages/b", "tool/v") != r || at("packages/b/deep", "tool/v") != r {
		t.Error("a member with none of its own does not read the root's")
	}
	if a := at("packages/a", "tool/v"); a == "" || a == at(".", "tool/v") {
		t.Error("a member's own does not count before the root's")
	}
	if d := at("packages/a", "none/v"); d != "" {
		t.Errorf("none installed: %q", d)
	}
	if _, err := nearest(root, "packages/c", "tool/v", read); err == nil || os.IsNotExist(err) {
		t.Errorf("a file that cannot be read: %v", err)
	}
}
