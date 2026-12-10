package osfile

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// ReadTreeLink tells a tree's links from its files and directories: a symbolic link by its target
// as written; on Windows a directory junction (what npm makes for a workspace package) by its
// absolute target, made by MakeJunction without privilege and followed like a directory.
// Elsewhere MakeJunction is unsupported.
func TestTreeLinks(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "packages", "web")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "index.js"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	lstat := func(p string) os.FileMode {
		fi, err := os.Lstat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Mode()
	}
	for _, p := range []string{target, filepath.Join(target, "index.js")} {
		if _, _, ok, err := ReadTreeLink(p, lstat(p)); ok || err != nil {
			t.Errorf("%s read as a link (%v)", p, err)
		}
	}

	nm := filepath.Join(dir, "node_modules")
	if err := os.MkdirAll(nm, 0o755); err != nil {
		t.Fatal(err)
	}
	j := filepath.Join(nm, "web")
	err := MakeJunction(target, j)
	if runtime.GOOS != "windows" {
		if !errors.Is(err, errors.ErrUnsupported) {
			t.Errorf("MakeJunction: %v, want unsupported", err)
		}
	} else {
		if err != nil {
			t.Fatal(err)
		}
		got, junction, ok, err := ReadTreeLink(j, lstat(j))
		if !ok || !junction || err != nil || !strings.EqualFold(filepath.Clean(got), target) {
			t.Errorf("junction read as %q (junction %v, ok %v, %v), want %s", got, junction, ok, err, target)
		}
		if b, err := os.ReadFile(filepath.Join(j, "index.js")); err != nil || string(b) != "x" {
			t.Errorf("through the junction: %q %v", b, err)
		}
		if err := MakeJunction(target, j); err == nil {
			t.Error("a junction was made over one")
		}
		if err := MakeJunction("relative", filepath.Join(nm, "rel")); err == nil {
			t.Error("a junction to a relative path was made")
		}
	}

	l := filepath.Join(nm, "tsc")
	if err := os.Symlink("../typescript/bin/tsc", l); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symbolic links need a privilege here: %v", err)
		}
		t.Fatal(err)
	}
	got, junction, ok, err := ReadTreeLink(l, lstat(l))
	if !ok || junction || err != nil || filepath.ToSlash(got) != "../typescript/bin/tsc" {
		t.Errorf("link read as %q (junction %v, ok %v, %v)", got, junction, ok, err)
	}
}
