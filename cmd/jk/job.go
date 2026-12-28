package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/cmd/jk/internal/clientcfg"
	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/phases"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// jobCommand is a build-shaped verb: it submits a job with the neutral request and renders its
// events. The verb picks the stages; the request is the same for every one.
func (c *client) jobCommand(verb, title, help string) *args.Command {
	cmd := &args.Command{
		Name: verb, Help: help, OutputFormats: machineFormats,
		Options: []args.Opt{
			args.Value("<MEMBERS>", "Only these members (comma-separated paths or names)", "-m", "--members").SplitOn(","),
			args.Flag("Stop at the first failure (default: run everything that does not depend on it)", "--fail-fast"),
			args.Value("<NAME>", "Build with this [profiles.<name>] of the workspace", "-p", "--profile"),
			args.Flag("Resolve dependencies again at the newest versions the manifests allow, and write the lock", "--update-lock"),
		},
	}
	if verb == "run" {
		cmd.Params = []args.Param{{Name: "ARGS", Help: "Arguments for the program", Arity: args.ZeroOrMore}}
	}
	if verb == "build" || verb == "install" || verb == "publish" {
		cmd.Options = append(cmd.Options, args.Flag("Skip tests: compile and package only (test sources are not compiled)", "-S", "--skip-tests"))
	}
	if verb == "build" {
		cmd.Options = append(cmd.Options, args.Flag("Also train the program's startup cache from a run of it", "-T", "--aot-cache"))
	}
	if slices.Contains(variantVerbs, verb) {
		cmd.Options = append(cmd.Options,
			args.Value("<DIM>=<VALUE>", "Build this variant: a value of a dimension the manifest declares, or a bare value where it declares one (repeatable, comma-separated)", "-i", "--variant").SplitOn(","),
			args.Flag("Build the release build type (--variant build-type=release)", "--release"))
	}
	if verb == "test" {
		cmd.Options = append(cmd.Options, testSelectionOpts()...)
	}
	if verb == "publish" {
		cmd.Options = append(cmd.Options,
			args.Value("<NAME|URL>", "Publish here: a repository the manifest declares, a URL, or central (default: the manifest's)", "-R", "--repository"),
			args.Flag("Publish a snapshot version too", "-s", "--allow-snapshot"),
			args.Flag("Build and say what would be published; send nothing", "-U", "--dry-run"))
	}
	if verb == "assemble" {
		cmd.Options = append(cmd.Options,
			args.Flag("Bundle every runtime dependency into one archive, for this run only", "-U", "--fat"),
			args.Flag("Also shrink that bundle, for this run only (beside the fat one)", "-W", "--minified"))
		cmd.Aliases = []string{"assembly"}
	}
	if verb == "image" {
		cmd.Options = append(cmd.Options,
			args.Value("<NAME>", "The image's entry point over the manifest's", "-T", "--main"),
			args.Value("<REGISTRY>", "Push to this registry over the manifest's", "-U", "--registry"),
			args.Value("<TAG>", "Tag the image so over the manifest's", "-W", "--tag"),
			args.Value("<PATH>", "Write the image as an archive instead of pushing it (here, else beside the member's outputs)", "-Z", "--tarball").WithFallback(""),
			args.Value("<EXE>", "Load into this local container engine (when neither --registry nor --tarball)", "-X", "--engine"),
			args.Flag("Refused: jk does not sign images yet", "--sigstore"))
	}
	if verb == "format" {
		cmd.Options = append(cmd.Options, args.Flag("Report the sources that are not formatted, and fail; rewrite nothing", "--check"),
			args.Value("<STYLE>", "Format in this style over the manifest's [format] style: a preset (standard) or a style a language's harness names", "--style"))
	}
	if verb == "audit" {
		cmd.Options = append(cmd.Options,
			args.Value("<LEVEL>", "Fail on advisories at or above this severity: critical, high, medium, low (default low)", "--severity").
				Validate(func(v string) string {
					if !slices.Contains([]string{"critical", "high", "medium", "low"}, strings.ToLower(v)) {
						return "--severity is critical, high, medium or low"
					}
					return ""
				}),
			args.Value("<FILE>", "Write the findings as an OpenVEX document", "--vex"),
			args.Value("<URL>", "The advisory database's base URL", "--advisories").Hide(),
			args.Value("<DATE>", "Judge ignore entries on this date (YYYY-MM-DD)", "--as-of").Hide())
	}
	if verb == "guard" {
		cmd.Params = []args.Param{{Name: "SUBCOMMAND", Help: "explain [<rule>] prints a rule's card or the catalogue; freeze <rule> -W <why> accepts its current violations", Arity: args.ZeroOrMore}}
		cmd.Options = append(cmd.Options,
			args.Value("<TEXT>", "freeze: why these sites are accepted", "-W", "--reason"),
			args.Flag("freeze: drop a removed rule's entries", "-Z", "--retire"),
			args.Flag("freeze: accept a rule whose population shrank", "--accept-scope"),
			args.Value("<KIND>", "explain: a rule kind's keys and an example", "--schema"))
	}
	cmd.Run = func(ctx context.Context, inv *args.Invocation) int {
		if verb == "test" && inv.IsSet("exclusive") && len(inv.Values("members")) == 0 {
			con := c.console(c.decide(inv, true))
			defer con.Close()
			c.fail(con, title, "-X/--exclusive needs -m: the members whose tests run")
			return tui.ExitUsage
		}
		code := c.runJob(ctx, inv, verb, title)
		if verb == "run" && code == tui.ExitOK && c.program != nil {
			// The build's console and the daemon connection are closed: the program gets the
			// terminal to itself.
			return c.runProgram(inv, c.program, inv.Positionals())
		}
		return code
	}
	return cmd
}

