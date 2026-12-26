package agents

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/release"
)

// The guards on a write of a project's wiring (docs/design/project-form.md): each reads the
// AGENTS.md marker again right before the write lands, so what another jk wrote meanwhile decides.

// leftError is a write left on purpose: fact is what a job says at info level ("" for nothing to
// say: the wiring reached this form meanwhile, another job's doing).
type leftError struct{ fact string }

// LeftByForm marks the error as one about the wiring's form (a refusal of jk agents: core:form).
func (e *leftError) LeftByForm() {}

func (e *leftError) Error() string {
	if e.fact == "" {
		return GuideFile + " is at this jk's form already"
	}
	return e.fact
}

// NewerFact is what a job says, as a fact, of a wiring of a newer form it leaves as it is.
func NewerFact(form int) string {
	return fmt.Sprintf("%s is at form %d, newer than this jk's (%d), and jk leaves the wiring as it is", GuideFile, form, release.Form)
}

// WrittenFact is what a job says, as a fact, of the files it wrote or removed before a write failed:
// they are this jk's form as they are, and the marker, which it did not reach, keeps the older form.
func WrittenFact(files []string) string {
	return fmt.Sprintf("jk changed %s (wrote or removed) before the write that failed; they are this jk's form as they are, and the next job does the rest", strings.Join(files, ", "))
}

// BusyFact is what a job says when another jk kept the same root's regeneration past the wait.
const BusyFact = "another jk is rewriting the agent wiring here; the next job finds the form it wrote"

// regenerationWait bounds the wait for another holder of a root's regeneration lock, and
// regenerationPoll is how often it is tried meanwhile. A holder keeps it for the milliseconds a
// regeneration takes, so the wait is that long where two jks meet in one root, and none elsewhere.
var (
	regenerationWait = 2 * time.Second
	regenerationPoll = 10 * time.Millisecond
)

// lockAt is where the regeneration locks are kept (SetLockDir), nil for the machine's temporary
// directory.
var lockAt atomic.Pointer[string]

func lockDir() string {
	if d := lockAt.Load(); d != nil {
		return *d
	}
	return os.TempDir()
}

// SetLockDir keeps the regeneration locks in dir from now on, "" for the machine's temporary
// directory: tests keep theirs under their own temporary directory.
func SetLockDir(dir string) {
	if dir == "" {
		lockAt.Store(nil)
		return
	}
	lockAt.Store(&dir)
}

// LockRegeneration takes the machine-wide lock on regenerating root's wiring: ok is false when
// another holder (any jk, any home) kept it past regenerationWait. The lock is a file in the
// machine's temporary directory named by a digest of root's real path: never a file in the
// project, and never under a jk home, since two jks of two forms have two homes. A lock that
// cannot be taken for another reason (a temporary directory jk cannot write) is no lock: the
// guards still hold.
func LockRegeneration(root string) (unlock func(), ok bool) {
	sum := sha256.Sum256([]byte(osfile.RealPath(root)))
	path := filepath.Join(lockDir(), lockPrefix+hex.EncodeToString(sum[:12])+lockSuffix)
	sweepLocks(lockDir(), time.Now())
	deadline := time.Now().Add(regenerationWait)
	for {
		unlock, ok, err := cas.TryLockFile(path)
		switch {
		case err != nil:
			return func() {}, true
		case ok:
			return unlock, true
		case time.Now().After(deadline):
			return nil, false
		}
		time.Sleep(regenerationPoll)
	}
}

const (
	lockPrefix = "jk-wiring-"
	lockSuffix = ".lock"
)

// Each regenerated root leaves its lock file behind (removing it on unlock would race a process
// that opened it meanwhile), so a regeneration sweeps the others: a lock file older than
// sweepAge that no process holds is removed (cas.RemoveLockFile, sound against any locker), at
// most sweepMax a sweep and one sweep a process per sweepEvery, so it costs a job nothing it
// would notice.
var (
	sweepAge   = 24 * time.Hour
	sweepEvery = time.Hour
	sweepMax   = 64
	lastSweep  atomic.Int64 // unix nanoseconds of this process's last sweep, 0 for none
)

// sweepLocks removes from dir the regeneration lock files older than sweepAge at now that no
// process holds, unless this process swept less than sweepEvery ago.
func sweepLocks(dir string, now time.Time) {
	last := lastSweep.Load()
	if last != 0 && now.Sub(time.Unix(0, last)) < sweepEvery || !lastSweep.CompareAndSwap(last, now.UnixNano()) {
		return
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	removed := 0
	for _, e := range ents {
		name := e.Name()
		if !strings.HasPrefix(name, lockPrefix) || !strings.HasSuffix(name, lockSuffix) || !e.Type().IsRegular() {
			continue
		}
		fi, err := e.Info()
		if err != nil || now.Sub(fi.ModTime()) < sweepAge {
			continue
		}
		if ok, _ := cas.RemoveLockFile(filepath.Join(dir, name)); ok {
			if removed++; removed == sweepMax {
				return
			}
		}
	}
}

// installGuard is jk agents' guard: never over a wiring of a newer form, or of a form no jk writes.
func installGuard(root string) func(string) error {
	return func(string) error {
		switch m := ReadMarker(root); {
		case m.Form > release.Form:
			return &leftError{NewerFact(m.Form)}
		case m.Wired && m.Form < 0:
			return &leftError{m.Fault}
		}
		return nil
	}
}

// regenGuard is a job's regeneration's guard: every file is written only while the marker read
// again is the one the regeneration began from (start: well-formed, of an older form). AGENTS.md
// is written last, so a marker of this form is another job's doing (nothing to do), and any other
// change is another jk's, whose wiring is left to it. The file's path is resolved again too: one
// that leads out of the project now (a symlink put at it, or at a directory on its way, since the
// regeneration found it inside) is not written through, and stops the regeneration there.
func regenGuard(root string, start Marker) func(string) error {
	return func(file string) error {
		m := ReadMarker(root)
		switch {
		case m.Form > release.Form:
			return &leftError{NewerFact(m.Form)}
		case !m.Wired:
			return &leftError{GuideFile + "'s markers were taken out meanwhile, and jk leaves the wiring as it is"}
		case m.Fault != "":
			return &leftError{m.Fault}
		case m.Form == release.Form:
			return &leftError{}
		case m.Form != start.Form:
			return &leftError{fmt.Sprintf("%s is at form %d meanwhile, and jk leaves the wiring as it is", GuideFile, m.Form)}
		}
		if outside(root, relSlash(root, file)) {
			return errors.New("it leads outside the project through a symlink now")
		}
		return nil
	}
}

// refreshGuard is the post-build refresh's guard: only a well-formed section of this jk's form, in
// a file inside the project.
func refreshGuard(root string) func(string) error {
	return func(string) error {
		if m := ReadMarker(root); outside(root, GuideFile) || !m.Wired || m.Fault != "" || m.Form != release.Form {
			return &leftError{}
		}
		return nil
	}
}
