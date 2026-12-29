package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// `jk code`: questions about the code graph the daemon keeps per workspace (the graph family of
// the client contract). A person reads the answer as the MCP tools render it; -O jsonl prints its
// rows (one object per site, declaration, row or dependent) and then the answer's summary, whose
// `complete` says whether the answer may be taken as all there is.

func (c *client) codeCommand() *args.Command {
	budget := args.Value("<N>", "Token budget of the answer (default 2000; 4000 with -t)", "--budget")
	noFresh := args.Flag("Answer from the facts as they are: do not first compile what an edit left stale", "--no-fresh")
	usages := &args.Command{
		Name: "usages", Help: "Every use of a symbol or anchor (Type.method, env:NAME, file:<path>)", OutputFormats: machineFormats,
		Params: []args.Param{{Name: "name", Help: "A name, a symbol id, an anchor or file:<path>", Arity: args.One}},
		Options: []args.Opt{budget, noFresh,
			args.Flag("Follow callers' callers, nearest first", "-t", "--transitive"),
			args.Value("<N>", "Hops a transitive answer follows (default 8, at most 50)", "-L", "--max-hops")},
		Run: c.cmdCodeUsages,
	}
	find := &args.Command{
		Name: "find", Help: "Declarations and anchors whose name matches a glob", OutputFormats: machineFormats,
		Params: []args.Param{{Name: "pattern", Help: "A whole-name glob (* any run, ? one character), or a dotted one: Owner.member, pkg.Type, a qualified name", Arity: args.One}},
		Options: []args.Opt{
			args.Value("<KINDS>", "Only these declaration kinds (comma-separated: function, type, method, …)", "-t", "--kind").SplitOn(","),
			args.Value("<VIS>", "Only declarations of this visibility (public, protected, package, private)", "-p", "--visibility"),
			args.Value("<TYPE>", "Only the types that extend this one, at any depth, or their members of the name", "-E", "--extends"),
			args.Value("<TYPE>", "Only the types that implement this one, at any depth, or their members of the name", "-I", "--implements"),
			args.Value("<ANNOTATION>", "Only declarations annotated with this", "-A", "--annotated"),
			budget, noFresh,
		},
		Run: c.cmdCodeFind,
	}
	read := &args.Command{
		Name: "read", Help: "A symbol's source, or a file's structure", OutputFormats: machineFormats,
		Params:  []args.Param{{Name: "address", Help: "Type, Type.member or a file path", Arity: args.One}},
		Options: []args.Opt{args.Value("<VIEW>", "content (default), structure or headline", "--view"), budget, noFresh},
		Run: func(ctx context.Context, inv *args.Invocation) int {
			return c.cmdCodeTool(ctx, inv, "Read", "read", map[string]any{"address": inv.Positionals()[0], "view": value(inv, "view"), "token_budget": intValue(inv, "budget", 0), "fresh": !inv.IsSet("no-fresh")})
		},
	}
	query := &args.Command{
		Name: "query", Help: "A question about the code, answered from the graph within a budget", OutputFormats: machineFormats,
		Params:  []args.Param{{Name: "question", Help: "The question", Arity: args.OneOrMore}},
		Options: []args.Opt{budget, noFresh},
		Run: func(ctx context.Context, inv *args.Invocation) int {
			return c.cmdCodeTool(ctx, inv, "Query", "query", map[string]any{"question": strings.Join(inv.Positionals(), " "), "token_budget": intValue(inv, "budget", 0), "fresh": !inv.IsSet("no-fresh")})
		},
	}
	rename := &args.Command{
		Name: "rename", Help: "Rename Type.method, Type.field, Type or env:NAME, or move a type (to pkg.Type) or file:PATH (to a path or a package), imports fixed; proven", OutputFormats: machineFormats,
		Params: []args.Param{{Name: "address", Help: "What to rename", Arity: args.One}, {Name: "to", Help: "Its new name (a file's: its new path)", Arity: args.One}},
		Options: []args.Opt{
			args.Value("<IDS>", "Apply uses it listed but did not edit: c1,c3 / c2-c5 / declared / inferred / all", "--also"),
			args.Flag("Also run the tests that use it after (90 s at most)", "--check")},
		Run: func(ctx context.Context, inv *args.Invocation) int {
			p := inv.Positionals()
			return c.cmdCodeTool(ctx, inv, "Rename", "rename", map[string]any{"address": p[0], "to": p[1], "also": value(inv, "also"), "check": inv.IsSet("check")})
		},
	}
	del := &args.Command{
		Name: "delete", Help: "Delete Type.method, Type.field or Type when nothing uses it; proven by a rebuild", OutputFormats: machineFormats,
		Params:  []args.Param{{Name: "address", Help: "What to delete", Arity: args.One}},
		Options: []args.Opt{args.Value("<KIND>", "method, field or type", "--kind")},
		Run: func(ctx context.Context, inv *args.Invocation) int {
			return c.cmdCodeTool(ctx, inv, "Delete", "delete", map[string]any{"address": inv.Positionals()[0], "kind": value(inv, "kind")})
		},
	}
	move := &args.Command{
		Name: "move", Help: "Move a static Type.method or Type.field to another type; proven by a rebuild (a file moves by rename file:PATH)", OutputFormats: machineFormats,
		Params: []args.Param{{Name: "address", Help: "What to move", Arity: args.One}, {Name: "to", Help: "The type it moves to", Arity: args.One}},
		Run: func(ctx context.Context, inv *args.Invocation) int {
			p := inv.Positionals()
			return c.cmdCodeTool(ctx, inv, "Move", "move", map[string]any{"address": p[0], "to": p[1]})
		},
	}
	pullUp := &args.Command{
		Name: "pull-up", Help: "Pull an instance Type.method or Type.field up to the type Type extends", OutputFormats: machineFormats,
		Params:  []args.Param{{Name: "address", Help: "What to pull up", Arity: args.One}},
		Options: []args.Opt{args.Value("<TYPE>", "The type it goes to (default: the one Type extends)", "--to")},
		Run: func(ctx context.Context, inv *args.Invocation) int {
			return c.cmdCodeTool(ctx, inv, "Pull up", "pull_up", map[string]any{"address": inv.Positionals()[0], "to": value(inv, "to")})
		},
	}
	signature := &args.Command{
		Name: "signature", Help: "Change a function's parameters at its declarations and every call; proven by compiling", OutputFormats: machineFormats,
		Params: []args.Param{{Name: "address", Help: "The function or method (several: separated by commas)", Arity: args.One},
			{Name: "param", Help: "The new parameters in order: an old one's name or position, \"...\" for the rest, or a declaration, then \" <- \" and what calls pass (old names stand for their arguments; \"a else b\": the first a call sees) for a new or reshaped one; \"\" for none. A rest parameter redeclared without its dots (\"xs: T[]\") takes its arguments as one list", Arity: args.OneOrMore}},
		Options: []args.Opt{
			args.Value("<N>", "Give a new parameter to the callers that have none to pass, and they pass it on: N levels up (alone: 1, the direct callers)", "--propagate").Attached("1").Validate(func(v string) string {
				if n, err := strconv.Atoi(v); err != nil || n < 1 {
					return "--propagate takes a number of levels of callers, 1 or more: " + v
				}
				return ""
			}),
			args.Flag("With --propagate, callers nothing in the workspace calls take it too; --uncalled=false: they pass the stated argument", "--uncalled"),
			args.Flag("Also run the tests that use it after (90 s at most)", "--check")},
		Run: func(ctx context.Context, inv *args.Invocation) int {
			p := inv.Positionals()
			in := map[string]any{"address": p[0], "params": p[1:], "propagate": propagateArg(inv), "check": inv.IsSet("check")}
			if on, given := inv.Flag("uncalled"); given {
				in["uncalled"] = on
			}
			return c.cmdCodeTool(ctx, inv, "Signature", "signature", in)
		},
	}
	extract := &args.Command{
		Name: "extract-interface", Help: "Create an interface from a type's public methods and switch the uses that need only them", OutputFormats: machineFormats,
		Params: []args.Param{{Name: "address", Help: "The type", Arity: args.One}, {Name: "to", Help: "The new interface", Arity: args.One}},
		Options: []args.Opt{
			args.Value("<METHODS>", "a,b: every overload of each (default every public one that overrides nothing)", "--methods"),
			args.Flag("Only create the interface; switch no use", "--no-switch")},
		Run: func(ctx context.Context, inv *args.Invocation) int {
			p := inv.Positionals()
			return c.cmdCodeTool(ctx, inv, "Extract interface", "extract_interface", map[string]any{"address": p[0], "to": p[1], "methods": value(inv, "methods"), "switch": !inv.IsSet("no-switch")})
		},
	}
	outline := &args.Command{
		Name: "outline", Help: "A file's declarations and the anchors it names", OutputFormats: machineFormats,
		Params:  []args.Param{{Name: "file", Help: "The file", Arity: args.One}},
		Options: []args.Opt{budget, noFresh}, Run: c.cmdCodeOutline,
	}
	impact := &args.Command{
		Name: "impact", Help: "What depends, transitively, on symbols or files", OutputFormats: machineFormats,
		Params: []args.Param{{Name: "name", Help: "Symbols or file:<path>", Arity: args.OneOrMore}},
		Options: []args.Opt{
			args.Value("<N>", "Hops to follow (default 8)", "--hops"),
			budget, noFresh,
		},
		Run: c.cmdCodeImpact,
	}
	status := &args.Command{
		Name: "status", Help: "The workspace's graph: files, tiers, last index and refresh", OutputFormats: machineFormats,
		Options: []args.Opt{args.Flag("Bring the graph up to date first (index it when there is none)", "--refresh")},
		Run:     c.cmdCodeStatus,
	}
	return &args.Command{
		Name: "code", Help: "Ask the code graph (usages, find, read, query, outline, impact, status) and refactor (rename, delete, move, pull-up, extract-interface, signature)",
		Subcommands: []*args.Command{usages, find, read, query, outline, impact, status, rename, del, move, pullUp, extract, signature},
	}
}

