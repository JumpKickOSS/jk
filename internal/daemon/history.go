package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/quarantine"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// HistoryReader answers the history family of the client contract (history/*, tests/flaky,
// tests/slowest, steps/slowest). An unknown run is rpc.CodeUnknownJob; any other failure is
// rpc.CodeRequestFailed. JournalHistory is the journal-backed implementation.
type HistoryReader interface {
	HistoryList(ctx context.Context, p protocol.HistoryListParams) (protocol.HistoryListResult, error)
	HistoryGet(ctx context.Context, p protocol.HistoryGetParams) (protocol.RunRecord, error)
	HistoryDetails(ctx context.Context, p protocol.HistoryDetailsParams) (protocol.HistoryDetailsResult, error)
	HistoryLast(ctx context.Context, p protocol.HistoryLastParams) (protocol.HistoryLastResult, error)
	TestsFlaky(ctx context.Context, p protocol.TestsFlakyParams) (protocol.TestsFlakyResult, error)
	TestsSlowest(ctx context.Context, p protocol.TestsSlowestParams) (protocol.TestsSlowestResult, error)
	StepsSlowest(ctx context.Context, p protocol.StepsSlowestParams) (protocol.StepsSlowestResult, error)
	TestsQuarantine(ctx context.Context, p protocol.TestsQuarantineParams) (protocol.TestsQuarantineResult, error)
}

// JournalHistory serves HistoryReader from a journal. Root maps any directory to the root of the
// workspace containing it; nil means the directory is its own workspace root.
type JournalHistory struct {
	J    *journal.Journal
	Root func(dir string) (string, error)
	// Policy reads a workspace root's [test] quarantine; the default policy when nil.
	Policy func(root string) (quarantine.Policy, error)
	// Shown is how the runs of a workspace root spell a test's name: with what it declares secret masked.
	// Nil: as it is.
	Shown func(root string) quarantine.Shown
}

func (h JournalHistory) shown(root string) quarantine.Shown {
	if h.Shown != nil {
		return h.Shown(root)
	}
	return func(name string) string { return name }
}

var _ HistoryReader = JournalHistory{}

func (h JournalHistory) root(dir string) (string, error) {
	if h.Root == nil {
		return dir, nil
	}
	root, err := h.Root(dir)
	if err != nil {
		return "", rpc.Errorf(rpc.CodeRequestFailed, "%s: %v", dir, err)
	}
	return root, nil
}

// locate resolves a run's workspace and build number from dir+build or from a job id.
func (h JournalHistory) locate(method, dir string, build, job int64) (string, int64, error) {
	switch {
	case job > 0 && dir == "" && build == 0:
		s, ok := h.J.FindJob(job)
		if !ok {
			return "", 0, rpc.Errorf(rpc.CodeUnknownJob, "no recorded run of job %d", job)
		}
		return s.Workspace, s.BuildNumber, nil
	case job == 0 && dir != "" && build > 0:
		ws, err := h.root(dir)
		return ws, build, err
	}
	return "", 0, rpc.Errorf(rpc.CodeInvalidParams, "%s: give dir and build, or job", method)
}

func historyErr(err error, what string) error {
	if errors.Is(err, journal.ErrNotFound) {
		return rpc.Errorf(rpc.CodeUnknownJob, "%s is not in the journal (never recorded, or pruned)", what)
	}
	if errors.Is(err, journal.ErrUnreadable) {
		return rpc.Errorf(rpc.CodeRequestFailed, "%s was recorded by another version of jk, which this one does not read", what)
	}
	return rpc.Errorf(rpc.CodeRequestFailed, "%s: %v", what, err)
}

// via copies v into a T through JSON: the journal's types and the protocol's carry the same tags,
// and a test holds their fields together.
func via[T any](v any) (T, error) {
	var out T
	b, err := json.Marshal(v)
	if err == nil {
		err = json.Unmarshal(b, &out)
	}
	if err != nil {
		return out, rpc.Errorf(rpc.CodeInternalError, "history: %v", err)
	}
	return out, nil
}

