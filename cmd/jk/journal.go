package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"jumpkick.build/jk/cmd/jk/internal/clientcfg"
	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// The journal reads the daemon serves on the client contract (protocol/README.md, the history
// family). The client speaks the protocol's types; no mirror of the journal's records lives here.
const (
	methodHistoryList     = "history/list"
	methodHistoryGet      = "history/get"
	methodHistoryDetails  = "history/details"
	methodHistoryLast     = "history/last"
	methodTestsFlaky      = "tests/flaky"
	methodTestsQuarantine = "tests/quarantine"
	methodTestsSlowest    = "tests/slowest"
	methodStepsSlowest    = "steps/slowest"
)

// journalAPI is what the journal verbs need of the daemon, so tests stand in for it.
type journalAPI interface {
	HistoryList(ctx context.Context, p protocol.HistoryListParams) (protocol.HistoryListResult, error)
	HistoryGet(ctx context.Context, p protocol.HistoryGetParams) (protocol.RunRecord, error)
	HistoryDetails(ctx context.Context, p protocol.HistoryDetailsParams) (protocol.HistoryDetailsResult, error)
	HistoryLast(ctx context.Context, p protocol.HistoryLastParams) (protocol.HistoryLastResult, error)
	TestsFlaky(ctx context.Context, p protocol.TestsFlakyParams) (protocol.TestsFlakyResult, error)
	TestsQuarantine(ctx context.Context, p protocol.TestsQuarantineParams) (protocol.TestsQuarantineResult, error)
	TestsSlowest(ctx context.Context, p protocol.TestsSlowestParams) (protocol.TestsSlowestResult, error)
	StepsSlowest(ctx context.Context, p protocol.StepsSlowestParams) (protocol.StepsSlowestResult, error)
}

// rpcJournal is journalAPI over a daemon connection.
type rpcJournal struct{ d Daemon }

func (j rpcJournal) HistoryList(ctx context.Context, p protocol.HistoryListParams) (r protocol.HistoryListResult, err error) {
	return r, j.d.Call(ctx, methodHistoryList, p, &r)
}

func (j rpcJournal) HistoryGet(ctx context.Context, p protocol.HistoryGetParams) (r protocol.RunRecord, err error) {
	return r, j.d.Call(ctx, methodHistoryGet, p, &r)
}

func (j rpcJournal) HistoryDetails(ctx context.Context, p protocol.HistoryDetailsParams) (r protocol.HistoryDetailsResult, err error) {
	return r, j.d.Call(ctx, methodHistoryDetails, p, &r)
}

func (j rpcJournal) HistoryLast(ctx context.Context, p protocol.HistoryLastParams) (r protocol.HistoryLastResult, err error) {
	return r, j.d.Call(ctx, methodHistoryLast, p, &r)
}

func (j rpcJournal) TestsFlaky(ctx context.Context, p protocol.TestsFlakyParams) (r protocol.TestsFlakyResult, err error) {
	return r, j.d.Call(ctx, methodTestsFlaky, p, &r)
}

func (j rpcJournal) TestsQuarantine(ctx context.Context, p protocol.TestsQuarantineParams) (r protocol.TestsQuarantineResult, err error) {
	return r, j.d.Call(ctx, methodTestsQuarantine, p, &r)
}

func (j rpcJournal) TestsSlowest(ctx context.Context, p protocol.TestsSlowestParams) (r protocol.TestsSlowestResult, err error) {
	return r, j.d.Call(ctx, methodTestsSlowest, p, &r)
}

func (j rpcJournal) StepsSlowest(ctx context.Context, p protocol.StepsSlowestParams) (r protocol.StepsSlowestResult, err error) {
	return r, j.d.Call(ctx, methodStepsSlowest, p, &r)
}

// withJournal dials the daemon (starting one, as the earlier client's journal reads did) and runs
// f against it.
func (c *client) withJournal(ctx context.Context, f func(journalAPI) error) error {
	if c.journal != nil {
		return f(c.journal)
	}
	d, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: true})
	if err != nil {
		return err
	}
	defer d.Close()
	return f(rpcJournal{d})
}

// journalError is what a failed journal read says: "this daemon does not serve <method> yet" for
// a method it does not know.
func journalError(method string, err error) string {
	var re *rpc.Error
	if errors.As(err, &re) && (re.Code == rpc.CodeMethodNotFound || re.Code == rpc.CodeUnsupported) {
		return "this jkd does not serve " + method + " yet"
	}
	return errText(err)
}