// codeCall runs one graph request against the daemon.
func (c *client) codeCall(ctx context.Context, inv *args.Invocation, title, method string, params func(dir string) any, result any) (output.Decision, *tui.Console, int, bool) {
	d := c.decide(inv, true)
	con := c.console(d)
	dir, err := c.jobDir(inv)
	if err != nil {
		return d, con, c.fail(con, title, err.Error()), false
	}
	conn, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		return d, con, c.fail(con, title, errText(err)), false
	}
	defer conn.Close()
	if err := conn.Call(ctx, method, params(dir), result); err != nil {
		if formRefused(err) {
			// A refusal over the project's form reads as the check's and a job's: an error
			// diagnostic coded core:form, exit 2.
			con.Diagnostic(protocol.Diagnostic{Severity: protocol.SeverityError, Code: release.FormCode, Message: errText(err)}, c.boolSetting(inv, "verbose"))
			return d, con, tui.ExitConfig, false
		}
		return d, con, c.fail(con, title, journalError(method, err)), false
	}
	return d, con, 0, true
}

// formRefused reports a daemon's refusal over a project's form (its data's code is core:form).
func formRefused(err error) bool {
	var re *rpc.Error
	if !errors.As(err, &re) || len(re.Data) == 0 {
		return false
	}
	var d struct{ Code string }
	return json.Unmarshal(re.Data, &d) == nil && d.Code == release.FormCode
}

