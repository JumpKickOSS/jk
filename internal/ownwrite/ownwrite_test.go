package ownwrite

import (
	"os"
	"path/filepath"
	"testing"
)

// A file holding the bytes jk noted for it is jk's; other bytes, a file never noted, a missing
// file, or no home are not.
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
		{"a person's edit after it", func(t *testing.T) { put(t, lock, "form = 1\n# mine\n") }, lock, home, false},
		{"jk's write again", func(t *testing.T) { noteWrite(t, home, lock, "form = 1\n") }, lock, home, true},
		{"never noted", func(t *testing.T) { put(t, other, "# notes\n") }, other, home, false},
		{"missing", func(t *testing.T) { os.Remove(lock) }, lock, home, false},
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
