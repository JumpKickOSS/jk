package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/quarantine"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// recordRun writes one settled run into the journal through a Recorder, as the daemon would: a
// compile step and a test step with one case (an outcome for each attempt), then job-finished.
func recordRun(t *testing.T, j *journal.Journal, ws, dir string, job int64, status protocol.JobStatus, caseMs int64, outcomes ...protocol.TestOutcome) int64 {
	t.Helper()
	rec, err := j.Begin(journal.Meta{Workspace: ws, Dir: dir, Verb: "test", Trigger: "cli", Origin: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	app := func(step string) protocol.StepRef { return protocol.StepRef{Member: "app", Step: step} }
	evs := []protocol.JobEvent{
		&protocol.JobStarted{Verb: "test", Dir: dir},
		&protocol.Plan{Members: []protocol.PlanMember{{Member: "app", Name: "app", Steps: []protocol.PlanStep{
			{Step: "compile", Kind: "test:compile", Stage: "compile"}, {Step: "test", Kind: "test:run", Stage: "test"}}}}},
		&protocol.StepStarted{StepRef: app("compile"), Kind: "test:compile"},
		&protocol.StepFinished{StepRef: app("compile"), Status: "succeeded", DurationMs: 2000},
		&protocol.StepStarted{StepRef: app("test"), Kind: "test:run"},
	}
	for i, o := range outcomes {
		evs = append(evs, &protocol.TestCase{StepRef: app("test"), Result: protocol.TestResult{
			Test: protocol.TestID{Container: []string{"app.MainTest"}, Case: "adds()"}, Outcome: o, DurationMs: caseMs, Attempt: i + 1}})
	}
	evs = append(evs,
		&protocol.StepFinished{StepRef: app("test"), Status: "succeeded", DurationMs: 3000},
		&protocol.JobFinished{Outcome: protocol.JobOutcome{Job: job, Status: status, ExitCode: protocol.ExitFor(status), DurationMs: 5000}})
	for i, e := range evs {
		protocol.Stamp(e, job, int64(i+1))
		e.Header().T = int64(i * 100)
		rec.Consume(e)
	}
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}
	return rec.BuildNumber()
}

type historyEnv struct {
	h  *harness
	ws string
}

// newHistoryEnv serves a daemon over a journal holding, in workspace ws, runs 1..4 (the test case
// passes, fails, fails and passes when run again, fails: flaky), and in another workspace one run.
func newHistoryEnv(t *testing.T) historyEnv {
	t.Helper()
	root := t.TempDir()
	j, err := journal.Open(filepath.Join(root, "journal"), journal.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(root, "ws") // as the journal names a workspace: in the host's separators
	other := filepath.Join(root, "other")
	pass, fail := protocol.TestPassed, protocol.TestFailed
	for i, o := range [][]protocol.TestOutcome{{pass}, {fail}, {fail, pass}, {fail}} {
		status := protocol.JobSucceeded
		if o[len(o)-1] == fail {
			status = protocol.JobFailed
		}
		recordRun(t, j, ws, filepath.Join(ws, "app"), int64(10+i), status, 1500, o...)
		time.Sleep(2 * time.Millisecond) // distinct begun instants
	}
	recordRun(t, j, other, other, 20, protocol.JobSucceeded, 1500, protocol.TestPassed)
	hist := JournalHistory{J: j, Root: func(dir string) (string, error) {
		dir = filepath.Clean(dir)
		for _, r := range []string{ws, other} {
			if dir == r || strings.HasPrefix(dir, r+string(filepath.Separator)) {
				return r, nil
			}
		}
		return "", errors.New("no workspace contains it")
	}}
	return historyEnv{h: startDaemon(t, func(c *Config) { c.History = hist }), ws: ws}
}

// callErr calls method and returns the rpc error code, or 0.
func callErr(t *testing.T, c *client, method string, params any) rpc.Code {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
	defer cancel()
	var out json.RawMessage
	err := c.conn.Call(ctx, method, params, &out)
	if err == nil {
		return 0
	}
	var re *rpc.Error
	if !errors.As(err, &re) {
		t.Fatalf("%s: %v", method, err)
	}
	return re.Code
}

func TestHistoryList(t *testing.T) {
	e := newHistoryEnv(t)
	c := e.h.dial()
	all := call[protocol.HistoryListResult](t, c, "history/list", protocol.HistoryListParams{})
	if len(all.Runs) != 5 || all.Runs[0].Workspace == e.ws || all.Runs[0].Job != 20 {
		t.Fatalf("all runs, newest first: %+v", all.Runs)
	}
	if all.Runs[1].DetailsPath == "" || all.Runs[1].ResultsPath == "" {
		t.Errorf("paths missing: %+v", all.Runs[1])
	}

	tests := []struct {
		name   string
		params protocol.HistoryListParams
		builds []int64 // of workspace e.ws, newest first; nil with other set
		other  bool
		n      int
	}{
		{"dir inside the workspace", protocol.HistoryListParams{Dir: "/ws/app"}, []int64{4, 3, 2, 1}, false, 4},
		{"failed only", protocol.HistoryListParams{Dir: "/ws", Failed: true}, []int64{4, 2}, false, 2},
		{"status", protocol.HistoryListParams{Dir: "/ws", Status: protocol.JobSucceeded}, []int64{3, 1}, false, 2},
		{"verb with no match", protocol.HistoryListParams{Verb: "publish"}, nil, false, 0},
		{"trigger", protocol.HistoryListParams{Trigger: "cli", Limit: 2}, nil, true, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := tt.params
			if p.Dir != "" {
				p.Dir = e.ws + strings.TrimPrefix(p.Dir, "/ws")
			}
			got := call[protocol.HistoryListResult](t, c, "history/list", p)
			if len(got.Runs) != tt.n {
				t.Fatalf("%d runs: %+v", len(got.Runs), got.Runs)
			}
			if tt.builds != nil {
				for i, r := range got.Runs {
					if r.BuildNumber != tt.builds[i] || r.Workspace != e.ws {
						t.Errorf("run %d: %+v", i, r)
					}
				}
			}
		})
	}

	t.Run("pages", func(t *testing.T) {
		var seen []int64
		cursor := ""
		for pages := 0; pages < 10; pages++ {
			got := call[protocol.HistoryListResult](t, c, "history/list", protocol.HistoryListParams{Limit: 2, Cursor: cursor})
			for _, r := range got.Runs {
				seen = append(seen, r.Job)
			}
			if cursor = got.Next; cursor == "" {
				break
			}
		}
		if !reflect.DeepEqual(seen, []int64{20, 13, 12, 11, 10}) {
			t.Errorf("paged jobs %v", seen)
		}
	})
	t.Run("dir outside every workspace", func(t *testing.T) {
		if code := callErr(t, c, "history/list", protocol.HistoryListParams{Dir: "/nowhere"}); code != rpc.CodeRequestFailed {
			t.Errorf("code %d", code)
		}
	})
}

func TestHistoryGetAndDetails(t *testing.T) {
	e := newHistoryEnv(t)
	c := e.h.dial()
	byDir := call[protocol.RunRecord](t, c, "history/get", protocol.HistoryGetParams{Dir: e.ws + "/app", Build: 2})
	if byDir.Workspace != e.ws || byDir.BuildNumber != 2 || byDir.State != protocol.RunFinished || byDir.Status != protocol.JobFailed ||
		byDir.Tests == nil || byDir.Tests.Failed != 1 ||
		len(byDir.Members) != 1 || len(byDir.Members[0].Steps) != 2 || byDir.Members[0].Steps[0].DurationMs != 2000 {
		t.Fatalf("record: %+v", byDir)
	}
	byJob := call[protocol.RunRecord](t, c, "history/get", protocol.HistoryGetParams{Job: 12})
	if byJob.BuildNumber != 3 || byJob.Workspace != e.ws {
		t.Errorf("by job: %+v", byJob)
	}

	for _, tt := range []struct {
		name   string
		method string
		params any
		code   rpc.Code
	}{
		{"unknown build", "history/get", protocol.HistoryGetParams{Dir: e.ws, Build: 99}, rpc.CodeUnknownJob},
		{"unknown job", "history/get", protocol.HistoryGetParams{Job: 999}, rpc.CodeUnknownJob},
		{"neither locator", "history/get", protocol.HistoryGetParams{}, rpc.CodeInvalidParams},
		{"dir without build", "history/get", protocol.HistoryGetParams{Dir: e.ws}, rpc.CodeInvalidParams},
		{"both locators", "history/get", protocol.HistoryGetParams{Dir: e.ws, Build: 1, Job: 10}, rpc.CodeInvalidParams},
		{"details of an unknown run", "history/details", protocol.HistoryDetailsParams{Dir: e.ws, Build: 99}, rpc.CodeUnknownJob},
		{"details dir outside", "history/details", protocol.HistoryDetailsParams{Dir: "/nowhere", Build: 1}, rpc.CodeRequestFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if code := callErr(t, c, tt.method, tt.params); code != tt.code {
				t.Errorf("code %d, want %d", code, tt.code)
			}
		})
	}

	def := call[protocol.HistoryDetailsResult](t, c, "history/details", protocol.HistoryDetailsParams{Job: 10})
	if def.Count != 2 || len(def.Events) != 2 || strings.Join(def.Types, ",") != "diagnostic,step-finished" || def.Path == "" {
		t.Errorf("default details: %+v", def)
	}
	for _, raw := range def.Events {
		if ev, err := protocol.DecodeJobEvent(raw); err != nil || ev.EventType() != protocol.EvStepFinished {
			t.Errorf("event %s: %v", raw, err)
		}
	}
	all := call[protocol.HistoryDetailsResult](t, c, "history/details", protocol.HistoryDetailsParams{Dir: e.ws, Build: 1, Types: []string{"*"}, Tail: 3})
	// Every event of the run but its passed case (tests.jsonl holds that).
	if all.Count < 7 || len(all.Events) != 3 || !all.Truncated || all.Next != 3 {
		t.Errorf("tail 3 of everything: count %d, %d events, truncated %v, next %d", all.Count, len(all.Events), all.Truncated, all.Next)
	}
	older := call[protocol.HistoryDetailsResult](t, c, "history/details", protocol.HistoryDetailsParams{Dir: e.ws, Build: 1, Types: []string{"*"}, Tail: 3, Next: all.Next})
	if len(older.Events) != 3 || string(older.Events[len(older.Events)-1]) == string(all.Events[0]) {
		t.Errorf("older page: %d events", len(older.Events))
	}
}