// variantVerbs are the verbs that build a member's artifacts, so a build variant selects what
// they build.
var variantVerbs = []string{"build", "test", "run", "compile", "package", "dist", "install", "publish", "assemble", "native", "image", "guard"}

// buildRequest is the neutral request the flags and the client configuration describe.
func (c *client) buildRequest(inv *args.Invocation) *protocol.BuildRequest {
	r := &protocol.BuildRequest{
		Members:      inv.Values("members"),
		Offline:      c.boolSetting(inv, "offline"),
		Force:        c.boolSetting(inv, "force"),
		Verbose:      c.boolSetting(inv, "verbose"),
		FailFast:     inv.IsSet("fail-fast"),
		SkipTests:    inv.IsSet("skip-tests") || c.skipTests,
		StartupCache: inv.IsSet("aot-cache"),
		Check:        inv.IsSet("check"),
	}
	// -r redoes the work as -F does: jkd verifies every package it fetched by digest, so neither
	// fetches one again.
	if inv.IsSet("redo") {
		r.Force = true
	}
	r.FreshenLock = inv.IsSet("update-lock")
	r.Relock = inv.Command != nil && inv.Command.Name == "lock"
	if v, ok := inv.Value("profile"); ok {
		r.Profile = strings.TrimSpace(v)
	}
	for _, v := range inv.Values("variant") {
		if v = strings.TrimSpace(v); v != "" {
			r.Variants = append(r.Variants, v)
		}
	}
	if inv.IsSet("release") {
		r.Variants = append(r.Variants, "build-type=release")
	}
	r.Tests = testSelection(inv)
	if v, ok := inv.Value("jobs"); ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			r.Workers = n
		}
	}
	if inv.Command != nil && inv.Command.Name == "test" {
		r.TestOnly = true
		r.RerunTests = inv.IsSet("rerun")
	}
	if inv.Command != nil && inv.Command.Name == "publish" {
		r.Publish = &protocol.PublishRequest{AllowSnapshot: inv.IsSet("allow-snapshot"), DryRun: inv.IsSet("dry-run")}
		if v, ok := inv.Value("repository"); ok {
			r.Publish.Repository = strings.TrimSpace(v)
		}
	}
	if inv.Command != nil && inv.Command.Name == "assemble" {
		switch {
		case inv.IsSet("minified"):
			r.Assemble = &protocol.AssembleRequest{Mode: "minified"}
		case inv.IsSet("fat"):
			r.Assemble = &protocol.AssembleRequest{Mode: "fat"}
		}
	}
	if inv.Command != nil && inv.Command.Name == "image" {
		r.Image = &protocol.ImageRequest{Sign: inv.IsSet("sigstore")}
		if v, ok := inv.Value("main"); ok {
			r.Image.Main = strings.TrimSpace(v)
		}
		if v, ok := inv.Value("registry"); ok {
			r.Image.Registry = strings.TrimSpace(v)
		}
		if v, ok := inv.Value("tag"); ok {
			r.Image.Tag = strings.TrimSpace(v)
		}
		if v, ok := inv.Value("tarball"); ok {
			r.Image.Archive = true
			if strings.TrimSpace(v) != "" {
				r.Image.Tarball = absPath(c, inv, strings.TrimSpace(v))
			}
		}
		if v, ok := inv.Value("engine"); ok {
			r.Image.Engine = strings.TrimSpace(v)
		}
	}
	if inv.Command != nil && inv.Command.Name == "audit" {
		r.Audit = &protocol.AuditRequest{}
		if v, ok := inv.Value("severity"); ok {
			r.Audit.Severity = strings.ToLower(strings.TrimSpace(v))
		}
		if v, ok := inv.Value("vex"); ok && strings.TrimSpace(v) != "" {
			r.Audit.Vex = absPath(c, inv, strings.TrimSpace(v))
		}
		if v, ok := inv.Value("advisories"); ok {
			r.Audit.Source = strings.TrimSpace(v)
		}
		if v, ok := inv.Value("as-of"); ok {
			r.Audit.Today = strings.TrimSpace(v)
		}
	}
	if v, ok := inv.Value("style"); ok && inv.Command != nil && inv.Command.Name == "format" && strings.TrimSpace(v) != "" {
		r.Format = &protocol.FormatRequest{Style: strings.TrimSpace(v)}
	}
	if inv.Command != nil && inv.Command.Name == "guard" {
		r.Guard = guardRequest(inv)
	}
	if c.lockUpdate != nil { // jk update: the lock moves (these packages, or every one)
		r.FreshenLock, r.Update = true, c.lockUpdate
	}
	return r
}

