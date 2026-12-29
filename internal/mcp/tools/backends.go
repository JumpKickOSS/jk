package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
)

// Backends is what the daemon wires behind the tools. Any may be nil: a tool
// whose backend is missing answers that it is not available here, and the
// rest work.
type Backends struct {
	Jobs       Jobs
	Journal    Journal
	Daemon     Daemon
	Projects   Projects
	Deps       Deps
	Lifecycle  Lifecycle
	Ide        IdeFiles
	Toolchains Toolchains
	Config     Config
	Graphs     Graphs
	Apps       Apps
	// Ops is the housekeeping tools' backend (explain, disk, affected_tests, doctor, machine);
	// nil lists none of them.
	Ops Ops
	// Signatures, when set, reports whether the signature tool changes the functions of the
	// project at a directory (a pack it builds with says so): the default list carries the tool
	// only there.
	Signatures func(project string) bool
	// Refactor edits code; nil is [NoRefactor].
	Refactor Refactor
	// Skills is the skill pages; nil is [DefaultSkills].
	Skills Skills
	// Timing is the waits' clock; zero fields take the defaults.
	Timing Timing
}

// InvalidError is a backend's refusal of an argument: the agent gets the
// message as a result flagged isError and corrects the call.
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

// Invalid is an [InvalidError].
func Invalid(msg string) error { return &InvalidError{Msg: msg} }

// ErrUnknownJob is a job id the daemon never issued, or has forgotten.
var ErrUnknownJob = errors.New("unknown job")

// --- jobs ---

// JobSpec is a job a tool asks for: build, test, gate, lock and the rest,
// each the same job the CLI verb starts.
type JobSpec struct {
	Kind        string   `json:"kind"`
	Dir         string   `json:"dir"`
	Members     []string `json:"members,omitempty"`
	Tests       []string `json:"tests,omitempty"` // test containers: classes, packages, files
	Suites      []string `json:"suites,omitempty"`
	IncludeTags []string `json:"includeTags,omitempty"`
	ExcludeTags []string `json:"excludeTags,omitempty"`
	SkipTests   bool     `json:"skipTests,omitempty"`
	// SkipKinds are step kinds the plan leaves out (patterns as BuildRequest's): a refactoring's
	// check build skips the test stage's, so it compiles the tests without running them.
	SkipKinds []string `json:"skipKinds,omitempty"`
	// Check asks a verb that rewrites sources (format) to report instead.
	Check bool `json:"check,omitempty"`
	// Update is a lock job's packages to move to their newest allowed versions; Freshen with
	// none moves every package.
	Update  []string `json:"update,omitempty"`
	Freshen bool     `json:"freshen,omitempty"`
	// Relock is a lock job that is jk lock itself (BuildRequest.Relock), not one after an edit.
	Relock bool `json:"-"`
	// LockMembers are the members a lock job after an edit resolves too (BuildRequest.LockMembers).
	LockMembers []string `json:"-"`
	// Undo names the edits the lock job follows (BuildRequest.Undo).
	Undo []string `json:"-"`
	// Workers caps how many of the job's actions run at once (0: the daemon's slots); set by jkd's
	// own background jobs, never by a tool's arguments.
	Workers int `json:"-"`
	// MembersOnly builds Members' actions and only what they consume of their dependencies
	// (BuildRequest.MembersOnly); set by jkd's own jobs (a refactoring's builds).
	MembersOnly bool `json:"-"`
	// Publish is a publish job's choice, from the publish tool only: without Upload it is a dry
	// run that sends nothing.
	Publish *PublishSpec `json:"publish,omitempty"`
	// Session is the MCP session label the run journals under; Goal the task.
	Session string `json:"session,omitempty"`
	Goal    string `json:"goal,omitempty"`
	// Env is the environment the job runs in and is keyed on: the calling client's (mcp.Call.Env),
	// nil for the daemon's minimal one. Never written out with the spec.
	Env map[string]string `json:"-"`
	// Own marks a job jkd starts by itself, which no client asked for (protocol.TriggerJkd).
	Own bool `json:"-"`
}

// JobProgress is a live job as a waiting call reports it.
type JobProgress struct {
	Kind string
	// Step is the running step, "<member>: <step>" when the job has several
	// members; "" when none is running.
	Step string
	// Percent of the job, NaN when unknown.
	Percent float64
	// Held is a job waiting for system memory; HeldMs how long so far (this
	// hold), TotalHeldMs over the job; Need and Free the bytes when known.
	Held        bool
	HeldMs      int64
	TotalHeldMs int64
	NeedBytes   int64
	FreeBytes   int64
}

