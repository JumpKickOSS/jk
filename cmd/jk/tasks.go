package main

import (
	"context"
	"fmt"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// jk tasks: the steps the workspace's members run, as the newest run planned them (kind, stage,
// label, how it went); jk tasks inspect <step> adds why that step ran or was a hit (build/explain).
// A plan the workspace never ran is not listed: build once.

func (c *client) tasksCommand() *args.Command {
	member := args.Value("<MEMBER>", "Only this member", "-m", "--member")
	list := &args.Command{Name: "list", Aliases: []string{"ls"}, Help: "The steps of each member, as the newest run planned them",
		OutputFormats: machineFormats, Options: []args.Opt{member}, Run: c.cmdTasksList}
	return &args.Command{
		Name: "tasks", Help: "The steps each member runs, and why one ran (list, inspect)",
		Subcommands: []*args.Command{
			list,
			{Name: "inspect", Help: "One step: its kind, stage, last status and why it ran", OutputFormats: machineFormats,
				Params:  []args.Param{{Name: "step", Help: "A step id or its label (compile, test, go:build)", Arity: args.One}},
				Options: []args.Opt{member}, Run: c.cmdTasksInspect},
		},
		Default: list,
	}
}

// newestRun is the newest finished run of the workspace holding dir.
func (c *client) newestRun(ctx context.Context, dir string) (protocol.RunRecord, error) {
	var rec protocol.RunRecord
	err := c.withJournal(ctx, func(j journalAPI) error {
		page, err := j.HistoryList(ctx, protocol.HistoryListParams{Dir: dir, Limit: 5})
		if err != nil {
			return err
		}
		for _, r := range page.Runs {
			if r.State != "running" {
				rec, err = j.HistoryGet(ctx, protocol.HistoryGetParams{Dir: r.Workspace, Build: r.BuildNumber})
				return err
			}
		}
		return fmt.Errorf("no run of this workspace yet: build first")
	})
	return rec, err
}

func (c *client) cmdTasksList(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	dir, err := c.jobDir(inv)
	if err != nil {
		return c.fail(con, "Tasks", err.Error())
	}
	rec, err := c.newestRun(ctx, dir)
	if err != nil {
		return c.fail(con, "Tasks", journalError("history/list", err))
	}
	only, _ := inv.Value("member")
	pr := output.NewPrinter(c.stdout)
	tb := tui.NewTable(fmt.Sprintf("Steps (run %d, %s)", rec.BuildNumber, rec.Verb), "Member", "Step", "Stage", "Label", "Last")
	for _, m := range rec.Members {
		if only != "" && m.Member != only {
			continue
		}
		for _, s := range m.Steps {
			if d.Machine {
				_ = pr.Emit("task", output.F("member", m.Member), output.F("step", s.Step), output.F("kind", s.Kind),
					output.F("stage", s.Stage), output.F("label", s.Label), output.F("status", s.Status))
				continue
			}
			tb.Row(m.Member, s.Step, s.Stage, s.Label, s.Status)
		}
	}
	if !d.Machine {
		con.Out(tb.Lines(con.OutTheme())...)
		con.Out(con.OutTheme().Dim("a verb runs the steps of its stages: build compile..package, test adds test; `jk tasks inspect <step>` says why one ran"))
	}
	return tui.ExitOK
}

func (c *client) cmdTasksInspect(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	dir, err := c.jobDir(inv)
	if err != nil {
		return c.fail(con, "Inspect", err.Error())
	}
	rec, err := c.newestRun(ctx, dir)
	if err != nil {
		return c.fail(con, "Inspect", journalError("history/list", err))
	}
	want := inv.Positionals()[0]
	only, _ := inv.Value("member")
	var hits []struct {
		member string
		s      protocol.StepRecord
	}
	for _, m := range rec.Members {
		if only != "" && m.Member != only {
			continue
		}
		for _, s := range m.Steps {
			if s.Step == want || s.Label == want || strings.HasSuffix(s.Step, ":"+want) || s.Kind == want {
				hits = append(hits, struct {
					member string
					s      protocol.StepRecord
				}{m.Member, s})
			}
		}
	}
	if len(hits) == 0 {
		return c.fail(con, "Inspect", fmt.Sprintf("no step %q in run %d (`jk tasks`)", want, rec.BuildNumber))
	}
	conn, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		return c.fail(con, "Inspect", errText(err))
	}
	defer conn.Close()
	t := con.OutTheme()
	pr := output.NewPrinter(c.stdout)
	for _, h := range hits {
		var ex protocol.ExplainResult
		reason := "unknown: `jk explain` after a build"
		if conn.Call(ctx, "build/explain", protocol.ExplainParams{Dir: dir, Build: rec.BuildNumber, Member: h.member, Step: h.s.Step, All: true}, &ex) == nil && len(ex.Steps) > 0 {
			reason = ex.Steps[0].Reason
		}
		if d.Machine {
			_ = pr.Emit("task-inspect", output.F("member", h.member), output.F("step", h.s.Step), output.F("kind", h.s.Kind), output.F("stage", h.s.Stage),
				output.F("label", h.s.Label), output.F("status", h.s.Status), output.F("durationMs", h.s.DurationMs), output.F("build", rec.BuildNumber), output.F("why", reason))
			continue
		}
		con.Out(t.Bright(h.member+": "+h.s.Step),
			tui.DetailRow(t, "Kind", h.s.Kind), tui.DetailRow(t, "Stage", h.s.Stage), tui.DetailRow(t, "Label", h.s.Label),
			tui.DetailRow(t, "Last run", fmt.Sprintf("%s in run %d (%s)", h.s.Status, rec.BuildNumber, tui.SlowDuration(h.s.DurationMs))),
			tui.DetailRow(t, "Why", reason))
	}
	return tui.ExitOK
}
