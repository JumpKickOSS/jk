package journal

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/phases"
	"jumpkick.build/jk/protocol"
)

// Recorder records one job. The daemon tees every event of the job into Consume, in order, and
// calls Close when the job is gone. Consuming job-finished settles the record synchronously:
// when Consume returns, record.json, the results file and the histories are written, so the
// daemon may answer the submit with paths that already hold the run.
//
// A Recorder is safe for concurrent use, but events must arrive in the job's order.
type Recorder struct {
	j      *Journal
	ws     *wsState
	rec    *Record
	acc    *accumulator
	dir    string
	latest string

	mu           sync.Mutex
	details      *os.File
	buf          []byte
	written      int64
	flushPending bool
	timer        *time.Timer
	settled      bool
	err          error
	consumed     time.Duration // in Consume, when phases are traced
}

// BuildNumber is the run's number in its workspace.
func (r *Recorder) BuildNumber() int64 { return r.rec.BuildNumber }

// RunDir is the run's directory.
func (r *Recorder) RunDir() string { return r.dir }

// DetailsPath is the run's details transcript.
func (r *Recorder) DetailsPath() string { return filepath.Join(r.dir, DetailsFile) }

// ResultsPath is the run's own copy of the results file.
func (r *Recorder) ResultsPath() string { return filepath.Join(r.dir, ResultsFile) }

// LatestResultsPath is the latest copy of the results file ("" when none is written, as for a
// run cancelled before any step came to a result).
func (r *Recorder) LatestResultsPath() string { return r.latest }

// Rerun is what the job settling with out says to run next (journal.Rerun over the record so
// far, which out settles): the daemon puts it on the outcome before job-finished is sent.
func (r *Recorder) Rerun(out protocol.JobOutcome) *protocol.Rerun {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.acc == nil { // settled
		return nil
	}
	rec := *r.rec
	rec.Status, rec.State, rec.Error = out.Status, StateFinished, out.Error
	return Rerun(&rec, &TestReport{Cases: r.acc.cases})
}

// Err is the first error the recorder hit writing the run. Recording is best-effort: an error
// never reaches the job, but the daemon may log it.
func (r *Recorder) Err() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

func (r *Recorder) fail(err error) {
	if err != nil && r.err == nil {
		r.err = err
	}
}

// Consume records one event of the job.
func (r *Recorder) Consume(e protocol.JobEvent) {
	if e == nil {
		return
	}
	if phases.On() {
		t0 := time.Now()
		defer func() { r.mu.Lock(); r.consumed += time.Since(t0); r.mu.Unlock() }()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.settled {
		return
	}
	now := r.j.nowMs()
	if !r.spilled(e) {
		r.writeDetails(e)
	}
	r.acc.apply(e, now)
	if _, ok := e.(*protocol.JobFinished); ok {
		r.settle(StateFinished, "")
	}
}

// Close ends recording. A job whose job-finished never arrived (the daemon dropped it, or is
// shutting down) is settled incomplete. Close is idempotent.
func (r *Recorder) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.settled {
		r.settle(StateIncomplete, "the job ended without a finish")
	}
	return r.err
}

// spilled says whether e is a case the accumulator spills (a passed or skipped one): its line in
// the spill is its record, and the details transcript, a run's story, would grow by every case of
// a suite of millions.
func (r *Recorder) spilled(e protocol.JobEvent) bool {
	tc, ok := e.(*protocol.TestCase)
	return ok && r.acc.spill != nil && tc.Result.Outcome != protocol.TestFailed && tc.Result.Outcome != protocol.TestAborted
}

// writeDetails appends one event to the transcript buffer. Past MaxDetailsBytes, output lines are
// dropped and counted; structural events are always kept.
func (r *Recorder) writeDetails(e protocol.JobEvent) {
	line, err := json.Marshal(e)
	if err != nil {
		r.fail(err)
		return
	}
	if _, isOutput := e.(*protocol.Output); isOutput && r.written+int64(len(r.buf))+int64(len(line)) > r.j.opts.MaxDetailsBytes {
		r.rec.OutputDropped++
		return
	}
	r.buf = append(r.buf, line...)
	r.buf = append(r.buf, '\n')
	if len(r.buf) >= 64<<10 {
		r.flushLocked()
		return
	}
	if !r.flushPending {
		r.flushPending = true
		r.timer = time.AfterFunc(r.j.opts.FlushInterval, func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.flushLocked()
		})
	}
}

