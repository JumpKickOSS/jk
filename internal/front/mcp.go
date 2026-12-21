package front

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/pipeline"
	"jumpkick.build/jk/internal/quarantine"
	"jumpkick.build/jk/internal/refactor"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// mcpBackends is internal/mcp/tools' Backends over the daemon and the pipeline. Deps is the
// pipeline's deps/* family (each member's pack answers); Apps is the run tool's (apps.go); Ops the
// housekeeping tools' (ops.go);
// Refactor is internal/refactor (rename and delete; move, pull_up and extract_interface answer that
// they are not available); the decision queue is the one the dashboard answers.
func (f *Front) mcpBackends() tools.Backends {
	m := &mcpBackends{f: f}
	b := tools.Backends{Jobs: m, Daemon: m, Projects: m, Config: m, Decisions: f.queue, AllowImport: f.cfg.Settings.Agent.Import}
	if f.agents != nil {
		b.Skills = tools.WithPackPages(tools.DefaultSkills{}, packPages(f.agents.loaded()))
	}
	if f.graphs != nil {
		b.Graphs = f.graphs
	}
	if f.cfg.Pipeline != nil {
		b.Journal = m
		b.Toolchains = m
		if dp, ok := f.cfg.Pipeline.(depsPipeline); ok {
			b.Deps = mcpDeps{dp}
		}
		if ops, ok := f.cfg.Pipeline.(daemon.OpsService); ok {
			b.Ops = mcpOps{m, ops}
		}
		if slices.Contains(pipeline.Verbs(), "run") {
			if f.apps == nil {
				f.apps = newApps(m)
			}
			b.Apps = f.apps
		}
		if lp, ok := f.cfg.Pipeline.(lifecyclePipeline); ok {
			b.Lifecycle = mcpLifecycle{p: lp, agents: f.agents}
		}
		if ip, ok := f.cfg.Pipeline.(idePipeline); ok {
			b.Ide = mcpIde{p: ip, version: f.cfg.Daemon.Version()}
		}
	}
	if f.graphs != nil && f.cfg.Pipeline != nil {
		var testKinds, checkKinds func() []string
		if sk, ok := f.cfg.Pipeline.(interface{ StageKinds(string) []string }); ok {
			testKinds = func() []string { return sk.StageKinds("test") }
			checkKinds = func() []string { return sk.StageKinds("check") }
		}
		checkSteps := checkStepsOf(f.cfg.Pipeline)
		b.Signatures = f.signaturesAt
		b.Refactor = refactor.New(refactor.Config{Graphs: f.graphs.svc, Jobs: m, Journal: m, StateDir: f.cfg.StateDir, TestKinds: testKinds, CheckSteps: checkSteps, CheckKinds: checkKinds, Logger: f.log, NoBuild: f.graphs.tests.noBuild,
			TestDeadline: f.cfg.Settings.Agent.CheckLimit})
	}
	return b
}

type mcpBackends struct{ f *Front }

var (
	_ tools.Jobs       = (*mcpBackends)(nil)
	_ tools.Journal    = (*mcpBackends)(nil)
	_ tools.Daemon     = (*mcpBackends)(nil)
	_ tools.Projects   = (*mcpBackends)(nil)
	_ tools.Config     = (*mcpBackends)(nil)
	_ tools.Toolchains = (*mcpBackends)(nil)
)

func (m *mcpBackends) d() *daemon.Daemon   { return m.f.cfg.Daemon }
func (m *mcpBackends) j() *journal.Journal { return m.f.cfg.Pipeline.Journal() }

// ---- jobs ----

// mcpVerbs are the job kinds the build tool may start: the pipeline's, but run (it starts the
// program in a terminal the agent does not have).
// Nor publish, which only the publish tool starts (a dry run unless it says upload), nor
// uninstall, which only jk release --undo sends.
var mcpVerbs = slices.DeleteFunc(pipeline.Verbs(), func(v string) bool { return v == "run" || v == "publish" || v == "uninstall" })

// Outward is tools.Outward: an upload, an install, an image; [agent] confirm-outward = false turns
// the decision off.
func (m *mcpBackends) Outward(spec tools.JobSpec) bool {
	return m.f.cfg.Settings.Agent.outward(spec.Kind, spec.Publish == nil || !spec.Publish.Upload)
}

var _ tools.Outward = (*mcpBackends)(nil)

