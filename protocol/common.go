package protocol

import (
	"encoding/json"
	"strings"
)

// PackSections are per-pack sections keyed by pack name. The core never reads inside them.
type PackSections map[string]json.RawMessage

// Platform is a target platform in Go's GOOS/GOARCH spellings.
type Platform struct {
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Variant string `json:"variant,omitempty"`
	Libc    string `json:"libc,omitempty"`
}

// Location is a place in a file; lines and columns are 1-based, columns count UTF-8 bytes.
type Location struct {
	File    string `json:"file"`
	Line    int    `json:"line,omitempty"`
	Col     int    `json:"col,omitempty"`
	EndLine int    `json:"endLine,omitempty"`
	EndCol  int    `json:"endCol,omitempty"`
}

// Severity of a diagnostic. A reader treats one it does not know as SeverityWarning.
//
// SeverityError fails the step. SeverityWarning is a problem the person should act on, relevant
// to the verb they ran (never a nag about another verb's feature); a person's terminal shows it.
// SeverityNotice is the answer of the verb the person ran (a lane's one-line account, the text an
// explain asked for): shown, never a problem. SeverityInfo is context (the JDK the tests ran on,
// why a result was not cached) for agents and a verbose terminal. Agents' channels carry all four.
type Severity string

// Severities.
const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
	SeverityNotice  Severity = "notice"
	SeverityInfo    Severity = "info"
)

// IsRefusal reports whether code is a refusal's: its kind (after the namespace) is "unsupported".
func IsRefusal(code string) bool {
	_, kind, ok := strings.Cut(code, ":")
	return ok && kind == "unsupported"
}

// IsUnanswered reports whether code says a registry could not be asked, on a warning too: its kind
// is "unanswered". The answer beside it is not the whole one, so nothing is called up to date on it.
func IsUnanswered(code string) bool {
	_, kind, ok := strings.Cut(code, ":")
	return ok && kind == "unanswered"
}

// Snippet is source lines around a diagnostic.
type Snippet struct {
	Start int      `json:"start"`
	Lines []string `json:"lines,omitempty"`
}

// Diagnostic is one compiler message, failed test or resolve conflict, in neutral form.
type Diagnostic struct {
	Severity Severity `json:"severity"`
	Message  string   `json:"message"`
	// Code is "<namespace>:<kind>" (core:plan, a pack's own). The kind "unsupported" on an error
	// (IsRefusal) is a refusal: what is asked for is not built by this release, on purpose,
	// rather than a failure to build it. The kind "unanswered" (IsUnanswered) is a registry that
	// could not be asked.
	Code     string    `json:"code,omitempty"`
	Key      string    `json:"key,omitempty"`
	Location *Location `json:"location,omitempty"`
	// ManifestKey is a dotted key of the member's jk.toml the diagnostic is about; jkd turns it
	// into Location before a client sees it.
	ManifestKey string   `json:"manifestKey,omitempty"`
	Test        *TestID  `json:"test,omitempty"`
	Exception   string   `json:"exception,omitempty"`
	Stack       string   `json:"stack,omitempty"`
	Snippet     *Snippet `json:"snippet,omitempty"`
	Worker      int      `json:"worker,omitempty"`
	TextID      int      `json:"textId,omitempty"`
	SameAs      int      `json:"sameAs,omitempty"`
	// ReplayedFrom is set on a diagnostic a cache hit replayed from its action's reports: when
	// the run that produced it ran (Unix ms), as on a replayed test result.
	ReplayedFrom int64           `json:"replayedFrom,omitempty"`
	Data         json.RawMessage `json:"data,omitempty"`
}

// Members are every member the message is about, from the data's members: a message names a few
// and counts the rest, which the agents' channels list.
func (d Diagnostic) Members() []string {
	var data struct {
		Members []string `json:"members"`
	}
	if len(d.Data) == 0 || json.Unmarshal(d.Data, &data) != nil {
		return nil
	}
	return data.Members
}