func TestHistoryLast(t *testing.T) {
	e := newHistoryEnv(t)
	c := e.h.dial()
	for _, tt := range []struct {
		name  string
		p     protocol.HistoryLastParams
		build int64 // 0: no run
	}{
		{"newest", protocol.HistoryLastParams{Dir: e.ws + "/app"}, 4},
		{"newest success", protocol.HistoryLastParams{Dir: e.ws, Status: protocol.JobSucceeded}, 3},
		{"newest failure", protocol.HistoryLastParams{Dir: e.ws, Failed: true}, 4},
		{"no match", protocol.HistoryLastParams{Dir: e.ws, Verb: "publish"}, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := call[protocol.HistoryLastResult](t, c, "history/last", tt.p)
			switch {
			case tt.build == 0 && got.Run != nil:
				t.Errorf("want no run, got %+v", got.Run)
			case tt.build != 0 && (got.Run == nil || got.Run.BuildNumber != tt.build):
				t.Errorf("run %+v, want build %d", got.Run, tt.build)
			}
		})
	}
	if code := callErr(t, c, "history/last", protocol.HistoryLastParams{}); code != rpc.CodeInvalidParams {
		t.Errorf("no dir: code %d", code)
	}
}

func TestHistoryTestAndStepRankings(t *testing.T) {
	e := newHistoryEnv(t)
	c := e.h.dial()

	flaky := call[protocol.TestsFlakyResult](t, c, "tests/flaky", protocol.TestsFlakyParams{Dir: e.ws + "/app"})
	if len(flaky.Tests) != 1 || flaky.Tests[0].History != "PFRF" || flaky.Tests[0].Flips != 3 || flaky.Tests[0].Test.Case != "adds()" || flaky.Tests[0].Member != "app" {
		t.Errorf("flaky: %+v", flaky.Tests)
	}
	if got := call[protocol.TestsFlakyResult](t, c, "tests/flaky", protocol.TestsFlakyParams{Dir: e.ws, Member: "lib"}); len(got.Tests) != 0 {
		t.Errorf("flaky for another member: %+v", got.Tests)
	}

	slow := call[protocol.TestsSlowestResult](t, c, "tests/slowest", protocol.TestsSlowestParams{Dir: e.ws})
	if len(slow.Tests) != 1 || slow.Tests[0].MedianMs != 1500 || slow.Tests[0].Samples != 4 {
		t.Errorf("slowest tests: %+v", slow.Tests)
	}
	if got := call[protocol.TestsSlowestResult](t, c, "tests/slowest", protocol.TestsSlowestParams{Dir: e.ws, MinMs: 2000}); len(got.Tests) != 0 {
		t.Errorf("minMs not applied: %+v", got.Tests)
	}

	steps := call[protocol.StepsSlowestResult](t, c, "steps/slowest", protocol.StepsSlowestParams{Dir: e.ws})
	if len(steps.Steps) != 2 || steps.Steps[0].Step != "test" || steps.Steps[0].MedianMs != 3000 || steps.Steps[1].Step != "compile" || steps.Steps[1].Kind != "test:compile" {
		t.Errorf("slowest steps: %+v", steps.Steps)
	}
	if got := call[protocol.StepsSlowestResult](t, c, "steps/slowest", protocol.StepsSlowestParams{Dir: e.ws, Limit: 1}); len(got.Steps) != 1 {
		t.Errorf("limit: %+v", got.Steps)
	}
	for _, m := range []string{"tests/flaky", "tests/slowest", "steps/slowest"} {
		if code := callErr(t, c, m, map[string]any{}); code != rpc.CodeInvalidParams {
			t.Errorf("%s without dir: code %d", m, code)
		}
		if code := callErr(t, c, m, map[string]any{"dir": "/nowhere"}); code != rpc.CodeRequestFailed {
			t.Errorf("%s outside a workspace: code %d", m, code)
		}
	}
}

