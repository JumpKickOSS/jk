package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// Marks in a test's history, one per run it ran in, oldest first.
const (
	MarkPassed        = 'P'
	MarkFailed        = 'F'
	MarkSkipped       = 'S'
	MarkAborted       = 'A'
	MarkPassedOnRerun = 'R' // failed, then passed on a later attempt, or on a re-run under the same inputs
	// MarkReleased is where the test was released from quarantine: no count of re-run passes
	// looks at the runs before it.
	MarkReleased = '|'
)

// durationsKept is how many recent walls a test's history keeps.
const durationsKept = 10

// TestHistory is one test's recent runs: a case, or a container (Test.Case empty).
type TestHistory struct {
	Member    string          `json:"member"`
	Test      protocol.TestID `json:"test"`
	History   string          `json:"history"`
	Durations []int64         `json:"durations,omitempty"` // newest last; replayed runs are not timed
	LastBuild int64           `json:"lastBuild"`
	LastAt    int64           `json:"lastAt"`
}

func historyKey(member string, t protocol.TestID) string { return member + "\x00" + testKey(t) }

func (j *Journal) readTestHistory(ws *wsState) (map[string]*TestHistory, []string) {
	out := map[string]*TestHistory{}
	var order []string
	f, err := osfile.Open(filepath.Join(j.wsDir(ws.key), testHistoryFile))
	if err != nil {
		return out, order
	}
	defer f.Close()
	_ = eachLine(f, 4<<20, func(line []byte) {
		var h TestHistory
		if json.Unmarshal(line, &h) != nil {
			return
		}
		k := historyKey(h.Member, h.Test)
		if _, dup := out[k]; !dup {
			order = append(order, k)
		}
		out[k] = &h
	})
	return out, order
}