// printAnswer is the person's view: the rendered answer, then the note as a hint. A complete
// answer's completeness line, and the line that says what it searched, are left out but under
// -v: a person needs to hear when an answer is not complete, not each time it is (agents read
// them in the answer's text).
func (c *client) printAnswer(con *tui.Console, inv *args.Invocation, text, note string, tier protocol.GraphAnswerTier) {
	verbose := c.boolSetting(inv, "verbose")
	if tier.MemoryWaitMs > 0 {
		// Operational: a person sees it under -v; -O jsonl carries memoryWaitMs.
		con.Diagnostic(protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "core:graph-memory-wait",
			Message: fmt.Sprintf("the graph waited %s for memory: another workspace's heavy refresh held the budget",
				(time.Duration(tier.MemoryWaitMs) * time.Millisecond).Round(100*time.Millisecond))}, verbose)
	}
	var lines []string
	complete := false
	for _, l := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		if !verbose && strings.HasPrefix(l, protocol.GraphCompleteLine) {
			complete = true
			continue
		}
		if complete && strings.HasPrefix(l, protocol.GraphSearchedLine) {
			continue
		}
		lines = append(lines, l)
	}
	con.Out(lines...)
	if note != "" {
		con.Hint(note)
	}
}

// value is a flag's value, trimmed ("" when it is not given).
func value(inv *args.Invocation, name string) string {
	v, _ := inv.Value(name)
	return strings.TrimSpace(v)
}

