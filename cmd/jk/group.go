package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// A verb at a group root (a jk.toml whose [workspaces] lists self-contained workspaces) runs in
// every member the selection names, each exactly as `jk -C <member> <verb>` runs it: one job per
// member, all at once on jkd's one scheduler (a member the root's [workspaces.after] names waits
// for those it runs after), printed in the order the root lists them, then one line totals them. -m names members (paths or names) in place of a workspace's members; a -p
// naming one of the root's profiles picks the members and any other -p reaches every member as
// written. A member that fails does not stop the others, only the members that run after it; the
// run fails with the first failure's code. The verbs that belong to one workspace are refused there.

// groupVerbs are the verbs that run over a group root's members.
var groupVerbs = []string{"build", "test", "format", "install", "native", "docs", "assemble", "image",
	"guard", "audit", "deny", "verify", "lock", "update", "clean", "explain"}

// groupRefused are the verbs a group root refuses, each with why.
var groupRefused = map[string]string{
	"run":     "runs one program: jk -C <member> run",
	"dev":     "runs one program: jk -C <member> dev",
	"watch":   "watches one workspace: jk -C <member> watch",
	"publish": "publishes one workspace's artifacts: jk -C <member> publish",
	"release": "releases one workspace, at its own version: jk -C <member> release",
}

// groupSelectOption is the option whose values name the members a verb at a group root runs.
func groupSelectOption(verb string) string {
	if verb == "explain" {
		return "member"
	}
	return "members"
}

// overGroups wraps the group verbs' and the refused verbs' Run among cmds (and their
// subcommands) so a run at a group root runs over its members or is refused.
func (c *client) overGroups(cmds []*args.Command) {
	for _, cmd := range cmds {
		if reason, ok := groupRefused[cmd.Name]; ok {
			c.refuseAtGroup(cmd, cmd.Name, reason)
			continue
		}
		if slices.Contains(groupVerbs, cmd.Name) && cmd.Run != nil {
			run, verb := cmd.Run, cmd.Name
			cmd.Run = func(ctx context.Context, inv *args.Invocation) int {
				if root, ok := c.groupRoot(inv); ok {
					return c.runGroup(ctx, inv, verb, root)
				}
				return run(ctx, inv)
			}
		}
	}
}

// refuseAtGroup makes cmd, and every subcommand of it, refuse to run at a group root.
func (c *client) refuseAtGroup(cmd *args.Command, verb, reason string) {
	if run := cmd.Run; run != nil {
		cmd.Run = func(ctx context.Context, inv *args.Invocation) int {
			if root, ok := c.groupRoot(inv); ok {
				con := c.console(c.decide(inv, true))
				defer con.Close()
				c.fail(con, strings.ToUpper(verb[:1])+verb[1:], fmt.Sprintf("%s groups workspaces; jk %s %s", root, verb, reason))
				return tui.ExitConfig
			}
			return run(ctx, inv)
		}
	}
	for _, sub := range cmd.Subcommands {
		c.refuseAtGroup(sub, verb, reason)
	}
}

// groupRoot is the directory the invocation runs in when it is a group root.
func (c *client) groupRoot(inv *args.Invocation) (string, bool) {
	dir, err := c.jobDir(inv)
	if err != nil || !workspace.DeclaresGroup(dir) {
		return "", false
	}
	return dir, true
}

// memberRun is one member's run at a group root: what it printed, in the order it printed it on
// either stream, and its exit code once done is closed.
type memberRun struct {
	member protocol.GroupMember
	mu     sync.Mutex
	chunks []memberChunk
	sig    chan os.Signal
	done   chan struct{}
	code   int
	// notRun says why the member did not run: a member it runs after failed or did not run.
	notRun string
}

// waitAfter waits for the runs r runs after; it returns why r is not to run, "" when every one of
// them succeeded, or ctx's error's text when ctx ends first.
func (r *memberRun) waitAfter(ctx context.Context, byPath map[string]*memberRun) string {
	for _, p := range r.member.After {
		a := byPath[p]
		if a == nil {
			continue
		}
		select {
		case <-a.done:
		case <-ctx.Done():
			return "interrupted"
		}
		switch {
		case a.notRun != "":
			return "it runs after " + p + ", which did not run"
		case a.code != tui.ExitOK:
			return "it runs after " + p + ", which failed"
		}
	}
	return ""
}

// memberChunk is one write of a member's run: to stderr when err.
type memberChunk struct {
	err bool
	b   []byte
}

// memberStream is one of a member's streams, kept in the member's write order.
type memberStream struct {
	r   *memberRun
	err bool
}

func (w memberStream) Write(b []byte) (int, error) {
	w.r.mu.Lock()
	w.r.chunks = append(w.r.chunks, memberChunk{err: w.err, b: slices.Clone(b)})
	w.r.mu.Unlock()
	return len(b), nil
}