// journalCommands are history, results, details, flaky and slowest.
func (c *client) journalCommands() []*args.Command {
	limit := args.Value("<N>", "Maximum number of runs to show (default: 50)", "-n", "--limit")
	historyList := &args.Command{
		Name: "list", Aliases: []string{"ls"}, Help: "List recent build runs (newest first)",
		Options: []args.Opt{limit, args.Flag("Only runs that did not succeed", "--failed")}, OutputFormats: machineFormats,
		Run: c.cmdHistoryList,
	}
	historyShow := &args.Command{
		Name: "show", Aliases: []string{"get"}, Help: "Show the full detail of one build run",
		Params: []args.Param{{Name: "id", Help: "The build number (from `jk history list`)", Arity: args.One}}, OutputFormats: machineFormats,
		Run: c.cmdHistoryShow,
	}
	return []*args.Command{
		{
			Name: "history", Help: "Browse the persisted build history",
			Subcommands: []*args.Command{historyList, historyShow}, Default: historyList,
		},
		{
			Name: "results", Help: "Print the latest run report (jk-results.md)", OutputFormats: machineFormats,
			Options: []args.Opt{
				args.Flag("Print the latest run's details.jsonl transcript instead", "-d", "--details"),
				args.Flag("Print every problem of the latest run with its source lines (the agent report)", "-A", "--all"),
			},
			Run: c.cmdResults,
		},
		{
			Name: "details", Help: "Print the tail of a run's details transcript", OutputFormats: machineFormats,
			Options: []args.Opt{
				args.Value("<N>", "The build number (default: the latest run)", "-b", "--build"),
				args.Value("<N>", "Events wanted, newest last (default: 80)", "-n", "--tail"),
				args.Value("<TYPES>", "Event types (comma-separated; * for every type)", "-t", "--types").SplitOn(","),
			},
			Run: c.cmdDetails,
		},
		c.flakyCommand(),
		{
			Name: "slowest", Help: "Rank tests (or steps) by their median recent wall", OutputFormats: machineFormats,
			Options: []args.Opt{
				args.Value("<MEMBER>", "Only this member", "-m", "--member"),
				args.Value("<N>", "Rows to show (default: 10)", "-n", "--limit"),
				args.Flag("Rank test containers (classes, packages) instead of cases", "--containers"),
				args.Flag("Rank build steps instead of tests", "--steps"),
			},
			Run: c.cmdSlowest,
		},
	}
}

func intValue(inv *args.Invocation, name string, fallback int) int {
	if v, ok := inv.Value(name); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

// journalStart is the common opening of a journal verb: the decision, the console, the directory.
func (c *client) journalStart(inv *args.Invocation) (output.Decision, *tui.Console, string, error) {
	d := c.decide(inv, true)
	con := c.console(d)
	dir, err := c.jobDir(inv)
	return d, con, dir, err
}

func (c *client) fail(con *tui.Console, title, msg string) int {
	con.Fail(title, msg)
	return tui.ExitFailure
}

// usageFail is a verb's refusal of its arguments, before it made a console: the failure (an
// error record under -O jsonl) and the usage exit.
func (c *client) usageFail(inv *args.Invocation, title, msg string) int {
	return c.failAlone(inv, title, msg, args.ExitUsage)
}

// failAlone is a failure said while the verb has no console open (it closed its own for a program's
// output, or never made one): the failure's line, or its error record under -O jsonl, and exit.
func (c *client) failAlone(inv *args.Invocation, title, msg string, exit int) int {
	con := c.console(c.decide(inv, true))
	defer con.Close()
	con.Fail(title, msg)
	return exit
}

// ---- history ----

func (c *client) cmdHistoryList(ctx context.Context, inv *args.Invocation) int {
	d, con, dir, err := c.journalStart(inv)
	defer con.Close()
	if err != nil {
		return c.fail(con, "History", err.Error())
	}
	var res protocol.HistoryListResult
	err = c.withJournal(ctx, func(j journalAPI) error {
		res, err = j.HistoryList(ctx, protocol.HistoryListParams{Dir: dir, Limit: intValue(inv, "limit", 50), Failed: inv.IsSet("failed")})
		return err
	})
	if err != nil {
		return c.fail(con, "History", journalError(methodHistoryList, err))
	}
	c.sayUnread(con, inv, res.Unread)
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, r := range res.Runs {
			_ = p.EmitObject("history-entry", r)
		}
		return tui.ExitOK
	}
	if len(res.Runs) == 0 {
		con.Out("No build history yet")
		return tui.ExitOK
	}
	t := con.OutTheme()
	now := c.clock()().UnixMilli()
	tb := tui.NewTable("Build history", "", "Id", "Project", "Kind", "Trigger", "Took", "When", "Notes")
	tb.Columns[1].Align = tui.AlignRight
	for _, r := range res.Runs {
		note := ""
		if r.FailedMembers > 0 {
			note = strconv.Itoa(r.FailedMembers) + " failed"
		}
		if r.SuspendedMs > 0 {
			note = joinNote(note, "suspended "+historyDuration(r.SuspendedMs))
		}
		if r.Noop != "" {
			note = joinNote(note, "up to date")
		}
		tb.Row(runGlyph(t, r.Status, string(r.State)), strconv.FormatInt(r.BuildNumber, 10), truncate(runLabel(r.Dir, r.Workspace), 34), r.Verb,
			origin(r.Trigger, r.Session), historyDuration(worked(r.DurationMs, r.SuspendedMs)), ago(r.FinishedAt, now), note)
	}
	con.Out(tb.Lines(t)...)
	return tui.ExitOK
}

