package osfile

import (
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
