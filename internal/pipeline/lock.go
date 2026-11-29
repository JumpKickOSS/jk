package pipeline

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"time"

	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// lockState is the workspace's jk-lock.toml as one job reads it: each resolving pack's stored
// section, handed back to it unread, and the mode its deps/resolve runs in.
//
// A pack whose section was produced from the manifests as they are now (the lock's recorded
// input digest for the pack matches Workspace.LockInputs) resolves frozen: the lock is the truth
// and nothing is solved. A pack whose inputs moved, or that has no section yet, resolves in lock
// mode: it keeps what still holds, solves the rest, and the job writes the new section back. A
// request to freshen the lock resolves in update mode.
type lockState struct {
	file   string
	lock   *workspace.Lock // as read; nil when there is none or it does not parse
	inputs map[string]string
	// foreign is a lock file that exists and is not jkd's (another tool's, or another version's):
	// a build never overwrites it, so the packs resolve in lock mode each time and nothing is
	// stored, until the user asks for a lock.
	foreign error
	// replace is a job that asked for the lock itself (jk lock, jk update): it writes a new lock
	// over a foreign one, as the foreign one's error tells the user to do.
	replace bool
}

func readLockState(w *workspace.Workspace, freshen bool) (*lockState, map[string]json.RawMessage, map[string]string) {
	ls := &lockState{file: filepath.Join(w.Root, workspace.LockName), inputs: w.LockInputs()}
	if l, err := readLockCached(ls.file); err == nil {
		ls.lock = l
	} else {
		ls.foreign = err
	}
	locks := map[string]json.RawMessage{}
	modes := map[string]string{}
	for pk, in := range ls.inputs {
		if pk == "core" {
			continue
		}
		switch {
		case freshen:
			modes[pk] = protocol.ResolveUpdate
		case ls.lock != nil && len(ls.lock.Packs[pk]) > 0 && ls.lock.Inputs[pk] == in:
			modes[pk] = protocol.ResolveFrozen
		default:
			modes[pk] = protocol.ResolveLock
		}
		if ls.lock != nil && len(ls.lock.Packs[pk]) > 0 {
			locks[pk] = ls.lock.Packs[pk]
		}
	}
	return ls, locks, modes
}

// write stores the sections the plan's packs answered, when any differs from what the lock holds
// or was produced from other inputs. A lock nobody changed is not rewritten.
func (ls *lockState) write(plan *pack.Plan) (bool, error) {
	if len(plan.Locks) == 0 {
		return false, nil
	}
	if ls.foreign != nil && !ls.replace {
		return false, fmt.Errorf("%s is not a lock jkd reads (%v); it is left as it is", workspace.LockName, ls.foreign)
	}
	l := ls.lock
	if ls.foreign != nil {
		l = nil // replaced whole: nothing of the foreign file is kept
	}
	if l == nil {
		l = &workspace.Lock{}
	}
	changed := false
	for pk, sec := range plan.Locks {
		if l.Packs == nil {
			l.Packs = map[string]json.RawMessage{}
		}
		if l.Inputs == nil {
			l.Inputs = map[string]string{}
		}
		if !sameJSON(l.Packs[pk], sec) || l.Inputs[pk] != ls.inputs[pk] {
			l.Packs[pk] = sec
			l.Inputs[pk] = ls.inputs[pk]
			changed = true
		}
	}
	if !changed && ls.foreign == nil {
		return false, nil
	}
	return true, workspace.WriteLock(ls.file, l)
}

func sameJSON(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// lockReads remembers the last parse of each lock file under its size and mtime: a large lock
// (or another tool's, which is parsed only to be refused) is not parsed again by every job.
var lockReads sync.Map // string -> lockRead

type lockRead struct {
	stamp fstamp.Stamp
	lock  *workspace.Lock
	err   error
}

// readLockCached is workspace.ReadLock through lockReads. The lock handed out is the caller's to
// change: its maps are copies.
func readLockCached(file string) (*workspace.Lock, error) {
	st, _, err := fstamp.Stat(file)
	if err != nil {
		return workspace.ReadLock(file)
	}
	if v, ok := lockReads.Load(file); ok {
		r := v.(lockRead)
		if r.stamp == st {
			return cloneLock(r.lock), r.err
		}
	}
	l, err := workspace.ReadLock(file)
	if !st.Racy(time.Now(), fstamp.DefaultRacyWindow) {
		lockReads.Store(file, lockRead{stamp: st, lock: l, err: err})
	} else {
		lockReads.Delete(file)
	}
	return cloneLock(l), err
}

func cloneLock(l *workspace.Lock) *workspace.Lock {
	if l == nil {
		return nil
	}
	c := *l
	c.Inputs = maps.Clone(l.Inputs)
	c.Packs = maps.Clone(l.Packs)
	c.Toolchains = slices.Clone(l.Toolchains)
	return &c
}