func (r *Recorder) flushLocked() {
	r.flushPending = false
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	if r.acc != nil && r.acc.spill != nil {
		r.acc.spill.flush() // what a crash leaves of the cases is what it leaves of the transcript
	}
	if len(r.buf) == 0 || r.details == nil {
		return
	}
	n, err := r.details.Write(r.buf)
	r.written += int64(n)
	r.fail(err)
	r.buf = r.buf[:0]
}

// settle writes the run's files in commit order: transcript, tests, results, histories, and the
// record last.
func (r *Recorder) settle(state RunState, reason string) {
	defer phases.Mark("journal.settle", time.Now(), "consumeUs", r.consumed.Microseconds())
	r.settled = true
	r.flushLocked()
	if r.details != nil {
		r.fail(r.details.Close())
		r.details = nil
	}
	if state == StateIncomplete && r.rec.FinishedAt == 0 {
		r.rec.FinishedAt = r.j.nowMs()
		if r.rec.StartedAt > 0 {
			r.rec.DurationMs = r.rec.FinishedAt - r.rec.StartedAt
		}
	}
	r.acc.finish(state, reason)
	if r.rec.Status == protocol.JobCancelled && !r.acc.acted {
		// Cancelled before any step came to a result (its client went away at once): the latest
		// results file keeps the report of the run that did something. The run's own copy is
		// still written.
		r.latest = ""
	}
	t0 := time.Now()
	tail := r.j.resultsTail(r.rec, filepath.Join(r.dir, ResultsFile), r.latest)
	r.fail(r.j.finalizeFiles(r.ws, r.rec, r.acc.report(), r.latest, tail, false))
	t1 := time.Now()
	r.fail(r.j.writeRecord(r.ws.key, r.rec))
	t2 := time.Now()
	r.j.setSummary(r.ws, r.rec)
	r.j.mu.Lock()
	delete(r.j.live, r)
	r.j.mu.Unlock()
	_, err := r.j.pruneWorkspace(r.ws)
	r.fail(err)
	if phases.On() {
		phases.Mark("journal.parts", t0, "finalizeUs", t1.Sub(t0).Microseconds(), "recordUs", t2.Sub(t1).Microseconds(), "pruneUs", time.Since(t2).Microseconds())
	}
	// Everything is on disk: the cases and containers go with the accumulator, which a daemon
	// that keeps the settled job for late attachers would otherwise hold for every run.
	r.acc = nil
	r.buf = nil
}

// finalizeFiles writes a settled run's tests, results file and history rows. latest, when set,
// gets a copy of the results file; tail, when set, ends it (ResultsTail). held says the caller
// holds the workspace lock (j.lock).
func (j *Journal) finalizeFiles(ws *wsState, rec *Record, tr *TestReport, latest, tail string, held bool) error {
	dir := j.runDir(ws.key, rec.BuildNumber)
	var errs []error
	if tr.spill != nil {
		// The history reads the spill, which tests.jsonl then takes the place of.
		if !held {
			unlock := j.lock(ws)
			errs = append(errs, j.appendTestHistory(ws, rec, tr))
			unlock()
		} else {
			errs = append(errs, j.appendTestHistory(ws, rec, tr))
		}
		if tr.empty() {
			tr.spill.remove()
		} else {
			errs = append(errs, tr.spill.writeTests(filepath.Join(dir, TestsFile), tr.Cases, tr.Containers))
		}
	} else if !tr.empty() {
		errs = append(errs, writeTests(filepath.Join(dir, TestsFile), tr))
	}
	md := Render(rec, tr, RenderOptions{
		DetailsPath: filepath.Join(dir, DetailsFile),
		ResultsPath: latestOr(latest, filepath.Join(dir, ResultsFile)),
		MaxBytes:    j.opts.ResultsMaxBytes,
	})
	if tail != "" {
		md += "\n" + tail
	}
	body := append([]byte(bom), md...)
	errs = append(errs, cas.WriteFileAtomic(filepath.Join(dir, ResultsFile), body, 0o600))
	errs = append(errs, cas.WriteFileAtomic(filepath.Join(dir, ProblemsFile), []byte(AgentProblems(rec, tr, "", 0)), 0o600))
	if latest != "" {
		if err := os.MkdirAll(filepath.Dir(latest), 0o755); err != nil {
			errs = append(errs, err)
		} else {
			errs = append(errs, cas.WriteFileFunc(latest, 0o600, func(f *os.File) error {
				// The project may lie where others may read what is made in it.
				if err := osfile.OwnerOnly(f.Name()); err != nil {
					return err
				}
				_, err := f.Write(body)
				return err
			}))
		}
	}
	if !held {
		defer j.lock(ws)()
	}
	if tr.spill == nil {
		errs = append(errs, j.appendTestHistory(ws, rec, tr))
	}
	if rec.State == StateFinished {
		errs = append(errs, j.appendStepHistory(ws, rec))
	}
	return errors.Join(errs...)
}