// eachLine calls fn with every line of r up to max bytes. A longer line is skipped, not the end
// of the file (bufio.Scanner stops there, and a history rewritten from what it read would lose
// every line after it). A last line without its newline is passed too; fn drops what does not
// parse.
func eachLine(r io.Reader, max int, fn func([]byte)) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var long []byte
	skipping := false
	for {
		chunk, err := br.ReadSlice('\n')
		switch {
		case skipping:
		case len(long)+len(chunk) > max:
			skipping, long = true, long[:0]
		case err == bufio.ErrBufferFull || long != nil:
			long = append(long, chunk...)
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		line := chunk
		if long != nil {
			line = long
		}
		if !skipping && len(line) > 0 {
			fn(bytes.TrimSuffix(line, []byte{'\n'}))
		}
		skipping, long = false, nil
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

// appendTestHistory adds the run's outcome to each test's history. Caller holds the workspace lock (j.lock).
func (j *Journal) appendTestHistory(ws *wsState, rec *Record, tr *TestReport) error {
	if tr == nil || len(tr.Cases)+len(tr.Containers) == 0 {
		return nil
	}
	hist, order := j.readTestHistory(ws)
	at := rec.FinishedAt
	if at == 0 {
		at = j.nowMs()
	}
	add := func(member string, id protocol.TestID, mark byte, ms int64, timed bool) {
		k := historyKey(member, id)
		h, ok := hist[k]
		if !ok {
			h = &TestHistory{Member: member, Test: id}
			hist[k] = h
			order = append(order, k)
		}
		if h.LastBuild == rec.BuildNumber {
			// One mark per run: a parameterised case's rows share a key; one failure fails it.
			if n := len(h.History); n > 0 && (mark == MarkFailed || mark == MarkAborted) {
				h.History = h.History[:n-1] + string(mark)
			}
			return
		}
		h.History += string(mark)
		if over := len(h.History) - j.opts.TestHistoryRuns; over > 0 {
			h.History = h.History[over:]
		}
		if timed {
			h.Durations = append(h.Durations, ms)
			if over := len(h.Durations) - durationsKept; over > 0 {
				h.Durations = h.Durations[over:]
			}
		}
		h.LastBuild, h.LastAt = rec.BuildNumber, at
	}
	for _, c := range tr.Cases {
		var mark byte
		switch c.Result.Outcome {
		case protocol.TestPassed:
			mark = MarkPassed
			if c.Rerun {
				mark = MarkPassedOnRerun
			}
		case protocol.TestFailed:
			mark = MarkFailed
		case protocol.TestSkipped:
			mark = MarkSkipped
		case protocol.TestAborted:
			mark = MarkAborted
		default:
			continue
		}
		replayed := c.Result.ReplayedFrom != 0
		if replayed {
			continue // its outcome is an earlier run's, already in the history
		}
		add(c.Member, protocol.TestID{Container: c.Result.Test.Container, Case: c.Result.Test.Case}, mark, c.Result.DurationMs, mark != MarkSkipped)
	}
	for _, c := range tr.Containers {
		res := c.Result
		if res.ReplayedFrom != 0 {
			continue
		}
		mark := byte(MarkPassed)
		switch {
		case res.PassedOnRerun:
			mark = MarkPassedOnRerun
		case res.Failed > 0:
			mark = MarkFailed
		case res.Tests > 0 && res.Skipped == res.Tests:
			mark = MarkSkipped
		}
		add(c.Member, protocol.TestID{Container: res.Container}, mark, res.DurationMs, mark != MarkSkipped)
	}
	// Tests not seen within the retention age are gone from the code, or from the runs kept.
	cutoff := j.nowMs() - j.opts.MaxAge.Milliseconds()
	var out []byte
	for _, k := range order {
		h := hist[k]
		if h.LastAt < cutoff {
			continue
		}
		b, err := json.Marshal(h)
		if err != nil {
			return err
		}
		out = append(append(out, b...), '\n')
	}
	return cas.WriteFileAtomic(filepath.Join(j.wsDir(ws.key), testHistoryFile), out, 0o600)
}

// FlakyQuery selects flaky tests.
type FlakyQuery struct {
	Window int    // runs of each test looked at, newest; default 20
	Member string // only this member
	Limit  int    // default 50
}

// FlakyTest is a test whose recent runs disagree with each other. Reruns counts runs where it
// failed and then passed on a later attempt; Flips counts changes between passing and failing
// across runs (skips ignored). A test is listed when it passed on a rerun at least once, or
// flipped twice or more (pass, fail, pass): one flip is a break or a fix, not flakiness.
type FlakyTest struct {
	Member    string          `json:"member"`
	Test      protocol.TestID `json:"test"`
	History   string          `json:"history"`
	Runs      int             `json:"runs"`
	Reruns    int             `json:"reruns"`
	Flips     int             `json:"flips"`
	LastBuild int64           `json:"lastBuild"`
}

// Flaky lists a workspace's flaky tests, most reruns first, then most flips.
func (j *Journal) Flaky(workspace string, q FlakyQuery) ([]FlakyTest, error) {
	ws, _ := j.workspace(workspace, false)
	if ws == nil {
		return nil, nil
	}
	if q.Window <= 0 {
		q.Window = 20
	}
	if q.Limit <= 0 {
		q.Limit = 50
	}
	ws.mu.Lock()
	hist, order := j.readTestHistory(ws)
	ws.mu.Unlock()
	var out []FlakyTest
	for _, k := range order {
		h := hist[k]
		if q.Member != "" && h.Member != q.Member {
			continue
		}
		marks := h.History
		if len(marks) > q.Window {
			marks = marks[len(marks)-q.Window:]
		}
		reruns, flips := flakiness(marks)
		if reruns == 0 && flips < 2 {
			continue
		}
		out = append(out, FlakyTest{Member: h.Member, Test: h.Test, History: marks, Runs: len(marks), Reruns: reruns, Flips: flips, LastBuild: h.LastBuild})
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].Reruns != out[b].Reruns {
			return out[a].Reruns > out[b].Reruns
		}
		if out[a].Flips != out[b].Flips {
			return out[a].Flips > out[b].Flips
		}
		return out[a].LastBuild > out[b].LastBuild
	})
	if len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, nil
}

func flakiness(marks string) (reruns, flips int) {
	var last byte
	for i := 0; i < len(marks); i++ {
		m := marks[i]
		var v byte
		switch m {
		case MarkPassedOnRerun:
			reruns++
			v = 'P'
		case MarkPassed:
			v = 'P'
		case MarkFailed, MarkAborted:
			v = 'F'
		default:
			continue
		}
		if last != 0 && v != last {
			flips++
		}
		last = v
	}
	return reruns, flips
}

