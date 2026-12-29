package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/buildstamp"
	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/gopack/cacheprog"
	"jumpkick.build/jk/internal/gopack/testwatch"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// Daemon is a connection to jkd: what the client needs of an *rpc.Conn.
type Daemon interface {
	Call(ctx context.Context, method string, params, result any) error
	Notify(ctx context.Context, method string, params any) error
	Close() error
}

// DialRequest is how to reach the daemon.
type DialRequest struct {
	// Purpose is protocol.PurposeConnect or protocol.PurposeProbe.
	Purpose string
	// Spawn starts a daemon when none answers.
	Spawn bool
	// Handler serves the daemon's calls (env/ask) and notifications (job/event).
	Handler rpc.Handler
	// UpdatesOff is the client's off switch for the background update, said at hello.
	UpdatesOff string
	// Exe is the jk a spawned daemon runs from ("" this executable).
	Exe string
}

// Dialer connects to the daemon and says hello.
type Dialer func(ctx context.Context, r DialRequest) (Daemon, *protocol.HelloResult, error)

// ErrNotRunning is a dial without spawn that found no daemon.
var ErrNotRunning = errors.New("no daemon is running")

// describe is "1.2.3 · commit abcdef012345".
func describe(v, stamp string) string {
	if stamp == "" {
		stamp = "unknown"
	} else if len(stamp) > 12 && !strings.Contains(stamp, "+") {
		stamp = stamp[:12]
	}
	return v + " · commit " + stamp
}

// roleCommand is a role of the executable that is not the client (main's role takes it, by its
// exact words, before the client runs) as the command table knows it, for help, completion and
// the texts that name it. The table reaches it only after a global option (`jk -v daemon run`),
// which a role does not take: that is a usage error naming the form that works.
func (c *client) roleCommand(name, help string, hidden bool) *args.Command {
	return &args.Command{
		Name: name, Help: help, Hidden: hidden, Passthrough: true,
		Params: []args.Param{{Name: "ARGS", Help: "The role's own arguments (-h lists them)", Arity: args.ZeroOrMore}},
		Run: func(ctx context.Context, inv *args.Invocation) int {
			con := c.console(c.decide(inv, false))
			defer con.Close()
			if pos := inv.Positionals(); len(pos) > 0 && (pos[0] == "-h" || pos[0] == "--help") {
				con.Out("Usage: "+inv.Qualified+" [ARGS...]", "", help+"; `"+inv.Qualified+" -h` lists its arguments.")
				return tui.ExitOK
			}
			con.Fail("Usage", inv.Qualified+" takes no global option: run it as `"+inv.Qualified+" …`")
			return tui.ExitUsage
		},
	}
}

// versionLines follow "jk <version>" under -V -v: the client's build and the running daemon's.
func (c *client) versionLines() []string {
	lines := []string{"  client  " + describe(version, buildstamp.Commit())}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	d, hello, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeProbe})
	if err != nil {
		return append(lines, "  daemon  not running")
	}
	defer d.Close()
	line := "  daemon  " + describe(hello.Version, hello.BuildID) + " · pid " + strconv.Itoa(hello.PID)
	if hello.BuildID != "" && buildstamp.Commit() != "" && hello.BuildID != buildstamp.Commit() {
		line += " (not the client's build)"
	}
	return append(lines, line)
}

