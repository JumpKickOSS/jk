package tui

import "jumpkick.build/jk/internal/term"

// HintBudget is the columns a hint line may take, its indent and label included: it sits under a
// settle line and must not wrap on an 80-column terminal.
const HintBudget = 78

// hintLabel leads every hint.
const hintLabel = "note: "

// Hint is a note under a command's settle line, the one form every verb prints them in: an
// indent, a dim "note:" and the text. Copy a verb prints as a hint is kept within HintBudget
// (HintFits, enforced by the tests of the texts); a longer fact belongs to the docs or the agent
// channel, not a person's terminal.
func Hint(t Theme, text string) string {
	return "  " + t.Dim(hintLabel) + text
}

// HintFits reports whether text as a hint is within HintBudget columns.
func HintFits(text string) bool {
	return term.Columns("  "+hintLabel+text) <= HintBudget
}
