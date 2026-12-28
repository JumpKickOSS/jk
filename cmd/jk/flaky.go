package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// flakyCommand is jk flaky: list, show, issue and release (the earlier client's four).
func (c *client) flakyCommand() *args.Command {
	opts := []args.Opt{
		args.Value("<MEMBER>", "Only this member", "-m", "--member"),
		args.Value("<N>", "Runs of each test looked at (default: 20)", "-w", "--window"),
	}
	testParam := args.Param{Name: "test", Help: "The test container, qualified or its short name", Arity: args.One}
	list := &args.Command{
		Name: "list", Aliases: []string{"ls"}, Help: "List flaky and quarantined tests", OutputFormats: machineFormats,
		Options: opts,
		Params:  []args.Param{{Name: "test", Help: "Only tests whose name contains this", Arity: args.ZeroOrOne}},
		Run:     func(ctx context.Context, inv *args.Invocation) int { return c.cmdFlaky(ctx, inv, false) },
	}
	return &args.Command{
		Name: "flaky", Help: "List, show, track and release flaky and quarantined tests",
		Subcommands: []*args.Command{
			list,
			{
				Name: "show", Help: "Show one test with its history and quarantine entry", OutputFormats: machineFormats,
				Options: opts, Params: []args.Param{testParam},
				Run: func(ctx context.Context, inv *args.Invocation) int { return c.cmdFlaky(ctx, inv, true) },
			},
			{
				Name: "issue", Help: "Track a quarantined test under an issue: its id, URL or both", OutputFormats: machineFormats,
				Params: []args.Param{testParam,
					{Name: "id-or-url", Help: "The issue's id (PROJ-88), or its URL when you give only one", Arity: args.One},
					{Name: "url", Help: "The issue's URL, after its id", Arity: args.ZeroOrOne}},
				Run: func(ctx context.Context, inv *args.Invocation) int { return c.cmdQuarantine(ctx, inv, "issue") },
			},
			{
				Name: "release", Help: "Release a test from quarantine", OutputFormats: machineFormats,
				Params: []args.Param{testParam},
				Run:    func(ctx context.Context, inv *args.Invocation) int { return c.cmdQuarantine(ctx, inv, "release") },
			},
		},
		Default: list,
	}
}

// flakyRow is one line of jk flaky: a flaky test, a quarantined container, or both.
type flakyRow struct {
	Member      string                    `json:"member,omitempty"`
	Test        protocol.TestID           `json:"test"`
	Quarantined bool                      `json:"quarantined"`
	History     string                    `json:"history,omitempty"`
	Reruns      int                       `json:"reruns"`
	Runs        int                       `json:"runs"`
	Flips       int                       `json:"flips,omitempty"`
	Entry       *protocol.QuarantinedTest `json:"entry,omitempty"`
}

func flakyRows(res protocol.TestsFlakyResult) []flakyRow {
	var rows []flakyRow
	held := map[string]bool{}
	for _, q := range res.Quarantine {
		e := q
		rows = append(rows, flakyRow{Member: q.Member, Test: protocol.TestID{Container: []string{q.Container}}, Quarantined: true,
			History: q.History, Reruns: q.RerunPasses, Runs: q.Runs, Entry: &e})
		held[q.Member+"\x00"+q.Container] = true
	}
	for _, f := range res.Tests {
		if len(f.Test.Container) == 1 && f.Test.Case == "" && (held[f.Member+"\x00"+f.Test.Container[0]] || held["\x00"+f.Test.Container[0]]) {
			continue
		}
		rows = append(rows, flakyRow{Member: f.Member, Test: f.Test, History: f.History, Reruns: f.Reruns, Runs: f.Runs, Flips: f.Flips})
	}
	return rows
}

func (r flakyRow) state() string {
	if !r.Quarantined {
		return "flaky"
	}
	if r.Entry != nil && r.Entry.Since != "" {
		return "quarantined since " + r.Entry.Since
	}
	return "quarantined"
}

// flakyLegend reads a test's history column.
const flakyLegend = "oldest first: P pass, F fail, R rerun pass, S skip, A abort, | release"

