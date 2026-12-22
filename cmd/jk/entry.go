package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// An entry point (release.IsEntry) is the jk a package manager installs: it runs the home's jk in
// its place (handOver), before the client's terminal bootstrap and anything else, with the
// arguments it was given. A home with no install yet is installed first, by the client
// (entryInstall), when the command may; otherwise the entry point runs the command as itself.

// entryPoint is this jk as an entry point: its real path, the home it hands over to or installs
// into (release.EntryHome; "" when the environment names none: it runs as itself), the home's jk
// to run (run, "" when the home has none installed), and why it may not run the home's jk nor
// install one (refused: the home fails a check, release.Runnable; the command then fails with exit
// 2, but --version, --help, jk self status, completion and agent-hook answer as this jk). A home
// that cannot be read (unusable: its error) is no refusal: this jk runs as itself, and an install
// into it says why it failed. The home's jk is never an entry point itself (Runnable refuses one),
// so a hand-over never comes back.
type entryPoint struct {
	exe, home string
	run       string
	refused   string
	unusable  string
}

// findEntry is this jk as an entry point, nil when it is none. exe is the running executable
// (os.Executable). A home's own jk, <home>/bin/jk for the home the environment names, is answered
// by comparing two strings; any other is resolved and its archive root looked at (release.IsEntry).
func findEntry(exe string, lookup func(string) (string, bool)) *entryPoint {
	home, homeErr := release.EntryHome(lookup)
	if homeErr == nil && home != "" && filepath.Dir(exe) == filepath.Join(home, "bin") {
		return nil
	}
	real, err := osfile.EvalLinks(exe)
	if err != nil || !release.IsEntry(real) {
		return nil
	}
	e := &entryPoint{exe: real, home: home}
	if homeErr != nil {
		e.refused = homeErr.Error()
		return e
	}
	if home == "" {
		return e
	}
	run, err := release.Runnable(home)
	if err != nil && release.IsHomeRefusal(err) {
		e.refused = err.Error() + " (nothing of " + home + " was run)"
		return e
	}
	if err != nil {
		e.unusable = err.Error()
		return e
	}
	e.run = run
	return e
}

// enter is main's step for an entry point, after the roles (one is never handed over, nor an
// entry point): this jk as an entry point (nil when it is none), and done with the home's jk's
// exit code when that ran in this process's place.
func enter(exe string, exeErr error, argv []string, lookup func(string) (string, bool), run func(exe string, argv []string) (int, error)) (e *entryPoint, code int, done bool) {
	roleArgs := len(argv) > 0 && args.BaseName(argv[0]) != args.JkxName && isRole(argv[1:])
	if exeErr == nil && !roleArgs {
		e = findEntry(exe, lookup)
	}
	if e == nil {
		return nil, 0, false
	}
	code, done = handOver(e, argv, run)
	return e, code, done
}

// handOver runs the home's jk in this process's place with argv (argv[0] kept: jkx stays jkx) and
// this process's environment, when e has one to run (run: runHome, which on Unix makes this process the home's
// jk, and on Windows runs it as a child whose exit code is code). done false: nothing ran (nothing
// installed, or refused; a start that failed is a refusal).
func handOver(e *entryPoint, argv []string, run func(exe string, argv []string) (int, error)) (code int, done bool) {
	if e == nil || e.run == "" {
		return 0, false
	}
	code, err := run(e.run, argv)
	if err != nil {
		e.refused = fmt.Sprintf("could not start %s: %v", e.run, err)
		e.run = ""
		return 0, false
	}
	return code, true
}

// exeBase is jk's file name on this platform.
func exeBase() string {
	if filepath.Separator == '\\' {
		return "jk.exe"
	}
	return "jk"
}

// entryExempt are the verbs an entry point with nothing installed runs as itself, never installing
// for them: what answers without a home (completion), jk self (status says what the entry point
// would do; update is its own, explicit install), and the hook an agent runs on every tool call,
// which must stay fast and never fail. --version, --help, version and help answer as this jk too.
var entryExempt = []string{"self", "completion", "agent-hook"}

// entryNeverFails are the verbs that answer as this jk even from a refused home: the hook an
// agent runs on every tool call, which must never fail, and the shell's completion on every Tab.
var entryNeverFails = []string{"completion", "agent-hook"}

