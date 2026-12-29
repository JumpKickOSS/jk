package journal

import (
	"jumpkick.build/jk/protocol"
)

// Meta is what the daemon knows about a job when it begins recording it: who asked, for what,
// where. Every field but Workspace and Verb is optional.
type Meta struct {
	// Workspace is the workspace root, absolute. Runs are kept, numbered and pruned per workspace.
	Workspace string
	// Dir is where the job was asked for (a member directory, a worktree); Workspace when empty.
	Dir     string
	Verb    string
	Origin  string
	Trigger string // cli, mcp, web, ide, …
	Session string // the requesting session (an MCP connection, an IDE window, a tty)
	Client  string // the client's name
	Version string // jk's version
	Commit  string // the checkout's commit, when the daemon read one
	// Shape fingerprints what shaped the request (profile, forced, test filter) for the step
	// history; derived from Request when empty.
	Shape string
	// Request is kept without the logins in its URLs. The arguments a verb hands on (jk run's, jk dev's)
	// are not kept: they are the program's, and may be its secrets.
	Request *protocol.BuildRequest
	// LatestResults is where the latest copy of the results file is written: empty means
	// <Workspace>/target/jk-results.md, "-" means no latest copy.
	LatestResults string
}

// RunState is where a record is in its life.
type RunState string

// Run states. A record is written "running" when the job begins and "finished" when its
// job-finished event arrives. A running record whose daemon is gone is "incomplete": rebuilt from
// its details transcript, every step it had reached kept, its outcome unknown.
const (
	StateRunning    RunState = "running"
	StateFinished   RunState = "finished"
	StateIncomplete RunState = "incomplete"
)

// StatusInterrupted is the status of a step a record ends with in flight: the job died (an
// incomplete record) or settled without the step's terminal event.
const StatusInterrupted = "interrupted"

// Owner names the daemon instance writing a running record.
type Owner struct {
	Instance string `json:"instance"`
	PID      int    `json:"pid"`
	// Start is the process's start as the OS keeps it (proc.Owner.Start), when it said, so a pid
	// handed to a later process is not taken for the daemon that wrote the record.
	Start string `json:"start,omitempty"`
}

// Record is the durable outcome of one job: record.json in its run directory. Additive and
// versionless: readers ignore fields they do not know, and an absent field reads as its zero.
type Record struct {
	Workspace   string   `json:"workspace"`
	Dir         string   `json:"dir,omitempty"`
	BuildNumber int64    `json:"buildNumber"`
	Job         int64    `json:"job,omitempty"`
	Origin      string   `json:"origin,omitempty"`
	Verb        string   `json:"verb"`
	Trigger     string   `json:"trigger,omitempty"`
	Session     string   `json:"session,omitempty"`
	Client      string   `json:"client,omitempty"`
	Version     string   `json:"version,omitempty"`
	Commit      string   `json:"commit,omitempty"`
	Shape       string   `json:"shape,omitempty"`
	State       RunState `json:"state"`
	// IncompleteReason says why an incomplete record has no outcome.
	IncompleteReason string             `json:"incompleteReason,omitempty"`
	Status           protocol.JobStatus `json:"status,omitempty"`
	// ExitCode is the outcome's, what the command exited with; derived where the outcome names none: 0
	// succeeded, 1 failed, 4 failed on red tests alone, 130 cancelled.
	ExitCode int    `json:"exitCode,omitempty"`
	Errors   int    `json:"errors,omitempty"`
	Warnings int    `json:"warnings,omitempty"`
	Noop     string `json:"noop,omitempty"`
	// Checks are the checks the run ran, run or from the cache (protocol.JobOutcome.Checks).
	Checks []string `json:"checks,omitempty"`
	// SuitesLeft are the test suites the run left out (protocol.JobOutcome.SuitesLeft).
	SuitesLeft []protocol.SuiteLeft  `json:"suitesLeft,omitempty"`
	Warning    string                `json:"warning,omitempty"`
	Error      *protocol.ErrorObject `json:"error,omitempty"`

	// Instants are Unix milliseconds. BegunAt is when recording began (submit), StartedAt when the
	// job was admitted, FinishedAt when it settled.
	BegunAt     int64 `json:"begunAt"`
	StartedAt   int64 `json:"startedAt,omitempty"`
	FinishedAt  int64 `json:"finishedAt,omitempty"`
	DurationMs  int64 `json:"durationMs,omitempty"`
	QueuedMs    int64 `json:"queuedMs,omitempty"`
	SuspendedMs int64 `json:"suspendedMs,omitempty"`
	HeldMs      int64 `json:"heldMs,omitempty"`
	// EtaMs is the estimate the job started with, for scoring the ETA model against DurationMs.
	EtaMs *int64 `json:"etaMs,omitempty"`

	Request *protocol.BuildRequest `json:"request,omitempty"`

	Phases      []PhaseRecord  `json:"phases,omitempty"`
	Members     []MemberRecord `json:"members,omitempty"`
	Diagnostics []DiagRecord   `json:"diagnostics,omitempty"`
	// DiagnosticsDropped counts diagnostics past the record's cap; details.jsonl has them all.
	DiagnosticsDropped int         `json:"diagnosticsDropped,omitempty"`
	Tests              *TestTotals `json:"tests,omitempty"`
	Notes              []string    `json:"notes,omitempty"`

	Events        int64 `json:"events,omitempty"`
	LastSeq       int64 `json:"lastSeq,omitempty"`
	OutputLines   int64 `json:"outputLines,omitempty"`
	OutputDropped int64 `json:"outputDropped,omitempty"`

	Owner *Owner `json:"owner,omitempty"`
}

