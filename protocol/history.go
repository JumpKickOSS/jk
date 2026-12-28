package protocol

import "encoding/json"

// The history family of the client contract (schema/client-history.schema.json): the journal's
// queries. The record types follow internal/journal's JSON field for field; package protocol does
// not import the journal.

// RunState is where a record is in its life.
type RunState string

// Run states.
const (
	RunRunning    RunState = "running"
	RunFinished   RunState = "finished"
	RunIncomplete RunState = "incomplete" // the daemon recording it is gone; the outcome is unknown
)

// HistoryListParams: history/list (client → jkd), runs newest first, a page at a time.
type HistoryListParams struct {
	Dir      string    `json:"dir,omitempty"`
	Under    string    `json:"under,omitempty"`
	Verb     string    `json:"verb,omitempty"`
	Status   JobStatus `json:"status,omitempty"`
	State    RunState  `json:"state,omitempty"`
	Trigger  string    `json:"trigger,omitempty"`
	Session  string    `json:"session,omitempty"`
	Origin   string    `json:"origin,omitempty"`
	Since    int64     `json:"since,omitempty"`
	Until    int64     `json:"until,omitempty"`
	Failed   bool      `json:"failed,omitempty"`
	SkipNoop bool      `json:"skipNoop,omitempty"`
	Limit    int       `json:"limit,omitempty"`
	Cursor   string    `json:"cursor,omitempty"`
}

// HistoryListResult is one page of runs; Next is the cursor of the following page. Unread counts
// the runs another version of jk recorded that this one does not read, left out of Runs.
type HistoryListResult struct {
	Runs   []RunSummary `json:"runs,omitempty"`
	Next   string       `json:"next,omitempty"`
	Unread int          `json:"unread,omitempty"`
}

// RunSummary is one run in a listing: the head of its record.
type RunSummary struct {
	Workspace     string      `json:"workspace"`
	Dir           string      `json:"dir,omitempty"`
	BuildNumber   int64       `json:"buildNumber"`
	Job           int64       `json:"job,omitempty"`
	Origin        string      `json:"origin,omitempty"`
	Verb          string      `json:"verb"`
	Trigger       string      `json:"trigger,omitempty"`
	Session       string      `json:"session,omitempty"`
	Commit        string      `json:"commit,omitempty"`
	State         RunState    `json:"state"`
	Status        JobStatus   `json:"status,omitempty"`
	ExitCode      int         `json:"exitCode,omitempty"`
	Noop          string      `json:"noop,omitempty"`
	BegunAt       int64       `json:"begunAt"`
	StartedAt     int64       `json:"startedAt,omitempty"`
	FinishedAt    int64       `json:"finishedAt,omitempty"`
	DurationMs    int64       `json:"durationMs,omitempty"`
	SuspendedMs   int64       `json:"suspendedMs,omitempty"`
	Errors        int         `json:"errors,omitempty"`
	Warnings      int         `json:"warnings,omitempty"`
	Members       int         `json:"members,omitempty"`
	FailedMembers int         `json:"failedMembers,omitempty"`
	Tests         *TestTotals `json:"tests,omitempty"`
	DetailsPath   string      `json:"detailsPath,omitempty"`
	ResultsPath   string      `json:"resultsPath,omitempty"`
}

// TestTotals are a job's test counts.
type TestTotals struct {
	Total         int `json:"total"`
	Passed        int `json:"passed"`
	Failed        int `json:"failed,omitempty"`
	Skipped       int `json:"skipped,omitempty"`
	Aborted       int `json:"aborted,omitempty"`
	Replayed      int `json:"replayed,omitempty"`
	PassedOnRerun int `json:"passedOnRerun,omitempty"`
	Containers    int `json:"containers,omitempty"`
	// FailedContainers counts the containers that failed before any test of theirs ran (a package
	// that does not compile); the other counts, all of tests, do not hold them.
	FailedContainers int   `json:"failedContainers,omitempty"`
	DurationMs       int64 `json:"durationMs,omitempty"`
}

