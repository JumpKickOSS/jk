package main

import (
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"

	xterm "golang.org/x/term"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// runProgram starts what jk run built, in jk's working directory with jk's environment (less
// jk's own secrets: programEnv) and
// streams (the terminal, when there is one), the user's arguments appended, and returns its exit
// status: a signal's 128+n on Unix, as the shell reports it. While it runs, jk does not exit on
// an interrupt: the program gets it (from the terminal, as the foreground process group's member;
// forwarded by jk when there is no terminal) and decides.
func (c *client) runProgram(inv *args.Invocation, cmd *protocol.RunCommand, extra []string) int {
	return c.runProgramEnv(inv, cmd, extra, nil)
}

// runProgramEnv is runProgram with env set over jk's own environment (a resolved tool's).
func (c *client) runProgramEnv(inv *args.Invocation, cmd *protocol.RunCommand, extra []string, env map[string]string) int {
	argv := append(append([]string{}, cmd.Argv...), extra...)
	if c.startProgram != nil {
		return c.startProgram(argv)
	}
	p := proc.Command(argv[0], argv[1:]...)
	p.Env = programEnv(env)
	p.Stdin = c.stdinFile()
	p.Stdout, p.Stderr = c.stdout, c.stderr
	if err := p.Start(); err != nil {
		return c.failAlone(inv, "Run", cmd.Program+": "+err.Error(), tui.ExitFailure)
	}
	f, isFile := p.Stdin.(*os.File)
	tty := isFile && xterm.IsTerminal(int(f.Fd()))
	restore := c.handleSignals(func(s os.Signal) {
		if !tty || !isInterrupt(s) {
			_ = p.Process.Signal(s)
		}
	})
	defer restore()
	err := p.Wait()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ee):
		return exitStatus(ee.ProcessState)
	default:
		return c.failAlone(inv, "Run", cmd.Program+": "+err.Error(), tui.ExitFailure)
	}
}

// programEnv is the environment of a program jk starts for the user (what jk run built, a tool jk
// resolved): jk's own, less jk's own secrets (internal/secrets: a repository's login, the remote
// cache's token, the signing passphrase), which jk reads for itself and no program needs, with env
// set over it.
func programEnv(env map[string]string) []string {
	out := secrets.WithoutOwn(os.Environ(), nil)
	for _, k := range slices.Sorted(maps.Keys(env)) {
		out = append(out, k+"="+env[k])
	}
	return out
}

// withEnvDefaults is env with each of defaults the caller's environment (lookup) leaves unset or
// empty and env does not set: "${NAME}" in a default's value is the caller's NAME, and a default
// naming a variable the caller has not set (or set empty) is left out, so the program keeps its
// own default (a resolved tool's user home under the caller's HOME, protocol.ToolResolveResult).
func withEnvDefaults(env, defaults map[string]string, lookup func(string) (string, bool)) map[string]string {
	if len(defaults) == 0 {
		return env
	}
	out := maps.Clone(env)
	if out == nil {
		out = map[string]string{}
	}
	for k, v := range defaults {
		if _, set := out[k]; set {
			continue
		}
		if have, ok := lookup(k); ok && have != "" {
			continue
		}
		if val, ok := expandDefault(v, lookup); ok {
			out[k] = val
		}
	}
	return out
}

// withArgvDefaults is argv with those of defaults that name only variables the caller has set, the
// user's arguments still to come (protocol.ToolResolveResult.ArgvDefault).
func withArgvDefaults(argv, defaults []string, lookup func(string) (string, bool)) []string {
	out := slices.Clone(argv)
	for _, d := range defaults {
		if val, ok := expandDefault(d, lookup); ok {
			out = append(out, val)
		}
	}
	return out
}

// expandDefault is v with "${NAME}" the caller's NAME; ok is false when one is unset or empty.
func expandDefault(v string, lookup func(string) (string, bool)) (val string, ok bool) {
	ok = true
	val = os.Expand(v, func(name string) string {
		got, set := lookup(name)
		if !set || got == "" {
			ok = false
		}
		return got
	})
	return val, ok
}

// stdinFile is the program's standard input: jk's own.
func (c *client) stdinFile() io.Reader {
	if c.stdin != nil {
		return c.stdin
	}
	return os.Stdin
}
