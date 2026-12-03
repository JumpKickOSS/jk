package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/oldhome"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// The housekeeping verbs around a build, each a neutral question to jkd (protocol/ops.go): clean
// a workspace's outputs, see and prune jk's caches and state, list and cancel jobs, say why steps
// ran, and name what a change reaches.

func (c *client) opsCommands() []*args.Command {
	members := args.Value("<MEMBERS>", "Only these members (comma-separated paths or names)", "-m", "--members").SplitOn(",")
	dry := args.Flag("Say what would go; remove nothing", "-U", "--dry-run")
	cacheUsage := &args.Command{Name: "usage", Aliases: []string{"info"}, Help: "The size of each cache, and the budget retention prunes to",
		OutputFormats: machineFormats, Run: c.cmdCacheUsage}
	return []*args.Command{
		{
			Name: "cache", Help: "Show, prune or empty jk's caches (dir, usage, clean, nuke)",
			Subcommands: []*args.Command{
				{Name: "dir", Help: "Print the cache directory", Run: c.cmdCacheDir},
				cacheUsage,
				{Name: "clean", Aliases: []string{"prune"}, Help: "Run the cache's retention now: evict old action records, sweep what nothing holds",
					OutputFormats: machineFormats, Options: []args.Opt{dry,
						args.Value("<DAYS>", "Evict action records unused for this many days", "-t", "--older-than")}, Run: c.cmdCacheClean},
				{Name: "nuke", Aliases: []string{"purge"}, Help: "Empty every cache: stop the daemon, delete them (the next build is cold)",
					OutputFormats: machineFormats, Options: []args.Opt{dry}, Run: c.cmdCacheNuke},
			},
			Default: cacheUsage,
		},
		{
			Name: "cancel", Aliases: []string{"kill"}, Help: "Cancel a job, or every job of this workspace", OutputFormats: machineFormats,
			Params: []args.Param{{Name: "job", Help: "The job id (from `jk jobs`); default every job of this workspace", Arity: args.ZeroOrOne}},
			Run:    c.cmdCancel,
		},
		{
			Name: "clean", Help: "Remove the workspace's build outputs (the caches are kept)", OutputFormats: machineFormats,
			Options: []args.Opt{members, dry}, Run: c.cmdClean,
		},
		{
			Name: "explain", Aliases: []string{"why-rebuilt"}, Help: "Why each step of a run ran: what its inputs changed from the run before",
			OutputFormats: machineFormats,
			Params:        []args.Param{{Name: "build", Help: "The run (a build number from `jk history`; default the newest)", Arity: args.ZeroOrOne}},
			Options: []args.Opt{
				args.Value("<MEMBER>", "Only this member's steps", "-m", "--member"),
				args.Value("<STEP>", "Only this step", "--step"),
				args.Flag("List the cache hits too", "-A", "--all"),
			},
			Run: c.cmdExplain,
		},
		{
			Name: "jobs", Aliases: []string{"activity", "builds"}, Help: "The daemon's running and queued jobs, then the recent runs",
			OutputFormats: machineFormats,
			Options:       []args.Opt{args.Value("<N>", "How many recent runs (default 10)", "-n", "--limit")},
			Run:           c.cmdJobs,
		},
		c.selectiveCommand(),
		{
			Name: "storage", Help: "The size of every part of the jk home (caches, toolchains, history, …)", OutputFormats: machineFormats,
			Options: []args.Opt{args.Flag("Remove what jk 0.60 and earlier left in the jk home (stopping that jk's engine first)", "--remove-old")},
			Run:     c.cmdStorage,
		},
	}
}

// opsCall sends one housekeeping request.
func (c *client) opsCall(ctx context.Context, inv *args.Invocation, title, method string, params func(dir string) any, result any) (output.Decision, *tui.Console, int, bool) {
	return c.codeCall(ctx, inv, title, method, params, result)
}

// ---- clean ----

