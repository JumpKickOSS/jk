package pack

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func tarOf(t *testing.T, hs ...tar.Header) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	for _, h := range hs {
		h := h
		if h.Typeflag == tar.TypeReg && h.Mode == 0 {
			h.Mode = 0o644
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Size > 0 {
			_, _ = tw.Write(bytes.Repeat([]byte("x"), int(h.Size)))
		}
	}
	_ = tw.Close()
	return &b
}

// A cached tree (a packed archive, or a files store's link list) restores only what packTree and
// collect write: links that stay in the tree, no entry under a link, no two entries that are one
// path on a case-insensitive file system, no hard links or special files, and never over what is
// already at its place. Each crafted tree is refused on every platform, and nothing lands
// outside the tree.
func TestRestoredTreesStayInside(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	reg := func(name string) tar.Header { return tar.Header{Name: name, Typeflag: tar.TypeReg, Size: 1} }
	dir := func(name string) tar.Header { return tar.Header{Name: name + "/", Typeflag: tar.TypeDir, Mode: 0o755} }
	link := func(name, to string) tar.Header {
		return tar.Header{Name: name, Typeflag: tar.TypeSymlink, Linkname: to, Mode: 0o777}
	}
	outside := t.TempDir()
	bad := map[string][]tar.Header{
		"absolute link":              {link("l", outside)},
		"link climbing out":          {link("l", "../x")},
		"link climbing out deeper":   {dir("a"), link("a/l", "../../x")},
		"link out through a link":    {dir("sub"), dir("sub/sub2"), link("d", "sub/sub2"), link("e", "d/../../..")},
		"link out by case":           {link("A", ".."), link("x", "a/..")},
		"link loop":                  {link("a", "b"), link("b", "a")},
		"backslash link":             {link("l", `..\..\x`)},
		"drive link":                 {link("l", "C:/x")},
		"entry under a link":         {link("l", "."), reg("l/x")},
		"entry under a link by case": {dir("real"), link("L", "real"), reg("l/x")},
		"entry under a link, nfd":    {dir("real"), link("caf\u00e9", "real"), reg("cafe\u0301/x")},
		"entry under a link, dot":    {dir("real"), link("l.", "real"), reg("l/x")},
		"two files by case":          {reg("Readme"), reg("README")},
		"a file and a dir by case":   {reg("a"), reg("A/x")},
		"a dir written twice":        {dir("a"), reg("a/x"), reg("A/y")},
		"hard link":                  {reg("a"), {Name: "b", Typeflag: tar.TypeLink, Linkname: "a"}},
		"device":                     {{Name: "d", Typeflag: tar.TypeChar}},
		"fifo":                       {{Name: "f", Typeflag: tar.TypeFifo}},
		"climbing name":              {reg("../x")},
	}
	for name, hs := range bad {
		t.Run(name, func(t *testing.T) {
			dst := filepath.Join(t.TempDir(), "out")
			if err := unpackTree(tarOf(t, hs...), dst); err == nil {
				t.Fatalf("unpacked %s", name)
			}
			if ents, _ := os.ReadDir(outside); len(ents) != 0 {
				t.Fatalf("wrote outside the tree: %v", ents)
			}
		})
	}
	// What packTree writes still unpacks: links inside, through each other, dangling inside.
	good := []tar.Header{dir("a"), dir("a/b"), reg("a/b/f"), link("a/up", ".."), link("a/x", "b/f"), link("l", "a/b"), link("m", "l/../b"), link("gone", "nothing")}
	if err := unpackTree(tarOf(t, good...), filepath.Join(t.TempDir(), "out")); err != nil {
		t.Fatalf("a tree packTree could write: %v", err)
	}

	// The destination already there (a link a repository left where an output goes) is never
	// unpacked into.
	t.Run("destination is a link", func(t *testing.T) {
		dst := filepath.Join(t.TempDir(), "out")
		if err := os.Symlink(outside, dst); err != nil {
			t.Fatal(err)
		}
		if err := unpackTree(tarOf(t, reg("x")), dst); err == nil {
			t.Fatal("unpacked through a link at the destination")
		}
		if ents, _ := os.ReadDir(outside); len(ents) != 0 {
			t.Fatalf("wrote outside the tree: %v", ents)
		}
	})
}

// The link list of a files store is held to the same rules.
func TestRestoredLinkListsStayInside(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	outside := t.TempDir()
	lines := func(ls ...string) []byte { return []byte(strings.Join(ls, "\n") + "\n") }
	bad := map[string][]byte{
		"absolute":            lines("l\x00" + outside),
		"climbing":            lines("a/l\x00../../x"),
		"through another":     lines("d\x00a/b", "e\x00d/../../.."),
		"under another":       lines("l\x00a", "l/x\x00b"),
		"by case":             lines("L\x00a", "l\x00b"),
		"over a file by case": lines("FILE\x00a"),
		"over a file":         lines("file\x00a"),
		"under a file":        lines("file/x\x00a"),
		"bad path":            lines("../l\x00a"),
	}
	for name, b := range bad {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, "a", "b"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "file"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := makeLinksFrom(b, root); err == nil {
				t.Fatalf("made %s", name)
			}
			if ents, _ := os.ReadDir(outside); len(ents) != 0 {
				t.Fatalf("wrote outside the tree: %v", ents)
			}
		})
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := makeLinksFrom(lines("x/l\x00../a/b", "m\x00x/l/.."), root); err != nil {
		t.Fatalf("links that stay inside: %v", err)
	}
}