// unreadRunsCode is the info a journal verb gives when it skipped runs another version of jk
// recorded (two versions share a home when CI runs the release a project's form chooses).
const unreadRunsCode = "core:journal-unread"

// sayUnread is that info, for n runs: operational (a person sees it under -v; -O jsonl carries it).
func (c *client) sayUnread(con *tui.Console, inv *args.Invocation, n int) {
	if n <= 0 {
		return
	}
	runs := "runs"
	if n == 1 {
		runs = "run"
	}
	con.Diagnostic(protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: unreadRunsCode,
		Message: fmt.Sprintf("skipped %d %s recorded by another version of jk, which this one does not read", n, runs)}, c.boolSetting(inv, "verbose"))
}

func joinNote(a, b string) string {
	if a == "" {
		return b
	}
	return a + ", " + b
}

func (c *client) cmdHistoryShow(ctx context.Context, inv *args.Invocation) int {
	d, con, dir, err := c.journalStart(inv)
	defer con.Close()
	if err != nil {
		return c.fail(con, "History", err.Error())
	}
	id := strings.TrimPrefix(inv.Positionals()[0], "#")
	build, perr := strconv.ParseInt(id, 10, 64)
	if perr != nil || build <= 0 {
		return c.fail(con, "History", "no such build: "+inv.Positionals()[0])
	}
	var rec protocol.RunRecord
	err = c.withJournal(ctx, func(j journalAPI) error {
		rec, err = j.HistoryGet(ctx, protocol.HistoryGetParams{Dir: dir, Build: build})
		return err
	})
	if err != nil {
		var re *rpc.Error
		if errors.As(err, &re) && re.Code == rpc.CodeUnknownJob {
			return c.fail(con, "History", "no such build: "+id)
		}
		return c.fail(con, "History", journalError(methodHistoryGet, err))
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("history-record", rec)
		return tui.ExitOK
	}
	t := con.OutTheme()
	lines := []string{
		tui.MenuWedge("Build "+id, "").Line(t, 0),
		runGlyph(t, rec.Status, string(rec.State)) + " " + id,
		"  status:   " + outcomeWord(rec.Status, string(rec.State)) + " (exit " + strconv.Itoa(rec.ExitCode) + ")",
		"  kind:     " + rec.Verb,
	}
	if o := origin(rec.Trigger, rec.Session); o != "" {
		lines = append(lines, "  trigger:  "+o)
	}
	lines = append(lines, "  project:  "+runLabel(rec.Dir, rec.Workspace), "  dir:      "+firstNonEmpty(rec.Dir, rec.Workspace))
	if rec.Commit != "" {
		lines = append(lines, "  commit:   "+rec.Commit)
	}
	dur := "  duration: " + historyDuration(worked(rec.DurationMs, rec.SuspendedMs))
	if rec.SuspendedMs > 0 {
		dur += ", suspended " + historyDuration(rec.SuspendedMs)
	}
	lines = append(lines, dur+"   "+ago(rec.FinishedAt, c.clock()().UnixMilli()))
	if rec.Version != "" {
		lines = append(lines, "  jk:       "+rec.Version)
	}
	if ts := rec.Tests; ts != nil {
		line := fmt.Sprintf("  tests:    %d total, %d passed, %d failed, %d skipped", ts.Total, ts.Passed, ts.Failed, ts.Skipped)
		if ts.FailedContainers > 0 {
			line += ", containers that did not run: " + strconv.Itoa(ts.FailedContainers)
		}
		if ts.PassedOnRerun > 0 {
			line += fmt.Sprintf(", %d passed on a rerun", ts.PassedOnRerun)
		}
		lines = append(lines, line)
	}
	if len(rec.Members) > 0 {
		lines = append(lines, "Members:")
		for _, m := range rec.Members {
			lines = append(lines, "  "+memberGlyph(t, m.Status)+" "+firstNonEmpty(m.Name, m.Member)+"  "+historyDuration(m.DurationMs))
		}
		lines = append(lines, "Steps:")
		for _, m := range rec.Members {
			for _, s := range m.Steps {
				note := ""
				if s.CacheHit {
					note = "  · cached"
				}
				lines = append(lines, "  "+firstNonEmpty(s.Status, "-")+"  "+firstNonEmpty(m.Name, m.Member)+" "+s.Step+"  "+historyDuration(s.DurationMs)+note)
			}
		}
	}
	if len(rec.Diagnostics) > 0 {
		lines = append(lines, "Diagnostics:")
		for _, dg := range rec.Diagnostics {
			lines = append(lines, diagLine(dg))
		}
	}
	con.Out(lines...)
	if rec.Status == protocol.JobSucceeded {
		return tui.ExitOK
	}
	return tui.ExitFailure
}

