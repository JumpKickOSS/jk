package tools

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/mcp"
)

// Answer budgets of the journal tools.
const (
	// maxDiagnostics is the most problems one diagnostics answer lists.
	maxDiagnostics = 200
	// detailsTail is the events a details answer returns by default, and
	// detailsMaxTail the most; detailsBytes the hard budget of their bytes.
	detailsTail    = 80
	detailsMaxTail = 400
	detailsBytes   = 24_000
	// historyLimit is the runs a history page holds by default; historyMax the most.
	historyLimit = 10
	historyMax   = 200
)

const diagnosticsDescription = "Every problem with source lines; file= for one file."

func (s *Set) diagnosticsTool() mcp.Tool {
	spec := mcp.Spec{Name: "diagnostics", Description: diagnosticsDescription, ReadOnly: true,
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("file", mcp.String()),
			mcp.P("limit", mcp.Integer()),
			mcp.P("dir", mcp.String()),
			mcp.P("id", mcp.String()),
		})}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if s.b.Journal == nil {
			return mcp.ErrorText(unavailable("diagnostics") + "\n"), nil
		}
		id := strings.TrimSpace(c.Str("id"))
		if id == "" {
			id = IDLatest
		}
		run, ok, err := s.b.Journal.Find(ctx, c.Dir(), id)
		if err != nil {
			return failed(err)
		}
		if !ok {
			return mcp.Text("0 diagnostics\n"), nil
		}
		file := strings.TrimSpace(c.Str("file"))
		limit := maxDiagnostics
		if file != "" {
			limit = c.Count("limit", 20, 1, maxDiagnostics)
		}
		text, err := s.b.Journal.Diagnostics(ctx, run, file, limit)
		if err != nil {
			return failed(err)
		}
		if strings.TrimSpace(text) == "" {
			text = "0 diagnostics\n"
		}
		return mcp.Text(withNewline(text)), nil
	}}
}

func (s *Set) detailsTool() mcp.Tool {
	spec := mcp.Spec{Name: "details", ReadOnly: true,
		Description: "Budgeted tail of a run's details.jsonl transcript (default: last-fail, diagnostic + step-finished, 80 events). Same facts as CLI `jk results -d`. Resource: jk://runs/latest/details.",
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("id", mcp.String("last-fail (default) or history id")),
			mcp.P("tail", mcp.Integer("Max events (default 80, max 400)")),
			mcp.P("types", mcp.Strings("Event types (default diagnostic, step-finished)")),
			mcp.P("next", mcp.Integer("Cursor from a prior truncated call")),
			mcp.P("dir", mcp.String(checkoutFilter)),
		})}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if s.b.Journal == nil {
			return mcp.ErrorText(unavailable("details") + "\n"), nil
		}
		id := strings.TrimSpace(c.Str("id"))
		if id == "" {
			id = IDLastFail
		}
		run, ok, err := s.b.Journal.Find(ctx, c.Dir(), id)
		if err != nil {
			return failed(err)
		}
		q := DetailsQuery{Types: c.List("types"), Tail: c.Count("tail", detailsTail, 1, detailsMaxTail),
			Next: c.Count("next", 0, 0, 1<<30), MaxBytes: detailsBytes}
		fields := s.detailsFields(ctx, run, ok, q)
		truncated, _ := fields.Get("truncatedTail")
		next, _ := fields.Get("nextCursor")
		out := mcp.Object{}
		for _, m := range fields {
			if m.Key != "truncatedTail" && m.Key != "nextCursor" {
				out = append(out, m)
			}
		}
		runID, _ := fields.Get("run")
		env := mcp.Envelope("details", out, truncated == true, next, "build's verdict is the high-level report; this is the raw transcript")
		return mcp.Structured(env, fmt.Sprintf("details %v", orEmpty(runID))), nil
	}}
}

