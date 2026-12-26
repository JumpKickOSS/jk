package tools

import "jumpkick.build/jk/internal/mcp"

// Repeated argument wordings: an agent that learns one phrasing must not meet
// a second for the same argument.
const (
	workspaceRoot  = "Project/workspace root (jk.toml): absolute, ~/…, or relative to the bound one"
	projectRoot    = "Project root (jk.toml): absolute, ~/…, or relative to the bound one"
	boundRoot      = "Project root (default: bound dir)"
	checkoutFilter = "Checkout filter (default: bound dir)"
	goalArg        = "goal"
)

// goal is the argument naming the task a call serves, on the tools that start
// work. Required in the schema so an agent passes it, but a call without it
// is never refused ([mcp.Schema.Soft]).
func goal() mcp.Schema {
	return mcp.String("the task in under eight words, the same until it changes")
}

// withGoal is props with goal first, required with the names given.
func withGoal(props []mcp.Prop, required ...string) mcp.Schema {
	all := append([]mcp.Prop{mcp.P(goalArg, goal())}, props...)
	s := mcp.ObjectOf(all, append([]string{goalArg}, required...)...)
	s.Soft = []string{goalArg}
	return s
}

func dirOnly(description string) mcp.Schema {
	return mcp.ObjectOf([]mcp.Prop{mcp.P("dir", mcp.String(description))})
}