// diagLine is one diagnostic as history show prints it: "  [error] step: file:line:col: message".
func diagLine(d protocol.DiagRecord) string {
	var b strings.Builder
	b.WriteString("  [" + firstNonEmpty(string(d.Diagnostic.Severity), "info") + "] ")
	if d.Step != "" {
		b.WriteString(d.Step + ": ")
	}
	if id := d.Diagnostic.Test; id != nil {
		name := id.Case
		if n := len(id.Container); n > 0 {
			c := id.Container[n-1]
			if i := strings.LastIndexAny(c, "./"); i >= 0 {
				c = c[i+1:]
			}
			name = c + "." + id.Case
		}
		b.WriteString(name + " — ")
	} else if l := d.Diagnostic.Location; l != nil && l.File != "" && !strings.Contains(d.Diagnostic.Message, l.File) {
		b.WriteString(l.File)
		if l.Line > 0 {
			b.WriteString(":" + strconv.Itoa(l.Line))
			if l.Col > 0 {
				b.WriteString(":" + strconv.Itoa(l.Col))
			}
		}
		b.WriteString(": ")
	}
	b.WriteString(firstLineOf(d.Diagnostic.Message))
	return b.String()
}

func firstLineOf(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func runGlyph(_ tui.Theme, status protocol.JobStatus, state string) string {
	switch {
	case status == protocol.JobCancelled:
		return tui.GlyphCancelled
	case status == protocol.JobSucceeded:
		return tui.GlyphCheck
	case state == "running":
		return tui.GlyphPulse
	}
	return tui.GlyphCross
}

func memberGlyph(_ tui.Theme, status string) string {
	switch status {
	case "succeeded", "skipped":
		return tui.GlyphCheck
	case "cancelled":
		return tui.GlyphCancelled
	case "":
		return tui.GlyphPending
	}
	return tui.GlyphCross
}

func outcomeWord(status protocol.JobStatus, state string) string {
	switch {
	case status == protocol.JobCancelled:
		return "cancelled"
	case status == protocol.JobSucceeded:
		return "success"
	case state == "running":
		return "running"
	case state == "incomplete":
		return "incomplete"
	}
	return "failed"
}

// runLabel is the run's project: the base name of its directory.
func runLabel(dir, workspace string) string {
	d := strings.TrimRight(strings.ReplaceAll(firstNonEmpty(dir, workspace), "\\", "/"), "/")
	if d == "" {
		return "?"
	}
	return path.Base(d)
}

// origin is "trigger · session".
func origin(trigger, session string) string {
	if trigger == "" {
		return ""
	}
	if session == "" {
		return trigger
	}
	return trigger + " · " + session
}

// worked is a run's wall less the time it was suspended; unknown stays unknown.
func worked(ms, suspendedMs int64) int64 {
	if ms <= 0 {
		return -1
	}
	return max(0, ms-max(0, suspendedMs))
}

// historyDuration is the earlier client's history face: 712ms, 3.1s, 2m4s, "—" unknown.
func historyDuration(ms int64) string {
	switch {
	case ms < 0:
		return "—"
	case ms < 1000:
		return strconv.FormatInt(ms, 10) + "ms"
	case ms < 60_000:
		return fmt.Sprintf("%.1fs", float64(ms)/1000)
	}
	return fmt.Sprintf("%dm%ds", ms/60_000, ms/1000%60)
}

func ago(at, now int64) string {
	if at <= 0 {
		return ""
	}
	s := max(0, (now-at)/1000)
	switch {
	case s < 60:
		return strconv.FormatInt(s, 10) + "s ago"
	case s < 3600:
		return strconv.FormatInt(s/60, 10) + "m ago"
	case s < 86_400:
		return strconv.FormatInt(s/3600, 10) + "h ago"
	}
	return strconv.FormatInt(s/86_400, 10) + "d ago"
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// ---- results ----

// cmdResults prints the latest run's results file (or, with -d or -O jsonl, its details
// transcript). The daemon names the files; without one, the workspace's target/jk-results.md.
func (c *client) cmdResults(ctx context.Context, inv *args.Invocation) int {
	d, con, dir, err := c.journalStart(inv)
	defer con.Close()
	if err != nil {
		return c.fail(con, "Results", err.Error())
	}
	details := inv.IsSet("details") || d.MachineRequested
	all := inv.IsSet("all") && !details
	var latest *protocol.RunSummary
	_ = c.withJournal(ctx, func(j journalAPI) error {
		res, err := j.HistoryLast(ctx, protocol.HistoryLastParams{Dir: dir})
		latest = res.Run
		c.sayUnread(con, inv, res.Unread)
		return err
	})
	file := ""
	switch {
	case latest != nil && details:
		file = latest.DetailsPath
	case latest != nil && all && latest.ResultsPath != "":
		// The run's own directory holds problems.txt beside its copy of the results file.
		file = filepath.Join(filepath.Dir(latest.ResultsPath), problemsFile)
	case latest != nil:
		file = latest.ResultsPath
	}
	if file == "" && !details && !all {
		file = latestResultsFile(dir)
	}
	if file == "" {
		what := "jk-results.md"
		switch {
		case details:
			what = "details.jsonl"
		case all:
			what = "problem report"
		}
		return c.fail(con, "Results", "no "+what+" for this project (run a build first)")
	}
	if c.boolSetting(inv, "verbose") {
		label := "Results: "
		if details {
			label = "Details: "
		}
		fmt.Fprintln(c.stderr, label+file)
	}
	f, err := os.Open(file)
	if err != nil {
		return c.fail(con, "Results", "reading "+file+": "+err.Error())
	}
	defer f.Close()
	if details {
		_, err = io.Copy(c.stdout, f)
	} else {
		// The file leads with a UTF-8 byte-order mark for Windows readers; a terminal or a parser
		// is not that reader.
		var b []byte
		b, err = io.ReadAll(f)
		if err == nil && !all {
			// A graph-active workspace's stale-anchor check ends in its own file beside the
			// results (the results file names it); once it is there, it is part of the answer.
			if a, aerr := os.ReadFile(filepath.Join(filepath.Dir(file), anchorsFile)); aerr == nil {
				b = append(append(b, '\n'), strings.TrimPrefix(string(a), "\ufeff")...)
			}
		}
		if err == nil {
			_, err = c.stdout.Write([]byte(strings.TrimPrefix(string(b), "\ufeff")))
		}
	}
	if err != nil {
		return c.fail(con, "Results", "reading "+file+": "+err.Error())
	}
	return tui.ExitOK
}

// problemsFile is the journal's per-run agent report of every problem (journal.ProblemsFile).
const problemsFile = "problems.txt"

// anchorsFile is a run's stale-anchor check, beside its results file, when the check needed a
// graph refresh after the build (jkd's front writes it).
const anchorsFile = "jk-anchors.md"

// latestResultsFile is target/jk-results.md of the workspace dir belongs to: the outermost
// directory above it whose jk.toml has a [workspace] table, else the nearest jk.toml's directory,
// else dir.
func latestResultsFile(dir string) string {
	root := dir
	nearest := ""
	for d := dir; ; {
		m := filepath.Join(d, clientcfg.Manifest)
		if b, err := os.ReadFile(m); err == nil {
			if nearest == "" {
				nearest = d
			}
			if strings.Contains(string(b), "[workspace]") {
				root = d
			}
		}
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		d = parent
	}
	if root == dir && nearest != "" {
		root = nearest
	}
	p := filepath.Join(root, "target", "jk-results.md")
	if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
		return p
	}
	return ""
}

// ---- details ----

func (c *client) cmdDetails(ctx context.Context, inv *args.Invocation) int {
	d, con, dir, err := c.journalStart(inv)
	defer con.Close()
	if err != nil {
		return c.fail(con, "Details", err.Error())
	}
	p := protocol.HistoryDetailsParams{Dir: dir, Tail: intValue(inv, "tail", 0), Types: inv.Values("types")}
	if v, ok := inv.Value("build"); ok {
		n, err := strconv.ParseInt(strings.TrimPrefix(v, "#"), 10, 64)
		if err != nil || n <= 0 {
			return c.fail(con, "Details", "no such build: "+v)
		}
		p.Build = n
	}
	var page protocol.HistoryDetailsResult
	err = c.withJournal(ctx, func(j journalAPI) error {
		if p.Build == 0 {
			// The latest run: history/details names a run, so ask which one first.
			last, err := j.HistoryLast(ctx, protocol.HistoryLastParams{Dir: dir})
			if err != nil {
				return err
			}
			c.sayUnread(con, inv, last.Unread)
			if last.Run == nil {
				return errNoRuns
			}
			p.Build = last.Run.BuildNumber
		}
		page, err = j.HistoryDetails(ctx, p)
		return err
	})
	var re *rpc.Error
	switch {
	case errors.Is(err, errNoRuns):
		return c.fail(con, "Details", "no runs for this project (run a build first)")
	case errors.As(err, &re) && re.Code == rpc.CodeUnknownJob:
		return c.fail(con, "Details", "no such build: "+strconv.FormatInt(p.Build, 10))
	case err != nil:
		return c.fail(con, "Details", journalError(methodHistoryDetails, err))
	}
	if d.Machine {
		// The transcript's lines are job events exactly as on the wire; under the envelope each is
		// the row its own run's -O jsonl printed.
		pr := output.NewPrinter(c.stdout)
		for _, raw := range page.Events {
			var h struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(raw, &h) != nil || h.Type == "" {
				continue
			}
			_ = pr.EmitObject(h.Type, withoutType(raw))
		}
		return tui.ExitOK
	}
	t := con.OutTheme()
	head := strconv.Itoa(len(page.Events)) + " of " + strconv.Itoa(page.Count) + " events"
	if page.Truncated {
		head += " (older ones cut; -n for more)"
	}
	lines := []string{tui.MenuWedge("Details", head).Line(t, 0)}
	for _, raw := range page.Events {
		lines = append(lines, detailLines(t, raw)...)
	}
	if page.Path != "" {
		lines = append(lines, t.Dim(page.Path))
	}
	con.Out(lines...)
	return tui.ExitOK
}

// withoutType is a raw event without its "type" key (the envelope writes it first).
func withoutType(raw json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return raw
	}
	delete(m, "type")
	b, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return b
}

