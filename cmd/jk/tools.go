package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/cmd/jk/internal/clientcfg"
	"jumpkick.build/jk/cmd/jk/internal/completion"
	"jumpkick.build/jk/cmd/jk/internal/mcpbridge"
	"jumpkick.build/jk/cmd/jk/internal/nerdfont"
	"jumpkick.build/jk/internal/buildstamp"
	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// toolCommands are config, env, doctor, completion and mcp.
func (c *client) toolCommands() []*args.Command {
	keys := make([]string, 0, len(clientcfg.Keys))
	for _, k := range clientcfg.Keys {
		keys = append(keys, k.Name)
	}
	return []*args.Command{
		{
			Name: "config", Help: "Show the client settings in effect and where each comes from", OutputFormats: machineFormats,
			Params: []args.Param{{Name: "key", Help: "Print only this setting's value", Arity: args.ZeroOrOne, Choices: keys}},
			Run:    c.cmdConfig,
		},
		{
			Name: "env", Help: "Print resolved environment values and their sources", OutputFormats: machineFormats,
			Options: []args.Opt{
				args.Flag("Include all process environment keys (not only .env and JK_*)", "-A", "--all"),
				args.Flag("Print the .env values this shell lacks as commands it can evaluate", "-e", "--export"),
				args.Value("<SHELL>", "The shell --export writes for: "+strings.Join(exportShells, ", ")+" (default: sh; on Windows pwsh, or sh where SHELL is set)", "-s", "--shell").Validate(func(v string) string {
					if slices.Contains(exportShells, v) {
						return ""
					}
					return "--shell must be " + strings.Join(exportShells, ", ") + ": " + v
				}),
			},
			Run: c.cmdEnv,
		},
		{Name: "doctor", Help: "Check the terminal, the configuration, the jk home and the daemon", OutputFormats: machineFormats, Run: c.cmdDoctor},
		{
			Name: "completion", Help: "Write shell completion scripts (bash, zsh, fish, pwsh)",
			Params:  []args.Param{{Name: "shell", Help: "bash | zsh | fish | pwsh (default: all)", Arity: args.ZeroOrOne, Choices: []string{"bash", "zsh", "fish", "pwsh", "powershell"}}},
			Options: []args.Opt{args.Flag("Print the shell's script to stdout instead of writing it", "-p", "--print")},
			Run:     c.cmdCompletion,
		},
		{
			Name: "mcp", Help: "MCP server on stdio for this project (an agent launches it)",
			Options: []args.Opt{args.Value("<NAMES>", "List only these tools, in this order (comma-separated)", "--tools").SplitOn(",")},
			Run:     c.cmdMcp,
		},
	}
}

// ---- config ----

// configRow is one -O jsonl row of jk config.
type configRow struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Origin string `json:"origin"`
	Where  string `json:"where,omitempty"`
	Valid  bool   `json:"valid"`
}

func (c *client) cmdConfig(_ context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	files := c.configFor(inv)
	settings := c.settings(inv)
	if pos := inv.Positionals(); len(pos) == 1 {
		for _, s := range settings {
			if s.Key.Name == pos[0] {
				fmt.Fprintln(c.stdout, s.Value.Raw)
				return tui.ExitOK
			}
		}
	}
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, s := range settings {
			_ = p.EmitObject("config", configRow{Key: s.Key.Name, Value: s.Value.Raw, Origin: s.Value.Origin.String(), Where: s.Value.Where, Valid: s.Valid})
		}
		for _, err := range files.Errors {
			_ = p.Emit("config-error", output.F("error", err.Error()))
		}
		return tui.ExitOK
	}
	t := con.OutTheme()
	tb := tui.NewTable("Configuration", "Key", "Value", "Source")
	for _, s := range settings {
		v := s.Value.Raw
		if v == "" {
			v = "—"
		}
		if !s.Valid {
			v += " " + t.Warn("(ignored: not a value it takes)")
		}
		src := s.Value.Origin.String()
		if s.Value.Where != "" {
			src += " " + t.Dim(s.Value.Where)
		}
		tb.Row(s.Key.Name, v, src)
	}
	lines := tb.Lines(t)
	files2 := []string{}
	if inv.IsSet("no-config") {
		files2 = append(files2, t.Dim("--no-config: no file read"))
	} else {
		files2 = append(files2, tui.DetailRow(t, "User file", cmp.Or(files.User, filepath.Join(c.jkHome(), clientcfg.UserFile)+" (none)")))
		files2 = append(files2, tui.DetailRow(t, "Project", cmp.Or(files.Project, "no jk.toml found")))
	}
	for _, err := range files.Errors {
		files2 = append(files2, t.Bad("error: ")+err.Error()+t.Dim(" (read as empty)"))
	}
	for _, u := range files.Unknown {
		files2 = append(files2, t.Warn("warn: ")+u+": unknown key, ignored")
	}
	con.Out(append(lines, files2...)...)
	return tui.ExitOK
}

