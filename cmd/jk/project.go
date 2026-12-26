package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// Starting and importing projects (the project/* family, answered by the packs through jkd).
// `jk new [dir]` (alias create) makes a project from a pack's template: inside a project it is a
// new member, listed in the root's [workspace] members; on its own it is wired for coding agents
// as `jk agents` wires one. `jk init` is `jk new .`. `jk template list` shows the templates,
// `jk template lint` checks template sources. `jk import [file]` writes jk.toml from another
// tool's build file (a pom.xml, a Gradle build): the pack that recognises the file converts it.

// defaultTemplate is what `jk new` renders with no template named, as the earlier client did.
const defaultTemplate = "app"

func (c *client) projectCommands() []*args.Command {
	newOpts := func() []args.Opt {
		return []args.Opt{
			args.Value("<NAME>", "Project name (default: the directory's name)", "-W", "--name"),
			args.Value("<GROUP>", "The project's group or namespace (a template's group question)", "-U", "--group"),
			args.Value("<LANG>", "The language of the template (the harnesses' words)", "-l", "--lang"),
			args.Value("<REF>", "Template: an id from jk template list, a path or a URL (default app)", "-t", "--template"),
			args.Value("<K=V>", "Answer a template question (repeatable)", "-p", "--param").Repeat(),
			args.Value("<LAYOUT>", "The source tree's shape, the template's word (traditional, simple)", "-L", "--layout"),
			args.Flag("The app template (the default); --no-executable is -t library", "-e", "--executable").Negate(),
			args.Flag("The build-plugin template: -t plugin", "-P", "--plugin"),
			args.Flag("A project of its own, even inside a workspace", "-N", "--no-member"),
			args.Flag("Show what would be written; write nothing", "--dry-run"),
		}
	}
	return []*args.Command{
		{
			Name: "new", Aliases: []string{"create"}, Help: "Create a project (or a workspace member) from a template", OutputFormats: machineFormats,
			Params:  []args.Param{{Name: "dir", Help: "The project's directory (default: <name> here)", Arity: args.ZeroOrOne}},
			Options: newOpts(),
			Run:     c.cmdNew,
		},
		{
			Name: "init", Help: "Make this directory a project from a template (jk new .)", OutputFormats: machineFormats,
			Options: newOpts(),
			Run: func(ctx context.Context, inv *args.Invocation) int {
				return c.newProject(ctx, inv, ".")
			},
		},
		{
			Name: "template", Help: "List and lint project templates",
			Subcommands: []*args.Command{
				{
					Name: "list", Aliases: []string{"ls"}, Help: "The templates jk new can render", OutputFormats: machineFormats,
					Options: []args.Opt{args.Value("<LANG>", "Only this language's templates", "-l", "--lang")},
					Run:     c.cmdTemplateList,
				},
				{
					Name: "lint", Help: "Lint templates the way jk new's catalogue does", OutputFormats: machineFormats,
					Params: []args.Param{{Name: "dir", Help: "A template, or a tree of them (default .)", Arity: args.ZeroOrMore}},
					Run:    c.cmdTemplateLint,
				},
			},
		},
		{
			Name: "import", Help: "Write jk.toml from another build tool's files (those a harness reads)", OutputFormats: machineFormats,
			Params: []args.Param{{Name: "file", Help: "The build file (default: the one found here; of two tools', the one whose wrapper is here)", Arity: args.ZeroOrOne}},
			Options: []args.Opt{
				args.Value("<FILE>", "Path to write jk.toml", "-t", "--out"),
				args.Value("<FILE>", "Path to write the import report", "-R", "--report"),
				args.Value("<ID>", "Activate the build's profiles by id (repeatable, comma-separated)", "-P", "--activate-profiles").Repeat(),
				args.Flag("Overwrite an existing jk.toml", "-e", "--overwrite"),
				args.Flag("Print the plan; write nothing", "-U", "--dry-run"),
			},
			Run: c.cmdImport,
		},
	}
}

func (c *client) cmdNew(ctx context.Context, inv *args.Invocation) int {
	dir := ""
	if pos := inv.Positionals(); len(pos) > 0 {
		dir = pos[0]
	}
	return c.newProject(ctx, inv, dir)
}

// newRefusal is why the flags cannot make one request, or "".
func newRefusal(inv *args.Invocation) string {
	t, _ := inv.Value("template")
	exec, execGiven := inv.Flag("executable")
	plugin := inv.IsSet("plugin")
	execFlag := ""
	if execGiven {
		execFlag = "--no-executable"
		if exec {
			execFlag = "-e"
		}
	}
	if plugin && execFlag != "" {
		return execFlag + " and --plugin both pick a template; keep one"
	}
	if t != "" && (plugin || execFlag != "") {
		f := execFlag
		if plugin {
			f = "--plugin"
		}
		return f + " and -t both pick a template; keep one"
	}
	return ""
}

