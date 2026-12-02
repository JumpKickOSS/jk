package osfile

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// LinkOnTheWay names the first link (or file) strictly below root on the way to p, wherever it
// sits, accepts one only into a directory the caller allows, and stops at what does not exist.
func TestLinkOnTheWay(t *testing.T) {
	base := t.TempDir()
	ws, out, fast := filepath.Join(base, "ws"), filepath.Join(base, "out"), filepath.Join(base, "fast")
	for _, d := range []string{filepath.Join(ws, "real", "a"), filepath.Join(ws, "deep", "x"), out, fast} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(ws, "file"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, l := range [][2]string{{out, "target"}, {out, "deep/x/inner"}, {fast, "quick"}, {filepath.Join(ws, "real"), "inside"}} {
		if err := os.Symlink(l[0], filepath.Join(ws, filepath.FromSlash(l[1]))); err != nil {
			t.Skip("no links here:", err)
		}
	}
	j := func(s ...string) string { return filepath.Join(append([]string{ws}, s...)...) }
	for _, tc := range []struct {
		p     string
		self  bool
		allow []string
		want  string
	}{
		{j("real", "a", "b"), false, nil, ""},
		{j("real", "a"), true, nil, ""},
		{j("not", "yet", "there"), false, nil, ""},
		{j("target"), false, nil, ""},                 // the link itself, when the caller removes it
		{j("target"), true, nil, j("target")},         // the link itself, when the caller writes through it
		{j("target", "app"), false, nil, j("target")}, // the output root a link
		{j("target", "app", "classes"), false, nil, j("target")},
		{j("deep", "x", "inner", "app"), false, nil, j("deep", "x", "inner")}, // a link deeper down
		{j("inside", "a"), false, nil, j("inside")},                           // a link that stays inside is still refused
		{j("file", "x"), false, nil, j("file")},                               // a file on the way
		{j("quick", "app"), false, []string{fast}, ""},                        // the user's own fast disk
		{j("target", "app"), false, []string{fast}, j("target")},
		{j("quick", "app"), false, []string{"relative"}, j("quick")},
		{filepath.Join(out, "x"), false, nil, filepath.Join(out, "x")}, // not under root at all
		{j("..", "out", "x"), false, nil, filepath.Join(out, "x")},
		{ws, true, nil, ""},
	} {
		if got := LinkOnTheWay(ws, tc.p, tc.self, tc.allow); got != tc.want {
			t.Errorf("LinkOnTheWay(ws, %s, %v, %v) = %q, want %q", tc.p, tc.self, tc.allow, got, tc.want)
		}
	}
	// The root's own links are the user's: a workspace reached through a link is judged below it.
	lws := filepath.Join(base, "lws")
	if err := os.Symlink(ws, lws); err != nil {
		t.Fatal(err)
	}
	if got := LinkOnTheWay(lws, filepath.Join(lws, "real", "a"), true, nil); got != "" {
		t.Errorf("below a linked root: %q", got)
	}
}

// KernelPath takes a link before the `..` after it, as the kernel does.
func TestKernelPath(t *testing.T) {
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "out", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(base, "ws"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(base, "out", "deep"), filepath.Join(base, "ws", "l")); err != nil {
		t.Skip("no links here:", err)
	}
	real, _ := filepath.EvalSymlinks(filepath.Join(base, "out"))
	want := filepath.Join(real, "secret")
	if runtime.GOOS == "windows" {
		want = filepath.Join(base, "ws", "secret") // Windows drops `..` by the text, then walks
	}
	for _, p := range []string{base + "/ws/l/../secret", filepath.Join(base, "ws", "l") + string(filepath.Separator) + ".." + string(filepath.Separator) + "secret"} {
		if got := KernelPath(p); got != want {
			t.Fatalf("KernelPath(%s) = %s, want %s", p, got, want)
		}
	}
	if got := KernelPath(base + "/ws/sub/../x"); got != filepath.Join(base, "ws", "x") {
		t.Fatalf("no link: %s", got)
	}
}
