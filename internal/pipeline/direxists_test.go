package pipeline

import (
	"os"
	"path/filepath"
	"testing"
)

// dirExists answers for a directory, through a link too, and for nothing else.
func TestDirExists(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "jdk")
	file := filepath.Join(root, "release")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("JAVA_VERSION=25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "current")
	dangling := filepath.Join(root, "dangling")
	linked := os.Symlink(dir, link) == nil && os.Symlink(filepath.Join(root, "nowhere"), dangling) == nil // Windows refuses a link without the privilege
	for _, tc := range []struct {
		name, path string
		want, skip bool
	}{
		{"directory", dir, true, false},
		{"file", file, false, false},
		{"missing", filepath.Join(root, "gone"), false, false},
		{"link to a directory", link, true, !linked},
		{"link to nothing", dangling, false, !linked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.skip {
				t.Skip("no symbolic link could be made here")
			}
			if got := dirExists(tc.path); got != tc.want {
				t.Fatalf("dirExists(%s) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}
