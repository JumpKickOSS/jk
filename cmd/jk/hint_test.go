package main

import (
	"testing"

	"jumpkick.build/jk/internal/tui"
)

// The copy cmd/jk prints as hints fits one.
func TestHintCopyFits(t *testing.T) {
	for _, n := range []string{importNotice, "JK_GITHUB_TOKEN wins over the stored token while set",
		"2 packs model this workspace; printing the java pack's"} {
		if !tui.HintFits(n) {
			t.Errorf("%q does not fit a hint of %d columns", n, tui.HintBudget)
		}
	}
}