// Publishes is tools.Publishes: the pipeline plans publish jobs.
func (m *mcpBackends) Publishes() bool { return slices.Contains(pipeline.Verbs(), "publish") }

// JobKinds is tools.Jobs: test first, the build tool's default.
func (m *mcpBackends) JobKinds() []string {
	out := []string{"test"}
	for _, v := range mcpVerbs {
		if v != "test" {
			out = append(out, v)
		}
	}
	return out
}

func (m *mcpBackends) Submit(_ context.Context, spec tools.JobSpec) (int64, error) {
	if spec.Kind == "publish" && spec.Publish == nil {
		return 0, tools.Invalid("kind=publish is the publish tool's: call publish(dir=…) for a dry run, upload=true to send")
	}
	if !slices.Contains(mcpVerbs, spec.Kind) && (spec.Kind != "publish" || !m.Publishes()) {
		return 0, tools.Invalid(fmt.Sprintf("kind=%s is not available in this jkd (it runs %s)", spec.Kind, strings.Join(mcpVerbs, ", ")))
	}
	if spec.Dir == "" {
		return 0, tools.Invalid("no project: pass dir, or bind the session")
	}
	if err := m.groupRoot(spec); err != nil {
		return 0, err
	}
	p, err := jobParams(spec)
	if err != nil {
		return 0, err
	}
	// The same job already running, in the same environment: its id, so a second build waits on it.
	for _, j := range m.d().LiveJobs() {
		if j.Verb == p.Verb && j.Dir == p.Dir && sameRequest(j.Request.Build, p.Build) && maps.Equal(j.Request.Env, p.Env) {
			return j.ID, nil
		}
	}
	j, err := m.d().Submit(p)
	if err != nil {
		var re *rpc.Error
		if errors.As(err, &re) && re.Code == rpc.CodeInvalidParams {
			return 0, tools.Invalid(re.Message)
		}
		return 0, err
	}
	m.f.push.noteSession(j.ID, spec.Session)
	return j.ID, nil
}

// jobParams is the job the daemon runs for spec, or the refusal of a field it would ignore.
func jobParams(spec tools.JobSpec) (protocol.SubmitParams, error) {
	if err := unservedJobFields(spec); err != nil {
		return protocol.SubmitParams{}, err
	}
	req := &protocol.BuildRequest{Members: spec.Members, SkipTests: spec.SkipTests, SkipKinds: spec.SkipKinds, MembersOnly: spec.MembersOnly, Check: spec.Check, Workers: spec.Workers,
		Tests: testSelection(spec), FreshenLock: spec.Freshen || len(spec.Update) > 0, Update: spec.Update}
	if spec.Publish != nil {
		req.Publish = &protocol.PublishRequest{DryRun: !spec.Publish.Upload}
	}
	trigger := "mcp"
	if spec.Own {
		trigger = protocol.TriggerJkd
	}
	return protocol.SubmitParams{Origin: "mcp", Verb: spec.Kind, Dir: spec.Dir, Build: req, Env: agentEnv(spec.Env), Trigger: trigger, Detach: true}, nil
}

// groupRoot refuses a job whose directory is a group root ([workspaces]): a job runs one
// workspace, and the tools give one verdict, so the agent names the member to run. The refusal
// lists the members the root's selection runs and those it leaves out, with why.
func (m *mcpBackends) groupRoot(spec tools.JobSpec) error {
	if !workspace.DeclaresGroup(osfile.RealPath(spec.Dir)) {
		return nil
	}
	ops, ok := m.f.cfg.Pipeline.(daemon.OpsService)
	if !ok {
		return tools.Invalid(fmt.Sprintf("%s is a group root ([workspaces]): call %s with dir set to one of its members", spec.Dir, spec.Kind))
	}
	g, err := ops.Group(context.Background(), protocol.GroupParams{Dir: spec.Dir})
	if err != nil {
		return tools.Invalid(fmt.Sprintf("%s is a group root ([workspaces]) whose members cannot be listed: %v", spec.Dir, err))
	}
	var dirs, left []string
	for _, x := range g.Run {
		dirs = append(dirs, x.Dir)
	}
	for _, x := range g.Skipped {
		left = append(left, x.Path+" ("+x.ExcludedBecause+")")
	}
	msg := fmt.Sprintf("%s is a group root ([workspaces]): a %s job runs one workspace. Call it again with dir set to a member: %s",
		spec.Dir, spec.Kind, strings.Join(dirs, ", "))
	if len(dirs) == 0 {
		msg = fmt.Sprintf("%s is a group root ([workspaces]) whose selection runs no member", spec.Dir)
	}
	if len(left) > 0 {
		msg += "; excluded: " + strings.Join(left, ", ")
	}
	return tools.Invalid(msg)
}

