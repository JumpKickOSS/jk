package ownwrite

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A file holding the bytes jk noted for it is jk's, once; other bytes, a file never noted, a
// missing file, or no home are not. A record excuses one change: after a person's edit, the edit
// reverted to jk's bytes is a change too.
func TestMine(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	lock, other := filepath.Join(dir, "jk-lock.toml"), filepath.Join(dir, "AGENTS.md")
	for _, c := range []struct {
		name  string
		setup func(t *testing.T)
		file  string
		home  string
		want  bool
	}{
		{"noted then written", func(t *testing.T) { noteWrite(t, home, lock, "form = 1\n") }, lock, home, true},
		{"seen once: the same bytes again are not excused", func(t *testing.T) {}, lock, home, false},
		{"jk's write again", func(t *testing.T) { noteWrite(t, home, lock, "form = 1\n") }, lock, home, true},
		{"jk writes, a person edits", func(t *testing.T) { noteWrite(t, home, lock, "form = 1\n"); put(t, lock, "form = 1\n# mine\n") }, lock, home, false},
		{"the edit reverted to jk's bytes", func(t *testing.T) { put(t, lock, "form = 1\n") }, lock, home, false},
		{"never noted", func(t *testing.T) { put(t, other, "# notes\n") }, other, home, false},
		{"missing", func(t *testing.T) { noteWrite(t, home, lock, "x"); os.Remove(lock) }, lock, home, false},
		{"no home", func(t *testing.T) { noteWrite(t, home, lock, "x") }, lock, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.setup(t)
			if got := Mine(c.home, c.file); got != c.want {
				t.Errorf("Mine = %v, want %v", got, c.want)
			}
		})
	}
}

// Prune takes the records of files that are gone and those older than MaxAge, and keeps the rest.
func TestPrune(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	kept, gone, old := filepath.Join(dir, "jk-lock.toml"), filepath.Join(dir, "AGENTS.md"), filepath.Join(dir, "CLAUDE.md")
	for _, f := range []string{kept, gone, old} {
		noteWrite(t, home, f, "x")
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := os.Chtimes(record(home, old), now.Add(-MaxAge-time.Hour), now.Add(-MaxAge-time.Hour)); err != nil {
		t.Fatal(err)
	}
	Prune(home, now)
	for f, want := range map[string]bool{kept: true, gone: false, old: false} {
		if _, err := os.Stat(record(home, f)); (err == nil) != want {
			t.Errorf("%s's record kept: %v, want %v", filepath.Base(f), err == nil, want)
		}
	}
	if !Mine(home, kept) {
		t.Error("a kept record no longer excuses its write")
	}
}

func noteWrite(t *testing.T, home, file, text string) {
	t.Helper()
	if err := Note(home, file, []byte(text)); err != nil {
		t.Fatal(err)
	}
	put(t, file, text)
}

func put(t *testing.T, file, text string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}
