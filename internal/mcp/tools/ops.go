package tools

import (
	"context"
	"errors"
	"fmt"

	"jumpkick.build/jk/internal/mcp"
)

// --- housekeeping: why steps ran, the caches, what a change reaches, health ---

// Ops is the housekeeping around a build, answered by the pipeline.
type Ops interface {
	// Explain is why each step of a run (0: the newest) ran: the keyed inputs it changed from
	// its previous run; all lists the cache hits too.
	Explain(ctx context.Context, dir string, build int64, member string, all bool) (map[string]any, error)
	// Disk measures (usage) or prunes (clean; a dry run previews) jk's caches.
	Disk(ctx context.Context, action string, olderThanDays int, dryRun bool) (map[string]any, error)
	// AffectedTests ranks the tests the uncommitted change (or the change since a revision)
	// reaches, at most limit.
	AffectedTests(ctx context.Context, dir, since string, limit int) (map[string]any, error)
	// Doctor is the health rows of jkd and, with dir, of the project.
	Doctor(ctx context.Context, dir string) (map[string]any, error)
	// Machine is the host and the environments jk can reach from it.
	Machine(ctx context.Context) (map[string]any, error)
}

const (
	affectedTestsLimit = 20
	affectedTestsMax   = 200
)

func (s *Set) opsResult(name, summary string, data map[string]any, err error) (mcp.Result, error) {
	if err != nil {
		var inv *InvalidError
		if asInvalid(err, &inv) {
			return mcp.Result{}, mcp.InvalidParams("%s", inv.Msg)
		}
		data = map[string]any{"error": err.Error()}
		summary = fmt.Sprintf("%s: %v", name, err)
	}
	return mcp.Structured(mcp.Envelope(name, objectOf(data), false, nil, ""), summary), nil
}

func (s *Set) explainTool() mcp.Tool {
	spec := mcp.Spec{Name: "explain", ReadOnly: true,
		Description: "Why each step of the last run (or build=N) ran: the inputs, environment or toolchain its key changed from its previous run.",
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("dir", mcp.String()),
			mcp.P("build", mcp.Integer("A build number (default: the newest run)")),
			mcp.P("member", mcp.String()),
			mcp.P("all", mcp.Boolean("List the cache hits too")),
		})}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if s.b.Ops == nil {
			return mcp.ErrorText(unavailable("explain") + "\n"), nil
		}
		dir, err := c.RequiredDir()
		if err != nil {
			return mcp.Result{}, err
		}
		build, _ := c.Int("build")
		data, err := s.b.Ops.Explain(ctx, dir, build, c.Str("member"), c.Flag("all"))
		summary := "explain"
		if rows, ok := data["steps"]; ok {
			summary = fmt.Sprintf("explain: %d steps ran", lenOf(rows))
		}
		return s.opsResult("explain", summary, data, err)
	}}
}

func (s *Set) diskTool() mcp.Tool {
	spec := mcp.Spec{Name: "disk",
		Description: "jk's cache and state sizes (usage), or prune the caches (clean; confirm=true to delete, else a preview).",
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("action", mcp.OneOf("usage", "clean")),
			mcp.P("olderThanDays", mcp.Integer("clean: evict action records unused this long")),
			mcp.P("confirm", mcp.Boolean()),
		})}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if s.b.Ops == nil {
			return mcp.ErrorText(unavailable("disk") + "\n"), nil
		}
		action := c.Action("usage")
		switch action {
		case "usage", "clean":
		case "nuke":
			return mcp.Result{}, mcp.InvalidParams("nuke stops the daemon this tool runs in: run `jk cache nuke` in a shell")
		default:
			return mcp.Result{}, mcp.InvalidParams("action is usage or clean")
		}
		days, _ := c.Int("olderThanDays")
		data, err := s.b.Ops.Disk(ctx, action, int(days), action == "clean" && !c.Flag("confirm"))
		return s.opsResult("disk", actionSummary("disk", action, data), data, err)
	}}
}

func (s *Set) affectedTestsTool() mcp.Tool {
	spec := mcp.Spec{Name: "affected_tests", ReadOnly: true,
		Description: "The tests the uncommitted change (or since=<rev>) reaches, nearest first, from the code graph; never runs them.",
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("dir", mcp.String()),
			mcp.P("since", mcp.String("A revision: main, HEAD~1")),
			mcp.P("limit", mcp.Integer("Max rows (default 20)")),
		})}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if s.b.Ops == nil {
			return mcp.ErrorText(unavailable("affected_tests") + "\n"), nil
		}
		dir, err := c.RequiredDir()
		if err != nil {
			return mcp.Result{}, err
		}
		data, err := s.b.Ops.AffectedTests(ctx, dir, c.Str("since"), c.Count("limit", affectedTestsLimit, 1, affectedTestsMax))
		summary := "affected_tests"
		if rows, ok := data["tests"]; ok {
			summary = fmt.Sprintf("affected_tests %d", lenOf(rows))
		}
		return s.opsResult("affected_tests", summary, data, err)
	}}
}

func (s *Set) doctorTool() mcp.Tool {
	spec := mcp.Spec{Name: "doctor", ReadOnly: true,
		Description: "Health rows: the daemon, the jk home, the harnesses, the toolchains, and the project's lock.",
		Input:       mcp.ObjectOf([]mcp.Prop{mcp.P("dir", mcp.String())})}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if s.b.Ops == nil {
			return mcp.ErrorText(unavailable("doctor") + "\n"), nil
		}
		data, err := s.b.Ops.Doctor(ctx, c.Dir())
		summary := "doctor"
		if p, ok := data["problems"]; ok {
			summary = fmt.Sprintf("doctor: %v problems", p)
		}
		return s.opsResult("doctor", summary, data, err)
	}}
}

func (s *Set) machineTool() mcp.Tool {
	spec := mcp.Spec{Name: "machine", ReadOnly: true,
		Description: "This host (OS, CPUs, memory) and the environments jk reaches from it (WSL distributions on Windows).",
		Input:       mcp.ObjectOf([]mcp.Prop{mcp.P("action", mcp.OneOf("list"))})}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if s.b.Ops == nil {
			return mcp.ErrorText(unavailable("machine") + "\n"), nil
		}
		if a := c.Action("list"); a != "list" {
			return mcp.Result{}, mcp.InvalidParams("machine lists; installing into a WSL distribution is not available in this jk")
		}
		data, err := s.b.Ops.Machine(ctx)
		return s.opsResult("machine", "machine", data, err)
	}}
}

func asInvalid(err error, target **InvalidError) bool { return errors.As(err, target) }
