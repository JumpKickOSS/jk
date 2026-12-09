package tui

import "jumpkick.build/jk/protocol"

// The human gate (AGENTS.md, "Output: three audiences"). A person at a terminal or reading a log
// sees what the verb they ran asks of them: errors, warnings, notices and result notes (the verb's
// answer), and on a run that did not succeed its network notes (a registry that rate-limited the
// machine). Info diagnostics and operational notes are for -v. The agent channels (-O jsonl, the
// details transcript, jk-results.md) keep every one whatever the flags; this gate is the human
// renderers' alone.

// humanSees reports whether a person sees a diagnostic of severity s: an info one only under -v.
func humanSees(s protocol.Severity, verbose bool) bool {
	return s != protocol.SeverityInfo || verbose
}

// heldNotes is what a human renderer keeps of a run's notes until it settles.
type heldNotes struct {
	network []string // shown when the run did not succeed
}

// note sorts n: the lines to print above the settle line now (a result note, every note under -v),
// or none, holding a network note for the settle to decide.
func (h *heldNotes) note(n *protocol.Note, verbose bool) []string {
	switch {
	case verbose || n.Kind == protocol.NoteResult:
		return []string{n.Text}
	case n.Kind == protocol.NoteNetwork:
		h.network = append(h.network, n.Text)
	}
	return nil
}

// settle is the held lines a person sees once the run settled with outcome: the network notes
// when it did not succeed.
func (h *heldNotes) settle(outcome *protocol.JobOutcome) []string {
	if outcome == nil || outcome.Status == protocol.JobSucceeded || outcome.Status == protocol.JobDetached {
		return nil
	}
	return h.network
}