// testSelectionOpts are jk test's selection flags: what they name reaches every pack in the
// plan request (BuildRequest.tests), and a pack planning tests that does not say it applied a part
// fails the job rather than run every test.
func testSelectionOpts() []args.Opt {
	return []args.Opt{
		args.Value("<SELECTOR>", "Only these tests: a container (package, class, file), or <container>#<case>; repeatable, comma-separated", "-S", "--select").SplitOn(","),
		args.Value("<CASE>", "Only test cases of this name (in every selected container)", "--case").SplitOn(","),
		args.Value("<SUITE>", "Run this named suite instead of the default one", "-s", "--suite").SplitOn(","),
		args.Flag("Run every suite", "-A", "--all-suites"),
		args.Flag("Share the commit: the default and integration suites ([test] guard-suites), then the guard lanes", "-g", "--guard"),
		args.Value("<TAG>", "Only tests with this tag", "-I", "--include-tag").SplitOn(","),
		args.Value("<TAG>", "Leave out tests with this tag", "-E", "--exclude-tag").SplitOn(","),
		args.Flag("Measure what the tests cover and write the report; a warning names the tests it does nothing for", "-T", "--coverage"),
		args.Value("<[HOST:]PORT>", "Start the test JVM for a debugger at this address (default localhost:5005, waiting; ,suspend=n starts it at once; 0 picks a free port)", "-U", "--debug-jvm").WithFallback(""),
		args.Flag("Only the tests the workspace holds in quarantine (.jk/test/quarantine.toml)", "--quarantined"),
		args.Flag("Only the -m members' tests run; the members they need are only built", "-X", "--exclusive"),
		args.Flag("Run the tests again even when nothing changed; builds stay cached", "--rerun"),
	}
}

