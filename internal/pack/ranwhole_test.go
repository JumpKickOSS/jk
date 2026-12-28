package pack

import (
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/sched"
)

// A run of tests is green only when all of it that was to run has said that it ended, whatever its
// tool says, and a run that is not is not kept for the next build.
func TestATestRunIsGreenOnlyWhenAllOfItEnded(t *testing.T) {
	for _, c := range []struct {
		name, tests string
		red         string // what the failure says; "" for green
		warns       string // a diagnostic's code
	}{
		{"all passed", "tool-passes\npass A/a\npass B/b", "", ""},
		{"a case that never ended", `tool-passes\npass A/a\nabort B/b: the engine threw: boom`, "B > b: the engine threw: boom", ""},
		{"several", `tool-passes\nabort A/a\nabort B/b: boom`, "A > a: it never said that it ended (and 1 more)", ""},
		{"a report that cannot be read", `tool-passes\npass A/a\nunreadable`, "its results could not be read", ""},
		{"failures its tool lets pass", `tool-passes\nfail A/a\npass B/b`, "", CodeTestFailuresIgnored},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWS(t, []string{"toy"})
			lib := w.member("lib", "toy", `{"tests":"`+strings.ReplaceAll(c.tests, "\n", `\n`)+`"}`, map[string]string{"src/a.txt": "x\n"})
			r, _ := w.runX(w.plan(lib), RunOptions{})
			n := r.Nodes["lib:toy:test"]
			if (c.red == "") != (n.Status == sched.Succeeded) {
				t.Fatalf("the run is %v (%v), want red %q", n.Status, n.Err, c.red)
			}
			if c.red != "" && (n.Err == nil || !strings.Contains(n.Err.Error(), c.red)) {
				t.Errorf("it says %v, want %q", n.Err, c.red)
			}
			if c.warns != "" && !slices.Contains(w.diagnosticCodes(), c.warns) {
				t.Errorf("diagnostics %v, want %s", w.diagnosticCodes(), c.warns)
			}
			if c.red == "" {
				return
			}
			if r, _ := w.runX(w.plan(lib), RunOptions{}); r.Nodes["lib:toy:test"].Status == sched.CachedHit || r.Success {
				t.Errorf("the run again: %v", statuses(r))
			}
		})
	}
}