// agentEnv is the environment a job an MCP call starts runs in: the one its client sent (jk mcp
// sends the agent's, so build() is the build jk build from the agent's shell is), without the
// signing passphrase, so a publish an agent starts signs nothing; nil (jkd's minimal environment)
// when the client sent none.
func agentEnv(env map[string]string) map[string]string {
	if env == nil {
		return nil
	}
	out := make(map[string]string, len(env))
	for k, v := range env {
		if !secrets.PublishOnly(k) {
			out[k] = v
		}
	}
	return out
}

func sameRequest(a, b *protocol.BuildRequest) bool {
	if a == nil || b == nil {
		return a == b
	}
	if !slices.Equal(a.Members, b.Members) || a.SkipTests != b.SkipTests || !slices.Equal(a.SkipKinds, b.SkipKinds) || a.MembersOnly != b.MembersOnly || a.Workers != b.Workers || a.Check != b.Check || a.FreshenLock != b.FreshenLock ||
		!slices.Equal(a.Update, b.Update) || (a.Publish == nil) != (b.Publish == nil) || (a.Publish != nil && *a.Publish != *b.Publish) ||
		(a.Tests == nil) != (b.Tests == nil) {
		return false
	}
	return a.Tests == nil || (slices.Equal(a.Tests.Containers, b.Tests.Containers) && slices.Equal(a.Tests.Cases, b.Tests.Cases) &&
		slices.Equal(a.Tests.Suites, b.Tests.Suites) && slices.Equal(a.Tests.IncludeTags, b.Tests.IncludeTags) &&
		slices.Equal(a.Tests.ExcludeTags, b.Tests.ExcludeTags))
}