func wireSummary(s journal.Summary) protocol.RunSummary {
	out, _ := via[protocol.RunSummary](s)
	out.DetailsPath, out.ResultsPath = s.DetailsPath, s.ResultsPath
	return out
}

func (h JournalHistory) HistoryList(_ context.Context, p protocol.HistoryListParams) (protocol.HistoryListResult, error) {
	f := journal.Filter{
		Verb: p.Verb, Status: p.Status, State: journal.RunState(p.State), Trigger: p.Trigger,
		Session: p.Session, Origin: p.Origin, Since: p.Since, Until: p.Until, Failed: p.Failed,
		SkipNoop: p.SkipNoop, Limit: p.Limit, Cursor: p.Cursor,
	}
	if p.Under != "" {
		f.DirPrefix = osfile.RealPath(p.Under) // records name a workspace by its real path
	}
	if p.Dir != "" {
		ws, err := h.root(p.Dir)
		if err != nil {
			return protocol.HistoryListResult{}, err
		}
		f.Workspace = ws
	}
	page := h.J.List(f)
	out := protocol.HistoryListResult{Next: page.Next, Unread: page.Unread}
	for _, s := range page.Runs {
		out.Runs = append(out.Runs, wireSummary(s))
	}
	return out, nil
}

func (h JournalHistory) HistoryGet(_ context.Context, p protocol.HistoryGetParams) (protocol.RunRecord, error) {
	ws, build, err := h.locate("history/get", p.Dir, p.Build, p.Job)
	if err != nil {
		return protocol.RunRecord{}, err
	}
	rec, err := h.J.Get(ws, build)
	if err != nil {
		return protocol.RunRecord{}, historyErr(err, runName(ws, build))
	}
	return via[protocol.RunRecord](rec)
}

func (h JournalHistory) HistoryDetails(_ context.Context, p protocol.HistoryDetailsParams) (protocol.HistoryDetailsResult, error) {
	ws, build, err := h.locate("history/details", p.Dir, p.Build, p.Job)
	if err != nil {
		return protocol.HistoryDetailsResult{}, err
	}
	page, err := h.J.Details(ws, build, journal.DetailsQuery{Types: p.Types, Tail: p.Tail, Next: p.Next, MaxBytes: p.MaxBytes})
	if err != nil {
		return protocol.HistoryDetailsResult{}, historyErr(err, "the details of "+runName(ws, build))
	}
	return via[protocol.HistoryDetailsResult](page)
}

func (h JournalHistory) HistoryLast(_ context.Context, p protocol.HistoryLastParams) (protocol.HistoryLastResult, error) {
	ws, err := h.root(p.Dir)
	if err != nil {
		return protocol.HistoryLastResult{}, err
	}
	s, ok := h.J.Last(ws, journal.Filter{
		Verb: p.Verb, Status: p.Status, State: journal.RunState(p.State), Trigger: p.Trigger, Session: p.Session,
		Origin: p.Origin, Since: p.Since, Until: p.Until, Failed: p.Failed, SkipNoop: p.SkipNoop,
	})
	unread := h.J.Unread(ws)
	if !ok {
		return protocol.HistoryLastResult{Unread: unread}, nil
	}
	w := wireSummary(*s)
	return protocol.HistoryLastResult{Run: &w, Unread: unread}, nil
}

