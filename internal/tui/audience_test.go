package tui

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/protocol"
)

// One fact of each kind a run sends a person and an agent: an error, a warning, a notice (a
// verb's answer), info diagnostics (in a member's block and at the job's level), and a note of
// each kind.
var audienceFacts = []struct {
	name, text string
	event      protocol.JobEvent
}{
	{"error", "ERR-unresolved-symbol", &protocol.DiagnosticEvent{Member: "app", Step: "compile",
		Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityError, Code: "compile", Message: "ERR-unresolved-symbol"}}},
	{"warning", "WARN-deprecated-call", &protocol.DiagnosticEvent{Member: "app", Step: "compile",
		Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "compile", Message: "WARN-deprecated-call"}}},
	{"notice", "NOTICE-verb-answer", &protocol.DiagnosticEvent{Step: "guard",
		Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityNotice, Code: "guards", Message: "NOTICE-verb-answer"}}},
	{"info", "INFO-test-runtime", &protocol.DiagnosticEvent{Member: "app", Step: "test",
		Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "test-runtime", Message: "INFO-test-runtime"}}},
	{"job-level info", "INFO-job-level", &protocol.DiagnosticEvent{Step: "plan",
		Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "plan", Message: "INFO-job-level"}}},
	{"note", "NOTE-wrote-lock", &protocol.Note{Text: "NOTE-wrote-lock"}},
	{"result note", "RESULT-lock-up-to-date", &protocol.Note{Text: "RESULT-lock-up-to-date", Kind: protocol.NoteResult}},
	{"network note", "NETWORK-registry-429", &protocol.Note{Text: "NETWORK-registry-429", Kind: protocol.NoteNetwork}},
}

// audienceRun feeds the facts to a renderer of decision d and returns what it printed, stdout and
// stderr together.
func audienceRun(t *testing.T, d output.Decision, th Theme, verbose bool, outcome *protocol.JobOutcome) string {
	t.Helper()
	var out bytes.Buffer
	clock := newClock()
	o := Options{Verb: "build", Decision: d, Verbose: verbose, Now: clock.Now, NoTicker: true,
		Size: func() term.Window { return term.Window{Rows: 40, Cols: 100} }}
	if d.Machine {
		o.Printer = output.NewPrinterClock(&out, clock.Now)
	} else {
		o.Console = NewConsole(&out, &out, th, th)
	}
	r := NewRenderer(o)
	seq := int64(0)
	r.Event(ev(7, &seq, &protocol.Plan{Members: []protocol.PlanMember{{Member: "app", Name: "app"}}}))
	for _, f := range audienceFacts {
		clock.Advance(10 * time.Millisecond)
		r.Event(ev(7, &seq, f.event))
	}
	r.Finish(outcome, nil)
	if o.Console != nil {
		o.Console.Close()
	}
	return term.StripANSI(out.String())
}