func (c *client) cmdClean(ctx context.Context, inv *args.Invocation) int {
	var r protocol.CleanResult
	d, con, code, ok := c.opsCall(ctx, inv, "Clean", "workspace/clean", func(dir string) any {
		return protocol.CleanParams{Dir: dir, Members: inv.Values("members"), DryRun: inv.IsSet("dry-run")}
	}, &r)
	defer con.Close()
	if !ok {
		return code
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("clean", r)
		return tui.ExitOK
	}
	t := con.OutTheme()
	var files int64
	for _, p := range r.Removed {
		files += p.Files
		if c.boolSetting(inv, "verbose") {
			con.Out("  " + relTo(r.Root, p.Path) + "  " + t.Dim(tui.Size(p.Bytes)))
		}
	}
	verb := "Removed"
	if inv.IsSet("dry-run") {
		verb = "Would remove"
	}
	if len(r.Removed) == 0 {
		con.Out(tui.Chip(t, tui.IconCheck, tui.OK, "Clean", "Nothing to clean in "+r.Root))
		return tui.ExitOK
	}
	con.Out(tui.Chip(t, tui.IconCheck, tui.OK, "Clean", fmt.Sprintf("%s %d files, %s", verb, files, tui.Size(r.Bytes))))
	if r.Note != "" && !c.boolSetting(inv, "quiet") {
		con.Out(t.Dim(r.Note))
	}
	return tui.ExitOK
}

func relTo(root, p string) string {
	if r, err := filepath.Rel(root, p); err == nil {
		return filepath.ToSlash(r)
	}
	return p
}

// ---- cache and storage ----

func (c *client) cacheDir() string { return filepath.Join(c.jkHome(), "cache") }

func (c *client) cmdCacheDir(_ context.Context, _ *args.Invocation) int {
	fmt.Fprintln(c.stdout, c.cacheDir())
	return tui.ExitOK
}

func (c *client) cmdCacheUsage(ctx context.Context, inv *args.Invocation) int {
	return c.storageTable(ctx, inv, "Cache", true)
}

func (c *client) cmdStorage(ctx context.Context, inv *args.Invocation) int {
	if inv.IsSet("remove-old") {
		return c.removeOldHome(inv)
	}
	return c.storageTable(ctx, inv, "Storage", false)
}

// oldEngineGrace is how long a stopped old engine gets to end before it is killed.
const oldEngineGrace = 10 * time.Second

// oldHomeReport says, below jk storage's table, what jk 0.60 and earlier left in the home and
// whether that jk's engine still runs from it, and offers to remove them: a person at a terminal is
// asked; anyone else is told `jk storage --remove-old`. In machine output each is an object.
func (c *client) oldHomeReport(d output.Decision, con *tui.Console) {
	home := c.jkHome()
	left := oldhome.Leftovers(home)
	engines, _ := oldhome.Engines(home)
	if d.Machine {
		pr := output.NewPrinter(c.stdout)
		for _, l := range left {
			_ = pr.EmitObject("storage-old", l)
		}
		for _, e := range engines {
			_ = pr.EmitObject("storage-old-engine", e)
		}
		return
	}
	if len(left) == 0 && len(engines) == 0 {
		return
	}
	t := con.OutTheme()
	var total int64
	for _, l := range left {
		total += l.Bytes
	}
	var lines []string
	if len(left) > 0 {
		lines = append(lines, "", fmt.Sprintf("Left by jk 0.60 and earlier, read by nothing here (%s):", tui.Size(total)))
		for _, l := range left {
			lines = append(lines, fmt.Sprintf("  %-26s %10s  %s", l.Name, tui.Size(l.Bytes), t.Dim(l.What)))
		}
	}
	for _, e := range engines {
		lines = append(lines, fmt.Sprintf("jk 0.60's engine still runs from this home (pid %d)", e.PID))
	}
	what := "removes them"
	if len(engines) > 0 {
		what = "stops it and removes them"
		if len(left) == 0 {
			what = "stops it"
		}
	}
	con.Out(lines...)
	q := "Remove them now? [y/N] "
	if len(engines) > 0 {
		q = "Stop the old engine and remove them now? [y/N] "
	}
	if c.interactive(d) && c.ask(q) {
		c.removeOld(d, con, home, left, engines)
		return
	}
	con.Out(t.Dim("`jk storage --remove-old` " + what))
}