// cmdCodeTool asks one of jkd's MCP tools (a refactoring, read, query, or a question with flags
// only the tool takes) and prints its answer: its text, or with -O jsonl its structured answer.
// A tool jkd does not serve says so and fails.
func (c *client) cmdCodeTool(ctx context.Context, inv *args.Invocation, title, tool string, arguments map[string]any) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	dir, err := c.jobDir(inv)
	if err != nil {
		return c.fail(con, title, err.Error())
	}
	for k, v := range arguments {
		if v == "" || v == 0 {
			delete(arguments, k)
		}
	}
	project := c.toolProject(ctx, dir)
	arguments["dir"] = project
	ans, err := c.callTool(ctx, project, tool, arguments)
	if err != nil {
		if strings.Contains(err.Error(), "nknown tool") {
			return c.fail(con, title, "this jkd does not serve "+tool+" (no backend for it here)")
		}
		return c.fail(con, title, err.Error())
	}
	if d.Agent && !d.Machine {
		// An agent reads the tool's text as the MCP tool answers it, byte for byte: a refusal's
		// corrective text too, with the exit status saying it failed.
		out := c.console(d)
		out.Script()
		out.Out(strings.Split(strings.TrimSuffix(ans.Text, "\n"), "\n")...)
		out.Close()
	} else if d.Machine {
		p := output.NewPrinter(c.stdout)
		var obj map[string]any
		if len(ans.Structured) > 0 && json.Unmarshal(ans.Structured, &obj) == nil {
			_ = p.EmitObject("code-"+strings.ReplaceAll(tool, "_", "-"), obj)
		} else {
			_ = p.EmitObject("code-"+strings.ReplaceAll(tool, "_", "-"), map[string]any{"text": ans.Text, "isError": ans.IsError})
		}
	} else if ans.IsError {
		con.Err(strings.Split(strings.TrimRight(ans.Text, "\n"), "\n")...)
	} else {
		c.printAnswer(con, inv, ans.Text, "", protocol.GraphAnswerTier{})
	}
	if ans.IsError {
		return tui.ExitFailure
	}
	return tui.ExitOK
}

// toolProject is the workspace root a tool call for dir is pinned to: the nearest workspace by
// its jk.toml, else the one the daemon finds (a project a pack recognises by its own files).
func (c *client) toolProject(ctx context.Context, dir string) string {
	project := c.workspaceRoot(dir)
	if project == dir && !fileExists(filepath.Join(dir, "jk.toml")) {
		if r := c.daemonWorkspaceRoot(ctx, dir); r != "" {
			project = r
		}
	}
	return project
}