// templateOf is the template the flags name: -t, -P, -e/--no-executable, else the default.
func templateOf(inv *args.Invocation) string {
	if t, _ := inv.Value("template"); t != "" {
		return t
	}
	if inv.IsSet("plugin") {
		return "plugin"
	}
	if exec, given := inv.Flag("executable"); given && !exec {
		return "library"
	}
	return defaultTemplate
}

func (c *client) newProject(ctx context.Context, inv *args.Invocation, dirArg string) int {
	title := "New"
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	if r := newRefusal(inv); r != "" {
		con.Fail(title, r)
		return tui.ExitUsage
	}
	cwd, err := c.jobDir(inv)
	if err != nil {
		return c.fail(con, title, err.Error())
	}
	params := map[string]string{}
	for _, kv := range inv.Values("param") {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || strings.TrimSpace(k) == "" {
			con.Fail(title, "--param expects key=value, got: "+kv)
			return tui.ExitUsage
		}
		params[strings.TrimSpace(k)] = v
	}
	name, _ := inv.Value("name")
	if g, _ := inv.Value("group"); g != "" {
		params["group"] = g
	}
	if name == "" {
		name = params["name"]
	}
	target := ""
	switch {
	case dirArg == "." || dirArg == "./":
		target = cwd
		if name == "" {
			name = filepath.Base(cwd)
		}
	case dirArg != "":
		target = dirArg
		if !filepath.IsAbs(target) {
			target = filepath.Join(cwd, target)
		}
		if name == "" {
			name = filepath.Base(target)
		}
	default:
		if name == "" {
			name = templateBase(templateOf(inv))
		}
		target = filepath.Join(cwd, name)
	}
	target = filepath.Clean(target)
	lang, _ := inv.Value("lang")
	layout, _ := inv.Value("layout")
	req := protocol.NewProjectParams{
		Dir: cwd, Target: target, Name: name, Template: templateOf(inv), Lang: lang, Layout: layout,
		Params: params, NoMember: inv.IsSet("no-member"), DryRun: inv.IsSet("dry-run"), Offline: inv.IsSet("offline"),
		Env: envMap(c.environ()),
	}
	conn, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		return c.fail(con, title, errText(err))
	}
	defer conn.Close()
	var r protocol.NewProjectResult
	if err := conn.Call(ctx, "project/new", req, &r); err != nil {
		return c.fail(con, title, belowDir(d, cwd, projectError(err)))
	}
	var wired *protocol.AgentsSetupResult
	if r.Workspace == "" && !req.DryRun {
		var a protocol.AgentsSetupResult
		if err := conn.Call(ctx, "agents/setup", protocol.AgentsSetupParams{Dir: r.Dir, Mode: c.agentsMode(false), Present: c.present()}, &a); err != nil {
			r.Notes = append(r.Notes, "agents not wired: "+projectError(err))
		} else {
			wired = &a
		}
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("new", struct {
			protocol.NewProjectResult
			Agents *protocol.AgentsSetupResult `json:"agents,omitempty"`
		}{r, wired})
		return tui.ExitOK
	}
	rel := relWithin(cwd, r.Dir)
	if req.DryRun {
		con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, title, fmt.Sprintf("Dry run of %s (template %s): nothing written", rel, r.Template)))
		for _, f := range r.Files {
			con.Out("  would write " + f)
		}
		if r.Manifest != "" {
			con.Out("", "  jk.toml:")
			for _, l := range strings.Split(strings.TrimRight(r.Manifest, "\n"), "\n") {
				con.Out("    " + l)
			}
		}
		return tui.ExitOK
	}
	msg := fmt.Sprintf("Applied template %s (%s) → %s", r.Template, fileCount(len(r.Files)), rel)
	chip := "New Project"
	if r.Workspace != "" {
		chip = "New Member"
		msg += ", listed in " + relWithin(cwd, filepath.Join(r.Workspace, "jk.toml"))
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, chip, msg))
	if wired != nil {
		con.Out(wiredSummary(con.OutTheme(), wired, c.boolSetting(inv, "verbose"))...)
		con.Hint(wired.Notes...)
	}
	con.Hint(r.Notes...)
	return tui.ExitOK
}

