package front

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// depsPipeline is the pipeline's dependency service (internal/pipeline Deps and DepsEdit): the
// deps/* family each member's pack answers. A Pipeline without it serves no dependency tools.
type depsPipeline interface {
	Deps(ctx context.Context, method string, in protocol.DepsParams) (protocol.DepsResult, error)
	DepsEdit(ctx context.Context, in protocol.DepsEditParams) (protocol.DepsEditResult, error)
}

// mcpDeps is tools.Deps over the pipeline: the same questions and edits as `jk deps`, `jk why`,
// `jk outdated`, `jk add`, `jk remove` and `jk update`. The relock after an edit is the tool's
// lock job.
type mcpDeps struct{ p depsPipeline }

var _ tools.Deps = mcpDeps{}

// problems is a deps answer's diagnostics as lines, and whether any is an error.
func problems(ds []protocol.Diagnostic) ([]string, bool) {
	var out []string
	failed := false
	for _, d := range ds {
		if d.Severity == protocol.SeverityError {
			failed = true
		}
		out = append(out, string(d.Severity)+": "+d.Message)
	}
	return out, failed
}

// change is one spelled package as the pack reads it: the name, and the version after its last
// '@' that does not open a scoped name ("@scope/pkg@1.2").
func change(spelled, scope string) protocol.DepChange {
	ch := protocol.DepChange{Package: spelled, Scope: scope}
	if at := strings.LastIndexByte(spelled, '@'); at > 0 && spelled[at-1] != ':' && spelled[at-1] != '/' {
		ch.Package, ch.Version = spelled[:at], spelled[at+1:]
	}
	return ch
}

func (m mcpDeps) Edit(ctx context.Context, e tools.DepsEdit) (tools.DepsResult, error) {
	p := protocol.DepsEditParams{Env: mcp.EnvOf(ctx), Dir: e.Dir, DryRun: e.Preview}
	switch e.Action {
	case "remove":
		for _, n := range e.Packages {
			p.Remove = append(p.Remove, change(n, "").Package)
		}
	default: // add, pin: a pin is an add with its version
		for _, n := range e.Packages {
			p.Add = append(p.Add, change(n, e.Scope))
		}
	}
	r, err := m.p.DepsEdit(ctx, p)
	if err != nil {
		return tools.DepsResult{Error: err.Error()}, nil
	}
	lines, failed := problems(r.Diagnostics)
	if failed {
		return tools.DepsResult{Error: strings.Join(lines, "\n")}, nil
	}
	return tools.DepsResult{Notes: append(r.Declared, lines...), Changed: len(r.Edits) > 0, Relock: r.Relock, Undo: undoOf(r)}, nil
}

// undoOf names an edit for the lock job after it, which takes it back when it fails.
func undoOf(r protocol.DepsEditResult) []string {
	if r.Undo == "" {
		return nil
	}
	return []string{r.Undo}
}

func (m mcpDeps) Why(ctx context.Context, dir, pkg string) (string, error) {
	r, err := m.p.Deps(ctx, "deps/why", protocol.DepsParams{Env: mcp.EnvOf(ctx), Dir: dir, Package: pkg})
	if err != nil {
		return "", err
	}
	// What limits the answer comes first: the tool cuts its end.
	lines, _ := problems(r.Diagnostics)
	paths := 0
	for _, mem := range r.Members {
		for _, path := range mem.Paths {
			line := mem.Member + ": " + strings.Join(path.Chain, " → ")
			if path.Rule != "" {
				line += " (" + path.Rule + ")"
			}
			lines = append(lines, line)
			paths++
		}
	}
	if paths == 0 && !slices.ContainsFunc(r.Diagnostics, func(d protocol.Diagnostic) bool {
		return d.Severity == protocol.SeverityError || protocol.IsRefusal(d.Code)
	}) {
		lines = append(lines, "no member depends on "+pkg)
	}
	return strings.Join(lines, "\n"), nil
}

func (m mcpDeps) Outdated(ctx context.Context, dir string, all bool) (map[string]any, error) {
	r, err := m.p.Deps(ctx, "deps/outdated", protocol.DepsParams{Env: mcp.EnvOf(ctx), Dir: dir})
	if err != nil {
		return nil, err
	}
	rows := []map[string]any{}
	checked := 0
	for _, mem := range r.Members {
		for _, u := range mem.Updates {
			checked++
			if !all && u.Latest == "" && u.Compatible == "" {
				continue
			}
			row := map[string]any{"member": mem.Member, "package": u.Package, "current": u.Current, "direct": u.Direct}
			if u.Compatible != "" {
				row["compatible"] = u.Compatible
			}
			if u.Latest != "" {
				row["latest"] = u.Latest
			}
			rows = append(rows, row)
		}
	}
	out := map[string]any{"rows": rows, "checked": checked}
	if diag, _ := problems(r.Diagnostics); len(diag) > 0 {
		out["problems"] = diag
	}
	return out, nil
}