// entryRetry is how long after a failed install an entry point runs as itself before it tries
// again; entryResolveCap bounds how long a command (not jk mcp) waits for the site to name its latest
// release;
// entryMCPCap bounds the whole install under jk mcp, whose client waits for its first answer.
var (
	entryRetry      = time.Hour
	entryResolveCap = 10 * time.Second
	entryMCPCap     = 20 * time.Second
)

// entryCode is the code of the notice an entry point gives when it installed jk.
const entryCode = "core:install"

// entryCheck answers a command of an entry point that did not hand over (main). One the home
// refuses fails with exit 2, saying why. With nothing installed, a command installs jk into the
// home, the way the installers do, and runs it there (entryInstall), unless it may not: an exempt
// verb, CI, the off switch, offline, or a failed install less than entryRetry ago
// (entryNoInstall). --version and --help always answer as this jk. done false: the command runs
// as this jk.
func (c *client) entryCheck(ctx context.Context, a *args.App, argv []string, globals *args.Invocation) (code int, done bool) {
	e := c.entry
	if e == nil {
		return 0, false
	}
	own := argv[:a.OwnArgsEnd(argv)]
	at := a.CommandIndex(own)
	if at < 0 || a.AsksForHelpOrVersion(argv) {
		return 0, false
	}
	verb := own[at]
	if cmd := a.ResolveCommand(verb).Value; cmd != nil {
		verb = cmd.Name
	}
	if verb == "help" || verb == "version" {
		return 0, false
	}
	mcp := verb == "mcp"
	if e.refused != "" && !slices.Contains(entryNeverFails, verb) && !(verb == "self" && firstArg(own[at+1:]) == "status") {
		return c.entryFail(globals, mcp, e.refused), true
	}
	if slices.Contains(entryExempt, verb) || c.entryNoInstall(globals) != "" {
		return 0, false
	}
	return c.entryInstall(ctx, globals, mcp)
}

// entryFail is an entry point's refusal: exit 2, its message on stderr (a record under -O jsonl;
// jk mcp's stdout is the protocol, so there never).
func (c *client) entryFail(inv *args.Invocation, mcp bool, msg string) int {
	con := c.console(c.decide(inv, !mcp))
	defer con.Close()
	con.Fail("Home", msg)
	return tui.ExitConfig
}

// firstArg is the first of argv that is not a flag ("" when none).
func firstArg(argv []string) string {
	for _, a := range argv {
		if !strings.HasPrefix(a, "-") {
			return a
		}
	}
	return ""
}

// noEntryHome is why an entry point has no home: the environment names none.
const noEntryHome = "no home directory to install jk into (HOME is not set): set JK_HOME to an absolute path"

// entryNoInstall is why the entry point does not install jk into its home now, "" when it may:
// no home, the off switch or CI (release.UpdatesOff: CI runs the jk it has, and fetches nothing),
// offline, or an install that failed less than entryRetry ago.
func (c *client) entryNoInstall(inv *args.Invocation) string {
	home := c.entry.home
	if home == "" {
		if why := updatesOffBy(c.getenv); why != "" {
			return why
		}
		return noEntryHome
	}
	if c.entry.unusable != "" {
		// Nothing of the home is read: only the environment can turn the install off, and the
		// install (which fails, saying why) is tried.
		if why := updatesOffBy(c.getenv); why != "" {
			return why
		}
		if c.boolSetting(inv, "offline") {
			return "offline (JK_OFFLINE, or [config] offline)"
		}
		return ""
	}
	if why, _ := release.UpdatesOff(home, c.env); why != "" {
		return why
	}
	if c.boolSetting(inv, "offline") {
		return "offline (JK_OFFLINE, or [config] offline)"
	}
	now := c.clock()()
	if r := release.LastCheck(home, now); !r.At.IsZero() && !r.OK && now.Sub(r.At) < entryRetry {
		return "the install at " + r.At.Local().Format("15:04") + " failed (" + r.Why + "); a command after " +
			r.At.Add(entryRetry).Local().Format("15:04") + " tries again"
	}
	return ""
}

