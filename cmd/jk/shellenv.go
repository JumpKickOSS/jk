package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/daemoncmd"
	"jumpkick.build/jk/internal/pipeline"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// A shell's view of a project's toolchains: `jk shell` starts one with them active; `jk activate
// <shell>` prints the hook that, at every prompt, runs `jk hook-env -s <shell>`, which prints the
// commands that bring the environment to the project the shell is in (and undo what it did for
// the last one). A prompt's answer comes from the workspace's cache under <home>/activation/, else
// a running daemon, else is computed in this process; a prompt never starts a daemon.

// diffVar keeps what hook-env changed, to undo it on leaving the project.
const diffVar = "__JK_DIFF"

var shells = []string{"bash", "zsh", "fish", "pwsh", "powershell"}

func (c *client) shellCommands() []*args.Command {
	shell := args.Param{Name: "shell", Help: "bash, zsh, fish, pwsh or powershell", Arity: args.ZeroOrOne, Choices: shells}
	return []*args.Command{
		{Name: "activate", Help: "Print the shell hook that keeps the project's toolchains on PATH (eval \"$(jk activate zsh)\")",
			Params: []args.Param{shell}, Run: c.cmdActivate},
		{Name: "deactivate", Help: "How to remove jk's shell hook", Run: c.cmdDeactivate},
		{Name: "hook-env", Hidden: true, Help: "Print the commands that bring a shell's environment to its project (the hook's)",
			Options: []args.Opt{args.Value("<SHELL>", "bash, zsh, fish, pwsh or powershell", "-s", "--shell"),
				args.Flag("Only undo what an earlier call changed", "--clear")},
			Run: c.cmdHookEnv},
		{Name: "shell", Help: "Start a shell with the project's toolchains active", Run: c.cmdShell},
	}
}

// envDiff is what hook-env changed: each variable's earlier value (nil: it was unset) and the
// PATH entries it added.
type envDiff struct {
	Prev map[string]*string `json:"prev,omitempty"`
	Path []string           `json:"path,omitempty"`
	// Key is the activation it applied, so a prompt in the same project prints nothing.
	Key string `json:"key,omitempty"`
}

func decodeDiff(s string) envDiff {
	var d envDiff
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		_ = json.Unmarshal(b, &d)
	}
	return d
}

func (d envDiff) encode() string {
	b, _ := json.Marshal(d)
	return base64.RawURLEncoding.EncodeToString(b)
}

// shellSyntax writes one shell's commands.
type shellSyntax struct {
	set   func(k, v string) string
	unset func(k string) string
	sep   string
}

func syntaxFor(shell string) (shellSyntax, bool) {
	q := func(v string) string { return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'" }
	switch shell {
	case "bash", "zsh", "sh":
		return shellSyntax{func(k, v string) string { return "export " + k + "=" + q(v) }, func(k string) string { return "unset " + k }, ":"}, true
	case "fish":
		fq := func(v string) string { return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'" }
		return shellSyntax{func(k, v string) string {
			if k == "PATH" {
				if v == "" {
					return "set -gx PATH"
				}
				return "set -gx PATH " + strings.Join(mapStrings(strings.Split(v, ":"), fq), " ")
			}
			return "set -gx " + k + " " + fq(v)
		}, func(k string) string { return "set -eg " + k }, ":"}, true
	case "pwsh", "powershell":
		// PowerShell reads the typographic quotes as ' too, so one left alone would end the string and
		// run what follows; a line break is written so that each command stays one line, which is how
		// Invoke-Expression gets them from a pipe.
		pq := func(v string) string {
			return "'" + strings.NewReplacer("'", "''", "\u2018", "\u2018\u2018", "\u2019", "\u2019\u2019", "\u201a", "\u201a\u201a", "\u201b", "\u201b\u201b",
				"\r", "'+\"`r\"+'", "\n", "'+\"`n\"+'").Replace(v) + "'"
		}
		sep := ":"
		if filepath.Separator == '\\' {
			sep = ";"
		}
		return shellSyntax{func(k, v string) string { return "$Env:" + k + " = " + pq(v) },
			func(k string) string { return "Remove-Item -ErrorAction SilentlyContinue -Path Env:/" + k }, sep}, true
	}
	return shellSyntax{}, false
}

func mapStrings(xs []string, f func(string) string) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = f(x)
	}
	return out
}

