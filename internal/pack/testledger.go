package pack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/protocol"
)

// A test action's ledger: each outermost test container's last outcome under one action key, kept
// while the action is red (a green run is stored whole in the action cache and replayed from
// there). Under one key the inputs are identical, so a container that failed and now passes
// passed on a re-run with nothing changed: flaky, or dependent on what ran before it. The ledger
// sits in the state root (<StateRoot>/.tests/<key digest>.json), so removing the output tree
// forgets it.

// ledger is one key's record.
type ledger struct {
	// Failed are the outermost containers that failed (or held a failed case) in the last run.
	Failed []string `json:"failed,omitempty"`
	// Passed are the outermost containers that passed, with what they reported.
	Passed map[string]ledgerContainer `json:"passed,omitempty"`
}

// ledgerContainer is what a passing outermost container reported: its cases and containers.
type ledgerContainer struct {
	Cases      []protocol.TestResult          `json:"cases,omitempty"`
	Containers []protocol.TestContainerResult `json:"containers,omitempty"`
	At         int64                          `json:"at,omitempty"`
}

func ledgerPath(stateRoot, key string) string {
	sum := sha256.Sum256([]byte("test-ledger\x00" + key))
	return filepath.Join(stateRoot, ".tests", hex.EncodeToString(sum[:16])+".json")
}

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

func writeLedger(stateRoot, key string, l ledger) error {
	if stateRoot == "" || key == "" {
		return nil
	}
	p := ledgerPath(stateRoot, key)
	if len(l.Failed) == 0 && len(l.Passed) == 0 {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// testWatch sits between a test action's step events and the job's sink: it sees every case and
// container the action reports, marks an outermost container that passes after failing under the
// same key as passed on a re-run, and keeps what each outermost container reported.
type testWatch struct {
	next       EventSink
	prevFailed map[string]bool

	mu      sync.Mutex
	outers  map[string]*outerRun
	order   []string
	reruns  []string
	anyCase bool
}

type outerRun struct {
	failed     bool
	cases      []protocol.TestResult
	containers []protocol.TestContainerResult
}

func newTestWatch(next EventSink, prev ledger) *testWatch {
	w := &testWatch{next: next, prevFailed: map[string]bool{}, outers: map[string]*outerRun{}}
	for _, c := range prev.Failed {
		w.prevFailed[c] = true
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

// Event implements EventSink.
func (w *testWatch) Event(e protocol.JobEvent) {
	switch ev := e.(type) {
	case *protocol.TestCase:
		if len(ev.Result.Test.Container) > 0 && ev.Result.ReplayedFrom == 0 {
			w.mu.Lock()
			o := w.outer(ev.Result.Test.Container[0])
			kept := ev.Result
			if kept.Outcome == protocol.TestPassed || kept.Outcome == protocol.TestSkipped {
				// Kept for a replay under the same key: a passing case's captured output and stack
				// are not (they would hold every case's text in jkd for the run).
				kept.Output, kept.Stack = "", ""
			}
			o.cases = append(o.cases, kept)
			w.anyCase = true
			if ev.Result.Outcome == protocol.TestFailed || ev.Result.Outcome == protocol.TestAborted {
				o.failed = true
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
			o.containers = append(o.containers, ev.Result)
			w.mu.Unlock()
		}
	}
	w.next.Event(e)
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

// passedOnRerun are the outermost containers that passed after failing under the same key.
func (w *testWatch) passedOnRerun() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.reruns)
}

// next is the ledger after this run: the containers that failed now, and every one that passed
// now or passed before and did not run again. at stamps the newly passed ones.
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
			l.Failed = append(l.Failed, name)
			continue
		}
		l.Passed[name] = ledgerContainer{Cases: o.cases, Containers: o.containers, At: at}
	}
	sort.Strings(l.Failed)
	return l
}

// quarantineVerdict says whether a red test action's failures are all in quarantined containers:
// it failed on its tests (some outermost container failed), and every failed one is held.
// held answers for one outermost container.
func (w *testWatch) quarantineVerdict(held func(container string) bool) (names []string, ok bool) {
	failed := w.failedOuters()
	if len(failed) == 0 {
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
	// CodeTestsNotRerun is the warning a test action that left settled containers out carries.
	CodeTestsNotRerun = "core:tests-not-rerun"
)

// replayLedger sends what each of names reported when it passed under the key, stamped replayed.
func replayLedger(sink EventSink, ref protocol.StepRef, l ledger, names []string) {
	for _, name := range names {
		c, ok := l.Passed[name]
		if !ok {
			continue
		}
		at := c.At
		if at == 0 {
			at = 1
		}
		for _, r := range c.Cases {
			r.ReplayedFrom = at
			sink.Event(&protocol.TestCase{StepRef: ref, Result: r})
		}
		for _, r := range c.Containers {
			r.ReplayedFrom = at
			sink.Event(&protocol.TestContainer{StepRef: ref, Result: r})
		}
	}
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
func (x *Executor) settleTests(pa *PlannedAction, w *testWatch, prev ledger, key string, runErr error, leftOut []string) {
	if len(leftOut) > 0 {
		x.opts.Sink.Event(&protocol.DiagnosticEvent{Member: pa.Member, Step: pa.ID, Diagnostic: protocol.Diagnostic{
			Severity: protocol.SeverityWarning, Code: CodeTestsNotRerun,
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
	}
	if err := writeLedger(x.m.cfg.StateRoot, key, next); err != nil {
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