// detailLines renders one transcript event for a person: diagnostics as the run printed them,
// finished steps as one line, anything else as its type and JSON.
func detailLines(t tui.Theme, raw json.RawMessage) []string {
	e, err := protocol.DecodeJobEvent(raw)
	if err != nil {
		return []string{string(raw)}
	}
	switch ev := e.(type) {
	case *protocol.DiagnosticEvent:
		return tui.RenderDiagnostic(t, ev.Member, ev.Step, ev.Diagnostic)
	case *protocol.StepFinished:
		s := ev.Status + "  " + firstNonEmpty(ev.Member, ".") + " " + ev.Step + "  " + historyDuration(ev.DurationMs)
		if ev.Label != "" {
			s += "  " + t.Dim(ev.Label)
		}
		for _, p := range ev.Phases {
			s += "  " + p.Phase + " " + historyDuration(p.DurationMs)
			if p.Files > 0 {
				s += fmt.Sprintf(" (%d files, %s)", p.Files, tui.Size(p.Bytes))
			}
		}
		return []string{s}
	}
	return []string{t.Dim(e.Header().Type) + " " + string(raw)}
}

// testLabel is "Container.case" (full: every container segment, joined with " > ").
func testLabel(id protocol.TestID, full bool) string {
	c := ""
	if n := len(id.Container); n > 0 {
		c = id.Container[n-1]
		if full {
			c = strings.Join(id.Container, " > ")
		}
	}
	switch {
	case c == "":
		return id.Case
	case id.Case == "":
		return c
	}
	return c + "." + id.Case
}