func (h JournalHistory) TestsFlaky(_ context.Context, p protocol.TestsFlakyParams) (protocol.TestsFlakyResult, error) {
	ws, err := h.root(p.Dir)
	if err != nil {
		return protocol.TestsFlakyResult{}, err
	}
	tests, err := h.J.Flaky(ws, journal.FlakyQuery{Window: p.Window, Member: p.Member, Limit: p.Limit})
	if err != nil {
		return protocol.TestsFlakyResult{}, rpc.Errorf(rpc.CodeRequestFailed, "tests/flaky: %v", err)
	}
	out, err := via[protocol.TestsFlakyResult](struct {
		Tests []journal.FlakyTest `json:"tests,omitempty"`
	}{tests})
	if err != nil {
		return out, err
	}
	shown := h.shown(ws)
	out.Test = shown(p.Test)
	pol := quarantine.DefaultPolicy
	if h.Policy != nil {
		if pol, err = h.Policy(ws); err != nil {
			out.QuarantineError = err.Error()
		}
	}
	out.Policy = &protocol.QuarantinePolicy{Flakes: pol.Flakes, Runs: pol.Runs}
	q, err := quarantine.Read(ws)
	if err != nil {
		out.QuarantineError = err.Error()
		return out, nil
	}
	for _, e := range q.Entries {
		if p.Member != "" && e.Member != "" && e.Member != p.Member {
			continue
		}
		// Under the name its runs are recorded by, which is the one its history has.
		e.Container = shown(e.Container)
		hs := h.J.OutermostHistories(ws, e.Container)
		seen := false
		for _, th := range hs {
			if !e.Holds(th.Member, e.Container) || (p.Member != "" && th.Member != p.Member) {
				continue
			}
			seen = true
			row := quarantinedTest(e)
			row.Member = th.Member
			row.History = th.History
			row.RerunPasses, row.Runs = journal.RerunPasses(th.History, pol.Runs)
			out.Quarantine = append(out.Quarantine, row)
		}
		if !seen {
			out.Quarantine = append(out.Quarantine, quarantinedTest(e))
		}
	}
	return out, nil
}

func quarantinedTest(e quarantine.Entry) protocol.QuarantinedTest {
	return protocol.QuarantinedTest{Container: e.Container, Member: e.Member, Reason: e.Reason, Since: e.Since, Issue: e.Issue, IssueURL: e.IssueURL}
}

// TestsQuarantine tracks a quarantined container under an issue, or releases it: its entries
// leave the quarantine file and its histories are marked released, so the re-run passes before
// count toward no new quarantine.
func (h JournalHistory) TestsQuarantine(_ context.Context, p protocol.TestsQuarantineParams) (protocol.TestsQuarantineResult, error) {
	ws, err := h.root(p.Dir)
	if err != nil {
		return protocol.TestsQuarantineResult{}, err
	}
	var entries []quarantine.Entry
	switch p.Action {
	case "issue":
		given := []string{p.Issue}
		switch {
		case p.Issue != "" && p.IssueURL != "":
			given = []string{p.Issue, p.IssueURL}
		case p.Issue == "":
			given = []string{p.IssueURL}
		}
		id, url, err := quarantine.IssueOf(given)
		if err != nil {
			return protocol.TestsQuarantineResult{}, rpc.Errorf(rpc.CodeInvalidParams, "tests/quarantine: %v", err)
		}
		if entries, err = quarantine.Track(ws, p.Test, id, url, h.shown(ws)); err != nil {
			return protocol.TestsQuarantineResult{}, rpc.Errorf(rpc.CodeRequestFailed, "tests/quarantine: %v", err)
		}
	case "release":
		if entries, err = quarantine.Release(ws, p.Test, h.shown(ws)); err != nil {
			return protocol.TestsQuarantineResult{}, rpc.Errorf(rpc.CodeRequestFailed, "tests/quarantine: %v", err)
		}
		for _, e := range entries {
			if err := h.J.ReleaseTests(ws, e.Member, h.shown(ws)(e.Container)); err != nil {
				return protocol.TestsQuarantineResult{}, rpc.Errorf(rpc.CodeRequestFailed, "tests/quarantine: released, but the history was not marked: %v", err)
			}
		}
	default:
		return protocol.TestsQuarantineResult{}, rpc.Errorf(rpc.CodeInvalidParams, "tests/quarantine: action %q (issue, release)", p.Action)
	}
	var out protocol.TestsQuarantineResult
	for _, e := range entries {
		out.Entries = append(out.Entries, quarantinedTest(e))
	}
	return out, nil
}