// ---- env ----

// envRow is one jk env row.
type envRow struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Source   string `json:"source"`
	Secret   bool   `json:"secret"`
	Shadowed string `json:"shadowed,omitempty"`
}

func (c *client) cmdEnv(_ context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	dir, err := c.jobDir(inv)
	if err != nil {
		return c.fail(con, "Env", err.Error())
	}
	root := c.workspaceRoot(dir)
	wsFile, modFile := filepath.Join(root, ".env"), filepath.Join(dir, ".env")
	ws, mod := secrets.ReadDotEnv(wsFile), secrets.ReadDotEnv(modFile)
	if root == dir {
		ws = nil
	}
	process := map[string]string{}
	for _, kv := range c.environ() {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			process[k] = v
		}
	}
	if inv.IsSet("export") {
		con.Script()
		shell := value(inv, "shell")
		if shell == "" {
			shell = defaultExportShell(c.windows, process["SHELL"])
		}
		fmt.Fprint(c.stdout, exportLines(mergeEnv(ws, mod), process, shell))
		return tui.ExitOK
	}
	names := map[string]bool{}
	for k := range ws {
		names[k] = true
	}
	for k := range mod {
		names[k] = true
	}
	for k := range process {
		if strings.HasPrefix(k, "JK_") || inv.IsSet("all") {
			names[k] = true
		}
	}
	sorted := make([]string, 0, len(names))
	for k := range names {
		sorted = append(sorted, k)
	}
	slices.SortFunc(sorted, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	label := func(file, base, scope string) string {
		rel, err := filepath.Rel(base, file)
		if err != nil {
			rel = filepath.Base(file)
		}
		return ".env (" + scope + ": " + filepath.ToSlash(rel) + ")"
	}
	verbose := c.boolSetting(inv, "verbose")
	var rows []envRow
	for _, name := range sorted {
		_, inMod := mod[name]
		_, inWs := ws[name]
		// A name says what it holds whichever layer sets it: jk's own logins, a credential's name,
		// and whatever a .env file keeps out of the tree.
		r := envRow{Name: name, Secret: inMod || inWs || secrets.Own(name) || secrets.LooksSecret(name)}
		if v, ok := process[name]; ok {
			r.Value, r.Source = secrets.WithoutLogins(v), "shell"
			if r.Secret {
				r.Value = secrets.Mask
			}
			if fv, ok := mod[name]; ok {
				r.Shadowed, r.Source = fv, "shell (shadows "+label(modFile, dir, "member")+")"
			} else if fv, ok := ws[name]; ok {
				r.Shadowed, r.Source = fv, "shell (shadows "+label(wsFile, root, "workspace")+")"
			}
		} else if inMod {
			r.Value, r.Source = secrets.Mask, label(modFile, dir, "member")
		} else {
			r.Value, r.Source = secrets.Mask, label(wsFile, root, "workspace")
		}
		if r.Shadowed != "" {
			r.Shadowed = secrets.Mask
		}
		if !verbose {
			r.Shadowed = ""
		}
		rows = append(rows, r)
	}
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, r := range rows {
			_ = p.EmitObject("env", r)
		}
		return tui.ExitOK
	}
	t := con.OutTheme()
	if len(rows) == 0 {
		where := "dir " + dir
		if root != dir {
			where += "  workspace " + root
		}
		con.Out(t.Dim("(no .env keys and no JK_* in process env)"), t.Dim(where))
		return tui.ExitOK
	}
	nameW, valW := 8, 8
	for _, r := range rows {
		nameW, valW = max(nameW, len(r.Name)), max(valW, len(r.Value))
	}
	nameW, valW = min(nameW, 40), min(valW, 48)
	var lines []string
	for _, r := range rows {
		l := padTo(r.Name, nameW) + "  " + padTo(r.Value, valW) + "  " + r.Source
		if r.Secret {
			l += "  " + t.Warn("secret")
		}
		lines = append(lines, l)
		if r.Shadowed != "" {
			lines = append(lines, padTo("", nameW)+"  "+t.Dim("shadowed file: "+r.Shadowed))
		}
	}
	con.Out(lines...)
	return tui.ExitOK
}

