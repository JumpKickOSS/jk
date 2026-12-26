package proc

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"jumpkick.build/jk/internal/cas"
)

// The child registry: a daemon that dies without stopping its children (a kill -9, a crash, an
// OOM kill) leaves their process groups running with nobody to stop them. Each daemon that calls
// TrackChildren keeps the groups it started in <dir>/<pid>-<start>, and the next one to start
// kills the groups a dead daemon left. It kills only what its own pids name: a daemon of an earlier
// boot, or of a PID namespace that is gone, left numbers that are other processes' here
// (Owner.Here). On Linux children also get a parent-death signal, so they rarely outlive the daemon
// at all; on macOS the registry is the only net. Windows needs
// neither: the daemon is in a job object of its own (holdTree), which holds every process it
// starts and their descendants, also those started without this package, and kills them when the
// daemon dies; StopTracking ends what is left before a clean exit (endTree).

// registry is the running daemon's, nil when it tracks nothing (tests, the client).
var registry atomic.Pointer[childRegistry]

type childRegistry struct {
	path string
	mu   sync.Mutex
	live map[int]string // process group id -> its leader's start (Owner.Start)
}

// TrackChildren records every process group this process starts from now on under dir, and
// first kills the groups that daemons no longer alive recorded there. lives is
// where a daemon from elsewhere holds its lock (Owner.AliveIn). It returns how many groups it
// killed. The record is removed by StopTracking. On Windows it records nothing: it puts this
// process in a job object of its own, which every process it starts from now on joins.
func TrackChildren(dir, lives string) (reaped int, err error) {
	if !groupsSupported {
		return 0, holdTree()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	reaped = reapDead(dir, lives)
	self := CurrentOwner()
	r := &childRegistry{path: filepath.Join(dir, self.FileName()), live: map[int]string{}}
	if err := r.write(); err != nil {
		return reaped, err
	}
	registry.Store(r)
	return reaped, nil
}

// StopTracking forgets this process's record: its children are stopped (a clean exit). On
// Windows it ends, and waits for, whatever this process started that is still running.
func StopTracking() {
	endTree()
	if r := registry.Swap(nil); r != nil {
		_ = os.Remove(r.path)
	}
}

func (r *childRegistry) add(pgid int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.live[pgid] = OwnerOf(pgid).Start
	_ = r.write()
}

func (r *childRegistry) remove(pgid int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.live[pgid]; !ok {
		return
	}
	delete(r.live, pgid)
	_ = r.write()
}

// write replaces the record (caller holds r.mu, or r is not shared yet). Not synced: what it
// guards against is a dead daemon, not a dead machine, which takes the children with it.
func (r *childRegistry) write() error {
	ids := make([]int, 0, len(r.live))
	for g := range r.live {
		ids = append(ids, g)
	}
	slices.Sort(ids)
	var b strings.Builder
	for _, g := range ids {
		fmt.Fprintln(&b, Owner{PID: g, Start: r.live[g]})
	}
	return cas.WriteFileAtomic(r.path, []byte(b.String()), 0o600)
}

// reapDead kills the groups recorded by daemons that are gone and removes their records.
func reapDead(dir, lives string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	killed, self := 0, CurrentOwner()
	for _, e := range entries {
		if cas.IsStagingName(e.Name()) {
			continue
		}
		o, ok := ParseOwnerName(e.Name())
		if !ok || o == self || o.AliveIn(lives) {
			continue
		}
		p := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			leader, ok := ParseOwner(strings.TrimSpace(line))
			if !ok || leader.PID <= 1 || !o.Here() {
				continue
			}
			if killLeftGroup(leader) {
				killed++
			}
		}
		_ = os.Remove(p)
	}
	return killed
}

// killLeftGroup kills what is left of the process group leader led. When
// a process with the leader's pid runs, it must be that leader (same start); when none does, the
// id cannot have been handed to a new group (the OS keeps a group's id from reuse while any
// member lives), so whatever answers to it is what the dead daemon's child left.
//
// A leader that is alive at the first look and gone at the second (reaped in between) is dead:
// only a live process that is not the recorded leader, or whose start is unknown, spares the
// group.
func killLeftGroup(leader Owner) bool {
	if ProcessAlive(leader.PID) && !leader.running() && ProcessAlive(leader.PID) {
		return false
	}
	return killGroup(leader.PID)
}

// trackStart and trackExit are Start's and wait's hooks into the registry.
func trackStart(pgid int) {
	if r := registry.Load(); r != nil {
		r.add(pgid)
	}
}

func trackExit(pgid int) {
	if r := registry.Load(); r != nil {
		r.remove(pgid)
	}
}
