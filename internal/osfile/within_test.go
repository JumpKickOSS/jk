package osfile

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestWithin(t *testing.T) {
	base := t.TempDir()
	ws, out := filepath.Join(base, "ws"), filepath.Join(base, "out")
	for _, d := range []string{filepath.Join(ws, "a"), out} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(ws, "link")
	linked := os.Symlink(out, link) == nil
	if !linked && runtime.GOOS != "windows" {
		t.Fatal("no symlink")
	}
	for _, tc := range []struct {
		p    string
		want bool
	}{
		{ws, true},
		{filepath.Join(ws, "a"), true},
		{filepath.Join(ws, "a", "not", "yet"), true},
		{filepath.Join(ws, "..", "out"), false},
		{out, false},
		{base, false},
		{ws + "-sibling", false},
		{filepath.Join(ws, "..wat"), true},
	} {
		if got := Within(ws, tc.p); got != tc.want {
			t.Errorf("Within(ws, %s) = %v, want %v", tc.p, got, tc.want)
		}
	}
	if linked {
		for _, p := range []string{link, filepath.Join(link, "x"), filepath.Join(link, "new", "file")} {
			if Within(ws, p) {
				t.Errorf("%s leads out of the workspace through a link", p)
			}
		}
		if !Within(out, filepath.Join(link, "x")) {
			t.Error("a path through the link is where the link points")
		}
	}
}

// A path that cannot be resolved is outside: where a file written by it would go is not known.
func TestWithinFailsClosed(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	link := func(name, target string) {
		t.Helper()
		err := MakeJunction(target, filepath.Join(ws, name))
		if errors.Is(err, errors.ErrUnsupported) {
			err = os.Symlink(target, filepath.Join(ws, name))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	link("loop", filepath.Join(ws, "loop"))
	link("missing", filepath.Join(base, "not-there"))
	for _, sub := range []string{"loop", "loop/x", "missing", "missing/x"} {
		if Within(ws, filepath.Join(ws, sub)) {
			t.Errorf("%s was taken as inside", sub)
		}
	}
	if Within(filepath.Join(ws, "loop"), filepath.Join(ws, "loop", "x")) {
		t.Error("a root that cannot be resolved holds a path")
	}
	if !Within(ws, filepath.Join(ws, "new", "file")) {
		t.Error("a path yet to be made is outside")
	}
}
