package main

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// The dependency verbs: neutral questions and edits answered by each member's pack through jkd
// (the deps/* family). `jk deps` (alias `tree`) shows the resolved tree, `jk why <package>` every
// path to a package and why it has its version, `jk outdated` what could move; `jk add` and `jk
// remove` edit the member's manifest (the pack keeps its comments and format) and relock; `jk
// update` moves exact pins to the newest version on their major (all of them, or the ones named;
// --major past it) and relocks; `jk lock` resolves and writes the lock without building.

func (c *client) depsCommands() []*args.Command {
	members := args.Value("<MEMBERS>", "Only these members (comma-separated paths or names)", "-m", "--members").SplitOn(",")
	member := args.Value("<MEMBER>", "The member whose manifest to edit (default: the one the directory is in)", "-m", "--member")
	scope := args.Value("<SCOPE>", "The dependency's role: main (default), test, runtime, provided, processor, … (the harness's words)", "--scope")
	dry := args.Flag("Show the edit without writing it", "--dry-run")
	// The manifests' optional capabilities, as the harness's selection reads them (Cargo's words).
	features := args.Value("<A,B,...>", "Turn on these features beside the defaults", "-e", "--features").SplitOn(",")
	noDefaults := args.Flag("Leave the manifests' default features off", "-n", "--no-default-features")
	return []*args.Command{
		{
			Name: "deps", Aliases: []string{"tree"}, Help: "Show the resolved dependency tree", OutputFormats: machineFormats,
			Options: []args.Opt{members, features, noDefaults}, Run: c.cmdDepsTree,
		},
		{
			Name: "why", Help: "Why a package is in the build, at its version", OutputFormats: machineFormats,
			Params:  []args.Param{{Name: "package", Help: "A package, or a name its harness matches", Arity: args.One}},
			Options: []args.Opt{members, features, noDefaults}, Run: c.cmdDepsWhy,
		},
		{
			Name: "outdated", Help: "The dependencies with newer versions", OutputFormats: machineFormats,
			Options: []args.Opt{members}, Run: c.cmdDepsOutdated,
		},
		{
			Name: "add", Help: "Declare dependencies (package[@version]), then relock", OutputFormats: machineFormats,
			Params:  []args.Param{{Name: "package", Help: "A package or library name, optionally @version", Arity: args.OneOrMore}},
			Options: []args.Opt{member, scope, args.Flag("Declare test dependencies (--scope test)", "--test"), dry},
			Run:     c.cmdDepsAdd,
		},
		{
			Name: "remove", Aliases: []string{"rm"}, Help: "Remove declared dependencies, then relock", OutputFormats: machineFormats,
			Params:  []args.Param{{Name: "package", Help: "The dependency's name in the manifest, or its package", Arity: args.OneOrMore}},
			Options: []args.Opt{member, dry}, Run: c.cmdDepsRemove,
		},
		{
			Name: "update", Help: "Move pinned dependencies to their newest version (same major), then relock", OutputFormats: machineFormats,
			Params:  []args.Param{{Name: "package", Help: "Only these packages (default: every one)", Arity: args.ZeroOrMore}},
			Options: []args.Opt{members, args.Flag("Move past the major version", "--major"), dry},
			Run:     c.cmdDepsUpdate,
		},
		c.jobCommand("lock", "Lock", "Resolve the dependencies and write the lock, building nothing"),
	}
}

// depsCall sends one deps/* request to the daemon.
func (c *client) depsCall(ctx context.Context, inv *args.Invocation, title, method string, params func(dir string) any, result any) (output.Decision, *tui.Console, int, bool) {
	return c.codeCall(ctx, inv, title, method, params, result)
}

// depsProblems prints the answer's diagnostics (tui.Console.Diagnostic); it reports whether any
// is an error.
func (c *client) depsProblems(con *tui.Console, inv *args.Invocation, ds []protocol.Diagnostic) bool {
	failed := false
	for _, d := range ds {
		if d.Severity == protocol.SeverityError {
			failed = true
		}
		con.Diagnostic(d, c.boolSetting(inv, "verbose"))
	}
	return failed
}

// depsAnswered reports whether an answer with no row means there is none: no pack failed to answer
// or answers nothing of the kind, and no registry went unasked. Another warning beside an answer (a
// lock that was not read) is no such thing.
func depsAnswered(ds []protocol.Diagnostic) bool {
	return !slices.ContainsFunc(ds, func(d protocol.Diagnostic) bool {
		return d.Severity == protocol.SeverityError || protocol.IsRefusal(d.Code) || protocol.IsUnanswered(d.Code)
	})
}

