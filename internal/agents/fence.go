package agents

import (
	"fmt"
	"path/filepath"

	"jumpkick.build/jk/internal/release"
)

// The guards on a write of a project's wiring (docs/design/project-form.md): each reads the
// AGENTS.md marker again right before the write lands, so what another jk wrote meanwhile decides.

// leftError is a write left on purpose: fact is what a job says at info level ("" for nothing to
// say: the wiring reached this form meanwhile, another job's doing).
type leftError struct{ fact string }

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

// installGuard is jk agents' guard: never over a wiring of a newer form.
func installGuard(root string) func(string) error {
	return func(string) error {
		if m := ReadMarker(root); m.Form > release.Form {
			return &leftError{NewerFact(m.Form)}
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
