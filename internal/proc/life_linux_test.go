package proc

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A pid's space is the boot, the PID namespace and that namespace's first process: another of any
// is another space, though the pid and its start read the same.
func TestSpaceOfAPid(t *testing.T) {
	t.Parallel()
	space := func(boot, ns, first string) string {
		dir := t.TempDir()
		for name, text := range map[string]string{
			"sys/kernel/random/boot_id": boot + "\n",
			"1/stat":                    "1 (init) S 0 1 1 0 -1 4194304 1 2 3 4 5 6 7 8 20 0 1 0 " + first + " 1 2\n",
		} {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Join(dir, "self/ns"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("pid:["+ns+"]", filepath.Join(dir, "self/ns/pid")); err != nil {
			t.Fatal(err)
		}
		return spaceIn(dir)
	}
	host := space("aa-bb", "4026531836", "5")
	if host != "aabb.4026531836.5" {
		t.Fatalf("space %q", host)
	}
	for what, other := range map[string]string{
		"a container":                         space("aa-bb", "4026532999", "5"),
		"a later container under that number": space("aa-bb", "4026531836", "900"),
		"another boot":                        space("aa-cc", "4026531836", "5"),
	} {
		if other == host {
			t.Errorf("%s has the space of the first: %q", what, other)
		}
	}
	if spaceIn(t.TempDir()) != "" {
		t.Error("a space read from nothing")
	}
}

// foreign is o as a process of another container would record a pid equal to o's, started at the
// same tick.
func foreign(o Owner) Owner {
	return Owner{PID: o.PID, Start: "0000.1.1" + o.Start[strings.LastIndexByte(o.Start, '.'):]}
}

// An owner from another PID namespace is judged by the lock it holds in the home, never by a pid
// this namespace has too, and is never signalled.
func TestAnOwnerFromElsewhereIsJudgedByItsLock(t *testing.T) {
	t.Parallel()
	child := startSleeper(t)
	theirs := foreign(OwnerOf(child))
	if theirs.Here() || theirs.Alive() {
		t.Errorf("%v is taken for this namespace's process %d", theirs, child)
	}
	if StopOwner(theirs) || !ProcessAlive(child) {
		t.Fatal("a pid of another namespace was signalled here")
	}
	dir := t.TempDir()
	if theirs.AliveIn(dir) {
		t.Error("alive without a lock")
	}
	path := filepath.Join(dir, theirs.FileName())
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if theirs.AliveIn(dir) {
		t.Error("alive with its lock free")
	}
	if err := flock(f, syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if !theirs.AliveIn(dir) {
		t.Error("gone while it holds its lock")
	}
	old := time.Now().Add(-2 * lifeKept)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	sweepLives(dir, time.Now())
	if !fileThere(path) {
		t.Error("the file of a daemon that runs was swept for its age")
	}
	f.Close()
	// A process another test starts has a copy of the lock's descriptor from its fork to its exec.
	for end := time.Now().Add(5 * time.Second); theirs.AliveIn(dir); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("alive after its lock went")
		}
	}
	sweepLives(dir, time.Now().Add(-2*lifeKept))
	if !fileThere(path) {
		t.Error("a file made just now was swept")
	}
	sweepLives(dir, time.Now())
	if fileThere(path) {
		t.Error("the file of a daemon long gone stays")
	}

	end, err := HoldLife(dir)
	if err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(dir, CurrentOwner().FileName())
	if !held(mine) || !CurrentOwner().AliveIn(dir) {
		t.Error("this process does not hold its life")
	}
	end()
	if fileThere(mine) {
		t.Error("the life file stays after a clean end")
	}
}

func fileThere(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// startSleeper starts a process that sleeps and returns its pid.
func startSleeper(t *testing.T) int {
	t.Helper()
	_, child, _ := startDaemonHelper(t, "")
	return child
}

// The groups a dead daemon of another container recorded are numbers of its own: the same number
// here is somebody else's group, left alone even when its leader is gone, and the record goes.
func TestTheGroupsOfAnotherContainerAreNotSignalled(t *testing.T) {
	dir, lives := t.TempDir(), t.TempDir()
	d, child, grand := startDaemonHelper(t, "")
	theirDaemon, theirLeader := foreign(CurrentOwner()), foreign(OwnerOf(child))
	rec := filepath.Join(dir, theirDaemon.FileName())
	if err := os.WriteFile(rec, []byte(theirLeader.String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = d.Process.Kill()
	_ = d.Wait()
	if !gone(child, 3*time.Second) || !ProcessAlive(grand) {
		t.Fatal("no group without its leader to try")
	}

	life, err := os.Create(filepath.Join(lives, theirDaemon.FileName()))
	if err != nil {
		t.Fatal(err)
	}
	defer life.Close()
	if err := flock(life, syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if n := reapDead(dir, lives); n != 0 || !fileThere(rec) {
		t.Errorf("reaped %d groups of a daemon that lives elsewhere; its record there: %v", n, fileThere(rec))
	}
	life.Close()
	if n := reapDead(dir, lives); n != 0 || !ProcessAlive(grand) {
		t.Errorf("signalled %d groups by another container's numbers; process alive: %v", n, ProcessAlive(grand))
	}
	if fileThere(rec) {
		t.Error("the record of a daemon that is gone stays")
	}
}

// A line of the lease ledger is this process's only by pid and start: a container's daemon often
// has the pid its predecessor had.
func TestALeaseLineOfTheSamePidIsNotThisProcesss(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	theirs := foreign(CurrentOwner())
	if err := os.WriteFile(filepath.Join(dir, HostLeaseFile), []byte(renderHostLine(theirs, HostLine{Budget: 100, SlotCap: 4, Bytes: 60, Slots: 2})+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	alive := true
	h := NewHostLeases(HostLeasesConfig{Dir: dir, Alive: func(o Owner) bool { return alive && o == theirs }})
	if r := h.Fresh(); r.Bytes != 60 || r.Slots != 2 {
		t.Errorf("the other daemon's leases read as %+v", r)
	}
	alive = false
	if r := h.Fresh(); r.Bytes != 0 {
		t.Errorf("a gone daemon's leases still count: %+v", r)
	}
}
