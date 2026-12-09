package main

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// jk stats: what the cache saved over a period, from the journal. A cached step is priced at the
// median wall of the same step's runs that did the work in the runs read (a step seen only as a
// hit is not priced); the period is --since (12h, 7d, 2w, 2026-11-01, all; default 7d). Agent
// actions (tokens, refactorings, guard stops) are not journaled here, so not counted.

const statsMaxRuns = 500

func (c *client) statsCommand() *args.Command {
	return &args.Command{
		Name: "stats", Help: "What the cache saved: runs, steps restored, build time avoided", OutputFormats: machineFormats,
		Options: []args.Opt{args.Value("<WHEN>", "The period: 12h, 7d, 2w, a date (2026-11-01) or all (default 7d)", "--since")},
		Run:     c.cmdStats,
	}
}

// parseSince is the start of the period, in Unix ms (0: all).
func parseSince(v string, now time.Time) (int64, string, error) {
	v = strings.TrimSpace(v)
	switch v {
	case "":
		v = "7d"
	case "all":
		return 0, "ever", nil
	}
	if t, err := time.ParseInLocation("2006-01-02", v, time.Local); err == nil {
		return t.UnixMilli(), "since " + v, nil
	}
	if len(v) >= 2 {
		n, err := strconv.Atoi(v[:len(v)-1])
		if err == nil && n > 0 {
			unit := map[byte]time.Duration{'h': time.Hour, 'd': 24 * time.Hour, 'w': 7 * 24 * time.Hour}[v[len(v)-1]]
			if unit > 0 {
				return now.Add(-time.Duration(n) * unit).UnixMilli(), "in the last " + v, nil
			}
		}
	}
	return 0, "", fmt.Errorf("--since takes 12h, 7d, 2w, a date (2026-11-01) or all, not %q", v)
}

type projectStats struct {
	Project       string `json:"project"`
	Runs          int    `json:"runs"`
	Succeeded     int    `json:"succeeded"`
	Failed        int    `json:"failed"`
	UpToDate      int    `json:"upToDate"`
	Steps         int    `json:"steps"`
	CachedSteps   int    `json:"cachedSteps"`
	AvoidedMs     int64  `json:"avoidedMs"`
	WallMs        int64  `json:"wallMs"`
	Tests         int    `json:"tests"`
	CachedUnpaced int    `json:"cachedUnpriced,omitempty"`
}

// statsPricing says how the time a cached step saved is reckoned.
const statsPricing = "cached steps are priced at the median wall of their uncached runs"