// replay writes what the member printed to out and errOut, in the order it printed it.
func (r *memberRun) replay(out, errOut io.Writer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ch := range r.chunks {
		if ch.err {
			_, _ = errOut.Write(ch.b)
		} else {
			_, _ = out.Write(ch.b)
		}
	}
	r.chunks = nil
}

// forMember is a client that runs one member of a group root beside the others: it writes to r's
// streams and hears interrupts on r's channel. Its output is decided as the group's (the same
// terminals, colours and widths) but never live: no region, title, status or notification, since
// it is printed when the members before it are.
func (c *client) forMember(r *memberRun, cancel context.CancelFunc) *client {
	env := c.env
	return &client{
		stdout: memberStream{r: r}, stderr: memberStream{r: r, err: true},
		lockUpdate: c.lockUpdate, skipTests: c.skipTests,
		env: func(k string) (string, bool) {
			if k == "JK_NONINTERACTIVE" {
				return "1", true
			}
			return env(k)
		},
		environ: c.environ, terminal: c.terminal, dial: c.dial, getwd: c.getwd,
		interrupts: r.sig, windows: c.windows, now: c.now, size: c.size,
		exit:       func(int) { cancel() },
		detectNerd: c.nerd, homeDir: c.homeDir, services: c.services, journal: c.journal,
		runHook: c.runHook, runUpdated: c.runUpdated, startProgram: c.startProgram,
	}
}

// memberVerb is verb's own Run in mc's command tree.
func (mc *client) memberVerb(verb string) func(context.Context, *args.Invocation) int {
	for _, cmd := range mc.commands() {
		if cmd.Name == verb {
			return cmd.Run
		}
	}
	return nil
}

// runGroup runs verb over the members of the group root at root, every member's job submitted at
// once but for those that run after others ([workspaces.after]), submitted when those succeed: jkd
// runs them together on its one scheduler, under its slots and its memory leases, so nothing here
// bounds how many run. What each member prints is held and printed, whole, in the order the root
// lists the members, as soon as it and every member before it are done; a live terminal shows one
// line of how many are done meanwhile. A member that fails does not stop the others, only those
// that run after it; an interrupt reaches every member's job.
func (c *client) runGroup(ctx context.Context, inv *args.Invocation, verb, root string) int {
	title := strings.ToUpper(verb[:1]) + verb[1:]
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	sel := groupSelectOption(verb)
	profile, _ := inv.Value("profile")
	var names []string
	for _, n := range inv.Values(sel) {
		if n = strings.TrimSpace(n); n != "" {
			names = append(names, n)
		}
	}
	conn, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		return c.failWith(con, title, tui.ExitFailure, errText(err))
	}
	var g protocol.GroupResult
	err = conn.Call(ctx, "workspace/group", protocol.GroupParams{Dir: root, Profile: profile, Members: names}, &g)
	conn.Close()
	if err != nil {
		return c.failWith(con, title, tui.ExitConfig, errText(err))
	}
	var printer *output.Printer
	if d.Machine {
		printer = output.NewPrinter(c.stdout)
	}
	t := con.OutTheme()
	for _, m := range g.Skipped {
		why := m.Path + ": " + m.ExcludedBecause
		if m.IncludedBy != "" {
			why += fmt.Sprintf(" (jk %s -p %s includes it)", verb, m.IncludedBy)
		}
		if printer != nil {
			_ = printer.Emit("group-skip", output.F("member", m.Path), output.F("reason", m.ExcludedBecause), output.F("includedBy", m.IncludedBy))
			continue
		}
		con.Out(tui.Chip(t, tui.IconStop, tui.Cancelled, "Skip", why))
	}
	base := inv.Without(sel)
	if g.RootProfile {
		base = base.Without("profile")
	}
	start := time.Now()
	runs := make([]*memberRun, len(g.Run))
	var running sync.Map // *memberRun -> struct{}: members whose run has not ended
	restore := c.handleSignals(func(s os.Signal) {
		running.Range(func(k, _ any) bool {
			select {
			case k.(*memberRun).sig <- s:
			default:
			}
			return true
		})
	})
	defer restore()
	byPath := map[string]*memberRun{}
	for i, m := range g.Run {
		runs[i] = &memberRun{member: m, sig: make(chan os.Signal, 2), done: make(chan struct{})}
		byPath[m.Path] = runs[i]
	}
	for _, r := range runs {
		m := r.member
		running.Store(r, struct{}{})
		mctx, cancel := context.WithCancel(ctx)
		mc := c.forMember(r, cancel)
		go func() {
			defer close(r.done)
			defer cancel()
			defer running.Delete(r)
			if why := r.waitAfter(mctx, byPath); why == "interrupted" {
				r.code = tui.ExitInterrupted
				return
			} else if why != "" {
				r.notRun = why
				return
			}
			mc.startHub()
			run := mc.memberVerb(verb)
			if run == nil {
				r.code = tui.ExitFailure
				_, _ = fmt.Fprintf(mc.stderr, "jk: no verb %s\n", verb)
				return
			}
			r.code = run(mctx, base.WithValue("dir", m.Dir))
		}()
	}
	region := term.NewRegion(c.stdout, term.ParkInRow, d.Out.Live && !d.Machine).WithSize(c.termSize())
	stopLine := c.groupLine(region, t, title, runs, start)
	for _, r := range runs {
		<-r.done
		stopLine(func() {
			switch {
			case printer != nil && r.notRun != "":
				_ = printer.Emit("group-member", output.F("verb", verb), output.F("member", r.member.Path), output.F("dir", r.member.Dir), output.F("notRun", r.notRun))
			case printer != nil:
				_ = printer.Emit("group-member", output.F("verb", verb), output.F("member", r.member.Path), output.F("dir", r.member.Dir))
			case r.notRun != "":
				con.Out(tui.Chip(t, tui.IconStop, tui.Cancelled, "Skip", r.member.Path+": not run, "+r.notRun))
			default:
				con.Out(tui.Chip(t, tui.IconPlay, tui.Work, title, r.member.Path))
			}
			r.replay(c.stdout, c.stderr)
		})
	}
	stopLine(nil)
	took := time.Since(start)
	exit := tui.ExitOK
	var ok, failed, notRun, interrupted []string
	for _, r := range runs {
		if r.notRun != "" {
			notRun = append(notRun, r.member.Path)
			continue
		}
		switch r.code {
		case tui.ExitOK:
			ok = append(ok, r.member.Path)
			continue
		case tui.ExitInterrupted:
			interrupted = append(interrupted, r.member.Path)
		default:
			failed = append(failed, r.member.Path)
		}
		if exit == tui.ExitOK {
			exit = r.code
		}
	}
	if len(interrupted) > 0 {
		exit = tui.ExitInterrupted
	}
	total := groupTotal(filepath.Base(g.Root), len(g.Run), failed, notRun, interrupted, took)
	if printer != nil {
		skipped := map[string]string{}
		for _, m := range g.Skipped {
			skipped[m.Path] = m.ExcludedBecause
		}
		_ = printer.Emit("group-finish", output.F("verb", verb), output.F("success", exit == tui.ExitOK), output.F("exitCode", exit),
			output.F("ok", ok), output.F("failed", failed), output.F("notRun", notRun), output.F("interrupted", interrupted), output.F("skipped", skipped),
			output.F("durationMs", took.Milliseconds()))
		return exit
	}
	if exit == tui.ExitOK {
		con.Out(tui.Chip(t, tui.IconCheck, tui.OK, title, total))
	} else {
		con.Err(tui.Chip(con.ErrTheme(), tui.IconCross, tui.Fail, title, total))
	}
	return exit
}

