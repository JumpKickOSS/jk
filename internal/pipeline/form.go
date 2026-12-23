package pipeline

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// The project's form on the job's side (docs/design/project-form.md): settleLock is the one place
// a lock is written for a job or the IDE sync, and the one place a project is brought to this jk's
// form, the lock's form line and the agent wiring beside it together, or neither.

// FormCode is the code of a form move's notice, its warnings and its refusals' diagnostics.
const FormCode = release.FormCode

// formNotice is the one line a job says when it brought a project to this jk's form: the files it
// rewrote, relative to the root, and what it took out of the files it no longer writes or left there.
func formNotice(version string, files []string, w Rewired) protocol.Diagnostic {
	return protocol.Diagnostic{Severity: protocol.SeverityNotice, Code: FormCode,
		Message: release.MovedNotice(files, agents.RetiredNames(w.Retired), w.Left, version)}
}

// Rewired is what a regeneration of the agent wiring did: the files it rewrote (relative to the
// root, slash-separated), what it took out of the files its list named that this jk no longer
// writes (Retired) and the ones it left there as a person edited them (Left), and the facts of what
// it left on purpose (agents.Result.Facts), which a job says at info level.
type Rewired struct {
	Files   []string
	Retired []agents.FileChange
	Left    []string
	Facts   []string
	// Wrote is every file it changed, set too when it stopped at an error.
	Wrote []protocol.FileWrite
}

// Rewire regenerates the agent wiring of root (agents.Regenerate, with the texts jkd's tool set
// and packs write).
type Rewire func(ctx context.Context, root string) (Rewired, error)

// SetRewire installs the wiring's regeneration, which jkd's front serves (the agent texts are its
// tool set's). A job that needs it before the front installed it waits for it (rewireWait).
func (p *Pipeline) SetRewire(r Rewire) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rewire = r
	if p.rewireSet != nil {
		close(p.rewireSet)
		p.rewireSet = nil
	}
}

// rewireWait bounds how long a job waits for the front to install Rewire.
const rewireWait = 30 * time.Second

// rewireAt regenerates root's wiring when it is a well-formed one of an older form than this
// jk's (agents.Marker.Older), and is what it did (Rewired); nothing
// for a root with no wiring of jk's, or one of this form. Markers that are not one pair, a form it
// does not read, or a newer one are left, each a fact. It waits for the front's Rewire (a job can
// arrive before the front started); none in time is an error.
func (p *Pipeline) rewireAt(ctx context.Context, root string) (Rewired, error) {
	switch m := agents.ReadMarker(root); {
	case !m.Wired:
		return Rewired{}, nil
	case m.Fault != "":
		return Rewired{Facts: []string{m.Fault}}, nil
	case m.Form > release.Form:
		return Rewired{Facts: []string{agents.NewerFact(m.Form)}}, nil
	case !m.Older():
		return Rewired{}, nil
	}
	p.mu.Lock()
	rw := p.rewire
	if rw == nil && p.rewireSet == nil {
		p.rewireSet = make(chan struct{})
	}
	set := p.rewireSet
	p.mu.Unlock()
	if rw == nil {
		t := time.NewTimer(rewireWait)
		defer t.Stop()
		select {
		case <-set:
		case <-t.C:
			return Rewired{}, fmt.Errorf("the agent wiring's regeneration is not served by this jkd")
		case <-ctx.Done():
			return Rewired{}, ctx.Err()
		}
		p.mu.Lock()
		rw = p.rewire
		p.mu.Unlock()
	}
	return rw(ctx, root)
}

