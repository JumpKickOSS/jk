package pack

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

// A test action's ledger: each outermost test container's last outcome under one action key, kept
// while the action is red (a green run is stored whole in the action cache and replayed from
// there). Under one key the inputs are identical, so a container that failed and now passes
// passed on a re-run with nothing changed: flaky, or dependent on what ran before it. The ledger
// sits in the state root (<StateRoot>/.tests/<key digest>.json, the containers' names, and
// <key digest>.jsonl beside it, what each passed one reported, one case or container a line), so
// removing the output tree forgets it.
//
// What a run reports goes to a file of its own as it arrives (<key digest>.run-*.jsonl, gone when
// the run settles), not into jkd's memory: a suite of a million cases would otherwise be held
// whole for the run, to be kept only if it went red.

// ledger is one key's record.
type ledger struct {
	// Failed are the outermost containers that failed (or held a failed case) in the last run. One
	// with an aborted case is not among them: what it did is not known, so its passing later is no
	// pass on a re-run. It is not among Passed either.
	Failed []string `json:"failed,omitempty"`
	// Passed are the outermost containers that passed, with when; what they reported is in the
	// ledger's cases file.
	Passed map[string]ledgerContainer `json:"passed,omitempty"`
	// Fresh says the last run ran its tests past a tool's own result cache (TestReporting.FreshEnv).
	// Such a run going red may have left that cache holding an older pass of what just failed, so
	// the next run under the key runs fresh too, until one is green. A plain red run needs no such
	// thing: a tool does not keep a failure, and what passed in it is soundly the tool's to answer.
	Fresh bool `json:"fresh,omitempty"`
}

// ledgerContainer is a passing outermost container.
type ledgerContainer struct {
	At int64 `json:"at,omitempty"`
}

// ledgerLine is what an outermost container reported: one case or one container. A ledger's
// cases file (and a run's spill) holds one per line, after the container's name as a JSON string
// and a tab: lines are kept or dropped by name without being decoded.
type ledgerLine struct {
	Case      *protocol.TestResult          `json:"c,omitempty"`
	Container *protocol.TestContainerResult `json:"k,omitempty"`
}

// quoted is name as a JSON string, the key a ledger line starts with.
func quoted(name string) string {
	b, _ := json.Marshal(name)
	return string(b)
}

func ledgerPath(stateRoot, key string) string {
	sum := sha256.Sum256([]byte("test-ledger\x00" + key))
	return filepath.Join(stateRoot, ".tests", hex.EncodeToString(sum[:16])+".json")
}

func ledgerCasesPath(stateRoot, key string) string { return ledgerPath(stateRoot, key) + "l" }

func readLedger(stateRoot, key string) ledger {
	var l ledger
	if stateRoot == "" || key == "" {
		return l
	}
	b, err := os.ReadFile(ledgerPath(stateRoot, key))
	if err != nil || json.Unmarshal(b, &l) != nil {
		return ledger{}
	}
	return l
}