// groupLine paints, on a live terminal, one line of how many of runs are done and which listed
// member the printing waits for, every 200 ms. The returned func lifts the line, calls print
// (when not nil) and paints it again; called with nil it lifts the line for good.
func (c *client) groupLine(region *term.Region, t tui.Theme, title string, runs []*memberRun, start time.Time) func(print func()) {
	if !region.Live() {
		return func(print func()) {
			if print != nil {
				print()
			}
		}
	}
	var mu sync.Mutex
	stopped := false
	paint := func() {
		n, head := 0, ""
		for _, r := range runs {
			select {
			case <-r.done:
				n++
				continue
			default:
			}
			if head == "" {
				head = r.member.Path
			}
		}
		line := fmt.Sprintf("%d of %d done", n, len(runs))
		if head != "" {
			line += " · " + head
		}
		_ = region.Paint([]string{tui.Chip(t, tui.IconPlay, tui.Work, title, line+" · "+tui.Human(time.Since(start)))}, 0)
	}
	done := make(chan struct{})
	go func() {
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				mu.Lock()
				if !stopped {
					paint()
				}
				mu.Unlock()
			}
		}
	}()
	return func(print func()) {
		mu.Lock()
		defer mu.Unlock()
		if stopped {
			return
		}
		_ = region.Lift(0)
		if print == nil {
			stopped = true
			close(done)
			return
		}
		print()
		paint()
	}
}

// groupTotal is the total's text: `examples · 12 workspaces · 1m4s`, or what failed, what did not
// run for it and what was interrupted.
func groupTotal(group string, n int, failed, notRun, interrupted []string, took time.Duration) string {
	var b strings.Builder
	noun := "workspaces"
	if n == 1 {
		noun = "workspace"
	}
	fmt.Fprintf(&b, "%s · %d %s", group, n, noun)
	if len(failed) > 0 {
		fmt.Fprintf(&b, ", %d failed: %s", len(failed), strings.Join(failed, ", "))
	}
	if len(notRun) > 0 {
		fmt.Fprintf(&b, "; not run: %s", strings.Join(notRun, ", "))
	}
	if len(interrupted) > 0 {
		fmt.Fprintf(&b, "; interrupted: %s", strings.Join(interrupted, ", "))
	}
	b.WriteString(" · " + tui.Human(took))
	return b.String()
}
