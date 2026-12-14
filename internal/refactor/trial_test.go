package refactor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
)

// scriptedJobs runs each test job with the next status of its script.
type scriptedJobs struct {
	tools.Jobs
	statuses []string
	runs     []tools.Run
}

func (j *scriptedJobs) Submit(_ context.Context, spec tools.JobSpec) (int64, error) {
	st := "succeeded"
	if len(j.statuses) > 0 {
		st, j.statuses = j.statuses[0], j.statuses[1:]
	}
	r := tools.Run{BuildNumber: int64(len(j.runs) + 7), Status: st, Kind: spec.Kind}
	if st == "succeeded" {
		r.Tests = &tools.TestTotals{Total: 3, Passed: 3}
	}
	j.runs = append(j.runs, r)
	return int64(len(j.runs)), nil
}

func (j *scriptedJobs) Wait(context.Context, int64) error { return nil }

type scriptedJournal struct {
	verdictJournal
	jobs *scriptedJobs
}

func (j scriptedJournal) FindJob(_ context.Context, id int64) (tools.Run, bool, error) {
	return j.jobs.runs[id-1], true, nil
}

func (scriptedJournal) Verdict(_ context.Context, r tools.Run) (string, error) {
	if r.Kind == "test" {
		return "FAIL test svc · 1 failed\nF TestLoad: timeout 3000, want 250\n", nil
	}
	return "FAIL build app · 1 error\nE keys.ts:5:12 no property read\n", nil
}