func (c *client) commands() []*args.Command {
	daemonStatus := &args.Command{
		Name: "status", Help: "Show whether the daemon runs, its jobs, memory and endpoints",
		OutputFormats: machineFormats, Run: c.cmdStatus,
	}
	daemonStart := &args.Command{Name: "start", Help: "Start the daemon for this jk home", Run: c.cmdStart}
	daemonStop := &args.Command{
		Name: "stop", Help: "Stop the daemon once its running jobs finish",
		Options: []args.Opt{args.Flag("Stop now, cancelling running jobs", "-n", "--now")},
		Run:     c.cmdStop,
	}
	daemonRestart := &args.Command{Name: "restart", Help: "Stop the daemon, then start a new one", Run: c.cmdRestart}
	daemonRoles := []*args.Command{
		c.roleCommand(transport.DaemonRun, "Be the daemon, in this process (what jk starts by itself, and a service runs)", false),
		c.roleCommand(transport.DaemonSupervise, "Be the daemon's supervisor (a Windows service task)", true),
		c.roleCommand(transport.DaemonGraphParse, "Be the graph service's parse helper", true),
	}
	cmds := []*args.Command{
		{Name: "version", Help: "Print version information", Run: func(ctx context.Context, inv *args.Invocation) int {
			fmt.Fprintln(c.stdout, "jk "+version)
			if inv.IsSet("verbose") {
				for _, l := range c.versionLines() {
					fmt.Fprintln(c.stdout, l)
				}
			}
			return 0
		}},
		{Name: "status", Help: "Show the daemon's status", OutputFormats: machineFormats, Run: c.cmdStatus},
		{
			Name: "daemon", Help: "Manage the jkd daemon",
			Subcommands: append(append([]*args.Command{daemonStart, daemonStop, daemonRestart, daemonStatus}, c.serviceCommands()...), daemonRoles...),
			Default:     daemonStatus,
		},
		{Name: "ping", Help: "Check that the daemon answers, and how fast", Run: c.cmdPing},
		c.jobCommand("build", "Build", "Build the workspace or the members given"),
		c.jobCommand("test", "Test", "Build and run the tests"),
		c.jobCommand("run", "Run", "Build, then run the program"),
		toolCommand(c),
		c.jobCommand("format", "Format", "Format the sources (--check: report what is not formatted)"),
		c.jobCommand("install", "Install", "Build and install the members' artifacts into the local package repository"),
		c.jobCommand("publish", "Publish", "Build and publish the members' artifacts to a package repository"),
		c.jobCommand("native", "Native", "Build the programs' native executables (slow: minutes and gigabytes)"),
		c.jobCommand("docs", "Docs", "Build the API documentation archive of every library (no tests)"),
		c.jobCommand("assemble", "Assemble", "Build the bundled archive: every runtime dependency in one (--fat), or shrunk (--minified)"),
		c.jobCommand("image", "Image", "Build the members' container images: pushed, loaded, or written as an archive (--tarball)"),
		c.releaseCommand(),
		c.verifyCommand(),
		c.jobCommand("guard", "Guard", "Run the house-rule guards and the lint checks; explain or freeze a rule"),
		c.jobCommand("audit", "Audit", "Check the locked dependencies against known vulnerabilities"),
		c.jobCommand("deny", "Deny", "Check the locked dependencies against the source and licence policy"),
		func() *args.Command {
			cmd := c.jobCommand("selftest", "Selftest", "Run the daemon's built-in self test")
			cmd.Hidden = true
			return cmd
		}(),
		c.roleCommand(cacheprog.Command, "Be the go command's GOCACHEPROG program over jk's cache", true),
		c.roleCommand(testwatch.Command, "Run go test, stopping a package that runs far past what it took before", true),
	}
	cmds = append(cmds, c.journalCommands()...)
	cmds = append(cmds, c.webCommands()...)
	cmds = append(cmds, c.codeCommand())
	cmds = append(cmds, c.depsCommands()...)
	cmds = append(cmds, c.agentCommands()...)
	cmds = append(cmds, c.opsCommands()...)
	cmds = append(cmds, c.toolchainCommand())
	cmds = append(cmds, c.watchCommand(), c.devCommand())
	cmds = append(cmds, c.selfCommand())
	cmds = append(cmds, c.packCommand())
	cmds = append(cmds, c.shellCommands()...)
	cmds = append(cmds, c.statsCommand())
	cmds = append(cmds, c.tasksCommand())
	cmds = append(cmds, c.wrapperCommand())
	cmds = append(cmds, c.projectCommands()...)
	cmds = append(cmds, c.exportCommand())
	cmds = append(cmds, c.repoCommands()...)
	cmds = append(cmds, c.authCommands()...)
	cmds = append(cmds, c.trustCommands()...)
	cmds = append(cmds, c.ideCommands()...)
	cmds = append(cmds, c.toolCommands()...)
	c.overGroups(cmds)
	return cmds
}