// removeOldHome is jk storage --remove-old: it stops the old jk's engine running from the home,
// then removes what that jk left.
func (c *client) removeOldHome(inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	home := c.jkHome()
	engines, err := oldhome.Engines(home)
	if err != nil {
		return c.fail(con, "Storage", err.Error())
	}
	return c.removeOld(d, con, home, oldhome.Leftovers(home), engines)
}

func (c *client) removeOld(d output.Decision, con *tui.Console, home string, left []oldhome.Leftover, engines []oldhome.Engine) int {
	var freed int64
	for _, l := range left {
		freed += l.Bytes
	}
	var pids []string
	for _, e := range engines {
		pids = append(pids, strconv.Itoa(e.PID))
	}
	if err := oldhome.Stop(engines, oldEngineGrace); err != nil {
		return c.fail(con, "Storage", err.Error()+"; nothing removed")
	}
	if err := oldhome.Remove(left); err != nil {
		return c.fail(con, "Storage", err.Error())
	}
	if d.Machine {
		names := make([]string, len(left))
		for i, l := range left {
			names[i] = l.Name
		}
		_ = output.NewPrinter(c.stdout).Emit("storage-remove-old", output.F("home", home), output.F("removed", names),
			output.F("bytes", freed), output.F("stoppedPids", pids))
		return tui.ExitOK
	}
	t := con.OutTheme()
	if len(left) == 0 && len(engines) == 0 {
		con.Out(tui.Chip(t, tui.IconCheck, tui.OK, "Storage", "Nothing of jk 0.60 and earlier is left in "+home))
		return tui.ExitOK
	}
	msg := fmt.Sprintf("Removed what jk 0.60 and earlier left in %s: %s freed", home, tui.Size(freed))
	if len(pids) > 0 {
		msg += "; stopped its engine (pid " + strings.Join(pids, ", ") + ")"
	}
	con.Out(tui.Chip(t, tui.IconCheck, tui.OK, "Storage", msg))
	return tui.ExitOK
}

func (c *client) storageTable(ctx context.Context, inv *args.Invocation, title string, cacheOnly bool) int {
	var r protocol.StorageResult
	d, con, code, ok := c.opsCall(ctx, inv, title, "storage/usage", func(string) any { return protocol.StorageParams{} }, &r)
	defer con.Close()
	if !ok {
		return code
	}
	parts := r.Parts[:0:0]
	var total int64
	for _, p := range r.Parts {
		if cacheOnly && !strings.HasPrefix(p.Name, "cache/") {
			continue
		}
		parts = append(parts, p)
		total += p.Bytes
	}
	if d.Machine {
		pr := output.NewPrinter(c.stdout)
		kind := "storage-usage"
		if cacheOnly {
			kind = "cache-usage"
		}
		for _, p := range parts {
			_ = pr.EmitObject(kind, p)
		}
		_ = pr.Emit(kind+"-total", output.F("home", r.Home), output.F("bytes", total), output.F("budgetBytes", r.BudgetBytes),
			output.F("lastPrunedAt", r.LastPrunedAt))
		if !cacheOnly {
			c.oldHomeReport(d, con)
		}
		return tui.ExitOK
	}
	t := con.OutTheme()
	head := r.Home
	if cacheOnly {
		head = c.cacheDir()
	}
	tb := tui.NewTable(title+" · "+head, "Part", "Size", "Files", "Holds")
	tb.Columns[1].Align, tb.Columns[2].Align = tui.AlignRight, tui.AlignRight
	for _, p := range parts {
		name := p.Name
		if cacheOnly {
			name = strings.TrimPrefix(name, "cache/")
		}
		tb.Row(name, tui.Size(p.Bytes), strconv.FormatInt(p.Files, 10), p.What)
	}
	tb.Row(t.Bright("total"), t.Bright(tui.Size(total)), "", "")
	lines := tb.Lines(t)
	if cacheOnly {
		pruned := "never"
		if r.LastPrunedAt > 0 {
			pruned = time.UnixMilli(r.LastPrunedAt).Format("2006-01-02 15:04")
		}
		lines = append(lines, t.Dim(fmt.Sprintf("action cache budget %s (JK_MAX_CACHE_SIZE_GB); last pruned %s; `jk cache clean` prunes now",
			tui.Size(r.BudgetBytes), pruned)))
	}
	con.Out(lines...)
	if !cacheOnly {
		c.oldHomeReport(d, con)
	}
	return tui.ExitOK
}

