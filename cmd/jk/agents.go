package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// The agent verbs. `jk agents` wires the coding agents on this machine (and those the project
// already has files for) to the project: jkd writes jk's section of AGENTS.md and each agent's
// MCP registration, hook and rules (agents/setup), from what it serves and the project's packs.
// `jk skill` prints the skill an agent reads (agents/skill). `jk agent-hook` is the pre-tool hook
// those files install: it reads one tool call on stdin and answers without the daemon.

func (c *client) agentCommands() []*args.Command {
	return []*args.Command{
		{
			Name: "agents", Help: "Wire coding agents to this project: AGENTS.md, MCP, hooks", OutputFormats: machineFormats,
			Params: []args.Param{{Name: "dir", Help: "The project (default: this directory's workspace)", Arity: args.ZeroOrOne}},
			Options: []args.Opt{
				args.Flag("Wire every agent jk knows, not only those detected", "-A", "--all"),
				args.Flag("Take jk's entries back out", "-R", "--remove"),
				args.Flag("Wire (or with -R unwire) the agents' user-level files in your home, for every project", "-g", "--global"),
				args.Flag("Re-apply every wiring jk recorded (after an update of jk)", "--reapply").Hide(),
			},
			Run: c.cmdAgents,
		},
		{
			Name: "skill", Help: "Print the skill coding agents read, or one topic", OutputFormats: machineFormats,
			Params:    []args.Param{{Name: "topic", Help: "A topic (default: the core page)", Arity: args.ZeroOrOne}},
			Options:   []args.Opt{args.Flag("List the topics", "-l", "--list")},
			KeepsList: true,
			Run:       c.cmdSkill,
		},
		{
			Name: "agent-hook", Help: "A coding agent's pre-tool hook (reads the call on stdin)", Hidden: true,
			Options: []args.Opt{
				args.Value("<PROGRAMS>", "Programs to turn back to jk", "--deny").SplitOn(","),
				args.Value("<AGENT>", "The agent whose input and reply format the call uses", "--host"),
			},
			Run: c.cmdAgentHook,
		},
	}
}

// userHome is the user's home directory from the environment ("" when it names none).
func (c *client) userHome() string {
	v, _ := c.env(homeVar())
	return v
}

// homeVar is the variable that names the user's home: USERPROFILE on Windows, HOME elsewhere.
func homeVar() string {
	if runtime.GOOS == "windows" {
		return "USERPROFILE"
	}
	return "HOME"
}

// present is the agents on this machine: their CLIs on PATH, Claude Code's own shell, and the
// configuration directories under the home.
func (c *client) present() []string {
	env := map[string]string{}
	for _, k := range []string{"CLAUDECODE", "PATH", "PATHEXT"} {
		env[k], _ = c.env(k)
	}
	var out []string
	for _, h := range agents.Hosts {
		if h == agents.Claude && env["CLAUDECODE"] != "" {
			out = append(out, h)
			continue
		}
		if cmd, ok := agents.HostCommands[h]; ok && onPath(cmd, env["PATH"], env["PATHEXT"]) {
			out = append(out, h)
		}
	}
	for _, h := range agents.PresentAt(c.userHome()) {
		if !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	return out
}

// fileCount is n files in words: "1 file", "10 files".
func fileCount(n int) string {
	if n == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", n)
}

// onPath reports whether name is a runnable file in a directory of path.
func onPath(name, path, pathext string) bool { return lookPath(name, path, pathext) != "" }

// lookPath is the runnable file name is in a directory of path ("" when none is).
func lookPath(name, path, pathext string) string {
	exts := []string{""}
	if runtime.GOOS == "windows" {
		exts = strings.Split(strings.ToLower(pathext), ";")
		if pathext == "" {
			exts = []string{".exe", ".cmd", ".bat"}
		}
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			continue
		}
		for _, ext := range exts {
			fi, err := os.Stat(filepath.Join(dir, name+ext))
			if err == nil && !fi.IsDir() && (runtime.GOOS == "windows" || fi.Mode()&0o111 != 0) {
				return filepath.Join(dir, name+ext)
			}
		}
	}
	return ""
}

func (c *client) cmdAgents(ctx context.Context, inv *args.Invocation) int {
	if inv.IsSet("reapply") {
		return c.cmdAgentsReapply(ctx, inv)
	}
	remove, global := inv.IsSet("remove"), inv.IsSet("global")
	home := ""
	if global {
		if home = c.userHome(); home == "" || !filepath.IsAbs(home) {
			d := c.decide(inv, true)
			con := c.console(d)
			defer con.Close()
			return c.fail(con, "Agents", "--global needs "+homeVar()+" set to your home directory")
		}
	}
	mode := ""
	switch {
	case inv.IsSet("all"):
		mode = string(agents.All)
	default:
		switch strings.ToLower(strings.TrimSpace(func() string { v, _ := c.env("JK_AGENTS"); return v }())) {
		case "all":
			mode = string(agents.All)
		case "none":
			mode = string(agents.None)
		}
	}
	var r protocol.AgentsSetupResult
	d, con, code, ok := c.codeCall(ctx, inv, "Agents", "agents/setup", func(dir string) any {
		if pos := inv.Positionals(); len(pos) > 0 {
			dir = pos[0]
			if !filepath.IsAbs(dir) {
				if abs, err := filepath.Abs(dir); err == nil {
					dir = abs
				}
			}
		}
		return protocol.AgentsSetupParams{Dir: dir, Mode: mode, Present: c.present(), Remove: remove, Global: global, Home: home}
	}, &r)
	defer con.Close()
	if !ok {
		return code
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("agents", r)
		return tui.ExitOK
	}
	where := r.Root
	if wd, err := c.jobDir(inv); err == nil {
		where = relWithin(wd, r.Root)
	}
	wired := strings.Join(r.Wired, ", ")
	if wired == "" {
		wired = "AGENTS.md only"
	}
	files := " (" + fileCount(len(r.Changes)) + ")"
	msg := ""
	switch {
	case remove && len(r.Changes) == 0:
		msg = where + " has no jk wiring"
	case remove:
		msg = "Removed jk's wiring" + files
	case len(r.Changes) == 0:
		msg = "Already wired: " + wired
	default:
		msg = "Wired " + wired + files
	}
	if where != "." && !(remove && len(r.Changes) == 0) {
		msg += " in " + where
	}
	con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Agents", msg))
	if c.boolSetting(inv, "verbose") {
		for _, ch := range r.Changes {
			con.Out(con.OutTheme().Dim(fmt.Sprintf("    %s %s", ch.Change, ch.File)))
		}
	}
	con.Hint(r.Notes...)
	return tui.ExitOK
}