// ---- status ----

func (c *client) cmdStatus(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	conn, hello, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeProbe})
	others, container := c.others(), c.containerName()
	if err != nil {
		unit := c.unitStatus(ctx)
		starting := errors.Is(err, ErrNotRunning) && unit.starts()
		if d.Machine {
			fields := []output.Field{output.F("running", false)}
			if starting {
				fields = append(fields, output.F("starting", true))
			}
			if c.elevated {
				fields = append(fields, output.F("elevated", true))
			}
			if container != "" {
				fields = append(fields, output.F("container", container))
			}
			if unit != nil {
				fields = append(fields, output.F("service", unit))
			}
			if len(others) > 0 {
				fields = append(fields, output.F("otherDaemons", others))
			}
			_ = output.NewPrinter(c.stdout).Emit("daemon-status", fields...)
			return tui.ExitFailure
		}
		t := con.OutTheme()
		msg := "Daemon is not running"
		switch {
		case starting:
			msg = "Daemon is starting: its service runs, and it does not answer yet"
		case !errors.Is(err, ErrNotRunning):
			msg = notAnswering(err)
		}
		lines := []string{tui.Chip(t, tui.IconStop, tui.Work, "Daemon", msg)}
		if unit != nil {
			lines = append(lines, tui.DetailRow(t, "Service", unit.text()))
		}
		con.Out(lines...)
		otherHints(con, others)
		return tui.ExitFailure
	}
	defer conn.Close()
	var s protocol.StatusResult
	if err := conn.Call(ctx, "daemon/status", protocol.StatusParams{}, &s); err != nil {
		con.Fail("Daemon", errText(err))
		return tui.ExitSoftware
	}
	unit := c.unitStatus(ctx)
	if d.Machine {
		row := statusRow{Running: true, Elevated: c.elevated, Container: container, Service: unit, Others: others, StatusResult: s}
		_ = output.NewPrinter(c.stdout).EmitObject("daemon-status", row)
		return tui.ExitOK
	}
	c.printStatus(con, hello, &s, unit)
	otherHints(con, others)
	return tui.ExitOK
}

// statusRow is the daemon-status line: running, then the daemon's own fields. Starting says of one
// that does not run that its service is on the way to it, Elevated is the
// daemon of an elevated jk on Windows, Container the container this jk's daemon serves when the
// home is shared with others, and Others the home's daemons that serve them, those that run.
type statusRow struct {
	Running   bool              `json:"running"`
	Starting  bool              `json:"starting,omitempty"`
	Elevated  bool              `json:"elevated,omitempty"`
	Container string            `json:"container,omitempty"`
	Service   *serviceStatus    `json:"service,omitempty"`
	Others    []transport.Other `json:"otherDaemons,omitempty"`
	protocol.StatusResult
}

// others are the live daemons of the home that serve others than this jk (the other elevation on
// Windows; the host and other containers on Linux), which its status, start and stop do not touch.
func (c *client) others() []transport.Other {
	home := c.jkHome()
	if c.otherDaemons != nil {
		return c.otherDaemons(home)
	}
	return transport.OtherDaemons(home)
}

// containerName is the container whose own daemon this jk uses, "" when it uses the host's or the
// home is shared with nobody.
func (c *client) containerName() string {
	home := c.jkHome()
	if c.container != nil {
		return c.container(home)
	}
	return transport.Paths(home).Container
}

// maxOtherHints is how many of the home's other daemons a person is told of one by one.
const maxOtherHints = 3

// otherHints names the home's other daemons.
func otherHints(con *tui.Console, others []transport.Other) {
	for i, o := range others {
		if i == maxOtherHints {
			con.Hint(moreOthersHint(len(others) - i))
			return
		}
		con.Hint(o.String())
	}
}

func moreOthersHint(n int) string {
	if n == 1 {
		return "1 more container has a jkd of its own on this home"
	}
	return fmt.Sprintf("%d more containers have a jkd of their own on this home", n)
}