// Wait returns once the job settled and its record is written.
func (m *mcpBackends) Wait(ctx context.Context, id int64) error {
	j := m.d().Job(id)
	if j == nil {
		if m.f.cfg.Pipeline != nil {
			if s, ok := m.j().FindJob(id); ok && s.State != journal.StateRunning {
				return nil
			}
		}
		return tools.ErrUnknownJob
	}
	select {
	case <-j.Done():
	case <-ctx.Done():
		return ctx.Err()
	}
	// The record is closed just after the job settles.
	if m.f.cfg.Pipeline != nil && j.Recorded() != nil {
		for i := 0; i < 200; i++ {
			if s, ok := m.j().FindJob(id); ok && s.State != journal.StateRunning {
				break
			}
			select {
			case <-time.After(10 * time.Millisecond):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	return nil
}

func (m *mcpBackends) Progress(id int64) (tools.JobProgress, bool) {
	verb, step, pct, held, heldMs, total, need, free, ok := m.f.jobs.progress(id)
	if !ok {
		j := m.d().Job(id)
		if j == nil {
			return tools.JobProgress{}, false
		}
		if _, settled := j.Outcome(); settled {
			return tools.JobProgress{}, false
		}
		return tools.JobProgress{Kind: j.Verb, Percent: pct}, true
	}
	return tools.JobProgress{Kind: verb, Step: step, Percent: pct, Held: held, HeldMs: heldMs, TotalHeldMs: total, NeedBytes: need, FreeBytes: free}, true
}

func (m *mcpBackends) Cancel(_ context.Context, id int64) (bool, error) {
	r, err := m.d().Cancel(protocol.CancelParams{Job: id})
	return r.Cancelled, err
}

func (m *mcpBackends) CancelDir(_ context.Context, dir string) (int, error) {
	r, err := m.d().Cancel(protocol.CancelParams{Dir: dir})
	return len(r.Jobs), err
}

func (m *mcpBackends) Live() []tools.JobRow {
	var out []tools.JobRow
	for _, j := range m.d().LiveJobs() {
		s := j.Summary()
		out = append(out, tools.JobRow{Job: j.ID, Kind: j.Verb, Dir: j.Dir, State: string(s.State), SinceMs: s.Since})
	}
	return out
}

// ---- journal ----

func runStatus(s journal.Summary) string {
	switch {
	case s.State == journal.StateRunning:
		return "running"
	case s.State == journal.StateIncomplete:
		return "incomplete"
	}
	return string(s.Status)
}

// run is a summary as the tools take it; the failed members' names come from the record.
func (m *mcpBackends) run(s journal.Summary) tools.Run {
	r := tools.Run{Workspace: s.Workspace, BuildNumber: s.BuildNumber, Job: s.Job, Kind: s.Verb, Dir: s.Dir,
		Status: runStatus(s), ExitCode: s.ExitCode, DurationMs: s.DurationMs, BegunAt: s.BegunAt, Errors: s.Errors,
		Session: s.Session, Noop: s.Noop, FailedMembers: []string{}}
	if s.Tests != nil {
		r.Tests = &tools.TestTotals{Total: s.Tests.Total, Passed: s.Tests.Passed, Failed: s.Tests.Failed, Skipped: s.Tests.Skipped}
	}
	if s.FailedMembers > 0 {
		if rec, err := m.j().Get(s.Workspace, s.BuildNumber); err == nil {
			for _, mr := range rec.Members {
				if mr.Status == "failed" {
					r.FailedMembers = append(r.FailedMembers, mr.Member)
				}
			}
		}
	}
	return r
}

func (m *mcpBackends) FindJob(_ context.Context, id int64) (tools.Run, bool, error) {
	s, ok := m.j().FindJob(id)
	if !ok || s.State == journal.StateRunning {
		return tools.Run{}, false, nil
	}
	r := m.run(*s)
	if rec, err := m.j().Get(s.Workspace, s.BuildNumber); err == nil {
		r.Ran = ranKinds(rec)
		r.Findings = findingsOf(rec, s.Workspace)
	}
	return r, true, nil
}

// findingsOf is rec's errors and warnings that name a file, once each, the file absolute (a
// relative one is the workspace root's, ws).
func findingsOf(rec *journal.Record, ws string) []tools.Finding {
	var out []tools.Finding
	for _, d := range rec.Diagnostics {
		loc := d.Diagnostic.Location
		if loc == nil || loc.File == "" || d.Diagnostic.Severity != protocol.SeverityError && d.Diagnostic.Severity != protocol.SeverityWarning {
			continue
		}
		file := loc.File
		if !filepath.IsAbs(file) && ws != "" {
			file = filepath.Join(ws, filepath.FromSlash(file))
		}
		msg, _, _ := strings.Cut(strings.TrimSpace(d.Diagnostic.Message), "\n")
		f := tools.Finding{File: file, Line: loc.Line, Message: strings.TrimSpace(msg)}
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

// checkStepsOf is the refactoring's CheckSteps from a pipeline that says which check kinds a
// workspace's full check plans that a build may skip; nil from one that does not.
func checkStepsOf(p any) func(dir string) map[string]string {
	cs, ok := p.(interface {
		CheckSteps(string) map[string]string
	})
	if !ok {
		return nil
	}
	return cs.CheckSteps
}

// ranKinds is the kinds of rec's steps that ran (passed or failed) or were satisfied from the
// cache, once each.
func ranKinds(rec *journal.Record) []string {
	var out []string
	for _, mr := range rec.Members {
		for _, st := range mr.Steps {
			if (st.Status == "succeeded" || st.Status == "cached" || st.Status == "failed") && st.Kind != "" && !slices.Contains(out, st.Kind) {
				out = append(out, st.Kind)
			}
		}
	}
	return out
}

func (m *mcpBackends) workspace(dir string) (string, error) {
	if dir == "" {
		return "", nil
	}
	ws, err := m.f.cfg.Pipeline.Root(dir)
	if err != nil {
		return "", tools.Invalid(fmt.Sprintf("%s: %v", dir, err))
	}
	return ws, nil
}

func (m *mcpBackends) Find(_ context.Context, dir, id string) (tools.Run, bool, error) {
	ws, err := m.workspace(dir)
	if err != nil {
		return tools.Run{}, false, err
	}
	f := journal.Filter{Workspace: ws, Limit: 1}
	switch id {
	case tools.IDLatest, "":
	case tools.IDLastFail:
		f.Failed = true
	default:
		n, err := strconv.ParseInt(strings.TrimPrefix(id, "#"), 10, 64)
		if err != nil || n <= 0 {
			return tools.Run{}, false, tools.Invalid("id is a build number, latest or last-fail, not " + strconv.Quote(id))
		}
		if ws == "" {
			return tools.Run{}, false, tools.Invalid("a build number needs a project: pass dir, or bind the session")
		}
		rec, err := m.j().Get(ws, n)
		if err != nil {
			return tools.Run{}, false, nil
		}
		page := m.j().List(journal.Filter{Workspace: ws, Limit: 500})
		for _, s := range page.Runs {
			if s.BuildNumber == rec.BuildNumber {
				return m.run(s), true, nil
			}
		}
		return tools.Run{}, false, nil
	}
	// Settled runs only: a running record has no verdict yet.
	for _, s := range m.j().List(journal.Filter{Workspace: ws, Failed: f.Failed, Limit: 20}).Runs {
		if s.State != journal.StateRunning {
			return m.run(s), true, nil
		}
	}
	return tools.Run{}, false, nil
}

func (m *mcpBackends) List(_ context.Context, q tools.RunQuery) ([]tools.Run, bool, error) {
	ws, err := m.workspace(q.Dir)
	if err != nil {
		return nil, false, err
	}
	f := journal.Filter{Workspace: ws, Verb: q.Kind, Limit: q.Skip + q.Limit + 1}
	if q.Success != nil {
		if *q.Success {
			f.Status = protocol.JobSucceeded
		} else {
			f.Failed = true
		}
	}
	page := m.j().List(f)
	runs := page.Runs
	if q.Skip >= len(runs) {
		return nil, false, nil
	}
	runs = runs[q.Skip:]
	more := len(runs) > q.Limit || page.Next != ""
	if len(runs) > q.Limit {
		runs = runs[:q.Limit]
	}
	out := make([]tools.Run, 0, len(runs))
	for _, s := range runs {
		out = append(out, m.run(s))
	}
	return out, more, nil
}

func (m *mcpBackends) records(r tools.Run) (*journal.Record, *journal.TestReport, error) {
	rec, err := m.j().Get(r.Workspace, r.BuildNumber)
	if err != nil {
		return nil, nil, fmt.Errorf("build %d is not in the journal: %w", r.BuildNumber, err)
	}
	tr, _ := m.j().Tests(r.Workspace, r.BuildNumber)
	return rec, tr, nil
}

func (m *mcpBackends) Verdict(ctx context.Context, r tools.Run) (string, error) {
	rec, tr, err := m.records(r)
	if err != nil {
		return "", err
	}
	text := journal.AgentVerdict(rec, tr, callform.Of(ctx))
	if m.f.push != nil {
		text += m.f.push.forRun(rec, nil, callform.Of(ctx)) // the build's environment is not journaled
	}
	return text, nil
}

// FailedTests names a failed run's failed tests as a rerun of only them takes them, or, where no
// test failed, its failed members (a refactoring compares two attempts' failures by them).
func (m *mcpBackends) FailedTests(_ context.Context, r tools.Run) ([]string, error) {
	rec, tr, err := m.records(r)
	if err != nil {
		return nil, err
	}
	rr := journal.Rerun(rec, tr)
	if rr == nil {
		return nil, nil
	}
	if len(rr.Tests) > 0 {
		return rr.Tests, nil
	}
	return rr.Failed, nil
}

func (m *mcpBackends) Diagnostics(_ context.Context, r tools.Run, file string, limit int) (string, error) {
	rec, tr, err := m.records(r)
	if err != nil {
		return "", err
	}
	return journal.AgentProblems(rec, tr, file, limit), nil
}

func (m *mcpBackends) Details(_ context.Context, r tools.Run, q tools.DetailsQuery) (tools.DetailsPage, error) {
	p, err := m.j().Details(r.Workspace, r.BuildNumber, journal.DetailsQuery{Types: q.Types, Tail: q.Tail, Next: q.Next, MaxBytes: q.MaxBytes})
	if err != nil {
		return tools.DetailsPage{}, err
	}
	return tools.DetailsPage{Path: p.Path, Types: p.Types, Count: p.Count, Events: p.Events, Truncated: p.Truncated, Next: p.Next}, nil
}

func (m *mcpBackends) Flaky(ctx context.Context, req tools.FlakyRequest) (map[string]any, error) {
	ws, err := m.workspace(req.Dir)
	if err != nil {
		return nil, err
	}
	if ws == "" {
		return nil, tools.Invalid("flaky needs a project: pass dir, or bind the session")
	}
	h := daemon.JournalHistory{J: m.j()}
	if qp, ok := m.f.cfg.Pipeline.(interface {
		QuarantinePolicy(root string) (quarantine.Policy, error)
	}); ok {
		h.Policy = qp.QuarantinePolicy
	}
	switch req.Action {
	case "", "list", "show":
	case "issue", "release":
		p := protocol.TestsQuarantineParams{Dir: ws, Action: req.Action, Test: req.Test, Issue: req.Issue, IssueURL: req.URL}
		if req.Action == "issue" && req.URL == "" && quarantine.IsURL(req.Issue) {
			p.Issue, p.IssueURL = "", req.Issue
		}
		res, err := h.TestsQuarantine(ctx, p)
		if err != nil {
			return nil, err
		}
		rows := []map[string]any{}
		for _, e := range res.Entries {
			rows = append(rows, quarantineRow(e))
		}
		key := map[string]string{"issue": "tracked", "release": "released"}[req.Action]
		out := map[string]any{key: rows, "count": len(rows)}
		if len(rows) == 0 {
			out["error"] = "not quarantined: " + req.Test
		}
		return out, nil
	default:
		return nil, tools.Invalid("flaky action=" + req.Action + ": list, show, issue, release")
	}
	res, err := h.TestsFlaky(ctx, protocol.TestsFlakyParams{Dir: ws})
	if err != nil {
		return nil, err
	}
	match := func(name string) bool {
		if req.Test == "" {
			return true
		}
		if req.Action == "show" {
			return quarantine.Names(req.Test, name) || strings.Contains(name, req.Test)
		}
		return strings.Contains(name, req.Test)
	}
	held := []map[string]any{}
	for _, e := range res.Quarantine {
		if match(e.Container) {
			held = append(held, quarantineRow(e))
		}
	}
	rows := []map[string]any{}
	for _, t := range res.Tests {
		name := strings.Join(append(append([]string{}, t.Test.Container...), t.Test.Case), ".")
		if !match(name) {
			continue
		}
		rows = append(rows, map[string]any{"member": t.Member, "test": name, "history": t.History, "runs": t.Runs,
			"reruns": t.Reruns, "flips": t.Flips, "lastBuild": t.LastBuild})
	}
	out := map[string]any{"tests": rows, "quarantined": held, "count": len(rows) + len(held)}
	if res.Policy != nil {
		out["flakes"], out["runs"] = res.Policy.Flakes, res.Policy.Runs
	}
	if res.QuarantineError != "" {
		out["quarantineError"] = res.QuarantineError
	}
	return out, nil
}

// quarantineRow is one quarantine entry as the flaky tool answers it (the earlier tool's
// fields: class became the container, module the member).
func quarantineRow(e protocol.QuarantinedTest) map[string]any {
	row := map[string]any{"test": e.Container, "quarantined": true}
	for k, v := range map[string]string{"member": e.Member, "reason": e.Reason, "since": e.Since, "history": e.History} {
		if v != "" {
			row[k] = v
		}
	}
	if e.Runs > 0 {
		row["flakes"], row["runs"] = e.RerunPasses, e.Runs
	}
	if e.Issue != "" || e.IssueURL != "" {
		issue := map[string]string{}
		if e.Issue != "" {
			issue["id"] = e.Issue
		}
		if e.IssueURL != "" {
			issue["url"] = e.IssueURL
		}
		row["issue"] = issue
	}
	return row
}

// ---- daemon, projects, config ----

func (m *mcpBackends) Vitals(context.Context) (map[string]any, error) {
	st := m.d().Status()
	v := map[string]any{
		"pid": st.PID, "version": st.Version, "uptimeMs": time.Now().UnixMilli() - st.StartedAt,
		"rssBytes": st.Memory.RSSBytes, "heapBytes": st.Memory.HeapBytes, "goroutines": runtime.NumGoroutine(),
		"draining": st.Draining,
	}
	if st.Memory.BudgetBytes > 0 {
		v["memoryBudgetBytes"], v["memoryLeasedBytes"] = st.Memory.BudgetBytes, st.Memory.LeasedBytes
	}
	if st.HTTP != nil && st.HTTP.URL != "" {
		v["web"] = st.HTTP.URL
	}
	if g := st.Graphs; g != nil {
		v["graphs"] = g
	}
	return v, nil
}

func (m *mcpBackends) Card(ctx context.Context, dir string) (tools.ProjectCard, error) {
	info, err := m.d().ProjectInfo(ctx, protocol.ProjectInfoParams{Dir: dir})
	if err != nil {
		var re *rpc.Error
		if errors.As(err, &re) {
			return tools.ProjectCard{}, tools.Invalid(re.Message)
		}
		return tools.ProjectCard{}, err
	}
	c := tools.ProjectCard{Dir: info.WorkspaceRoot, Name: info.Name, Version: info.Version}
	for _, mi := range info.Members {
		c.Members = append(c.Members, tools.MemberRow{Dir: mi.Member, Name: mi.Name, Packs: mi.Packs})
	}
	seen := map[string]bool{}
	for _, t := range info.Toolchains {
		if !seen[t.Toolchain] {
			seen[t.Toolchain] = true
			c.Toolchains = append(c.Toolchains, t.Toolchain)
		}
	}
	if len(info.Packs) > 0 {
		c.Packs = map[string]any{}
		for k, v := range info.Packs {
			c.Packs[k] = v
		}
	}
	return c, nil
}

func (m *mcpBackends) EditMembers(context.Context, tools.MemberEdit) (map[string]any, error) {
	return nil, tools.Invalid("editing workspace members is not available in this jkd yet; edit [workspace] members in jk.toml")
}

func (m *mcpBackends) Get(context.Context) (map[string]any, error) {
	return configRows(m.f.cfg.Home), nil
}

func (m *mcpBackends) Set(_ context.Context, key, _ string) (map[string]any, error) {
	return nil, tools.Invalid("config set is not available in this jkd yet; edit " + m.f.cfg.Home + string(os.PathSeparator) + "config.toml ([config] " + key + ")")
}

func (m *mcpBackends) ApplyPreset(_ context.Context, name string) (map[string]any, error) {
	return nil, tools.Invalid("config presets (" + name + ") are not available in this jkd yet")
}

// ---- toolchains ----

func (m *mcpBackends) Kinds() []string { return m.f.cfg.Pipeline.ToolchainKinds() }

func (m *mcpBackends) Do(ctx context.Context, r tools.ToolchainRequest) (map[string]any, error) {
	switch r.Action {
	case "", "list", "which":
	case "install", "uninstall", "pin":
		ops, ok := m.f.cfg.Pipeline.(daemon.OpsService)
		if !ok {
			return nil, tools.Invalid("toolchain action=" + r.Action + " is not available in this jkd")
		}
		if r.Action == "uninstall" && !r.Confirm {
			return map[string]any{"preview": "uninstall " + r.Kind + " " + r.Spec + " from jk's store", "then": "call again with confirm=true"}, nil
		}
		res, err := ops.ToolchainOp(ctx, "toolchains/"+r.Action, protocol.ToolchainsParams{Kind: r.Kind, Request: r.Spec, Dir: r.Dir})
		if err != nil {
			return nil, opsErr(err)
		}
		var rows []map[string]any
		for _, i := range res.Installs {
			rows = append(rows, map[string]any{"token": i.Toolchain, "version": i.Version, "home": i.Home, "managed": i.Managed})
		}
		for _, p := range res.Pins {
			rows = append(rows, map[string]any{"pin": p.Toolchain, "request": p.Request, "exact": p.Exact})
		}
		return map[string]any{"toolchains": rows, "changed": res.Changed, "notes": res.Notes}, nil
	}
	rows, err := m.f.cfg.Pipeline.Toolchains(ctx, r.Kind, r.Action == "which" || r.Action == "list")
	if err != nil {
		return nil, tools.Invalid(err.Error())
	}
	if r.Spec != "" {
		var keep []map[string]any
		for _, t := range rows {
			if strings.Contains(t.Version, r.Spec) || strings.Contains(t.Identity, r.Spec) {
				keep = append(keep, map[string]any{"token": t.Token, "version": t.Version, "home": t.Home, "managed": t.Managed})
			}
		}
		return map[string]any{"toolchains": keep}, nil
	}
	out := make([]map[string]any, 0, len(rows))
	for _, t := range rows {
		out = append(out, map[string]any{"token": t.Token, "version": t.Version, "vendor": t.Vendor, "home": t.Home, "managed": t.Managed, "source": t.Source})
	}
	return map[string]any{"toolchains": out, "kinds": m.Kinds()}, nil
}
