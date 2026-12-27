package tools

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/mcp"
)

const depsDescription = "Add, remove, or pin packages (name[@version]) in jk.toml, then relock; action=lock only relocks. preview=true does not write."

// whyLines caps a why answer, as the earlier server did (WhyLines.MAX_LINES).
const whyLines = 5

// graphLines caps a graph answer: the earlier graph tool's 200 nodes.
const graphLines = 200

// lockArgs are the arguments a relock after an edit passes on to its job.
var lockArgs = []string{goalArg, "dir", "wait", "timeout_s"}

func (s *Set) depsTool() mcp.Tool {
	props := []mcp.Prop{
		mcp.P("action", mcp.OneOf("add", "remove", "pin", "lock")),
		mcp.P("packages", mcp.Strings()),
		mcp.P("scope", mcp.String()),
		mcp.P("dir", mcp.String()),
		mcp.P("preview", mcp.Boolean()),
	}
	spec := mcp.Spec{Name: "deps", Description: depsDescription, Input: withGoal(props), Quiet: waitArgs()}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		action := strings.ToLower(c.Action("add"))
		if action == "lock" {
			if s.b.Jobs == nil {
				return mcp.ErrorText(unavailable("lock") + "\n"), nil
			}
			rest := map[string]any{}
			for k, v := range c.Args {
				if k != "action" {
					rest[k] = v
				}
			}
			if unknown := c.WithArgs(rest).Unknown(lockArgs...); len(unknown) > 0 {
				return mcp.Result{}, mcp.InvalidParams("deps(action=lock) does not take %s", strings.Join(unknown, ", "))
			}
			return s.runJob(ctx, c.WithArgs(rest), "lock")
		}
		if !slices.Contains([]string{"add", "remove", "pin"}, action) {
			return mcp.Result{}, mcp.InvalidParams("deps: action is add, remove, pin or lock")
		}
		dir, err := c.RequiredDir()
		if err != nil {
			return mcp.Result{}, err
		}
		if s.b.Deps == nil {
			return mcp.ErrorText(unavailable("deps") + "\n"), nil
		}
		names := packageNames(c, "packages")
		if len(names) == 0 {
			return mcp.Result{}, mcp.InvalidParams("deps: %s requires packages (name[@version])", action)
		}
		if action == "pin" {
			for _, n := range names {
				if at := strings.LastIndexByte(n, '@'); at <= 0 || at == len(n)-1 {
					return mcp.Result{}, mcp.InvalidParams("deps: pin takes name@version, not %s", n)
				}
			}
		}
		preview := c.Flag("preview")
		res, err := s.b.Deps.Edit(ctx, DepsEdit{Dir: dir, Action: action, Packages: names, Scope: c.Str("scope"),
			Preview: preview, Session: c.Label(), Goal: c.Str(goalArg)})
		if err != nil {
			return failed(err)
		}
		return s.afterEdit(ctx, c, res.Error, res.Notes, res.Changed, preview, JobSpec{LockMembers: res.Relock, Undo: res.Undo})
	}}
}

// afterEdit is the answer to a manifest edit: what it changed, then preview, or the relock's
// verdict (a lock job with lock's fields); a refusal or a failed lock is isError.
func (s *Set) afterEdit(ctx context.Context, c *mcp.Call, refusal string, notes []string, changed, preview bool, lock JobSpec) (mcp.Result, error) {
	if refusal != "" {
		return mcp.ErrorText(mcp.WithNewline(refusal)), nil
	}
	head := "unchanged"
	switch {
	case len(notes) > 0:
		head = strings.Join(notes, "\n")
	case changed:
		head = "edited jk.toml"
	}
	if preview {
		return mcp.Text(head + "\npreview\n"), nil
	}
	if !changed || s.b.Jobs == nil {
		return mcp.Text(head + "\n"), nil
	}
	rest := map[string]any{}
	for _, k := range lockArgs {
		if v, ok := c.Args[k]; ok {
			rest[k] = v
		}
	}
	lc := c.WithArgs(rest)
	spec, err := decodeJob(lc, "lock")
	if err != nil {
		return mcp.Result{}, err
	}
	spec.Update, spec.Freshen, spec.Relock, spec.LockMembers, spec.Undo = lock.Update, lock.Freshen, false, lock.LockMembers, lock.Undo
	res, err := s.runSpec(ctx, lc, spec)
	if err != nil {
		return res, err
	}
	res.Text = head + "\n" + res.Text
	if strings.HasPrefix(res.Text[len(head)+1:], "FAIL") {
		res.IsError = true
	}
	return res, nil
}

// packageNames is the list argument key, trimmed.
func packageNames(c *mcp.Call, key string) []string {
	var out []string
	for _, n := range c.List(key) {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, n)
		}
	}
	return out
}