func (c *client) printStatus(con *tui.Console, hello *protocol.HelloResult, s *protocol.StatusResult, unit *serviceStatus) {
	t := con.OutTheme()
	now := c.clock()()
	pid := t.Bright(strconv.Itoa(s.PID))
	head := "Daemon is running (pid " + pid + ")"
	icon := tui.IconPlay
	variant := tui.OK
	if s.Draining {
		icon, variant = tui.IconStop, tui.Work
		head = "Daemon is stopping (pid " + pid + ")"
		if s.DrainDeadline > 0 {
			head += ", by " + time.UnixMilli(s.DrainDeadline).Format("15:04:05")
		}
	}
	lines := []string{tui.Chip(t, icon, variant, "Daemon", head)}
	row := func(label, value string) { lines = append(lines, tui.DetailRow(t, label, value)) }
	row("Version", describe(s.Version, s.Identity.Commit))
	client := describe(version, buildstamp.Commit())
	if s.Identity.Commit != "" && buildstamp.Commit() != "" && s.Identity.Commit != buildstamp.Commit() {
		client += " (not the daemon's build)"
	}
	row("Client", client)
	if s.Identity.Label != "" {
		row("Daemon", s.Identity.Label+" (id "+s.Identity.ID+")")
	}
	if c.elevated {
		row("Elevated", "yes: it serves elevated jk only")
	}
	if name := c.containerName(); name != "" {
		row("Container", name+": it serves jk in this container only")
	}
	row("Uptime", tui.Uptime(now.UnixMilli()-s.StartedAt))
	if unit != nil {
		row("Service", unit.text())
	}
	live, queued := 0, 0
	for _, j := range s.Jobs {
		if j.State == protocol.JobQueuedState {
			queued++
		} else {
			live++
		}
	}
	row("Live Jobs", strconv.Itoa(live))
	for _, j := range s.Jobs {
		if j.State != protocol.JobQueuedState {
			lines = append(lines, jobLine(t, j, now))
		}
	}
	if queued > 0 {
		row("Queued", strconv.Itoa(queued)+" (waiting for daemon memory)")
		for _, j := range s.Jobs {
			if j.State == protocol.JobQueuedState {
				lines = append(lines, jobLine(t, j, now))
			}
		}
	}
	for _, b := range s.Background {
		row("Background", backgroundLine(b, now))
	}
	if g := s.Graphs; g != nil && (len(g.Loaded) > 0 || g.BudgetBytes > 0) {
		row("Graphs", graphsLine(g))
		for _, x := range g.Loaded {
			lines = append(lines, graphMemLine(t, x, now))
		}
	}
	if s.Log != nil {
		logv := tui.Size(s.Log.Bytes)
		if s.Log.Path != "" {
			logv = s.Log.Path + " (" + logv + ")"
		}
		row("Log", logv)
	}
	mem := memSize(s.Memory.RSSBytes) + " resident"
	if s.Memory.BudgetBytes > 0 {
		mem += ", " + memSize(s.Memory.LeasedBytes) + " of " + memSize(s.Memory.BudgetBytes) + " budget leased"
		if s.Memory.OverBudget != "" {
			mem += " (" + s.Memory.OverBudget + ")"
		}
	}
	row("Memory", mem)
	if s.Host.Cores > 0 {
		row("Host", fmt.Sprintf("%d cores, %s of %s free", s.Host.Cores, tui.GiB(s.Host.AvailableMemoryBytes), tui.GiB(s.Host.TotalMemoryBytes)))
	}
	if s.Workers != nil {
		row("Workers", fmt.Sprintf("%d busy, %d idle", s.Workers.Busy, s.Workers.Idle))
	}
	for _, p := range s.Packs {
		v := p.State
		if p.Process != "" {
			v = p.Process + " " + v
		}
		if p.PID > 0 {
			v += " (pid " + strconv.Itoa(p.PID)
			if p.RSSBytes > 0 {
				v += ", " + memSize(p.RSSBytes)
			}
			v += ")"
		}
		if p.Workspace != "" {
			v += " " + p.Workspace
		}
		row("Pack "+p.Pack, v)
	}
	for _, n := range s.Network {
		row("Registry "+n.Host, registryLine(n, time.Now()))
	}
	row("Web UI", endpoint(s.HTTP))
	if s.MCP != nil {
		row("MCP", endpoint(s.MCP))
	}
	con.Out(lines...)
}