// agentAsks reports whether inv runs in agent mode with a human-shaped stdout: the graph
// questions then answer through the MCP tool, so the agent reads the tool's text.
func (c *client) agentAsks(inv *args.Invocation) bool {
	d := c.decide(inv, true)
	return d.Agent && !d.Machine
}

func (c *client) cmdCodeUsages(ctx context.Context, inv *args.Invocation) int {
	if inv.IsSet("transitive") || inv.IsSet("max-hops") || c.agentAsks(inv) {
		return c.cmdCodeTool(ctx, inv, "Usages", "usages", map[string]any{"address": inv.Positionals()[0], "transitive": inv.IsSet("transitive"),
			"max_hops": intValue(inv, "max-hops", 0), "token_budget": intValue(inv, "budget", 0), "fresh": !inv.IsSet("no-fresh")})
	}
	var r protocol.GraphUsagesResult
	d, con, code, ok := c.codeCall(ctx, inv, "Usages", "graph/usages", func(dir string) any {
		return protocol.GraphUsagesParams{Dir: dir, Env: envMap(c.environ()), Query: inv.Positionals()[0], Budget: intValue(inv, "budget", 0), Fresh: freshParam(inv)}
	}, &r)
	defer con.Close()
	if !ok {
		return code
	}
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, s := range r.Sites {
			_ = p.EmitObject("graph-site", s)
		}
		_ = p.EmitObject("graph-usages", struct {
			Query   string                 `json:"query"`
			Targets []protocol.GraphSymbol `json:"targets,omitempty"`
			// The methods the targets implement or override: what calls one may run a target.
			Implements []protocol.GraphSymbol `json:"implements,omitempty"`
			Sites      int                    `json:"sites"`
			// The lines that may use it in code jk does not read.
			Elsewhere []protocol.GraphPlace  `json:"elsewhere,omitempty"`
			Tally     protocol.GraphTally    `json:"tally"`
			Coverage  protocol.GraphCoverage `json:"coverage"`
			Complete  bool                   `json:"complete"`
			// Why it is complete or not: the answer's completeness line.
			Completeness string `json:"completeness,omitempty"`
			Note         string `json:"note,omitempty"`
			protocol.GraphAnswerTier
		}{r.Query, r.Targets, r.Implements, len(r.Sites), r.Elsewhere, r.Tally, r.Coverage, r.Complete, r.Completeness, r.Note, r.GraphAnswerTier})
		return tui.ExitOK
	}
	c.printAnswer(con, inv, r.Text, r.Note, r.GraphAnswerTier)
	return tui.ExitOK
}

func (c *client) cmdCodeFind(ctx context.Context, inv *args.Invocation) int {
	if v, e, i, a := value(inv, "visibility"), value(inv, "extends"), value(inv, "implements"), value(inv, "annotated"); v+e+i+a != "" || c.agentAsks(inv) {
		return c.cmdCodeTool(ctx, inv, "Find", "find", map[string]any{"name": inv.Positionals()[0], "kind": strings.Join(inv.Values("kind"), ","),
			"visibility": v, "extends": e, "implements": i, "annotated": a, "token_budget": intValue(inv, "budget", 0), "fresh": !inv.IsSet("no-fresh")})
	}
	var r protocol.GraphFindResult
	d, con, code, ok := c.codeCall(ctx, inv, "Find", "graph/find", func(dir string) any {
		return protocol.GraphFindParams{Dir: dir, Env: envMap(c.environ()), Pattern: inv.Positionals()[0], Kinds: inv.Values("kind"), Budget: intValue(inv, "budget", 0), Fresh: freshParam(inv)}
	}, &r)
	defer con.Close()
	if !ok {
		return code
	}
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, s := range r.Decls {
			_ = p.EmitObject("graph-decl", s)
		}
		for _, s := range r.Anchors {
			_ = p.EmitObject("graph-anchor", s)
		}
		_ = p.EmitObject("graph-find", withTier(map[string]any{"pattern": r.Pattern, "decls": len(r.Decls), "anchors": len(r.Anchors), "coverage": r.Coverage, "complete": r.Complete, "completeness": r.Completeness}, r.Note, r.GraphAnswerTier))
		return tui.ExitOK
	}
	c.printAnswer(con, inv, r.Text, r.Note, r.GraphAnswerTier)
	return tui.ExitOK
}

