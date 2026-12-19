package pipeline

import (
	"context"
	"fmt"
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
// rewrote, relative to the root.
func formNotice(version string, files []string) protocol.Diagnostic {
	return protocol.Diagnostic{Severity: protocol.SeverityNotice, Code: FormCode,
		Message: release.MovedNotice(files, version)}
}

// Rewire regenerates the agent wiring of root (agents.Regenerate, with the texts jkd's tool set
// and packs write), and is the files it rewrote, relative to root, slash-separated.
type Rewire func(ctx context.Context, root string) ([]string, error)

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

// rewireAt regenerates root's wiring when it is of an older form than this jk's, and is the files
// it rewrote; nothing for a root with no wiring of jk's, or one of this form. It waits for the
// front's Rewire (a job can arrive before the front started); none in time is an error.
func (p *Pipeline) rewireAt(ctx context.Context, root string) ([]string, error) {
	if form, wired := agents.ReadGuideForm(root); !wired || form >= release.Form {
		return nil, nil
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
			return nil, fmt.Errorf("the agent wiring's regeneration is not served by this jkd")
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		p.mu.Lock()
		rw = p.rewire
		p.mu.Unlock()
	}
	return rw(ctx, root)
}

// settleLock writes the lock of a plan (lockState.write), and, where move is asked and the project
// is not at this jk's form and may be written (lockState.needsForm, mayWrite), brings it there:
// the wiring is regenerated first (a file it cannot write leaves both as they are, with one
// warning naming it), then the lock is written with this jk's form line, and one notice line
// names every file. A root with no lock and no jk.toml (lockState.wiringAlone) has its wiring's
// marker for its record: an older wiring there is regenerated alone, on the same notice line, and
// no lock is made to carry the form. wroteLock says a lock was written that is no form move (a
// first lock, or moved sections). It reports whether the lock was written.
func (p *Pipeline) settleLock(ctx context.Context, root string, ls *lockState, plan *pack.Plan, move bool, diag func(protocol.Diagnostic), wroteLock func()) bool {
	alone := move && ls.wiringAlone() && ls.mayWrite()
	move = move && ls.needsForm() && ls.mayWrite()
	var wiring []string
	if move || alone {
		files, err := p.rewireAt(ctx, root)
		if err != nil {
			diag(protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: FormCode,
				Message: rewireFailed(err)})
			move = false
		}
		wiring = files
	}
	regenerated := move && ls.exists
	wrote, err := ls.write(plan, move)
	if err != nil {
		diag(protocol.Diagnostic{Severity: protocol.SeverityWarning, Message: "the lock was not written: " + err.Error(), Code: "core:lock"})
	}
	files := wiring
	if wrote && regenerated {
		files = append([]string{workspace.LockName}, wiring...)
	} else if wrote {
		wroteLock()
	}
	if len(files) > 0 {
		diag(formNotice(p.cfg.Version, files))
	}
	return wrote
}

// rewireFailed is the warning of a job that could not rewrite the wiring (a read-only AGENTS.md):
// neither the lock nor the wiring moved. Every job says it until the person acts on it.
func rewireFailed(err error) string {
	return fmt.Sprintf("%v: the form stays", err)
}
