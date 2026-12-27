package pack

import (
	"path/filepath"
	"testing"
)

// An input that moved is named from the member's directory when it is in it, a name that only starts
// with two dots among them, else from the workspace's root.
func TestInputsMovedNamesTheFile(t *testing.T) {
	root := t.TempDir()
	pa := &PlannedAction{Root: root, Dir: filepath.Join(root, "app")}
	for file, want := range map[string]string{
		"app/src/a.x":     "src/a.x changed",
		"app/..gen/a.x":   "..gen/a.x changed",
		"lib/src/other.x": "lib/src/other.x changed",
	} {
		p := &prepared{checks: map[string]inputCheck{filepath.Join(root, filepath.FromSlash(file)): {token: "was"}}}
		if got := p.inputsMoved(pa); got != want {
			t.Errorf("%s: %q, want %q", file, got, want)
		}
	}
}