// JobRow is one live or queued job, as status lists it.
type JobRow struct {
	Job     int64  `json:"jid"`
	Kind    string `json:"kind"`
	Dir     string `json:"dir"`
	State   string `json:"state"`
	SinceMs int64  `json:"since,omitempty"`
	Ahead   int    `json:"ahead,omitempty"`
}

// Jobs is the daemon's job registry.
type Jobs interface {
	// JobKinds are the job kinds Submit starts, the default (test) first.
	JobKinds() []string
	// Submit starts spec. When the same job still waits its turn the answer
	// is that job's id. One that has begun is not joined: it may have read a
	// file before the caller's last edit; the new job runs after it. An
	// argument the daemon refuses is an [InvalidError].
	Submit(ctx context.Context, spec JobSpec) (int64, error)
	// Wait blocks until the job has settled and its record is written (nil),
	// ctx ends (ctx.Err()), or the job is unknown ([ErrUnknownJob]). A job
	// that settled before the call returns nil at once.
	Wait(ctx context.Context, job int64) error
	// Progress is the live job's snapshot; false when it is not live.
	Progress(job int64) (JobProgress, bool)
	// Cancel cancels one job: grace, then force. False for an unknown or
	// finished job (idempotent).
	Cancel(ctx context.Context, job int64) (bool, error)
	// CancelDir cancels every live job of a checkout; the count cancelled.
	CancelDir(ctx context.Context, dir string) (int, error)
	// Live is every live and queued job.
	Live() []JobRow
}

// PublishSpec is what the publish tool asks of a publish job.
type PublishSpec struct {
	Upload bool `json:"upload,omitempty"`
}

// Publishes is a Jobs backend that runs publish jobs (from the publish tool, never build's kind).
type Publishes interface {
	Publishes() bool
}

// --- journal ---

// Run is one journal record's head.
type Run struct {
	Workspace     string      `json:"workspace"`
	BuildNumber   int64       `json:"buildNumber"`
	Job           int64       `json:"jid,omitempty"`
	Kind          string      `json:"kind"`
	Dir           string      `json:"dir,omitempty"`
	Status        string      `json:"status"` // succeeded, failed, cancelled, running, incomplete
	ExitCode      int         `json:"exitCode"`
	DurationMs    int64       `json:"millis"`
	BegunAt       int64       `json:"begunAt,omitempty"`
	Errors        int         `json:"diagnosticCount"`
	FailedMembers []string    `json:"failedMembers"`
	Tests         *TestTotals `json:"counts"`
	Session       string      `json:"session,omitempty"`
	Noop          string      `json:"noop,omitempty"`
	// Ran is the kinds of the steps that ran (passed or failed) or were satisfied from the cache,
	// once each, in the record's order: set by Journal.FindJob only (a refactoring's proof says
	// what it ran).
	Ran []string `json:"ran,omitempty"`
	// Findings are the run's errors, and its warnings that name a file, once each: set by
	// Journal.FindJob only (a refactoring's proof says which are in the files it edited, and which
	// it added).
	Findings []Finding `json:"findings,omitempty"`
}

// A Finding is one problem of a run: its file (absolute; "": an error that names none), line, 1-based byte column (0: not
// said) and message's first line, and whether it is an error.
type Finding struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Col     int    `json:"col,omitempty"`
	Error   bool   `json:"error,omitempty"`
	Message string `json:"message"`
}

// ID is the run's history id: its build number.
func (r Run) ID() string { return strconv.FormatInt(r.BuildNumber, 10) }

// Success reports whether the run succeeded.
func (r Run) Success() bool { return r.Status == "succeeded" }

// Cancelled reports whether the run was cancelled before it finished: it says nothing about the
// code it built.
func (r Run) Cancelled() bool { return r.Status == "cancelled" }