// PhaseRecord is one coarse phase of the job, at its latest status.
type PhaseRecord struct {
	Phase   string `json:"phase"`
	Status  string `json:"status"`
	Label   string `json:"label,omitempty"`
	StartMs int64  `json:"startMs,omitempty"`
	EndMs   int64  `json:"endMs,omitempty"`
}

// MemberRecord is one member's part of the job, its steps in plan order.
type MemberRecord struct {
	Member     string       `json:"member"`
	Name       string       `json:"name,omitempty"`
	Packs      []string     `json:"packs,omitempty"`
	Status     string       `json:"status,omitempty"` // succeeded, failed, cancelled, skipped; empty: never settled
	StartMs    int64        `json:"startMs,omitempty"`
	DurationMs int64        `json:"durationMs,omitempty"`
	Steps      []StepRecord `json:"steps,omitempty"`
}

// StepRecord is one step's timings and outcome. StartMs and EndMs are milliseconds since the job
// started. DurationMs is the wall, WaitMs the part of it blocked on a shared resource, HoldMs the
// part the build spent on hold for memory. A step a suspension or clock gap ran across is
// Suspended: its wall is not what it costs.
type StepRecord struct {
	Step        string `json:"step"`
	Kind        string `json:"kind,omitempty"`
	Stage       string `json:"stage,omitempty"`
	Label       string `json:"label,omitempty"`
	Status      string `json:"status,omitempty"` // succeeded, failed, cached, skipped, cancelled, running, interrupted; empty: never started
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
	// Tests is set on a step that reported test results.
	Tests bool `json:"tests,omitempty"`
	// Phases are what the parts of a step that kept or restored an installer's tree took.
	Phases []protocol.StepPhase `json:"phases,omitempty"`
}

// DiagRecord is one diagnostic and the step that reported it.
type DiagRecord struct {
	Member     string              `json:"member,omitempty"`
	Step       string              `json:"step,omitempty"`
	Diagnostic protocol.Diagnostic `json:"diagnostic"`
}

// TestTotals are a job's test counts. Replayed counts the tests whose outcome was replayed from an
// earlier run under the same inputs rather than run, by jk or from the test tool's own cache
// (TestContainerResult.FromCache); they are inside the other counts.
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

// CaseRecord is one test case's final result in a job. Rerun marks a case that failed and then
// passed on a later attempt within the job.
type CaseRecord struct {
	Member string              `json:"member,omitempty"`
	Step   string              `json:"step,omitempty"`
	Result protocol.TestResult `json:"result"`
	Rerun  bool                `json:"rerun,omitempty"`
}

