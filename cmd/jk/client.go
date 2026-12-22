package main

import (
	"context"
	"fmt"
	"io"
	"jumpkick.build/jk/internal/release"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/cmd/jk/internal/clientcfg"
	"jumpkick.build/jk/cmd/jk/internal/nerdfont"
	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/service"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// client is one invocation of jk and everything it touches outside itself, so tests can stand in
// for each piece.
type client struct {
	stdout, stderr io.Writer
	// trial is what <home>/versions/trial says to this invocation (selftrial.go); nil but for the
	// first invocations after a background update.
	trial     *selfTrial
	trialSaid sync.Once
	// rerun runs this command again with another executable (rerunAs); nil in a test's client.
	rerun func(exe string, argv []string) error
	// relaying is set while jk mcp relays: a stale jk then connects without draining (homeDial).
	relaying bool
	// reexeced is set in a jk run again as the home's current version; staleChecked and isStale
	// remember stale's answer.
	reexeced, staleChecked, isStale bool
	// recovered is the warning of a record Recover could only remove, said once by sayTrial.
	recovered string
	// own is the home this jk may change or act on (release.Own, decided once at start): the home
	// its binary is installed in, when JK_HOME names it. Zero otherwise (ownWhy says why): then this
	// jk recovers nothing, reads no trial, runs no home's binary and changes no home.
	own    release.Owned
	ownWhy string
	// entry is this jk as an entry point that did not hand over (main): its home has no install
	// (entryCheck installs one when the command may) or refused; nil for every other jk.
	entry *entryPoint
	// runHome runs the home's jk in this process's place after an entry point installed it
	// (runHome); a test's stand-in.
	runHome func(exe string, argv []string) (int, error)
	// activateEntry stands in for the unpacked jk's own activation after an entry point's install
	// (tests); nil runs it (activateUnpacked).
	activateEntry func(ctx context.Context, home, v string, env []string) error
	// updatedNote is the update notice an agent's run said into lines a verdict may replace: the
	// verdict carries it (once).
	updatedNote string
	// lockUpdate is the packages jk update moves (empty: every one); nil for every other verb.
	lockUpdate []string
	// stdin is what jk mcp relays from; os.Stdin when nil.
	stdin      io.Reader
	env        output.Env
	environ    func() []string
	terminal   output.Terminal
	dial       Dialer
	getwd      func() (string, error)
	interrupts <-chan os.Signal
	windows    bool
	// keys is the controlling terminal a live region reads Ctrl-O from; nil reads nothing.
	keys func() term.Session
	// now and size are the clock and the terminal size; time.Now and term.CurrentSize when nil.
	now  func() time.Time
	size func() term.Window
	// exit ends the process on an interrupt nobody handles; os.Exit when nil.
	exit func(int)
	// status is the terminal status reporter once a live region began.
	status *tui.TerminalStatus

	// stops delivers Ctrl-Z for the life of one job and stops delivering when it is drained by
	// the returned channel's owner; nil (tests, Windows) means no job control.
	stops func() (<-chan os.Signal, func())
	// pipes turns a broken-pipe signal into a write error for the life of one job, until the
	// returned func gives the signal its default action back; nil (tests, Windows) does nothing.
	pipes func() (stop func())
	// stopSelf stands in for stopping the process on Ctrl-Z (tests).
	stopSelf func() bool
	// detectNerd answers nerd-font auto; nil means the real detection.
	detectNerd func() output.NerdCaps
	// homeDir overrides the jk home (tests); "" means $JK_HOME, else ~/.jk.
	homeDir string
	// services stands in for the host's service manager (tests); nil is the host's.
	services func() (*service.Manager, error)
	// daemonExe stands in for this executable as the daemon a service unit runs (tests); "" is
	// this one.
	daemonExe string
	// elevated is whether this jk runs elevated on Windows (osfile.IsElevated): it starts and uses
	// the home's elevated daemon, and an installed service's daemon, which runs unelevated, is not
	// its own.
	elevated bool
	// otherDaemon stands in for transport.OtherDaemon (tests); nil asks the home.
	otherDaemon func(home string) (transport.Other, bool)
	// daemonAlive stands in for proc.Owner.Alive on the daemon a stop waits out (tests).
	daemonAlive func(proc.Owner) bool

	nerdOnce sync.Once
	nerdCaps output.NerdCaps

	hubOnce   sync.Once
	mu        sync.Mutex
	onSignal  func(os.Signal)
	signalled bool
	// held, when set, is a verb's stretch that an interrupt does not end (holdInterrupts).
	held *interruptHold

	// skipTests makes every job skip its tests (jk watch build).
	skipTests bool
	// program is what the last run job built, for jk run to start.
	program *protocol.RunCommand
	// wrote is what the last job says it wrote in the project (protocol.JobOutcome.Wrote).
	wrote []protocol.FileWrite
	// ships is what the last job's plan publishes, a label per step ("publish <name> to <where>").
	ships []string
	// startProgram stands in for starting it (tests); nil execs it.
	startProgram func(argv []string) int
	// runHook stands in for running an installed hook command for jk doctor (tests); nil execs it.
	runHook func(ctx context.Context, argv []string, stdin []byte) ([]byte, error)
	// formUpdate stands in for the daemon's update for a project of form (tests); nil asks the
	// daemon (updateForForm).
	formUpdate func(ctx context.Context, form int) (protocol.UpdateResult, error)
	// formChoose stands in for choosing the release that reads a project's form where jk may not
	// write (tests); nil chooses from the home (chooseForForm).
	formChoose func(ctx context.Context, form int, fetch bool, noFetch string) (release.Selection, error)
	// formRerun is JK_FORM_RERUN as this process started with it (newClient takes it out of the
	// environment): the form an older jk updated to this one for, or a frozen jk chose it for.
	formRerun string

	// journal stands in for the daemon's journal reads (tests); nil dials the daemon.
	journal journalAPI

	// inv is the running command's parse (decide), which its progress reads -q and -v from.
	inv *args.Invocation
	// progress is where the running command shows a fetch's progress (progressFor).
	progressMu sync.Mutex
	progress   *progressSink

	// The file layers read for the running command (configFor).
	cfg       clientcfg.Files
	cfgKey    string
	cfgLoaded bool
}

// The global options every command accepts (the earlier client's GlobalOptions, in its help
// order, without the flags that name a language's runtime: those belong to a pack's section of the
// request).
func globalOpts() []args.Opt {
	return []args.Opt{
		args.Flag("Redo every action, bypassing the action cache", "-F", "--force"),
		args.Flag("Redo every action (as -F: fetched packages are verified by digest, never fetched again)", "-r", "--redo"),
		args.Value("<FORMAT>", "Output format: text (default) or jsonl", "-O", "--output"),
		args.Flag("Terse run report; no progress", "-a", "--agent"),
		args.Flag("Suppress informational output", "-q", "--quiet"),
		args.Flag("Print additional diagnostic output", "-v", "--verbose"),
		args.Flag("Disable all progress bars and spinners", "-x", "--no-progress"),
		args.Flag("Accepted and ignored: jkd writes no timeline profile", "-M", "--no-timeline").Hide(),
		args.Flag("Disable all ANSI/color/Unicode; ASCII-only output", "-u", "--no-ansi"),
		args.Flag("Disable OSC (title, taskbar, notifications)", "-B", "--no-osc"),
		args.Flag("Always notify when a build finishes", "-Y", "--notify"),
		args.Flag("Never send desktop notifications for this run", "-z", "--no-notify"),
		args.Value("<WHEN>", "When to colorize output: auto, always, never", "-k", "--color").Validate(func(v string) string {
			if _, ok := output.ParseColor(v); !ok {
				return "invalid --color value '" + v + "': expected auto, always or never"
			}
			return ""
		}),
		args.Value("<FILE>", "Use this jk.toml for configuration", "-D", "--config-file"),
		args.Flag("Skip jk.toml discovery; use defaults", "-H", "--no-config"),
		args.Value("<DIR>", "Change to this directory before running", "-C", "--dir"),
		args.Value("<N>", "Member/worker concurrency (0=max, 1=serial)", "-j", "--jobs").Validate(func(v string) string {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err != nil || n < 0 {
				return "option -j/--jobs takes a whole number (0 = all cores), not '" + v + "'"
			}
			return ""
		}),
		args.Flag("Disable network access for this run", "-o", "--offline"),
		args.Flag("Assume yes for all confirmation prompts", "-y", "--yes").Hide(),
		args.Flag("Print version information and exit", "-V", "--version"),
		args.Flag("Show this help message and exit", "-h", "--help"),
	}
}

// machineFormats are the -O values of a command that prints JSON lines.
var machineFormats = []string{"text", "jsonl"}

// app is the command tree.
func (c *client) app() *args.App {
	a := &args.App{
		Name:    "jk",
		Product: "JumpKick",
		Tagline: "JumpKick - the workbench for coding agents and the people who direct them",
		Version: version,
		Globals: globalOpts(),
		Out:     c.stdout,
		Err:     c.stderr,
		VerbAliases: map[string][]string{
			"package": {"build"}, // Maven's word for it
		},
	}
	a.VersionLines = c.versionLines
	a.Commands = c.commands()
	a.Groups = []args.Group{
		{Heading: "Build commands:", Names: []string{"build", "test", "run", "format", "install", "publish", "native", "docs", "assemble", "image", "release", "verify", "watch"}},
		{Heading: "Report commands:", Names: []string{"history", "results", "details", "flaky", "slowest", "stats"}},
		{Heading: "Code commands:", Names: []string{"code"}},
		{Heading: "Workspace commands:", Names: []string{"cache", "cancel", "clean", "explain", "jobs", "selective", "storage", "tasks", "toolchain", "wrapper", "ide", "vscode", "sync", "bsp"}},
		{Heading: "System commands:", Names: []string{"status", "daemon", "ping", "config", "env", "doctor", "completion", "mcp", "web", "decide", "self", "version"}},
	}
	a.ShortGroups = []args.Group{
		{Heading: "Build commands:", Names: []string{"build", "test", "run", "format"}},
		{Heading: "System commands:", Names: []string{"status", "daemon", "doctor", "version"}},
	}
	a.Prepare = func(_ context.Context, globals *args.Invocation) {
		// Help and usage errors are painted before any file is read: --help and --version stay
		// as fast as the binary starts.
		d := c.decideWith(globals, false, clientcfg.Files{}, false)
		a.OutPaint = tui.HelpPainter(tui.ThemeFor(d.Out, d.Nerd))
		a.ErrPaint = tui.HelpPainter(tui.ThemeFor(d.Err, d.Nerd))
		// A record an interrupted activation left was cleared at the start: said here, so --help
		// and --version, which open no console, say it too (once: the verb's console does not).
		if c.recovered != "" {
			con := tui.NewConsole(c.stdout, c.stderr, tui.ThemeFor(d.Out, d.Nerd), tui.ThemeFor(d.Err, d.Nerd))
			if d.Machine {
				con.Machine(output.NewPrinter(c.stdout))
			}
			con.Warn("Update", c.recovered)
			c.recovered = ""
		}
		// A reader of JSON lines gets a usage error as the error record every verb's failure is
		// (tui.Console.Fail), on stdout, and no screen on stderr.
		if flag, _ := globals.Value(args.OutputOption); output.MachineRequested(flag, c.env) {
			a.UsageRecord = func(msg string) {
				_ = output.NewPrinter(c.stdout).Emit("error", output.F("title", "Usage"), output.F("message", msg))
			}
		}
		// A harness's verbs are listed only in its project; the files are read only when a help
		// screen asks.
		dir, _ := globals.Value("dir")
		if dir == "" {
			dir, _ = c.getwd()
		}
		if abs, err := filepath.Abs(dir); err == nil {
			dir = abs
		}
		a.Listed = c.listedVerbs(dir)
	}
	return a
}

// run is the whole invocation: the exit code of argv.
func (c *client) run(ctx context.Context, argv []string) int {
	c.startHub()
	defer c.closeProgress()
	a := c.app()
	globals := a.ScanGlobals(argv)
	if why := c.agentRefusal(globals); why != "" {
		if flag, _ := globals.Value(args.OutputOption); output.MachineRequested(flag, c.env) {
			_ = output.NewPrinter(c.stdout).Emit("error", output.F("title", "Refused"), output.F("message", why))
		} else {
			fmt.Fprintln(c.stderr, "jk: refused: "+why)
		}
		return tui.ExitUsage
	}
	if code, done := c.entryCheck(ctx, a, argv, globals); done {
		return code
	}
	if code, done := c.formCheck(ctx, a, argv, globals); done {
		return code
	}
	a.Unknown = func(ctx context.Context, name string, rest []string) (int, bool) {
		if code, ok := c.aliasVerb(ctx, argv, name); ok {
			return code, true
		}
		if code, ok := c.programVerb(ctx, argv, name); ok {
			return code, true
		}
		return c.kindVerb(ctx, argv, name, rest)
	}
	a.Tip = moveTip
	return a.Run(ctx, argv)
}

// decide is the output decision for a parse, over the configuration files; machine says whether
// the command prints JSON lines.
func (c *client) decide(inv *args.Invocation, machine bool) output.Decision {
	c.inv = inv
	return c.decideWith(inv, machine, c.configFor(inv), true)
}

// decideWith decides over files; nerd says whether nerd-font auto is detected (help and usage
// errors paint no private-use glyph, so the front door skips the detection).
func (c *client) decideWith(inv *args.Invocation, machine bool, files clientcfg.Files, nerd bool) output.Decision {
	layer, nerdFont := fileLayer(files)
	in := output.Inputs{
		Env:           c.env,
		Term:          c.terminal,
		Files:         layer,
		NerdFont:      nerdFont,
		Flags:         output.FlagsOf(inv.IsSet, inv.Value),
		MachineOutput: machine,
	}
	if nerd {
		in.DetectNerd = c.nerd
	}
	return output.Decide(in)
}

// console is the human streams for decision d.
func (c *client) console(d output.Decision) *tui.Console {
	return c.consoleOn(d, c.stdout, c.stderr)
}

// consoleOn is console writing to out and err in place of the process's streams (a job's lines
// held while its agent verdict is fetched).
func (c *client) consoleOn(d output.Decision, out, errw io.Writer) *tui.Console {
	// Under -O jsonl the console's lines are records on stdout (Console.Machine).
	con := tui.NewConsole(out, errw, tui.ThemeFor(d.Out, d.Nerd), tui.ThemeFor(d.Err, d.Nerd))
	if d.Agent {
		con.Bare()
	}
	if d.Machine {
		con.Machine(output.NewPrinter(out))
	}
	if c.inv != nil && c.boolSetting(c.inv, "quiet") {
		con.Quiet()
	}
	c.progressFor(d, con)
	c.sayTrial(con, d, out)
	return con
}

// textWidth is the columns a human line of stdout may take: the terminal's, else 80 (a pipe, a
// CI log).
func (c *client) textWidth(d output.Decision) int {
	if d.Out.Terminal {
		if w := c.termSize()().Cols; w > 0 {
			return w
		}
	}
	return tui.PlainBudget
}

// nerd answers nerd-font auto: the test's stand-in, else the full detection, once per process.
func (c *client) nerd() output.NerdCaps {
	if c.detectNerd != nil {
		return c.detectNerd()
	}
	c.nerdOnce.Do(func() { c.nerdCaps = nerdfont.Detect(nerdfont.Sources{Env: c.env, Home: c.jkHome()}).Caps })
	return c.nerdCaps
}

// ---- interrupts ----

// startHub routes the process's cancel signals: to the running job when one listens, else the
// process ends with 130 after restoring the terminal.
func (c *client) startHub() {
	c.hubOnce.Do(func() {
		if c.interrupts == nil {
			return
		}
		go func() {
			for s := range c.interrupts {
				c.mu.Lock()
				h := c.onSignal
				c.signalled = true
				c.mu.Unlock()
				if h != nil {
					h(s)
					continue
				}
				c.endInterrupted()
			}
		}()
	})
}

// endInterrupted ends the process as an interrupt nobody handles does.
func (c *client) endInterrupted() {
	term.Shutdown()
	if c.exit != nil {
		c.exit(tui.ExitInterrupted)
	} else {
		os.Exit(tui.ExitInterrupted)
	}
}

// handleSignals makes h the receiver of interrupts until the returned func is called.
func (c *client) handleSignals(h func(os.Signal)) (restore func()) {
	c.mu.Lock()
	prev := c.onSignal
	c.onSignal = h
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		c.onSignal = prev
		c.mu.Unlock()
	}
}

