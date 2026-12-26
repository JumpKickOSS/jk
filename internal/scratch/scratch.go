// Package scratch gives a daemon one directory for the temporary files of every process it
// starts: <home>/state/tmp/jkd-*, on the disk the home is on and readable by its owner alone. The
// system's temporary directory is memory on most Linux distributions, and what a killed process
// leaves there nobody removes. Here it goes with the daemon, or, when the daemon was killed too, at
// the next one's start.
package scratch

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
)

const (
	prefix   = "jkd-"
	lockName = ".lock"
	// settling is how long after a directory's making a sweep leaves it alone: its daemon may not
	// have locked it yet.
	settling = time.Minute
	// staleAfter is the age past which an entry of a running daemon's directory is a dead process's
	// leftover: no step runs that long.
	staleAfter = 24 * time.Hour
	// ownEntry begins the name of every short-lived entry jk's own processes make. What a library
	// unpacks for the life of its process has names of its own and stays.
	ownEntry = "jk-"
)

// Dir is a daemon's directory, held by a lock while the daemon lives.
type Dir struct {
	Path   string
	parent string
	unlock func()
}

// Open makes a directory for this daemon under home and removes those whose daemon is gone.
func Open(home string) (*Dir, error) {
	parent := filepath.Join(home, "state", "tmp")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, err
	}
	path, err := os.MkdirTemp(parent, prefix)
	if err != nil {
		return nil, err
	}
	unlock, ok, err := cas.TryLockFile(filepath.Join(path, lockName))
	if err != nil || !ok {
		_ = os.RemoveAll(path)
		return nil, errors.Join(errors.New("cannot lock "+path), err)
	}
	d := &Dir{Path: path, parent: parent, unlock: unlock}
	d.sweepGone(time.Now())
	return d, nil
}

// Close removes the directory.
func (d *Dir) Close() error {
	if d == nil {
		return nil
	}
	d.unlock()
	return os.RemoveAll(d.Path)
}

// Sweep removes the directories of daemons that are gone, and what dead processes left in this one.
func (d *Dir) Sweep(ctx context.Context, now time.Time) {
	if d == nil {
		return
	}
	d.sweepGone(now)
	entries, _ := os.ReadDir(d.Path)
	for _, e := range entries {
		if ctx.Err() != nil {
			return
		}
		p := filepath.Join(d.Path, e.Name())
		if strings.HasPrefix(e.Name(), ownEntry) && !touchedSince(p, now.Add(-staleAfter)) {
			_ = os.RemoveAll(p)
		}
	}
}

func (d *Dir) sweepGone(now time.Time) {
	entries, _ := os.ReadDir(d.parent)
	for _, e := range entries {
		p := filepath.Join(d.parent, e.Name())
		if !e.IsDir() || !strings.HasPrefix(e.Name(), prefix) || p == d.Path {
			continue
		}
		fi, err := e.Info()
		if err != nil || now.Sub(fi.ModTime()) < settling {
			continue
		}
		if unlock, ok, err := cas.TryLockFile(filepath.Join(p, lockName)); err == nil && ok {
			unlock()
			_ = os.RemoveAll(p)
		}
	}
}

// touchedSince says whether path, or anything in it, was written at or after when.
func touchedSince(path string, when time.Time) bool {
	touched := false
	_ = filepath.WalkDir(path, func(_ string, e fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if fi, err := e.Info(); err == nil && !fi.ModTime().Before(when) {
			touched = true
			return fs.SkipAll
		}
		return nil
	})
	return touched
}