func (c *client) cmdCodeOutline(ctx context.Context, inv *args.Invocation) int {
	var r protocol.GraphOutlineResult
	d, con, code, ok := c.codeCall(ctx, inv, "Outline", "graph/outline", func(dir string) any {
		f := inv.Positionals()[0]
		if !filepath.IsAbs(f) {
			f = filepath.Join(dir, f)
		}
		return protocol.GraphOutlineParams{Dir: dir, Env: envMap(c.environ()), File: f, Budget: intValue(inv, "budget", 0), Fresh: freshParam(inv)}
	}, &r)
	defer con.Close()
	if !ok {
		return code
	}
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, row := range r.Rows {
			_ = p.EmitObject("graph-outline-row", row)
		}
		for _, a := range r.Anchors {
			_ = p.EmitObject("graph-anchor", a)
		}
		_ = p.EmitObject("graph-outline", withTier(map[string]any{"file": r.File, "found": r.Found, "rows": len(r.Rows), "coverage": r.Coverage, "complete": r.Complete, "completeness": r.Completeness}, r.Note, r.GraphAnswerTier))
		return tui.ExitOK
	}
	if !r.Found {
		return c.fail(con, "Outline", "no such file in the graph: "+r.File)
	}
	c.printAnswer(con, inv, r.Text, r.Note, r.GraphAnswerTier)
	return tui.ExitOK
}

func (c *client) cmdCodeImpact(ctx context.Context, inv *args.Invocation) int {
	var r protocol.GraphImpactResult
	d, con, code, ok := c.codeCall(ctx, inv, "Impact", "graph/impact", func(dir string) any {
		return protocol.GraphImpactParams{Dir: dir, Env: envMap(c.environ()), Query: inv.Positionals(), MaxHops: intValue(inv, "hops", 0), Budget: intValue(inv, "budget", 0), Fresh: freshParam(inv)}
	}, &r)
	defer con.Close()
	if !ok {
		return code
	}
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, dep := range r.Dependents {
			_ = p.EmitObject("graph-dependent", dep)
		}
		_ = p.EmitObject("graph-impact", withTier(map[string]any{"seeds": r.Seeds, "dependents": len(r.Dependents), "cut": r.Cut, "tally": r.Tally, "coverage": r.Coverage, "complete": r.Complete, "completeness": r.Completeness}, r.Note, r.GraphAnswerTier))
		return tui.ExitOK
	}
	c.printAnswer(con, inv, r.Text, r.Note, r.GraphAnswerTier)
	return tui.ExitOK
}

// statusStopped is how many of the files a parse limit stopped the status names; the machine
// output has them all.
const statusStopped = 10