// SlowQuery selects the slowest tests or steps.
type SlowQuery struct {
	Member string
	MinMs  int64 // default 1000
	Limit  int   // default 10
	// Containers ranks test containers instead of cases (tests only).
	Containers bool
}

// SlowTest is a test ranked by the median of its recent walls.
type SlowTest struct {
	Member    string          `json:"member"`
	Test      protocol.TestID `json:"test"`
	MedianMs  int64           `json:"medianMs"`
	LastMs    int64           `json:"lastMs"`
	Samples   int             `json:"samples"`
	LastBuild int64           `json:"lastBuild"`
}

// SlowestTests ranks a workspace's tests by their median recent wall.
func (j *Journal) SlowestTests(workspace string, q SlowQuery) ([]SlowTest, error) {
	ws, _ := j.workspace(workspace, false)
	if ws == nil {
		return nil, nil
	}
	if q.MinMs <= 0 {
		q.MinMs = 1000
	}
	if q.Limit <= 0 {
		q.Limit = 10
	}
	ws.mu.Lock()
	hist, order := j.readTestHistory(ws)
	ws.mu.Unlock()
	var out []SlowTest
	for _, k := range order {
		h := hist[k]
		if (h.Test.Case == "") != q.Containers || len(h.Durations) == 0 {
			continue
		}
		if q.Member != "" && h.Member != q.Member {
			continue
		}
		med := median(h.Durations)
		if med < q.MinMs {
			continue
		}
		out = append(out, SlowTest{Member: h.Member, Test: h.Test, MedianMs: med, LastMs: h.Durations[len(h.Durations)-1], Samples: len(h.Durations), LastBuild: h.LastBuild})
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].MedianMs > out[b].MedianMs })
	if len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, nil
}