// detailsFields is a page of a run's transcript as details answers it:
// run, jid, path, types, count, events, and truncatedTail / nextCursor.
func (s *Set) detailsFields(ctx context.Context, run Run, ok bool, q DetailsQuery) mcp.Object {
	if !ok {
		return mcp.Obj("error", "no matching run (nothing failed, or pass id=<history id>)")
	}
	f := mcp.Obj("run", run.ID())
	if run.Job > 0 {
		f = f.With("jid", run.Job)
	}
	if q.Tail == 0 {
		q.Tail, q.MaxBytes = detailsTail, detailsBytes
	}
	page, err := s.b.Journal.Details(ctx, run, q)
	if err != nil {
		return f.With("error", fmt.Sprintf("no details.jsonl for run %s: %v", run.ID(), err))
	}
	f = f.With("path", page.Path).With("types", page.Types).With("count", page.Count).With("events", nonNilRaw(page.Events))
	f = f.With("truncatedTail", page.Truncated)
	if page.Truncated {
		f = f.With("nextCursor", page.Next)
	}
	return f
}

func (s *Set) historyTool() mcp.Tool {
	spec := mcp.Spec{Name: "history", ReadOnly: true,
		Description: "Recent runs as summaries (id, success, failed members, diagnostic count). Filters: dir, success, kind, limit, next. details and diagnostics read one run in depth.",
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("limit", mcp.Integer("Max rows (default 10, max 200)")),
			mcp.P("next", mcp.Integer("Skip this many matching rows (from prior next)")),
			mcp.P("dir", mcp.String("Filter to this checkout (default: bound dir)")),
			mcp.P("kind", mcp.String("build | test | lock | …")),
			mcp.P("success", mcp.Boolean("Only successful or only failed runs")),
		})}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if s.b.Journal == nil {
			return mcp.ErrorText(unavailable("history") + "\n"), nil
		}
		limit := c.Count("limit", historyLimit, 1, historyMax)
		skip := c.Count("next", 0, 0, 1<<30)
		runs, more, err := s.b.Journal.List(ctx, RunQuery{Dir: c.Dir(), Kind: c.Str("kind"), Success: c.Tri("success"),
			Skip: skip, Limit: limit})
		if err != nil {
			return failed(err)
		}
		records := make([]mcp.Object, 0, len(runs))
		for _, r := range runs {
			records = append(records, summarize(r))
		}
		var next any
		hint, summary := "", fmt.Sprintf("%d runs", len(runs))
		if more {
			next = skip + len(runs)
			hint = fmt.Sprintf("history next=%d", next)
			summary += ", more with next"
		}
		env := mcp.Envelope("history", mcp.Obj("records", records, "count", len(runs)), more, next, hint)
		return mcp.Structured(env, summary), nil
	}}
}

// summarize is a run as history lists it: no blobs.
func summarize(r Run) mcp.Object {
	o := mcp.Obj("id", r.ID(), "buildNumber", r.BuildNumber, "kind", r.Kind)
	if r.Job > 0 {
		o = o.With("jid", r.Job)
	}
	failed := r.FailedMembers
	if failed == nil {
		failed = []string{}
	}
	return o.With("success", r.Success()).With("status", r.Status).With("exitCode", r.ExitCode).
		With("millis", r.DurationMs).With("dir", r.Dir).With("failedMembers", failed).
		With("diagnosticCount", r.Errors).With("counts", r.Tests)
}

