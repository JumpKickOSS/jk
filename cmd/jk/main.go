// Command jk is JumpKick's one executable: the client, one front door for every language, and,
// by its arguments, the daemon and the go command's cache program (role). Invoked as jkx it is
// exactly "jk tool run …".
//
// It parses the command line, decides what each output stream may carry (output.Decide), and
// either answers by itself (--version, --help) or talks to the jkd daemon over the client
// contract and renders what the daemon streams back (internal/tui).
//
// What the client keeps for itself:
//
//   - Configuration: the [config] table of <jk home>/config.toml and of the project's jk.toml
//     (internal/clientcfg), read only when a command runs, laid under the environment and the
//     flags, and shown with provenance by `jk config`. Nerd Font auto-detection is
//     internal/nerdfont.
//   - Build-shaped verbs (build, test, run): the job's events rendered live, the window title,
//     the desktop notification, Ctrl-Z as job/suspend and job/resume around stopping the process.
//   - Daemon control (start, stop with its live drain view, restart, status, ping), and the
//     daemon as a user service (install-service, uninstall-service: cmd/jk/service.go).
//   - Journal reads (history, results, details, flaky, slowest) over the planned history/*,
//     details, flaky and slowest methods; results reads the run's file from disk.
//   - Local reports: env (.env layering), doctor (terminal, configuration, home, daemon),
//     completion (internal/completion), and mcp, the stdio relay to the daemon's HTTP /mcp
//     endpoint (internal/mcpbridge).
package main

import (
	"context"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/daemoncmd"
	"jumpkick.build/jk/internal/gopack/cacheprog"
	"jumpkick.build/jk/internal/gopack/testwatch"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/phases"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/transport"
)

// version is set at link time (-ldflags "-X main.version=…").
var version = "0.0.0-dev"

func main() {
	prog := args.BaseName(os.Args[0])
	if prog != args.JkxName {
		if code, ok := role(os.Args[1:]); ok {
			os.Exit(code)
		}
	}
	// An entry point (a package manager's jk) runs the home's jk in its place; a home's own jk pays
	// one string comparison for the question, and takes the entry point's mark out of its
	// environment.
	exe, exeErr := os.Executable()
	entry, handed, done := enter(exe, exeErr, os.Args, os.LookupEnv, runHome)
	if done {
		os.Exit(handed)
	}
	start := time.Now()
	term.Bootstrap()
	defer term.RestoreOnPanic()
	argv := args.RewriteForProgramName(os.Args[1:], prog)
	c := newClient(exe, exeErr, entry)
	code := c.run(context.Background(), argv)
	term.Shutdown()
	phases.Mark("jk", start, "argv", strings.Join(argv, ","), "exit", code)
	os.Exit(code)
}

// role runs the process as one of jk's roles that are not the client, when argv (the arguments
// after the program) names one, before an entry point's hand-over (a role is never handed over): the daemon (`jk daemon run`, `jk daemon supervise`, `jk daemon
// graph-parse`: internal/daemoncmd), the go command's cache program (`jk gocacheprog`:
// internal/gopack/cacheprog) or the watch a Go test action runs go test under (`jk gotest`:
// internal/gopack/testwatch). jk is one executable: a client spawns the daemon, a service manager
// runs it and the go command starts the cache program by these arguments. It comes before the
// client's terminal bootstrap, its argument parser and anything else a role does not need, and
// matches the words exactly: a role takes no global option. The command table knows them too
// (roleCommand), hidden but for `jk daemon run`.
func role(argv []string) (int, bool) {
	switch {
	case len(argv) >= 2 && argv[0] == transport.DaemonCommand && daemoncmd.IsRole(argv[1]):
		return daemoncmd.Main(argv[1], argv[2:], version), true
	case len(argv) >= 1 && argv[0] == cacheprog.Command:
		return cacheprog.Main(argv[1:], os.Stdin, os.Stdout, os.Stderr), true
	case len(argv) >= 1 && argv[0] == testwatch.Command:
		return testwatch.Main(argv[1:], os.Stdout, os.Stderr), true
	}
	return 0, false
}

// isRole reports whether argv names one of the roles role runs.
func isRole(argv []string) bool {
	return len(argv) >= 2 && argv[0] == transport.DaemonCommand && daemoncmd.IsRole(argv[1]) ||
		len(argv) >= 1 && (argv[0] == cacheprog.Command || argv[0] == testwatch.Command)
}