// ContainerRecord is one finished test container in a job.
type ContainerRecord struct {
	Member string                       `json:"member,omitempty"`
	Step   string                       `json:"step,omitempty"`
	Result protocol.TestContainerResult `json:"result"`
}

// TestReport is a job's test results in the neutral model: tests.jsonl in its run directory.
//
// A report built from a list (Cases and Containers alone) holds every case. One a run settles
// with, or read back from tests.jsonl, is summarized: Cases holds only the cases a report shows
// (failed and aborted ones, and those that passed on a later attempt), Containers the outermost
// containers and the nested ones that failed or were slow, Slow the slowest of the other cases,
// and the counts are of every case; the whole list is on disk.
type TestReport struct {
	Cases      []CaseRecord
	Containers []ContainerRecord
	// Slow are the slowest of the cases a summarized report does not hold (not counted again).
	Slow []CaseRecord

	summarized bool
	counts     []*containerCount
	spill      *spill // a settling run's spilled results
}

// count is the report's counts per outermost container.
func (tr *TestReport) count() []*containerCount {
	if tr.summarized {
		return tr.counts
	}
	return countTests(tr.Cases, tr.Containers)
}

// hasCases says whether any case was reported one by one.
func (tr *TestReport) hasCases() bool {
	if !tr.summarized {
		return len(tr.Cases) > 0
	}
	for _, c := range tr.counts {
		if c.cases {
			return true
		}
	}
	return false
}

// empty says whether the report holds no test at all.
func (tr *TestReport) empty() bool {
	return len(tr.Cases)+len(tr.Containers) == 0 && (tr.spill == nil || tr.spill.caseEntries.n+tr.spill.contEntries.n == 0)
}

// Summary is one run in a listing: the record's head.
type Summary struct {
	Workspace     string             `json:"workspace"`
	Dir           string             `json:"dir,omitempty"`
	BuildNumber   int64              `json:"buildNumber"`
	Job           int64              `json:"job,omitempty"`
	Origin        string             `json:"origin,omitempty"`
	Verb          string             `json:"verb"`
	Trigger       string             `json:"trigger,omitempty"`
	Session       string             `json:"session,omitempty"`
	Commit        string             `json:"commit,omitempty"`
	State         RunState           `json:"state"`
	Status        protocol.JobStatus `json:"status,omitempty"`
	ExitCode      int                `json:"exitCode,omitempty"`
	Noop          string             `json:"noop,omitempty"`
	BegunAt       int64              `json:"begunAt"`
	StartedAt     int64              `json:"startedAt,omitempty"`
	FinishedAt    int64              `json:"finishedAt,omitempty"`
	DurationMs    int64              `json:"durationMs,omitempty"`
	SuspendedMs   int64              `json:"suspendedMs,omitempty"`
	Errors        int                `json:"errors,omitempty"`
	Warnings      int                `json:"warnings,omitempty"`
	Members       int                `json:"members,omitempty"`
	FailedMembers int                `json:"failedMembers,omitempty"`
	Tests         *TestTotals        `json:"tests,omitempty"`
	// Paths of the run's files. Not stored: filled in when read.
	RunDir      string `json:"-"`
	DetailsPath string `json:"-"`
	ResultsPath string `json:"-"`
}

func (r *Record) summary() Summary {
	s := Summary{
		Workspace: r.Workspace, Dir: r.Dir, BuildNumber: r.BuildNumber, Job: r.Job, Origin: r.Origin,
		Verb: r.Verb, Trigger: r.Trigger, Session: r.Session, Commit: r.Commit, State: r.State,
		Status: r.Status, ExitCode: r.ExitCode, Noop: r.Noop, BegunAt: r.BegunAt, StartedAt: r.StartedAt,
		FinishedAt: r.FinishedAt, DurationMs: r.DurationMs, SuspendedMs: r.SuspendedMs, Errors: r.Errors, Warnings: r.Warnings,
		Members: len(r.Members), Tests: r.Tests,
	}
	for _, m := range r.Members {
		if m.Status == "failed" {
			s.FailedMembers++
		}
	}
	return s
}