func (c *client) cmdCacheClean(ctx context.Context, inv *args.Invocation) int {
	days := 0
	if v, ok := inv.Value("older-than"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n <= 0 {
			fmt.Fprintln(c.stderr, "jk: --older-than takes a whole number of days, not '"+v+"'")
			return args.ExitUsage
		}
		days = n
	}
	var r protocol.StorageCleanResult
	d, con, code, ok := c.opsCall(ctx, inv, "Cache", "storage/clean", func(string) any {
		return protocol.StorageCleanParams{OlderThanDays: days, DryRun: inv.IsSet("dry-run")}
	}, &r)
	defer con.Close()
	if !ok {
		return code
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("cache-clean", r)
		return tui.ExitOK
	}
	t := con.OutTheme()
	msg := fmt.Sprintf("Finished cleaning the cache: %s reclaimed, %s left", tui.Size(r.Freed), tui.Size(r.After))
	if inv.IsSet("dry-run") {
		msg = fmt.Sprintf("Dry run: would reclaim %s", tui.Size(r.Freed))
	}
	con.Out(tui.Chip(t, tui.IconCheck, tui.OK, "Cache", msg))
	for _, n := range r.Notes {
		con.Out(t.Dim(n))
	}
	return tui.ExitOK
}

// cmdCacheNuke empties <home>/cache. The daemon's memory points into it (plan caches, the code
// graph, the packages it laid down), so the daemon is stopped first (its jobs finish), the tree is
// deleted here, and the next command starts a fresh one.
func (c *client) cmdCacheNuke(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	t := con.OutTheme()
	dir := c.cacheDir()
	bytes, files := dirSize(dir)
	if inv.IsSet("dry-run") {
		if d.Machine {
			_ = output.NewPrinter(c.stdout).Emit("cache-nuke", output.F("dir", dir), output.F("files", files), output.F("bytes", bytes), output.F("dryRun", true))
		} else {
			con.Out(tui.Chip(t, tui.IconCheck, tui.OK, "Cache", fmt.Sprintf("Dry run: would delete %d files, %s (%s)", files, tui.Size(bytes), dir)))
		}
		return tui.ExitOK
	}
	if files == 0 && bytes == 0 {
		con.Out(tui.Chip(t, tui.IconCheck, tui.OK, "Cache", "The cache is empty ("+dir+")"))
		return tui.ExitOK
	}
	if !inv.IsSet("yes") {
		if !c.interactive(d) {
			con.Err(tui.Chip(con.ErrTheme(), tui.IconCross, tui.Fail, "Cache", "jk cache nuke deletes "+tui.Size(bytes)+": pass -y to confirm"))
			return tui.ExitFailure
		}
		if !c.ask(fmt.Sprintf("Delete every cache under %s (%s)? The daemon stops and the next build is cold. [y/N] ", dir, tui.Size(bytes))) {
			con.Out("Nothing deleted.")
			return tui.ExitOK
		}
	}
	if r := c.stop(ctx, false, con, false); !r.ok {
		con.Err(tui.Chip(con.ErrTheme(), tui.IconCross, tui.Fail, "Cache", "the daemon did not stop: "+r.msg))
		return tui.ExitFailure
	}
	// Move it aside first: a rename is atomic, so a daemon the next command starts never sees half
	// a cache.
	trash := dir + ".nuke-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := os.Rename(dir, trash); err != nil {
		con.Err(tui.Chip(con.ErrTheme(), tui.IconCross, tui.Fail, "Cache", err.Error()))
		return tui.ExitFailure
	}
	if err := os.RemoveAll(trash); err != nil {
		con.Err(tui.Chip(con.ErrTheme(), tui.IconCross, tui.Fail, "Cache", "deleting "+trash+": "+err.Error()))
		return tui.ExitFailure
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).Emit("cache-nuke", output.F("dir", dir), output.F("files", files), output.F("bytes", bytes))
		return tui.ExitOK
	}
	con.Out(tui.Chip(t, tui.IconCheck, tui.OK, "Cache", fmt.Sprintf("Nuked %d files, %s freed", files, tui.Size(bytes))))
	return tui.ExitOK
}