// ---- slowest ----

func (c *client) cmdSlowest(ctx context.Context, inv *args.Invocation) int {
	d, con, dir, err := c.journalStart(inv)
	defer con.Close()
	if err != nil {
		return c.fail(con, "Slowest", err.Error())
	}
	member, _ := inv.Value("member")
	if inv.IsSet("steps") {
		return c.slowestSteps(ctx, d, con, dir, member, intValue(inv, "limit", 0))
	}
	var res protocol.TestsSlowestResult
	err = c.withJournal(ctx, func(j journalAPI) error {
		res, err = j.TestsSlowest(ctx, protocol.TestsSlowestParams{Dir: dir, Member: member, Limit: intValue(inv, "limit", 0), Containers: inv.IsSet("containers")})
		return err
	})
	if err != nil {
		return c.fail(con, "Slowest", journalError(methodTestsSlowest, err))
	}
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, s := range res.Tests {
			_ = p.EmitObject("slowest", s)
		}
		return tui.ExitOK
	}
	if len(res.Tests) == 0 {
		con.Out("(no test took " + tui.SlowDuration(tui.SlowMs) + " or more)")
		return tui.ExitOK
	}
	t := con.OutTheme()
	tb := tui.NewTable("Slowest tests", "Test", "Member", "Median", "Last", "Runs")
	for i := 2; i < 5; i++ {
		tb.Columns[i].Align = tui.AlignRight
	}
	for _, s := range res.Tests {
		tb.Row(testLabel(s.Test, false), s.Member, tui.SlowDuration(s.MedianMs), tui.SlowDuration(s.LastMs), strconv.Itoa(s.Samples))
	}
	con.Out(tb.Lines(t)...)
	return tui.ExitOK
}