// TestTotals are a run's test counts.
type TestTotals struct {
	Total   int `json:"total"`
	Passed  int `json:"passed"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
	// FailedContainers failed before any test of theirs ran (a package that does not compile):
	// in none of the other counts.
	FailedContainers int `json:"failed_containers,omitempty"`
}

// Run ids a tool passes to [Journal.Find] beside build numbers.
const (
	IDLatest   = "latest"    // the newest run
	IDLastFail = "last-fail" // the newest run that did not succeed
)

// RunQuery selects runs for history, newest first.
type RunQuery struct {
	Dir     string
	Kind    string
	Success *bool
	Skip    int
	Limit   int
}

// DetailsQuery pages a run's transcript from its newest end.
type DetailsQuery struct {
	Types    []string // event types; empty: the journal's default
	Tail     int      // events wanted
	Next     int      // cursor: matching events already consumed from the newest end
	MaxBytes int      // budget for the events returned; the newest is always returned
}

// DetailsPage is one page of a transcript, oldest first; Next, when
// Truncated, is the cursor for the older events.
type DetailsPage struct {
	Path      string
	Types     []string
	Count     int
	Events    []json.RawMessage
	Truncated bool
	Next      int
}

// FlakyRequest is one flaky call.
type FlakyRequest struct {
	Dir    string
	Action string // list, show, issue, release
	Test   string // the test container, qualified or its short name
	Issue  string
	URL    string
}

// Journal is the daemon's record of runs.
type Journal interface {
	// FindJob is the finished record of a job; false while it has none.
	FindJob(ctx context.Context, job int64) (Run, bool, error)
	// Find is a run of the checkout dir ("" any) by id: a build number,
	// [IDLatest] or [IDLastFail].
	Find(ctx context.Context, dir, id string) (Run, bool, error)
	// List is a page of runs and whether more match.
	List(ctx context.Context, q RunQuery) ([]Run, bool, error)
	// Verdict is the run's agent report: "OK …" or "FAIL …" and one line per
	// problem, capped, with the continuation past the cap.
	Verdict(ctx context.Context, r Run) (string, error)
	// Diagnostics is every problem with its source lines ("0 diagnostics\n"
	// for none); with file, that file's, at most limit.
	Diagnostics(ctx context.Context, r Run, file string, limit int) (string, error)
	// Details is a page of the run's transcript, with the project's secrets
	// masked.
	Details(ctx context.Context, r Run, q DetailsQuery) (DetailsPage, error)
	// Flaky lists, shows, tracks under an issue or releases quarantined tests.
	Flaky(ctx context.Context, req FlakyRequest) (map[string]any, error)
	// FlakyActions are the flaky actions Flaky answers: list and show always; issue and
	// release where tests can be quarantined.
	FlakyActions() []string
	// Slowest ranks the checkout's tests (or, with Steps, its build steps) by the median of
	// their recent walls.
	Slowest(ctx context.Context, q SlowestQuery) (map[string]any, error)
}

// SlowestQuery is one slowest call.
type SlowestQuery struct {
	Dir    string
	Steps  bool
	Member string
	// Containers ranks test containers (classes, files) rather than cases.
	Containers bool
	Limit      int
}

// --- daemon, projects, config ---

// Daemon is the daemon's own vitals.
type Daemon interface {
	// Vitals: pid, version, memory, uptime; status adds the jobs and the MCP
	// session counts.
	Vitals(ctx context.Context) (map[string]any, error)
}

// ProjectCard is a project as an agent first needs it: neutral fields plus
// each pack's own section.
type ProjectCard struct {
	Dir         string         `json:"dir"`
	Name        string         `json:"name,omitempty"`
	Version     string         `json:"version,omitempty"`
	Description string         `json:"description,omitempty"`
	ProjectID   string         `json:"projectId,omitempty"`
	Members     []MemberRow    `json:"members,omitempty"`
	Toolchains  []string       `json:"toolchains,omitempty"` // toolchain:<kind>:<identity>
	Packs       map[string]any `json:"packs,omitempty"`
	LockStale   bool           `json:"lockStale"`
}

// MemberRow is one workspace member.
type MemberRow struct {
	Dir   string   `json:"dir"`
	Name  string   `json:"name,omitempty"`
	Packs []string `json:"packs,omitempty"`
}

// MemberEdit adds or removes a workspace member.
type MemberEdit struct {
	Dir    string
	Action string // add_member, remove_member
	Path   string
	Apply  bool
}

// Projects reads projects and edits workspaces.
type Projects interface {
	Card(ctx context.Context, dir string) (ProjectCard, error)
	// EditMembers previews (or applies) a member add or remove; the answer
	// names what changed and whether a relock follows.
	EditMembers(ctx context.Context, e MemberEdit) (map[string]any, error)
}

// Config is the machine configuration.
type Config interface {
	Get(ctx context.Context) (map[string]any, error)
	Set(ctx context.Context, key, value string) (map[string]any, error)
	ApplyPreset(ctx context.Context, name string) (map[string]any, error)
}

// --- dependencies ---

// DepsEdit is a manifest edit. Packages are named as the project's pack spells them (a
// group:artifact, an npm name, with or without the pack's prefix), each with an optional
// @version; the pack reads them.
type DepsEdit struct {
	Dir      string
	Action   string // add, remove, pin
	Packages []string
	Scope    string
	Preview  bool
	Session  string
	Goal     string
}

// DepsResult is what an edit did: what the manifest gained or lost, or the refusal. The relock
// is a lock job the tool starts after it.
type DepsResult struct {
	Notes   []string
	Changed bool
	// Relock is the members the edit reaches (protocol.DepsEditResult.Relock).
	Relock []string
	// Undo names the edit for that lock job (protocol.BuildRequest.Undo).
	Undo []string
	// Error is a refusal (a package the repositories do not serve, an edit the pack cannot
	// make); nothing was written.
	Error string
}

// DepsUpdate asks to move pinned dependencies to their newest version: on their major, or past
// it with Major; every one, or the Packages named.
type DepsUpdate struct {
	Dir      string
	Packages []string
	Major    bool
	Preview  bool
}

// DepsUpdatePlan is what an update rewrote (or, previewed, would): one line per pin moved, and
// the packages the relock that follows must move.
type DepsUpdatePlan struct {
	Notes  []string
	Moved  []string
	Relock []string // as DepsResult's
	Undo   []string // as DepsResult's
	Error  string
}

// Deps is dependency management, answered by each member's pack.
type Deps interface {
	Edit(ctx context.Context, e DepsEdit) (DepsResult, error)
	// Why is every path to the package and the rule that picked its version, at most
	// [whyLines] lines.
	Why(ctx context.Context, dir, pkg string) (string, error)
	// Outdated is the dependencies a newer version exists for: rows (member, package,
	// current, compatible, latest, direct) and checked.
	Outdated(ctx context.Context, dir string, all bool) (map[string]any, error)
	// Update rewrites the pins an update moves (none, previewed).
	Update(ctx context.Context, u DepsUpdate) (DepsUpdatePlan, error)
	// Tree is each member's resolved dependencies as indented lines: direct ones only, or
	// everything they bring with transitive.
	Tree(ctx context.Context, dir string, members []string, transitive bool) ([]string, error)
}

// --- toolchains ---

// ToolchainRequest is one toolchain call.
type ToolchainRequest struct {
	Action  string // list, install, uninstall, which, pin
	Kind    string // a toolchain kind the packs declare: "go", "node", …
	Spec    string
	Dir     string
	Confirm bool
}

// Toolchains is the daemon's toolchain store.
type Toolchains interface {
	// Kinds is every toolchain kind the packs declare.
	Kinds() []string
	Do(ctx context.Context, r ToolchainRequest) (map[string]any, error)
}

// --- graph and refactoring ---

// GraphView is a checkout's code graph.
type GraphView struct {
	Graph *graph.Graph
	// Root is the workspace root the graph's paths are relative to.
	Root string
	// Note is said after the answer, one line first: which tier answered and, while an exact
	// pass runs, when asking again gives the type-checked answer; then failed passes.
	Note string
	// Lead is said before the answer, where its completeness line is: a compile running for its
	// changed files, whose rows match by name until it lands ("" for none).
	Lead string
	// Tier is exact, mixed or syntactic ("" when the backend does not say).
	Tier string
	// For, when set, is the note as one answer says it: its tier from the coverage of the files
	// it rests on.
	For func(c graph.Coverage) string
	// Stale, when set, is what a file's usages lead with: the places the last edit of the file
	// (a path relative to Root) left under an old name, as a passing verdict's lines; "" for none.
	Stale func(file string) string
	// MovesFile, when set, reports whether a rename of the file at a path relative to Root moves
	// it and rewrites its importers (a pack says what moving it edits).
	MovesFile func(file string) bool
	// Aliases are the workspace's [graph.aliases]: a term (a name in the code) and the outside
	// words that mean it; a question that says one also asks about the term.
	Aliases map[string][]string
	// Search, when set, is the word search over Graph as the store keeps it (its index read
	// from beside the graph's snapshot); else query.SearchOf(Graph).
	Search func() *query.Search
}

// Graphs is the daemon's graph store.
type Graphs interface {
	Graph(ctx context.Context, dir string) (GraphView, error)
}

// RefactorRequest is one refactoring call.
type RefactorRequest struct {
	Op      string // rename, delete, move, pull-up, extract-interface, signature
	Dir     string
	Address string
	To      string
	Also    string
	Kind    string
	Methods string
	Switch  bool
	Check   bool
	// Params is a signature change's new parameters, in order; Propagate gives a new one to the
	// functions around the calls that had none to pass, so many levels of callers up (0: none);
	// those nothing in the workspace calls take it too, unless KeepUncalled (uncalled=false).
	Params       []string
	Propagate    int
	KeepUncalled bool
	Session      string
	Goal         string
	// Env is the calling client's environment (mcp.Call.Env), nil for none: the refactoring's
	// check build, its test run and the graph passes it waits for run in it.
	Env map[string]string
}

// RefactorResult is the refactoring's answer, already worded for the agent:
// what it edited, what it proved, and the uses it listed but did not apply.
type RefactorResult struct {
	Text    string
	IsError bool
	// Root and Files are the files the refactoring left edited, relative to Root (the graph's
	// root), for the new_sha its answer ends with; none when it wrote nothing or undid it.
	Root  string
	Files []string
	// Listed is every use the refactoring found and left unedited (c1, …), what an also applies,
	// the mentions in prose included, which the text gives in one line: the command line's -O jsonl
	// record carries them whole.
	Listed []RefactorListed
}

// RefactorListed is one use a refactoring left unedited, as its answer numbers it.
type RefactorListed struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	Line int    `json:"line"`
	Col  int    `json:"col"`
	// Where is "code", "template", "string" or "comment" (a comment or a document).
	Where string `json:"where"`
	Grade string `json:"grade"`
	// Text is the line as it read.
	Text string `json:"text"`
}

// ErrRefactorUnavailable is a refactoring this daemon cannot make yet.
var ErrRefactorUnavailable = errors.New("refactoring is not available yet")

// Refactor computes edits, applies them, asks the pack to verify, and undoes
// them when it cannot.
type Refactor interface {
	Available(op string) bool
	Refactor(ctx context.Context, r RefactorRequest) (RefactorResult, error)
}

// NoRefactor is the Refactor of a daemon with no refactoring engine yet.
type NoRefactor struct{}

// Available is false for every op.
func (NoRefactor) Available(string) bool { return false }

// Refactor answers [ErrRefactorUnavailable].
func (NoRefactor) Refactor(context.Context, RefactorRequest) (RefactorResult, error) {
	return RefactorResult{}, ErrRefactorUnavailable
}

// --- apps ---

// AppRequest is one run call.
type AppRequest struct {
	Action   string // start, logs, stop
	Dir      string
	Port     int
	Args     []string
	Request  string // logs: only this request's lines (text or /regex/)
	Lines    int
	Log      string // logs: a file the app writes
	TimeoutS int
	Session  string
}

// Apps runs the application under development.
type Apps interface {
	// Run starts (build, start, wait until its port answers: READY or FAIL),
	// tails or stops the app; the text is the answer.
	Run(ctx context.Context, r AppRequest) (text string, isError bool, err error)
}

// --- skills ---

// Skills is the skill: one core page and one page per topic. Packs supply
// their own topics.
type Skills interface {
	Core() string
	Topic(name string) (string, bool)
	Topics() []string
}

// --- timing ---

// Timing is the clock of a waiting call.
type Timing struct {
	// Second is one second of timeout_s (tests shrink it). Default 1s.
	Second time.Duration
	// Tick is how often a wait polls its job. Default 100ms.
	Tick time.Duration
	// ChangeGap is the shortest gap between two progress notes, and the delay
	// before the first. Default 1s.
	ChangeGap time.Duration
	// Heartbeat is the longest a running job goes without a note. Default 5s.
	Heartbeat time.Duration
	// HeldEvery is how often a held job is reported. Default 5s.
	HeldEvery time.Duration
	// JournalSettle is how long a settled job's record may take to appear.
	// Default 2s.
	JournalSettle time.Duration
}

func (t Timing) withDefaults() Timing {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&t.Second, time.Second)
	def(&t.Tick, 100*time.Millisecond)
	def(&t.ChangeGap, time.Second)
	def(&t.Heartbeat, 5*time.Second)
	def(&t.HeldEvery, 5*time.Second)
	def(&t.JournalSettle, 2*time.Second)
	return t
}