func (h JournalHistory) TestsSlowest(_ context.Context, p protocol.TestsSlowestParams) (protocol.TestsSlowestResult, error) {
	ws, err := h.root(p.Dir)
	if err != nil {
		return protocol.TestsSlowestResult{}, err
	}
	tests, err := h.J.SlowestTests(ws, journal.SlowQuery{Member: p.Member, MinMs: p.MinMs, Limit: p.Limit, Containers: p.Containers})
	if err != nil {
		return protocol.TestsSlowestResult{}, rpc.Errorf(rpc.CodeRequestFailed, "tests/slowest: %v", err)
	}
	return via[protocol.TestsSlowestResult](struct {
		Tests []journal.SlowTest `json:"tests,omitempty"`
	}{tests})
}

func (h JournalHistory) StepsSlowest(_ context.Context, p protocol.StepsSlowestParams) (protocol.StepsSlowestResult, error) {
	ws, err := h.root(p.Dir)
	if err != nil {
		return protocol.StepsSlowestResult{}, err
	}
	steps := h.J.SlowestSteps(ws, journal.SlowQuery{Member: p.Member, MinMs: p.MinMs, Limit: p.Limit})
	return via[protocol.StepsSlowestResult](struct {
		Steps []journal.SlowStep `json:"steps,omitempty"`
	}{steps})
}

func runName(ws string, build int64) string { return fmt.Sprintf("build %d of %s", build, ws) }

// history dispatches the history family. Only connect sessions reach it (a probe is refused
// before the switch).
func (s *session) history(ctx context.Context, req *rpc.Request) (any, error) {
	h := s.d.cfg.History
	if h == nil {
		return nil, rpc.Errorf(rpc.CodeUnsupported, "this jkd keeps no history")
	}
	switch req.Method {
	case "history/list":
		return decodeAnd(req, func(p protocol.HistoryListParams) (any, error) { return h.HistoryList(ctx, p) })
	case "history/get":
		return decodeAnd(req, func(p protocol.HistoryGetParams) (any, error) { return h.HistoryGet(ctx, p) })
	case "history/details":
		return decodeAnd(req, func(p protocol.HistoryDetailsParams) (any, error) { return h.HistoryDetails(ctx, p) })
	case "history/last":
		return decodeAnd(req, func(p protocol.HistoryLastParams) (any, error) {
			if p.Dir == "" {
				return nil, rpc.Errorf(rpc.CodeInvalidParams, "history/last: dir is required")
			}
			return h.HistoryLast(ctx, p)
		})
	case "tests/flaky":
		return decodeAnd(req, func(p protocol.TestsFlakyParams) (any, error) {
			if p.Dir == "" {
				return nil, rpc.Errorf(rpc.CodeInvalidParams, "tests/flaky: dir is required")
			}
			return h.TestsFlaky(ctx, p)
		})
	case "tests/quarantine":
		return decodeAnd(req, func(p protocol.TestsQuarantineParams) (any, error) {
			if p.Dir == "" || p.Test == "" {
				return nil, rpc.Errorf(rpc.CodeInvalidParams, "tests/quarantine: dir and test are required")
			}
			return h.TestsQuarantine(ctx, p)
		})
	case "tests/slowest":
		return decodeAnd(req, func(p protocol.TestsSlowestParams) (any, error) {
			if p.Dir == "" {
				return nil, rpc.Errorf(rpc.CodeInvalidParams, "tests/slowest: dir is required")
			}
			return h.TestsSlowest(ctx, p)
		})
	default: // steps/slowest
		return decodeAnd(req, func(p protocol.StepsSlowestParams) (any, error) {
			if p.Dir == "" {
				return nil, rpc.Errorf(rpc.CodeInvalidParams, "steps/slowest: dir is required")
			}
			return h.StepsSlowest(ctx, p)
		})
	}
}

func decodeAnd[P any](req *rpc.Request, f func(P) (any, error)) (any, error) {
	var p P
	if err := req.Decode(&p); err != nil {
		return nil, err
	}
	return f(p)
}