// slowestSteps is `jk slowest --steps`: steps ranked by the median of their recent walls that did
// work (steps/slowest).
func (c *client) slowestSteps(ctx context.Context, d output.Decision, con *tui.Console, dir, member string, limit int) int {
	var res protocol.StepsSlowestResult
	err := c.withJournal(ctx, func(j journalAPI) error {
		var err error
		res, err = j.StepsSlowest(ctx, protocol.StepsSlowestParams{Dir: dir, Member: member, Limit: limit})
		return err
	})
	if err != nil {
		return c.fail(con, "Slowest", journalError(methodStepsSlowest, err))
	}
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, s := range res.Steps {
			_ = p.EmitObject("slowest-step", s)
		}
		return tui.ExitOK
	}
	if len(res.Steps) == 0 {
		con.Out("(no step has a recorded wall yet)")
		return tui.ExitOK
	}
	t := con.OutTheme()
	tb := tui.NewTable("Slowest steps", "Step", "Member", "Kind", "Median", "Last", "Runs")
	for i := 3; i < 6; i++ {
		tb.Columns[i].Align = tui.AlignRight
	}
	for _, s := range res.Steps {
		tb.Row(s.Step, firstNonEmpty(s.Member, "."), s.Kind, tui.SlowDuration(s.MedianMs), tui.SlowDuration(s.LastMs), strconv.Itoa(s.Samples))
	}
	con.Out(tb.Lines(t)...)
	return tui.ExitOK
}

// errNoRuns is a journal read's "this workspace has no settled run".
var errNoRuns = errors.New("no runs")