// entryInstall installs jk into the entry point's home and runs the command there: the release
// resolved, fetched, verified and unpacked as the installers do (release.InstallFiles), from the
// site and keys of this binary and the home's config.toml alone (never the environment's), made
// current by its own jk self activate, then the home's jk run in this process's place. A person
// sees the download's progress and one notice, on stderr; -O jsonl gets a download and a
// self-installed record. A failure is one warning, recorded so that the next hour runs as this jk
// without trying; the command then runs as this jk (done false). Under jk mcp (mcp) all of it
// takes at most entryMCPCap, says nothing on stdout, and a run past the cap is not recorded: the
// next start tries again.
func (c *client) entryInstall(ctx context.Context, inv *args.Invocation, mcp bool) (int, bool) {
	e := c.entry
	// A person's lines go to stderr: stdout is the command's (a payload a script reads, jk mcp's
	// protocol). Under -O jsonl the records go to stdout, as every verb's.
	d := c.decide(inv, !mcp)
	var con *tui.Console
	if d.Machine {
		con = c.console(d)
	} else {
		con = c.consoleOn(d, c.stderr, c.stderr)
	}
	defer con.Close()
	if mcp {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, entryMCPCap)
		defer cancel()
	}
	// The home is checked before its config.toml is read, and config.toml before the site and
	// keys it names are trusted.
	t, err := prepareEntryHome(e.home)
	var v string
	if err == nil {
		site, keys, herr := release.HomeRelease(t.Dir())
		switch {
		case herr != nil:
			err = herr
		case len(keys) == 0:
			err = errors.New("this jk has no release key to verify a release with")
		default:
			v, err = c.installEntry(ctx, t, release.Config{Base: site, Keys: keys, Installed: version}, false)
		}
	}
	var refused *homeRefusal
	switch {
	case errors.As(err, &refused):
		con.Fail("Home", refused.Error())
		return tui.ExitConfig, true
	case err != nil && mcp && ctx.Err() != nil:
		con.Warn("Install", fmt.Sprintf("installing jk into %s took more than %s; jk mcp runs as %s, and its next start tries again",
			tildeHome(e.home), entryMCPCap, e.exe))
		return 0, false
	case err != nil && t.IsZero():
		// The home cannot be read or made: no record of the attempt can be kept there, so each
		// command says it once.
		con.Warn("Install", fmt.Sprintf("jk could not install itself into %s: %v; this command runs as %s",
			tildeHome(e.home), err, e.exe))
		return 0, false
	case err != nil:
		if ctx.Err() == nil {
			t.RecordCheck(c.clock()(), err)
		}
		con.Warn("Install", fmt.Sprintf("jk could not install itself into %s: %v; this command runs as %s, and a command after an hour tries again",
			tildeHome(e.home), err, e.exe))
		return 0, false
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).Emit("self-installed", output.F("version", v), output.F("home", t.Dir()), output.F("entryPoint", e.exe))
	} else {
		con.Diagnostic(protocol.Diagnostic{Severity: protocol.SeverityNotice, Code: entryCode,
			Message: "jk " + v + " installed in " + tildeHome(e.home) + "; it updates itself there"}, c.boolSetting(inv, "verbose"))
	}
	exe, err := release.Runnable(e.home)
	if err != nil && release.IsHomeRefusal(err) {
		con.Fail("Home", err.Error())
		return tui.ExitConfig, true
	}
	if err == nil && exe == "" {
		err = fmt.Errorf("%s has no jk after jk %s was made current there", e.home, v)
	}
	if err != nil {
		con.Warn("Install", fmt.Sprintf("%v; this command runs as %s", err, e.exe))
		return 0, false
	}
	con.Close()
	c.closeProgress()
	term.Shutdown()
	// The home's jk has the interrupt (on Windows a child sharing the console): this process
	// waits for its code and never exits first.
	restore := c.handleSignals(func(os.Signal) {})
	defer restore()
	code, err := c.runHome(exe, os.Args)
	if err != nil {
		return c.entryFail(inv, mcp, fmt.Sprintf("could not start %s: %v", exe, err)), true
	}
	return code, true
}

// homeRefusal is an entry point's home failing a check before an install wrote anything
// (release.PrepareInstall, release.CheckConfig; a release.HomeRefusal): the command fails with
// exit 2, as for an installed home.
type homeRefusal struct{ err error }

func (r *homeRefusal) Error() string { return r.err.Error() + " (nothing was installed)" }
func (r *homeRefusal) Unwrap() error { return r.err }

// getenv is c.env as os.Getenv reads: "" when unset.
func (c *client) getenv(k string) string { v, _ := c.env(k); return v }

