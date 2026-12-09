package tui

import (
	"strings"
	"testing"
)

// Notes and hints fit HintBudget with their indent and label; a longer text does not.
func TestHint(t *testing.T) {
	if got := Hint(Plain, "trust this folder"); got != "  note: trust this folder" {
		t.Errorf("hint %q", got)
	}
	if !HintFits(strings.Repeat("x", HintBudget-len("  note: "))) || HintFits(strings.Repeat("x", HintBudget-len("  note: ")+1)) {
		t.Error("HintFits does not stop at the budget")
	}
}