func padTo(s string, w int) string { return s + strings.Repeat(" ", max(0, w-len(s))) }

func mergeEnv(ws, mod map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range ws {
		out[k] = v
	}
	for k, v := range mod {
		out[k] = v
	}
	return out
}

// exportShells are the shells jk env --export writes for: hook-env's, sh, and Windows' cmd.
var exportShells = append([]string{"sh", "cmd"}, shells...)

// defaultExportShell is the shell --export writes for when none is named: the POSIX form, which
// bash and zsh read, and on Windows PowerShell's, unless SHELL is set, as Git's bash sets it.
func defaultExportShell(windows bool, shell string) string {
	if windows && shell == "" {
		return "pwsh"
	}
	return "sh"
}

// exportLines is one command of shell's per .env value the shell lacks; cmd's is
// set "NAME=value", which cannot hold a multi-line value, so it skips one.
func exportLines(values, process map[string]string, shell string) string {
	syntax, known := syntaxFor(shell)
	names := make([]string, 0, len(values))
	for k := range values {
		names = append(names, k)
	}
	slices.Sort(names)
	var b strings.Builder
	for _, k := range names {
		v := values[k]
		if _, ok := process[k]; ok {
			continue
		}
		if !known {
			// cmd has no quoting a value can survive: a `"` ends `set "…"` and what follows runs
			// (`&`, `|`), and `%` expands. A .env file comes with the repository, so such a value
			// is left out, saying so, never written where cmd would read it.
			if strings.ContainsAny(v, "\r\n\"%") {
				b.WriteString("rem " + k + " left out: its value holds a line break, a quote or a percent sign, which cmd would interpret\n")
				continue
			}
			b.WriteString(`set "` + k + "=" + v + "\"\n")
			continue
		}
		b.WriteString(syntax.set(k, v) + "\n")
	}
	return b.String()
}

// workspaceRoot is the workspace dir belongs to: the outermost directory at or above it whose
// jk.toml has a [workspace] table, else the nearest directory with a jk.toml, else dir. The climb is
// clientcfg.Projects': below any ceiling, past another user's files.
func (c *client) workspaceRoot(dir string) string {
	ceil, _ := c.env(clientcfg.CeilingEnv)
	nearest, root := "", ""
	for p := range clientcfg.Projects(dir, ceil) {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		d := filepath.Dir(p)
		if nearest == "" {
			nearest = d
		}
		if strings.Contains(string(b), "[workspace]") {
			root = d
		}
	}
	return cmp.Or(root, nearest, dir)
}

// ---- doctor ----

type checkStatus string

const (
	checkOK   checkStatus = "ok"
	checkWarn checkStatus = "warn"
	checkFail checkStatus = "fail"
	checkSkip checkStatus = "skip" // nothing to check (an agent jk has not wired here)
)

// doctorCheck is one jk doctor row.
type doctorCheck struct {
	Status checkStatus `json:"status"`
	Label  string      `json:"label"`
	Detail string      `json:"detail"`
}

