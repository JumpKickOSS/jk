package filesum

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/fstamp"
)

func mustStat(t *testing.T, p string) os.FileInfo {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi
}

func TestDigestMemoIsBounded(t *testing.T) {
	defer SetRacyWindow(0)()
	defer func(m int64) { maxHeld.Store(m) }(maxHeld.Load())
	maxHeld.Store(8)
	Reset()
	dir := t.TempDir()
	for i := range 20 {
		p := filepath.Join(dir, "f"+string(rune('a'+i)))
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Sum(p, mustStat(t, p)); err != nil {
			t.Fatal(err)
		}
	}
	n := 0
	Range(func(string, Entry) bool { n++; return true })
	if n > 8 || Held() > 8 {
		t.Fatalf("memo holds %d entries (counted %d), bound 8", n, Held())
	}
}

// A file hashed inside the racy window (an output, the moment its action wrote it) is hashed
// again in the background once the window has passed and remembered, so the next build reads it
// by stat alone; a file written again meanwhile is not remembered under its old digest.
func TestRacyDigestIsSettled(t *testing.T) {
	defer SetRacyWindow(100 * time.Millisecond)()
	dir := t.TempDir()
	kept, moved := filepath.Join(dir, "kept.jar"), filepath.Join(dir, "moved.jar")
	for _, p := range []string{kept, moved} {
		if err := os.WriteFile(p, []byte("one"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	settling.mu.Lock()
	passes := settling.passes
	settling.mu.Unlock()
	for _, p := range []string{kept, moved} {
		if _, err := Sum(p, mustStat(t, p)); err != nil {
			t.Fatal(err)
		}
		if _, ok := Load(p); ok {
			t.Fatalf("%s, written just now, was remembered at once", p)
		}
	}
	if err := os.WriteFile(moved, []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Settled: a pass has run since, none is armed and none is part way through its batch. An
	// earlier test's pass, armed before these files were queued, may take them while still racy
	// and queue them again; its count alone, seen while the next pass is still hashing, ended the
	// wait before kept was remembered (macOS CI, 2026-12-03).
	deadline := time.Now().Add(30 * time.Second)
	for {
		settling.mu.Lock()
		done := settling.passes > passes && !settling.armed && settling.running == 0
		settling.mu.Unlock()
		if done {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the settle pass did not end")
		}
		time.Sleep(20 * time.Millisecond)
	}
	v, ok := Load(kept)
	if !ok {
		t.Fatal("the settled file is not remembered")
	}
	if fi, err := os.Stat(kept); err != nil || v.Stamp != fstamp.Of(kept, fi) {
		t.Fatalf("remembered under another stamp (%v)", err)
	}
	if v, ok := Load(moved); ok {
		want, _ := os.ReadFile(moved)
		if d, _ := Sum(moved, mustStat(t, moved)); v.Digest != d || string(want) != "two" {
			t.Fatal("a file written again before the settle is remembered under its old digest")
		}
	}
}

// A read slow enough to carry the file out of its window is not trusted: the file was still in it
// when the read began, and a write in the same tick, made while it was read, moves no stamp.
func TestSlowReadOfAFreshFileIsNotRemembered(t *testing.T) {
	defer SetRacyWindow(20 * time.Millisecond)()
	defer func(f func(string) (cas.Digest, error)) { sumFile = f }(sumFile)
	p := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(p, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Written a moment from now, so the test's own pace does not take it out of its window first.
	at := time.Now().Add(200 * time.Millisecond)
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
	real := sumFile
	sumFile = func(p string) (cas.Digest, error) {
		d, err := real(p)
		time.Sleep(time.Until(at) + 100*time.Millisecond)
		return d, err
	}
	if _, err := sum(p, mustStat(t, p), false); err != nil {
		t.Fatal(err)
	}
	if _, ok := Load(p); ok {
		t.Error("a digest read while the file could still change unseen was remembered")
	}
}