func (c *client) cmdSkill(ctx context.Context, inv *args.Invocation) int {
	topic := ""
	if pos := inv.Positionals(); len(pos) > 0 {
		topic = pos[0]
	}
	var r protocol.AgentsSkillResult
	d, con, code, ok := c.codeCall(ctx, inv, "Skill", "agents/skill", func(dir string) any {
		return protocol.AgentsSkillParams{Dir: dir, Topic: topic}
	}, &r)
	defer con.Close()
	if !ok {
		return code
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("skill", r)
		return tui.ExitOK
	}
	if inv.IsSet("list") {
		con.Out(r.Topics...)
		return tui.ExitOK
	}
	if r.Text == "" {
		return c.fail(con, "Skill", "no topic "+topic+"; topics: "+strings.Join(r.Topics, ", "))
	}
	fmt.Fprint(c.stdout, r.Text)
	return tui.ExitOK
}

// cmdAgentHook answers one pre-tool call; it always exits 0 (a hook that fails blocks the agent).
// It keeps each agent session's nudged names under the jk home (agentHookDir) and reads which
// names the workspace declares from the graph state jkd last wrote there; it never dials jkd.
func (c *client) cmdAgentHook(_ context.Context, inv *args.Invocation) int {
	in := c.stdin
	if in == nil {
		in = os.Stdin
	}
	b, _ := io.ReadAll(io.LimitReader(in, 1<<20))
	host, _ := inv.Value("host")
	home := c.jkHome()
	o := agents.HookOptions{Deny: inv.Values("deny"), Host: host, State: filepath.Join(home, agentHookDir),
		Declared: func(dir string, names []string) (map[string]bool, bool) {
			key := ""
			if transport.Paths(home).Elevated {
				key = graphsvc.ElevatedKey
			}
			return graphsvc.Declared(home, key, dir, names)
		}}
	if reply := agents.Decide(b, o); reply != "" {
		fmt.Fprintln(c.stdout, reply)
	}
	return tui.ExitOK
}

// agentHookDir is the directory under the jk home where jk agent-hook keeps, per agent session,
// the names it nudged.
const agentHookDir = "agent-hook"

// cmdAgentsReapply runs the setup again for every project and home the jk home's record says jk
// wired, in the mode each was wired in, skipping those that are gone. jk self update runs it
// with the new jk, so the files carry the new texts and hook commands.
func (c *client) cmdAgentsReapply(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	rec, err := agents.LoadRecord(filepath.Join(c.jkHome(), agents.RecordFile))
	if err != nil {
		return c.fail(con, "Agents", err.Error())
	}
	type target struct {
		root   string
		global bool
		mode   agents.Mode
	}
	var targets []target
	for _, t := range []struct {
		m      map[string]agents.Wiring
		global bool
	}{{rec.Projects, false}, {rec.Global, true}} {
		roots := make([]string, 0, len(t.m))
		for r := range t.m {
			roots = append(roots, r)
		}
		slices.Sort(roots)
		for _, r := range roots {
			if fi, err := os.Stat(r); err == nil && fi.IsDir() {
				targets = append(targets, target{r, t.global, t.m[r].Mode})
			}
		}
	}
	if len(targets) == 0 {
		if !d.Machine {
			con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Agents", "no recorded wiring to re-apply"))
		}
		return tui.ExitOK
	}
	conn, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		return c.fail(con, "Agents", errText(err))
	}
	defer conn.Close()
	present := c.present()
	code := tui.ExitOK
	var lines []string
	for _, t := range targets {
		p := protocol.AgentsSetupParams{Dir: t.root, Mode: string(t.mode), Present: present}
		if t.global {
			p.Global, p.Home = true, t.root
		}
		var r protocol.AgentsSetupResult
		if err := conn.Call(ctx, "agents/setup", p, &r); err != nil {
			code = tui.ExitFailure
			lines = append(lines, fmt.Sprintf("  %s: %s", t.root, errText(err)))
			continue
		}
		if d.Machine {
			_ = output.NewPrinter(c.stdout).EmitObject("agents", r)
			continue
		}
		lines = append(lines, fmt.Sprintf("  %s: %d file(s) changed", r.Root, len(r.Changes)))
	}
	if !d.Machine {
		con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Agents", fmt.Sprintf("re-applied the wiring of %d place(s)", len(targets))))
		con.Out(lines...)
	}
	return code
}