func (s *Set) flakyTool() mcp.Tool {
	actions := []string{"list", "show"}
	if s.b.Journal != nil {
		actions = s.b.Journal.FlakyActions()
	}
	quarantine := slices.Contains(actions, "issue")
	props := []mcp.Prop{
		mcp.P("action", mcp.String(strings.Join(actions, " | ")+" (default list)")),
		mcp.P("test", mcp.String("show"+map[bool]string{true: " / issue / release", false: ""}[quarantine]+": the test container, qualified or its short name")),
	}
	description := "Flaky tests with their recent history (runs, reruns, pass/fail flips); show narrows to one test."
	if quarantine {
		description = "Flaky and quarantined tests with their history; issue tracks one under an issue in any ticket system; release takes one out of quarantine."
		props = append(props,
			mcp.P("issue", mcp.String("issue: the issue's id (PROJ-88), or its URL when that is all you give")),
			mcp.P("url", mcp.String("issue: the issue's URL, after its id")))
	}
	props = append(props, mcp.P("dir", mcp.String("The project (default: bound dir)")))
	spec := mcp.Spec{Name: "flaky", ReadOnly: !quarantine, Description: description, Input: mcp.ObjectOf(props)}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if s.b.Journal == nil {
			return mcp.ErrorText(unavailable("flaky") + "\n"), nil
		}
		action := c.Action("list")
		dir, err := c.RequiredDir()
		if err != nil {
			return mcp.Result{}, err
		}
		test := c.Str("test")
		if test == "" {
			test = c.Str("class")
		}
		var data map[string]any
		switch {
		case !slices.Contains(actions, action):
			data = map[string]any{"error": "unknown action `" + action + "`: " + strings.Join(actions, ", ")}
		case action != "list" && strings.TrimSpace(test) == "":
			data = map[string]any{"error": action + " requires test"}
		case action == "issue" && strings.TrimSpace(c.Str("issue")) == "":
			data = map[string]any{"error": "issue requires issue: an id or a URL"}
		default:
			data, err = s.b.Journal.Flaky(ctx, FlakyRequest{Dir: dir, Action: action, Test: test, Issue: c.Str("issue"), URL: c.Str("url")})
			if err != nil {
				data = map[string]any{"error": err.Error()}
			}
		}
		return mcp.Structured(mcp.Envelope("flaky", objectOf(data), false, nil, ""), actionSummary("flaky", action, data)), nil
	}}
}

// slowestLimit is the rows a slowest answer holds by default; slowestMax the most.
const (
	slowestLimit = 10
	slowestMax   = 100
)

func (s *Set) slowestTool() mcp.Tool {
	spec := mcp.Spec{Name: "slowest", ReadOnly: true,
		Description: "The slowest tests (or steps=true: build steps) by the median of their recent runs, with the last run's time.",
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("steps", mcp.Boolean("Rank build steps, not tests")),
			mcp.P("containers", mcp.Boolean("Rank test containers, not cases")),
			mcp.P("member", mcp.String()),
			mcp.P("limit", mcp.Integer("Max rows (default 10, max 100)")),
			mcp.P("dir", mcp.String()),
		})}
	return &tool{spec, func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		if s.b.Journal == nil {
			return mcp.ErrorText(unavailable("slowest") + "\n"), nil
		}
		dir, err := c.RequiredDir()
		if err != nil {
			return mcp.Result{}, err
		}
		q := SlowestQuery{Dir: dir, Steps: c.Flag("steps"), Containers: c.Flag("containers"), Member: c.Str("member"),
			Limit: c.Count("limit", slowestLimit, 1, slowestMax)}
		data, err := s.b.Journal.Slowest(ctx, q)
		if err != nil {
			data = map[string]any{"error": err.Error()}
		}
		summary := "slowest"
		if rows, ok := data["rows"]; ok {
			summary = fmt.Sprintf("slowest %d", lenOf(rows))
		} else if e, ok := data["error"]; ok {
			summary = fmt.Sprintf("slowest: %v", e)
		}
		return mcp.Structured(mcp.Envelope("slowest", objectOf(data), false, nil, ""), summary), nil
	}}
}

// objectOf is a map as an Object with sorted keys.
func objectOf(m map[string]any) mcp.Object {
	o := mcp.Object{}
	for _, k := range sortedKeys(m) {
		o = o.With(k, m[k])
	}
	return o
}

// actionSummary is an extended tool's one-line summary.
func actionSummary(tool, action string, data map[string]any) string {
	if e, ok := data["error"]; ok && e != nil && e != "" {
		return fmt.Sprintf("%s %s: %v", tool, action, e)
	}
	return tool + " " + action
}

func orEmpty(v any) any {
	if v == nil {
		return ""
	}
	return v
}

func nonNilRaw[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
