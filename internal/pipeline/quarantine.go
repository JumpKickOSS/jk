package pipeline

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/quarantine"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// Codes of the quarantine's diagnostics.
const (
	codeQuarantined           = "core:test-quarantined"
	codeQuarantineUnreadable  = "core:test-quarantine-unreadable"
	codeQuarantineUnwriteable = "core:test-quarantine-unwritable"
)

// QuarantinePolicy is the workspace root's [test] quarantine (quarantine.PolicyOf).
func (p *Pipeline) QuarantinePolicy(root string) (quarantine.Policy, error) {
	e, _, err := p.workspace(root)
	if err != nil {
		return quarantine.DefaultPolicy, err
	}
	w, _ := e.current()
	return policyOf(w)
}

func policyOf(w *workspace.Workspace) (quarantine.Policy, error) {
	if w.Manifest == nil {
		return quarantine.DefaultPolicy, nil
	}
	t, ok := w.Manifest.Table("test")
	if !ok {
		return quarantine.DefaultPolicy, nil
	}
	m, _ := t.Value.(map[string]any)
	return quarantine.PolicyOf(m["quarantine"])
}

// selectQuarantined turns a selection's Quarantined into the containers the quarantine holds
// (and the members, where every entry names one): a pack only ever sees containers. A workspace
// with nothing in quarantine is refused, since running every test instead answers another question.
func selectQuarantined(root string, t *protocol.TestSelection) error {
	if t == nil || !t.Quarantined {
		return nil
	}
	q, err := quarantine.Read(root)
	if err != nil {
		return err
	}
	if len(q.Entries) == 0 {
		return errors.New("--quarantined: nothing is in quarantine (" + quarantine.File + ")")
	}
	members := true
	for _, e := range q.Entries {
		if !slices.Contains(t.Containers, e.Container) {
			t.Containers = append(t.Containers, e.Container)
		}
		if e.Member == "" {
			members = false
		}
	}
	if members {
		for _, e := range q.Entries {
			if !slices.Contains(t.OnlyMembers, e.Member) {
				t.OnlyMembers = append(t.OnlyMembers, e.Member)
			}
		}
	}
	t.Quarantined = false
	return nil
}

// quarantineHolds is the executor's Quarantined over the workspace's file as the job starts. A
// file that cannot be read holds nothing (its failures fail the run), and says so.
func (r *run) quarantineHolds(root string, held *secrets.Set) func(member, container string) bool {
	q, err := quarantine.Read(root)
	if err != nil {
		r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: codeQuarantineUnreadable,
			Message: err.Error() + "; quarantined tests' failures fail this run"})
		return nil
	}
	if len(q.Entries) == 0 {
		return nil
	}
	return maskedHolds(q, held)
}

// maskedHolds is q's Holds for the names a run reports, in which what held holds secret is masked: a
// class with a password's word in its name is held under the name the file writes out.
func maskedHolds(q quarantine.Quarantine, held *secrets.Set) func(member, container string) bool {
	return func(member, container string) bool {
		if !strings.Contains(container, secrets.Mask) {
			return q.Holds(member, container)
		}
		return slices.ContainsFunc(q.Entries, func(e quarantine.Entry) bool {
			e.Container = held.String(e.Container)
			return e.Holds(member, container)
		})
	}
}

// ShownTests is how the runs of the workspace at root spell a test's name: what the workspace declares
// secret, in jkd's own environment and its .env files, is masked in it.
func (p *Pipeline) ShownTests(root string) quarantine.Shown {
	set := p.cfg.Held.Part()
	if e, _, err := p.workspace(root); err == nil {
		if w, _ := e.current(); w != nil {
			set.Add(p.declaredSecrets(w, "", newJobEnv(nil, p.cfg.Env()).lookup))
		}
	}
	return set.String
}

// quarantineFlaky quarantines each container that passed on a re-run in this run and has now
// done so as often as the policy says in its window since its last release, and says so.
//
// What it says is said at the job's level: the member's own lines are settled by now, and a line of its
// would reach nobody.
func (r *run) quarantineFlaky(w *workspace.Workspace, j *journal.Journal, reruns []pack.TestRerun, held *secrets.Set, today time.Time) {
	if len(reruns) == 0 {
		return
	}
	pol, err := policyOf(w)
	if err != nil {
		r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: codeQuarantineUnreadable, Message: err.Error()})
	}
	if pol.Off() {
		return
	}
	q, err := quarantine.Read(w.Root)
	if err != nil {
		q = quarantine.Quarantine{} // said as the job started (quarantineHolds)
	}
	holds := maskedHolds(q, held)
	for _, rr := range reruns {
		// This run's mark is not in the history yet: the journal appends it as the job settles.
		marks := j.TestMarks(w.Root, rr.Member, rr.Container) + string(rune(journal.MarkPassedOnRerun))
		passes, counted := journal.RerunPasses(marks, pol.Runs)
		if passes < pol.Flakes {
			continue
		}
		reason := fmt.Sprintf("passed on a re-run with nothing changed %d of its last %d runs", passes, counted)
		if strings.Contains(rr.Container, secrets.Mask) {
			if holds(rr.Member, rr.Container) {
				continue // by hand
			}
			r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: codeQuarantineUnwriteable,
				Message: fmt.Sprintf("%s not quarantined, though it %s: its name holds the value of a secret; quarantine it by hand, under its own name, in %s", rr.Container, reason, quarantine.File)})
			continue
		}
		added, err := quarantine.Add(w.Root, rr.Member, rr.Container, reason, today)
		if err != nil {
			r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: codeQuarantineUnwriteable,
				Message: fmt.Sprintf("%s not quarantined: %v", rr.Container, err)})
			continue
		}
		if added {
			r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: codeQuarantined,
				Message: fmt.Sprintf("quarantined %s: %s (%s; jk flaky release %s once it is fixed)", rr.Container, reason, quarantine.File, rr.Container)})
		}
	}
}
