package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/internal/trust"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// `jk tool` (and jkx, which is `jk tool run`) runs and installs tools by what the user writes: a
// package coordinate (com.example:tool:1.2.0, g:a@latest). jkd asks the packs that serve
// tool/resolve, in turn, for the program the spec names (the Java pack resolves a Maven
// coordinate with the Java engine's ToolResolver: the jar's closure in jk's store and its
// Main-Class); the client runs it with its own terminal, environment and working directory, as jk
// run does. A URL is code from the network: it runs only from a prefix `jk trust add` allowed.
//
// An installed tool is <home>/tools/<name>/tool.json (what was resolved) and a launcher,
// <home>/bin/<name> (a .cmd on Windows), that has jk start the same program from it (jk tool exec),
// with the environment jk tool run gives it; jk tool list, uninstall and dir read that layout.

func toolCommand(c *client) *args.Command {
	with := args.Value("<SPEC>", "An extra package on the tool's path (repeatable)", "-w", "--with").Repeat()
	main := args.Value("<ENTRY>", "Override the tool's entry point (a Main-Class)", "-T", "--main")
	run := &args.Command{
		Name: "run", Help: "Run a tool by coordinate (jkx <TOOL> [ARGS...])", Passthrough: true,
		Options: []args.Opt{with, main},
		Params:  []args.Param{{Name: "ARGS", Help: "The tool, then its arguments", Arity: args.ZeroOrMore}},
		Run:     c.cmdToolRun,
	}
	return &args.Command{Name: "tool", Help: "Run and install tools by coordinate (jkx)",
		Subcommands: []*args.Command{run,
			{
				Name: "exec", Hidden: true, Help: "Run an installed tool (its launcher's)", Passthrough: true,
				Params: []args.Param{{Name: "ARGS", Help: "The tool's tool.json, then its arguments", Arity: args.ZeroOrMore}},
				Run:    c.cmdToolExec,
			},
			{
				Name: "install", Help: "Install a tool's launcher in <home>/bin", OutputFormats: machineFormats,
				Params:  []args.Param{{Name: "tool", Help: "The tool (a coordinate)", Arity: args.One}},
				Options: []args.Opt{with, main, args.Value("<NAME>", "The launcher's name (default the tool's)", "-n", "--name")},
				Run:     c.cmdToolInstall,
			},
			{Name: "list", Help: "The installed tools", OutputFormats: machineFormats, Run: c.cmdToolList},
			{
				Name: "uninstall", Help: "Remove an installed tool and its launcher", OutputFormats: machineFormats,
				Params: []args.Param{{Name: "name", Help: "The tool's launcher name", Arity: args.One}},
				Run:    c.cmdToolUninstall,
			},
			{
				Name: "dir", Help: "Where tools are installed (or one tool's directory)",
				Params: []args.Param{{Name: "name", Help: "An installed tool", Arity: args.ZeroOrOne}},
				Run:    c.cmdToolDir,
			},
		},
		Default: run}
}

// installedTool is <home>/tools/<name>/tool.json.
type installedTool struct {
	Name     string   `json:"name"`
	Spec     string   `json:"spec"`
	Pack     string   `json:"pack"`
	Identity string   `json:"identity"`
	Argv     []string `json:"argv"`
	// Env, EnvDefault and ArgvDefault are protocol.ToolResolveResult's: what the program gets
	// beside its arguments, the defaults by the environment of each run.
	Env         map[string]string `json:"env,omitempty"`
	EnvDefault  map[string]string `json:"envDefault,omitempty"`
	ArgvDefault []string          `json:"argvDefault,omitempty"`
	Launcher    string            `json:"launcher"`
}

func (c *client) toolsDir() string { return filepath.Join(c.jkHome(), "tools") }
func (c *client) binDir() string   { return filepath.Join(c.jkHome(), "bin") }

// errUntrusted is a URL no trusted prefix covers (exit 2, a usage error).
var errUntrusted = errors.New("is not a trusted source")