// wiredSummary is what jk new says of the agents it wired: one line naming them and counting the
// files, each file under verbose (jk agents lists them too).
func wiredSummary(t tui.Theme, w *protocol.AgentsSetupResult, verbose bool) []string {
	if len(w.Changes) == 0 {
		return nil
	}
	who := strings.Join(w.Wired, ", ")
	if who == "" {
		who = "AGENTS.md only"
	}
	out := []string{fmt.Sprintf("  agents: %s %s", nameFew(w.Wired, who), t.Dim("("+fileCount(len(w.Changes))+")"))}
	if verbose {
		for _, ch := range w.Changes {
			out = append(out, t.Dim(fmt.Sprintf("    %s %s", ch.Change, ch.File)))
		}
	}
	return out
}

// namedAgents is how many agents a person's line names; the record names them all.
const namedAgents = 4

// nameFew is the names a line has room for, the rest counted ("claude, cursor, vscode, gemini and
// 10 more"); all is the line's text when there are no more than that.
func nameFew(names []string, all string) string {
	if len(names) <= namedAgents+1 {
		return all
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:namedAgents], ", "), len(names)-namedAgents)
}

// templateBase is the name a template gives a project nobody named: its last path element,
// without .g8.
func templateBase(ref string) string {
	b := filepath.Base(strings.TrimRight(ref, "/"))
	return strings.TrimSuffix(b, ".g8")
}

// agentsMode is the agents/setup mode: --all, else JK_AGENTS (all, none), else detect.
func (c *client) agentsMode(all bool) string {
	if all {
		return string(agents.All)
	}
	v, _ := c.env("JK_AGENTS")
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "all":
		return string(agents.All)
	case "none":
		return string(agents.None)
	}
	return ""
}

// belowDir is a pack's message as a person in dir reads it: a path below dir is said from there, as
// the person types it. -O jsonl keeps the message as the pack wrote it.
func belowDir(d output.Decision, dir, msg string) string {
	if d.Machine {
		return msg
	}
	// jkd names a directory by its real path, which the shell may spell otherwise.
	if real := osfile.RealPath(dir); real != dir {
		msg = cutPrefixes(real, msg)
	}
	return cutPrefixes(dir, msg)
}

// cutPrefixes is msg without dir where one of its paths begins with it.
func cutPrefixes(dir, msg string) string {
	if len(dir) < 2 {
		return msg
	}
	prefix := strings.TrimSuffix(dir, string(filepath.Separator)) + string(filepath.Separator)
	var b strings.Builder
	for {
		i := strings.Index(msg, prefix)
		if i < 0 {
			return b.String() + msg
		}
		b.WriteString(msg[:i])
		// Only where the path begins: /a/b/ inside /mnt/a/b/ is another directory.
		if r, _ := utf8.DecodeLastRuneInString(msg[:i]); i > 0 && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("._-/\\:", r)) {
			b.WriteString(prefix)
		}
		msg = msg[i+len(prefix):]
	}
}

// relWithin is p relative to base when p is base or below it (relUnder), else p as it is.
func relWithin(base, p string) string {
	if r, ok := relUnder(base, p); ok {
		return r
	}
	return p
}

// relUnder is p relative to base when p is base or below it. They are compared as written, then
// by their real paths: jkd names every directory by its real path (a workspace is one directory
// however it is reached), while base is often the working directory as the person's shell spells
// it ($PWD, through a link such as macOS's /var).
func relUnder(base, p string) (string, bool) {
	if r, ok := below(base, p); ok {
		return r, true
	}
	return below(osfile.RealPath(base), osfile.RealPath(p))
}

// below is p relative to base when, as written, p is base or below it.
func below(base, p string) (string, bool) {
	r, err := filepath.Rel(base, p)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", false
	}
	return r, true
}

// projectError is an error's message without the RPC wrapping.
func projectError(err error) string {
	if re, ok := err.(*rpc.Error); ok {
		return re.Message
	}
	return errText(err)
}