func dirSize(p string) (bytes, files int64) {
	_ = filepath.Walk(p, func(_ string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			bytes += fi.Size()
			files++
		}
		return nil
	})
	return bytes, files
}

// interactive reports whether a question can be asked: a person at a terminal, not an agent.
func (c *client) interactive(d output.Decision) bool {
	return d.Out.Live && !d.Agent && c.stdin == nil
}

// ask reads a yes from stdin.
func (c *client) ask(q string) bool {
	fmt.Fprint(c.stderr, q)
	var in io.Reader = os.Stdin
	if c.stdin != nil {
		in = c.stdin
	}
	line, _ := bufio.NewReader(in).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}

// ---- jobs and cancel ----

func (c *client) cmdJobs(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	conn, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: false})
	if err != nil {
		if d.Machine {
			return tui.ExitOK
		}
		con.Out(tui.Chip(con.OutTheme(), tui.IconStop, tui.Work, "Jobs", "The daemon is not running: no jobs"))
		return tui.ExitOK
	}
	defer conn.Close()
	var s protocol.StatusResult
	if err := conn.Call(ctx, "daemon/status", protocol.StatusParams{}, &s); err != nil {
		return c.fail(con, "Jobs", errText(err))
	}
	var runs protocol.HistoryListResult
	limit := intValue(inv, "limit", 10)
	_ = conn.Call(ctx, "history/list", protocol.HistoryListParams{Limit: limit}, &runs)
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, j := range s.Jobs {
			_ = p.EmitObject("job", j)
		}
		for _, r := range runs.Runs {
			_ = p.EmitObject("run", r)
		}
		return tui.ExitOK
	}
	t := con.OutTheme()
	now := c.clock()()
	if len(s.Jobs) == 0 {
		con.Out(tui.Chip(t, tui.IconCheck, tui.OK, "Jobs", "No job is running"))
	} else {
		tb := tui.NewTable("Jobs", "Id", "Kind", "State", "For", "Directory")
		tb.Columns[0].Align = tui.AlignRight
		for _, j := range s.Jobs {
			state := string(j.State)
			if j.Ahead > 0 {
				state += fmt.Sprintf(" (%d ahead)", j.Ahead)
			}
			tb.Row("#"+strconv.FormatInt(j.Job, 10), j.Verb, state, tui.Human(now.Sub(time.UnixMilli(j.Since))), j.Dir)
		}
		con.Out(tb.Lines(t)...)
	}
	if len(runs.Runs) > 0 {
		tb := tui.NewTable("Recent runs", "Build", "Kind", "Status", "Took", "When", "Project")
		tb.Columns[0].Align = tui.AlignRight
		for _, r := range runs.Runs {
			st := string(r.Status)
			if r.Noop != "" {
				st += " (up to date)"
			}
			if st == "" {
				st = string(r.State)
			}
			tb.Row(strconv.FormatInt(r.BuildNumber, 10), r.Verb, st, tui.ClockMillis(r.DurationMs),
				tui.Human(now.Sub(time.UnixMilli(r.BegunAt)))+" ago", filepath.Base(r.Workspace))
		}
		con.Out(tb.Lines(t)...)
	}
	return tui.ExitOK
}