// HistoryGetParams: history/get (client → jkd) names a run by Dir and Build, or by Job.
type HistoryGetParams struct {
	Dir   string `json:"dir,omitempty"`
	Build int64  `json:"build,omitempty"`
	Job   int64  `json:"job,omitempty"`
}

// HistoryDetailsParams: history/details (client → jkd), a page of a run's details transcript.
type HistoryDetailsParams struct {
	Dir      string   `json:"dir,omitempty"`
	Build    int64    `json:"build,omitempty"`
	Job      int64    `json:"job,omitempty"`
	Types    []string `json:"types,omitempty"`
	Tail     int      `json:"tail,omitempty"`
	Next     int      `json:"next,omitempty"`
	MaxBytes int      `json:"maxBytes,omitempty"`
}

// HistoryDetailsResult is one page of a transcript, oldest first; the events stay raw job events.
type HistoryDetailsResult struct {
	Path      string            `json:"path"`
	Types     []string          `json:"types"`
	Count     int               `json:"count"`
	Events    []json.RawMessage `json:"events,omitempty"`
	Truncated bool              `json:"truncated,omitempty"`
	Next      int               `json:"next,omitempty"`
}

// HistoryLastParams: history/last (client → jkd), the newest settled run of the workspace
// matching the filter.
type HistoryLastParams struct {
	Dir      string    `json:"dir"`
	Verb     string    `json:"verb,omitempty"`
	Status   JobStatus `json:"status,omitempty"`
	State    RunState  `json:"state,omitempty"`
	Trigger  string    `json:"trigger,omitempty"`
	Session  string    `json:"session,omitempty"`
	Origin   string    `json:"origin,omitempty"`
	Since    int64     `json:"since,omitempty"`
	Until    int64     `json:"until,omitempty"`
	Failed   bool      `json:"failed,omitempty"`
	SkipNoop bool      `json:"skipNoop,omitempty"`
}

// HistoryLastResult holds the run; absent when the workspace has none. Unread counts the runs
// another version of jk recorded that this one does not read.
type HistoryLastResult struct {
	Run    *RunSummary `json:"run,omitempty"`
	Unread int         `json:"unread,omitempty"`
}

// RunOwner names the daemon instance writing a running record.
type RunOwner struct {
	Instance string `json:"instance"`
	PID      int    `json:"pid"`
	// Start is the daemon process's start as its OS keeps it, an opaque word, when the OS said.
	Start string `json:"start,omitempty"`
}

// PhaseRecord is one coarse phase of a run at its latest status.
type PhaseRecord struct {
	Phase   string `json:"phase"`
	Status  string `json:"status"`
	Label   string `json:"label,omitempty"`
	StartMs int64  `json:"startMs,omitempty"`
	EndMs   int64  `json:"endMs,omitempty"`
}

// StepRecord is one step's timings and outcome in a run.
type StepRecord struct {
	Step        string `json:"step"`
	Kind        string `json:"kind,omitempty"`
	Stage       string `json:"stage,omitempty"`
	Label       string `json:"label,omitempty"`
	Status      string `json:"status,omitempty"`
	CacheHit    bool   `json:"cacheHit,omitempty"`
	StartMs     int64  `json:"startMs,omitempty"`
	EndMs       int64  `json:"endMs,omitempty"`
	DurationMs  int64  `json:"durationMs,omitempty"`
	WaitMs      int64  `json:"waitMs,omitempty"`
	HoldMs      int64  `json:"holdMs,omitempty"`
	PredictedMs int64  `json:"predictedMs,omitempty"`
	Rung        string `json:"rung,omitempty"`
	Waiting     string `json:"waiting,omitempty"`
	Suspended   bool   `json:"suspended,omitempty"`
	Tests       bool   `json:"tests,omitempty"`
	// Phases are StepFinished's.
	Phases []StepPhase `json:"phases,omitempty"`
}

// MemberRecord is one member's part of a run, its steps in plan order.
type MemberRecord struct {
	Member     string       `json:"member"`
	Name       string       `json:"name,omitempty"`
	Packs      []string     `json:"packs,omitempty"`
	Status     string       `json:"status,omitempty"`
	StartMs    int64        `json:"startMs,omitempty"`
	DurationMs int64        `json:"durationMs,omitempty"`
	Steps      []StepRecord `json:"steps,omitempty"`
}

