package pipeline

import (
	"errors"
	"io/fs"
	"os"
	"sync"
	"time"
)

// goneFor is how long a workspace's root must have been gone before the daemon forgets it: a verb
// that makes a project opens its workspace before the directory is there.
const goneFor = 10 * time.Minute

// forgetGone lets go of what this daemon holds of directories deleted since: each workspace whose
// root has been gone for goneFor and that no job has (its entry, with its pack manager), and each
// job directory that is gone. A daemon runs for weeks and is asked about worktrees, CI checkouts
// and scratch projects, each of which it held until it stopped. One made again is opened anew.
func (p *Pipeline) forgetGone(now time.Time) {
	p.mu.Lock()
	entries := make([]*wsEntry, 0, len(p.workspaces))
	for root, e := range p.workspaces {
		if root != p.machineRoot() { // jkd's own, whose directory nothing makes
			entries = append(entries, e)
		}
	}
	dirs := make([]string, 0, len(p.dirRoots))
	for dir := range p.dirRoots {
		dirs = append(dirs, dir)
	}
	p.mu.Unlock()
	for _, e := range entries {
		there := !gone(e.root)
		e.mu.Lock()
		if there {
			e.gone = time.Time{}
		} else if e.gone.IsZero() {
			e.gone = now
		}
		due := !e.gone.IsZero() && now.Sub(e.gone) >= goneFor
		e.mu.Unlock()
		if !due || !e.run.TryLock() {
			continue
		}
		p.mu.Lock()
		if p.workspaces[e.root] == e {
			delete(p.workspaces, e.root)
		}
		p.mu.Unlock()
		e.run.Unlock()
		e.mu.Lock()
		mgr := e.mgr
		e.mu.Unlock()
		p.log.Info("the workspace is gone; its pack manager is shut down", "workspace", e.root)
		if mgr != nil && !p.goBackground(func() { shutManager(mgr) }) {
			shutManager(mgr) // Close has begun, and no longer finds it among the workspaces
		}
	}
	for _, dir := range dirs {
		if gone(dir) {
			p.mu.Lock()
			delete(p.dirRoots, dir)
			p.mu.Unlock()
		}
	}
}

func gone(dir string) bool {
	_, err := os.Stat(dir)
	return errors.Is(err, fs.ErrNotExist)
}

// keyLocks is a lock per key, kept only while someone has it or waits for it.
type keyLocks struct {
	mu   sync.Mutex
	held map[string]*keyLock
}

type keyLock struct {
	sync.Mutex
	users int
}

// lock takes key's lock and returns the call that lets it go.
func (l *keyLocks) lock(key string) (unlock func()) {
	l.mu.Lock()
	k := l.held[key]
	if k == nil {
		if l.held == nil {
			l.held = map[string]*keyLock{}
		}
		k = &keyLock{}
		l.held[key] = k
	}
	k.users++
	l.mu.Unlock()
	k.Lock()
	return func() {
		k.Unlock()
		l.mu.Lock()
		defer l.mu.Unlock()
		if k.users--; k.users == 0 {
			delete(l.held, key)
		}
	}
}
