package tui

import (
	"bytes"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// A member that was not built, for one it needs failed or was stopped, is no tick in any mode: its
// line says so, and so does the settle line, which is all a terminal without colour has.
func TestMembersNotBuiltAreNoTick(t *testing.T) {
	step := func(m, s string) protocol.StepRef { return protocol.StepRef{Member: m, Step: s} }
	events := []protocol.JobEvent{
		&protocol.Plan{Members: []protocol.PlanMember{{Member: "lib"}, {Member: "app"}, {Member: "web"}}},
		&protocol.MemberStarted{Member: "lib"},
		&protocol.StepFinished{StepRef: step("lib", "compile"), Status: "failed"},
		&protocol.MemberFinished{Member: "lib", Status: "failed"},
		&protocol.StepFinished{StepRef: step("app", "compile"), Status: "skipped"},
		&protocol.MemberFinished{Member: "app", Status: "skipped"},
		&protocol.StepFinished{StepRef: step("web", "compile"), Status: "cached"},
		&protocol.StepFinished{StepRef: step("web", "test"), Status: "skipped"},
		&protocol.MemberFinished{Member: "web", Status: "skipped"},
	}
	outcome := &protocol.JobOutcome{Status: protocol.JobFailed}
	for _, c := range []struct {
		name  string
		theme Theme
		term  bool
		want  []string
	}{
		{"a pipe", Plain, false, []string{"x [1 of 3] lib -- failed", "o [2 of 3] app -- not built", "o [3 of 3] web -- not finished", "Failed to build lib; 2 not built"}},
		{"a terminal without colour", Plain, true, []string{"Failed to build lib; 2 not built"}},
		{"colour", Theme{ANSI: true}, false, []string{"⊛", "— not built", "— not finished", "; 2 not built"}},
	} {
		var out, errb bytes.Buffer
		con := NewConsole(&out, &errb, c.theme, c.theme)
		r := NewRenderer(Options{Title: "Build", Verb: "build", Decision: plainDecision(c.term), Console: con, NoTicker: true})
		feed(r, events, nil, 0)
		r.Finish(outcome, nil)
		con.Close()
		for _, w := range c.want {
			if !strings.Contains(out.String(), w) {
				t.Errorf("%s: no %q in\n%s", c.name, w, out.String())
			}
		}
		if strings.Contains(out.String(), GlyphCheck) || strings.Contains(out.String(), "+ [") || strings.Contains(out.String(), "app built") {
			t.Errorf("%s: a tick for a member that was not built:\n%s", c.name, out.String())
		}
	}
}