// settleLock writes the lock of a plan (lockState.write), and, where move is asked and the project
// is not at this jk's form and may be written (lockState.needsForm, mayWrite), brings it there:
// the wiring is regenerated first (a file it cannot read, edit or write leaves the marker and the
// lock's form line as they are, with a warning naming it the first time (rewireWarning) and no
// notice), then the lock is written with this jk's form line, and one notice line
// names every file. A root with no lock and no jk.toml (lockState.wiringAlone) has its wiring's
// marker for its record: an older wiring there is regenerated alone, on the same notice line, and
// no lock is made to carry the form. wroteLock says a lock was written that is no form move (a
// first lock, or moved sections). A lock the job may not write is a warning (errLockHeld;
// a job that ships ended before this). A lock written over one nothing read is said
// (replacedWarning). It reports whether the lock was written, and as err why jk lock (explicit)
// did not write the one it was run for, which the job fails with; any other job goes on.
func (p *Pipeline) settleLock(ctx context.Context, root string, ls *lockState, plan *pack.Plan, move bool, diag func(protocol.Diagnostic), wroteLock func()) (bool, error) {
	alone := move && ls.wiringAlone() && ls.mayWrite()
	move = move && ls.needsForm() && ls.mayWrite()
	var wiring []string
	var rw Rewired
	var stopped string // why the wiring, and so the form, did not move, as jk lock's error says it
	if move || alone {
		w, err := p.rewireAt(ctx, root)
		ls.wrote = append(ls.wrote, w.Wrote...)
		files := w.Files
		for _, f := range w.Facts {
			diag(protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: FormCode, Message: f})
		}
		if err != nil {
			// The marker, written last, was not reached: no file is named, as none is the form's
			// yet (the facts above say what was written for agents).
			stopped = rewireFailed(err, "run jk lock")
			if !ls.explicit || !ls.stale { // else no lock is written, and jk lock's error says why
				msg := rewireFailed(err, "build")
				diag(protocol.Diagnostic{Severity: p.rewireWarning(root, msg), Code: FormCode, Message: msg})
			}
			move, alone = false, false
			files = nil
		} else if agents.ReadMarker(root).Older() {
			// The one rule for the lock's form line: it is written only where, after the
			// regeneration, the marker beside it is not of an older form (at this one, or none of
			// jk's, or one jk leaves as it is: not one pair, a form that is not a number). One that
			// left it older, whatever its reason (another jk held the root past the wait, an
			// AGENTS.md linking outside), moved nothing: no form line, no notice, and the next job
			// tries again.
			move, alone = false, false
			files = nil
			stopped = strings.Join(append(w.Facts, "the agent wiring in "+agents.GuideFile+" stays at an older form"), "; ") + ": run jk agents, then jk lock"
		} else {
			p.rewireWarned.Delete(root) // a later stop is news again
			rw = w
		}
		wiring = files
	}
	regenerated := move && ls.exists
	// A first lock a pack wrote where no jk.toml asks for one (a native project alone) is written at this
	// form in the same job: one job, one notice, never a lock without its form line to move next.
	// So is the first lock of a job that uploads, which moves no form: it is made at this one, unless
	// the wiring beside it is of an older form, which the lock's line would vouch for.
	first := ls.ships && !ls.exists && ls.mayWrite() && len(plan.Locks)+len(ls.sources) > 0 && !agents.ReadMarker(root).Older()
	wrote, err := ls.write(plan, move || alone || first)
	if ls.explicit && (err != nil || !wrote && ls.unread()) {
		if err != nil && (stopped == "" || !ls.stale) {
			stopped = err.Error()
		}
		return false, fmt.Errorf("%s was not written: %s", workspace.LockName, stopped)
	}
	if err != nil {
		msg := "the lock was not written: " + err.Error()
		if held := (errLockHeld{}); errors.As(err, &held) {
			msg = held.Error()
		}
		diag(protocol.Diagnostic{Severity: protocol.SeverityWarning, Message: msg, Code: LockCode})
	}
	if d := ls.replacedWarning(plan); d != nil && wrote && err == nil {
		diag(*d)
	}
	files := wiring
	if wrote && regenerated {
		files = append([]string{workspace.LockName}, wiring...)
	} else if wrote {
		wroteLock()
	}
	if len(files) > 0 {
		diag(formNotice(p.cfg.Version, files, rw))
	}
	return wrote, nil
}

// rewireFailed is the warning of a job that could not rewrite the wiring (a read-only AGENTS.md):
// neither the lock nor the wiring moved. It ends with what to do, then what to run (next): the job
// after it moves the form once the file is fixed.
func rewireFailed(err error, next string) string {
	// One line per file that stopped it, each with the one ending; "; edit it by hand" (a file's
	// own remedy, for jk agents' note) is what the ending says.
	lines := strings.Split(err.Error(), "\n")
	for i, l := range lines {
		if strings.HasSuffix(l, ", then build") {
			lines[i] = strings.TrimSuffix(l, "build") + next // its own remedy says what to do
			continue
		}
		lines[i] = strings.TrimSuffix(l, "; edit it by hand") + ": fix it, then " + next
	}
	return strings.Join(lines, "\n")
}

// rewireWarning is the severity of a stopped regeneration's message for root, gated as the
// updates-off notice is (offNotice): a warning the first time this daemon says it for root, or when
// what stopped it changed (another file, another cause); info after it, so a person hears it once
// and the agents' channels (-O jsonl, the details) every time. A regeneration that ran clears it.
func (p *Pipeline) rewireWarning(root, msg string) protocol.Severity {
	if prev, told := p.rewireWarned.Swap(root, msg); told && prev == msg {
		return protocol.SeverityInfo
	}
	return protocol.SeverityWarning
}
