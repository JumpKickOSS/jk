package pack

import (
	"os"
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
		if got, own := p.inputsMoved(pa); got != want || own {
			t.Errorf("%s: %q (the run's own: %v), want %q", file, got, own, want)
		}
	}
}

// What moved is the run's own only when nothing else moved (Input.Written).
func TestInputsMovedByTheRunItself(t *testing.T) {
	root := t.TempDir()
	pa := &PlannedAction{Root: root, Dir: root}
	if err := os.WriteFile(filepath.Join(root, "new.x"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	file := func(own bool) map[string]inputCheck {
		return map[string]inputCheck{filepath.Join(root, "a.x"): {token: "was", own: own}}
	}
	glob := func(own bool) []globCheck { return []globCheck{{dir: root, pattern: "*.x", own: own}} }
	for _, c := range []struct {
		name string
		p    *prepared
		want string
		own  bool
	}{
		{"a file and a new one of the run's", &prepared{checks: file(true), globs: glob(true)}, "a.x changed", true},
		{"a new file of the run's beside a file that is not", &prepared{checks: file(false), globs: glob(true)}, "a.x changed", false},
		{"a file of the run's beside a glob that is not", &prepared{checks: file(true), globs: glob(false)}, "the files matching *.x changed", false},
		{"nothing", &prepared{globs: []globCheck{{dir: root, pattern: "*.y"}}}, "", false},
	} {
		if got, own := c.p.inputsMoved(pa); got != c.want || own != c.own {
			t.Errorf("%s: %q, the run's own: %v", c.name, got, own)
		}
	}
}
