package pack

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An edit that keeps the size and puts the old modification time back (cp -p, rsync -a, tar,
// an editor preserving timestamps) must not be answered from the digest memo.
func TestSumFileSeesSameSizeEditWithRestoredMtime(t *testing.T) {
	cases := []struct {
		name  string
		write func(p string) error
	}{
		{"in place", func(p string) error { return os.WriteFile(p, []byte("return 2"), 0o644) }},
		{"replaced by rename", func(p string) error {
			tmp := p + ".tmp"
			if err := os.WriteFile(tmp, []byte("return 2"), 0o644); err != nil {
				return err
			}
			return os.Rename(tmp, p)
		}},
	}
	// The memo keeps a digest only once its stamp is out of the racy window; close it so the
	// first digest is remembered without sleeping.
	defer func(w time.Duration) { racyWindow = w }(racyWindow)
	racyWindow = 0
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "a.go")
			if err := os.WriteFile(p, []byte("return 1"), 0o644); err != nil {
				t.Fatal(err)
			}
			old := time.Now().Add(-time.Hour)
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
			first, _, err := digestPath(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := c.write(p); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
			second, _, err := digestPath(p)
			if err != nil {
				t.Fatal(err)
			}
			if first == second {
				t.Fatalf("digest unchanged after a same-size edit with the mtime restored: %s", first)
			}
		})
	}
}

func TestDigestMemoIsBounded(t *testing.T) {
	defer func(w time.Duration, m int64) { racyWindow, maxRemembered = w, m }(racyWindow, maxRemembered)
	racyWindow, maxRemembered = 0, 8
	digests.Clear()
	remembered.Store(0)
	dir := t.TempDir()
	for i := range 20 {
		p := filepath.Join(dir, "f"+string(rune('a'+i)))
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := digestPath(p); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	digests.Range(func(any, any) bool { n++; return true })
	if n > 8 || remembered.Load() > 8 {
		t.Fatalf("memo holds %d entries (counted %d), bound 8", n, remembered.Load())
	}
}
