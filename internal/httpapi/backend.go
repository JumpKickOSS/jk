package httpapi

import (
	"context"
	"encoding/json"
	"strconv"

	"jumpkick.build/jk/internal/srctree"
)

// The daemon satisfies these interfaces; the server holds whichever it is given and answers 501
// `unsupported` on the routes of one it was not. Payloads are the client contract's JSON
// (protocol/schema), passed through as raw bytes: this package never decodes what it does not
// route on, so the schemas stay the one definition and a field added there reaches the web UI
// without a change here. Every method honours ctx (the request's: it ends when the client goes)
// and reports failures as an error carrying a JSON-RPC code ([Error], or any error with an
// `ErrorCode() int64` method), which the server maps to an HTTP status.

// Status answers `daemon/status`.
type Status interface {
	// Status returns the `daemon/status` result (StatusResult).
	Status(ctx context.Context) (json.RawMessage, error)
}

// Jobs is the job model: `job/submit`, `job/cancel`, `job/suspend`, `job/resume`, and a job's
// event log for `job/attach`-style reading.
type Jobs interface {
	// Submit starts a job from `job/submit` params (SubmitParams). The server always sets
	// `detach: true` (an HTTP request does not hold a job open) and defaults `origin` and
	// `trigger`; the result is the detached submit's JobOutcome (status `detached`, with `job`).
	// A same-project job in flight is code -32007 (already-running) with its job in data.
	Submit(ctx context.Context, params json.RawMessage) (json.RawMessage, error)
	// Job describes one job, running or settled. An unknown job is code -32009 (unknown-job).
	Job(ctx context.Context, job int64) (JobInfo, error)
	// JobEvents returns the job's events with seq > afterSeq, at most max of them, waiting until
	// at least one exists, the job has settled, or ctx ends (then ctx.Err()). done reports that the
	// job has settled and the returned events reach its last one. The daemon keeps a job's events,
	// so a reader that falls behind reads on from where it was; the job never waits for it.
	JobEvents(ctx context.Context, job, afterSeq int64, max int) (events []Event, done bool, err error)
	// Cancel answers `job/cancel` params (CancelParams: a job, or every live job under a dir)
	// with its CancelResult. Unknown is `cancelled: false`, not an error.
	Cancel(ctx context.Context, params json.RawMessage) (json.RawMessage, error)
	// Suspend and Resume answer `job/suspend` / `job/resume` with a ControlResult.
	Suspend(ctx context.Context, job int64) (json.RawMessage, error)
	Resume(ctx context.Context, job int64) (json.RawMessage, error)
}

// JobInfo is what the server needs to know about one job.
type JobInfo struct {
	// Summary is the body of `GET /api/jobs/{id}`: the job's JobSummary as `daemon/status` lists
	// it, which a settled job may extend with its `outcome`.
	Summary json.RawMessage
	// LastSeq is the seq of the job's newest event (0 before any).
	LastSeq int64
	// Settled is true once the job's last event has been appended.
	Settled bool
}

// Event is one event of a job's stream.
type Event struct {
	// Seq is the event's `seq`, consecutive per job from 1.
	Seq int64
	// Type is the event's `type` (`job-started`, `step-finished`, ...): the SSE event name.
	Type string
	// Data is the whole event object as `job/event` carries it (job, seq, type and the rest).
	Data json.RawMessage
}

// Projects answers `project/info`.
type Projects interface {
	// ProjectInfo takes ProjectInfoParams and returns ProjectInfo.
	ProjectInfo(ctx context.Context, params json.RawMessage) (json.RawMessage, error)
}

// IdeModels answers the IDE model of a project (ide/model): its params, and the first serving
// pack's model document; a workspace that does not resolve is an error.
type IdeModels interface {
	IdeModel(ctx context.Context, params json.RawMessage) (json.RawMessage, error)
}

// Files opens the source files of a workspace this daemon knows, for the file viewer.
type Files interface {
	// Files opens the tree at dir, a workspace's root as its history names it. A directory the
	// daemon ran nothing in, or one that is gone, is code -32009, whatever is on disk there: a
	// request does not choose what is served.
	Files(ctx context.Context, dir string) (*srctree.Tree, error)
}

