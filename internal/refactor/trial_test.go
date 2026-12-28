package refactor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// scriptedJobs runs each test job with the next result of its script.
type scriptedJobs struct {
	tools.Jobs
	script []testRun
	runs   []tools.Run
	failed map[int64][]string
	specs  []tools.JobSpec // what each job was asked
	ran    []string        // the step kinds each run ran (tools.Run.Ran)
}

// testRun is a scripted test job: its status, the tests it failed, and how many tests it ran.
type testRun struct {
	status string
	failed []string
	total  int
}

func (j *scriptedJobs) Submit(_ context.Context, spec tools.JobSpec) (int64, error) {
	tr := testRun{status: "succeeded", total: 3}
	if len(j.script) > 0 {
		tr, j.script = j.script[0], j.script[1:]
	}
	r := tools.Run{BuildNumber: int64(len(j.runs) + 7), Status: tr.status, Kind: spec.Kind, Ran: j.ran,
		Tests: &tools.TestTotals{Total: tr.total, Passed: tr.total - len(tr.failed), Failed: len(tr.failed)}}
	j.runs = append(j.runs, r)
	j.specs = append(j.specs, spec)
	if j.failed == nil {
		j.failed = map[int64][]string{}
	}
	j.failed[r.BuildNumber] = tr.failed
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

func (j scriptedJournal) FailedTests(_ context.Context, r tools.Run) ([]string, error) {
	return j.jobs.failed[r.BuildNumber], nil
}

func (scriptedJournal) Verdict(_ context.Context, r tools.Run) (string, error) {
	if r.Kind == "test" {
		return "FAIL test svc · 1 failed\nF TestLoad: timeout 3000, want 250\nNEXT Rerun only the failed tests: build(kind=test, tests=[\"svc#TestLoad\"]); once they pass, run the same call again.\n", nil
	}
	return "FAIL build app · 1 error\nE keys.ts:5:12 no property read\nNEXT After the fix, run the same call again.\n", nil
}

// scripted is the graph service of an attempt whose proofs are scripted: a pack that proves the
// change (proven), or cannot tell, so that the next job of the jobs' script, a build, does (built),
// and a graph after it that is as planned but for the proofs that say it is not (unplanned).
type scripted struct {
	root   string
	proofs []proofKind
	asked  int
	saved  func() // when set, what happens while a proof runs
}

type proofKind int

const (
	proven proofKind = iota
	built
	unplanned
)

func (s *scripted) Settled(context.Context, string) (graphsvc.View, error) {
	return graphsvc.View{Graph: (&tree{root: s.root}).graph(), Root: s.root, Members: []graphsvc.Member{{Dir: "."}}}, nil
}

func (s *scripted) Prove(context.Context, string, string, string, protocol.Change) (protocol.Proof, error) {
	s.asked++
	if s.saved != nil {
		s.saved()
	}
	if s.asked > len(s.proofs) || s.proofs[s.asked-1] == built {
		return protocol.Proof{Verdict: protocol.ProofUnknown}, nil
	}
	return protocol.Proof{Verdict: protocol.ProofProven, Said: "the project type-checks"}, nil
}

// check is the check whose proof is scripted; takes, when set, gets the candidates of each.
func (s *scripted) check(t *testing.T, takes *[][]Candidate) check {
	v, err := s.Settled(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	return check{v: v, what: "the edits", pack: func([]string) (string, string, bool) { return ".", "lang", true },
		planned: func(_ *graph.Graph, edits map[string][]Edit, taken []Candidate) (bool, string) {
			if got := len(edits["a.ts"]); takes != nil && got != 1+len(taken) {
				t.Errorf("proof %d: %d edits written, want %d", s.asked, got, 1+len(taken))
			}
			if takes != nil {
				*takes = append(*takes, taken)
			}
			return notPlanned(s.proofs[s.asked-1] != unplanned, "x")
		}}
}

// A rename is kept when it proves and restored when it does not: when its planned edits do not
// prove and uses matched by name only remain, it is tried once more with them all and kept if that
// proves, with the sites it took by name said; when neither proves every file is restored and the
// answer says why each failed. Failing tests never restore it: they choose between the planned
// edits and the edits with the candidates, which are kept when their tests pass or fail fewer of
// the same; else the planned edits are kept with their verdict, and the answer says the candidates
// did not help. A cancelled run is not tried again; a rename that proves (and passes) first time
// costs one proof.
func TestAttemptTriesTheCandidatesOnce(t *testing.T) {
	const orig = "read(); x[\"read\"]\n"
	const planned1, both = "value(); x[\"read\"]\n", "value(); x[\"value\"]\n"
	planned := map[string][]Edit{"a.ts": {{Path: "a.ts", Span: graph.SpanOn(1, 1, 5), Old: "read", New: "value"}}}
	cands := []Candidate{{ID: "c1", Path: "a.ts", Span: graph.SpanOn(1, 12, 16), Grade: graph.Inferred, Line: strings.TrimSuffix(orig, "\n"), Old: "read", New: "value"}}
	broken, cut := testRun{status: "failed"}, testRun{status: "cancelled"}
	pass := testRun{status: "succeeded", total: 3}
	none := testRun{status: "succeeded"}
	red := testRun{status: "failed", failed: []string{"svc#TestLoad", "svc#TestRed"}, total: 3}
	lessRed := testRun{status: "failed", failed: []string{"svc#TestRed"}, total: 3}
	otherRed := testRun{status: "failed", failed: []string{"svc#TestOther"}, total: 3}
	for _, c := range []struct {
		name     string
		cands    []Candidate
		check    bool
		proofs   []proofKind
		jobs     []testRun // the builds and the tests, as they run
		proves   int       // calls of the prover
		file     string    // a.ts after
		want     []string
		not      []string
		refusing bool
	}{
		{"proven first time: one proof, the candidates left", cands, false, []proofKind{proven}, nil, 1, planned1,
			[]string{"Checked by JumpKick: the project type-checks", "Not done"}, []string{"by name only ("}, false},
		{"proven first time with its tests passing", cands, true, []proofKind{proven}, []testRun{pass}, 1, planned1,
			[]string{"Tests of the workspace: 3 passed in 0.0 s (build #7)."}, []string{"by name only ("}, false},
		{"no test ran: said so, not as 0 passed", cands, true, []proofKind{proven}, []testRun{none}, 1, planned1,
			[]string{"No tests of the workspace ran (build #7)."}, []string{"0 passed"}, false},
		{"the build fails without the candidates and passes with them", cands, false, []proofKind{built, proven}, []testRun{broken}, 2, both,
			[]string{"Edited by name only (1): a.ts:1 (inferred); without them after the edits the build failed.", "Checked by JumpKick: the project type-checks"}, []string{"Not done", `x["read"]`}, false},
		{"the build passes only with the candidates, whose tests fail: kept, with the verdict", cands, true, []proofKind{built, proven}, []testRun{broken, red}, 2, both,
			[]string{"Edited by name only (1)", "The tests of the workspace failed (the rename is kept", "F TestLoad"}, nil, false},
		{"the tests fail without the candidates and pass with them", cands, true, []proofKind{proven, proven}, []testRun{red, pass}, 2, both,
			[]string{"Edited by name only (1): a.ts:1 (inferred); without them the tests of the workspace failed (build #7).", "Tests of the workspace: 3 passed in 0.0 s (build #8)."}, []string{"Not done"}, false},
		{"the candidates fix some failing tests: kept with them, and what still fails", cands, true, []proofKind{proven, proven}, []testRun{red, lessRed}, 2, both,
			[]string{"Edited by name only (1): a.ts:1 (inferred); without them the tests of the workspace failed (build #7).", "The tests of the workspace failed (the rename is kept", "run the tests again."},
			[]string{"same call", "Not done"}, false},
		{"the same tests fail with the candidates: the planned edits kept, with their verdict", cands, true, []proofKind{proven, proven}, []testRun{red, red}, 2, planned1,
			[]string{"The tests of the workspace failed (the rename is kept", "F TestLoad", "run the tests again.",
				"Edited with the 1 use matched by name only too, the tests failed as they did without them (build #8); so they were not kept.", "Not done"},
			[]string{"same call", "Edited by name only ("}, false},
		{"other tests fail with the candidates: the planned edits kept", cands, true, []proofKind{proven, proven}, []testRun{red, otherRed}, 2, planned1,
			[]string{"so they were not kept.", "Not done"}, []string{"Edited by name only ("}, false},
		{"the candidates break the build: the planned edits kept, red", cands, true, []proofKind{proven, built}, []testRun{red, broken}, 2, planned1,
			[]string{"The tests of the workspace failed (the rename is kept", "Edited with the 1 use matched by name only too, after the edits the build failed; so they were not kept."}, nil, false},
		{"the tests fail with no candidates: kept, with the verdict", nil, true, []proofKind{proven}, []testRun{red}, 1, planned1,
			[]string{"The tests of the workspace failed (the rename is kept", "F TestLoad"}, []string{"Nothing was kept", "not kept"}, false},
		{"neither builds: restored, both said", cands, false, []proofKind{built, built}, []testRun{broken, broken}, 2, orig,
			[]string{"Nothing was kept: after the edits the build failed; edited with the 1 use matched by name only too, after the edits the build failed; so every file was restored.",
				"E keys.ts:5:12", "Matched by name only, edited in the second attempt and restored (1):", "  c1 inferred a.ts:1"}, nil, true},
		{"the references fail, then the build: restored", cands, false, []proofKind{unplanned, built}, []testRun{broken}, 2, orig,
			[]string{"Nothing was kept: the project type-checks, but the compiler's references are not the planned ones (x); edited with the 1 use matched by name only too, after the edits the build failed;"}, nil, true},
		{"no candidates: one attempt, restored", nil, false, []proofKind{built}, []testRun{broken}, 1, orig,
			[]string{"Nothing was kept: after the edits the build failed, so every file was restored.", "E keys.ts:5:12"}, []string{"second attempt"}, true},
		{"cancelled: not tried again", cands, false, []proofKind{built}, []testRun{cut}, 1, orig,
			[]string{"was cancelled before it finished, so every file was restored; nothing says the edits are wrong, so ask again."}, []string{"second attempt"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			fn := filepath.Join(root, "a.ts")
			if err := os.WriteFile(fn, []byte(orig), 0o644); err != nil {
				t.Fatal(err)
			}
			jobs := &scriptedJobs{script: c.jobs}
			graphs := &scripted{root: root, proofs: c.proofs}
			e := New(Config{Graphs: graphs, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()}).newCall()
			var takes [][]Candidate
			tr := trial{r: tools.RefactorRequest{Address: "Col.read", To: "value", Check: c.check}, root: root,
				members: []graphsvc.Member{{Dir: "."}}, edits: planned, cands: c.cands,
				check: graphs.check(t, &takes)}
			out, err := e.attempt(context.Background(), tr)
			var text string
			var r *refusal
			switch {
			case errors.As(err, &r):
				text = r.msg
			case err != nil:
				t.Fatal(err)
			default:
				left := c.cands
				if len(out.taken) > 0 {
					left = nil
				}
				text = out.render([]string{"Renamed Col.read to value: 1 edit in 1 file."}, left, time.Now(), "Not done: c1 is left.", "Nothing is left.")
			}
			if (r != nil) != c.refusing {
				t.Errorf("refused %v, want %v:\n%s", r != nil, c.refusing, text)
			}
			if graphs.asked != c.proves {
				t.Errorf("%d proofs, want %d", graphs.asked, c.proves)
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

// A proven rename runs no test when nothing it left is beyond its proof, and says so with the call
// that runs them; uses matched by name only, which no compile proves, run the tests and the answer
// says why; asked (check), they run whatever remains. A change of parameters says it may change
// behaviour.
func TestAttemptRunsTestsOnlyWhereTheProofIsShort(t *testing.T) {
	planned := map[string][]Edit{"a.ts": {{Path: "a.ts", Span: graph.SpanOn(1, 1, 5), Old: "read", New: "value"}}}
	cands := []Candidate{{ID: "c1", Path: "a.ts", Span: graph.SpanOn(1, 12, 16), Grade: graph.Inferred, Old: "read", New: "value"}}
	for _, c := range []struct {
		name  string
		op    string
		cands []Candidate
		check bool
		jobs  int
		want  []string
		not   []string
	}{
		{"a rename with nothing left: compile only", "rename", nil, false, 0,
			[]string{"Checked by JumpKick: the project type-checks (", "). Tests not run: a rename needs only the proof above; build() runs them."}, []string{"Tests of", "tests ran"}},
		{"a move (a file's, a type's): compile only", "rename:move", nil, false, 0,
			[]string{"Tests not run: a move needs only the proof above; build() runs them."}, nil},
		{"a change of parameters: compile only, said to change behaviour", "signature", nil, false, 0,
			[]string{"Tests not run: a change of parameters may change behaviour; build() runs them."}, nil},
		{"asked: the tests run, no reason given", "rename", nil, true, 1,
			[]string{"Tests of the workspace: 3 passed in 0.0 s (build #7)."}, []string{"not run", "tests ran"}},
		{"uses matched by name only: the tests run, and why", "rename", cands, false, 1,
			[]string{"The tests ran, as uses matched by name only remain, which the compile does not prove. Tests of the workspace: 3 passed in 0.0 s (build #7)."}, []string{"not run"}},
		{"uses matched by name only, asked: no reason given", "rename", cands, true, 1,
			[]string{" Tests of the workspace: 3 passed in 0.0 s (build #7)."}, []string{"not run", "tests ran"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "a.ts"), []byte("read(); x[\"read\"]\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			jobs := &scriptedJobs{}
			graphs := &scripted{root: root, proofs: []proofKind{proven}}
			e := New(Config{Graphs: graphs, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()}).newCall()
			r := tools.RefactorRequest{Op: c.op, Address: "Col.read", To: "value", Check: c.check}
			move := c.op == "rename:move"
			if move {
				r.Op = "rename"
			}
			out, err := e.attempt(context.Background(), trial{r: r, root: root, members: []graphsvc.Member{{Dir: "."}}, edits: planned, cands: c.cands, move: move,
				check: graphs.check(t, nil)})
			if err != nil {
				t.Fatal(err)
			}
			if len(jobs.runs) != c.jobs {
				t.Errorf("%d test jobs, want %d", len(jobs.runs), c.jobs)
			}
			text := out.render(nil, nil, time.Now(), "", "")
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
		})
	}
}

// A kept change past a screenful counts its files by directory in the answer, and the record the
// answer's last line names lists every edited file with its lines: retrievable in one read.
func TestWideChangeRecordNamesEveryFile(t *testing.T) {
	for _, n := range []int{3, 300} {
		t.Run(fmt.Sprintf("%d files", n), func(t *testing.T) {
			root := t.TempDir()
			edits := map[string][]Edit{}
			for i := range n {
				p := fmt.Sprintf("src/pkg%02d/f%03d.ts", i%20, i)
				if err := os.MkdirAll(filepath.Join(root, filepath.Dir(p)), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, p), []byte("read();\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				edits[p] = []Edit{{Path: p, Span: graph.SpanOn(1, 1, 5), Old: "read", New: "value"}}
			}
			jobs := &scriptedJobs{}
			graphs := &scripted{root: root, proofs: []proofKind{proven}}
			e := New(Config{Graphs: graphs, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()}).newCall()
			out, err := e.attempt(context.Background(), trial{r: tools.RefactorRequest{Address: "Col.read", To: "value"}, root: root,
				members: []graphsvc.Member{{Dir: "."}}, edits: edits,
				check: graphs.check(t, nil)})
			if err != nil {
				t.Fatal(err)
			}
			text := out.render(append([]string{"Renamed Col.read to value."}, out.edited...), nil, time.Now(), "", "Nothing is left.")
			if n < 10 {
				if !e.rec.empty() || !strings.Contains(text, "src/pkg00/f000.ts:1  value();") {
					t.Errorf("a few files are shown whole, with no record:\n%s", text)
				}
				return
			}
			if len(text) > shownBudget || !strings.Contains(text, "  src/ 300 files, 300 lines") || e.rec.empty() {
				t.Fatalf("not counted by directory, or no record:\n%s", text)
			}
			res := tools.RefactorResult{Text: text, Root: root}
			e.attachRecord(&res, tools.RefactorRequest{Op: "rename", Address: "Col.read", To: "value"}, time.Now())
			_, p, ok := strings.Cut(res.Text, recordLine(""))
			if !ok {
				t.Fatalf("the answer does not name the record's file:\n%s", res.Text)
			}
			b, err := os.ReadFile(strings.TrimSpace(p))
			if err != nil {
				t.Fatal(err)
			}
			// Each changed line as it now reads, as its heading says (agents read it in place of
			// the files).
			for f := range edits {
				if !strings.Contains(string(b), "\n"+f+":1  value();\n") {
					t.Errorf("the record lacks %s:\n%s", f, b)
				}
			}
		})
	}
}

// What an answer cut goes to a file of its own, named by an absolute path, its first line the
// call that wrote it; where none can be written (no state directory, or one that cannot be
// written), the answer keeps the cut lines whole. A directory keeps the newest 20.
func TestAnswerRecord(t *testing.T) {
	cut := []string{"Edited, each file with its changed lines as it now reads:", "src/a.ts:1  value();", "src/b.ts:2  value();", "src/b.ts:3  value();"}
	req := tools.RefactorRequest{Op: "rename", Address: "Col.read", To: "value"}
	at := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		state  func(t *testing.T) string
		root   string
		inline bool
	}{
		{"a state directory: a file, named", func(t *testing.T) string { return t.TempDir() }, "/w", false},
		{"no state directory: inline", func(*testing.T) string { return "" }, "/w", true},
		{"a relative state directory: inline, never a relative path", func(*testing.T) string { return "state" }, "/w", true},
		{"no workspace root: inline", func(t *testing.T) string { return t.TempDir() }, "", true},
		{"a state directory that cannot be written: inline", func(t *testing.T) string {
			d := filepath.Join(t.TempDir(), "file")
			if err := os.WriteFile(d, nil, 0o600); err != nil { // a file where the directory would be
				t.Fatal(err)
			}
			return d
		}, "/w", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := New(Config{StateDir: tc.state(t)}).newCall()
			e.rec.add(cut[0], cut[1:])
			res := tools.RefactorResult{Text: "Renamed Col.read to value.\n", Root: tc.root}
			e.attachRecord(&res, req, at)
			if tc.inline {
				if !strings.Contains(res.Text, strings.Join(cut, "\n")) || strings.Contains(res.Text, recordLine("")) {
					t.Errorf("not inline:\n%s", res.Text)
				}
				return
			}
			_, p, ok := strings.Cut(res.Text, recordLine(""))
			p = strings.TrimSpace(p)
			if !ok || !filepath.IsAbs(p) || strings.Contains(res.Text, "src/a.ts") {
				t.Fatalf("not one line naming an absolute path:\n%s", res.Text)
			}
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if want := "Written by rename of Col.read to value at 2026-12-19T10:00:00Z.\n" + strings.Join(cut, "\n") + "\n"; string(b) != want {
				t.Errorf("record:\n%s\nwant:\n%s", b, want)
			}
		})
	}
	t.Run("one file per answer, the newest 20 kept", func(t *testing.T) {
		e := New(Config{StateDir: t.TempDir()}).newCall()
		var paths []string
		for i := range 25 {
			e.rec.add(cut[0], []string{fmt.Sprintf("src/f%d.ts:1", i)})
			res := tools.RefactorResult{Text: "x", Root: "/w"}
			e.attachRecord(&res, req, at.Add(time.Duration(i)*time.Second))
			_, p, _ := strings.Cut(res.Text, recordLine(""))
			paths = append(paths, strings.TrimSpace(p))
		}
		ents, _ := os.ReadDir(e.stateDir("/w"))
		if len(ents) != keptRecords {
			t.Errorf("%d files kept, want %d", len(ents), keptRecords)
		}
		for i, p := range paths {
			_, err := os.Stat(p)
			if gone := err != nil; gone != (i < 25-keptRecords) {
				t.Errorf("answer %d: gone %v", i, gone)
			}
		}
		if b, _ := os.ReadFile(paths[24]); !strings.Contains(string(b), "src/f24.ts:1") {
			t.Errorf("the newest record is not its answer's:\n%s", b)
		}
	})
	t.Run("the clock set back: the file just named is kept", func(t *testing.T) {
		e := New(Config{StateDir: t.TempDir()}).newCall()
		write := func(when time.Time) string {
			e.rec.add(cut[0], cut[1:])
			res := tools.RefactorResult{Text: "x", Root: "/w"}
			e.attachRecord(&res, req, when)
			_, p, _ := strings.Cut(res.Text, recordLine(""))
			return strings.TrimSpace(p)
		}
		for i := range keptRecords {
			write(at.Add(time.Duration(i) * time.Second))
		}
		p := write(at.Add(-time.Minute)) // older by its name than every other
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("the answer just given names a file that is gone: %v", err)
		}
		if ents, _ := os.ReadDir(e.stateDir("/w")); len(ents) != keptRecords {
			t.Errorf("%d files kept, want %d", len(ents), keptRecords)
		}
	})
	t.Run("a change of parameters: its parameters in the first line", func(t *testing.T) {
		e := New(Config{StateDir: t.TempDir()}).newCall()
		e.rec.add(cut[0], cut[1:])
		res := tools.RefactorResult{Text: "x", Root: "/w"}
		e.attachRecord(&res, tools.RefactorRequest{Op: "signature", Address: "inv.Inv.Reserve", Params: []string{"...", `reason string <- "auto"`}}, at)
		_, p, _ := strings.Cut(res.Text, recordLine(""))
		b, err := os.ReadFile(strings.TrimSpace(p))
		if err != nil {
			t.Fatal(err)
		}
		if first, _, _ := strings.Cut(string(b), "\n"); first != `Written by signature of inv.Inv.Reserve with params (..., reason string <- "auto") at 2026-12-19T10:00:00Z.` {
			t.Errorf("first line %q", first)
		}
	})
}

// A proof's answer names the check steps of its packs that its build did not run, so "did vet
// run?" has its answer; nothing when they ran, or for another pack's. Asked to check, the proof
// runs them after its build (a check job over the same members, the other check kinds skipped)
// and says they were included; their findings, which jk cannot date, never fail it.
func TestNotChecked(t *testing.T) {
	steps := func(dir string) map[string]string {
		if dir == "/off" { // a workspace that turned its check steps off ([a] vet = false)
			return map[string]string{}
		}
		return map[string]string{"a:vet": "vet", "b:format": "format", "b:guard": "guards"}
	}
	kinds := func() []string { return []string{"a:vet", "a:lint", "b:format", "b:guard", "b:audit"} }
	for _, tc := range []struct {
		name  string
		steps func(string) map[string]string
		ws    string
		ran   []string
		check bool
		job   *tools.Run // the check job's record; nil: none expected
		diags string
		want  string
	}{
		{"its pack's check step did not run", steps, "/w", []string{"a:build", "a:test"}, false, nil, "", "; check steps not run: vet"},
		{"it ran", steps, "/w", []string{"a:build", "a:vet"}, false, nil, "", ""},
		{"two packs", steps, "/w", []string{"a:build", "b:compile", "b:guard"}, false, nil, "", "; check steps not run: format, vet"},
		{"the workspace turned it off", steps, "/off", []string{"a:build", "a:test"}, false, nil, "", ""},
		{"no steps known", steps, "/w", nil, false, nil, "", ""},
		{"no descriptors", nil, "/w", []string{"a:build"}, false, nil, "", ""},
		{"asked to check: run after the build, and said", steps, "/w", []string{"a:build", "a:test"}, true,
			&tools.Run{BuildNumber: 4, Status: "succeeded", Ran: []string{"a:build", "a:vet"}}, "0 diagnostics\n", ", vet included"},
		{"asked to check, with a finding in a file the change did not edit: said, not failed", steps, "/w", []string{"a:build"}, true,
			&tools.Run{BuildNumber: 4, Status: "succeeded", Ran: []string{"a:vet"}, Findings: []tools.Finding{{File: "/w/a.go", Line: 3, Message: "unreachable code"}}}, "",
			", vet included (build #4: 1 finding in a file this change did not edit)"},
		{"asked to check, the check did not pass: said with its verdict", steps, "/w", []string{"a:build"}, true,
			&tools.Run{BuildNumber: 4, Status: "failed", Ran: []string{"a:vet"}}, "", "; vet did not pass (build #4): FAIL check app · 1 error · 0.4s"},
		{"asked to check, the check cancelled: said so", steps, "/w", []string{"a:build"}, true,
			&tools.Run{BuildNumber: 4, Status: "cancelled"}, "", "; vet cancelled before it finished (build #4)"},
		{"asked to check, a step the check did not run is still named", steps, "/w", []string{"a:build", "b:compile"}, true,
			&tools.Run{BuildNumber: 4, Status: "succeeded", Ran: []string{"a:vet", "b:format"}}, "0 diagnostics\n", ", format, vet included; check steps not run: guards"},
		{"asked, nothing missed: no check job", steps, "/w", []string{"a:build", "a:vet"}, true, nil, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jobs := &checkJobs{t: t, run: tc.job}
			e := New(Config{CheckSteps: tc.steps, CheckKinds: kinds, Jobs: jobs, Journal: checkJournal{run: tc.job, diags: tc.diags}}).newCall()
			e.proved = map[int64][]string{3: {"app"}}
			r := tools.RefactorRequest{Dir: "/w", Check: tc.check}
			// Every proof words its build so (buildPassed): rename, move, a file's and a type's.
			if got, want := e.buildPassed(context.Background(), r, tools.Run{Workspace: tc.ws, BuildNumber: 3, Ran: tc.ran}, " of app"), "build #3 of app passed"+tc.want; got != want {
				t.Errorf("got %q, want %q", got, want)
			}
			if (tc.job != nil) != (jobs.spec != nil) {
				t.Fatalf("check job %+v, want one: %v", jobs.spec, tc.job != nil)
			}
			if jobs.spec != nil {
				if jobs.spec.Kind != "check" || !slices.Equal(jobs.spec.Members, []string{"app"}) || !jobs.spec.MembersOnly ||
					slices.ContainsFunc(jobs.spec.SkipKinds, func(k string) bool { return k == "a:vet" }) || !slices.Contains(jobs.spec.SkipKinds, "b:audit") {
					t.Errorf("check job %+v", *jobs.spec)
				}
			}
		})
	}
}

// checkJobs records the one job a proof's check steps submit.
type checkJobs struct {
	tools.Jobs
	t    *testing.T
	run  *tools.Run
	spec *tools.JobSpec
}

func (j *checkJobs) Submit(_ context.Context, spec tools.JobSpec) (int64, error) {
	if j.spec != nil {
		j.t.Errorf("a second job: %+v", spec)
	}
	j.spec = &spec
	return 9, nil
}
func (j *checkJobs) Wait(context.Context, int64) error { return nil }

type checkJournal struct {
	tools.Journal
	run   *tools.Run
	diags string
}

func (j checkJournal) FindJob(context.Context, int64) (tools.Run, bool, error) {
	if j.run == nil {
		return tools.Run{}, false, nil
	}
	return *j.run, true, nil
}
func (j checkJournal) Diagnostics(context.Context, tools.Run, string, int) (string, error) {
	return j.diags, nil
}
func (j checkJournal) Verdict(context.Context, tools.Run) (string, error) {
	return "FAIL check app · 1 error · 0.4s\nE a.go:1:1 vet: bad\n", nil
}

// findingsSaid tells a finding in a file the change edited from one in a file it did not, by real
// path: a workspace reached through a link (a temporary directory behind one) still matches, and
// a finding outside the edited files claims nothing of when it came.
func TestFindingsSaidByRealPath(t *testing.T) {
	real := t.TempDir()
	if err := os.WriteFile(filepath.Join(real, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "ws")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	for _, tc := range []struct {
		name, root, file string
	}{
		{"edited under the link, found under the real path", link, filepath.Join(real, "a.go")},
		{"edited under the real path, found under the link", real, filepath.Join(link, "a.go")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := New(Config{}).newCall()
			e.wrote = []*undoRec{{Root: tc.root, Files: []undoFile{{Path: "a.go", To: "a.go"}}}}
			run := tools.Run{Findings: []tools.Finding{{File: tc.file, Line: 3, Message: "unreachable code"}, {File: filepath.Join(real, "b.go"), Line: 1, Message: "x"}}}
			if got, want := e.findingsSaid(run), "1 finding in a file this change edited, a.go:3 unreachable code; 1 in a file this change did not edit"; got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

// A file someone saves while a proven change's tests run is never undone to try the candidates: the
// planned edits stay, and the answer says the candidates were not tried. Saved while the proof
// runs, and the proof failing, it is left, no second attempt is made, and the answer names it and
// where its text before is.
func TestAttemptKeepsWhatIsSavedMeanwhile(t *testing.T) {
	planned := map[string][]Edit{"a.ts": {{Path: "a.ts", Span: graph.SpanOn(1, 1, 5), Old: "read", New: "value"}}}
	cands := []Candidate{{ID: "c1", Path: "a.ts", Span: graph.SpanOn(1, 12, 16), Grade: graph.Inferred, Old: "read", New: "value"}}
	for _, tc := range []struct {
		name   string
		proof  proofKind
		want   string
		refuse bool
	}{
		{"the tests fail", proven, "Not tried with the 1 use matched by name only too, as a.ts changed while the tests ran.", false},
		{"the proof fails", unplanned, "so every file was restored but a.ts (it changed since), left as it was found; the text of each file before the edits is in ", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, map[string]string{"a.ts": "read(); x[\"read\"]\n"})
			save := func() { writeFiles(t, root, map[string]string{"a.ts": "my new work\n"}) }
			jobs := &scriptedJobs{script: []testRun{{status: "failed", failed: []string{"svc#TestLoad"}, total: 3}}}
			graphs := &scripted{root: root, proofs: []proofKind{tc.proof}}
			if tc.proof != proven {
				graphs.saved = save
			}
			e := New(Config{Graphs: graphs, Jobs: &savingJobs{jobs, save}, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()}).newCall()
			out, err := e.attempt(context.Background(), trial{r: tools.RefactorRequest{Address: "Col.read", To: "value", Check: true}, root: root,
				members: []graphsvc.Member{{Dir: "."}}, edits: planned, cands: cands,
				check: graphs.check(t, nil)})
			text := out.dropped
			var r *refusal
			if errors.As(err, &r) {
				text = r.msg
			}
			if (err != nil) != tc.refuse || !strings.Contains(text, tc.want) {
				t.Errorf("answered %v %q, want %q", err, text, tc.want)
			}
			if got := readTree(t, root, "a.ts"); got != "my new work\n" || graphs.asked != 1 {
				t.Errorf("a.ts %q after %d proofs", got, graphs.asked)
			}
		})
	}
}

// A refactoring jkd was killed in is put back by the next one asked in its workspace, whose answer
// starts by saying so, a refusal's too.
func TestRefactorRecoversFirst(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"a.ts": "read()\n"})
	e := New(Config{Graphs: &moveGraphs{root: root}, Jobs: &scriptedJobs{}, Journal: verdictJournal{}, StateDir: t.TempDir()})
	if _, err := (writer{}).write(root, e.stateDir(root), []fileChange{{path: "a.ts", to: "a.ts", old: []byte("read()\n"), text: []byte("value()\n")}}); err != nil {
		t.Fatal(err)
	}
	res, err := e.Refactor(context.Background(), tools.RefactorRequest{Op: "rename", Dir: root, Address: "file:none.ts", To: "x.ts"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.Text, "An earlier refactoring, started ") || !strings.Contains(res.Text, "its 1 file was put back as before it: a.ts.") || !strings.Contains(res.Text, "\nNothing was moved: ") {
		t.Errorf("answered %s", res.Text)
	}
	if got := readTree(t, root, "a.ts"); got != "read()\n" {
		t.Errorf("a.ts %q", got)
	}
}
