package main

import (
	"fmt"
	"os"
	"path/filepath"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/tui"
)

// An entry point (release.IsEntry) is the jk a package manager installs: it runs the home's jk in
// its place (handOver), before the client's terminal bootstrap and anything else, with the
// arguments it was given. A home with no install yet is installed first, by the client
// (entryInstall), when the command may; otherwise the entry point runs the command as itself.

// entryEnv is set on the home's jk an entry point hands over to. An entry point that finds it set
// was started by another as a home's jk: a loop, refused. The home's jk takes it out of its own
// environment as it starts (main), so nothing it starts inherits it.
const entryEnv = "JK_ENTRY"

// entryPoint is this jk as an entry point: its real path, the home it hands over to or installs
// into (release.EntryHome), the home's jk to run (run, "" when the home has none installed), and
// why it may not run the home's jk nor install one (refused: the home fails a check, or the loop
// guard; the command then fails with exit 2, but --version and --help answer).
type entryPoint struct {
	exe, home string
	run       string
	refused   string
}

// findEntry is this jk as an entry point, nil when it is none. exe is the running executable
// (os.Executable). A home's own jk, <home>/bin/jk for the home the environment names, is answered
// by comparing two strings; any other is resolved and its archive root looked at (release.IsEntry).
func findEntry(exe string, lookup func(string) (string, bool)) *entryPoint {
	home, homeErr := release.EntryHome(lookup)
	if homeErr == nil && filepath.Dir(exe) == filepath.Join(home, "bin") {
		return nil
	}
	real, err := filepath.EvalSymlinks(exe)
	if err != nil || !release.IsEntry(real) {
		return nil
	}
	e := &entryPoint{exe: real, home: home}
	if homeErr != nil {
		e.refused = homeErr.Error()
		return e
	}
	if v, ok := lookup(entryEnv); ok && v != "" {
		e.refused = fmt.Sprintf("%s is set: this jk (%s) was started as the jk of %s by an entry point, and is one itself, so %s is not the jk installed there; remove it and run the installer (or jk self update), or unset %s",
			entryEnv, real, home, filepath.Join(home, "bin", exeBase()), entryEnv)
		return e
	}
	run, err := release.Runnable(home)
	if err != nil {
		e.refused = err.Error() + " (nothing of " + home + " was run)"
		return e
	}
	e.run = run
	return e
}

// enter is main's step for an entry point, after the roles (one is never handed over, nor an
// entry point): this jk as an entry point (nil when it is none: then entryEnv, an entry point's mark on the home's jk it started, is taken out of the
// environment), and done with the home's jk's exit code when that ran in this process's place.
func enter(exe string, exeErr error, argv []string, lookup func(string) (string, bool), run func(exe string, argv []string) (int, error)) (e *entryPoint, code int, done bool) {
	roleArgs := len(argv) > 0 && args.BaseName(argv[0]) != args.JkxName && isRole(argv[1:])
	if exeErr == nil && !roleArgs {
		e = findEntry(exe, lookup)
	}
	if e == nil {
		if _, ok := lookup(entryEnv); ok {
			_ = os.Unsetenv(entryEnv)
		}
		return nil, 0, false
	}
	code, done = handOver(e, argv, run)
	return e, code, done
}

// handOver runs the home's jk in this process's place with argv (argv[0] kept: jkx stays jkx) and
// entryEnv set, when e has one to run (run: runHome, which on Unix makes this process the home's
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

// entryEnviron is this process's environment with entryEnv set, for the home's jk.
func entryEnviron() []string { return append(os.Environ(), entryEnv+"=1") }

// exeBase is jk's file name on this platform.
func exeBase() string {
	if filepath.Separator == '\\' {
		return "jk.exe"
	}
	return "jk"
}

// entryCheck answers a command of an entry point that did not hand over (main): one the home
// refuses fails with exit 2, saying why (--version and --help answer as this jk). done false: the
// command runs as this jk.
func (c *client) entryCheck(a *args.App, argv []string, globals *args.Invocation) (code int, done bool) {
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
	if e.refused != "" {
		// jk mcp's stdout is the protocol: its refusal goes to stderr alone.
		con := c.console(c.decide(globals, verb != "mcp"))
		defer con.Close()
		con.Fail("Home", e.refused)
		return tui.ExitConfig, true
	}
	return 0, false
}