// testSelection is the selection jk test's flags name; nil when they name none.
func testSelection(inv *args.Invocation) *protocol.TestSelection {
	if inv.Command == nil || inv.Command.Name != "test" {
		return nil
	}
	t := &protocol.TestSelection{
		Suites: inv.Values("suite"), AllSuites: inv.IsSet("all-suites"),
		IncludeTags: inv.Values("include-tag"), ExcludeTags: inv.Values("exclude-tag"),
		Cases: inv.Values("case"),
	}
	t.Coverage = inv.IsSet("coverage")
	t.Guard = inv.IsSet("guard")
	t.Quarantined = inv.IsSet("quarantined")
	if inv.IsSet("exclusive") {
		t.OnlyMembers = inv.Values("members")
	}
	if v, ok := inv.Value("debug-jvm"); ok {
		t.Debug = debugAddress(v)
	}
	for _, sel := range inv.Values("select") {
		container, cs, hasCase := strings.Cut(strings.TrimSpace(sel), "#")
		if container != "" && !slices.Contains(t.Containers, container) {
			t.Containers = append(t.Containers, container)
		}
		if hasCase && cs != "" && !slices.Contains(t.Cases, cs) {
			t.Cases = append(t.Cases, cs)
		}
	}
	if len(t.Suites)+len(t.IncludeTags)+len(t.ExcludeTags)+len(t.Cases)+len(t.Containers)+len(t.OnlyMembers) == 0 && !t.AllSuites && !t.Coverage && !t.Guard && t.Debug == "" && !t.Quarantined {
		return nil
	}
	return t
}

// jobDir is where the job runs: -C/--dir (else the configuration's dir) against the working
// directory.
func (c *client) jobDir(inv *args.Invocation) (string, error) {
	wd, err := c.getwd()
	if err != nil {
		return "", err
	}
	d, ok := inv.Value("dir")
	if !ok || d == "" {
		if s := c.setting(inv, "dir"); s.Value.Origin != clientcfg.OriginDefault {
			d, ok = s.Value.Raw, true
		}
	}
	if ok && d != "" {
		if !filepath.IsAbs(d) {
			d = filepath.Join(wd, d)
		}
		return osfile.LongPath(d), nil
	}
	return wd, nil
}

// keyListener is a renderer that reads keys while it paints (the live region's Ctrl-O).
type keyListener interface{ ListenKeys(s term.Session) }

func (c *client) runJob(ctx context.Context, inv *args.Invocation, verb, title string) int {
	return c.runJobAt(ctx, inv, verb, title, "", nil)
}