// A class whose name holds a secret is recorded under the masked name, and quarantined by hand under its
// own: it is one test in the answer, with its history, and each name finds and releases it.
func TestAQuarantinedNameThatIsMasked(t *testing.T) {
	root := t.TempDir()
	j, err := journal.Open(filepath.Join(root, "journal"), journal.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(root, "ws")
	rec, err := j.Begin(journal.Meta{Workspace: ws, Dir: ws, Verb: "test", Trigger: "cli", Origin: "c1"})
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range []protocol.JobEvent{
		&protocol.JobStarted{Verb: "test", Dir: ws},
		&protocol.TestContainer{StepRef: protocol.StepRef{Member: "app", Step: "test"}, Result: protocol.TestContainerResult{Container: []string{"app.MainTest"}, Tests: 1, PassedOnRerun: true}},
		&protocol.JobFinished{Outcome: protocol.JobOutcome{Job: 1, Status: protocol.JobSucceeded}},
	} {
		rec.Consume(protocol.Stamp(e, 1, int64(i+1)))
	}
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}
	h := JournalHistory{J: j, Shown: func(string) quarantine.Shown {
		return func(name string) string { return strings.ReplaceAll(name, "Real", "Main") }
	}}
	if _, err := quarantine.Add(ws, "app", "app.RealTest", "by hand", time.Now()); err != nil {
		t.Fatal(err)
	}
	res, err := h.TestsFlaky(t.Context(), protocol.TestsFlakyParams{Dir: ws, Test: "app.RealTest"})
	if err != nil || res.Test != "app.MainTest" || len(res.Quarantine) != 1 || res.Quarantine[0].Container != "app.MainTest" || res.Quarantine[0].History != "R" {
		t.Errorf("%+v %v", res, err)
	}
	if out, err := h.TestsQuarantine(t.Context(), protocol.TestsQuarantineParams{Dir: ws, Action: "release", Test: "app.MainTest"}); err != nil || len(out.Entries) != 1 {
		t.Errorf("released %+v %v", out, err)
	}
	if hs := j.OutermostHistories(ws, "app.MainTest"); len(hs) != 1 || hs[0].History != "R|" {
		t.Errorf("the history is not marked released: %+v", hs)
	}
}

