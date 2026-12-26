package scratch

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

func aged(t *testing.T, path string, by time.Duration) {
	t.Helper()
	at := time.Now().Add(-by)
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func TestADeadDaemonsDirectoryGoesAndALiveOnesStays(t *testing.T) {
	home := t.TempDir()
	parent := filepath.Join(home, "state", "tmp")
	dead := filepath.Join(parent, "jkd-dead")
	other := filepath.Join(parent, "unpacked")
	fresh := filepath.Join(parent, "jkd-starting")
	for _, d := range []string{filepath.Join(dead, "jk-plugin-1"), other, fresh} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	aged(t, dead, time.Hour)
	aged(t, other, time.Hour)
	live, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	aged(t, live.Path, time.Hour)
	mine, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{dead: false, other: true, fresh: true, live.Path: true, mine.Path: true} {
		if got := exists(t, path); got != want {
			t.Errorf("%s: there %v, want %v", filepath.Base(path), got, want)
		}
	}
	if err := live.Close(); err != nil {
		t.Fatal(err)
	}
	if exists(t, live.Path) {
		t.Error("a daemon that ended left its directory")
	}
	if err := mine.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSweepTakesWhatADeadProcessLeft(t *testing.T) {
	d, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	at := func(name string) string { return filepath.Join(d.Path, name) }
	for _, dir := range []string{"jk-zinc-old", "jk-zinc-busy/out", "jk-zinc-new", "library-old"} {
		if err := os.MkdirAll(at(dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"jk-zinc-old", "jk-zinc-busy", "library-old"} {
		aged(t, at(dir), 25*time.Hour)
	}
	d.Sweep(t.Context(), time.Now())
	for name, want := range map[string]bool{"jk-zinc-old": false, "jk-zinc-busy": true, "jk-zinc-new": true, "library-old": true} {
		if got := exists(t, at(name)); got != want {
			t.Errorf("%s: there %v, want %v", name, got, want)
		}
	}
}