func (c *client) cmdCancel(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	p := protocol.CancelParams{}
	if pos := inv.Positionals(); len(pos) == 1 {
		n, err := strconv.ParseInt(strings.TrimPrefix(pos[0], "#"), 10, 64)
		if err != nil || n <= 0 {
			fmt.Fprintln(c.stderr, "jk: a job id is a positive number (from `jk jobs`), not '"+pos[0]+"'")
			return args.ExitUsage
		}
		p.Job = n
	} else {
		dir, err := c.jobDir(inv)
		if err != nil {
			return c.fail(con, "Cancel", err.Error())
		}
		p.Dir = dir
	}
	conn, _, err := c.dial(ctx, DialRequest{Purpose: protocol.PurposeConnect, Spawn: false})
	if err != nil {
		if d.Machine {
			_ = output.NewPrinter(c.stdout).EmitObject("cancel", protocol.CancelResult{Note: "the daemon is not running"})
			return tui.ExitOK
		}
		con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Cancel", "The daemon is not running: nothing to cancel"))
		return tui.ExitOK
	}
	defer conn.Close()
	var r protocol.CancelResult
	if err := conn.Call(ctx, "job/cancel", p, &r); err != nil {
		return c.fail(con, "Cancel", errText(err))
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("cancel", r)
		return tui.ExitOK
	}
	t := con.OutTheme()
	switch {
	case len(r.Jobs) > 0:
		ids := make([]string, len(r.Jobs))
		for i, j := range r.Jobs {
			ids[i] = "#" + strconv.FormatInt(j, 10)
		}
		word := "job"
		if len(ids) > 1 {
			word = "jobs"
		}
		con.Out(tui.Chip(t, tui.IconStop, tui.Work, "Cancel", "Cancelled "+word+" "+strings.Join(ids, ", ")))
	case r.Cancelled && p.Job > 0:
		con.Out(tui.Chip(t, tui.IconStop, tui.Work, "Cancel", "Cancelled job #"+strconv.FormatInt(p.Job, 10)))
	default:
		msg := "Nothing to cancel"
		if r.Note != "" {
			msg += ": " + r.Note
		}
		con.Out(tui.Chip(t, tui.IconCheck, tui.OK, "Cancel", msg))
	}
	return tui.ExitOK
}

// ---- explain ----

func (c *client) cmdExplain(ctx context.Context, inv *args.Invocation) int {
	var build int64
	if pos := inv.Positionals(); len(pos) == 1 {
		n, err := strconv.ParseInt(pos[0], 10, 64)
		if err != nil || n <= 0 {
			fmt.Fprintln(c.stderr, "jk: a run is a build number (from `jk history`), not '"+pos[0]+"'")
			return args.ExitUsage
		}
		build = n
	}
	member, _ := inv.Value("member")
	step, _ := inv.Value("step")
	var r protocol.ExplainResult
	d, con, code, ok := c.opsCall(ctx, inv, "Explain", "build/explain", func(dir string) any {
		return protocol.ExplainParams{Dir: dir, Build: build, Member: member, Step: step, All: inv.IsSet("all")}
	}, &r)
	defer con.Close()
	if !ok {
		return code
	}
	if d.Machine {
		p := output.NewPrinter(c.stdout)
		for _, s := range r.Steps {
			_ = p.EmitObject("explain-step", s)
		}
		_ = p.Emit("explain", output.F("build", r.Build), output.F("verb", r.Verb), output.F("counts", r.Counts), output.F("note", r.Note))
		return tui.ExitOK
	}
	t := con.OutTheme()
	head := fmt.Sprintf("Run %d (%s): %d ran, %d from the cache", r.Build, r.Verb, r.Counts["ran"]+r.Counts["failed"], r.Counts["cached"])
	con.Out(tui.Chip(t, tui.IconMenu, tui.Work, "Explain", head))
	for _, s := range r.Steps {
		label := s.Step
		if s.Member != "" && s.Member != "." && !strings.HasPrefix(s.Step, s.Member) {
			label = s.Member + ": " + s.Step
		}
		con.Out(t.Bright(label) + "  " + t.Dim(s.Status) + "  " + s.Reason)
		for _, ch := range s.Changes {
			switch {
			case ch.Was == "":
				con.Out("    + " + ch.Name + " " + t.Dim(ch.Now))
			case ch.Now == "":
				con.Out("    - " + ch.Name + " " + t.Dim(ch.Was))
			default:
				con.Out("    ~ " + ch.Name + " " + t.Dim(ch.Was+" → "+ch.Now))
			}
		}
		if s.More > 0 {
			con.Out(t.Dim(fmt.Sprintf("    … %d more", s.More)))
		}
	}
	if len(r.Steps) == 0 {
		con.Out("Every step was a cache hit (-A lists them).")
	}
	return tui.ExitOK
}

// ---- selective and affected ----