func (c *client) cmdTemplateList(ctx context.Context, inv *args.Invocation) int {
	lang, _ := inv.Value("lang")
	var r protocol.TemplatesResult
	d, con, code, ok := c.codeCall(ctx, inv, "Templates", "project/templates", func(dir string) any {
		return protocol.TemplatesParams{Dir: dir, Lang: lang, Env: envMap(c.environ())}
	}, &r)
	defer con.Close()
	if !ok {
		return code
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("templates", r)
		return tui.ExitOK
	}
	w := 0
	for _, t := range r.Templates {
		w = max(w, len(t.ID))
	}
	// A description is cut to the line (-O jsonl carries it whole).
	cols, room := c.textWidth(d), c.textWidth(d)
	if !con.OutTheme().ANSI {
		room -= 2 // plain output spells the ellipsis "..."
	}
	for _, t := range r.Templates {
		line := fmt.Sprintf("  %s  %-8s %s", padRight(t.ID, w), t.Language, t.Description)
		if term.Columns(line) > cols {
			line = term.Truncate(line, room, tui.GlyphEllipsis)
		}
		con.Out(line)
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Templates", fmt.Sprintf("%d templates (jk new -t <id>)", len(r.Templates))))
	return tui.ExitOK
}

func (c *client) cmdTemplateLint(ctx context.Context, inv *args.Invocation) int {
	var r protocol.TemplateLintResult
	d, con, code, ok := c.codeCall(ctx, inv, "Template", "project/lint", func(dir string) any {
		return protocol.TemplateLintParams{Dir: dir, Paths: inv.Positionals(), Env: envMap(c.environ())}
	}, &r)
	defer con.Close()
	if !ok {
		return code
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("lint", r)
		if len(r.Failures) > 0 {
			return tui.ExitFailure
		}
		return tui.ExitOK
	}
	for _, f := range r.Failures {
		con.Err(f)
	}
	n := fmt.Sprintf("%d templates", r.Checked)
	if r.Checked == 1 {
		n = "1 template"
	}
	if len(r.Failures) == 0 {
		con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Template", n+" pass lint"))
		return tui.ExitOK
	}
	return c.fail(con, "Template", fmt.Sprintf("%d failures in %s", len(r.Failures), n))
}

// importNotice is jk import's first line: what running it lets happen.
const importNotice = "import runs a Gradle build's scripts, or fetches a POM's parents"

func (c *client) cmdImport(ctx context.Context, inv *args.Invocation) int {
	title := "Import"
	var profiles []string
	for _, v := range inv.Values("activate-profiles") {
		for _, id := range strings.Split(v, ",") {
			if id = strings.TrimSpace(id); id != "" {
				profiles = append(profiles, id)
			}
		}
	}
	abs := func(cwd, p string) string {
		if p == "" || filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(cwd, p)
	}
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	cwd, err := c.jobDir(inv)
	if err != nil {
		return c.fail(con, title, err.Error())
	}
	out, _ := inv.Value("out")
	report, _ := inv.Value("report")
	src := ""
	if pos := inv.Positionals(); len(pos) > 0 {
		src = abs(cwd, pos[0])
		if _, err := os.Stat(src); err != nil {
			return c.fail(con, title, "source not found: "+pos[0])
		}
	}
	req := protocol.ImportParams{Dir: cwd, Source: src, Out: abs(cwd, out), Report: abs(cwd, report), Profiles: profiles,
		Overwrite: inv.IsSet("overwrite"), DryRun: inv.IsSet("dry-run"), Offline: inv.IsSet("offline"), Env: envMap(c.environ())}
	// Running jk import is the consent; it says first what it consents to.
	con.ErrHint(importNotice)
	conn, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		return c.fail(con, title, errText(err))
	}
	defer conn.Close()
	var r protocol.ImportResult
	if err := conn.Call(ctx, "project/import", req, &r); err != nil {
		return c.fail(con, title, belowDir(d, cwd, projectError(err)))
	}
	var wired *protocol.AgentsSetupResult
	if r.Exit == 0 && !req.DryRun && out == "" {
		var a protocol.AgentsSetupResult
		if err := conn.Call(ctx, "agents/setup", protocol.AgentsSetupParams{Dir: filepath.Dir(r.Source), Mode: c.agentsMode(false), Present: c.present()}, &a); err == nil {
			wired = &a
		} else {
			r.Issues = append(r.Issues, "agents not wired: "+projectError(err))
		}
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("import", struct {
			protocol.ImportResult
			Agents *protocol.AgentsSetupResult `json:"agents,omitempty"`
		}{r, wired})
		if r.Exit != 0 {
			return r.Exit
		}
		return tui.ExitOK
	}
	verb := "wrote"
	if req.DryRun {
		verb = "would write"
	}
	for _, w := range r.Wrote {
		con.Out("  " + verb + " " + relWithin(cwd, w))
	}
	if wired != nil {
		con.Out(wiredSummary(con.OutTheme(), wired, c.boolSetting(inv, "verbose"))...)
	}
	if r.Report != "" {
		con.Out("  report " + relWithin(cwd, r.Report))
	}
	for _, is := range r.Issues {
		con.Warn(title, belowDir(d, cwd, is))
	}
	if r.Exit != 0 {
		msg := r.Error
		if msg == "" {
			msg = fmt.Sprintf("the import stopped (exit %d)", r.Exit)
		}
		c.fail(con, title, belowDir(d, cwd, msg))
		return r.Exit
	}
	name := relWithin(cwd, filepath.Dir(r.Source))
	if req.DryRun {
		con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, title, "Dry run of "+name+": nothing written"))
	} else {
		con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, title, "Imported "+filepath.Base(r.Source)+" into "+name))
	}
	return tui.ExitOK
}