// Finding is the structured result a quality lane (audit, deny, guard, coverage) puts in a
// Diagnostic's Data: what was judged and how. Kind is "advisory" (a package's known
// vulnerability), "policy" (a package against the workspace's source and licence policy), "rule" (a
// site a guard rule reports) or "coverage" (a member's counters). The fields a kind has no use for
// are empty.
type Finding struct {
	Kind     string   `json:"kind"`
	ID       string   `json:"id,omitempty"`
	Package  string   `json:"package,omitempty"`
	Version  string   `json:"version,omitempty"`
	Severity string   `json:"severity,omitempty"`
	Summary  string   `json:"summary,omitempty"`
	FixedIn  string   `json:"fixedIn,omitempty"`
	Aliases  []string `json:"aliases,omitempty"`
	// Ignored: an unexpired ignore entry (Reason, Until) covers the advisory; IgnoreExpired: one
	// did, and its date has passed.
	Ignored       bool   `json:"ignored,omitempty"`
	Reason        string `json:"reason,omitempty"`
	Until         string `json:"until,omitempty"`
	IgnoreExpired bool   `json:"ignoreExpired,omitempty"`
	// Baselined: the rule's baseline accepts the site (reported, never failing).
	Baselined bool `json:"baselined,omitempty"`
	// Covered and Missed count lines, or statements where the language's tool counts those (the
	// diagnostic's message says which), BranchesCovered and BranchesMissed branches.
	Covered         int64  `json:"covered,omitempty"`
	Missed          int64  `json:"missed,omitempty"`
	BranchesCovered int64  `json:"branchesCovered,omitempty"`
	BranchesMissed  int64  `json:"branchesMissed,omitempty"`
	Report          string `json:"report,omitempty"`
}

// TestID names a test: a container path (the pack decides what each level means) and, for a
// single case, the case.
type TestID struct {
	Container []string `json:"container"`
	Case      string   `json:"case,omitempty"`
}

// TestOutcome of one case.
type TestOutcome string

// Test outcomes.
const (
	TestPassed  TestOutcome = "passed"
	TestFailed  TestOutcome = "failed"
	TestSkipped TestOutcome = "skipped"
	TestAborted TestOutcome = "aborted"
)

// TestResult is one case's result.
type TestResult struct {
	Test         TestID      `json:"test"`
	Outcome      TestOutcome `json:"outcome"`
	DurationMs   int64       `json:"durationMs,omitempty"`
	Message      string      `json:"message,omitempty"`
	Exception    string      `json:"exception,omitempty"`
	Location     *Location   `json:"location,omitempty"`
	Stack        string      `json:"stack,omitempty"`
	Output       string      `json:"output,omitempty"`
	Attempt      int         `json:"attempt,omitempty"`
	ReplayedFrom int64       `json:"replayedFrom,omitempty"`
	// Selector, set by a pack on a failed or aborted case, is how a test selection (jk test -S,
	// the build tool's tests) runs it again when the first level of its container does not; nil
	// when it does (the container's first level, with the case when the container has one level).
	Selector *TestSelector `json:"selector,omitempty"`
	// Cut, set by a pack on a case that was still running when its container was stopped as hung
	// (its runner's bound, or one the pack drew from what the container took before, ${testTimes}),
	// says so: the case neither passed nor failed on its own, DurationMs is how long it had run,
	// Message where it was blocked when the runner says. jkd fills in what its outermost
	// container took before.
	// Outcome is failed.
	Cut *TestCut `json:"cut,omitempty"`
}

// TestCut is a case its runner stopped at the run's bound while it still ran.
type TestCut struct {
	// BoundMs is the bound the pack drew for the case's container from what it took before;
	// absent when the runner stopped it on a bound of its own (go test -timeout).
	BoundMs int64 `json:"boundMs,omitempty"`
	// BeforeMs is the longest the case's outermost container took in its remembered runs, what
	// BoundMs is drawn from; absent when none timed it.
	BeforeMs int64 `json:"beforeMs,omitempty"`
}

// TestSelector is how a test selection names one case: Container, the container the pack's
// selection takes (a test file, say), and Case when the pack's runner can select the case within
// it ("" runs the container whole). The zero TestSelector says no selection reaches the case:
// only a run of its member does.
type TestSelector struct {
	Container string `json:"container,omitempty"`
	Case      string `json:"case,omitempty"`
}

// SlowCase is one of a container's slowest cases.
type SlowCase struct {
	Case       string `json:"case"`
	DurationMs int64  `json:"durationMs"`
}

// TestContainerResult is a finished container's counts.
type TestContainerResult struct {
	Container     []string   `json:"container"`
	Tests         int        `json:"tests"`
	Failed        int        `json:"failed"`
	Skipped       int        `json:"skipped"`
	DurationMs    int64      `json:"durationMs"`
	Tier          string     `json:"tier,omitempty"`
	Slow          []SlowCase `json:"slow,omitempty"`
	PassedOnRerun bool       `json:"passedOnRerun,omitempty"`
	ReplayedFrom  int64      `json:"replayedFrom,omitempty"`
	// FromCache marks a container whose outcome the test tool answered from its own cache of an
	// earlier run under the same inputs, without running its tests (go test's "(cached)").
	FromCache bool `json:"fromCache,omitempty"`
	// Cut marks a container stopped as hung (TestResult.Cut): its DurationMs is how long it ran
	// before it was stopped, not what it takes, and is not remembered as such.
	Cut bool `json:"cut,omitempty"`
}
