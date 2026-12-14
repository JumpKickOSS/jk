package tools

import (
	"testing"

	"jumpkick.build/jk/internal/mcp"
)

// A transitive usages answer's default budget is transitiveTokenBudget (its main sources'
// callers alone took ~3,000 tokens on commons-lang); a direct one's stays the default; a named
// budget wins either way.
func TestUsagesBudget(t *testing.T) {
	for _, c := range []struct {
		name string
		args map[string]any
		want int
	}{
		{"direct", map[string]any{}, defaultTokenBudget},
		{"transitive", map[string]any{"transitive": true}, transitiveTokenBudget},
		{"transitive, named", map[string]any{"transitive": true, "token_budget": 1500}, 1500},
		{"direct, named", map[string]any{"token_budget": 6000}, 6000},
	} {
		if got := usagesBudget(&mcp.Call{Args: c.args}); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}
