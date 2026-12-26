package release

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"jumpkick.build/jk/internal/proc"
)

// A version that a process in another container runs stays, whatever runs here under that pid: a
// daemon's for as long as it holds its lock, a client's for a day; and so do the files it writes.
func TestInUseByAnotherContainer(t *testing.T) {
	home := t.TempDir()
	done := MarkInUse(own(t, home), "1.0.0")
	done()
	dir, lives := filepath.Join(home, "versions"), proc.LivesDir(home)
	if err := os.MkdirAll(lives, 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-25 * time.Hour)
	mark := func(pid int, version string, age time.Time) proc.Owner {
		o := proc.Owner{PID: pid, Start: "0000.1.1.5"}
		for _, p := range []string{filepath.Join(dir, inUseDir, o.FileName()), filepath.Join(dir, ".current-note.tmp-"+o.FileName()+"-r")} {
			if err := os.WriteFile(p, []byte(version+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(p, age, age); err != nil {
				t.Fatal(err)
			}
		}
		return o
	}
	daemon := mark(os.Getpid(), "1.0.1", old)
	mark(999999991, "1.0.2", time.Now())
	mark(os.Getppid(), "1.0.3", old)
	life, err := os.Create(filepath.Join(lives, daemon.FileName()))
	if err != nil {
		t.Fatal(err)
	}
	defer life.Close()
	if err := unix.Flock(int(life.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	check := func(when string, want ...string) {
		t.Helper()
		if _, err := Retain(own(t, home), RetainOptions{}, false); err != nil {
			t.Fatal(err)
		}
		got := InUse(home)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: in use %v, want %v", when, got, want)
		}
		if temps, _ := filepath.Glob(filepath.Join(dir, ".current-note.tmp-*")); len(temps) != len(want) {
			t.Errorf("%s: temporaries %v, want %d", when, temps, len(want))
		}
	}
	check("a daemon, a client of now and one of yesterday", "1.0.1", "1.0.2")
	life.Close()
	check("the daemon gone", "1.0.2")
}
