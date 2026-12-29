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

	"jumpkick.build/jk/internal/callform"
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
// change, refutes it with errors at places, or cannot tell, so that the next job of the jobs' script,
// a build, does; and a graph after it that is as planned but for the proofs that say it is not.
type scripted struct {
	root   string
	proofs []proofStep
	asked  int
	saved  func() // when set, what happens while a proof runs
}

// proofStep is one scripted proof: the pack's answer, and whether the graph after is not as planned.
type proofStep struct {
	protocol.Proof
	unplanned bool
}

var (
	proven    = proofStep{Proof: protocol.Proof{Verdict: protocol.ProofProven, Said: "the project type-checks"}}
	built     = proofStep{Proof: protocol.Proof{Verdict: protocol.ProofUnknown}}
	unplanned = proofStep{Proof: proven.Proof, unplanned: true}
)

// refuted is a pack's proof that finds errors at places.
func refuted(at ...protocol.Location) proofStep {
	p := protocol.Proof{Verdict: protocol.ProofRefuted, Why: "the project does not type-check"}
	for _, l := range at {
		p.Errors = append(p.Errors, protocol.Diagnostic{Severity: protocol.SeverityError, Location: &l})
	}
	return proofStep{Proof: p}
}

func (s *scripted) Settled(context.Context, string) (graphsvc.View, error) {
	return graphsvc.View{Graph: (&tree{root: s.root}).graph(), Root: s.root, Members: []graphsvc.Member{{Dir: "."}}}, nil
}

func (s *scripted) Prove(context.Context, string, string, string, protocol.Change) (protocol.Proof, error) {
	s.asked++
	if s.saved != nil {
		s.saved()
	}
	if s.asked > len(s.proofs) {
		return built.Proof, nil
	}
	return s.proofs[s.asked-1].Proof, nil
}