func TestHistoryUnsupported(t *testing.T) {
	methods := []string{"history/list", "history/get", "history/details", "history/last", "tests/flaky", "tests/slowest", "steps/slowest"}
	t.Run("no history", func(t *testing.T) {
		c := startDaemon(t, nil).dial()
		for _, m := range methods {
			if code := callErr(t, c, m, map[string]any{"dir": "/w", "build": 1}); code != rpc.CodeUnsupported {
				t.Errorf("%s: code %d", m, code)
			}
		}
	})
	t.Run("probe", func(t *testing.T) {
		e := newHistoryEnv(t)
		c := e.h.dial(func(o *transport.DialOptions) { o.Purpose = protocol.PurposeProbe })
		for _, m := range methods {
			if code := callErr(t, c, m, map[string]any{"dir": e.ws, "build": 1}); code != rpc.CodeUnsupported {
				t.Errorf("%s: code %d", m, code)
			}
		}
	})
}

// The wire types follow the journal's JSON field for field; a field added to one and not the other
// is caught here (JournalHistory copies through JSON).
func TestHistoryWireTypesMatchJournal(t *testing.T) {
	names := func(rt reflect.Type) map[string]bool {
		out := map[string]bool{}
		var walk func(rt reflect.Type)
		walk = func(rt reflect.Type) {
			for i := 0; i < rt.NumField(); i++ {
				f := rt.Field(i)
				name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				if name == "-" || name == "" {
					continue
				}
				out[name] = true
			}
		}
		walk(rt)
		return out
	}
	for _, tt := range []struct {
		journal, wire any
		wireOnly      []string
	}{
		{journal.Record{}, protocol.RunRecord{}, nil},
		{journal.Summary{}, protocol.RunSummary{}, []string{"detailsPath", "resultsPath"}},
		{journal.PhaseRecord{}, protocol.PhaseRecord{}, nil},
		{journal.MemberRecord{}, protocol.MemberRecord{}, nil},
		{journal.StepRecord{}, protocol.StepRecord{}, nil},
		{journal.DiagRecord{}, protocol.DiagRecord{}, nil},
		{journal.TestTotals{}, protocol.TestTotals{}, nil},
		{journal.Owner{}, protocol.RunOwner{}, nil},
		{journal.DetailsPage{}, protocol.HistoryDetailsResult{}, nil},
		{journal.FlakyTest{}, protocol.FlakyTest{}, nil},
		{journal.SlowTest{}, protocol.SlowTest{}, nil},
		{journal.SlowStep{}, protocol.SlowStep{}, nil},
	} {
		jt, wt := reflect.TypeOf(tt.journal), reflect.TypeOf(tt.wire)
		want := names(jt)
		for _, n := range tt.wireOnly {
			want[n] = true
		}
		if got := names(wt); !reflect.DeepEqual(got, want) {
			t.Errorf("%s vs %s: journal+extra %v, wire %v", jt.Name(), wt.Name(), want, got)
		}
	}
}

// Records name a workspace by its real path, so the runs under a directory are found through a link too.
func TestHistoryUnderALink(t *testing.T) {
	root := osfile.RealPath(t.TempDir())
	j, err := journal.Open(filepath.Join(root, "journal"), journal.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ws, link := filepath.Join(root, "ws"), filepath.Join(root, "link")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(ws, link); err != nil {
		t.Skip(err)
	}
	recordRun(t, j, ws, ws, 1, protocol.JobSucceeded, 1500, protocol.TestPassed)
	for _, under := range []string{ws, link} {
		page, err := JournalHistory{J: j}.HistoryList(t.Context(), protocol.HistoryListParams{Under: under})
		if err != nil || len(page.Runs) != 1 {
			t.Errorf("under %s: %d runs, %v; want 1", under, len(page.Runs), err)
		}
	}
}
