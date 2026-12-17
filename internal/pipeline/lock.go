package pipeline

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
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
// request to freshen the lock resolves in update mode. jk lock never resolves frozen (relock).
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
	// packMembers is each pack's members in the workspace: a section a plan of only some of them
	// answered is not recorded as produced from the inputs as they are (write).
	packMembers map[string][]string
	// sources are the git repositories' pins this job included projects at (sourceFetch), nil
	// when it included none: write records them over the lock's of the same names.
	sources []workspace.SourcePin
}

func readLockState(w *workspace.Workspace, freshen bool) (*lockState, map[string]json.RawMessage, map[string]string) {
	ls := &lockState{file: filepath.Join(w.Root, workspace.LockName), inputs: w.LockInputs(), packMembers: map[string][]string{}}
	for _, id := range w.IDs() {
		for _, p := range w.Member(id).Packs {
			ls.packMembers[p] = append(ls.packMembers[p], id)
		}
	}
	ls.readFile()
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

// relock turns every frozen mode into lock mode: the job asked for the lock itself (jk lock), so no
// pack takes the lock as the truth because its manifests did not move. The recorded inputs cover
// the manifests only; a lock missing a row a build demands (a compiler plugin's pin, a tool's, a
// guard pack's, deleted by hand) is completed in lock
// mode, every version and digest it holds kept, and is up to date only when the pack's answer is
// the section it was given. A build still reads it frozen and names jk lock, which now fixes it.
func relock(modes map[string]string) {
	for pk, mode := range modes {
		if mode == protocol.ResolveFrozen {
			modes[pk] = protocol.ResolveLock
		}
	}
}

// readFile reads the lock file into ls: this jk's lock, or the foreign file's error.
func (ls *lockState) readFile() {
	if l, err := readLockCached(ls.file); err == nil {
		ls.lock = l
	} else {
		ls.foreign = err
	}
}

// write stores the sections the plan's packs answered, when any differs from what the lock holds
// or was produced from other inputs. A lock nobody changed is not rewritten.
func (ls *lockState) write(plan *pack.Plan) (bool, error) {
	srcs, srcsMoved := ls.sourcePins(plan)
	if len(plan.Locks) == 0 && !srcsMoved {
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
	if srcsMoved {
		l.Sources, changed = srcs, true
	}
	for pk, sec := range plan.Locks {
		if l.Packs == nil {
			l.Packs = map[string]json.RawMessage{}
		}
		if l.Inputs == nil {
			l.Inputs = map[string]string{}
		}
		in := ls.inputs[pk]
		if !ls.covers(pk, plan) && l.Inputs[pk] != in {
			// A plan of some of the pack's members (jk build -m) answered for those alone: the
			// others are absent from the section, or as an older resolve left them. Recorded as
			// fresh, the next build of the whole workspace would read it frozen and refuse every
			// member it lacks; unrecorded, that build resolves in lock mode and records it whole.
			in = ""
		}
		if !sameJSON(l.Packs[pk], sec) || l.Inputs[pk] != in {
			l.Packs[pk] = sec
			if in == "" {
				delete(l.Inputs, pk)
			} else {
				l.Inputs[pk] = in
			}
			changed = true
		}
	}
	if !changed && ls.foreign == nil {
		return false, nil
	}
	return true, workspace.WriteLock(ls.file, l)
}

// sourcePins is the [[source]] rows the lock is to hold after the job, and whether they differ
// from its own: the job's pins over the lock's, or, when jk lock or jk update planned every member
// (replace), the job's pins alone, so a git dependency no member names any more leaves the lock.
func (ls *lockState) sourcePins(plan *pack.Plan) ([]workspace.SourcePin, bool) {
	var held []workspace.SourcePin
	if ls.lock != nil && ls.foreign == nil {
		held = ls.lock.Sources
	}
	base := held
	if ls.replace && ls.coversAll(plan) {
		base = nil
	}
	out := mergeSources(base, ls.sources)
	return out, !slices.Equal(out, held)
}

// coversAll reports whether plan planned every member of every pack that answered a section.
func (ls *lockState) coversAll(plan *pack.Plan) bool {
	for pk := range plan.Locks {
		if !ls.covers(pk, plan) {
			return false
		}
	}
	return true
}

// mergeSources is held with each pin of got in place of held's pin of the same name, in name
// order. A build keeps a pin no member of its plan asked for (another member's, under -m).
func mergeSources(held, got []workspace.SourcePin) []workspace.SourcePin {
	out := slices.Clone(held)
	for _, p := range got {
		i := slices.IndexFunc(out, func(h workspace.SourcePin) bool { return h.Name == p.Name })
		if i >= 0 {
			out[i] = p
		} else {
			out = append(out, p)
		}
	}
	slices.SortStableFunc(out, func(a, b workspace.SourcePin) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// covers reports whether plan planned every member of pack pk the workspace has (true when the
// workspace's members are not known, as in a test's lockState).
func (ls *lockState) covers(pk string, plan *pack.Plan) bool {
	ids, ok := ls.packMembers[pk]
	if !ok {
		return true
	}
	for _, id := range ids {
		if _, ok := plan.Members[id]; !ok {
			return false
		}
	}
	return true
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
	if !st.RacyNow(time.Now()) {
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