// backgroundLine is one piece of the daemon's background work: "graph pass of /w (member .),
// running 3.2s, unasked: yields to builds".
func backgroundLine(b protocol.BackgroundWork, now time.Time) string {
	what := "graph pass of " + b.Dir
	if b.Kind == "graph-refresh" {
		what = "graph refresh of " + b.Dir
	} else if b.Member != "" && b.Member != "." {
		what += " (member " + b.Member + ")"
	}
	state := b.State
	if b.State == "waiting" {
		state = "waiting for graph memory"
	}
	if b.State == "running" && b.Since > 0 {
		state += " " + time.Duration(max(0, now.UnixMilli()-b.Since)*int64(time.Millisecond)).Round(100*time.Millisecond).String()
	}
	if b.Unasked {
		state += ", unasked: yields to builds"
	}
	return what + ", " + state
}

// graphsLine is the graphs' memory: "2 loaded, 180 MiB of 1.0 GiB budget, unloaded after 2m0s
// unused".
func graphsLine(g *protocol.GraphsMemory) string {
	s := fmt.Sprintf("%d loaded, %s", len(g.Loaded), memSize(g.HeldBytes))
	if g.BudgetBytes > 0 {
		s += " of " + memSize(g.BudgetBytes) + " budget"
	} else {
		s += ", no budget"
	}
	switch {
	case g.MaxLoaded > 0:
		s += fmt.Sprintf(", at most %d", g.MaxLoaded)
	case g.MaxLoaded < 0:
		s += ", none kept between requests"
	}
	if g.TTLMs > 0 {
		s += ", unloaded after " + (time.Duration(g.TTLMs) * time.Millisecond).String() + " unused"
	}
	return s
}

// graphMemLine is one loaded graph: "   /w 120 MiB (30 MiB mapped), used 12s ago, loaded 3 times".
func graphMemLine(t tui.Theme, g protocol.GraphMemory, now time.Time) string {
	s := "   " + g.Dir + " " + memSize(g.HeapBytes+g.MappedBytes)
	if g.MappedBytes > 0 {
		s += " (" + memSize(g.MappedBytes) + " mapped)"
	}
	var more []string
	if g.UsedAt > 0 {
		more = append(more, "used "+tui.OmitZero(now.UnixMilli()-g.UsedAt)+" ago")
	}
	if g.Loads > 1 {
		more = append(more, fmt.Sprintf("loaded %d times", g.Loads))
	}
	if g.Working {
		more = append(more, "exact pass running")
	}
	if g.Waiting {
		more = append(more, "waiting for graph memory")
	}
	if len(more) > 0 {
		s += t.Dim(", " + strings.Join(more, ", "))
	}
	return s
}

func endpoint(e *protocol.Endpoint) string {
	switch {
	case e == nil:
		return "not served"
	case e.URL != "" && e.Error != "":
		return e.URL + "  (" + e.Error + ")"
	case e.URL != "":
		return e.URL
	}
	return e.Error
}

// memSize is a memory figure: whole mebibytes below a gibibyte, one decimal above.
func memSize(b int64) string {
	if b < 1<<30 {
		return strconv.FormatInt(max(0, b)>>20, 10) + " MiB"
	}
	return tui.GiB(b)
}

func jobLine(t tui.Theme, j protocol.JobSummary, now time.Time) string {
	s := "   " + t.Dim("#"+strconv.FormatInt(j.Job, 10)) + " " + t.Bright(j.Verb) + " " + j.Dir + " " +
		t.Dim(string(j.State)+" "+tui.OmitZero(now.UnixMilli()-j.Since))
	if j.Ahead > 0 {
		s += t.Dim(fmt.Sprintf(", %d ahead", j.Ahead))
	}
	return s
}