// eachLedgerLine calls fn with every line of a ledger cases file (or a run's spill): its outer
// container's name, quoted, and the rest of the line, its newline included.
func eachLedgerLine(path string, fn func(outer, rest []byte) error) error {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 256<<10)
	for {
		line, err := r.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			long := append([]byte(nil), line...)
			for err == bufio.ErrBufferFull {
				line, err = r.ReadSlice('\n')
				long = append(long, line...)
			}
			line = long
		}
		if tab := bytes.IndexByte(line, '\t'); tab > 0 && len(line) > 0 && line[len(line)-1] == '\n' {
			if ferr := fn(line[:tab], line[tab+1:]); ferr != nil {
				return ferr
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// writeLedger writes the key's ledger: l's names, and in its cases file the lines of l's passed
// containers, from the sources in order (the earlier ledger's cases file, the run's spill). An
// empty ledger removes both files.
func writeLedger(stateRoot, key string, l ledger, sources ...string) error {
	if stateRoot == "" || key == "" {
		return nil
	}
	p, cp := ledgerPath(stateRoot, key), ledgerCasesPath(stateRoot, key)
	if len(l.Failed) == 0 && len(l.Passed) == 0 {
		var errs []error
		for _, f := range []string{p, cp} {
			if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	// The cases first: a ledger never names containers its cases file lacks.
	keep := make(map[string]bool, len(l.Passed))
	for name := range l.Passed {
		keep[quoted(name)] = true
	}
	if err := cas.WriteFileFunc(cp, 0o600, func(f *os.File) error {
		w := bufio.NewWriterSize(f, 256<<10)
		for _, src := range sources {
			if err := eachLedgerLine(src, func(outer, rest []byte) error {
				if keep[string(outer)] {
					w.Write(outer)
					w.WriteByte('\t')
					_, err := w.Write(rest)
					return err
				}
				return nil
			}); err != nil {
				return err
			}
		}
		return w.Flush()
	}); err != nil {
		return err
	}
	cas.SweepStagedIn(filepath.Dir(p), time.Now()) // what a jkd killed mid-write left
	return cas.WriteFileAtomic(p, b, 0o600)
}

// testWatch sits between a test action's step events and the job's sink: it sees every case and
// container the action reports, marks an outermost container that passes after failing under the
// same key as passed on a re-run, and spills what each outermost container reported (spill, when
// the action has a ledger).
type testWatch struct {
	next       EventSink
	secrets    *secrets.Set // masked in what the watch keeps and passes on
	prevFailed map[string]bool

	mu      sync.Mutex
	outers  map[string]*outerRun
	order   []string
	reruns  []string
	anyCase bool
	spill   *ledgerSpill
	unended unended // ranwhole.go
}

type outerRun struct {
	failed bool
	// aborted says a case of it has no result: the run broke before the case did, or lost what it
	// said.
	aborted bool
	// red are the cases of it whose last result is a failure.
	red map[string]bool
}

// settled notes the latest result of one of its cases.
func (o *outerRun) settled(r protocol.TestResult) {
	id := caseID(r.Test)
	if r.Outcome != protocol.TestFailed {
		delete(o.red, id)
		return
	}
	if o.red == nil {
		o.red = map[string]bool{}
	}
	o.red[id] = true
}

// ledgerSpill is the file a run's reports go to until it settles; opened on the first line.
type ledgerSpill struct {
	path      string
	f         *os.File
	w         *bufio.Writer
	err       error
	lastOuter string
	lastQuote string
}

func (s *ledgerSpill) add(outer string, l ledgerLine) {
	if s == nil || s.err != nil {
		return
	}
	if s.f == nil {
		if s.err = os.MkdirAll(filepath.Dir(s.path), 0o755); s.err != nil {
			return
		}
		if s.f, s.err = os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, reportMode); s.err != nil {
			return
		}
		s.w = bufio.NewWriterSize(s.f, 256<<10)
	}
	if outer != s.lastOuter || s.lastQuote == "" {
		s.lastOuter, s.lastQuote = outer, quoted(outer)
	}
	b, err := json.Marshal(l)
	if err != nil {
		s.err = err
		return
	}
	s.w.WriteString(s.lastQuote)
	s.w.WriteByte('\t')
	s.w.Write(b)
	s.err = s.w.WriteByte('\n')
}

// done flushes the spill; it says whether all of it is there.
func (s *ledgerSpill) done() bool {
	if s == nil || s.f == nil {
		return s == nil || s.err == nil
	}
	if s.err == nil {
		s.err = s.w.Flush()
	}
	if err := s.f.Close(); s.err == nil {
		s.err = err
	}
	s.f = nil
	return s.err == nil
}

func (s *ledgerSpill) pathOf() string {
	if s == nil {
		return ""
	}
	return s.path
}

func (s *ledgerSpill) remove() {
	if s != nil {
		s.done()
		_ = os.Remove(s.path)
	}
}

// newTestWatch watches a run under key, whose earlier ledger is prev; the run spills to stateRoot
// when the key has a ledger. The ledger is a file, so what it names and holds has the secrets of held
// masked, and the containers are known by those names here.
func newTestWatch(next EventSink, prev ledger, stateRoot, key string, held *secrets.Set) *testWatch {
	w := &testWatch{next: next, secrets: held, prevFailed: map[string]bool{}, outers: map[string]*outerRun{}}
	for _, c := range prev.Failed {
		w.prevFailed[c] = true
	}
	if stateRoot != "" && key != "" {
		var rnd [8]byte
		_, _ = rand.Read(rnd[:])
		w.spill = &ledgerSpill{path: strings.TrimSuffix(ledgerPath(stateRoot, key), ".json") + ".run-" + hex.EncodeToString(rnd[:]) + ".jsonl"}
	}
	return w
}

func (w *testWatch) outer(name string) *outerRun {
	o := w.outers[name]
	if o == nil {
		o = &outerRun{}
		w.outers[name] = o
		w.order = append(w.order, name)
	}
	return o
}

// masked is e, a case's or a container's, with the secrets masked in its result.
func (w *testWatch) masked(e protocol.JobEvent) protocol.JobEvent {
	var err error
	switch ev := e.(type) {
	case *protocol.TestCase:
		c := *ev
		if c.Result, err = secrets.Masked(w.secrets, ev.Result); err == nil {
			return &c
		}
	case *protocol.TestContainer:
		c := *ev
		if c.Result, err = secrets.Masked(w.secrets, ev.Result); err == nil {
			return &c
		}
	default:
		return e
	}
	return &protocol.Note{Text: "a test's result could not be masked: " + err.Error()}
}

// Event implements EventSink.
func (w *testWatch) Event(e protocol.JobEvent) {
	e = w.masked(e)
	switch ev := e.(type) {
	case *protocol.DiagnosticEvent:
		if ev.Diagnostic.Code == CodeReportLine && ev.Diagnostic.ReplayedFrom == 0 {
			w.mu.Lock()
			w.unended.unread = ev.Diagnostic.Message
			w.mu.Unlock()
		}
	case *protocol.TestCase:
		if len(ev.Result.Test.Container) > 0 && ev.Result.ReplayedFrom == 0 {
			w.mu.Lock()
			o := w.outer(ev.Result.Test.Container[0])
			kept := ev.Result
			// Kept for a replay under the same key, which only a passed container gets: a case's
			// captured output and stack are not.
			kept.Output, kept.Stack = "", ""
			w.spill.add(ev.Result.Test.Container[0], ledgerLine{Case: &kept})
			w.anyCase = true
			o.settled(ev.Result)
			w.unended.settled(ev.Result)
			switch ev.Result.Outcome {
			case protocol.TestFailed:
				o.failed = true
			case protocol.TestAborted:
				o.failed, o.aborted = true, true
			}
			w.mu.Unlock()
		}
	case *protocol.TestContainer:
		if len(ev.Result.Container) > 0 && ev.Result.ReplayedFrom == 0 {
			name := ev.Result.Container[0]
			w.mu.Lock()
			o := w.outer(name)
			if ev.Result.Failed > 0 {
				o.failed = true
			}
			if len(ev.Result.Container) == 1 && ev.Result.Failed == 0 && ev.Result.Tests > ev.Result.Skipped && !o.failed && w.prevFailed[name] {
				c := *ev
				c.Result.PassedOnRerun = true
				e = &c
				if !slices.Contains(w.reruns, name) {
					w.reruns = append(w.reruns, name)
				}
			}
			res := ev.Result
			w.spill.add(name, ledgerLine{Container: &res})
			w.mu.Unlock()
		}
	}
	w.next.Event(e)
}

// ranAny reports whether the run reported any test case.
func (w *testWatch) ranAny() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.anyCase
}

// failedOuters are the outermost containers that failed in this run, sorted.
func (w *testWatch) failedOuters() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for name, o := range w.outers {
		if o.failed {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// anyAborted reports whether a case of the run has no result.
func (w *testWatch) anyAborted() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, o := range w.outers {
		if o.aborted {
			return true
		}
	}
	return false
}

// passedOnRerun are the outermost containers that passed after failing under the same key.
func (w *testWatch) passedOnRerun() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.reruns)
}

// nextLedger is the ledger after this run: the containers that failed now, and every one that
// passed now or passed before and did not run again. at stamps the newly passed ones.
func (w *testWatch) nextLedger(prev ledger, at int64) ledger {
	w.mu.Lock()
	defer w.mu.Unlock()
	l := ledger{Passed: map[string]ledgerContainer{}}
	for name, c := range prev.Passed {
		if _, ran := w.outers[name]; !ran {
			l.Passed[name] = c
		}
	}
	for _, name := range w.order {
		o := w.outers[name]
		if o.failed {
			if !o.aborted {
				l.Failed = append(l.Failed, name)
			}
			continue
		}
		l.Passed[name] = ledgerContainer{At: at}
	}
	sort.Strings(l.Failed)
	return l
}

// quarantineVerdict says whether a red test action's failures are all in quarantined containers:
// it failed on its tests (some outermost container failed), every failed one is held, and none has
// an aborted case: a test with no result is the run's failure, not the flakiness it is held for.
// held answers for one outermost container.
func (w *testWatch) quarantineVerdict(held func(container string) bool) (names []string, ok bool) {
	failed := w.failedOuters()
	if len(failed) == 0 || w.anyAborted() {
		return nil, false
	}
	for _, f := range failed {
		if !held(f) {
			return nil, false
		}
	}
	return failed, true
}

func joinNames(names []string) string { return strings.Join(names, ", ") }

// CodePassedOnRerun is the warning a test action carries when an outermost container passed after
// failing under the same key; CodeQuarantinedFailed the one a run whose only failures were in
// quarantined containers carries.
const (
	CodePassedOnRerun     = "core:test-passed-on-rerun"
	CodeQuarantinedFailed = "core:test-quarantined-failed"
	// CodeTestsNotRerun is the info diagnostic of a test action that left settled containers out:
	// their results are replayed, so there is nothing to act on.
	CodeTestsNotRerun = "core:tests-not-rerun"
)

// replayLedger sends what each of names reported when it passed under the key, stamped replayed;
// countsOnly (a replay for RunOptions.ReplayCounts) leaves out the cases that passed or were
// skipped, as the stored reports' replay does.
func replayLedger(sink EventSink, ref protocol.StepRef, stateRoot, key string, l ledger, names []string, countsOnly bool) {
	want := map[string]int64{}
	for _, name := range names {
		if c, ok := l.Passed[name]; ok {
			want[quoted(name)] = max(c.At, 1)
		}
	}
	if len(want) == 0 {
		return
	}
	_ = eachLedgerLine(ledgerCasesPath(stateRoot, key), func(outer, rest []byte) error {
		at, ok := want[string(outer)]
		if !ok {
			return nil
		}
		var line ledgerLine
		if json.Unmarshal(rest, &line) != nil {
			return nil
		}
		switch {
		case line.Case != nil:
			if countsOnly && quietCase(*line.Case) {
				return nil
			}
			r := *line.Case
			r.ReplayedFrom = at
			sink.Event(&protocol.TestCase{StepRef: ref, Result: r})
		case line.Container != nil:
			r := *line.Container
			r.ReplayedFrom = at
			sink.Event(&protocol.TestContainer{StepRef: ref, Result: r})
		}
		return nil
	})
}

// seenOuters notes the outermost test containers a replay reported.
type seenOuters struct {
	next  EventSink
	names map[string]bool
}

func (s *seenOuters) Event(e protocol.JobEvent) {
	switch ev := e.(type) {
	case *protocol.TestCase:
		if len(ev.Result.Test.Container) > 0 {
			s.names[ev.Result.Test.Container[0]] = true
		}
	case *protocol.TestContainer:
		if len(ev.Result.Container) > 0 {
			s.names[ev.Result.Container[0]] = true
		}
	}
	s.next.Event(e)
}

// settleTests records a finished test action's ledger and warns of the containers that passed on
// a re-run with nothing changed. A green run leaves no ledger: its whole result is in the cache.
func (x *Executor) settleTests(pa *PlannedAction, w *testWatch, prev ledger, key string, runErr error, leftOut []string, fresh bool) {
	if len(leftOut) > 0 {
		x.opts.Sink.Event(&protocol.DiagnosticEvent{Member: pa.Member, Step: pa.ID, Diagnostic: protocol.Diagnostic{
			Severity: protocol.SeverityInfo, Code: CodeTestsNotRerun,
			Message: fmt.Sprintf("%d test %s passed earlier under the same inputs and %s not run again (their results are replayed; jk test --rerun runs every test)",
				len(leftOut), map[bool]string{true: "container", false: "containers"}[len(leftOut) == 1], map[bool]string{true: "was", false: "were"}[len(leftOut) == 1])}})
	}
	if names := w.passedOnRerun(); len(names) > 0 {
		x.mu.Lock()
		for _, n := range names {
			x.reruns = append(x.reruns, TestRerun{Member: pa.Member, Container: n})
		}
		x.mu.Unlock()
		x.opts.Sink.Event(&protocol.DiagnosticEvent{Member: pa.Member, Step: pa.ID, Diagnostic: protocol.Diagnostic{
			Severity: protocol.SeverityWarning, Code: CodePassedOnRerun,
			Message: "passed on a re-run with no input changed, so flaky or dependent on what ran before: " + joinNames(names)}})
	}
	if key == "" {
		return
	}
	next := ledger{}
	if runErr != nil || len(leftOut) > 0 {
		// Red: what passed stands for the next run under this key. Green with containers left
		// out: the cached result lacks them, so the ledger keeps them for its hits.
		next = w.nextLedger(prev, time.Now().UnixMilli())
		next.Fresh = fresh && len(next.Failed) > 0
	}
	if !w.spill.done() {
		x.m.logf("action %s: test ledger not written: %v", pa.ID, w.spill.err)
		next = ledger{}
	}
	if err := writeLedger(x.m.cfg.StateRoot, key, next, ledgerCasesPath(x.m.cfg.StateRoot, key), w.spill.pathOf()); err != nil {
		x.m.logf("action %s: test ledger not written: %v", pa.ID, err)
	}
}

// Reruns are the outermost test containers that passed on a re-run under an unchanged key in
// this run.
func (x *Executor) Reruns() []TestRerun {
	x.mu.Lock()
	defer x.mu.Unlock()
	return slices.Clone(x.reruns)
}

// QuarantinedFailed are the quarantined containers whose failures this run did not fail on.
func (x *Executor) QuarantinedFailed() []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return slices.Clone(x.quarantinedFailed)
}