// projectEnv is dir's shell activation for a shell whose environment is environ: for a prompt
// (!spawn), the cache under <home>/activation/ when it still answers, else a running daemon's, else
// computed here; never a daemon started for it. `jk shell` (spawn) asks a daemon, started when none
// runs.
func (c *client) projectEnv(ctx context.Context, dir string, spawn bool, environ []string) (*protocol.ToolchainEnv, []string) {
	if !spawn {
		if env, ok := pipeline.ReadCachedActivation(c.jkHome(), dir, environ); ok {
			return env, nil
		}
	}
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if conn, _, err := c.dial(dctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: spawn}); err == nil {
		defer conn.Close()
		var r protocol.ToolchainsResult
		if err := conn.Call(dctx, "toolchains/list", protocol.ToolchainsParams{Dir: dir, Activate: true, Env: envMap(environ)}, &r); err != nil {
			return nil, []string{errText(err)}
		}
		return r.Env, r.Notes
	}
	if spawn {
		return nil, nil
	}
	return daemoncmd.OfflineActivation(ctx, c.jkHome(), dir, environ)
}

// baseEnviron is environ as it was before the hook changed it (d): each variable back to its
// earlier value, the hook's PATH entries out, the diff itself gone. A project's activation is
// computed from it, so what the hook set for the last project never steers the next one's.
func baseEnviron(environ []string, d envDiff, windows bool) []string {
	sep := string(os.PathListSeparator)
	is := func(a, b string) bool { return a == b || (windows && strings.EqualFold(a, b)) }
	restored := func(k string) bool {
		for p := range d.Prev {
			if is(p, k) {
				return true
			}
		}
		return false
	}
	var out []string
	for _, kv := range environ {
		k, v, _ := strings.Cut(kv, "=")
		switch {
		case is(k, diffVar):
		case restored(k):
		case is(k, "PATH"):
			parts := strings.Split(v, sep)
			for _, p := range d.Path {
				if i := slices.Index(parts, p); i >= 0 {
					parts = slices.Delete(parts, i, i+1)
				}
			}
			out = append(out, k+"="+strings.Join(parts, sep))
		default:
			out = append(out, kv)
		}
	}
	for k, v := range d.Prev {
		if v != nil {
			out = append(out, k+"="+*v)
		}
	}
	return out
}

func (c *client) cmdHookEnv(ctx context.Context, inv *args.Invocation) int {
	shell, _ := inv.Value("shell")
	if shell == "" {
		shell = filepath.Base(c.envLookup()("SHELL"))
	}
	syn, ok := syntaxFor(shell)
	if !ok {
		fmt.Fprintln(c.stderr, "jk: hook-env takes -s bash, zsh, fish, pwsh or powershell")
		return args.ExitUsage
	}
	env := c.envLookup()
	old := decodeDiff(env(diffVar))
	var want *protocol.ToolchainEnv
	if !inv.IsSet("clear") {
		if dir, err := c.jobDir(inv); err == nil {
			want, _ = c.projectEnv(ctx, dir, false, baseEnviron(c.environ(), old, c.windows))
		}
	}
	if want != nil && len(want.Path) == 0 && len(want.Set) == 0 && len(want.Unset) == 0 {
		want = nil // a project with nothing to activate changes nothing
	}
	key := ""
	if want != nil {
		b, _ := json.Marshal(want)
		key = base64.RawURLEncoding.EncodeToString(b)
	}
	if key == old.Key {
		return tui.ExitOK // nothing moved
	}
	lines := hookLines(syn, old, want, key, env)
	fmt.Fprintln(c.stdout, strings.Join(lines, "\n"))
	return tui.ExitOK
}

