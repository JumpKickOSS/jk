package journal

import (
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/protocol"
)

// TestStepPhasesReachAgents: the record keeps what the parts of an installer's step took, its
// label stays its command's, and the results file and the verdict say each in a line: a restore
// that no tool ran.
func TestStepPhasesReachAgents(t *testing.T) {
	r := record(protocol.JobSucceeded, nil, nil)
	a := newAccumulator(r)
	web, docs := protocol.StepRef{Member: "web", Step: "x:install"}, protocol.StepRef{Member: "docs", Step: "x:install"}
	for _, e := range []protocol.JobEvent{
		&protocol.Plan{Members: []protocol.PlanMember{{Member: "web", Steps: []protocol.PlanStep{{Step: "x:install", Label: "npm ci"}}}}},
		&protocol.StepStarted{StepRef: web, Kind: "x:install"},
		&protocol.StepLabel{StepRef: web, Phase: protocol.PhaseSave, Text: "saving 18175 files to cache"},
		&protocol.StepFinished{StepRef: web, Status: "succeeded", DurationMs: 9000, Phases: []protocol.StepPhase{
			{Phase: protocol.PhaseRun, DurationMs: 8400}, {Phase: protocol.PhaseSave, DurationMs: 600, Files: 18175, Bytes: 235 << 20}}},
		&protocol.StepFinished{StepRef: docs, Status: "cached", Restored: true, Phases: []protocol.StepPhase{
			{Phase: protocol.PhaseRestore, DurationMs: 1300, Files: 1, Bytes: 1 << 20}}},
	} {
		a.apply(e, 0)
	}
	s := r.Members[0].Steps[0]
	if s.Label != "npm ci" || len(s.Phases) != 2 || s.Phases[1].Files != 18175 {
		t.Errorf("the record's step is %+v", s)
	}
	saved := "web x:install: its tool ran 8.4s; jk kept 18175 files (235.0 MiB) in 600ms"
	restored := "docs x:install: jk restored 1 file (1.0 MiB) from its cache in 1.3s; its tool did not run"
	mustContain(t, render(r, nil), "- "+saved, "- "+restored)
	mustContain(t, AgentVerdict(r, nil, callform.CLI), "note: "+saved+"\n", "note: "+restored+"\n")
}