func (c *client) cmdDepsTree(ctx context.Context, inv *args.Invocation) int {
	var r protocol.DepsResult
	d, con, code, ok := c.depsCall(ctx, inv, "Dependencies", "deps/tree", func(dir string) any {
		return protocol.DepsParams{Dir: dir, Env: envMap(c.environ()), Members: inv.Values("members"), Offline: c.boolSetting(inv, "offline"),
			Features: inv.Values("features"), NoDefaultFeatures: inv.IsSet("no-default-features")}
	}, &r)
	defer con.Close()
	if !ok {
		return code
	}
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, m := range r.Members {
			_ = p.EmitObject("deps-member", m)
		}
	} else {
		for _, m := range r.Members {
			con.Out(m.Member)
			var lines []string
			treeLines(&lines, m.Tree, "")
			con.Out(lines...)
		}
	}
	if c.depsProblems(con, inv, r.Diagnostics) {
		return tui.ExitFailure
	}
	return tui.ExitOK
}

// treeLines draws nodes under prefix with box-drawing branches.
func treeLines(out *[]string, nodes []protocol.DepNode, prefix string) {
	for i, n := range nodes {
		branch, next := "├── ", "│   "
		if i == len(nodes)-1 {
			branch, next = "└── ", "    "
		}
		line := prefix + branch + n.Package
		if n.Version != "" {
			line += " " + n.Version
		}
		if n.Requested != "" {
			line += " (asked " + n.Requested + ")"
		}
		if n.Scope != "" && prefix == "" {
			line += " [" + n.Scope + "]"
		}
		if n.Note != "" {
			line += " (" + n.Note + ")"
		}
		*out = append(*out, line)
		treeLines(out, n.Deps, prefix+next)
	}
}

func (c *client) cmdDepsWhy(ctx context.Context, inv *args.Invocation) int {
	var r protocol.DepsResult
	query := inv.Positionals()[0]
	d, con, code, ok := c.depsCall(ctx, inv, "Why", "deps/why", func(dir string) any {
		return protocol.DepsParams{Dir: dir, Env: envMap(c.environ()), Members: inv.Values("members"), Package: query, Offline: c.boolSetting(inv, "offline"),
			Features: inv.Values("features"), NoDefaultFeatures: inv.IsSet("no-default-features")}
	}, &r)
	defer con.Close()
	if !ok {
		return code
	}
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, m := range r.Members {
			_ = p.EmitObject("deps-member", m)
		}
	} else {
		if len(r.Members) == 0 && depsAnswered(r.Diagnostics) {
			con.Out("no member depends on " + query)
		}
		for _, m := range r.Members {
			for _, path := range m.Paths {
				con.Out(m.Member + ": " + strings.Join(path.Chain, " → "))
				if path.Rule != "" {
					con.Out("  " + path.Rule)
				}
			}
		}
	}
	if c.depsProblems(con, inv, r.Diagnostics) {
		return tui.ExitFailure
	}
	return tui.ExitOK
}

// outdated asks deps/outdated, of the packages named or of every one; update says that jk update
// asks, whose lock job comes next.
func (c *client) outdated(ctx context.Context, inv *args.Invocation, title string, update bool, packages ...string) (protocol.DepsResult, output.Decision, *tui.Console, int, bool) {
	var r protocol.DepsResult
	d, con, code, ok := c.depsCall(ctx, inv, title, "deps/outdated", func(dir string) any {
		return protocol.DepsParams{Dir: dir, Env: envMap(c.environ()), Members: inv.Values("members"), Offline: c.boolSetting(inv, "offline"), Update: update, Packages: packages}
	}, &r)
	return r, d, con, code, ok
}

func (c *client) cmdDepsOutdated(ctx context.Context, inv *args.Invocation) int {
	r, d, con, code, ok := c.outdated(ctx, inv, "Outdated", false)
	defer con.Close()
	if !ok {
		return code
	}
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, m := range r.Members {
			for _, u := range m.Updates {
				_ = p.EmitObject("deps-update", struct {
					Member string `json:"member"`
					protocol.DepUpdate
				}{m.Member, u})
			}
		}
	} else {
		n := 0
		for _, m := range r.Members {
			for _, u := range m.Updates {
				n++
				line := fmt.Sprintf("%s: %s %s → %s", m.Member, u.Package, u.Current, u.Latest)
				if u.Compatible != "" && u.Compatible != u.Latest {
					line += " (" + u.Compatible + " on its major)"
				}
				con.Out(line)
			}
		}
		if n == 0 && depsAnswered(r.Diagnostics) {
			con.Out("every dependency is at its newest version")
		}
	}
	if c.depsProblems(con, inv, r.Diagnostics) {
		return tui.ExitFailure
	}
	return tui.ExitOK
}