// runJobAt is runJob in dir (empty: the invocation's) with req (nil: the invocation's flags'), for
// a verb that runs jobs of its own (jk release).
func (c *client) runJobAt(ctx context.Context, inv *args.Invocation, verb, title, at string, req *protocol.BuildRequest) int {
	// Undone last: everything the job writes, its envelope's close included, goes through it.
	defer c.survivePipeClose()()
	d := c.decide(inv, true)
	// An agent's run answers with the verdict the MCP build tool answers (agentVerdict): the
	// renderer's lines are held, and printed only when there is no verdict to print instead.
	var held *heldLines
	var con *tui.Console
	if d.Agent && !d.Machine && verb != "run" && verb != protocol.VerbDev {
		held = &heldLines{}
		con = c.consoleOn(d, held.stream(c.stdout), held.stream(c.stderr))
	} else {
		con = c.console(d)
	}
	defer held.release() // after the console's close: the lines, unless a verdict replaced them
	defer con.Close()
	opts := tui.Options{
		Title: title, Verb: verb, Decision: d, Console: con,
		Verbose: c.boolSetting(inv, "verbose"), Quiet: c.boolSetting(inv, "quiet"),
		Now: c.clock(), Size: c.termSize(),
	}
	if d.Machine {
		lw := newLagWriter(c.stdout)
		defer lw.Drain() // after the terminal line, before the streams are restored
		opts.Printer = output.NewPrinter(lw)
	}
	var session term.Session
	if d.Out.Live && !d.Machine && c.keys != nil {
		session = c.keys()
	}
	if d.Out.Live && !d.Machine {
		c.status = tui.NewTerminalStatus(tui.DetectStatusProtocol(!d.NoOsc,
			!tui.Multiplexed(func(k string) string { v, _ := c.env(k); return v }), session))
		opts.Status = c.status
	}
	var interrupted atomic.Bool
	opts.Interrupted = interrupted.Load

	dir, err := c.jobDir(inv)
	if at != "" {
		dir, err = at, nil
	}
	if err != nil {
		return tui.NewRenderer(opts).Finish(nil, err)
	}
	if req == nil {
		req = c.buildRequest(inv)
	}
	if d.Out.Live && !d.Machine && !d.NoOsc {
		opts.WindowTitle = tui.VerbTitle(verb, filepath.Base(dir))
	}
	opts.PeekOpen = c.boolSetting(inv, "build-output")
	opts.Notify = c.notifier(inv, d)
	if opts.Notify != nil {
		opts.Notify.Subject = filepath.Base(dir)
	}

	origin := "jk-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	var job, events atomic.Int64
	var ships atomic.Value
	var render struct {
		sync.Mutex
		r tui.Renderer
	}
	mux := rpc.NewMux()
	mux.Register(protocol.MethodJobEvent, rpc.Notification(func(_ context.Context, raw json.RawMessage) {
		events.Add(1)
		e, err := protocol.DecodeJobEvent(raw)
		if err != nil {
			return
		}
		h := e.Header()
		if job.Load() == 0 {
			switch v := e.(type) {
			case *protocol.JobQueued:
				if v.Origin == origin {
					job.Store(h.Job)
				}
			case *protocol.JobStarted:
				if v.Origin == origin {
					job.Store(h.Job)
				}
			}
		}
		if h.Job != job.Load() {
			return // another submit's job on this connection
		}
		if p, ok := e.(*protocol.Plan); ok {
			ships.Store(shippedBy(p))
		}
		render.Lock()
		r := render.r
		render.Unlock()
		if r != nil {
			r.Event(e)
		}
	}))
	mux.Register("env/ask", rpc.Typed(func(_ context.Context, p protocol.EnvAskParams) (protocol.EnvAskResult, error) {
		return tui.EnvAnswer(p, c.environ(), c.windows), nil
	}))

	r := tui.NewRenderer(opts)
	render.Lock()
	render.r = r
	render.Unlock()
	if kl, ok := r.(keyListener); ok && session != nil {
		kl.ListenKeys(session)
	}

	dialStart := time.Now()
	conn, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true, Handler: mux})
	phases.Mark("jk.dial", dialStart)
	if err != nil {
		return c.finishJob(r, nil, err, &interrupted)
	}
	defer conn.Close()

	callCtx, cancelCall := context.WithCancel(ctx)
	defer cancelCall()
	var presses atomic.Int32
	hold := c.held
	restore := c.handleSignals(func(os.Signal) {
		interrupted.Store(true)
		if hold != nil {
			// What the job wrote has to be known: it is cancelled and waited for, however often asked.
			hold.press()
			if presses.Add(1) == 1 {
				go cancelJob(callCtx, conn, &job, cancelCall)
			}
			return
		}
		if presses.Add(1) > 1 {
			cancelCall() // a second Ctrl-C stops waiting; $/cancel cancels the job's work
			return
		}
		if id := job.Load(); id != 0 {
			go func() {
				cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if conn.Call(cctx, "job/cancel", protocol.CancelParams{Job: id}, &protocol.CancelResult{}) != nil {
					cancelCall()
				}
			}()
			return
		}
		cancelCall()
	})
	defer restore()
	defer c.handleStop(func() {
		c.jobControl(conn, job.Load(), "job/suspend")
		if s, ok := r.(tui.Suspender); ok {
			s.Suspend()
		}
	}, func() {
		if s, ok := r.(tui.Suspender); ok {
			s.Resume()
		}
		c.jobControl(conn, job.Load(), "job/resume")
	})()

	// The job runs in this environment: jkd keys its env inputs on it and starts the job's
	// processes in it (it was started with a minimal one of its own).
	params := protocol.SubmitParams{Origin: origin, Verb: verb, Dir: dir, Build: req, Trigger: "cli", Env: envMap(c.environ()),
		// The renderers show failures and count containers; -O jsonl passes every event on.
		FailedCasesOnly: !d.Machine}
	if s := c.setting(inv, "toolchain-download"); s.Valid && (s.Value.Origin == clientcfg.OriginUser || s.Value.Origin == clientcfg.OriginProject) {
		// A file's toolchain-download reaches jkd as the variable it reads in the job's environment,
		// with the file, which a refusal names.
		if params.Env == nil {
			params.Env = map[string]string{}
		}
		params.Env["JK_TOOLCHAIN_DOWNLOAD"], params.Env[workspace.ToolchainDownloadFrom] = s.Value.Raw, s.Value.Where
	}
	if t := params.Build.Tests; t != nil && t.Debug != "" {
		addr, how, _ := strings.Cut(t.Debug, ",")
		line := "Debugger listening on " + addr
		if !strings.Contains(how, "suspend=n") {
			line += " - the test JVM waits for a debugger to attach"
		}
		if d.Machine {
			_ = opts.Printer.Emit("hint", output.F("text", line))
		} else {
			fmt.Fprintln(c.stderr, line) // now, though an agent's lines are held: the JVM waits
		}
	}
	if verb == "run" {
		if pos := inv.Positionals(); len(pos) > 0 {
			params.Args, _ = json.Marshal(map[string][]string{"args": pos})
		}
	}
	if verb == protocol.VerbDev {
		params.Args = devArgs(inv)
	}
	var outcome protocol.JobOutcome
	submitStart := time.Now()
	c.wrote, c.ships = nil, nil
	err = conn.Call(callCtx, "job/submit", params, &outcome)
	c.wrote = outcome.Wrote
	c.ships, _ = ships.Load().([]string)
	phases.Mark("jk.submit", submitStart, "events", events.Load())
	if err != nil {
		return c.finishJob(r, nil, err, &interrupted)
	}
	finishStart := time.Now()
	code := c.finishJob(r, &outcome, nil, &interrupted)
	phases.Mark("jk.finish", finishStart)
	if held != nil {
		if !interrupted.Load() && outcome.Job != 0 {
			if text, ok := c.agentVerdict(ctx, conn, outcome.Job); ok {
				held.drop()
				out := c.console(d)
				out.Script() // the verdict's bytes, as the MCP build tool answers them
				lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
				if c.updatedNote != "" {
					// The held lines said that jk was updated: the verdict says it in their place.
					lines = append(lines, c.updatedNote)
					c.updatedNote = ""
				}
				out.Out(lines...)
				out.Close()
			}
		}
	}
	if verb == "run" && code == tui.ExitOK {
		c.program = outcome.Run
		if c.program == nil {
			return c.failAlone(inv, "Run", "the daemon built nothing to run", tui.ExitFailure)
		}
	}
	return code
}