// interruptHold is a stretch of a verb that must end one of two ways, whole or taken back: an
// interrupt during it is noted and ends nothing by itself. The verb asks pressed between its steps.
type interruptHold struct {
	mu      sync.Mutex
	presses int
	closed  bool // over: a press ends the process again
	cancel  context.CancelFunc
	// waits says no press ends a step by force: Windows knows no soft end for a process, and one git
	// is killed at leaves its lock files. A console's Ctrl-C reaches git there by itself.
	waits   bool
	restore func()
}

// holdInterrupts begins a hold; say tells the person, at the first interrupt, what happens now. A
// job run meanwhile is cancelled by it as ever, and waited for (runJobAt).
func (c *client) holdInterrupts(say func()) *interruptHold {
	h := &interruptHold{waits: c.windows}
	unhandle := c.handleSignals(func(os.Signal) {
		switch h.press() {
		case 0:
			c.endInterrupted()
		case 1:
			say()
		}
	})
	c.held = h
	h.restore = func() { c.held = nil; unhandle() }
	return h
}

func (h *interruptHold) release() { h.restore() }

// close ends the hold unless an interrupt came during it: from then on one is what it is without a
// hold, so no interrupt is both noted and passed over.
func (h *interruptHold) close() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = h.presses == 0
	return h.closed
}

