package pipeline

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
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
	// legacy is the foreign lock when jk 0.60 or earlier wrote it, in that jk's own format: a
	// build stops on it (legacyLockStop), and jk lock hands its text to each resolving pack to
	// keep its pins (adoptLegacy).
	legacy *workspace.LegacyLockError
	// packMembers is each pack's members in the workspace: a section a plan of only some of them
	// answered is not recorded as produced from the inputs as they are (write).
	packMembers map[string][]string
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
// guard pack's: deleted by hand, or written by a jk that did not pin it yet) is completed in lock
// mode, every version and digest it holds kept, and is up to date only when the pack's answer is
// the section it was given. A build still reads it frozen and names jk lock, which now fixes it.
func relock(modes map[string]string) {
	for pk, mode := range modes {
		if mode == protocol.ResolveFrozen {
			modes[pk] = protocol.ResolveLock
		}
	}
}

// readFile reads the lock file into ls: this jk's lock, or the foreign file's error (and the old
// lock, when jk 0.60 or earlier wrote it).
func (ls *lockState) readFile() {
	if l, err := readLockCached(ls.file); err == nil {
		ls.lock = l
	} else {
		ls.foreign = err
		errors.As(err, &ls.legacy)
	}
	if ls.lock == nil && ls.legacy == nil {
		// A conversion that never finished (jkd stopped mid-way) left the old lock set aside and
		// none in its place: it is still the workspace's lock.
		if le := workspace.LegacyLock(ls.file + legacyAside); le != nil {
			le.File = ls.file
			ls.foreign, ls.legacy = le, le
		}
	}
}

// write stores the sections the plan's packs answered, when any differs from what the lock holds
// or was produced from other inputs. A lock nobody changed is not rewritten.
func (ls *lockState) write(plan *pack.Plan) (bool, error) {
	if len(plan.Locks) == 0 {
		if ls.legacy != nil && ls.replace {
			// Converting an old lock no pack of the workspace keeps anything of (a front end's,
			// whose packages its own lock file pins): it is replaced by this jk's, empty.
			return true, workspace.WriteLock(ls.file, &workspace.Lock{})
		}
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

// LegacyLockEnv, set to "read", lets a job go on over a lock of jk 0.60 or earlier as before: the
// packs read it as they can (the Java pack reads a workspace's as the source of its classpaths),
// nothing is written, and every job says so. It is for a tree that must stay buildable by the old
// jk, built here from a copy whose manifests were rewritten (jk's own tree in its tests).
const LegacyLockEnv = "JK_LEGACY_LOCK"

// legacyLockStop is why a job of verb stops before any work on the workspace's lock, or nil: a
// lock of jk 0.60 or earlier is not this jk's, and reading past it would re-resolve from scratch
// every build (a project) or never cover a new dependency (a workspace). jk lock converts it.
func (ls *lockState) legacyLockStop(verb string, getenv func(string) string) error {
	if ls.legacy == nil || verb == "lock" || getenv(LegacyLockEnv) == "read" {
		return nil
	}
	return ls.legacy
}

// legacyAside is the suffix of the old lock's name while jk lock converts it.
const legacyAside = ".old"

// setAside moves the old lock out of the packs' sight for the conversion, and returns what puts it
// back: unless the new lock was written, the old file returns to its name; once it was, the set
// aside copy is removed (version control keeps the old one).
func (ls *lockState) setAside() (func(), error) {
	aside := ls.file + legacyAside
	if _, err := os.Stat(ls.file); err == nil {
		if err := os.Rename(ls.file, aside); err != nil {
			return nil, fmt.Errorf("%s: setting the old lock aside for its conversion: %w", workspace.LockName, err)
		}
	}
	lockReads.Delete(ls.file)
	return func() {
		lockReads.Delete(ls.file)
		if l, err := workspace.ReadLock(ls.file); err == nil && l != nil {
			_ = os.Remove(aside)
			return
		}
		_ = os.Rename(aside, ls.file)
	}, nil
}

// adoptLegacy hands each resolving pack without a section of its own the old lock's text, as
// {"adopt": "<text>"} in lock mode: a pack that knows the format keeps every version and digest
// it pins as the lock's, solves only what the old lock lacks, and answers its own section, which
// the job writes over the old file. A pack that does not know it resolves as without a lock.
func (ls *lockState) adoptLegacy(locks map[string]json.RawMessage, modes map[string]string) {
	if ls.legacy == nil {
		return
	}
	sec, _ := json.Marshal(map[string]string{"adopt": string(ls.legacy.Data)})
	for pk, mode := range modes {
		if len(locks[pk]) > 0 || mode == protocol.ResolveUpdate {
			continue
		}
		locks[pk] = sec
		modes[pk] = protocol.ResolveLock
	}
}