func latestOr(latest, own string) string {
	if latest != "" {
		return latest
	}
	return own
}

// bom leads both copies of the results file: PowerShell 5.1 reads a file without one in the
// ANSI codepage, so "—" would read back as mojibake. Files jk parses again carry none.
const bom = "\uFEFF"

func writeTests(path string, tr *TestReport) error {
	var out []byte
	for i := range tr.Containers {
		b, err := json.Marshal(struct {
			Kind string `json:"kind"`
			ContainerRecord
		}{"container", tr.Containers[i]})
		if err != nil {
			return err
		}
		out = append(append(out, b...), '\n')
	}
	for i := range tr.Cases {
		b, err := json.Marshal(struct {
			Kind string `json:"kind"`
			CaseRecord
		}{"case", tr.Cases[i]})
		if err != nil {
			return err
		}
		out = append(append(out, b...), '\n')
	}
	return cas.WriteFileAtomic(path, out, 0o600)
}

// readTests reads a run's tests.jsonl as a summarized report (model.go): the cases a report
// shows, the containers it keeps, the slowest of the rest, and the counts of every case.
func readTests(path string) (*TestReport, error) {
	f, err := osfile.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	tr := &TestReport{summarized: true}
	c := newCounter()
	var slow []CaseRecord
	err = eachLine(f, 16<<20, func(line []byte) {
		var k struct {
			Kind string `json:"kind"`
		}
		if json.Unmarshal(line, &k) != nil {
			return
		}
		switch k.Kind {
		case "case":
			var cr CaseRecord
			if json.Unmarshal(line, &cr) != nil {
				return
			}
			c.addCase(&cr)
			switch {
			case cr.Result.Outcome == protocol.TestFailed || cr.Result.Outcome == protocol.TestAborted || cr.Rerun:
				tr.Cases = append(tr.Cases, cr)
			case cr.Result.ReplayedFrom == 0 && cr.Result.DurationMs >= slowMs:
				cr.Result.Output, cr.Result.Stack = "", ""
				slow = append(slow, cr)
				if len(slow) >= 2*maxSlowKept {
					sort.SliceStable(slow, func(a, b int) bool { return slow[a].Result.DurationMs > slow[b].Result.DurationMs })
					slow = slices.Clip(slow[:maxSlowKept])
				}
			}
		case "container":
			var cr ContainerRecord
			if json.Unmarshal(line, &cr) != nil {
				return
			}
			c.addContainer(&cr)
			if !spillsContainer(cr.Result) {
				tr.Containers = append(tr.Containers, cr)
			}
		}
	})
	sort.SliceStable(slow, func(a, b int) bool { return slow[a].Result.DurationMs > slow[b].Result.DurationMs })
	tr.Slow = slow[:min(len(slow), maxSlowKept)]
	tr.counts = c.result()
	return tr, err
}
