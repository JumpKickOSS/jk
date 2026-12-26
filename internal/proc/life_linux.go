package proc

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// The processes of one jk home may not see each other: a container that shares its host's home has
// PIDs of its own. Each daemon therefore holds a lock on a file of its own, named for it, in a
// directory they share, for as long as it runs. The kernel lets go of the lock when the process
// ends, however it ends, so the lock says what a pid cannot say across that line.

// lifeKept is how long the file of a daemon that was killed stays: long past the moment between a
// daemon's making its file and locking it.
const lifeKept = 24 * time.Hour

// HoldLife holds this process's lock in dir until end is called or the process ends, and removes
// the files of processes long gone. It is held from before the process records itself as an owner
// anywhere in the home until after its last record is settled.
func HoldLife(dir string) (end func(), err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, CurrentOwner().FileName())
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	// Waiting: another process asking whether this one lives holds it for a moment.
	if err := flock(f, unix.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	sweepLives(dir, time.Now())
	return func() {
		_ = os.Remove(path)
		f.Close()
	}, nil
}

// AliveIn is Alive for an owner that may be from elsewhere: such a one lives while it holds its
// lock in dir (HoldLife). One whose lock cannot be asked for counts as alive.
func (o Owner) AliveIn(dir string) bool {
	if o.Here() {
		return o.Alive()
	}
	return held(filepath.Join(dir, o.FileName()))
}

// held reports whether a process holds the lock on path. It asks with a shared lock, so two that
// ask at once do not take each other for the holder.
func held(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	defer f.Close()
	return flock(f, unix.LOCK_SH|unix.LOCK_NB) != nil
}

func flock(f *os.File, how int) error {
	for {
		if err := unix.Flock(int(f.Fd()), how); !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

// sweepLives removes the files of dir whose process is gone.
func sweepLives(dir string, now time.Time) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > lifeKept && !held(p) {
			_ = os.Remove(p)
		}
	}
}
