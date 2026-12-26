package treekey

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestDigest: the digest moves with what a test may read of a path (a file's content, its mode, an
// empty directory, a symbolic link's destination outside the tree), not when a file is written again
// with the bytes it had, nor with .git or what skip leaves out; a tree past the limit is
// not keyed.
func TestDigest(t *testing.T) {
	root := t.TempDir()
	put := func(rel, body string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(root, "target")
	key := func() string {
		t.Helper()
		d, err := Digest(root, func(abs string) bool { return abs == out })
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	put("go.mod", "module m\n")
	put("data/golden.txt", "a\n")
	b := key()
	put("target/lib/jk-results.md", "out\n")
	put(".git/HEAD", "ref\n")
	if key() != b {
		t.Error("a skipped directory or .git moved the key")
	}
	put("data/golden.txt", "b\n")
	c := key()
	if c == b {
		t.Error("a data file's content did not move the key")
	}
	golden := filepath.Join(root, "data", "golden.txt")
	put("data/golden.txt", "b\n")
	if err := os.Chtimes(golden, time.Now(), time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	d := key()
	if d != c {
		t.Error("a file written again with the same bytes moved the key")
	}
	// Read-only: the one mode change Windows has (no execute bit there; go's test cache sees it).
	if err := os.Chmod(golden, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(golden, 0o644) })
	e := key()
	if e == d {
		t.Error("a mode did not move the key")
	}
	if err := os.Mkdir(filepath.Join(root, "data", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	f := key()
	if f == e {
		t.Error("an empty directory did not move the key")
	}
	defer func(n int) { maxEntries = n }(maxEntries)
	maxEntries = 3
	if _, err := Digest(root, nil); !errors.Is(err, ErrTooLarge) {
		t.Errorf("a tree past the limit: %v", err)
	}
	maxEntries = Limit
	outside := filepath.Join(t.TempDir(), "elsewhere.txt")
	if err := os.WriteFile(outside, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "data", "link.txt")); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	g := key()
	if err := os.WriteFile(outside, []byte("y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if key() == g {
		t.Error("a symbolic link's destination changed and the key held")
	}
}