func (c *client) cmdStats(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	v, _ := inv.Value("since")
	since, period, err := parseSince(v, c.clock()())
	if err != nil {
		con.Fail("Stats", err.Error())
		return args.ExitUsage
	}
	var runs []protocol.RunRecord
	err = c.withJournal(ctx, func(j journalAPI) error {
		cursor := ""
		var heads []protocol.RunSummary
		for len(heads) < statsMaxRuns {
			page, err := j.HistoryList(ctx, protocol.HistoryListParams{Since: since, Limit: 200, Cursor: cursor})
			if err != nil {
				return err
			}
			heads = append(heads, page.Runs...)
			if page.Next == "" {
				break
			}
			cursor = page.Next
		}
		for _, h := range heads {
			rec, err := j.HistoryGet(ctx, protocol.HistoryGetParams{Dir: h.Workspace, Build: h.BuildNumber})
			if err == nil {
				runs = append(runs, rec)
			}
		}
		return nil
	})
	if err != nil {
		return c.fail(con, "Stats", journalError("history/list", err))
	}
	// The median wall of each step when it did the work.
	walls := map[string][]int64{}
	for _, r := range runs {
		for _, m := range r.Members {
			for _, s := range m.Steps {
				if s.Status == "succeeded" && s.DurationMs > 0 {
					k := r.Workspace + "\x00" + m.Member + "\x00" + s.Step
					walls[k] = append(walls[k], s.DurationMs)
				}
			}
		}
	}
	median := func(xs []int64) int64 {
		s := slices.Clone(xs)
		slices.Sort(s)
		return s[len(s)/2]
	}
	by := map[string]*projectStats{}
	var total projectStats
	for _, r := range runs {
		p := by[r.Workspace]
		if p == nil {
			p = &projectStats{Project: r.Workspace}
			by[r.Workspace] = p
		}
		for _, acc := range []*projectStats{p, &total} {
			acc.Runs++
			acc.WallMs += r.DurationMs
			switch r.Status {
			case protocol.JobSucceeded:
				acc.Succeeded++
			case protocol.JobFailed:
				acc.Failed++
			}
			if r.Noop != "" {
				acc.UpToDate++
			}
			if r.Tests != nil {
				acc.Tests += r.Tests.Total
			}
		}
		for _, m := range r.Members {
			for _, s := range m.Steps {
				cached := s.Status == "cached"
				var avoided int64
				priced := false
				if xs := walls[r.Workspace+"\x00"+m.Member+"\x00"+s.Step]; cached && len(xs) > 0 {
					avoided, priced = median(xs), true
				}
				for _, acc := range []*projectStats{p, &total} {
					acc.Steps++
					if cached {
						acc.CachedSteps++
						acc.AvoidedMs += avoided
						if !priced {
							acc.CachedUnpaced++
						}
					}
				}
			}
		}
	}
	rows := make([]*projectStats, 0, len(by))
	for _, p := range by {
		rows = append(rows, p)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].AvoidedMs > rows[j].AvoidedMs })
	if d.Machine {
		pr := output.NewPrinter(c.stdout)
		for _, p := range rows {
			_ = pr.EmitObject("stats-project", p)
		}
		total.Project = ""
		_ = pr.EmitObject("stats", total)
		return tui.ExitOK
	}
	t := con.OutTheme()
	if total.Runs == 0 {
		con.Out(tui.Chip(t, tui.IconMenu, tui.Work, "Stats", "Nothing saved "+period+": no runs"))
		return tui.ExitOK
	}
	pct := func(a, b int) string {
		if b == 0 {
			return "0%"
		}
		return strconv.Itoa(a*100/b) + "%"
	}
	tb := tui.NewTable("Saved "+period, "", "")
	tb.Columns[1].Align = tui.AlignRight
	tb.Row("Build time avoided (estimated)", tui.SlowDuration(total.AvoidedMs))
	tb.Row("Steps served from the cache", fmt.Sprintf("%d of %d (%s)", total.CachedSteps, total.Steps, pct(total.CachedSteps, total.Steps)))
	tb.Row("Runs up to date", fmt.Sprintf("%d of %d", total.UpToDate, total.Runs))
	tb.Row("Runs succeeded / failed", fmt.Sprintf("%d / %d", total.Succeeded, total.Failed))
	tb.Row("Time spent building", tui.SlowDuration(total.WallMs))
	tb.Row("Tests run", strconv.Itoa(total.Tests))
	lines := tb.Lines(t)
	if len(rows) > 1 {
		pt := tui.NewTable("By project", "Project", "Runs", "Cached steps", "Avoided")
		pt.Columns[1].Align, pt.Columns[2].Align, pt.Columns[3].Align = tui.AlignRight, tui.AlignRight, tui.AlignRight
		for _, p := range rows {
			pt.Row(filepath.Base(p.Project), strconv.Itoa(p.Runs), strconv.Itoa(p.CachedSteps), tui.SlowDuration(p.AvoidedMs))
		}
		lines = append(lines, pt.Lines(t)...)
	}
	con.Out(lines...)
	con.Hint(statsPricing)
	if total.CachedUnpaced > 0 {
		con.Hint(fmt.Sprintf("%d cached steps never ran uncached in these runs: not priced", total.CachedUnpaced))
	}
	if len(runs) >= statsMaxRuns {
		con.Hint(fmt.Sprintf("only the newest %d runs were read", statsMaxRuns))
	}
	return tui.ExitOK
}