func median(v []int64) int64 {
	if len(v) == 0 {
		return 0
	}
	s := slices.Clone(v)
	slices.Sort(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// StepRun is one finished run's step walls: a line of step-history.jsonl. Frontier is the members
// that did work (ran a step that was not a cache hit), the work set beside each step.
type StepRun struct {
	Build    int64        `json:"build"`
	Job      int64        `json:"job,omitempty"`
	At       int64        `json:"at"`
	Shape    string       `json:"shape"`
	Status   string       `json:"status"`
	Frontier []string     `json:"frontier,omitempty"`
	Steps    []StepSample `json:"steps"`
}

// StepSample is one step's wall in one run. Shape, Build and At repeat the run's in a query
// answer; in the file they sit on the run.
type StepSample struct {
	Member      string `json:"member"`
	Step        string `json:"step"`
	Kind        string `json:"kind,omitempty"`
	Stage       string `json:"stage,omitempty"`
	Status      string `json:"status"`
	DurationMs  int64  `json:"ms"`
	WaitMs      int64  `json:"waitMs,omitempty"`
	HoldMs      int64  `json:"holdMs,omitempty"`
	PredictedMs int64  `json:"predictedMs,omitempty"`
	Rung        string `json:"rung,omitempty"`
	Suspended   bool   `json:"suspended,omitempty"`
	Build       int64  `json:"build,omitempty"`
	At          int64  `json:"at,omitempty"`
	Shape       string `json:"shape,omitempty"`
}

// appendStepHistory appends the run's step walls. Caller holds the workspace lock (j.lock).
func (j *Journal) appendStepHistory(ws *wsState, rec *Record) error {
	run := StepRun{Build: rec.BuildNumber, Job: rec.Job, At: rec.FinishedAt, Shape: rec.Shape, Status: string(rec.Status)}
	frontier := map[string]bool{}
	for _, m := range rec.Members {
		for _, s := range m.Steps {
			switch s.Status {
			case "", "running", StatusInterrupted:
				continue
			}
			run.Steps = append(run.Steps, StepSample{
				Member: m.Member, Step: s.Step, Kind: s.Kind, Stage: s.Stage, Status: s.Status,
				DurationMs: s.DurationMs, WaitMs: s.WaitMs, HoldMs: s.HoldMs, PredictedMs: s.PredictedMs,
				Rung: s.Rung, Suspended: s.Suspended,
			})
			if s.Status != "cached" && s.Status != "skipped" && !frontier[m.Member] {
				frontier[m.Member] = true
				run.Frontier = append(run.Frontier, m.Member)
			}
		}
	}
	if len(run.Steps) == 0 {
		return nil
	}
	b, err := json.Marshal(&run)
	if err != nil {
		return err
	}
	path := filepath.Join(j.wsDir(ws.key), stepHistoryFile)
	f, err := osfile.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	line := append(b, '\n')
	// Start on a fresh line: a crash mid-append leaves a torn last line that would otherwise
	// swallow this one.
	if fi, err := f.Stat(); err == nil && fi.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, fi.Size()-1); err == nil && last[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	_, werr := f.Write(line)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return werr
	}
	// Compact: past twice the runs kept, rewrite the newest.
	runs := j.readStepRuns(ws)
	if len(runs) > 2*j.opts.StepHistoryRuns {
		runs = runs[len(runs)-j.opts.StepHistoryRuns:]
		var out []byte
		for i := range runs {
			b, err := json.Marshal(&runs[i])
			if err != nil {
				return err
			}
			out = append(append(out, b...), '\n')
		}
		return cas.WriteFileAtomic(path, out, 0o600)
	}
	return nil
}

// readStepRuns reads the step history, oldest first.
func (j *Journal) readStepRuns(ws *wsState) []StepRun {
	f, err := osfile.Open(filepath.Join(j.wsDir(ws.key), stepHistoryFile))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []StepRun
	_ = eachLine(f, 16<<20, func(line []byte) {
		var r StepRun
		if json.Unmarshal(line, &r) == nil {
			out = append(out, r)
		}
	})
	return out
}

// StepRuns returns the workspace's recorded runs, newest first, at most limit (0: all kept).
func (j *Journal) StepRuns(workspace string, limit int) []StepRun {
	ws, _ := j.workspace(workspace, false)
	if ws == nil {
		return nil
	}
	ws.mu.Lock()
	runs := j.readStepRuns(ws)
	ws.mu.Unlock()
	slices.Reverse(runs)
	if limit > 0 && len(runs) > limit {
		runs = runs[:limit]
	}
	return runs
}

// StepQuery selects step samples. Empty fields match anything.
type StepQuery struct {
	Member string
	Step   string
	Kind   string
	Shape  string
	Status []string // e.g. succeeded; empty: any
	// Unsuspended leaves out walls a suspension or clock gap ran across.
	Unsuspended bool
	Limit       int // default 7
}

// StepHistory returns the samples matching q, newest first: the stored history the ETA model
// prices a step from.
func (j *Journal) StepHistory(workspace string, q StepQuery) []StepSample {
	if q.Limit <= 0 {
		q.Limit = 7
	}
	var out []StepSample
	for _, run := range j.StepRuns(workspace, 0) {
		if q.Shape != "" && run.Shape != q.Shape {
			continue
		}
		for _, s := range run.Steps {
			if (q.Member != "" && s.Member != q.Member) || (q.Step != "" && s.Step != q.Step) || (q.Kind != "" && s.Kind != q.Kind) {
				continue
			}
			if len(q.Status) > 0 && !slices.Contains(q.Status, s.Status) {
				continue
			}
			if q.Unsuspended && s.Suspended {
				continue
			}
			s.Build, s.At, s.Shape = run.Build, run.At, run.Shape
			out = append(out, s)
			if len(out) == q.Limit {
				return out
			}
		}
	}
	return out
}

// SlowStep is a step ranked by the median of its recent walls that did work (not cache hits, not
// suspended).
type SlowStep struct {
	Member   string `json:"member"`
	Step     string `json:"step"`
	Kind     string `json:"kind,omitempty"`
	MedianMs int64  `json:"medianMs"`
	LastMs   int64  `json:"lastMs"`
	Samples  int    `json:"samples"`
}

// SlowestSteps ranks a workspace's steps by median wall over the step history.
func (j *Journal) SlowestSteps(workspace string, q SlowQuery) []SlowStep {
	if q.Limit <= 0 {
		q.Limit = 10
	}
	type acc struct {
		s     SlowStep
		walls []int64
	}
	by := map[string]*acc{}
	var order []string
	for _, run := range j.StepRuns(workspace, 0) { // newest first
		for _, s := range run.Steps {
			if s.Status != "succeeded" && s.Status != "failed" || s.Suspended {
				continue
			}
			if q.Member != "" && s.Member != q.Member {
				continue
			}
			k := s.Member + "\x00" + s.Step
			a, ok := by[k]
			if !ok {
				a = &acc{s: SlowStep{Member: s.Member, Step: s.Step, Kind: s.Kind, LastMs: s.DurationMs}}
				by[k] = a
				order = append(order, k)
			}
			if len(a.walls) < durationsKept {
				a.walls = append(a.walls, s.DurationMs)
			}
		}
	}
	var out []SlowStep
	for _, k := range order {
		a := by[k]
		a.s.MedianMs = median(a.walls)
		a.s.Samples = len(a.walls)
		if a.s.MedianMs < q.MinMs {
			continue
		}
		out = append(out, a.s)
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].MedianMs > out[b].MedianMs })
	if len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out
}

