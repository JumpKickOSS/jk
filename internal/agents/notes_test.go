package agents

import (
	"fmt"
	"testing"

	"jumpkick.build/jk/internal/tui"
)

// Every note a setup adds is printed as a hint under jk new's and jk agents' settle line, and fits
// one: the long facts (which verbs always ask, how a host trusts a project) are in
// docs/user/agents.md and the files jk writes.
func TestNotesFitAHint(t *testing.T) {
	for _, n := range []string{TrustNote, AllowNote, CodexTrustNote, ClaudeUserNote,
		fmt.Sprintf(GlobalNote, "Copilot CLI"), fmt.Sprintf(GlobalNote, "Windsurf"), fmt.Sprintf(GlobalNote, "Cline")} {
		if !tui.HintFits(n) {
			t.Errorf("%q does not fit a hint of %d columns", n, tui.HintBudget)
		}
	}
}
