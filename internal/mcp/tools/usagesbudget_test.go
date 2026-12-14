package tools

import (
	"testing"

	"jumpkick.build/jk/internal/graph"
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

// A view's lead (a compile still running for the changed files) is said before the answer,
// where its completeness line is; its note after.
func TestWithNoteLeads(t *testing.T) {
	for _, c := range []struct {
		name string
		v    GraphView
		want string
	}{
		{"none", GraphView{Note: "tier exact"}, "Usages of X\nComplete: …\n\n[i] tier exact"},
		{"a lead", GraphView{Note: "tier mixed", Lead: "jkd is compiling member a"}, "jkd is compiling member a\nUsages of X\nComplete: …\n\n[i] tier mixed"},
	} {
		if got := withNote("Usages of X\nComplete: …", c.v, nil).Text; got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// A transitive usages answer follows calls for every callable, a top-level function's included.
func TestCallable(t *testing.T) {
	for k, want := range map[graph.DeclKind]bool{
		graph.KindMethod: true, graph.KindConstructor: true, graph.KindFunction: true,
		graph.KindType: false, graph.KindField: false, graph.KindVariable: false, graph.KindConstant: false,
	} {
		if callable(k) != want {
			t.Errorf("callable(%s) = %v, want %v", k, !want, want)
		}
	}
}
