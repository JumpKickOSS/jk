package tui

import (
	"bytes"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"jumpkick.build/jk/protocol"
)

var installPlan = &protocol.Plan{Weight: 20, Members: []protocol.PlanMember{
	{Member: "web", Name: "web", Weight: 10, Steps: []protocol.PlanStep{{Step: "install", Kind: "x:install", Label: "npm ci --no-audit", Stage: "resolve"}}},
	{Member: "docs", Name: "docs", Weight: 10, Steps: []protocol.PlanStep{{Step: "install", Kind: "x:install", Label: "npm ci --no-audit", Stage: "resolve"}}},
}}

// installEvents are two members' installs at once: web's tool runs and its tree is saved, docs'
// tree is restored meanwhile.
func installEvents() []protocol.JobEvent {
	web, docs := protocol.StepRef{Member: "web", Step: "install"}, protocol.StepRef{Member: "docs", Step: "install"}
	return []protocol.JobEvent{
		&protocol.JobStarted{Origin: "c", Verb: "build", Dir: "/w/shop"},
		installPlan,
		&protocol.Progress{Done: 0, Total: 20},
		&protocol.MemberStarted{Member: "web"},
		&protocol.StepStarted{StepRef: web, Kind: "x:install"},
		&protocol.StepLabel{StepRef: web, Phase: protocol.PhaseRun, Text: "running npm ci"},
		&protocol.MemberStarted{Member: "docs"},
		&protocol.StepLabel{StepRef: docs, Phase: protocol.PhaseRestore, Text: "restoring 42863 files from cache"},
		&protocol.StepFinished{StepRef: docs, Status: "cached", Restored: true, Phases: []protocol.StepPhase{{Phase: protocol.PhaseRestore, DurationMs: 900, Files: 42863}}},
		&protocol.Progress{Done: 10, Total: 20},
		&protocol.MemberFinished{Member: "docs", Status: "succeeded", DurationMs: 900},
		&protocol.StepLabel{StepRef: web, Phase: protocol.PhaseSave, Text: "saving 18175 files to cache"},
		&protocol.StepFinished{StepRef: web, Status: "succeeded", DurationMs: 9000},
		&protocol.Progress{Done: 20, Total: 20},
		&protocol.MemberFinished{Member: "web", Status: "succeeded", DurationMs: 9000},
	}
}

// TestInstallPhasesPlain: at a terminal without ANSI each part is one milestone within the
// columns; a pipe and -q have none of them.
func TestInstallPhasesPlain(t *testing.T) {
	outcome := protocol.JobOutcome{Job: 3, Status: protocol.JobSucceeded, DurationMs: 9000}
	run := func(terminal, quiet bool) string {
		var out bytes.Buffer
		c := NewConsole(&out, &out, Plain, Plain)
		clock := newClock()
		r := NewRenderer(Options{Verb: "build", Quiet: quiet, Decision: plainDecision(terminal), Console: c, Now: clock.Now, NoTicker: true})
		var seq int64
		for _, e := range installEvents() {
			r.Event(ev(3, &seq, e))
		}
		r.Finish(&outcome, nil)
		c.Close()
		return out.String()
	}
	got := run(true, false)
	want := strings.Join([]string{
		"",
		"jk: * Build > starting...",
		"jk: * Build > shop :: 0% - prepare",
		"jk: * Build > web :: 0% - resolving",
		"jk: * Build > web :: 0% - running npm ci",
		"jk: * Build > docs :: 0% - restoring 42863 files from cache",
		"jk: * Build > docs :: 50% - built",
		"jk: * Build > web :: 50% - saving 18175 files to cache",
		"jk: * Build > web :: 100% - built",
		"jk: * Build > shop :: 100% - done",
		"jk: + Build > Build successful. Built 1 member, 1 unchanged - took 9.0s",
		"",
		"",
	}, "\n")
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	for _, l := range strings.Split(got, "\n") {
		if utf8.RuneCountInString(l) > PlainBudget {
			t.Errorf("over %d columns: %s", PlainBudget, l)
		}
	}
	for name, s := range map[string]string{"pipe": run(false, false), "quiet": run(true, true)} {
		if strings.Contains(s, "npm") || strings.Contains(s, "cache") {
			t.Errorf("%s says the parts:\n%s", name, s)
		}
	}
}

// TestInstallPhasesLive: the live tree names each member's own part while it lasts and leaves
// nothing of it behind.
func TestInstallPhasesLive(t *testing.T) {
	r, out, clock := liveFixture(t, Options{})
	var seq int64
	shows := func(present, absent []string) {
		t.Helper()
		clock.Advance(200 * time.Millisecond)
		r.Tick()
		sc := screen(t, 30, 100, out.String()).String()
		for _, w := range present {
			if !strings.Contains(sc, w) {
				t.Errorf("screen lacks %q:\n%s", w, sc)
			}
		}
		for _, w := range absent {
			if strings.Contains(sc, w) {
				t.Errorf("screen still says %q:\n%s", w, sc)
			}
		}
	}
	for _, e := range installEvents() {
		r.Event(ev(3, &seq, e))
		l, ok := e.(*protocol.StepLabel)
		switch {
		case ok && l.Phase == protocol.PhaseRestore:
			shows([]string{"web › Resolve › running npm ci", "docs › Resolve › restoring 42863 files from cache"}, nil)
		case ok && l.Phase == protocol.PhaseSave:
			shows([]string{"web › Resolve › saving 18175 files to cache"}, []string{"running npm ci", "restoring"})
		}
	}
	r.Finish(&protocol.JobOutcome{Status: protocol.JobSucceeded}, nil)
	shows([]string{"Build successful"}, []string{"npm ci", "files", "cache"})
}

// TestFailedRestoreRunsTheTool: a restore that fails after it was said gives way to the tool.
func TestFailedRestoreRunsTheTool(t *testing.T) {
	run := NewRun("Build", newClock().Now)
	ref := protocol.StepRef{Member: "web", Step: "install"}
	run.Apply(installPlan)
	run.Apply(&protocol.StepLabel{StepRef: ref, Phase: protocol.PhaseRestore, Text: "restoring 9 files from cache"})
	run.Apply(&protocol.StepStarted{StepRef: ref, Kind: "x:install"})
	if w := run.newestActive(); w == nil || w.override != "" || w.message != "" {
		t.Errorf("the started step still says %+v", w)
	}
}

// TestRestoreCountsLive: a restore's count follows its label in the live row; a tool's own progress
// changes no label.
func TestRestoreCountsLive(t *testing.T) {
	run := NewRun("Build", newClock().Now)
	docs, web := protocol.StepRef{Member: "docs", Step: "install"}, protocol.StepRef{Member: "web", Step: "install"}
	run.Apply(installPlan)
	run.Apply(&protocol.StepLabel{StepRef: web, Phase: protocol.PhaseRun, Text: "running npm ci"})
	run.Apply(&protocol.StepProgress{StepRef: web, Done: 1, Total: 2})
	if w := run.newestActive(); w.message != "running npm ci" {
		t.Errorf("the tool's row says %q", w.message)
	}
	run.Apply(&protocol.StepLabel{StepRef: docs, Phase: protocol.PhaseRestore, Text: "restoring 42863 files from cache"})
	for _, done := range []int64{900, 20000} {
		run.Apply(&protocol.StepProgress{StepRef: docs, Done: done, Total: 42863})
	}
	if w := run.row("docs", "install"); w.message != "restoring 42863 files from cache, 20000 done" || w.override != "restoring 42863 files from cache" {
		t.Errorf("the restore's row says %q, its plain line %q", w.message, w.override)
	}
}
