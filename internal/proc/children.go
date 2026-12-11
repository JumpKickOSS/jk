package proc

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"jumpkick.build/jk/internal/cas"
)

// The child registry: a daemon that dies without stopping its children (a kill -9, a crash, an
// OOM kill) leaves their process groups running with nobody to stop them. Each daemon that calls
// TrackChildren keeps the groups it started in <dir>/<pid>-<start>, and the next one to start
// kills the groups a dead daemon left. On Linux children also get a parent-death signal, so
// they rarely outlive the daemon at all; on macOS the registry is the only net. Windows needs
// neither: the daemon is in a job object of its own (holdTree), which holds every process it
// starts and their descendants, also those started without this package, and kills them when the
// daemon dies; StopTracking ends what is left before a clean exit (endTree).

// registry is the running daemon's, nil when it tracks nothing (tests, the client).
var registry atomic.Pointer[childRegistry]

type childRegistry struct {
	path string
	mu   sync.Mutex
	live map[int]int64 // process group id -> its leader's start (Unix ms), 0 unknown
}

// TrackChildren records every process group this process starts from now on under dir, and
// first kills the groups that daemons no longer alive recorded there. It returns how many groups
// it killed. The record is removed by StopTracking. On Windows it records nothing: it puts this
// process in a job object of its own, which every process it starts from now on joins.
func TrackChildren(dir string) (reaped int, err error) {
	if !groupsSupported {
		return 0, holdTree()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	reaped = reapDead(dir)
	self := CurrentOwner()
	r := &childRegistry{path: filepath.Join(dir, ownerName(self)), live: map[int]int64{}}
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

func ownerName(o Owner) string { return fmt.Sprintf("%d-%d", o.PID, o.StartMillis) }

func parseOwnerName(name string) (Owner, bool) {
	pid, start, ok := strings.Cut(name, "-")
	p, err1 := strconv.Atoi(pid)
	s, err2 := strconv.ParseInt(start, 10, 64)
	if !ok || err1 != nil || err2 != nil || p <= 0 {
		return Owner{}, false
	}
	return Owner{PID: p, StartMillis: s}, true
}

func (r *childRegistry) add(pgid int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.live[pgid] = OwnerOf(pgid).StartMillis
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
		fmt.Fprintf(&b, "%d %d\n", g, r.live[g])
	}
	return cas.WriteFileAtomic(r.path, []byte(b.String()), 0o600)
}

// reapDead kills the groups recorded by daemons that are gone and removes their records.
func reapDead(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	killed := 0
	for _, e := range entries {
		if cas.IsStagingName(e.Name()) {
			continue
		}
		o, ok := parseOwnerName(e.Name())
		if !ok || o.PID == selfPID() || o.Alive() {
			continue
		}
		p := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			g, start, ok := strings.Cut(strings.TrimSpace(line), " ")
			pgid, err1 := strconv.Atoi(g)
			st, err2 := strconv.ParseInt(start, 10, 64)
			if !ok || err1 != nil || err2 != nil || pgid <= 1 || pgid > pidMax {
				continue
			}
			if killLeftGroup(pgid, st) {
				killed++
			}
		}
		_ = os.Remove(p)
	}
	return killed
}

// killLeftGroup kills what is left of process group pgid, whose leader started at start. When
// a process with the leader's pid runs, it must be that leader (same start); when none does, the
// id cannot have been handed to a new group (the OS keeps a group's id from reuse while any
// member lives), so whatever answers to it is what the dead daemon's child left.
//
// A leader that is alive at the first look and gone at the second (reaped in between) is dead:
// only a live process that is not the recorded leader, or whose start is unknown, spares the
// group.
func killLeftGroup(pgid int, start int64) bool {
	if ProcessAlive(pgid) {
		leader := Owner{PID: pgid, StartMillis: start}
		if !leader.running() && ProcessAlive(pgid) {
			return false
		}
	}
	return killGroup(pgid)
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