// prepareEntryHome is the entry point's home ready for an install (release.PrepareInstall), its
// config.toml the user's own (release.CheckConfig): it names the site and keys the install
// trusts. A home that fails a check is a homeRefusal; one that cannot be read or made is the file
// system's error, the zero Target with it; no home is an error naming JK_HOME.
func prepareEntryHome(home string) (release.Target, error) {
	if home == "" {
		return release.Target{}, errors.New(noEntryHome)
	}
	t, err := release.PrepareInstall(home)
	if err == nil {
		err = release.CheckConfig(t.Dir())
	}
	if err != nil && release.IsHomeRefusal(err) {
		return release.Target{}, &homeRefusal{err}
	}
	if err != nil {
		return release.Target{}, err
	}
	return t, nil
}

// installEntry installs a release into the entry point's home t (prepareEntryHome): cfg resolved
// (cfg.Installed is the floor: a LATEST naming an older version is refused), fetched, verified and
// unpacked (release.InstallFiles), its progress on the command's sink, then made current by the
// unpacked jk's own jk self activate, unless the home has a runnable jk by then (another first
// run's). It returns the version.
func (c *client) installEntry(ctx context.Context, t release.Target, cfg release.Config, explicit bool) (v string, err error) {
	// An elevated prompt's install is the user's (Windows): what it made, the user's own.
	defer func() {
		if gerr := release.GiveHomeToUser(t.Dir()); err == nil {
			err = gerr
		}
	}()
	// jk mcp's install has its own limit (entryMCPCap, ctx's deadline), whose end is not recorded.
	rctx := ctx
	if _, bounded := ctx.Deadline(); !explicit && !bounded {
		var cancel context.CancelFunc
		rctx, cancel = context.WithTimeout(ctx, entryResolveCap)
		defer cancel()
	}
	v, err = t.Resolve(rctx, cfg)
	if err != nil && rctx.Err() != nil && ctx.Err() == nil {
		return "", fmt.Errorf("%s did not answer in %s", cfg.Base, entryResolveCap)
	}
	if err != nil {
		return "", err
	}
	cfg.Version = v
	step, end := c.releaseProgress("jk-"+v, "jk "+v, false)
	cfg.Progress = step
	_, err = release.InstallFiles(ctx, cfg, t)
	end(filepath.Join(t.Dir(), "versions", v), err)
	if err != nil {
		return v, err
	}
	if exe, err := release.Runnable(t.Dir()); err == nil && exe != "" {
		return v, nil
	}
	activate := c.activateEntry
	if activate == nil {
		activate = activateUnpacked
	}
	return v, activate(ctx, t.Dir(), v, entryActivateEnv(c.environ(), t.Dir(), explicit))
}

// activateUnpacked makes version v, unpacked under home, current: its own jk self activate <v>,
// as the installers' last step, with env. Its output is the error's when it fails.
func activateUnpacked(ctx context.Context, home, v string, env []string) error {
	jk := filepath.Join(home, "versions", v, "bin", exeBase())
	cmd := exec.CommandContext(ctx, jk, "self", "activate", v)
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		msg := strings.Join(strings.Fields(out.String()), " ")
		if len(msg) > 400 {
			msg = msg[:400] + "…"
		}
		if msg != "" {
			return fmt.Errorf("%s self activate %s: %v: %s", jk, v, err, msg)
		}
		return fmt.Errorf("%s self activate %s: %v", jk, v, err)
	}
	return nil
}

// entryActivateEnv is the environment the unpacked jk's activation runs with: environ, JK_HOME the
// home, and none of jk's marks of one process to another. An implicit install (not explicit)
// also drops JK_RELEASES_URL and JK_RELEASE_KEYS: its release was verified by the binary's and the
// home's keys alone, and so is its activation.
func entryActivateEnv(environ []string, home string, explicit bool) []string {
	drop := []string{"JK_HOME", staleReexecEnv, formRerunVar}
	if !explicit {
		drop = append(drop, "JK_RELEASES_URL", "JK_RELEASE_KEYS")
	}
	var out []string
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if slices.ContainsFunc(drop, func(d string) bool { return strings.EqualFold(d, name) }) {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "JK_HOME="+home)
}

// tildeHome is home as a person reads it: ~/… under their home directory.
func tildeHome(home string) string {
	if u, err := os.UserHomeDir(); err == nil && u != "" {
		if rel, err := filepath.Rel(u, home); err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
			return "~" + string(filepath.Separator) + rel
		}
	}
	return home
}
