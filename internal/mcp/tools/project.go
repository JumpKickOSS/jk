package tools

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/mcp"
)

func (s *Set) bindTool() mcp.Tool {
	spec := mcp.Spec{Name: "bind", Description: "Set or switch the project dir later calls default to.",
		Input: mcp.ObjectOf([]mcp.Prop{mcp.P("dir", mcp.String())}, "dir")}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		dir := strings.TrimSpace(c.Str("dir"))
		if dir == "" {
			return mcp.Result{}, mcp.InvalidParams("bind requires arguments.dir")
		}
		abs, err := c.ResolveDir(dir)
		if err != nil {
			return mcp.Result{}, mcp.InvalidParams("invalid dir: %v", err)
		}
		if c.Session() == nil {
			return mcp.Result{}, mcp.InvalidParams("bind needs a connection: send the Mcp-Session-Id that initialize returned, or pass dir on each call")
		}
		c.Session().Bind(abs)
		card := s.card(ctx, abs)
		name := abs
		if n, ok := card.Get("name"); ok && n != "" {
			name = fmt.Sprint(n)
		}
		return mcp.Structured(mcp.Envelope("project", card, false, nil, "history for recent runs"), "bound "+name), nil
	}}
}

func (s *Set) projectTool() mcp.Tool {
	spec := mcp.Spec{Name: "project", ReadOnly: true, Description: "Project card (name, version, members, toolchains, last run). dir optional after bind.",
		Input: dirOnly(projectRoot)}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		dir, err := c.RequiredDir()
		if err != nil {
			return mcp.Result{}, err
		}
		if abs, err := c.ResolveDir(dir); err == nil {
			dir = abs
		}
		card := s.card(ctx, dir)
		name := dir
		if n, ok := card.Get("name"); ok && n != "" {
			name = fmt.Sprint(n)
		}
		return mcp.Structured(mcp.Envelope("project", card, false, nil, ""), name), nil
	}}
}

// card is the project card with its last run.
func (s *Set) card(ctx context.Context, dir string) mcp.Object {
	o := mcp.Obj("dir", dir)
	if s.b.Projects == nil {
		return o.With("error", unavailable("project"))
	}
	pc, err := s.b.Projects.Card(ctx, dir)
	if err != nil {
		return o.With("error", err.Error())
	}
	if pc.Name != "" {
		o = o.With("name", pc.Name)
	}
	if pc.Version != "" {
		o = o.With("version", pc.Version)
	}
	if pc.Description != "" {
		o = o.With("description", pc.Description)
	}
	if pc.ProjectID != "" {
		o = o.With("projectId", pc.ProjectID)
	}
	if len(pc.Members) > 0 {
		o = o.With("members", pc.Members)
	}
	if len(pc.Toolchains) > 0 {
		o = o.With("toolchains", pc.Toolchains)
	}
	if len(pc.Packs) > 0 {
		o = o.With("packs", pc.Packs)
	}
	o = o.With("lockStale", pc.LockStale)
	if s.b.Journal != nil {
		if run, ok, err := s.b.Journal.Find(ctx, dir, IDLatest); err == nil && ok {
			o = o.With("lastRun", summarize(run))
		}
	}
	return o
}

func (s *Set) workspaceTool() mcp.Tool {
	spec := mcp.Spec{Name: "workspace", Description: "Preview/apply workspace member add/remove. Distinct from deps.", Paths: []string{"path"},
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("action", mcp.String("add_member | remove_member")),
			mcp.P("path", mcp.String()),
			mcp.P("apply", mcp.Boolean()),
			mcp.P("dir", mcp.String()),
		})}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		dir, err := c.RequiredDir()
		if err != nil {
			return mcp.Result{}, err
		}
		p := strings.TrimSpace(c.Str("path"))
		if p == "" {
			return mcp.Result{}, mcp.InvalidParams("workspace requires path")
		}
		action := c.Action("add_member")
		if action != "add_member" && action != "remove_member" {
			return mcp.Result{}, mcp.InvalidParams("action is add_member or remove_member")
		}
		if s.b.Projects == nil {
			return mcp.ErrorText(unavailable("workspace") + "\n"), nil
		}
		apply := c.Flag("apply")
		data, err := s.b.Projects.EditMembers(ctx, MemberEdit{Dir: dir, Action: action, Path: p, Apply: apply})
		if err != nil {
			data = map[string]any{"error": err.Error()}
		}
		hint := ""
		if relock, _ := data["relock"].(bool); relock {
			hint = "deps(action=lock) relocks"
		}
		summary := "workspace preview"
		if apply {
			summary = "workspace applied"
		}
		return mcp.Structured(mcp.Envelope("workspace", objectOf(data), false, nil, hint), summary), nil
	}}
}