func joinTest(t protocol.TestID) string {
	s := strings.Join(t.Container, ".")
	if t.Case != "" {
		if s != "" {
			s += "."
		}
		s += t.Case
	}
	return s
}

// TestMarks are the history marks of member's container (its outermost name), oldest first; ""
// when it has none.
func (j *Journal) TestMarks(workspace, member, container string) string {
	ws, _ := j.workspace(workspace, false)
	if ws == nil {
		return ""
	}
	ws.mu.Lock()
	hist, _ := j.readTestHistory(ws)
	ws.mu.Unlock()
	if h := hist[historyKey(member, protocol.TestID{Container: []string{container}})]; h != nil {
		return h.History
	}
	return ""
}

// ReleaseTests marks a release in the history of every test of member (every member when "")
// whose outermost container is container, so the runs before it count toward no new quarantine.
func (j *Journal) ReleaseTests(workspace, member, container string) error {
	ws, err := j.workspace(workspace, false)
	if ws == nil || err != nil {
		return err
	}
	defer j.lock(ws)()
	hist, order := j.readTestHistory(ws)
	changed := false
	var out []byte
	for _, k := range order {
		h := hist[k]
		if len(h.Test.Container) > 0 && h.Test.Container[0] == container && (member == "" || h.Member == member) &&
			!strings.HasSuffix(h.History, string(rune(MarkReleased))) {
			h.History += string(rune(MarkReleased))
			changed = true
		}
		b, err := json.Marshal(h)
		if err != nil {
			return err
		}
		out = append(append(out, b...), '\n')
	}
	if !changed {
		return nil
	}
	return cas.WriteFileAtomic(filepath.Join(j.wsDir(ws.key), testHistoryFile), out, 0o600)
}

// RerunPasses counts the re-run passes in the last runs marks of a history, since its last
// release, and the runs counted.
func RerunPasses(marks string, runs int) (passes, counted int) {
	if i := strings.LastIndexByte(marks, MarkReleased); i >= 0 {
		marks = marks[i+1:]
	}
	if runs > 0 && len(marks) > runs {
		marks = marks[len(marks)-runs:]
	}
	return strings.Count(marks, string(rune(MarkPassedOnRerun))), len(marks)
}

// OutermostHistories are the histories of the outermost container named container, one per
// member it ran in.
func (j *Journal) OutermostHistories(workspace, container string) []TestHistory {
	ws, _ := j.workspace(workspace, false)
	if ws == nil {
		return nil
	}
	ws.mu.Lock()
	hist, order := j.readTestHistory(ws)
	ws.mu.Unlock()
	var out []TestHistory
	for _, k := range order {
		h := hist[k]
		if len(h.Test.Container) == 1 && h.Test.Container[0] == container && h.Test.Case == "" {
			out = append(out, *h)
		}
	}
	return out
}
