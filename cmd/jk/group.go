package main

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// A verb at a group root (a jk.toml whose [workspaces] lists self-contained workspaces) runs in
// every member the selection names, each exactly as `jk -C <member> <verb>` runs it: one job per
// member on jkd's one scheduler, one after another in the order the root lists them, then one
// line totals them. -m names members (paths or names) in place of a workspace's members; a -p
// naming one of the root's profiles picks the members and any other -p reaches every member as
// written. A member that fails does not stop the others; the run fails with the first failure's
// code. The verbs that belong to one workspace are refused there.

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
					return c.runGroup(ctx, inv, verb, root, run)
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

// groupOutcome is what one member's run came to.
type groupOutcome struct {
	member protocol.GroupMember
	code   int
}

// runGroup runs verb over the members of the group root at root: run is the verb's own Run,
// called once per member with the member's directory and without the group's selection.
func (c *client) runGroup(ctx context.Context, inv *args.Invocation, verb, root string, run func(context.Context, *args.Invocation) int) int {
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
	var outcomes []groupOutcome
	for _, m := range g.Run {
		if ctx.Err() != nil {
			break
		}
		if printer != nil {
			_ = printer.Emit("group-member", output.F("verb", verb), output.F("member", m.Path), output.F("dir", m.Dir))
		} else {
			con.Out(tui.Chip(t, tui.IconPlay, tui.Work, title, m.Path))
		}
		code := run(ctx, base.WithValue("dir", m.Dir))
		outcomes = append(outcomes, groupOutcome{member: m, code: code})
		if code == tui.ExitInterrupted {
			break
		}
	}
	took := time.Since(start)
	exit := tui.ExitOK
	var ok, failed, notRun []string
	for _, o := range outcomes {
		if o.code == tui.ExitOK {
			ok = append(ok, o.member.Path)
			continue
		}
		failed = append(failed, o.member.Path)
		if exit == tui.ExitOK {
			exit = o.code
		}
	}
	for _, m := range g.Run[len(outcomes):] {
		notRun = append(notRun, m.Path)
	}
	if len(notRun) > 0 && exit == tui.ExitOK {
		exit = tui.ExitInterrupted
	}
	total := groupTotal(filepath.Base(g.Root), len(g.Run), failed, notRun, took)
	if printer != nil {
		skipped := map[string]string{}
		for _, m := range g.Skipped {
			skipped[m.Path] = m.ExcludedBecause
		}
		_ = printer.Emit("group-finish", output.F("verb", verb), output.F("success", exit == tui.ExitOK), output.F("exitCode", exit),
			output.F("ok", ok), output.F("failed", failed), output.F("notRun", notRun), output.F("skipped", skipped),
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

// groupTotal is the total's text: `examples · 12 workspaces · 1m4s`, or what failed and what did
// not run.
func groupTotal(group string, n int, failed, notRun []string, took time.Duration) string {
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
	b.WriteString(" · " + tui.Human(took))
	return b.String()
}
