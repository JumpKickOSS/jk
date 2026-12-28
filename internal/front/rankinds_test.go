package front

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"testing"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// A run's Ran is the kinds of its steps that ran (passed or failed) or came from the cache, once
// each, in the record's order: what a refactoring's proof says it ran (and so which check steps it did not).
func TestRanKinds(t *testing.T) {
	for _, tc := range []struct {
		name    string
		members []journal.MemberRecord
		want    []string
	}{
		{"ran and cached, once each", []journal.MemberRecord{
			{Steps: []journal.StepRecord{{Kind: "a:build", Status: "succeeded"}, {Kind: "a:test", Status: "cached"}}},
			{Steps: []journal.StepRecord{{Kind: "a:build", Status: "succeeded"}}}},
			[]string{"a:build", "a:test"}},
		{"skipped and unstarted are not ran; failed is", []journal.MemberRecord{
			{Steps: []journal.StepRecord{{Kind: "a:vet", Status: "skipped"}, {Kind: "a:link", Status: "failed"}, {Kind: "a:x"}, {Status: "succeeded"}}}},
			[]string{"a:link"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ranKinds(&journal.Record{Members: tc.members}); !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

// journalOnly is a pipeline whose journal is all the test reads.
type journalOnly struct {
	packsOnly
	j *journal.Journal
}

func (p *journalOnly) Journal() *journal.Journal { return p.j }

// FindJob's run says which kinds its steps ran, and its located errors and warnings once each,
// their files absolute: a proof reads them to name the check steps its build did not run and the
// findings in the files it edited.
func TestFindJobSaysWhatRan(t *testing.T) {
	ws := t.TempDir()
	j, err := journal.Open(t.TempDir(), journal.Options{})
	if err != nil {
		t.Fatal(err)
	}
	r, err := j.Begin(journal.Meta{Workspace: ws, Verb: "build", LatestResults: "-"})
	if err != nil {
		t.Fatal(err)
	}
	const job = 41
	var seq int64
	add := func(e protocol.JobEvent) {
		seq++
		protocol.Stamp(e, job, seq)
		r.Consume(e)
	}
	add(&protocol.JobStarted{Verb: "build", Dir: ws})
	add(&protocol.Plan{Members: []protocol.PlanMember{{Member: ".", Name: ".", Steps: []protocol.PlanStep{
		{Step: "build", Kind: "a:build", Stage: "compile"}, {Step: "vet", Kind: "a:vet", Stage: "check"}}}}})
	for _, st := range []struct{ step, kind, status string }{{"build", "a:build", "succeeded"}, {"vet", "a:vet", "skipped"}} {
		add(&protocol.StepStarted{StepRef: protocol.StepRef{Member: ".", Step: st.step}, Kind: st.kind})
		add(&protocol.StepFinished{StepRef: protocol.StepRef{Member: ".", Step: st.step}, Status: st.status})
	}
	for _, d := range []protocol.Diagnostic{
		{Severity: protocol.SeverityWarning, Message: "unreachable code\nmore", Location: &protocol.Location{File: "a/a.go", Line: 3}},
		{Severity: protocol.SeverityWarning, Message: "unreachable code\nmore", Location: &protocol.Location{File: "a/a.go", Line: 3}},
		{Severity: protocol.SeverityError, Message: "bad", Location: &protocol.Location{File: filepath.Join(ws, "b.go"), Line: 1}},
		{Severity: protocol.SeverityInfo, Message: "fyi", Location: &protocol.Location{File: "c.go", Line: 1}},
		{Severity: protocol.SeverityWarning, Message: "nowhere"},
	} {
		add(&protocol.DiagnosticEvent{Member: ".", Step: "vet", Diagnostic: d})
	}
	add(&protocol.JobFinished{Outcome: protocol.JobOutcome{Job: job, Status: protocol.JobSucceeded}})
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	m := &mcpBackends{f: &Front{cfg: Config{Pipeline: &journalOnly{j: j}}}}
	run, ok, err := m.FindJob(context.Background(), job)
	if err != nil || !ok {
		t.Fatalf("FindJob: %v %v", ok, err)
	}
	if !slices.Equal(run.Ran, []string{"a:build"}) {
		t.Errorf("ran %v, want [a:build]", run.Ran)
	}
	if want := []tools.Finding{{File: filepath.Join(ws, "a", "a.go"), Line: 3, Message: "unreachable code"}, {File: filepath.Join(ws, "b.go"), Line: 1, Error: true, Message: "bad"}}; !slices.Equal(run.Findings, want) {
		t.Errorf("findings %+v, want %+v", run.Findings, want)
	}
}

// checkPipeline says which kinds a workspace's full check plans that a build may skip: none in /off.
type checkPipeline struct{ packsOnly }

func (checkPipeline) CheckSteps(dir string) map[string]string {
	if dir == "/off" {
		return map[string]string{}
	}
	return map[string]string{"a:vet": "vet"}
}

// The refactoring's CheckSteps are the pipeline's, for the workspace asked, with their labels; a
// pipeline that says none gives none.
func TestCheckStepsOf(t *testing.T) {
	for _, tc := range []struct {
		name string
		p    any
		dir  string
		want map[string]string
	}{
		{"declared", checkPipeline{}, "/w", map[string]string{"a:vet": "vet"}},
		{"turned off in the workspace", checkPipeline{}, "/off", map[string]string{}},
		{"none declared", &packsOnly{}, "/w", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got map[string]string
			if f := checkStepsOf(tc.p); f != nil {
				got = f(tc.dir)
			}
			if (got == nil) != (tc.want == nil) || !maps.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}