// A rename is kept when it proves; when its planned edits do not and uses matched by name only
// remain, it is tried once more with them all, kept if that proves, with the sites it took by name
// said; when neither proves (the build, the compiler's references or, with check, the tests), every
// file is restored and the answer says why each failed. A cancelled run is not tried again; a
// rename that proves first time costs one proof.
func TestAttemptTriesTheCandidatesOnce(t *testing.T) {
	const orig = "read(); x[\"read\"]\n"
	planned := map[string][]Edit{"a.ts": {{Path: "a.ts", Span: graph.SpanOn(1, 1, 5), Old: "read", New: "value"}}}
	cands := []Candidate{{ID: "c1", Path: "a.ts", Span: graph.SpanOn(1, 12, 16), Grade: graph.Inferred, Line: strings.TrimSuffix(orig, "\n"), Old: "read", New: "value"}}
	built := proof{fail: failure{why: "after the edits the build failed", detail: "E keys.ts:5:12 no property read"}}
	refs := proof{fail: failure{why: "the build passed, but the compiler's references are not the planned ones (x)"}}
	cancelled := proof{fail: failure{why: "the build after the edits was cancelled before it finished", cancelled: true}}
	ok := proof{ok: true, checked: "build #9 passed"}
	for _, c := range []struct {
		name     string
		cands    []Candidate
		check    bool
		proofs   []proof
		tests    []string // the test jobs' statuses, in order
		proves   int      // calls of the prover
		file     string   // a.ts after
		want     []string // in the answer or the refusal
		not      []string
		refusing bool
	}{
		{"proven first time: one proof, the candidates left", cands, false, []proof{ok}, nil, 1, "value(); x[\"read\"]\n",
			[]string{"Checked by JumpKick: build #9 passed", "Not done"}, []string{"by name only ("}, false},
		{"proven first time with its tests passing", cands, true, []proof{ok}, []string{"succeeded"}, 1, "value(); x[\"read\"]\n",
			[]string{"Tests of .: 3 passed (build #7)."}, []string{"by name only ("}, false},
		{"the build fails without the candidates and passes with them", cands, false, []proof{built, ok}, nil, 2, "value(); x[\"value\"]\n",
			[]string{"Edited by name only (1), as without them after the edits the build failed:", `  c1 inferred a.ts:1  read(); x["read"]`, "Checked by JumpKick: build #9 passed"}, []string{"Not done"}, false},
		{"the tests fail without the candidates and pass with them", cands, true, []proof{ok, ok}, []string{"failed", "succeeded"}, 2, "value(); x[\"value\"]\n",
			[]string{"Edited by name only (1), as without them the tests of . failed (build #7):", "Tests of .: 3 passed (build #8)."}, nil, false},
		{"neither builds: restored, both said", cands, false, []proof{built, built}, nil, 2, orig,
			[]string{"Nothing was kept: after the edits the build failed; edited with the 1 use matched by name only too, after the edits the build failed; so every file was restored.",
				"E keys.ts:5:12", "Matched by name only, edited in the second attempt and restored (1):", "  c1 inferred a.ts:1"}, []string{"check=false"}, true},
		{"the references fail, then the build: restored", cands, false, []proof{refs, built}, nil, 2, orig,
			[]string{"Nothing was kept: the build passed, but the compiler's references are not the planned ones (x); edited with the 1 use matched by name only too, after the edits the build failed;"}, nil, true},
		{"the tests fail both times: restored, as a failed build is", cands, true, []proof{ok, ok}, []string{"failed", "failed"}, 2, orig,
			[]string{"Nothing was kept: the tests of . failed (build #7); edited with the 1 use matched by name only too, the tests of . failed (build #8); so every file was restored.",
				"F TestLoad: timeout 3000, want 250", "rename again with check=false"}, nil, true},
		{"no candidates: one attempt, restored", nil, false, []proof{built}, nil, 1, orig,
			[]string{"Nothing was kept: after the edits the build failed, so every file was restored.", "E keys.ts:5:12"}, []string{"second attempt"}, true},
		{"the tests fail with no candidates: restored", nil, true, []proof{ok}, []string{"failed"}, 1, orig,
			[]string{"Nothing was kept: the tests of . failed (build #7), so every file was restored.", "F TestLoad", "check=false"}, nil, true},
		{"cancelled: not tried again", cands, false, []proof{cancelled}, nil, 1, orig,
			[]string{"was cancelled before it finished, so every file was restored; nothing says the edits are wrong, so ask again."}, []string{"second attempt"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			fn := filepath.Join(root, "a.ts")
			if err := os.WriteFile(fn, []byte(orig), 0o644); err != nil {
				t.Fatal(err)
			}
			jobs := &scriptedJobs{statuses: c.tests}
			e := New(Config{Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()})
			var takes [][]Candidate
			tr := trial{r: tools.RefactorRequest{Address: "Col.read", To: "value", Check: c.check}, root: root,
				members: []graphsvc.Member{{Dir: "."}}, edits: planned, cands: c.cands,
				prove: func(_ context.Context, edits map[string][]Edit, taken []Candidate) (proof, error) {
					if got := len(edits["a.ts"]); got != 1+len(taken) {
						t.Errorf("proof %d: %d edits written, want %d", len(takes)+1, got, 1+len(taken))
					}
					takes = append(takes, taken)
					return c.proofs[len(takes)-1], nil
				}}
			out, err := e.attempt(context.Background(), tr)
			var text string
			var r *refusal
			switch {
			case errors.As(err, &r):
				text = r.msg
			case err != nil:
				t.Fatal(err)
			default:
				text = out.render([]string{"Renamed Col.read to value: 1 edit in 1 file."}, slices.DeleteFunc(slices.Clone(c.cands), func(Candidate) bool { return len(out.taken) > 0 }), time.Now(), "Not done: c1 is left.")
			}
			if (r != nil) != c.refusing {
				t.Errorf("refused %v, want %v:\n%s", r != nil, c.refusing, text)
			}
			if len(takes) != c.proves {
				t.Errorf("%d proofs, want %d", len(takes), c.proves)
			}
			if len(takes) == 2 && len(takes[1]) != len(c.cands) {
				t.Errorf("the second attempt took %d candidates, want all %d", len(takes[1]), len(c.cands))
			}
			if b, _ := os.ReadFile(fn); string(b) != c.file {
				t.Errorf("a.ts reads %q, want %q", b, c.file)
			}
			for _, w := range c.want {
				if !strings.Contains(text, w) {
					t.Errorf("lacks %q:\n%s", w, text)
				}
			}
			for _, n := range c.not {
				if strings.Contains(text, n) {
					t.Errorf("says %q:\n%s", n, text)
				}
			}
			if left, _ := os.ReadDir(e.stateDir(root)); len(left) != 0 {
				t.Errorf("undo records left: %v", left)
			}
		})
	}
}