func (c *client) cmdDoctor(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	checks := []doctorCheck{c.checkConfig(inv), c.checkClient(), c.checkTerminal(d), c.checkGlyphs(d), c.checkHome()}
	checks = append(checks, c.checkDaemon(ctx)...)
	checks = append(checks, c.checkPacks()...)
	checks = append(checks, c.checkHooks(ctx)...)
	failed := false
	for _, ch := range checks {
		failed = failed || ch.Status == checkFail
	}
	code := tui.ExitOK
	if failed {
		code = tui.ExitFailure
	}
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, ch := range checks {
			_ = p.EmitObject("doctor-check", ch)
		}
		return code
	}
	t := con.OutTheme()
	lines := []string{tui.MenuWedge("Doctor", "").Line(t, 0)}
	counts := map[checkStatus]int{}
	for _, ch := range checks {
		counts[ch.Status]++
		var prefix string
		switch ch.Status {
		case checkOK:
			prefix = t.Good("ok:      ")
		case checkWarn:
			prefix = t.Warn("warn:    ")
		case checkSkip:
			prefix = t.Dim("skip:    ")
		default:
			prefix = t.Bad("fail:    ")
		}
		lines = append(lines, doctorLines(prefix+t.Name(ch.Label)+" — ", ch.Detail, c.textWidth(d))...)
	}
	summary := t.Strong(strconv.Itoa(counts[checkOK])) + " ok"
	if n := counts[checkWarn]; n > 0 {
		summary += ", " + t.Strong(strconv.Itoa(n)) + " warning" + map[bool]string{true: "", false: "s"}[n == 1]
	}
	if n := counts[checkFail]; n > 0 {
		summary += ", " + t.Strong(strconv.Itoa(n)) + " failed" + t.Warn(" — issues found")
	}
	lines = append(lines, t.Dim("---"), summary)
	con.Out(lines...)
	return code
}

// doctorLines is one check: head and its detail, the detail's " · " parts carried onto lines of
// their own, under the detail, where the line would pass width.
func doctorLines(head, detail string, width int) []string {
	parts := strings.Split(detail, " · ")
	line := head + parts[0]
	indent := strings.Repeat(" ", len("ok:      "))
	var out []string
	for _, p := range parts[1:] {
		if term.Columns(term.StripANSI(line+" · "+p)) > width {
			out = append(out, line)
			line = indent + "  " + p
			continue
		}
		line += " · " + p
	}
	return append(out, line)
}

func (c *client) checkConfig(inv *args.Invocation) doctorCheck {
	f := c.configFor(inv)
	if len(f.Errors) > 0 {
		msgs := make([]string, len(f.Errors))
		for i, e := range f.Errors {
			msgs[i] = e.Error()
		}
		return doctorCheck{checkFail, "config", strings.Join(msgs, "; ") + " (local preferences fall back to their defaults)"}
	}
	var read []string
	for _, p := range []string{f.User, f.Project} {
		if p != "" {
			read = append(read, p)
		}
	}
	detail := "no config file"
	if len(read) > 0 {
		detail = strings.Join(read, ", ")
	}
	if len(f.Unknown) > 0 {
		return doctorCheck{checkWarn, "config", detail + "; unknown key ignored: " + strings.Join(f.Unknown, ", ")}
	}
	return doctorCheck{checkOK, "config", detail}
}

func (c *client) checkClient() doctorCheck {
	return doctorCheck{checkOK, "client", describe(version, buildstamp.Commit()) + " · " + runtime.GOOS + "/" + runtime.GOARCH}
}

func (c *client) checkTerminal(d output.Decision) doctorCheck {
	get := func(k string) string { v, _ := c.env(k); return v }
	parts := []string{"stdout " + d.Out.Mode.String(), "stderr " + d.Err.Mode.String()}
	if d.Out.Terminal {
		w := c.termSize()()
		parts = append(parts, fmt.Sprintf("%dx%d", w.Cols, w.Rows))
	}
	depth := term.DetectColorDepth(get, c.windows)
	parts = append(parts, "colour "+depth.String())
	if tp := get("TERM_PROGRAM"); tp != "" {
		parts = append(parts, "TERM_PROGRAM="+tp)
	}
	if tm := get("TERM"); tm != "" {
		parts = append(parts, "TERM="+tm)
	}
	if d.Agent {
		parts = append(parts, "agent mode")
	}
	if tui.Multiplexed(get) {
		parts = append(parts, "multiplexer (OSC 9;4 progress)")
	}
	return doctorCheck{checkOK, "terminal", strings.Join(parts, " · ")}
}