func errText(err error) string {
	var re *rpc.Error
	if errors.As(err, &re) {
		return re.Message
	}
	return err.Error()
}

// ---- start, stop, restart ----

func (c *client) cmdStart(ctx context.Context, inv *args.Invocation) int {
	con := c.console(c.decide(inv, false))
	defer con.Close()
	already := false
	if d, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect}); err == nil {
		already = true
		d.Close()
	}
	d, hello, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		con.Fail("Daemon", err.Error())
		return tui.ExitSoftware
	}
	defer d.Close()
	t := con.OutTheme()
	pid := t.Bright(strconv.Itoa(hello.PID))
	msg := "JumpKick daemon started (pid " + pid + ")"
	if already {
		msg = "Daemon already running (pid " + pid + ")"
	}
	if _, u, ok := c.installedUnit(); ok {
		msg += ", service " + u.Name
	}
	con.Out(tui.Chip(t, tui.IconCheck, tui.OK, "Daemon", msg))
	otherHints(con, c.others())
	return tui.ExitOK
}

// stopOutcome is how a stop ended.
type stopOutcome struct {
	msg string
	ok  bool
	// shown means the drain view already printed the settle line.
	shown bool
	// stopped means the daemon is gone (not merely draining).
	stopped bool
	// abandoned means Ctrl-C left the daemon draining.
	abandoned bool
	// notRunning means no daemon answered.
	notRunning bool
	// owner is the draining daemon's process, when ok but neither stopped nor notRunning.
	owner proc.Owner
}

// notAnswering is what a dial that found a daemon but got no service says.
func notAnswering(err error) string { return "Daemon is not answering: " + err.Error() }

// stop asks the daemon to stop: drain (finish running jobs) or now. With watch set and jobs still
// running it shows the live drain view until the daemon exits or Ctrl-X stops it now.
func (c *client) stop(ctx context.Context, now bool, con *tui.Console, watch bool) stopOutcome {
	mode := "drain"
	if now {
		mode = "now"
	}
	return c.stopAs(ctx, protocol.ShutdownParams{Mode: mode}, con, watch)
}

// stopAs is stop with the request it makes.
func (c *client) stopAs(ctx context.Context, p protocol.ShutdownParams, con *tui.Console, watch bool) stopOutcome {
	d, hello, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeProbe})
	if err != nil {
		if errors.Is(err, ErrNotRunning) {
			return stopOutcome{msg: "not running", ok: true, notRunning: true}
		}
		return stopOutcome{msg: notAnswering(err)}
	}
	defer d.Close()
	// Read while it runs: a pid the OS hands on once it exits is not taken for it.
	owner := proc.OwnerOf(hello.PID)
	var res protocol.ShutdownResult
	if err := d.Call(ctx, "daemon/shutdown", p, &res); err != nil {
		return stopOutcome{msg: errText(err)}
	}
	if res.Jobs > 0 && p.Mode != "now" {
		if watch {
			return c.drainOnTTY(ctx, d, hello, owner, res.Jobs, con)
		}
		var deadline time.Time
		var s protocol.StatusResult
		if d.Call(ctx, "daemon/status", protocol.StatusParams{}, &s) == nil && s.DrainDeadline > 0 {
			deadline = time.UnixMilli(s.DrainDeadline)
		}
		return stopOutcome{msg: tui.DrainingMessage(res.Jobs, deadline), ok: true, owner: owner}
	}
	if err := c.awaitExit(ctx, owner, daemonExitWait); err != nil {
		return stopOutcome{msg: err.Error()}
	}
	return stopOutcome{msg: stoppedText(c.clock()().UnixMilli() - hello.StartedAt), ok: true, stopped: true}
}

// daemonExitWait bounds how long a stop waits for jkd's process to exit after it answered: on its
// way out it closes what it keeps in the home (the plan bindings, the digests, the graph), and a
// stop that returned before then let the next command delete or move a directory jkd still
// writes in (Windows refuses to rename one a process holds a file under).
var daemonExitWait = 15 * time.Second

// aliveCheck is how a daemon's process is seen alive.
func (c *client) aliveCheck() func(proc.Owner) bool {
	if c.daemonAlive != nil {
		return c.daemonAlive
	}
	return proc.Owner.Alive
}