func (c *client) cmdCodeStatus(ctx context.Context, inv *args.Invocation) int {
	var r protocol.GraphStatusResult
	d, con, code, ok := c.codeCall(ctx, inv, "Graph", "graph/status", func(dir string) any {
		return protocol.GraphStatusParams{Dir: dir, Env: envMap(c.environ()), Refresh: inv.IsSet("refresh")}
	}, &r)
	defer con.Close()
	if !ok {
		return code
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("graph-status", r)
		return tui.ExitOK
	}
	t := con.OutTheme()
	lines := []string{tui.MenuWedge("Graph", r.Workspace).Line(t, 0)}
	width := c.textWidth(d)
	row := func(k, v string) { // a long value wraps under itself
		for i, l := range term.Wrap(v, max(20, width-12)) {
			if i > 0 {
				k = ""
			}
			lines = append(lines, "  "+padRight(k, 10)+l)
		}
	}
	if r.Active {
		row("Active", "yes, until "+time.UnixMilli(r.ActiveUntil).Format("2006-01-02")+": builds keep the graph current")
	} else {
		row("Active", "no: builds skip the graph until a graph question or an agent session uses it")
	}
	if r.State == "none" {
		row("State", "not indexed yet: --refresh or any graph question indexes it")
	} else {
		row("Files", strconv.Itoa(r.Files)+" ("+strconv.Itoa(r.ExactFiles)+" with exact facts, "+strconv.Itoa(r.SyntacticFiles)+" syntactic only, "+strconv.Itoa(r.OutlineFiles)+" outline only, "+strconv.Itoa(r.PartialFiles)+" partial)")
		if n := len(r.StoppedFiles); n > 0 {
			list := strings.Join(r.StoppedFiles[:min(n, statusStopped)], ", ")
			if n > statusStopped {
				list += " and " + strconv.Itoa(n-statusStopped) + " more"
			}
			row("Stopped", "a parse stopped at its limit in "+list+": what is past it is missing from answers")
		}
		row("Graph", strconv.Itoa(r.Nodes)+" nodes, "+strconv.Itoa(r.Edges)+" edges")
		if r.Tier != "" {
			tier := r.Tier
			if n := r.SyntacticFiles; tier == "exact" && n > 0 {
				tier += " (no type checker reads the " + strconv.Itoa(n) + " syntactic only: no build compiles them, or no pack here checks their language)"
			}
			row("Tier", tier)
		}
		if r.IndexMs > 0 {
			row("Indexed", historyDuration(r.IndexMs)+" "+ago(r.IndexedAt, c.clock()().UnixMilli()))
		}
		if r.RefreshedAt > 0 {
			row("Refreshed", historyDuration(r.RefreshMs)+" "+ago(r.RefreshedAt, c.clock()().UnixMilli()))
		}
		for _, m := range r.Members {
			v := "syntactic only"
			if m.Exact {
				v = "exact"
			}
			if m.Note != "" {
				v += " (" + m.Note + ")"
			}
			row("Member", cmp.Or(m.Member, ".")+": "+v)
		}
	}
	con.Out(lines...)
	if r.Note != "" {
		con.Hint(r.Note)
	}
	return tui.ExitOK
}

// withTier adds an answer's note and tier to its -O jsonl summary.
func withTier(m map[string]any, note string, t protocol.GraphAnswerTier) map[string]any {
	if note != "" {
		m["note"] = note
	}
	if t.Tier != "" {
		m["tier"] = t.Tier
	}
	if len(t.Passes) > 0 {
		m["passes"] = t.Passes
	}
	if t.AskAgainMs > 0 {
		m["askAgainMs"] = t.AskAgainMs
	}
	if t.Lead != "" {
		m["lead"] = t.Lead
	}
	if t.MemoryWaitMs > 0 {
		m["memoryWaitMs"] = t.MemoryWaitMs
	}
	return m
}

func padRight(s string, n int) string {
	if len(s) >= n {
		return s + " "
	}
	return s + strings.Repeat(" ", n-len(s))
}

// freshParam is --no-fresh as a graph question's fresh parameter (nil: the default, fresh).
func freshParam(inv *args.Invocation) *bool {
	if !inv.IsSet("no-fresh") {
		return nil
	}
	f := false
	return &f
}

// propagateArg is signature's --propagate as the tool takes it: the levels of callers, 0 for none.
func propagateArg(inv *args.Invocation) int {
	v, ok := inv.Value("propagate")
	if !ok {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(v))
	return n
}