// edit sends deps/edit, prints what it declared, and relocks unless it was a dry run.
func (c *client) edit(ctx context.Context, inv *args.Invocation, title string, params protocol.DepsEditParams) int {
	var r protocol.DepsEditResult
	d, con, code, ok := c.depsCall(ctx, inv, title, "deps/edit", func(dir string) any {
		params.Dir, params.Env = dir, envMap(c.environ())
		return params
	}, &r)
	if !ok {
		con.Close()
		return code
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("deps-edit", r)
	} else {
		con.Out(r.Declared...)
	}
	failed := c.depsProblems(con, inv, r.Diagnostics)
	con.Close()
	if failed {
		return tui.ExitFailure
	}
	if params.DryRun || len(r.Edits) == 0 {
		return tui.ExitOK
	}
	req := c.buildRequest(inv)
	req.Undo = undoOf(r)
	req.Members, req.LockMembers = nil, r.Relock // of the directory, and what the edit reaches
	return c.runJobAt(ctx, inv, "lock", "Lock", "", req)
}

func (c *client) cmdDepsAdd(ctx context.Context, inv *args.Invocation) int {
	sc, _ := inv.Value("scope")
	if inv.IsSet("test") {
		sc = "test"
	}
	member, _ := inv.Value("member")
	p := protocol.DepsEditParams{Member: member, DryRun: inv.IsSet("dry-run"), Offline: c.boolSetting(inv, "offline")}
	for _, spelled := range inv.Positionals() {
		ch := protocol.DepChange{Package: spelled, Scope: sc}
		if at := strings.LastIndex(spelled, "@"); at > 0 {
			ch.Package, ch.Version = spelled[:at], spelled[at+1:]
		}
		p.Add = append(p.Add, ch)
	}
	return c.edit(ctx, inv, "Add", p)
}

func (c *client) cmdDepsRemove(ctx context.Context, inv *args.Invocation) int {
	member, _ := inv.Value("member")
	return c.edit(ctx, inv, "Remove", protocol.DepsEditParams{Member: member, Remove: inv.Positionals(), DryRun: inv.IsSet("dry-run")})
}

// updateNamedNote follows jk update's refusal over a registry that did not answer.
const updateNamedNote = "name the packages to update to leave the others: jk update <pkg>"

// cmdDepsUpdate moves each exact pin to its newest version on its major (--major: the newest),
// member by member, then relocks moving those packages (or every one when none is named).
func (c *client) cmdDepsUpdate(ctx context.Context, inv *args.Invocation) int {
	r, _, con, code, ok := c.outdated(ctx, inv, "Update", true, inv.Positionals()...)
	if !ok {
		con.Close()
		return code
	}
	named := inv.Positionals()
	if c.depsProblems(con, inv, r.Diagnostics) {
		if len(named) == 0 && slices.ContainsFunc(r.Diagnostics, func(d protocol.Diagnostic) bool {
			return d.Severity == protocol.SeverityError && protocol.IsUnanswered(d.Code)
		}) {
			con.Hint(updateNamedNote)
		}
		con.Close()
		return tui.ExitFailure
	}
	con.Close()
	var moved, relock, said, undo []string
	for _, m := range r.Members {
		p := protocol.DepsEditParams{Update: true, Member: m.Member, DryRun: inv.IsSet("dry-run"), Offline: c.boolSetting(inv, "offline")}
		for _, u := range m.Updates {
			to := u.Move(named, inv.IsSet("major"))
			if to == "" {
				continue
			}
			sc, _, _ := strings.Cut(u.Scope, ",")
			p.Add = append(p.Add, protocol.DepChange{Package: u.Package, Version: to, Scope: sc})
		}
		if len(p.Add) == 0 {
			continue
		}
		var er protocol.DepsEditResult
		_, econ, ecode, eok := c.depsCall(ctx, inv, "Update", "deps/edit", func(dir string) any { p.Dir, p.Env = dir, envMap(c.environ()); return p }, &er)
		if !eok {
			econ.Close()
			return ecode
		}
		// A version the workspace shares is one line, whichever members use it.
		econ.Out(slices.DeleteFunc(slices.Clone(er.Declared), func(line string) bool { return slices.Contains(said, line) })...)
		said = union(said, er.Declared)
		moved = union(moved, er.Changed)
		relock = union(relock, er.Relock)
		undo = append(undo, undoOf(er)...)
		failed := c.depsProblems(econ, inv, er.Diagnostics)
		econ.Close()
		if failed {
			return tui.ExitFailure
		}
	}
	if inv.IsSet("dry-run") {
		return tui.ExitOK
	}
	// Named packages move, with those their edits moved; none named, every pin moves (each
	// package and git dependency), whatever the edits moved.
	c.lockUpdate = []string{}
	if len(named) > 0 {
		c.lockUpdate = append(append(c.lockUpdate, named...), moved...)
	}
	req := c.buildRequest(inv)
	req.LockMembers, req.Undo = relock, undo
	return c.runJobAt(ctx, inv, "lock", "Update", "", req)
}

// undoOf names an edit for the lock job after it, which takes it back when it fails.
func undoOf(r protocol.DepsEditResult) []string {
	if r.Undo == "" {
		return nil
	}
	return []string{r.Undo}
}

// union is a and what of b it lacks, in order.
func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, s := range b {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}