func (s *Set) configTool() mcp.Tool {
	spec := mcp.Spec{Name: "config", Description: "get / set machine config, or apply_preset=ci.",
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("action", mcp.String("get | set | apply_preset")),
			mcp.P("key", mcp.String()),
			mcp.P("value", mcp.String()),
			mcp.P("preset", mcp.String("ci")),
		})}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if s.b.Config == nil {
			return mcp.ErrorText(unavailable("config") + "\n"), nil
		}
		// Only the explicit action mutates: action=get preset=ci is a read.
		var data map[string]any
		var err error
		summary := "config"
		switch c.Action("get") {
		case "apply_preset":
			preset := c.Str("preset")
			if preset == "" {
				preset = "ci"
			}
			data, err = s.b.Config.ApplyPreset(ctx, preset)
			summary = preset + " preset"
		case "set":
			key := strings.TrimSpace(c.Str("key"))
			if key == "" {
				return mcp.Result{}, mcp.InvalidParams("config set requires key")
			}
			data, err = s.b.Config.Set(ctx, key, c.Str("value"))
			summary = "set " + key
		case "get":
			data, err = s.b.Config.Get(ctx)
		default:
			return mcp.Result{}, mcp.InvalidParams("action is get, set or apply_preset")
		}
		if err != nil {
			var inv *InvalidError
			if asInvalid(err, &inv) {
				return mcp.Result{}, mcp.InvalidParams("%s", inv.Msg)
			}
			data = map[string]any{"error": err.Error()}
		}
		return mcp.Structured(mcp.Envelope("config", objectOf(data), false, nil, ""), summary), nil
	}}
}

const toolchainDescription = "List, install, uninstall or pin toolchains (kind=%s); which tells the project's. uninstall requires confirm=true."

func (s *Set) toolchainTool() mcp.Tool {
	kinds := "go, node, …"
	if s.b.Toolchains != nil && len(s.b.Toolchains.Kinds()) > 0 {
		kinds = strings.Join(s.b.Toolchains.Kinds(), ", ")
	}
	spec := mcp.Spec{Name: "toolchain", Description: fmt.Sprintf(toolchainDescription, kinds),
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("action", mcp.OneOf("list", "install", "uninstall", "which", "pin")),
			mcp.P("kind", mcp.String()),
			mcp.P("spec", mcp.String("a version or selector: 26, lts, latest; uninstall takes the exact one")),
			mcp.P("dir", mcp.String(boundRoot)),
			mcp.P("confirm", mcp.Boolean()),
		})}
	t := &tool{spec: spec}
	t.run = func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if s.b.Toolchains == nil {
			return mcp.ErrorText(unavailable("toolchain") + "\n"), nil
		}
		action := c.Action("list")
		if !slices.Contains([]string{"list", "install", "uninstall", "which", "pin"}, action) {
			return mcp.Result{}, mcp.InvalidParams("action is list, install, uninstall, which or pin")
		}
		kind := strings.TrimSpace(c.Str("kind"))
		kinds := s.b.Toolchains.Kinds()
		if kind != "" && !slices.Contains(kinds, kind) {
			return mcp.Result{}, mcp.InvalidParams("unknown toolchain kind %s; kinds here: %s", kind, strings.Join(kinds, ", "))
		}
		if kind == "" && action != "list" && action != "which" {
			return mcp.Result{}, mcp.InvalidParams("%s requires kind: %s", action, strings.Join(kinds, ", "))
		}
		spec := strings.TrimSpace(c.Str("spec"))
		if (action == "install" || action == "uninstall") && spec == "" {
			return mcp.Result{}, mcp.InvalidParams("%s requires spec", action)
		}
		req := ToolchainRequest{Action: action, Kind: kind, Spec: spec, Dir: c.Dir(), Confirm: c.Flag("confirm")}
		if action == "which" || action == "pin" {
			dir, err := c.RequiredDir()
			if err != nil {
				return mcp.Result{}, err
			}
			req.Dir = dir
		}
		if action == "uninstall" && req.Confirm {
			stop, err := s.confirm(ctx, c, t, "toolchain-uninstall", fmt.Sprintf("Uninstall %s %s?", kind, spec), "Yes, uninstall it")
			if stop != nil || err != nil {
				return deref(stop), err
			}
		}
		data, err := s.b.Toolchains.Do(ctx, req)
		if err != nil {
			var inv *InvalidError
			if asInvalid(err, &inv) {
				return mcp.Result{}, mcp.InvalidParams("%s", inv.Msg)
			}
			data = map[string]any{"error": err.Error()}
		}
		return mcp.Structured(mcp.Envelope("toolchain", objectOf(data), false, nil, ""), actionSummary("toolchain", action, data)), nil
	}
	return t
}