func (c *client) checkGlyphs(d output.Decision) doctorCheck {
	if c.detectNerd != nil {
		caps := c.detectNerd()
		return doctorCheck{checkOK, "nerd-font", nerdWords(caps)}
	}
	r := nerdfont.Detect(nerdfont.Sources{Env: c.env, Home: c.jkHome()})
	detail := nerdWords(d.Nerd) + " · auto: " + r.Reason + " (" + r.Source + ")"
	if r.Stale != nil {
		return doctorCheck{checkWarn, "nerd-font", detail + "; the confirmed answer is stale (" + strings.Join(r.Stale.Changed, ", ") + " changed)"}
	}
	return doctorCheck{checkOK, "nerd-font", detail}
}

func nerdWords(n output.NerdCaps) string {
	switch {
	case n.Wedge && n.Pill:
		return "all glyphs"
	case n.Wedge:
		return "powerline triangles only"
	case n.Pill:
		return "half circles only"
	}
	return "no private-use glyphs"
}

// checkHome checks the jk home: present, a directory, writable, and (POSIX) its daemon directory
// owner-only.
func (c *client) checkHome() doctorCheck {
	home := c.jkHome()
	st, err := os.Stat(home)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return doctorCheck{checkOK, "home", home + " (not created yet; the daemon creates it)"}
	case err != nil:
		return doctorCheck{checkFail, "home", err.Error()}
	case !st.IsDir():
		return doctorCheck{checkFail, "home", home + " is not a directory"}
	}
	probe, err := os.CreateTemp(home, ".doctor-*")
	if err != nil {
		return doctorCheck{checkFail, "home", home + " is not writable: " + err.Error()}
	}
	probe.Close()
	os.Remove(probe.Name())
	if !c.windows {
		for _, p := range []string{home, filepath.Join(home, "daemon")} {
			if st, err := os.Stat(p); err == nil && st.Mode().Perm()&0o077 != 0 && p != home {
				return doctorCheck{checkWarn, "home", fmt.Sprintf("%s is %#o; the daemon keeps it owner-only (chmod 700)", p, st.Mode().Perm())}
			}
		}
	} else if runtime.GOOS == "windows" {
		// What the mode is on POSIX, the ACL is here: the daemon directory and the state directory
		// (the trust lists) are owner-only; a home outside the profile inherits C:\'s access.
		for _, p := range []string{filepath.Join(home, "daemon"), filepath.Join(home, "state")} {
			if _, err := os.Stat(p); err != nil {
				continue
			}
			if err := osfile.OpenToOthers(p, osfile.ReadAccess|osfile.WriteAccess); err != nil {
				return doctorCheck{checkWarn, "home", fmt.Sprintf("%v; jk keeps it owner-only: %s", err, osfile.OwnerOnlyAdvice(p))}
			}
		}
	}
	return doctorCheck{checkOK, "home", home}
}

// checkPacks warns of each pack on disk that jkd does not load.
func (c *client) checkPacks() []doctorCheck {
	var out []doctorCheck
	for _, p := range c.packsOnDisk() {
		if p.Err != nil {
			out = append(out, doctorCheck{checkWarn, "pack " + p.ID, p.Err.Error()})
		}
	}
	return out
}

// checkDaemon probes the daemon without starting one, and names the home's others.
func (c *client) checkDaemon(ctx context.Context) []doctorCheck {
	out := c.checkOwnDaemon(ctx)
	for _, o := range c.others() {
		out = append(out, doctorCheck{checkOK, "other daemon", o.String()})
	}
	return out
}

