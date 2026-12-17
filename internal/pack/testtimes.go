package pack

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/protocol"
)

// A hung test is the pack's to find: its runner knows which containers and cases are running and
// for how long, and how to stop one. jkd's part is the history. An exec action that runs tests and
// writes ${testTimes} gets the path of a protocol.TestTimes file, written for the run and removed
// after it: what each of the member's outermost containers took in its remembered runs (the
// journal's test history, what jk slowest ranks), and which was cut before it was ever timed. A
// case the pack reports cut (protocol.TestResult.Cut) is a failure, never cached and never timed;
// jkd adds what its outermost container took before (what the bound was drawn from) and the sentence every channel shows first (a person's
// terminal, -O jsonl, the results file, an agent's verdict).

// asksTestTimes reports whether an exec action takes ${testTimes}.
func asksTestTimes(e *protocol.Exec) bool {
	if e == nil {
		return false
	}
	for _, s := range e.Argv {
		if strings.Contains(s, "${testTimes}") {
			return true
		}
	}
	for _, s := range e.Env {
		if strings.Contains(s, "${testTimes}") {
			return true
		}
	}
	return false
}

// writeTestTimes writes pa's member's container times to a new file and returns its path, for
// the caller to remove after the run.
func (x *Executor) writeTestTimes(pa *PlannedAction) (string, error) {
	var t protocol.TestTimes
	if x.opts.ContainerTimes != nil {
		t.Containers = x.opts.ContainerTimes(pa.Member)
	}
	b, err := json.Marshal(t)
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp("", "jk-test-times-*.json")
	if err != nil {
		return "", fmt.Errorf("%s: test times: %w", pa.ID, err)
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", fmt.Errorf("%s: test times: %w", pa.ID, err)
	}
	return f.Name(), nil
}

// cutCase completes a case its pack reported cut: the longest its outermost container took in
// its remembered runs (what a bound is drawn from, ${testTimes}), and the sentence every channel
// shows first, the runner's word on where it was blocked after it.
func (x *Executor) cutCase(pa *PlannedAction, c *protocol.TestResult) {
	outer := ""
	if len(c.Test.Container) > 0 {
		outer = c.Test.Container[0]
	}
	if x.opts.TestTimes != nil && outer != "" {
		if w := x.opts.TestTimes(pa.Member, []protocol.TestID{{Container: []string{outer}}}); len(w) == 1 && len(w[0]) > 0 {
			// A run timed at 0 ms (go test's 0.00s) was timed: at least 1 ms says so.
			c.Cut.BeforeMs = max(c.Cut.BeforeMs, slices.Max(w[0]), 1)
		}
	}
	c.Outcome = protocol.TestFailed
	c.Message = joinNonEmpty(cutSentence(c.DurationMs, outer, c.Cut), c.Message)
}

// cutSentence says a case was cut: how long it ran against how long its outermost container
// (outer) took before.
func cutSentence(ranMs int64, outer string, cut *protocol.TestCut) string {
	ran := time.Duration(ranMs) * time.Millisecond
	if ran <= 0 {
		ran = time.Duration(cut.BoundMs) * time.Millisecond
	}
	if outer == "" {
		outer = "its container"
	}
	before := "no earlier run of " + outer + " was timed"
	switch {
	case cut.BeforeMs >= 10:
		before = outer + " took at most " + shortDuration(time.Duration(cut.BeforeMs)*time.Millisecond) + " before"
	case cut.BeforeMs > 0:
		before = outer + " took under 10ms before" // go test times a package in hundredths of a second
	}
	if cut.BoundMs <= 0 {
		return fmt.Sprintf("hung: still running after %s, when its runner stopped it (%s)", shortDuration(ran), before)
	}
	return fmt.Sprintf("hung: still running after %s, cut at jk's %s bound (%s)", shortDuration(ran), shortDuration(time.Duration(cut.BoundMs)*time.Millisecond), before)
}

// shortDuration is d as a person reads it: 15ms, 2.4s, 2m0s.
func shortDuration(d time.Duration) string {
	switch {
	case d < time.Second:
		return d.Round(time.Millisecond).String()
	case d < time.Minute:
		return d.Round(100 * time.Millisecond).String()
	}
	return d.Round(time.Second).String()
}

func joinNonEmpty(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "; " + b
}