// press notes an interrupt and is how many there were, 0 once the hold is over. The second ends the
// step under way.
func (h *interruptHold) press() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return 0
	}
	h.presses++
	if h.presses > 1 && h.cancel != nil && !h.waits {
		h.cancel()
	}
	return h.presses
}

func (h *interruptHold) pressed() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.presses > 0
}

// step is the context of a step that may take long (a hook, a signature); done ends it.
func (h *interruptHold) step() (ctx context.Context, done func()) {
	ctx, cancel := context.WithCancel(context.Background())
	h.mu.Lock()
	defer h.mu.Unlock()
	h.cancel = cancel
	return ctx, func() {
		h.mu.Lock()
		h.cancel = nil
		h.mu.Unlock()
		cancel()
	}
}

// handleStop routes Ctrl-Z (SIGTSTP) while a job runs: suspend asks the daemon to stop the job
// and gives the terminal back; then the process stops itself, and on fg resume takes the terminal
// again and resumes the job (the earlier client's GlobalSuspend). The returned func uninstalls it.
// Where there is no stop signal (Windows) it does nothing.
func (c *client) handleStop(suspend, resume func()) (restore func()) {
	if c.stops == nil {
		return func() {}
	}
	ch, stop := c.stops()
	if ch == nil {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case <-ch:
				suspend()
				stopped := c.stopProcess()
				resume()
				if !stopped {
					_, _ = io.WriteString(c.stderr, "jk: could not stop; the build continues\n")
				}
			}
		}
	}()
	return func() {
		stop()
		close(done)
	}
}

// stopProcess hands the shell its terminal, stops the process until fg, and takes the terminal
// back; false when the process could not stop itself.
func (c *client) stopProcess() bool {
	if c.stopSelf != nil {
		return c.stopSelf()
	}
	term.SuspendForStop()
	defer term.ResumeAfterStop()
	return term.StopSelf()
}

func (c *client) clock() func() time.Time {
	if c.now != nil {
		return c.now
	}
	return time.Now
}

func (c *client) termSize() func() term.Window {
	if c.size != nil {
		return c.size
	}
	return term.CurrentSize
}

// moveTip answers a command that asks to move a file (jk move, jk code mv): the rename that moves
// it and fixes its imports, from the words after it (the path, the new path).
func moveTip(qualified string, rest []string) string {
	words := strings.Fields(qualified)
	if !callform.MovesFile(words[len(words)-1]) {
		return ""
	}
	var pos []string
	for _, w := range rest {
		if !strings.HasPrefix(w, "-") {
			pos = append(pos, w)
		}
	}
	pos = append(pos, "", "")
	return "a file moves, its imports fixed, by rename:\n" + callform.CLI.MoveFile(pos[0], pos[1])
}
