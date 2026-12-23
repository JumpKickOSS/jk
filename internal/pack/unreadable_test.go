package pack

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestInputError: an input under a directory that refuses to be listed is that directory's error,
// the same whichever action read it; anything else keeps what was asked.
func TestInputError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	for _, c := range []struct {
		name   string
		mode   fs.FileMode
		closed string // the path whose mode is taken away
		want   string // the directory named, "" for the input's own error
	}{
		{"nothing allowed", 0, "src/b", "src/b"},
		{"not listable", 0o300, "src/b", "src/b"},
		{"not searchable", 0o600, "src/b", "src/b"},
		{"the root of the glob", 0, "src", "src"},
		{"a file", 0, "src/b/B.java", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, "src/b"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "src/b/B.java"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			closed := filepath.Join(root, c.closed)
			t.Cleanup(func() { _ = os.Chmod(closed, 0o755) })
			if err := os.Chmod(closed, c.mode); err != nil {
				t.Fatal(err)
			}
			_, _, err := digestPath(filepath.Join(root, "src"))
			if err == nil {
				t.Fatal("digested what cannot be read")
			}
			err = inputError("m:compile", "src", err)
			var dir *UnreadableDir
			switch {
			case c.want == "":
				if errors.As(err, &dir) || !errors.Is(err, fs.ErrPermission) {
					t.Errorf("got %v", err)
				}
			case !errors.As(err, &dir) || dir.Dir != filepath.Join(root, c.want):
				t.Errorf("got %v, want the directory %s", err, c.want)
			}
		})
	}
}