// notifier is the desktop notification of a run under decision d: none when progress, OSC or
// stdout's JSON forbid it; else to stdout when it is a live terminal, else stderr when that is.
func (c *client) notifier(inv *args.Invocation, d output.Decision) *tui.Notifier {
	if d.NoProgress || d.NoOsc || d.MachineRequested || d.Agent {
		return nil
	}
	n := &tui.Notifier{}
	switch c.notifyPolicy(inv) {
	case clientcfg.NotifyAlways:
		n.Policy = tui.NotifyAlways
	case clientcfg.NotifyNever:
		return nil
	}
	switch {
	case d.Out.Live:
		n.Out = c.stdout
	case d.Err.Live:
		n.Out = c.stderr
	default:
		return nil
	}
	return n
}

// jobControl asks the daemon to suspend or resume job (0: not known yet, nothing to ask).
func (c *client) jobControl(conn Daemon, job int64, method string) {
	if job == 0 || conn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var res protocol.ControlResult
	_ = conn.Call(ctx, method, protocol.ControlParams{Job: job}, &res)
}

// agentVerdict is the verdict the MCP build tool answers for job (journal.AgentVerdict and the
// stale-anchor lines after it), the calls it names as jk's command line: one function makes it
// for both channels. It is asked of jkd as agents/verdict, not through an MCP session, so a build
// in a shell does not make the workspace's graph active. ok is false when jkd has no record of
// the run (the rendered lines are then the answer).
func (c *client) agentVerdict(ctx context.Context, conn Daemon, job int64) (string, bool) {
	var r protocol.AgentsVerdictResult
	if err := conn.Call(ctx, "agents/verdict", protocol.AgentsVerdictParams{Job: job}, &r); err != nil || strings.TrimSpace(r.Text) == "" {
		return "", false
	}
	return r.Text, true
}

// heldLines keeps what a console writes, each write with its stream, until release writes them
// out in order or drop forgets them.
type heldLines struct {
	mu       sync.Mutex
	chunks   []heldChunk
	released bool
}

type heldChunk struct {
	w io.Writer
	b []byte
}

type heldStream struct {
	h *heldLines
	w io.Writer
}

func (s heldStream) Write(p []byte) (int, error) {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	if s.h.released {
		return s.w.Write(p)
	}
	s.h.chunks = append(s.h.chunks, heldChunk{s.w, slices.Clone(p)})
	return len(p), nil
}