// Update is `jk update`: each exact pin a newer version exists for moves in its member's
// manifest (to the newest on its major; with Major, the newest); a range or latest floats on the
// relock alone.
func (m mcpDeps) Update(ctx context.Context, u tools.DepsUpdate) (tools.DepsUpdatePlan, error) {
	r, err := m.p.Deps(ctx, "deps/outdated", protocol.DepsParams{Env: mcp.EnvOf(ctx), Dir: u.Dir, Packages: u.Packages, Update: true})
	if err != nil {
		return tools.DepsUpdatePlan{}, err
	}
	var plan tools.DepsUpdatePlan
	diag, failed := problems(r.Diagnostics)
	if failed {
		plan.Error = strings.Join(diag, "\n")
		return plan, nil
	}
	plan.Notes = diag
	for _, mem := range r.Members {
		p := protocol.DepsEditParams{Env: mcp.EnvOf(ctx), Dir: u.Dir, Member: mem.Member, DryRun: u.Preview, Update: true}
		for _, d := range mem.Updates {
			to := d.Move(u.Packages, u.Major)
			if to == "" {
				continue
			}
			sc, _, _ := strings.Cut(d.Scope, ",")
			p.Add = append(p.Add, protocol.DepChange{Package: d.Package, Version: to, Scope: sc})
		}
		if len(p.Add) == 0 {
			continue
		}
		er, err := m.p.DepsEdit(ctx, p)
		if err != nil {
			plan.Error = err.Error()
			return plan, nil
		}
		diag, failed := problems(er.Diagnostics)
		if failed {
			plan.Error = strings.Join(diag, "\n")
			return plan, nil
		}
		for _, pkg := range er.Changed {
			if !slices.Contains(plan.Moved, pkg) {
				plan.Moved = append(plan.Moved, pkg)
			}
		}
		for _, id := range er.Relock {
			if !slices.Contains(plan.Relock, id) {
				plan.Relock = append(plan.Relock, id)
			}
		}
		plan.Undo = append(plan.Undo, undoOf(er)...)
		for _, d := range er.Declared {
			plan.Notes = append(plan.Notes, mem.Member+": "+d)
		}
	}
	return plan, nil
}

func (m mcpDeps) Tree(ctx context.Context, dir string, members []string, transitive bool) ([]string, error) {
	r, err := m.p.Deps(ctx, "deps/tree", protocol.DepsParams{Env: mcp.EnvOf(ctx), Dir: dir, Members: members})
	if err != nil {
		return nil, err
	}
	lines, _ := problems(r.Diagnostics) // first: the tool cuts the answer's end
	for _, mem := range r.Members {
		lines = append(lines, mem.Member+":")
		treeLines(&lines, mem.Tree, "  ", transitive)
	}
	return lines, nil
}

func treeLines(out *[]string, nodes []protocol.DepNode, indent string, transitive bool) {
	for _, n := range nodes {
		line := indent + n.Package
		if n.Version != "" {
			line += " " + n.Version
		}
		if n.Requested != "" {
			line += " (asked " + n.Requested + ")"
		}
		if n.Scope != "" && indent == "  " {
			line += " [" + n.Scope + "]"
		}
		if n.Note != "" {
			line += " (" + n.Note + ")"
		}
		*out = append(*out, line)
		if transitive {
			treeLines(out, n.Deps, indent+"  ", true)
		}
	}
}

// ---- journal: flaky actions and slowest ----

// FlakyActions is tools.Journal: list and show, and the quarantine's issue and release.
func (m *mcpBackends) FlakyActions() []string { return []string{"list", "show", "issue", "release"} }

// Slowest is tools.Journal: the journal's medians, as `jk slowest` prints them.
func (m *mcpBackends) Slowest(_ context.Context, q tools.SlowestQuery) (map[string]any, error) {
	ws, err := m.workspace(q.Dir)
	if err != nil {
		return nil, err
	}
	if ws == "" {
		return nil, tools.Invalid("slowest needs a project: pass dir, or bind the session")
	}
	sq := journal.SlowQuery{Member: q.Member, Limit: q.Limit, Containers: q.Containers}
	rows := []map[string]any{}
	if q.Steps {
		for _, s := range m.j().SlowestSteps(ws, sq) {
			rows = append(rows, map[string]any{"member": s.Member, "step": s.Step, "kind": s.Kind,
				"medianMs": s.MedianMs, "lastMs": s.LastMs, "samples": s.Samples})
		}
		return map[string]any{"rows": rows}, nil
	}
	tests, err := m.j().SlowestTests(ws, sq)
	if err != nil {
		return nil, err
	}
	for _, t := range tests {
		name := strings.Join(t.Test.Container, ".")
		if t.Test.Case != "" {
			name += "#" + t.Test.Case
		}
		rows = append(rows, map[string]any{"member": t.Member, "test": name, "medianMs": t.MedianMs,
			"lastMs": t.LastMs, "samples": t.Samples, "lastBuild": t.LastBuild})
	}
	return map[string]any{"rows": rows}, nil
}

// testSelection is the job's tests as jk test's -S/-s/-I/-E name them: a container, or
// <container>#<case>; nil when the spec selects none.
func testSelection(spec tools.JobSpec) *protocol.TestSelection {
	if len(spec.Tests)+len(spec.Suites)+len(spec.IncludeTags)+len(spec.ExcludeTags) == 0 {
		return nil
	}
	t := &protocol.TestSelection{Suites: spec.Suites, IncludeTags: spec.IncludeTags, ExcludeTags: spec.ExcludeTags}
	for _, sel := range spec.Tests {
		container, cs, hasCase := strings.Cut(strings.TrimSpace(sel), "#")
		if container != "" && !slices.Contains(t.Containers, container) {
			t.Containers = append(t.Containers, container)
		}
		if hasCase && cs != "" && !slices.Contains(t.Cases, cs) {
			t.Cases = append(t.Cases, cs)
		}
	}
	return t
}

// unservedJobFields refuses what a build call asks for that this jkd would otherwise ignore.
func unservedJobFields(spec tools.JobSpec) error {
	if spec.Check && spec.Kind != "format" {
		return tools.Invalid(fmt.Sprintf("check applies to kind=format, not %s", spec.Kind))
	}
	return nil
}