// HistoryQuery selects build records, newest first.
type HistoryQuery struct {
	Dir    string // only runs in this checkout (absolute path); empty for all
	Before string // a record id: only records older than it
	Since  int64  // Unix ms: only records finished at or after it (and runs still going)
	Limit  int    // at most this many (the server clamps it to 1..500, default 200)
}

// DetailsQuery selects a page of a run's transcript, counted from its newest event.
type DetailsQuery struct {
	Types    []string // event types; empty for the journal's own default, "*" for every one
	Tail     int      // at most this many events; 0 for the journal's own default and limit
	Next     int      // how many of the newest matching events to pass over
	MaxBytes int      // budget for the events answered; 0 for the journal's own default
}

// History reads the journal: build records and their details transcripts.
type History interface {
	// History returns a JSON array of build records, newest first.
	History(ctx context.Context, q HistoryQuery) (json.RawMessage, error)
	// Record returns one build record by id (or build number as text). Unknown is code -32009.
	Record(ctx context.Context, id string) (json.RawMessage, error)
	// Details returns a page of a record's details transcript (HistoryDetailsResult).
	Details(ctx context.Context, id string, q DetailsQuery) (json.RawMessage, error)
}

// Config returns the effective machine configuration for the dashboard's Configuration panel:
// `{path, parseError?, rows: [{key, default, value, overridden}]}`.
type Config interface {
	Config(ctx context.Context) (json.RawMessage, error)
}

// Toolchains lists the toolchain store: installed and pinned toolchains (`toolchain:<kind>:<identity>`).
type Toolchains interface {
	Toolchains(ctx context.Context) (json.RawMessage, error)
}

// Presence hears about dashboard tabs: each `/api/events` stream is one tab, named by the
// `stream` of the `presence` frame it receives first; the tab posts how it stands (visible,
// focused, last input, notification permission) to `/api/events/{stream}`. The daemon uses it to
// pick where a decision is shown, and answers through [Server.DeliverTo].
type Presence interface {
	StreamOpened(stream string)
	StreamReport(stream string, report json.RawMessage)
	StreamClosed(stream string)
}

// Snapshotter stands in for missed history on a dashboard stream that cannot be replayed from the
// ring (a first connect, or a Last-Event-ID the ring no longer holds).
type Snapshotter interface {
	// Snapshot returns frames delivered to the joining stream alone before live ones: for each
	// job in flight, its events compacted to what a page needs to draw it (job-started, plan,
	// member and step terminals, the newest progress and eta, its diagnostics), in seq order.
	// Overlap with live frames is harmless: the page folds events idempotently.
	Snapshot(ctx context.Context) ([]Event, error)
}

// JSON-RPC error codes the server maps to HTTP statuses (protocol/README.md, "Errors").
const (
	CodeParseError       = -32700
	CodeInvalidRequest   = -32600
	CodeMethodNotFound   = -32601
	CodeInvalidParams    = -32602
	CodeInternal         = -32603
	CodeRequestCancelled = -32800
	CodeRequestFailed    = -32000
	CodeVersionSkew      = -32001
	CodeShuttingDown     = -32002
	CodeDeadline         = -32003
	CodeQueueWait        = -32004
	CodeMemoryBudget     = -32005
	CodeDisk             = -32006
	CodeAlreadyRunning   = -32007
	CodeAuth             = -32008
	CodeUnknownJob       = -32009
	CodeUnsupported      = -32010
)

// Error is a failure with a JSON-RPC code, as the client contract's error object.
type Error struct {
	Code    int64
	Message string
	Data    json.RawMessage
}

func (e *Error) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return "error " + strconv.FormatInt(e.Code, 10)
}

// ErrorCode reports the JSON-RPC code.
func (e *Error) ErrorCode() int64 { return e.Code }

// ErrorData reports the error's data.
func (e *Error) ErrorData() json.RawMessage { return e.Data }
