package pack

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"jumpkick.build/jk/internal/filesum"
	"jumpkick.build/jk/internal/fstamp"
)

// An edit that keeps the size and puts the old modification time back (cp -p, rsync -a, tar,
// an editor preserving timestamps) must not be answered from the digest memo.
//
// What catches it is the change time, and only once the clock has ticked: a kernel without
// fine-grained change times (WSL2's 6.6, any Linux before 6.13's multigrain stamps) moves ctime
// in jiffies of 4 ms, so a write and a chmod microseconds after the stamp leave it standing. The
// racy window covers that tick (a probe never gives under 50 ms), so the test keeps a small window
// and waits it out before the digest it expects remembered, as a real build's next stat would
// (a window of zero failed on a WSL2 test host, JK-JX8T4).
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
	// The memo keeps a digest only once its stamp is out of the racy window: past a short window,
	// longer than any kernel's timestamp tick, the first digest is remembered.
	const window = 30 * time.Millisecond
	defer filesum.SetRacyWindow(window)()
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
			time.Sleep(window + 10*time.Millisecond)
			first, _, err := digestPath(p)
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := filesum.Load(p); !ok {
				t.Fatal("the first digest, out of the racy window, was not remembered: the test proves nothing")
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

// TestRacyWindowIsTheFileSystems: a file is trusted by its stamp once its own file system's racy
// window (probed: fstamp.Probe) has passed, not a fixed 2 s, so a build started right after the last
// one reads what that one wrote by stat alone; inside the window a same-size rewrite with its old
// modification time put back is still hashed again.
func TestRacyWindowIsTheFileSystems(t *testing.T) {
	defer filesum.SetRacyWindow(-1)()
	dir := t.TempDir()
	w := fstamp.Probe(dir)
	if w >= fstamp.DefaultRacyWindow {
		t.Skipf("%s has coarse timestamps (window %v): nothing to gain", dir, w)
	}
	p := filepath.Join(dir, "out.jar")
	if err := os.WriteFile(p, []byte("aaaa"), 0o644); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	mtime := fi.ModTime()
	d1, _, err := digestPath(p)
	if err != nil {
		t.Fatal(err)
	}
	// Inside the window: the same size, the same modification time, other bytes.
	if err := os.WriteFile(p, []byte("bbbb"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	if d2, _, _ := digestPath(p); d2 == d1 {
		t.Fatalf("a same-size rewrite inside the window was answered from the memo")
	}
	// Past the probed window (well short of 2 s) the next read remembers it: by stat from then on.
	time.Sleep(w + 30*time.Millisecond)
	d3, _, _ := digestPath(p)
	v, ok := filesum.Load(p)
	if !ok || v.Digest != d3 {
		t.Fatalf("%v after the write (window %v), the digest is not remembered", w+30*time.Millisecond, w)
	}
	// Remembered, a same-size rewrite with the time put back still moves its stamp (the change
	// time cannot be set back).
	if err := os.WriteFile(p, []byte("cccc"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	if d4, _, _ := digestPath(p); d4 == d3 {
		t.Fatalf("a same-size rewrite of a remembered file was answered from the memo")
	}
}