// stream is a writer whose writes to w are held.
func (h *heldLines) stream(w io.Writer) io.Writer { return heldStream{h, w} }

// drop forgets the held lines; later writes pass through.
func (h *heldLines) drop() {
	h.mu.Lock()
	h.chunks, h.released = nil, true
	h.mu.Unlock()
}

// release writes the held lines in order; later writes pass through. Nil holds nothing.
func (h *heldLines) release() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.chunks {
		_, _ = c.w.Write(c.b)
	}
	h.chunks, h.released = nil, true
}

// shippedBy is the labels of p's steps that publish.
func shippedBy(p *protocol.Plan) []string {
	var out []string
	for _, m := range p.Members {
		for _, s := range m.Steps {
			if s.Stage == "publish" && s.Label != "" {
				out = append(out, s.Label)
			}
		}
	}
	return out
}

// cancelWait is how long a cancelled job that is waited for may take to end.
const cancelWait = 30 * time.Second

// cancelJob cancels the job job names once it is known, until ctx, the wait for it, ends; stop
// gives the wait up, when jkd does not answer or the job does not end within cancelWait.
func cancelJob(ctx context.Context, conn Daemon, job *atomic.Int64, stop func()) {
	giveUp := time.NewTimer(cancelWait)
	defer giveUp.Stop()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	asked := false
	for {
		if id := job.Load(); id != 0 && !asked {
			asked = true
			if conn.Call(ctx, "job/cancel", protocol.CancelParams{Job: id}, &protocol.CancelResult{}) != nil {
				stop()
				return
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-giveUp.C:
			stop()
			return
		case <-tick.C:
		}
	}
}

// finishJob settles the renderer and turns an interrupted failure into 130, as the shell does.
func (c *client) finishJob(r tui.Renderer, outcome *protocol.JobOutcome, err error, interrupted *atomic.Bool) int {
	code := r.Finish(outcome, err)
	if interrupted.Load() && code != tui.ExitOK {
		code = tui.ExitInterrupted
	}
	if seq := c.status.Exit(code); seq != "" {
		_, _ = c.stdout.Write([]byte(seq))
	}
	return code
}

// envMap is an environment's NAME=value lines as a map (a repeated name: the last wins, as a
// process sees it).
func envMap(environ []string) map[string]string {
	m := make(map[string]string, len(environ))
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			m[k] = v
		}
	}
	return m
}

// guardRequest is jk guard's subcommand and its flags; nil for a plain run of every rule.
func guardRequest(inv *args.Invocation) *protocol.GuardRequest {
	g := &protocol.GuardRequest{}
	pos := inv.Positionals()
	if len(pos) > 0 {
		switch pos[0] {
		case "explain":
			g.Explain = true
		case "freeze":
			g.Freeze = true
		}
		if len(pos) > 1 {
			g.Rule = pos[1]
		}
	}
	if v, ok := inv.Value("schema"); ok {
		g.Explain, g.Schema = true, strings.TrimSpace(v)
	}
	if v, ok := inv.Value("reason"); ok {
		g.Reason = strings.TrimSpace(v)
	}
	g.Retire, g.AcceptScope = inv.IsSet("retire"), inv.IsSet("accept-scope")
	if *g == (protocol.GuardRequest{}) {
		return nil
	}
	return g
}

// absPath is p against the job's directory when it is relative.
func absPath(c *client, inv *args.Invocation, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	if dir, err := c.jobDir(inv); err == nil {
		return filepath.Join(dir, p)
	}
	return p
}

// debugAddress is -U's spelling made concrete: [[host:]port][,suspend=y|n], empty for
// localhost:5005 suspended, a port of 0 replaced by a free one (bound and released here).
func debugAddress(v string) string {
	v = strings.TrimSpace(v)
	addr, opts, _ := strings.Cut(v, ",")
	host, port := "localhost", addr
	if h, p, ok := strings.Cut(addr, ":"); ok {
		host, port = h, p
	}
	if port == "" {
		port = "5005"
	}
	if port == "0" {
		if l, err := net.Listen("tcp", "127.0.0.1:0"); err == nil {
			port = strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
			_ = l.Close()
		}
	}
	out := host + ":" + port
	if opts != "" {
		out += "," + opts
	}
	return out
}
