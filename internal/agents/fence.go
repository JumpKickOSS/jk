package agents

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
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

// factError is a file a step leaves on purpose, said as a fact (a job's info line; jk agents'
// note): not a failure of the regeneration.
type factError struct{ fact string }

func (e *factError) Error() string { return e.fact }

// BusyFact is what a job says when another jk kept the same root's regeneration past the wait.
const BusyFact = "another jk is rewriting the agent wiring here; the next job finds the form it wrote"

// regenerationWait bounds the wait for another holder of a root's regeneration lock, and
// regenerationPoll is how often it is tried meanwhile. A holder keeps it for the milliseconds a
// regeneration takes, so the wait is that long where two jks meet in one root, and none elsewhere.
var (
	regenerationWait = 2 * time.Second
	regenerationPoll = 10 * time.Millisecond
)

// lockRegeneration takes the machine-wide lock on regenerating root's wiring: ok is false when
// another holder (any jk, any home) kept it past regenerationWait. The lock is a file in the
// machine's temporary directory named by a digest of root's real path: never a file in the
// project, and never under a jk home, since two jks of two forms have two homes. A lock that
// cannot be taken for another reason (a temporary directory jk cannot write) is no lock: the
// guards still hold.
func lockRegeneration(root string) (unlock func(), ok bool) {
	sum := sha256.Sum256([]byte(osfile.RealPath(root)))
	path := filepath.Join(os.TempDir(), "jk-wiring-"+hex.EncodeToString(sum[:12])+".lock")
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

// regenGuard is a job's regeneration's guard. AGENTS.md is written first, and only over a
// well-formed marker of an older form (one of this form is another job's doing: nothing to do);
// every other file after it, and only while the marker is the one it wrote, of this form.
func regenGuard(root string) func(string) error {
	guide := filepath.Join(root, GuideFile)
	return func(path string) error {
		m := ReadMarker(root)
		switch {
		case m.Form > release.Form:
			return &leftError{NewerFact(m.Form)}
		case !m.Wired:
			return &leftError{GuideFile + "'s markers were taken out meanwhile, and jk leaves the wiring as it is"}
		case m.Fault != "":
			return &leftError{m.Fault}
		case path == guide && m.Form == release.Form:
			return &leftError{}
		case path != guide && m.Form != release.Form:
			return &leftError{fmt.Sprintf("%s is at form %d meanwhile, and jk leaves the wiring as it is", GuideFile, m.Form)}
		}
		return nil
	}
}

// refreshGuard is the post-build refresh's guard: only a well-formed section of this jk's form.
func refreshGuard(root string) func(string) error {
	return func(string) error {
		if m := ReadMarker(root); !m.Wired || m.Fault != "" || m.Form != release.Form {
			return &leftError{}
		}
		return nil
	}
}