func (c *client) cmdFlaky(ctx context.Context, inv *args.Invocation, show bool) int {
	d, con, dir, err := c.journalStart(inv)
	defer con.Close()
	if err != nil {
		return c.fail(con, "Flaky", err.Error())
	}
	member, _ := inv.Value("member")
	pos := inv.Positionals()
	asked := ""
	if len(pos) > 0 {
		asked = pos[0]
	}
	var res protocol.TestsFlakyResult
	err = c.withJournal(ctx, func(j journalAPI) error {
		res, err = j.TestsFlaky(ctx, protocol.TestsFlakyParams{Dir: dir, Member: member, Window: intValue(inv, "window", 0), Test: asked})
		return err
	})
	if err != nil {
		return c.fail(con, "Flaky", journalError(methodTestsFlaky, err))
	}
	if res.QuarantineError != "" {
		con.Err(tui.Chip(con.ErrTheme(), tui.IconBang, tui.Warning, "Flaky", res.QuarantineError))
	}
	rows := flakyRows(res)
	if len(pos) > 0 {
		var keep []flakyRow
		for _, r := range rows {
			label := testLabel(r.Test, true)
			if strings.Contains(label, res.Test) {
				keep = append(keep, r)
			}
		}
		if len(keep) == 0 {
			return c.fail(con, "Flaky", "no flaky or quarantined test matches: "+asked)
		}
		rows = keep
	}
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, r := range rows {
			_ = p.EmitObject("flaky", r)
		}
		return tui.ExitOK
	}
	if len(rows) == 0 {
		con.Out("(no flaky or quarantined tests)")
		return tui.ExitOK
	}
	t := con.OutTheme()
	legend := flakyLegend
	if show {
		var lines []string
		for _, r := range rows {
			lines = append(lines, testLabel(r.Test, true)+"  "+map[bool]string{true: r.Member, false: "every member"}[r.Member != ""])
			lines = append(lines, "  state:    "+r.state())
			if r.Entry != nil && r.Entry.Reason != "" {
				lines = append(lines, "  reason:   "+r.Entry.Reason)
			}
			if r.Entry != nil && (r.Entry.Issue != "" || r.Entry.IssueURL != "") {
				lines = append(lines, "  issue:    "+strings.TrimSpace(r.Entry.Issue+"  "+r.Entry.IssueURL))
			}
			if r.History == "" {
				lines = append(lines, "  history:  none on this machine")
				continue
			}
			lines = append(lines, fmt.Sprintf("  last %d:  %d passed on a re-run", r.Runs, r.Reruns), "  history:  "+r.History)
		}
		con.Out(lines...)
		con.Hint(legend)
		return tui.ExitOK
	}
	tb := tui.NewTable("Flaky and quarantined tests", "Test", "Member", "State", "Re-run passes", "Flips", "History", "Issue")
	for _, r := range rows {
		issue := ""
		if r.Entry != nil {
			issue = r.Entry.Issue
			if issue == "" {
				issue = r.Entry.IssueURL
			}
		}
		passes := "-"
		if r.Runs > 0 {
			passes = fmt.Sprintf("%d of %d", r.Reruns, r.Runs)
		}
		tb.Row(testLabel(r.Test, false), r.Member, r.state(), passes, strconv.Itoa(r.Flips), r.History, issue)
	}
	con.Out(tb.Lines(t)...)
	con.Hint(legend)
	return tui.ExitOK
}

// cmdQuarantine is jk flaky issue and jk flaky release.
func (c *client) cmdQuarantine(ctx context.Context, inv *args.Invocation, action string) int {
	d, con, dir, err := c.journalStart(inv)
	defer con.Close()
	if err != nil {
		return c.fail(con, "Flaky", err.Error())
	}
	pos := inv.Positionals()
	p := protocol.TestsQuarantineParams{Dir: dir, Action: action, Test: pos[0]}
	if action == "issue" {
		given := pos[1:]
		switch {
		case len(given) == 2:
			p.Issue, p.IssueURL = given[0], given[1]
		case strings.Contains(given[0], "://"):
			p.IssueURL = given[0]
		default:
			p.Issue = given[0]
		}
	}
	var res protocol.TestsQuarantineResult
	err = c.withJournal(ctx, func(j journalAPI) error {
		res, err = j.TestsQuarantine(ctx, p)
		return err
	})
	if err != nil {
		return c.fail(con, "Flaky", journalError(methodTestsQuarantine, err))
	}
	if len(res.Entries) == 0 {
		return c.fail(con, "Flaky", "not quarantined: "+p.Test)
	}
	if d.Machine {
		pr := output.NewPrinter(c.stdout)
		for _, e := range res.Entries {
			_ = pr.EmitObject("flaky-"+map[string]string{"issue": "issue", "release": "released"}[action], e)
		}
		return tui.ExitOK
	}
	for _, e := range res.Entries {
		where := ""
		if e.Member != "" {
			where = " in " + e.Member
		}
		msg := "released " + e.Container + where
		if action == "issue" {
			msg = e.Container + where + ": issue " + strings.TrimSpace(e.Issue+"  "+e.IssueURL)
		}
		con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Flaky", msg))
	}
	return tui.ExitOK
}
