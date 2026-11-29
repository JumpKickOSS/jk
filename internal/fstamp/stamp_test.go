package fstamp

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStampMoves(t *testing.T) {
	old := time.Now().Add(-time.Hour)
	cases := []struct {
		name  string
		edit  func(t *testing.T, p string)
		moved bool
	}{
		{"nothing", func(*testing.T, string) {}, false},
		{"same size, mtime put back", func(t *testing.T, p string) {
			must(t, os.WriteFile(p, []byte("return 2"), 0o644))
			must(t, os.Chtimes(p, old, old))
		}, true},
		{"replaced by rename, mtime put back", func(t *testing.T, p string) {
			must(t, os.WriteFile(p+".new", []byte("return 1"), 0o644))
			must(t, os.Chtimes(p+".new", old, old))
			must(t, os.Rename(p+".new", p))
		}, true},
		// Read-only, so the change is one Windows has too (its chmod sets only that attribute).
		{"chmod", func(t *testing.T, p string) {
			must(t, os.Chmod(p, 0o444))
			t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
		}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "a.go")
			must(t, os.WriteFile(p, []byte("return 1"), 0o644))
			must(t, os.Chtimes(p, old, old))
			a, _, err := Stat(p)
			must(t, err)
			// Change times have the filesystem's granularity; step past it.
			time.Sleep(20 * time.Millisecond)
			c.edit(t, p)
			b, _, err := Stat(p)
			must(t, err)
			if (a != b) != c.moved {
				t.Fatalf("moved = %v, want %v\nbefore %+v\nafter  %+v", a != b, c.moved, a, b)
			}
		})
	}
}

func TestRacy(t *testing.T) {
	now := time.Now()
	s := Stamp{Mtime: now.Add(-time.Hour).UnixNano(), Ctime: now.UnixNano()}
	if !s.Racy(now, DefaultRacyWindow) {
		t.Fatal("a stamp changed just now is not racy: the change time must count")
	}
	s.Ctime = s.Mtime
	if s.Racy(now, DefaultRacyWindow) {
		t.Fatal("an hour-old stamp is racy")
	}
}

func TestDirStampIgnoresSize(t *testing.T) {
	d := t.TempDir()
	s, _, err := Stat(d)
	must(t, err)
	if !s.Dir || s.Size != 0 {
		t.Fatalf("dir stamp %+v", s)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
