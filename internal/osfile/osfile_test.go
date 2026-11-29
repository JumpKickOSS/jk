package osfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The semantics every caller relies on: an open file can be deleted, renamed over, and its
// directory removed, while the handle keeps reading what it opened.
func TestOpenFileCanBeDeletedAndReplaced(t *testing.T) {
	tests := []struct {
		name string
		open func(path string) (*os.File, error)
	}{
		{"Open", Open},
		{"OpenFile read-write", func(p string) (*os.File, error) { return OpenFile(p, os.O_RDWR, 0) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "d")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(dir, "f")
			if err := os.WriteFile(p, []byte("first"), 0o600); err != nil {
				t.Fatal(err)
			}
			f, err := tc.open(p)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			repl := filepath.Join(dir, "g")
			if err := os.WriteFile(repl, []byte("second"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := Rename(repl, p); err != nil {
				t.Fatalf("rename over an open file: %v", err)
			}
			if err := os.Remove(p); err != nil {
				t.Fatalf("remove an open file: %v", err)
			}
			if err := os.Remove(dir); err != nil {
				t.Fatalf("remove the directory of an open file: %v", err)
			}
			b := make([]byte, 5)
			if _, err := f.ReadAt(b, 0); err != nil || string(b) != "first" {
				t.Fatalf("read %q %v after the delete, want what was opened", b, err)
			}
		})
	}
}

func TestCreateTemp(t *testing.T) {
	dir := t.TempDir()
	seen := map[string]bool{}
	for range 50 {
		f, err := CreateTemp(dir, "spill-*.facts")
		if err != nil {
			t.Fatal(err)
		}
		n := filepath.Base(f.Name())
		if !strings.HasPrefix(n, "spill-") || !strings.HasSuffix(n, ".facts") || seen[n] {
			t.Fatalf("name %q", n)
		}
		seen[n] = true
		if _, err := f.WriteString("x"); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(f.Name()); err != nil {
			t.Fatalf("remove while open: %v", err)
		}
		f.Close()
	}
	if _, err := CreateTemp(dir, "a/b*"); err == nil {
		t.Fatal("a separator in the pattern was accepted")
	}
}

func TestOpenFlags(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "f")
	if _, err := Open(p); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
	}
	f, err := OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("abc")
	f.Close()
	if _, err := OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("O_EXCL on an existing file: %v", err)
	}
	f, _ = OpenFile(p, os.O_WRONLY|os.O_APPEND, 0)
	f.WriteString("def")
	f.Close()
	if b, _ := os.ReadFile(p); string(b) != "abcdef" {
		t.Fatalf("append: %q", b)
	}
	f, _ = Create(p)
	f.Close()
	if b, _ := os.ReadFile(p); len(b) != 0 {
		t.Fatalf("create truncates: %q", b)
	}
}