// DiagRecord is one diagnostic and the step that reported it.
type DiagRecord struct {
	Member     string     `json:"member,omitempty"`
	Step       string     `json:"step,omitempty"`
	Diagnostic Diagnostic `json:"diagnostic"`
}

// RunRecord answers history/get: one run's durable record as the journal writes it.
type RunRecord struct {
	Workspace        string    `json:"workspace"`
	Dir              string    `json:"dir,omitempty"`
	BuildNumber      int64     `json:"buildNumber"`
	Job              int64     `json:"job,omitempty"`
	Origin           string    `json:"origin,omitempty"`
	Verb             string    `json:"verb"`
	Trigger          string    `json:"trigger,omitempty"`
	Session          string    `json:"session,omitempty"`
	Client           string    `json:"client,omitempty"`
	Version          string    `json:"version,omitempty"`
	Commit           string    `json:"commit,omitempty"`
	Shape            string    `json:"shape,omitempty"`
	State            RunState  `json:"state"`
	IncompleteReason string    `json:"incompleteReason,omitempty"`
	Status           JobStatus `json:"status,omitempty"`
	ExitCode         int       `json:"exitCode,omitempty"`
	Errors           int       `json:"errors,omitempty"`
	Warnings         int       `json:"warnings,omitempty"`
	Noop             string    `json:"noop,omitempty"`
	// Checks are the checks the run ran (JobOutcome.Checks).
	Checks []string `json:"checks,omitempty"`
	// SuitesLeft are the suites the run left out (JobOutcome.SuitesLeft).
	SuitesLeft []SuiteLeft  `json:"suitesLeft,omitempty"`
	Warning    string       `json:"warning,omitempty"`
	Error      *ErrorObject `json:"error,omitempty"`

	BegunAt     int64  `json:"begunAt"`
	StartedAt   int64  `json:"startedAt,omitempty"`
	FinishedAt  int64  `json:"finishedAt,omitempty"`
	DurationMs  int64  `json:"durationMs,omitempty"`
	QueuedMs    int64  `json:"queuedMs,omitempty"`
	SuspendedMs int64  `json:"suspendedMs,omitempty"`
	HeldMs      int64  `json:"heldMs,omitempty"`
	EtaMs       *int64 `json:"etaMs,omitempty"`

	Request *BuildRequest   `json:"request,omitempty"`
	Args    json.RawMessage `json:"args,omitempty"`

	Phases             []PhaseRecord  `json:"phases,omitempty"`
	Members            []MemberRecord `json:"members,omitempty"`
	Diagnostics        []DiagRecord   `json:"diagnostics,omitempty"`
	DiagnosticsDropped int            `json:"diagnosticsDropped,omitempty"`
	Tests              *TestTotals    `json:"tests,omitempty"`
	Notes              []string       `json:"notes,omitempty"`

	Events        int64 `json:"events,omitempty"`
	LastSeq       int64 `json:"lastSeq,omitempty"`
	OutputLines   int64 `json:"outputLines,omitempty"`
	OutputDropped int64 `json:"outputDropped,omitempty"`

	Owner *RunOwner `json:"owner,omitempty"`
}

// TestsFlakyParams: tests/flaky (client → jkd).
type TestsFlakyParams struct {
	Dir    string `json:"dir"`
	Window int    `json:"window,omitempty"`
	Member string `json:"member,omitempty"`
	Limit  int    `json:"limit,omitempty"`
	// Test is a test's name, or a part of one, to be answered as the results spell it (TestsFlakyResult.Test).
	Test string `json:"test,omitempty"`
}

// FlakyTest is a test whose recent runs disagree with each other.
type FlakyTest struct {
	Member    string `json:"member"`
	Test      TestID `json:"test"`
	History   string `json:"history"`
	Runs      int    `json:"runs"`
	Reruns    int    `json:"reruns"`
	Flips     int    `json:"flips"`
	LastBuild int64  `json:"lastBuild"`
}