// awaitExit waits for the daemon o names to exit, for at most within (0: until ctx ends).
func (c *client) awaitExit(ctx context.Context, o proc.Owner, within time.Duration) error {
	alive := c.aliveCheck()
	deadline := time.Now().Add(within)
	for alive(o) {
		if within > 0 && !time.Now().Before(deadline) {
			return fmt.Errorf("jkd (pid %d) answered the stop but was still running %s later", o.PID, within)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(exitPoll):
		}
	}
	return nil
}

// exitPoll is how often awaitExit looks.
const exitPoll = 20 * time.Millisecond

func stoppedText(ranMs int64) string { return "Daemon stopped. Ran for " + tui.Uptime(ranMs) + "." }

// drainAnswerWait is how long one look at a draining daemon waits for its answer.
var drainAnswerWait = 2 * time.Second

// drainPoll is how often the drain view asks the daemon how many jobs remain.
const drainPoll = 200 * time.Millisecond

// drainOnTTY watches a draining daemon on its probe connection (which it keeps serving until it
// exits): the job count from daemon/status, the exit when the connection goes. Ctrl-X stops it
// now; Ctrl-C leaves it draining.
func (c *client) drainOnTTY(ctx context.Context, d Daemon, hello *protocol.HelloResult, owner proc.Owner, jobs int, con *tui.Console) stopOutcome {
	view := tui.NewDrainView(con, jobs, c.clock(), c.termSize())
	var force, abandoned atomic.Bool
	stopKeys := make(chan struct{})
	defer close(stopKeys)
	if c.keys != nil {
		if s := c.keys(); s != nil && s.Live() {
			guard := s.Enter(term.ModePlanKeys)
			go func() {
				defer guard.Close()
				s.Drain(40 * time.Millisecond)
				for {
					select {
					case <-stopKeys:
						return
					default:
					}
					k, ok := s.ReadKey(100 * time.Millisecond)
					if !ok {
						if !s.Live() {
							return
						}
						continue
					}
					if k == term.CtrlX {
						force.Store(true)
						return
					}
				}
			}()
		}
	}
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	restore := c.handleSignals(func(os.Signal) {
		abandoned.Store(true)
		cancel()
	})
	defer restore()
	forced := false
	tick := time.NewTicker(drainPoll / 2)
	defer tick.Stop()
	alive := c.aliveCheck()
	for n := 0; ; n++ {
		select {
		case <-watchCtx.Done():
		case <-tick.C:
		}
		if abandoned.Load() || ctx.Err() != nil {
			view.Abandon()
			return stopOutcome{ok: true, shown: true, abandoned: true}
		}
		view.Tick()
		if force.Load() && !forced {
			forced = true
			fctx, fcancel := context.WithTimeout(ctx, 5*time.Second)
			_ = d.Call(fctx, "daemon/shutdown", protocol.ShutdownParams{Mode: "now"}, &protocol.ShutdownResult{})
			fcancel()
		}
		if n%2 != 0 {
			continue
		}
		sctx, scancel := context.WithTimeout(ctx, drainAnswerWait)
		var s protocol.StatusResult
		err := d.Call(sctx, "daemon/status", protocol.StatusParams{}, &s)
		scancel()
		if errors.Is(err, rpc.ErrClosed) || err != nil && !alive(owner) {
			break // the connection went with the daemon
		}
		if err != nil {
			continue // slow to answer, and still finishing its jobs
		}
		live := 0
		for _, j := range s.Jobs {
			if j.State != protocol.JobQueuedState {
				live++
			}
		}
		view.SetJobs(live)
	}
	if err := c.awaitExit(ctx, owner, daemonExitWait); err != nil {
		view.Abandon()
		return stopOutcome{msg: err.Error()}
	}
	t := con.OutTheme()
	view.Settle(tui.Chip(t, tui.IconStop, tui.Work, "Daemon", stoppedText(c.clock()().UnixMilli()-hello.StartedAt)))
	return stopOutcome{ok: true, shown: true, stopped: true}
}

