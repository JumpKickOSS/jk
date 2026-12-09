package main

import (
	"testing"

	"jumpkick.build/jk/internal/tui"
)

// The copy cmd/jk prints as hints fits one.
func TestHintCopyFits(t *testing.T) {
	for _, n := range []string{importNotice, "JK_GITHUB_TOKEN wins over the stored token while set",
		"2 packs model this workspace; printing the java pack's", flakyLegend, statsPricing, tasksHint, wrapperHint,
		"answer one: `jk decide <id> --accept` or `--decline`", "only the newest 500 runs were read",
		"budget 4096.0 MiB (JK_MAX_CACHE_SIZE_GB), last pruned 2026-12-08 15:04",
		"pid 123456 runs outside the service; `jk daemon restart` hands it over",
		"caches kept: the next build restores what is still current"} {
		if !tui.HintFits(n) {
			t.Errorf("%q does not fit a hint of %d columns", n, tui.HintBudget)
		}
	}
}