func (c *client) cmdActivate(_ context.Context, inv *args.Invocation) int {
	shell := ""
	if pos := inv.Positionals(); len(pos) == 1 {
		shell = pos[0]
	}
	noArg := shell == ""
	if noArg {
		shell = filepath.Base(c.envLookup()("SHELL"))
	}
	if !slices.Contains(shells, shell) {
		fmt.Fprintln(c.stderr, "jk: name the shell: jk activate bash|zsh|fish|pwsh|powershell")
		return args.ExitUsage
	}
	if noArg {
		var hint string
		switch shell {
		case "pwsh", "powershell":
			hint = fmt.Sprintf("Add this line to your PowerShell $PROFILE:\n  jk activate %s | Out-String | Invoke-Expression", shell)
		case "fish":
			hint = "Add this line to your shell's startup file (~/.config/fish/config.fish):\n  jk activate fish | source"
		default:
			hint = fmt.Sprintf("Add this line to your shell's startup file (~/.%src):\n  eval \"$(jk activate %s)\"", shell, shell)
		}
		fmt.Fprintln(c.stderr, hint)
		return tui.ExitOK
	}
	bin := filepath.Join(c.jkHome(), "bin")
	exe := "jk"
	if p, err := os.Executable(); err == nil {
		exe = p
	}
	syn, _ := syntaxFor(shell)
	q := func(v string) string { return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'" }
	fq := func(v string) string { return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'" }
	pq := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "''") + "'" }
	var script string
	switch shell {
	case "bash":
		script = `case ":${PATH:-}:" in *` + q(":"+bin+":") + `*) ;; *) export PATH=` + q(bin) + `"${PATH:+:$PATH}" ;; esac
_jk_hook() { local s=$?; eval "$(` + q(exe) + ` hook-env -s bash 2>/dev/null)"; return $s; }
if [[ "$(declare -p PROMPT_COMMAND 2>/dev/null)" == "declare -a"* ]]; then
  _jk_has=0; for _jk_p in ${PROMPT_COMMAND[@]+"${PROMPT_COMMAND[@]}"}; do [ "$_jk_p" = "_jk_hook" ] && _jk_has=1; done
  [ "$_jk_has" = 0 ] && PROMPT_COMMAND=(_jk_hook ${PROMPT_COMMAND[@]+"${PROMPT_COMMAND[@]}"})
  unset _jk_has _jk_p
else
  case ";${PROMPT_COMMAND:-};" in *";_jk_hook;"*) ;; *) PROMPT_COMMAND="_jk_hook${PROMPT_COMMAND:+;${PROMPT_COMMAND#;}}" ;; esac
fi
_jk_hook`
	case "zsh":
		script = `case ":${PATH:-}:" in *` + q(":"+bin+":") + `*) ;; *) export PATH=` + q(bin) + `"${PATH:+:$PATH}" ;; esac
_jk_hook() { local s=$?; eval "$(` + q(exe) + ` hook-env -s zsh 2>/dev/null)"; return $s; }
autoload -Uz add-zsh-hook
add-zsh-hook precmd _jk_hook
add-zsh-hook chpwd _jk_hook
_jk_hook`
	case "fish":
		script = `contains -- ` + fq(bin) + ` $PATH; or set -gx PATH ` + fq(bin) + ` $PATH
function _jk_hook --on-event fish_prompt --on-variable PWD
    ` + fq(exe) + ` hook-env -s fish 2>/dev/null | source
end
_jk_hook`
	case "pwsh", "powershell":
		script = `if (-not (($Env:PATH -split ` + pq(syn.sep) + `) -contains ` + pq(bin) + `)) { $Env:PATH = ` + pq(bin+syn.sep) + ` + $Env:PATH }
function global:_jk_hook {
    $ErrorActionPreference = 'Continue'
    $_jk = (& ` + pq(exe) + ` hook-env -s pwsh 2>$null) -join "` + "`n" + `"
    if ($_jk) { Invoke-Expression $_jk }
}
if (-not (Test-Path Variable:global:_jkPrompt)) { $global:_jkPrompt = $function:prompt }
function global:prompt { $_jkCode = $global:LASTEXITCODE; _jk_hook; if ($null -ne $_jkCode) { $global:LASTEXITCODE = $_jkCode }; if ($global:_jkPrompt) { & $global:_jkPrompt } }
_jk_hook`
	}
	fmt.Fprintln(c.stdout, script)
	return tui.ExitOK
}

func (c *client) cmdDeactivate(_ context.Context, _ *args.Invocation) int {
	fmt.Fprintln(c.stdout, "Remove the `jk activate` line from your shell's startup file, then start a new shell.\n"+
		"In this shell, `eval \"$(jk hook-env --clear -s <shell>)\"` (fish: `jk hook-env --clear -s fish | source`; PowerShell: `jk hook-env --clear -s pwsh | Out-String | Invoke-Expression`) undoes what the hook set.")
	return tui.ExitOK
}