func (c *client) cmdStop(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, false)
	con := c.console(d)
	defer con.Close()
	watch := d.Out.Live && !d.NoProgress && !c.boolSetting(inv, "quiet")
	r := c.stop(ctx, inv.IsSet("now"), con, watch)
	c.stopUnit(ctx, con, r)
	switch {
	case !r.ok:
		con.Fail("Daemon", r.msg)
		return tui.ExitFailure
	case r.abandoned:
		return tui.ExitInterrupted
	case r.shown:
	case r.stopped:
		con.Out(tui.Chip(con.OutTheme(), tui.IconStop, tui.Work, "Daemon", r.msg))
	default:
		con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Daemon", r.msg))
	}
	otherHints(con, c.others())
	return tui.ExitOK
}

func (c *client) cmdRestart(ctx context.Context, inv *args.Invocation) int {
	con := c.console(c.decide(inv, false))
	defer con.Close()
	if r := c.stop(ctx, false, con, false); !r.ok {
		con.Fail("Daemon", r.msg)
		return tui.ExitFailure
	}
	// An installed unit restarts through its manager: the old daemon (draining now, the
	// election released) gets the stop signal and its grace, and the manager starts the new one.
	if _, err := c.restartUnit(ctx); err != nil {
		con.Fail("Daemon", err.Error())
		return tui.ExitSoftware
	}
	d, hello, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		con.Fail("Daemon", err.Error())
		return tui.ExitSoftware
	}
	defer d.Close()
	t := con.OutTheme()
	con.Out(tui.Chip(t, tui.IconCheck, tui.OK, "Daemon", "Daemon restarted (pid "+t.Bright(strconv.Itoa(hello.PID))+")"))
	return tui.ExitOK
}

// ---- ping ----

func (c *client) cmdPing(ctx context.Context, inv *args.Invocation) int {
	con := c.console(c.decide(inv, false))
	defer con.Close()
	d, hello, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		con.Fail("Ping", err.Error())
		return tui.ExitSoftware
	}
	defer d.Close()
	now := c.clock()
	start := now()
	if err := d.Call(ctx, "ping", protocol.PingParams{}, &protocol.PingResult{}); err != nil {
		con.Fail("Ping", errText(err))
		return tui.ExitSoftware
	}
	rtt := now().Sub(start)
	t := con.OutTheme()
	msg := "Daemon answered (pid " + t.Bright(strconv.Itoa(hello.PID)) + ") in " + t.Bright(roundTrip(rtt))
	con.Out(tui.Chip(t, tui.IconCheck, tui.OK, "Ping", msg))
	return tui.ExitOK
}

// roundTrip is a short duration with a precision that fits it: 0.08ms, 1.23ms, 31ms.
func roundTrip(d time.Duration) string {
	if d < 10*time.Millisecond {
		return strconv.FormatFloat(float64(d.Microseconds())/1000, 'f', 2, 64) + "ms"
	}
	return strconv.FormatInt(d.Milliseconds(), 10) + "ms"
}

// registryLine is one registry host's traffic since jkd started, and its cooldown while one is in
// force: "212 requests", "3 requests, 1 HTTP 429, 4 not sent; cooling down until 09:41:35".
func registryLine(n protocol.HostTraffic, now time.Time) string {
	v := strconv.FormatInt(n.Requests, 10) + " requests"
	if n.Requests == 1 {
		v = "1 request"
	}
	if n.RateLimited > 0 {
		v += ", " + strconv.FormatInt(n.RateLimited, 10) + " HTTP 429"
	}
	if n.Refused > 0 {
		v += ", " + strconv.FormatInt(n.Refused, 10) + " not sent"
	}
	if n.WaitedMs > 0 {
		v += ", " + (time.Duration(n.WaitedMs) * time.Millisecond).Round(100*time.Millisecond).String() + " waited"
	}
	if until := time.UnixMilli(n.CoolingUntil); n.CoolingUntil > 0 && until.After(now) {
		v += "; cooling down until " + until.Format(time.TimeOnly)
	}
	return v
}