// newClient is the client wired to the process: its streams, environment, terminal and daemon.
// exe is the running executable (os.Executable, and its error), entry this jk as an entry point
// (nil when it is none).
func newClient(exe string, exeErr error, entry *entryPoint) *client {
	sigs := make(chan os.Signal, 2)
	signal.Notify(sigs, term.CancelSignals()...)
	c := &client{
		stdout:     os.Stdout,
		stderr:     os.Stderr,
		env:        output.OSEnv(),
		environ:    os.Environ,
		terminal:   output.System(),
		getwd:      longWd,
		interrupts: sigs,
		windows:    runtime.GOOS == "windows",
		elevated:   osfile.IsElevated(),
		keys:       term.Controlling,
		stops:      stopSignals,
		pipes:      catchBrokenPipe,
		entry:      entry,
		runHome:    runHome,
	}
	c.dial = c.homeDial(c.trialDial(c.progressDial(dialDaemon)))
	// A run again on Windows is a child: the parent waits for it and exits with its code, and an
	// interrupt meanwhile is the child's (it shares the console) and never ends the parent first.
	c.rerun = func(exe string, argv []string) error {
		restore := c.handleSignals(func(os.Signal) {})
		defer restore()
		return rerunAs(exe, argv)
	}
	if os.Getenv(staleReexecEnv) != "" {
		// Run again as the home's current version (homeDial): never again, and nothing it starts
		// inherits the mark.
		c.reexeced = true
		_ = os.Unsetenv(staleReexecEnv)
	}
	// An activation a kill or a failure left half done is finished or undone before anything else
	// (only tried: while another holds the lock, this jk runs as the binary it is). The jk that
	// finished one runs again as the version now current, which says why it is what it is.
	// A person's own activation (jk self update, rollback, activate) supersedes such a record under
	// the lock instead: what it asks for wins.
	// All of it only in the home this jk is installed in (release.Own): a jk whose JK_HOME names
	// another home acts on nothing of that home's versions, and runs as the binary it is.
	if exeErr != nil {
		c.ownWhy = exeErr.Error()
	} else if own, err := release.Own(c.jkHome(), exe); err != nil {
		c.ownWhy = err.Error()
	} else {
		c.own = own
	}
	if !explicitActivation(os.Args[1:]) {
		if r, err := release.Recover(c.own); err == nil {
			c.recovered = r.Warning
			if r.Done && c.stale() {
				term.Shutdown()
				_ = os.Setenv(staleReexecEnv, version)
				_ = c.rerun(homeExe(c.own), os.Args)
			}
		} else {
			c.recovered = err.Error()
		}
	}
	if c.trial = readSelfTrial(c.own); c.trial != nil {
		c.trial.rerun = c.rerun
	}
	// The form's re-run guard is this process's alone: what it starts (the daemon, a job's
	// processes, another jk) does not inherit it.
	c.formRerun = os.Getenv(formRerunVar)
	_ = os.Unsetenv(formRerunVar)
	return c
}

// longWd is the working directory with Windows' 8.3 short names spelled out (osfile.LongPath): a
// shell started under C:\Users\RUNNER~1 keeps that spelling, the daemon names the workspace by
// its real one, and a file joined onto the short spelling was not found in the graph.
func longWd() (string, error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return osfile.LongPath(wd), nil
}

// stopSignals is a channel of Ctrl-Z (SIGTSTP) for the process, or nil where there is none. Once
// notified the signal no longer stops jk by itself: the job's handler suspends and stops it, until
// the returned func gives the signal its default action back.
func stopSignals() (<-chan os.Signal, func()) {
	sig, ok := term.StopSignal()
	if !ok {
		return nil, nil
	}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, sig)
	return ch, func() { signal.Stop(ch) }
}

// explicitActivation says argv is a verb that makes a version current by the person's word: jk
// self update, self rollback or self activate (the installers'). Their own activation supersedes a
// record an interrupted one left, so the client's start does not finish that record first.
func explicitActivation(argv []string) bool {
	var words []string
	for _, a := range argv {
		if !strings.HasPrefix(a, "-") {
			words = append(words, a)
		}
		if len(words) == 2 {
			break
		}
	}
	return len(words) == 2 && words[0] == "self" && (words[1] == "update" || words[1] == "rollback" || words[1] == "activate")
}
