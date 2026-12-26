package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"time"

	"jumpkick.build/jk/internal/cas"
)

// wsRun serialises the jobs on one workspace, which share its output tree: in this process a
// one-place channel (a wait for it ends with its job), and across the daemons of one home a lock file under the home's daemon directory. On
// Windows a home has two daemons when an elevated jk and an unelevated one both use it
// (internal/transport), and their builds of one workspace would restore, prune and write the same
// output files at once.
//
// Lock order: the place, then the lock file. A job holds them for as long as it runs, so nothing
// that a running job waits for (Pipeline.mu, a wsEntry's mu) may be held while taking them.
type wsRun struct {
	held   chan struct{} // holds one value while a job of this process has the workspace
	path   string        // the lock file; "" takes none
	unlock func()        // lets go of the lock file; the holder's
}

func newWSRun(path string) *wsRun { return &wsRun{held: make(chan struct{}, 1), path: path} }

// runLockPoll is how often a job waiting for another daemon's job on its workspace tries again.
const runLockPoll = 100 * time.Millisecond

// The notes a job waiting for its workspace gives, each once: for a job of this daemon, and for
// another daemon's.
const (
	thisDaemonsJob  = "another job runs on this workspace; waiting for it"
	otherDaemonsJob = "another jkd of this home runs a job on this workspace; waiting for it"
)

// runLockPath is the lock file of root's jobs under the home.
func (p *Pipeline) runLockPath(root string) string {
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(p.cfg.Home, "daemon", "workspaces", hex.EncodeToString(sum[:8])+".lock")
}

// newEntry is the entry of the workspace at root, which no job holds.
func (p *Pipeline) newEntry(root string) *wsEntry {
	return &wsEntry{root: root, run: newWSRun(p.runLockPath(root)), editing: make(chan struct{}, 1)}
}

// Lock takes the workspace for a job, waiting until ctx ends for the job of this process that
// has it, then for another daemon's, whose lock file it tries again every runLockPoll (wait, when
// set, hears of each wait once). A lock file that cannot be opened at all is not a reason to fail
// the job: it runs serialised in this process alone.
func (r *wsRun) Lock(ctx context.Context, wait func(string)) error {
	select {
	case r.held <- struct{}{}:
	default:
		if wait != nil {
			wait(thisDaemonsJob)
		}
		select {
		case r.held <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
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
			<-r.held
			return ctx.Err()
		case <-t.C:
		}
	}
}

// TryLock takes the workspace when neither a job of this process nor another daemon's holds it.
func (r *wsRun) TryLock() bool {
	select {
	case r.held <- struct{}{}:
	default:
		return false
	}
	if r.path == "" {
		return true
	}
	unlock, ok, err := r.tryFile()
	if err == nil && !ok {
		<-r.held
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
	<-r.held
}

func (r *wsRun) tryFile() (func(), bool, error) {
	if err := os.MkdirAll(filepath.Dir(r.path), 0o700); err != nil {
		return nil, false, err
	}
	return cas.TryLockFile(r.path)
}