func (s *Set) whyTool() mcp.Tool {
	spec := mcp.Spec{Name: "why", ReadOnly: true,
		Description: "Why a package is in the build at its version: the path to it and the rule that picked it.",
		Input:       mcp.ObjectOf([]mcp.Prop{mcp.P("package", mcp.String()), mcp.P("dir", mcp.String())})}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		name := strings.TrimSpace(c.Str("package"))
		if name == "" {
			return mcp.Result{}, mcp.InvalidParams("why requires arguments.package")
		}
		dir, err := c.RequiredDir()
		if err != nil {
			return mcp.Result{}, err
		}
		if s.b.Deps == nil {
			return mcp.ErrorText(unavailable("why") + "\n"), nil
		}
		text, err := s.b.Deps.Why(ctx, dir, name)
		if err != nil {
			return failed(err)
		}
		return mcp.Text(mcp.WithNewline(capLines(text, whyLines, ""))), nil
	}}
}

// capLines is text cut to max lines, the rest counted ("+N more"), then hint.
func capLines(text string, max int, hint string) string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) <= max {
		return strings.Join(lines, "\n")
	}
	more := fmt.Sprintf("+%d more", len(lines)-max+1)
	if hint != "" {
		more += ": " + hint
	}
	return strings.Join(append(lines[:max-1], more), "\n")
}

func (s *Set) outdatedTool() mcp.Tool {
	spec := mcp.Spec{Name: "outdated", ReadOnly: true,
		Description: "Dependencies with a newer version (current / compatible on its major / latest), read-only; all=true lists every row checked.",
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("dir", mcp.String()),
			mcp.P("all", mcp.Boolean("Every row, up to date included")),
		})}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		dir, err := c.RequiredDir()
		if err != nil {
			return mcp.Result{}, err
		}
		if s.b.Deps == nil {
			return mcp.ErrorText(unavailable("outdated") + "\n"), nil
		}
		data, err := s.b.Deps.Outdated(ctx, dir, c.Flag("all"))
		if err != nil {
			data = map[string]any{"error": err.Error()}
		}
		summary := fmt.Sprintf("outdated %v", data["error"])
		if rows, ok := data["rows"]; ok {
			summary = fmt.Sprintf("outdated %d", lenOf(rows))
		}
		return mcp.Structured(mcp.Envelope("outdated", objectOf(data), false, nil, ""), summary), nil
	}}
}

func (s *Set) updateTool() mcp.Tool {
	props := []mcp.Prop{
		mcp.P("dir", mcp.String()),
		mcp.P("deps", mcp.Strings("Only these packages (default: every pinned one)")),
		mcp.P("major", mcp.Boolean("Move past the major version")),
		mcp.P("apply", mcp.Boolean("Write and relock (default: preview)")),
	}
	spec := mcp.Spec{Name: "update", Description: "Move pinned dependencies to their newest version on the same major (major=true: past it), then relock; previews unless apply=true.",
		Input: withGoal(props), Quiet: waitArgs()}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		dir, err := c.RequiredDir()
		if err != nil {
			return mcp.Result{}, err
		}
		if s.b.Deps == nil {
			return mcp.ErrorText(unavailable("update") + "\n"), nil
		}
		named := packageNames(c, "deps")
		preview := !c.Flag("apply")
		plan, err := s.b.Deps.Update(ctx, DepsUpdate{Dir: dir, Packages: named, Major: c.Flag("major"), Preview: preview})
		if err != nil {
			return failed(err)
		}
		notes := plan.Notes
		if len(notes) == 0 {
			notes = []string{"every pin named is at its newest version"}
		}
		// The relock moves what was rewritten and what was named (floating selectors move on the
		// relock alone); with neither, every package.
		update := append(append([]string{}, named...), plan.Moved...)
		return s.afterEdit(ctx, c, plan.Error, notes, true, preview, JobSpec{Update: update, Freshen: true, LockMembers: plan.Relock, Undo: plan.Undo})
	}}
}

func (s *Set) graphTool() mcp.Tool {
	spec := mcp.Spec{Name: "graph", ReadOnly: true,
		Description: "Each member's dependencies as resolved, one per line; transitive=true adds what each brings.",
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("dir", mcp.String()),
			mcp.P("members", mcp.Strings()),
			mcp.P("transitive", mcp.Boolean()),
		})}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		dir, err := c.RequiredDir()
		if err != nil {
			return mcp.Result{}, err
		}
		if s.b.Deps == nil {
			return mcp.ErrorText(unavailable("graph") + "\n"), nil
		}
		lines, err := s.b.Deps.Tree(ctx, dir, c.List("members"), c.Flag("transitive"))
		if err != nil {
			return failed(err)
		}
		if len(lines) == 0 {
			return mcp.Text("no dependencies\n"), nil
		}
		return mcp.Text(mcp.WithNewline(capLines(strings.Join(lines, "\n"), graphLines, "pass members, or why(package=…) for one"))), nil
	}}
}

func lenOf(v any) int {
	switch t := v.(type) {
	case []any:
		return len(t)
	case []map[string]any:
		return len(t)
	case []string:
		return len(t)
	}
	return 0
}