// check is the check whose proof is scripted.
func (s *scripted) check(t *testing.T) check {
	v, err := s.Settled(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	return check{v: v, what: "the edits", pack: func([]string) (string, string, bool) { return ".", "lang", true },
		planned: func(*graph.Graph, map[string][]Edit, []Candidate) (bool, string) {
			return notPlanned(!s.proofs[s.asked-1].unplanned, "x")
		}}
}

// A use matched by name only is edited unasked only where the compiler points at it. The planned
// edits are tried alone; when they do not prove, they are tried again with the candidates an error
// is at, and those only, for as long as the errors left point at others; every other candidate is
// left as written and listed, though the project compiles with it edited too (it compiles whatever
// an unrelated literal is named). Failing tests edit nothing and undo nothing. A cancelled run is
// not tried again; a rename that proves first time costs one proof.
func TestAttemptEditsByNameOnlyWhereTheCompilerPoints(t *testing.T) {
	const orig = "read(); x[\"read\"]\nlog({ read: 1 });\n  y.read;\n"
	const planned1 = "value(); x[\"read\"]\nlog({ read: 1 });\n  y.read;\n"
	const with3 = "value(); x[\"read\"]\nlog({ read: 1 });\n  y.value;\n"
	const with13 = "value(); x[\"value\"]\nlog({ read: 1 });\n  y.value;\n"
	planned := map[string][]Edit{"a.ts": {{Path: "a.ts", Span: graph.SpanOn(1, 1, 5), Old: "read", New: "value"}}}
	cand := func(id string, line, col int) Candidate {
		return Candidate{ID: id, Path: "a.ts", Span: graph.SpanOn(line, col, col+4), Grade: graph.Inferred, Line: strings.Split(orig, "\n")[line-1], Old: "read", New: "value"}
	}
	c1, c2, c3 := cand("c1", 1, 12), cand("c2", 2, 7), cand("c3", 3, 5)
	cands := []Candidate{c1, c2, c3}
	at := func(line, col int) protocol.Location { return protocol.Location{File: "a.ts", Line: line, Col: col} }
	broken, cut := testRun{status: "failed"}, testRun{status: "cancelled"}
	pass := testRun{status: "succeeded", total: 3}
	none := testRun{status: "succeeded"}
	red := testRun{status: "failed", failed: []string{"svc#TestLoad", "svc#TestRed"}, total: 3}
	for _, c := range []struct {
		name     string
		cands    []Candidate
		check    bool
		proofs   []proofStep
		jobs     []testRun // the builds and the tests, as they run
		tries    []string  // a.ts at each proof
		file     string    // a.ts after
		want     []string
		not      []string
		refusing bool
	}{
		{"proven first time: one proof, the candidates left", cands, false, []proofStep{proven}, nil, []string{planned1}, planned1,
			[]string{"Checked by JumpKick: the project type-checks", "Not done"}, []string{"by name only ("}, false},
		{"proven first time with its tests passing", cands, true, []proofStep{proven}, []testRun{pass}, []string{planned1}, planned1,
			[]string{"Tests of the workspace: 3 passed in 0.0 s (build #7)."}, []string{"by name only ("}, false},
		{"no test ran: said so, not as 0 passed", cands, true, []proofStep{proven}, []testRun{none}, []string{planned1}, planned1,
			[]string{"No tests of the workspace ran (build #7)."}, []string{"0 passed"}, false},
		{"an error at a use: that use alone", cands, false, []proofStep{refuted(at(3, 5)), proven}, nil, []string{planned1, with3}, with3,
			[]string{"Edited by name only (1): a.ts:3 (inferred); the compiler pointed at each when after the edits the project does not type-check.", "Checked by JumpKick: the project type-checks", "Not done"}, nil, false},
		{"an error at the dot before it", cands, false, []proofStep{refuted(at(3, 4)), proven}, nil, []string{planned1, with3}, with3, nil, nil, false},
		{"an error at a use on an edited line, where it now is", cands, false, []proofStep{refuted(at(1, 13), at(3, 5)), proven}, nil, []string{planned1, with13}, with13,
			[]string{"Edited by name only (2): a.ts:1 (inferred), a.ts:3 (inferred)"}, nil, false},
		{"the errors left point at another", cands, false, []proofStep{refuted(at(3, 5)), refuted(at(1, 13)), proven}, nil, []string{planned1, with3, with13}, with13,
			[]string{"Edited by name only (2)"}, nil, false},
		{"an error by its line alone, one use on it", cands, false, []proofStep{refuted(at(3, 0)), proven}, nil, []string{planned1, with3}, with3, nil, nil, false},
		{"an error by its line alone, which the change edited", cands, false, []proofStep{refuted(at(1, 0))}, nil, []string{planned1}, orig,
			[]string{"Nothing was kept"}, nil, true},
		{"an error elsewhere: no use is edited, though all of them would compile", cands, false, []proofStep{refuted(at(1, 1), protocol.Location{File: "b.ts", Line: 3, Col: 5}), proven}, nil, []string{planned1}, orig,
			[]string{"Nothing was kept: after the edits the project does not type-check, so every file was restored.", "Matched by name only, not edited (3):", "  c2 inferred a.ts:2", "The compiler points at none of them; if"},
			[]string{"by name only (1)"}, true},
		{"an error at a use that stays when it is edited", cands, false, []proofStep{refuted(at(3, 5)), refuted(at(3, 5))}, nil, []string{planned1, with3}, orig,
			[]string{"Nothing was kept: after the edits the project does not type-check; edited with the 1 use matched by name only that the compiler pointed at (a.ts:3), after the edits the project does not type-check, so every file was restored.",
				"not edited (2):"}, nil, true},
		{"the build passes only with a use, whose tests fail: kept, with the verdict", cands, true, []proofStep{refuted(at(3, 5)), proven}, []testRun{red}, []string{planned1, with3}, with3,
			[]string{"Edited by name only (1)", "The tests of the workspace failed (the rename is kept", "F TestLoad"}, nil, false},
		{"the tests fail: they say nothing of which use, so none is edited", cands, true, []proofStep{proven, proven}, []testRun{red, pass}, []string{planned1}, planned1,
			[]string{"The tests of the workspace failed (the rename is kept", "F TestLoad", "run the tests again.", "Not done"}, []string{"same call", "Edited by name only ("}, false},
		{"the tests fail with no candidates: kept, with the verdict", nil, true, []proofStep{proven}, []testRun{red}, []string{planned1}, planned1,
			[]string{"The tests of the workspace failed (the rename is kept", "F TestLoad"}, []string{"Nothing was kept", "not kept"}, false},
		{"the references are not the planned ones: no error, so no use", cands, false, []proofStep{unplanned, proven}, nil, []string{planned1}, orig,
			[]string{"Nothing was kept: the project type-checks, but the compiler's references are not the planned ones (x), so every file was restored."}, nil, true},
		{"no candidates: one attempt, restored", nil, false, []proofStep{built}, []testRun{broken}, []string{planned1}, orig,
			[]string{"Nothing was kept: after the edits the build failed, so every file was restored.", "E keys.ts:5:12"}, []string{"by name only"}, true},
		{"cancelled: not tried again", cands, false, []proofStep{built}, []testRun{cut}, []string{planned1}, orig,
			[]string{"was cancelled before it finished, so every file was restored; nothing says the edits are wrong, so ask again."}, []string{"by name only"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			fn := filepath.Join(root, "a.ts")
			if err := os.WriteFile(fn, []byte(orig), 0o644); err != nil {
				t.Fatal(err)
			}
			graphs := &scripted{root: root, proofs: c.proofs}
			var tries []string
			graphs.saved = func() { tries = append(tries, readTree(t, root, "a.ts")) }
			jobs := &scriptedJobs{script: c.jobs}
			e := New(Config{Graphs: graphs, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()}).newCall()
			tr := trial{r: tools.RefactorRequest{Address: "Col.read", To: "value", Check: c.check}, root: root,
				members: []graphsvc.Member{{Dir: "."}}, edits: planned, cands: c.cands, check: graphs.check(t)}
			out, err := e.attempt(context.Background(), tr)
			var text string
			var r *refusal
			switch {
			case errors.As(err, &r):
				text = r.msg
			case err != nil:
				t.Fatal(err)
			default:
				text = out.render([]string{"Renamed Col.read to value: 1 edit in 1 file."}, without(c.cands, out.taken), time.Now(), "Not done: c1 is left.", "Nothing is left.")
			}
			if (r != nil) != c.refusing {
				t.Errorf("refused %v, want %v:\n%s", r != nil, c.refusing, text)
			}
			if !slices.Equal(tries, c.tries) {
				t.Errorf("proven with a.ts as %q, want %q", tries, c.tries)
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
			graphs := &scripted{root: root, proofs: []proofStep{proven}}
			e := New(Config{Graphs: graphs, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()}).newCall()
			r := tools.RefactorRequest{Op: c.op, Address: "Col.read", To: "value", Check: c.check}
			move := c.op == "rename:move"
			if move {
				r.Op = "rename"
			}
			out, err := e.attempt(context.Background(), trial{r: r, root: root, members: []graphsvc.Member{{Dir: "."}}, edits: planned, cands: c.cands, move: move,
				check: graphs.check(t)})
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
			graphs := &scripted{root: root, proofs: []proofStep{proven}}
			e := New(Config{Graphs: graphs, Jobs: jobs, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()}).newCall()
			out, err := e.attempt(context.Background(), trial{r: tools.RefactorRequest{Address: "Col.read", To: "value"}, root: root,
				members: []graphsvc.Member{{Dir: "."}}, edits: edits,
				check: graphs.check(t)})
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
		proof  proofStep
		want   string
		refuse bool
	}{
		{"the tests fail", proven, "The tests of the workspace failed (the rename is kept", false},
		{"the proof fails, at a use", refuted(protocol.Location{File: "a.ts", Line: 1, Col: 13}), "so every file was restored but a.ts (it changed since), left as it was found; the text of each file before the edits is in ", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeFiles(t, root, map[string]string{"a.ts": "read(); x[\"read\"]\n"})
			save := func() { writeFiles(t, root, map[string]string{"a.ts": "my new work\n"}) }
			jobs := &scriptedJobs{script: []testRun{{status: "failed", failed: []string{"svc#TestLoad"}, total: 3}}}
			graphs := &scripted{root: root, proofs: []proofStep{tc.proof}}
			if tc.refuse {
				graphs.saved = save
			}
			e := New(Config{Graphs: graphs, Jobs: &savingJobs{jobs, save}, Journal: scriptedJournal{jobs: jobs}, StateDir: t.TempDir()}).newCall()
			out, err := e.attempt(context.Background(), trial{r: tools.RefactorRequest{Address: "Col.read", To: "value", Check: true}, root: root,
				members: []graphsvc.Member{{Dir: "."}}, edits: planned, cands: cands,
				check: graphs.check(t)})
			text := out.tests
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

// Where a build's errors are: at their column only on a line every compiler counts alike, else on
// the line; a warning is no error.
func TestBuildFailurePlaces(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"a.x": "plain read\n\ttab read\n\u00e9 read\n"})
	fn := filepath.Join(root, "a.x")
	e := New(Config{Journal: verdictJournal{}, StateDir: t.TempDir()})
	run := tools.Run{Status: "failed", Findings: []tools.Finding{{File: fn, Line: 1, Col: 7, Error: true}, {File: fn, Line: 1, Col: 7},
		{File: fn, Line: 2, Col: 13, Error: true}, {File: fn, Line: 3, Col: 3, Error: true}, {File: filepath.Join(root, "gone.x"), Line: 1, Col: 1, Error: true}}}
	want := []place{{fn, 1, 7}, {fn, 2, 0}, {fn, 3, 0}, {filepath.Join(root, "gone.x"), 1, 0}}
	if got := e.buildFailure(context.Background(), run, "the edits").at; !slices.Equal(got, want) {
		t.Errorf("at %v, want %v", got, want)
	}
}

// A refusal over files without exact facts says the pass that reads them failed, and why, when it
// did: that a project does not compile is said only when nothing else is known.
func TestBlindRefusalSaysTheFailedPass(t *testing.T) {
	ms := []graphsvc.Member{{Dir: "."}, {Dir: "web"}}
	blind := blindRefusal("Nothing was edited", "Col.read", []string{"web/b.x", "web/a.x", "web/b.x"})
	for _, c := range []struct {
		name      string
		err       error
		failed    map[string]string
		want, not string
	}{
		{"no pass failed", blind, nil, "Nothing was edited: 2 files that may use Col.read have no exact facts for their content (web/a.x, web/b.x): it did not compile, or changed since the build.", "jk's own"},
		{"another member's failed", blind, map[string]string{".": "x"}, "it did not compile", "jk's own"},
		{"its member's failed", blind, map[string]string{"web": "tool.isIt is not a function."}, "(web/a.x, web/b.x): jk's own reading of member web with its type checker failed, which says nothing of whether the project compiles: tool.isIt is not a function.", "did not compile"},
		{"another refusal", refuse("Nothing was edited: no"), map[string]string{"web": "x"}, "Nothing was edited: no", "jk's own"},
	} {
		got := passFailed(graphsvc.View{Members: ms, Failed: c.failed}, c.err).Error()
		if !strings.Contains(got, c.want) || strings.Contains(got, c.not) {
			t.Errorf("%s: %s", c.name, got)
		}
	}
}

// A property that a value written in place sets by its name has no name of its own: its rename is
// refused with the one to make, or, of a type outside the workspace, with that said.
func TestRenameOfAPropertySetInPlace(t *testing.T) {
	const opts, lit, lib = "x . . . o/Opts#", "x . . . o/base.", "x lib o 1 o/Lib#"
	for name, c := range map[string]struct{ to, want string }{
		"a type of the workspace": {opts + "port.", "sets Opts.port by its name, so it has no name of its own; rename that: jk code rename Opts.port socket."},
		"a type with no name":     {"local 1", "sets port by its name, a member of a type with no name (o/a.x:1); rename both by hand."},
		"a type outside it":       {lib + "port.", "sets o.Lib.port by its name, which the workspace does not declare."},
	} {
		tr := &tree{t: t, root: t.TempDir()}
		f := tr.file("o/a.x", "type Opts port\nbase port\n", graph.Exact)
		f.Decls = []graph.Decl{
			{Symbol: opts, Kind: graph.KindInterface, Name: "Opts", Span: graph.SpanOn(1, 6, 10)},
			{Symbol: opts + "port.", Parent: opts, Kind: graph.KindProperty, Subkind: "type-member", Name: "port", Span: graph.SpanOn(1, 11, 15)},
			{Symbol: "local 1", Parent: opts, Kind: graph.KindProperty, Subkind: "type-member", Name: "port", Span: graph.SpanOn(1, 11, 15)},
			{Symbol: lit, Kind: graph.KindConstant, Name: "base", Span: graph.SpanOn(2, 1, 5)},
			{Symbol: lit + "port.", Parent: lit, Kind: graph.KindProperty, Name: "port", Span: graph.SpanOn(2, 6, 10)},
		}
		f.Refs = []graph.Ref{{From: lit, To: c.to, Rel: graph.RelWrite, Span: graph.SpanOn(2, 6, 10)}}
		_, err := planRename(tr.graph(), tr.root, nil, nil, "base.port", "socket", noneBuilt, callform.CLI)
		if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "o/a.x:2") {
			t.Errorf("%s: %v\nwant %q", name, err, c.want)
		}
	}
}