// The human gate: a person sees errors, warnings, notices and result notes in every human mode,
// network notes when the run failed; info diagnostics and operational notes only under -v.
// -O jsonl carries every one whatever the flags.
func TestHumanGateBySeverity(t *testing.T) {
	failed := &protocol.JobOutcome{Job: 7, Status: protocol.JobFailed, ExitCode: 1, Errors: 1}
	passed := &protocol.JobOutcome{Job: 7, Status: protocol.JobSucceeded}
	cancelled := &protocol.JobOutcome{Job: 7, Status: protocol.JobCancelled, ExitCode: 130}
	live := output.Decision{Out: output.Caps{Mode: output.Interactive, Terminal: true, ANSI: true, Color: true, Live: true, Width: 100}}
	ansiAppend := output.Decision{NoProgress: true, Out: live.Out}
	all := []string{"error", "warning", "notice", "info", "job-level info", "note", "result note", "network note"}
	human := []string{"error", "warning", "notice", "result note", "network note"}
	humanPassed := []string{"error", "warning", "notice", "result note"}
	for _, tc := range []struct {
		name    string
		d       output.Decision
		th      Theme
		verbose bool
		outcome *protocol.JobOutcome
		shown   []string
	}{
		{"ansi live region, failed", live, Theme{ANSI: true, Color: true, Wedge: true}, false, failed, human},
		{"ansi live region, passed", live, Theme{ANSI: true, Color: true, Wedge: true}, false, passed, humanPassed},
		{"ansi without progress, failed", ansiAppend, Theme{ANSI: true, Color: true}, false, failed, human},
		{"plain pipe, failed", plainDecision(false), Plain, false, failed, human},
		{"plain pipe, passed", plainDecision(false), Plain, false, passed, humanPassed},
		{"plain pipe, cancelled", plainDecision(false), Plain, false, cancelled, human},
		{"plain cadence (--no-ansi on a terminal), failed", plainDecision(true), Plain, false, failed, human},
		{"plain cadence, passed", plainDecision(true), Plain, false, passed, humanPassed},
		{"plain -v, passed", plainDecision(false), Plain, true, passed, all},
		{"ansi -v, failed", ansiAppend, Theme{ANSI: true, Color: true}, true, failed, all},
		{"-O jsonl, passed", output.Decision{Machine: true}, Plain, false, passed, all},
		{"-O jsonl -v, failed", output.Decision{Machine: true}, Plain, true, failed, all},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := audienceRun(t, tc.d, tc.th, tc.verbose, tc.outcome)
			for _, f := range audienceFacts {
				want := false
				for _, s := range tc.shown {
					want = want || s == f.name
				}
				if n := strings.Count(got, f.text); (n > 0) != want || n > 1 && !tc.d.Machine {
					t.Errorf("%s %q shown %d times, want shown=%v:\n%s", f.name, f.text, n, want, got)
				}
			}
			if tc.d.Machine {
				lines := strings.Split(strings.TrimSpace(got), "\n")
				for _, l := range lines {
					var v map[string]any
					if err := json.Unmarshal([]byte(l), &v); err != nil {
						t.Errorf("not JSON: %s", l)
					}
				}
				if !strings.Contains(got, `"kind":"network"`) || !strings.Contains(got, `"severity":"info"`) {
					t.Errorf("the jsonl lost a note's kind or a severity:\n%s", got)
				}
			}
		})
	}
}

// Under ANSI an info or a notice is never painted as a yellow Warning: each severity has its own
// word and chip.
func TestDiagnosticLookBySeverity(t *testing.T) {
	th := Theme{ANSI: true, Color: true}
	yellow, _, _ := strings.Cut(th.Paint("X", th.on(th.fg(rgbBlack), rgbNormalYellow)), "X")
	for _, tc := range []struct {
		sev      protocol.Severity
		word     string
		isYellow bool
	}{
		{protocol.SeverityError, "Failure", false},
		{protocol.SeverityWarning, "Warning", true},
		{"future-severity", "Warning", true}, // an unknown severity reads as a warning
		{protocol.SeverityNotice, "Notice", false},
		{protocol.SeverityInfo, "Info", false},
	} {
		lines := RenderDiagnostic(th, "app", "test", protocol.Diagnostic{Severity: tc.sev, Message: "m"})
		if got := term.StripANSI(lines[0]); got != " Test  "+tc.word+" in app" {
			t.Errorf("%s: header %q, want word %q", tc.sev, got, tc.word)
		}
		if has := strings.Contains(lines[0], yellow); has != tc.isYellow {
			t.Errorf("%s: yellow chip %v, want %v: %q", tc.sev, has, tc.isYellow, lines[0])
		}
		// Plain mode names the severity in words.
		if got := RenderDiagnostic(Plain, "app", "test", protocol.Diagnostic{Severity: tc.sev, Message: "m"})[0]; !strings.HasPrefix(got, severityWord(tc.sev)+": Test in app: m") {
			t.Errorf("%s: plain %q", tc.sev, got)
		}
	}
}