func (c *client) checkOwnDaemon(ctx context.Context) []doctorCheck {
	where := ""
	if name := c.containerName(); name != "" {
		where = " · of container " + name
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	d, hello, err := c.dial(pctx, DialRequest{Purpose: protocol.PurposeProbe})
	if errors.Is(err, ErrNotRunning) {
		return []doctorCheck{{checkWarn, "daemon", "not running (starts on the next command that needs it)" + where}}
	}
	if err != nil {
		return []doctorCheck{{checkFail, "daemon", "not answering: " + err.Error() + "; `jk daemon stop -n` stops it"}}
	}
	defer d.Close()
	start := c.clock()()
	var s protocol.StatusResult
	if err := d.Call(pctx, "daemon/status", protocol.StatusParams{}, &s); err != nil {
		return []doctorCheck{{checkFail, "daemon", "listening but not answering: " + errText(err)}}
	}
	rtt := c.clock()().Sub(start)
	detail := describe(hello.Version, hello.BuildID) + " · pid " + strconv.Itoa(hello.PID) + " · answered in " + roundTrip(rtt) + where
	out := []doctorCheck{}
	switch {
	case s.Draining:
		out = append(out, doctorCheck{checkWarn, "daemon", detail + " · stopping"})
	case hello.BuildID != "" && buildstamp.Commit() != "" && hello.BuildID != buildstamp.Commit():
		out = append(out, doctorCheck{checkWarn, "daemon", detail + " · not the client's build"})
	default:
		out = append(out, doctorCheck{checkOK, "daemon", detail})
	}
	ep := func(label string, e *protocol.Endpoint) {
		switch {
		case e == nil:
		case e.Error != "":
			out = append(out, doctorCheck{checkWarn, label, endpoint(e)})
		default:
			out = append(out, doctorCheck{checkOK, label, endpoint(e)})
		}
	}
	ep("http", s.HTTP)
	ep("mcp", s.MCP)
	return append(out, c.checkToolchains(pctx)...)
}

// checkToolchains names the homes this shell's variables name that a build passes over, and why.
// It asks the running daemon on a connection of its own: a probe's answers no toolchain question.
func (c *client) checkToolchains(ctx context.Context) []doctorCheck {
	d, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect})
	if err != nil {
		return nil // another version's daemon: the row above says so
	}
	defer d.Close()
	var r protocol.ToolchainsResult
	if err := d.Call(ctx, "toolchains/list", protocol.ToolchainsParams{Discover: true, Env: envMap(c.environ())}, &r); err != nil {
		return []doctorCheck{{checkWarn, "toolchain", "not listed: " + errText(err)}}
	}
	var out []doctorCheck
	for _, x := range r.Refused {
		out = append(out, doctorCheck{checkWarn, "toolchain", x.String()})
	}
	return out
}

// ---- completion ----

func (c *client) cmdCompletion(_ context.Context, inv *args.Invocation) int {
	con := c.console(c.decide(inv, false))
	defer con.Close()
	tree := c.app().Completion()
	shells := completion.Shells
	if pos := inv.Positionals(); len(pos) == 1 {
		shells = []string{pos[0]}
		if _, err := completion.Subdir(pos[0]); err != nil {
			c.fail(con, "Completion", err.Error())
			return tui.ExitUsage
		}
	}
	if inv.IsSet("print") {
		if len(shells) != 1 {
			return c.fail(con, "Completion", "--print needs a shell: bash, zsh, fish or pwsh")
		}
		s, err := completion.Script(shells[0], tree)
		if err != nil {
			return c.fail(con, "Completion", err.Error())
		}
		con.Script()
		fmt.Fprint(c.stdout, s)
		return tui.ExitOK
	}
	root := filepath.Join(c.jkHome(), "completions")
	var hints []string
	for _, sh := range shells {
		s, err := completion.Script(sh, tree)
		if err != nil {
			return c.fail(con, "Completion", err.Error())
		}
		sub, _ := completion.Subdir(sh)
		name, _ := completion.FileName(sh, "jk")
		dir := filepath.Join(root, sub)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return c.fail(con, "Completion", err.Error())
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644); err != nil {
			return c.fail(con, "Completion", err.Error())
		}
		if len(shells) == 1 {
			hints = append(hints, completion.InstallHint(sh, "jk", root))
		}
	}
	t := con.OutTheme()
	lines := []string{tui.Chip(t, tui.IconCheck, tui.OK, "Completion", "Wrote completions under "+t.Bright(root))}
	for _, h := range hints {
		if h != "" {
			lines = append(lines, "", t.Dim("Add to your shell's startup file:"))
			lines = append(lines, strings.Split(strings.TrimRight(h, "\n"), "\n")...)
		}
	}
	con.Out(lines...)
	return tui.ExitOK
}