// TestsFlakyResult answers tests/flaky.
type TestsFlakyResult struct {
	Tests []FlakyTest `json:"tests,omitempty"`
	// Test is TestsFlakyParams.Test with the workspace's secrets masked, as they are in every name here:
	// the tests asked for are those whose names hold it.
	Test string `json:"test,omitempty"`
	// Quarantine is the workspace's quarantine file, each entry with its history; Policy when
	// jkd quarantines on its own; QuarantineError why the file could not be read (its failures
	// then fail the run).
	Quarantine      []QuarantinedTest `json:"quarantine,omitempty"`
	Policy          *QuarantinePolicy `json:"policy,omitempty"`
	QuarantineError string            `json:"quarantineError,omitempty"`
}

// QuarantinedTest is one entry of a workspace's quarantine (.jk/test/quarantine.toml).
type QuarantinedTest struct {
	Container string `json:"container"`
	Member    string `json:"member,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Since     string `json:"since,omitempty"`
	Issue     string `json:"issue,omitempty"`
	IssueURL  string `json:"issueUrl,omitempty"`
	// History is the container's marks in the member it ran in (FlakyTest.history, with | for a
	// release); RerunPasses and Runs count the re-run passes in the policy's window since the
	// last release.
	History     string `json:"history,omitempty"`
	RerunPasses int    `json:"rerunPasses,omitempty"`
	Runs        int    `json:"runs,omitempty"`
}

// QuarantinePolicy is when jkd quarantines a container on its own: Flakes re-run passes in its
// last Runs runs; Flakes 0 is never.
type QuarantinePolicy struct {
	Flakes int `json:"flakes"`
	Runs   int `json:"runs"`
}

// TestsQuarantineParams: tests/quarantine (client → jkd). Action issue tracks the quarantined
// container Test names (qualified, or its short name) under an issue (Issue, IssueURL: at least
// one); release deletes its entries and marks the release in its history.
type TestsQuarantineParams struct {
	Dir      string `json:"dir"`
	Action   string `json:"action"`
	Test     string `json:"test"`
	Issue    string `json:"issue,omitempty"`
	IssueURL string `json:"issueUrl,omitempty"`
}

// TestsQuarantineResult answers tests/quarantine: the entries as written (issue) or deleted
// (release); none when no entry holds the container named.
type TestsQuarantineResult struct {
	Entries []QuarantinedTest `json:"entries,omitempty"`
}

// TestsSlowestParams: tests/slowest (client → jkd).
type TestsSlowestParams struct {
	Dir        string `json:"dir"`
	Member     string `json:"member,omitempty"`
	MinMs      int64  `json:"minMs,omitempty"`
	Limit      int    `json:"limit,omitempty"`
	Containers bool   `json:"containers,omitempty"`
}

// SlowTest is a test ranked by the median of its recent walls.
type SlowTest struct {
	Member    string `json:"member"`
	Test      TestID `json:"test"`
	MedianMs  int64  `json:"medianMs"`
	LastMs    int64  `json:"lastMs"`
	Samples   int    `json:"samples"`
	LastBuild int64  `json:"lastBuild"`
}

// TestsSlowestResult answers tests/slowest.
type TestsSlowestResult struct {
	Tests []SlowTest `json:"tests,omitempty"`
}

// StepsSlowestParams: steps/slowest (client → jkd).
type StepsSlowestParams struct {
	Dir    string `json:"dir"`
	Member string `json:"member,omitempty"`
	MinMs  int64  `json:"minMs,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

// SlowStep is a step ranked by the median of its recent walls.
type SlowStep struct {
	Member   string `json:"member"`
	Step     string `json:"step"`
	Kind     string `json:"kind,omitempty"`
	MedianMs int64  `json:"medianMs"`
	LastMs   int64  `json:"lastMs"`
	Samples  int    `json:"samples"`
}

// StepsSlowestResult answers steps/slowest.
type StepsSlowestResult struct {
	Steps []SlowStep `json:"steps,omitempty"`
}
