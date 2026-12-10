package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cas"
)

// wsRun serialises the jobs on one workspace, which share its output tree: in this process a
// mutex, and across the daemons of one home a lock file under the home's daemon directory. On
// Windows a home has two daemons when an elevated jk and an unelevated one both use it
// (internal/transport), and their builds of one workspace would restore, prune and write the same
// output files at once.
type wsRun struct {
	mu     sync.Mutex
	path   string // the lock file; "" takes none
	unlock func()
}

// runLockPoll is how often a job waiting for another daemon's job on its workspace tries again.
const runLockPoll = 100 * time.Millisecond

// otherDaemonsJob is the note a job waiting for that lock gives once.
const otherDaemonsJob = "another jkd of this home runs a job on this workspace; waiting for it"

// runLockPath is the lock file of root's jobs under the home.
func (p *Pipeline) runLockPath(root string) string {
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(p.cfg.Home, "daemon", "workspaces", hex.EncodeToString(sum[:8])+".lock")
}

// newEntry is the entry of the workspace at root, which no job holds.
func (p *Pipeline) newEntry(root string) *wsEntry {
	return &wsEntry{root: root, run: wsRun{path: p.runLockPath(root)}}
}

// Lock takes the workspace for a job: the mutex, then the lock file, trying it again every
// runLockPoll while another daemon holds it (wait, when set, hears that once) until ctx ends.
// A lock file that cannot be opened at all is not a reason to fail the job: it runs under the
// mutex alone.
func (r *wsRun) Lock(ctx context.Context, wait func(string)) error {
	r.mu.Lock()
	if r.path == "" {
		return nil
	}
	said := false
	for {
		unlock, ok, err := r.tryFile()
		if err != nil || ok {
			r.unlock = unlock
			return nil
		}
		if !said && wait != nil {
			said = true
			wait(otherDaemonsJob)
		}
		t := time.NewTimer(runLockPoll)
		select {
		case <-ctx.Done():
			t.Stop()
			r.mu.Unlock()
			return ctx.Err()
		case <-t.C:
		}
	}
}

// TryLock takes the workspace when neither a job of this process nor another daemon's holds it.
func (r *wsRun) TryLock() bool {
	if !r.mu.TryLock() {
		return false
	}
	if r.path == "" {
		return true
	}
	unlock, ok, err := r.tryFile()
	if err == nil && !ok {
		r.mu.Unlock()
		return false
	}
	r.unlock = unlock
	return true
}

// Unlock gives the workspace back.
func (r *wsRun) Unlock() {
	if r.unlock != nil {
		r.unlock()
		r.unlock = nil
	}
	r.mu.Unlock()
}

func (r *wsRun) tryFile() (func(), bool, error) {
	if err := os.MkdirAll(filepath.Dir(r.path), 0o700); err != nil {
		return nil, false, err
	}
	return cas.TryLockFile(r.path)
}