func (c *client) cmdShell(ctx context.Context, inv *args.Invocation) int {
	con := c.console(c.decide(inv, false))
	dir, err := c.jobDir(inv)
	if err != nil {
		defer con.Close()
		return c.fail(con, "Shell", err.Error())
	}
	want, notes := c.projectEnv(ctx, dir, true, baseEnviron(c.environ(), decodeDiff(c.envLookup()(diffVar)), c.windows))
	con.ErrHint(notes...)
	sh := c.envLookup()("SHELL")
	if sh == "" {
		sh = "/bin/sh"
		if filepath.Separator == '\\' {
			sh = "powershell.exe"
		}
	}
	environ := c.environ()
	if want != nil {
		set := map[string]bool{}
		for k := range want.Set {
			set[k] = true
		}
		for _, k := range want.Unset {
			set[k] = true
		}
		sep := string(os.PathListSeparator)
		var out []string
		pathKey, path := "PATH", ""
		for _, kv := range environ {
			k, v, _ := strings.Cut(kv, "=")
			switch {
			case k == "PATH" || (c.windows && strings.EqualFold(k, "PATH")):
				pathKey, path = k, v
			case !envKeyIn(set, k, c.windows):
				out = append(out, kv)
			}
		}
		for k, v := range want.Set {
			out = append(out, k+"="+v)
		}
		parts := slices.DeleteFunc(strings.Split(path, sep), func(p string) bool { return slices.Contains(want.Path, p) })
		out = append(out, pathKey+"="+strings.Join(append(slices.Clone(want.Path), parts...), sep))
		environ = out
		con.Err(con.ErrTheme().Dim("jk shell: " + strings.Join(want.Toolchains, ", ") + " active; exit to leave"))
	}
	con.Close()
	cmd := proc.Command(sh)
	cmd.Env = environ
	cmd.Stdin, cmd.Stdout, cmd.Stderr = c.stdinFile(), c.stdout, c.stderr
	restore := c.handleSignals(func(os.Signal) {})
	defer restore()
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		fmt.Fprintln(c.stderr, "jk shell: "+err.Error())
		return tui.ExitFailure
	}
	return tui.ExitOK
}

// envKeyIn reports whether k is in set (case-insensitively on Windows).
func envKeyIn(set map[string]bool, k string, windows bool) bool {
	if set[k] {
		return true
	}
	if !windows {
		return false
	}
	for s := range set {
		if strings.EqualFold(s, k) {
			return true
		}
	}
	return false
}

// hookLines undoes old (each variable back to its value before jk, its PATH entries out) and
// applies want over that base, as the commands of syn.
func hookLines(syn shellSyntax, old envDiff, want *protocol.ToolchainEnv, key string, env func(string) string) []string {
	base := func(k string) *string {
		if v, ok := old.Prev[k]; ok {
			return v
		}
		if v := env(k); v != "" {
			return &v
		}
		return nil
	}
	// The last project's directories are the front of PATH, as it put them there.
	path := strings.Split(env("PATH"), syn.sep)
	for _, p := range old.Path {
		if i := slices.Index(path, p); i >= 0 {
			path = slices.Delete(path, i, i+1)
		}
	}
	path = slices.DeleteFunc(path, func(p string) bool { return p == "" })
	final := map[string]*string{}
	for k := range old.Prev {
		final[k] = base(k)
	}
	next := envDiff{Prev: map[string]*string{}, Key: key}
	if want != nil {
		for k, v := range want.Set {
			next.Prev[k] = base(k)
			v := v
			final[k] = &v
		}
		for _, k := range want.Unset {
			next.Prev[k] = base(k)
			final[k] = nil
		}
		// First on PATH even when a copy is further down: the project's toolchain wins.
		next.Path = slices.Clone(want.Path)
		path = append(slices.Clone(next.Path), path...)
	}
	keys := make([]string, 0, len(final))
	for k := range final {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var lines []string
	for _, k := range keys {
		if v := final[k]; v != nil {
			lines = append(lines, syn.set(k, *v))
		} else {
			lines = append(lines, syn.unset(k))
		}
	}
	lines = append(lines, syn.set("PATH", strings.Join(path, syn.sep)))
	if want == nil {
		return append(lines, syn.unset(diffVar))
	}
	return append(lines, syn.set(diffVar, next.encode()))
}