func (c *client) selectiveCommand() *args.Command {
	since := args.Value("<REV>", "The revision the change is measured from (main, HEAD~1, a commit); default what is uncommitted", "--since", "--affected-since")
	files := args.Value("<FILE>", "These changed files instead of asking version control", "--files").SplitOn(",")
	resolve := &args.Command{
		Name: "resolve", Help: "Print the members (and tests) the change reaches", OutputFormats: machineFormats,
		Options: []args.Opt{since, files, args.Flag("List the affected tests too", "-t", "--tests")}, Run: c.cmdSelectiveResolve,
	}
	run := &args.Command{
		Name: "run", Help: "Build or test only what the change reaches (selective run test|build)", OutputFormats: machineFormats,
		Params:  []args.Param{{Name: "verb", Help: "build or test (default test)", Arity: args.ZeroOrOne, Choices: []string{"build", "test"}}},
		Options: []args.Opt{since, files, args.Flag("Run only the affected tests the code graph names (test)", "--tests")},
		Run:     c.cmdSelectiveRun,
	}
	return &args.Command{
		Name: "selective", Aliases: []string{"affected"}, Help: "What a change reaches: its members, their dependents and the tests",
		Subcommands: []*args.Command{resolve, run}, Default: resolve,
	}
}

func (c *client) affected(ctx context.Context, inv *args.Invocation) (protocol.AffectedResult, output.Decision, *tui.Console, int, bool) {
	since, _ := inv.Value("since")
	var r protocol.AffectedResult
	d, con, code, ok := c.opsCall(ctx, inv, "Selective", "build/affected", func(dir string) any {
		return protocol.AffectedParams{Dir: dir, Since: since, Files: inv.Values("files")}
	}, &r)
	return r, d, con, code, ok
}

func (c *client) cmdSelectiveResolve(ctx context.Context, inv *args.Invocation) int {
	r, d, con, code, ok := c.affected(ctx, inv)
	defer con.Close()
	if !ok {
		return code
	}
	if d.Machine {
		_ = output.NewPrinter(c.stdout).EmitObject("affected", r)
		return tui.ExitOK
	}
	if len(r.Members) == 0 {
		con.Out("(no members selected)")
	}
	for _, m := range r.Members {
		line := m.Member
		if m.Via != "" {
			line += "  " + con.OutTheme().Dim("(through "+m.Via+")")
		}
		con.Out(line)
	}
	if inv.IsSet("tests") {
		for _, t := range r.Tests {
			con.Out("test " + t.Member + " " + t.Container + "  " + con.OutTheme().Dim(fmt.Sprintf("%s, %d hops", t.File, t.Hops)))
		}
		if r.Note != "" {
			con.Out(con.OutTheme().Dim(r.Note))
		}
	}
	return tui.ExitOK
}

// cmdSelectiveRun builds or tests the members the change reaches, as `jk <verb> -m <members>`;
// with --tests a test run selects the affected tests the graph names.
func (c *client) cmdSelectiveRun(ctx context.Context, inv *args.Invocation) int {
	r, _, con, code, ok := c.affected(ctx, inv)
	if !ok {
		con.Close()
		return code
	}
	verb := "test"
	if pos := inv.Positionals(); len(pos) == 1 {
		verb = pos[0]
	}
	if len(r.Members) == 0 {
		con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, "Selective", "The change reaches no member: nothing to "+verb))
		con.Close()
		return tui.ExitOK
	}
	var ids []string
	for _, m := range r.Members {
		ids = append(ids, m.Member)
	}
	con.Out(con.OutTheme().Dim(fmt.Sprintf("%s: %s", verb, strings.Join(ids, ", "))))
	con.Close()
	argv := []string{verb, "-m", strings.Join(ids, ",")}
	if verb == "test" && inv.IsSet("tests") {
		if len(r.Tests) == 0 {
			fmt.Fprintln(c.stdout, "No affected tests: nothing to test")
			return tui.ExitOK
		}
		var sel []string
		for _, t := range r.Tests {
			sel = append(sel, t.Container)
		}
		argv = append(argv, "-S", strings.Join(sel, ","))
	}
	if dir, ok := inv.Value("dir"); ok && dir != "" {
		argv = append([]string{"-C", dir}, argv...)
	}
	for _, g := range []string{"offline", "force", "verbose", "quiet", "agent", "no-progress", "no-ansi"} {
		if inv.IsSet(g) {
			argv = append([]string{"--" + g}, argv...)
		}
	}
	if o, ok := inv.Value("output"); ok {
		argv = append([]string{"-O", o}, argv...)
	}
	return c.run(ctx, argv)
}
