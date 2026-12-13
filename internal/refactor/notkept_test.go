package refactor

import (
	"context"
	"errors"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/mcp/tools"
)

type verdictJournal struct{ tools.Journal }

func (verdictJournal) Verdict(_ context.Context, r tools.Run) (string, error) {
	if r.Cancelled() {
		return "CANCELLED build app · 67ms — the daemon was stopped\n", nil
	}
	return "FAIL build app · 1 error · 1.3s\nE Square.java:22:12 hashCode() cannot override hashCode()\n", nil
}

// A check build that failed says the edits did not compile, with the compiler's message; one
// that was cancelled judged nothing and says so, with who cancelled it: it never calls the edits
// wrong. The same for the build that brings the facts up to date before any edit.
func TestNotKeptSaysWhyTheBuildDidNotPass(t *testing.T) {
	e := New(Config{Journal: verdictJournal{}})
	ctx := context.Background()
	for _, c := range []struct {
		name      string
		err       error
		want, not []string
	}{
		{"failed check", e.notKept(ctx, tools.Run{Status: "failed"}, "the edits"),
			[]string{"Nothing was kept: after the edits the build failed, so every file was restored.", "E Square.java:22:12 hashCode()"},
			[]string{"cancelled"}},
		{"cancelled check", e.notKept(ctx, tools.Run{Status: "cancelled"}, "the move"),
			[]string{"the build after the move was cancelled before it finished, so every file was restored", "nothing says the move did not compile", "— the daemon was stopped"},
			[]string{"build failed"}},
		{"failed facts build", e.notExact(ctx, tools.Run{Status: "failed"}),
			[]string{"Nothing was edited: the workspace does not build now", "E Square.java:22:12"}, nil},
		{"cancelled facts build", e.notExact(ctx, tools.Run{Status: "cancelled"}),
			[]string{"Nothing was edited: the build that brings the facts up to date was cancelled", "— the daemon was stopped"},
			[]string{"does not build now"}},
	} {
		var r *refusal
		if !errors.As(c.err, &r) {
			t.Fatalf("%s: %v is not a refusal", c.name, c.err)
		}
		for _, w := range c.want {
			if !strings.Contains(r.msg, w) {
				t.Errorf("%s: lacks %q:\n%s", c.name, w, r.msg)
			}
		}
		for _, n := range c.not {
			if strings.Contains(r.msg, n) {
				t.Errorf("%s: says %q:\n%s", c.name, n, r.msg)
			}
		}
	}
}

// A rename whose build failed names the uses it matched by name only and did not edit, with the
// way to apply them: the build may have needed them. Without such uses the refusal is the build's.
func TestNotKeptNamesTheCandidates(t *testing.T) {
	e := New(Config{Journal: verdictJournal{}})
	failed := e.notKept(context.Background(), tools.Run{Status: "failed"}, "the edits")
	p := &Plan{Candidates: []Candidate{{ID: "c1", Grade: graph.Inferred, Path: "test/keys.ts", Span: graph.SpanOn(13, 39, 43), Line: `} as Pick<Col, "read">`}}}
	for _, c := range []struct {
		name      string
		plan      *Plan
		want, not []string
	}{
		{"with candidates", p, []string{"Nothing was kept: after the edits the build failed", "E Square.java:22:12",
			"Matched by name only, not edited (1):", `  c1 inferred test/keys.ts:13  } as Pick<Col, "read">`, `rename again with also="c1,c2" (or all)`}, nil},
		{"without", &Plan{}, []string{"Nothing was kept"}, []string{"Matched by name only", "also="}},
	} {
		var r *refusal
		if !errors.As(c.plan.notTried(failed), &r) {
			t.Fatalf("%s: not a refusal", c.name)
		}
		for _, w := range c.want {
			if !strings.Contains(r.msg, w) {
				t.Errorf("%s: lacks %q:\n%s", c.name, w, r.msg)
			}
		}
		for _, n := range c.not {
			if strings.Contains(r.msg, n) {
				t.Errorf("%s: says %q:\n%s", c.name, n, r.msg)
			}
		}
	}
}
