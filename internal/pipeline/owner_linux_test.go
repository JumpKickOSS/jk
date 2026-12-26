package pipeline

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/proc"
)

// A run of a daemon in another container is that daemon's while it holds its lock in the home, and
// recovered once it does not, though a process here has the pid it recorded.
func TestTheRunsOfAnotherContainersDaemon(t *testing.T) {
	home := t.TempDir()
	alive := journalOptions(home).OwnerAlive
	o := proc.Owner{PID: os.Getpid(), Start: "0000.1.1.5"}
	theirs := journal.Owner{Instance: "x", PID: o.PID, Start: o.Start}
	if alive(theirs) {
		t.Error("a daemon that holds no lock reads alive")
	}
	if err := os.MkdirAll(proc.LivesDir(home), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(proc.LivesDir(home), o.FileName()))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if !alive(theirs) {
		t.Error("a live daemon of another container reads dead: its runs would be taken from it")
	}
}