var launcherName = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`) })

// resolveTool asks jkd for the program spec names, after the trust gate for a URL.
func (c *client) resolveTool(ctx context.Context, inv *args.Invocation, spec string, with []string, main string) (protocol.ToolResolveResult, string, error) {
	var r protocol.ToolResolveResult
	if trust.IsURL(spec) {
		s, err := trust.Load(filepath.Join(c.jkHome(), "state"))
		if err != nil {
			return r, "", err
		}
		if !s.Trusted(spec) {
			return r, "", fmt.Errorf("%s %w. Trust it first: jk trust add %s", secrets.WithoutLogins(spec), errUntrusted, trust.Suggested(spec))
		}
	}
	dir, err := c.jobDir(inv)
	if err != nil {
		return r, "", err
	}
	conn, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		return r, "", errors.New(errText(err))
	}
	defer conn.Close()
	err = conn.Call(ctx, "tool/resolve", protocol.ToolResolveParams{Spec: spec, With: with, Main: main, Dir: dir,
		Offline: c.boolSetting(inv, "offline"), Env: envMap(c.environ())}, &r)
	if err != nil && trust.IsURL(spec) && strings.Contains(err.Error(), "no pack knows") {
		return r, "", errors.New("running a tool from a URL is not built in this jk (only the trust gate for one is): " + secrets.WithoutLogins(spec))
	}
	if err != nil {
		return r, "", errors.New(journalError("tool/resolve", err))
	}
	return r, dir, nil
}

func (c *client) cmdToolRun(ctx context.Context, inv *args.Invocation) int {
	pos := inv.Positionals()
	if len(pos) == 0 || pos[0] == "--help" || pos[0] == "-h" {
		fmt.Fprintln(c.stdout, "Usage: jk tool run [--with <SPEC>] [--main <ENTRY>] <TOOL> [ARGS...] (jkx <TOOL> [ARGS...])\n\n"+
			"Run a tool by coordinate (group:artifact[:version], group:artifact@<selector>); a URL only from a trusted prefix (jk trust).")
		if len(pos) == 0 {
			return 2
		}
		return 0
	}
	r, _, err := c.resolveTool(ctx, inv, pos[0], inv.Values("with"), value(inv, "main"))
	if err != nil {
		exit := tui.ExitFailure
		if errors.Is(err, errUntrusted) {
			exit = 2
		}
		return c.failAlone(inv, "Tool", err.Error(), exit)
	}
	return c.startTool(inv, installedTool{Name: r.Name, Argv: r.Argv, Env: r.Env, EnvDefault: r.EnvDefault, ArgvDefault: r.ArgvDefault}, pos[1:])
}

// startTool runs t with extra after its own arguments, its defaults taken where this environment leaves them.
func (c *client) startTool(inv *args.Invocation, t installedTool, extra []string) int {
	argv := withArgvDefaults(t.Argv, t.ArgvDefault, os.LookupEnv)
	return c.runProgramEnv(inv, &protocol.RunCommand{Program: t.Name, Argv: argv}, extra, withEnvDefaults(t.Env, t.EnvDefault, os.LookupEnv))
}

// cmdToolExec is what a launcher runs: the program of the tool.json it names.
func (c *client) cmdToolExec(_ context.Context, inv *args.Invocation) int {
	pos := inv.Positionals()
	if len(pos) == 0 || pos[0] == "--help" {
		fmt.Fprintln(c.stdout, "Usage: jk tool exec <tool.json> [ARGS...]: what an installed tool's launcher runs")
		if len(pos) == 0 {
			return args.ExitUsage
		}
		return 0
	}
	t, err := readTool(pos[0])
	if err == nil && len(t.Argv) == 0 {
		err = errors.New("it names no program")
	}
	if err != nil {
		return c.failAlone(inv, "Tool", fmt.Sprintf("%s: %v (install the tool again: jk tool install)", pos[0], err), tui.ExitFailure)
	}
	return c.startTool(inv, t, pos[1:])
}

func (c *client) cmdToolInstall(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	spec := inv.Positionals()[0]
	r, _, err := c.resolveTool(ctx, inv, spec, inv.Values("with"), value(inv, "main"))
	if err != nil {
		return c.fail(con, "Tool", err.Error())
	}
	name := value(inv, "name")
	if name == "" {
		name = r.Name
	}
	if !launcherName().MatchString(name) {
		return c.fail(con, "Tool", fmt.Sprintf("'%s' is no launcher name (letters, digits, . _ -): pass --name", name))
	}
	if strings.EqualFold(name, "jk") || strings.EqualFold(name, args.JkxName) {
		return c.fail(con, "Tool", "'"+name+"' is jk's own name: pass --name another")
	}
	dir := filepath.Join(c.toolsDir(), name)
	record := filepath.Join(dir, "tool.json")
	old, err := readTool(record)
	if err == nil && !inv.IsSet("force") {
		return c.fail(con, "Tool", "a tool named '"+name+"' is installed: jk tool uninstall "+name+", or pass -F (--force) to replace it")
	}
	launcher, body, err := c.launcherFor(name, record, runtime.GOOS == "windows")
	if err != nil {
		return c.fail(con, "Tool", err.Error())
	}
	if _, err := os.Lstat(launcher); err == nil && old.Launcher != launcher {
		return c.fail(con, "Tool", launcher+" is there and jk tool install did not write it: move it away, or pass --name another")
	}
	t := installedTool{Name: name, Spec: spec, Pack: r.Pack, Identity: r.Identity, Argv: r.Argv,
		Env: r.Env, EnvDefault: r.EnvDefault, ArgvDefault: r.ArgvDefault, Launcher: launcher}
	b, _ := json.MarshalIndent(t, "", "  ")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return c.fail(con, "Tool", err.Error())
	}
	if err := os.MkdirAll(filepath.Dir(launcher), 0o755); err != nil {
		return c.fail(con, "Tool", err.Error())
	}
	if err := transport.WriteOwnerOnly(record, append(b, '\n')); err != nil {
		return c.fail(con, "Tool", err.Error())
	}
	if err := cas.WriteFileAtomic(launcher, []byte(body), 0o755); err != nil {
		return c.fail(con, "Tool", err.Error())
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("tool", t)
		return tui.ExitOK
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Tool", fmt.Sprintf("Installed %s (%s) as %s", name, r.Identity, launcher)))
	if !dirOnPath(c.binDir()) {
		con.Hint(c.binDir() + " is not on PATH")
	}
	return tui.ExitOK
}

// launcherFor is the path and text of name's launcher, which has jk run record (a tool.json): a
// shell script, or a .cmd on Windows. It starts the jk beside it, so it goes with jk's updates, or
// this one when the home has none.
func (c *client) launcherFor(name, record string, windows bool) (path, body string, err error) {
	exe := filepath.Join(c.binDir(), "jk")
	if windows {
		exe += ".exe"
	}
	if _, err := os.Stat(exe); err != nil {
		if exe, err = executable(); err != nil {
			return "", "", err
		}
	}
	if windows {
		// In a batch file %% is one %, and inside quotes nothing else is special.
		q := func(s string) string { return `"` + strings.ReplaceAll(s, "%", "%%") + `"` }
		return filepath.Join(c.binDir(), name+".cmd"), "@echo off\r\n" + q(exe) + " tool exec " + q(record) + " %*\r\n", nil
	}
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	return filepath.Join(c.binDir(), name), "#!/bin/sh\n# Installed by jk tool install; jk tool uninstall " + name + " removes it.\n" +
		"exec " + q(exe) + " tool exec " + q(record) + " \"$@\"\n", nil
}

// readTool reads a tool.json.
func readTool(path string) (t installedTool, err error) {
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, &t)
	}
	return t, err
}

func dirOnPath(dir string) bool {
	return slices.ContainsFunc(filepath.SplitList(os.Getenv("PATH")), func(p string) bool { return filepath.Clean(p) == filepath.Clean(dir) })
}

func (c *client) installedTools() ([]installedTool, error) {
	ents, err := os.ReadDir(c.toolsDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []installedTool
	for _, e := range ents {
		if t, err := readTool(filepath.Join(c.toolsDir(), e.Name(), "tool.json")); err == nil && t.Name != "" {
			out = append(out, t)
		}
	}
	return out, nil
}

func (c *client) cmdToolList(_ context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	ts, err := c.installedTools()
	if err != nil {
		return c.fail(con, "Tool", err.Error())
	}
	if d.Machine {
		for _, t := range ts {
			_ = output.NewPrinter(c.stdout).EmitObject("tool", t)
		}
		return tui.ExitOK
	}
	for _, t := range ts {
		con.Out(fmt.Sprintf("  %-24s %s", t.Name, t.Identity))
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Tool", fmt.Sprintf("%d installed tools in %s", len(ts), c.toolsDir())))
	return tui.ExitOK
}

func (c *client) cmdToolUninstall(_ context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	name := inv.Positionals()[0]
	if !launcherName().MatchString(name) {
		return c.fail(con, "Tool", "'"+name+"' is no tool name")
	}
	dir := filepath.Join(c.toolsDir(), name)
	b, err := os.ReadFile(filepath.Join(dir, "tool.json"))
	if errors.Is(err, os.ErrNotExist) {
		return c.fail(con, "Tool", "no tool named '"+name+"' is installed (jk tool list)")
	}
	if err != nil {
		return c.fail(con, "Tool", err.Error())
	}
	var t installedTool
	_ = json.Unmarshal(b, &t)
	// Only a launcher in jk's own bin directory is removed: tool.json names nothing else.
	if t.Launcher != "" && filepath.Dir(t.Launcher) == filepath.Clean(c.binDir()) {
		_ = os.Remove(t.Launcher)
	}
	if err := os.RemoveAll(dir); err != nil {
		return c.fail(con, "Tool", osfile.Plain(err).Error())
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("tool", map[string]any{"name": name, "removed": true})
		return tui.ExitOK
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Tool", "Uninstalled "+name))
	return tui.ExitOK
}

func (c *client) cmdToolDir(_ context.Context, inv *args.Invocation) int {
	dir := c.toolsDir()
	if pos := inv.Positionals(); len(pos) == 1 {
		dir = filepath.Join(dir, pos[0])
		if _, err := os.Stat(filepath.Join(dir, "tool.json")); err != nil {
			return c.failAlone(inv, "Tool", "no tool named '"+pos[0]+"' is installed (jk tool list)", tui.ExitFailure)
		}
	}
	fmt.Fprintln(c.stdout, dir)
	return tui.ExitOK
}

// ---- trust ----

func (c *client) trustCommands() []*args.Command {
	prefix := args.Param{Name: "prefix", Help: "A URL prefix (scheme, host, path; matched at a path segment)", Arity: args.One}
	return []*args.Command{{
		Name: "trust", Help: "URL prefixes and build plugins allowed to supply code jk runs",
		Subcommands: []*args.Command{
			{Name: "add", Help: "Trust a URL prefix", OutputFormats: machineFormats, Params: []args.Param{prefix}, Run: c.cmdTrustAdd},
			{Name: "plugin", Help: "Trust a third-party build plugin by its jar's bytes (sha256:<hex>)", OutputFormats: machineFormats,
				Params: []args.Param{{Name: "plugin", Help: "sha256:<hex> of a jar pinned by path", Arity: args.One}}, Run: c.cmdTrustPlugin},
			{Name: "remove", Help: "Stop trusting a URL prefix or a plugin", OutputFormats: machineFormats, Params: []args.Param{{Name: "entry", Help: "A trusted URL prefix or plugin, as jk trust list shows it", Arity: args.One}}, Run: c.cmdTrustRemove},
			{Name: "list", Help: "The trusted prefixes and plugins", OutputFormats: machineFormats, Run: c.cmdTrustList},
		},
	}}
}

func (c *client) trustSources() (*trust.Sources, error) {
	return trust.Load(filepath.Join(c.jkHome(), "state"))
}

func (c *client) trustPlugins() (*trust.Plugins, error) {
	return trust.LoadPlugins(filepath.Join(c.jkHome(), "state"))
}

func (c *client) cmdTrustAdd(_ context.Context, inv *args.Invocation) int {
	return c.trustEdit(inv, true)
}
func (c *client) cmdTrustRemove(_ context.Context, inv *args.Invocation) int {
	if trust.IsPluginKey(inv.Positionals()[0]) {
		return c.trustPluginEdit(inv, false)
	}
	return c.trustEdit(inv, false)
}

// cmdTrustPlugin records consent for a third-party build plugin in <home>/state/trusted-plugins.toml:
// a jar pinned by path is trusted by its bytes (sha256:<hex>), so a changed jar is untrusted again.
func (c *client) cmdTrustPlugin(_ context.Context, inv *args.Invocation) int {
	return c.trustPluginEdit(inv, true)
}

func (c *client) trustPluginEdit(inv *args.Invocation, add bool) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	ps, err := c.trustPlugins()
	if err != nil {
		return c.fail(con, "Trust", err.Error())
	}
	raw := strings.TrimSpace(inv.Positionals()[0])
	shown, action := raw, "remove"
	var changed bool
	if add {
		action = "add"
		if shown, err = trust.PluginKey(raw); err != nil {
			return c.failWith(con, "Trust", tui.ExitUsage, err.Error())
		}
		changed, err = ps.Add(shown)
	} else {
		changed, err = ps.Remove(raw)
	}
	if err != nil {
		return c.fail(con, "Trust", err.Error())
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("trust", map[string]any{"action": action, "kind": "plugin", "value": shown, "changed": changed})
		return tui.ExitOK
	}
	msg := map[[2]bool]string{{true, true}: "Trusted plugin " + shown + "; its build code may now run", {true, false}: "Already trusted: plugin " + shown,
		{false, true}: "No longer trusted: plugin " + shown, {false, false}: "Not trusted: plugin " + shown}[[2]bool{add, changed}]
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Trust", msg))
	return tui.ExitOK
}

func (c *client) trustEdit(inv *args.Invocation, add bool) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	s, err := c.trustSources()
	if err != nil {
		return c.fail(con, "Trust", err.Error())
	}
	raw := inv.Positionals()[0]
	var changed bool
	action := "add"
	if add {
		changed, err = s.Add(raw)
	} else {
		action = "remove"
		changed, err = s.Remove(raw)
	}
	if err != nil {
		return c.fail(con, "Trust", err.Error())
	}
	shown := raw
	if p, err := trust.Canonical(raw); err == nil {
		shown = p
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("trust", map[string]any{"action": action, "kind": "source", "value": shown, "changed": changed})
		return tui.ExitOK
	}
	msg := map[[2]bool]string{{true, true}: "Trusted ", {true, false}: "Already trusted: ", {false, true}: "No longer trusted: ", {false, false}: "Not trusted: "}[[2]bool{add, changed}] + shown
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Trust", msg))
	return tui.ExitOK
}

func (c *client) cmdTrustList(_ context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	s, err := c.trustSources()
	if err != nil {
		return c.fail(con, "Trust", err.Error())
	}
	ps, err := c.trustPlugins()
	if err != nil {
		return c.fail(con, "Trust", err.Error())
	}
	if d.Machine {
		for _, p := range s.List() {
			_ = output.NewPrinter(c.stdout).EmitObject("trust", map[string]any{"kind": "source", "value": p})
		}
		for _, p := range ps.List() {
			_ = output.NewPrinter(c.stdout).EmitObject("trust", map[string]any{"kind": "plugin", "value": p})
		}
		return tui.ExitOK
	}
	for _, p := range s.List() {
		con.Out("  " + p)
	}
	for _, p := range ps.List() {
		con.Out("  plugin " + p)
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Trust", fmt.Sprintf("%d trusted sources, %d trusted plugins", len(s.List()), len(ps.List()))))
	return tui.ExitOK
}