// ---- mcp ----

// cmdMcp relays MCP's stdio transport to the daemon's HTTP /mcp endpoint for the project the
// working directory is in. stdout carries only JSON-RPC lines.
func (c *client) cmdMcp(ctx context.Context, inv *args.Invocation) int {
	dir, err := c.jobDir(inv)
	if err != nil {
		fmt.Fprintln(c.stderr, "jk mcp: "+err.Error())
		return tui.ExitSoftware
	}
	project := ""
	if r := c.workspaceRoot(dir); r != dir || fileExists(filepath.Join(dir, clientcfg.Manifest)) {
		project = r
	} else {
		// No jk.toml: a project a pack recognises by its own files (a go.mod) is found by the
		// daemon, which the bridge starts anyway.
		project = c.daemonWorkspaceRoot(ctx, dir)
	}
	in := c.stdin
	if in == nil {
		in = os.Stdin
	}
	// From here the relay has read from its agent: a stale jk can no longer run itself again.
	c.relaying = true
	err = mcpbridge.Run(ctx, mcpbridge.Config{
		In: in, Out: c.stdout, Err: c.stderr, Project: project, Env: envMap(c.environ()), Tools: inv.Values("tools"),
		Discover: func(ctx context.Context) (mcpbridge.Endpoint, error) { return c.mcpEndpoint(ctx) },
	})
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(c.stderr, "jk mcp: "+err.Error())
		return tui.ExitSoftware
	}
	return tui.ExitOK
}

// daemonWorkspaceRoot is the workspace root the daemon finds for dir (project/info), or "" when
// dir is in no project or the daemon cannot say.
func (c *client) daemonWorkspaceRoot(ctx context.Context, dir string) string {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	d, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		return ""
	}
	defer d.Close()
	var info protocol.ProjectInfo
	if err := d.Call(ctx, "project/info", protocol.ProjectInfoParams{Dir: dir}, &info); err != nil {
		return ""
	}
	return info.WorkspaceRoot
}

// mcpEndpoint starts the daemon if needed and reads its MCP endpoint from daemon/status and its
// token from the jk home.
func (c *client) mcpEndpoint(ctx context.Context) (mcpbridge.Endpoint, error) {
	d, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		return mcpbridge.Endpoint{}, err
	}
	defer d.Close()
	var s protocol.StatusResult
	if err := d.Call(ctx, "daemon/status", protocol.StatusParams{}, &s); err != nil {
		return mcpbridge.Endpoint{}, errors.New(errText(err))
	}
	if s.MCP == nil || s.MCP.URL == "" {
		why := "not served"
		if s.MCP != nil && s.MCP.Error != "" {
			why = s.MCP.Error
		}
		return mcpbridge.Endpoint{}, errors.New("the jk daemon is not serving MCP (" + why + "); see `jk daemon status`")
	}
	tokenPath := s.MCP.TokenPath
	if tokenPath == "" {
		// daemon/status names it as the endpoint's tokenPath; this is the fallback for an endpoint
		// that does not.
		tokenPath = transport.Paths(c.jkHome()).HTTPToken
	}
	tok, err := os.ReadFile(tokenPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return mcpbridge.Endpoint{}, err
	}
	return mcpbridge.Endpoint{URL: s.MCP.URL, Token: strings.TrimSpace(string(tok))}, nil
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}
