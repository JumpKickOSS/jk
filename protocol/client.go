package protocol

import (
	"encoding/json"
	"slices"
)

// ErrorObject is a JSON-RPC error object carried inside a message (internal/rpc.Error is the
// runtime's own).
type ErrorObject struct {
	Code    int64           `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// ---- session ----

// HelloParams: hello (client → jkd), first on every connection.
type HelloParams struct {
	Version      string              `json:"version"`
	Purpose      string              `json:"purpose"` // "connect" or "probe"
	Client       *ClientInfo         `json:"client,omitempty"`
	Capabilities *ClientCapabilities `json:"capabilities,omitempty"`
	// UpdatesOff is the setting of the client's environment that turns the background update off
	// ("JK_AUTO_UPDATE=0", "CI=true"); "" when none does. While a client that set it is connected,
	// the daemon fetches, stages and swaps nothing.
	UpdatesOff string `json:"updatesOff,omitempty"`
}

// Hello purposes.
const (
	PurposeConnect = "connect"
	PurposeProbe   = "probe"
)

// ClientInfo says who is connecting.
type ClientInfo struct {
	Name          string `json:"name"`
	PID           int    `json:"pid,omitempty"`
	Session       string `json:"session,omitempty"`
	SessionLeader string `json:"sessionLeader,omitempty"`
}

// ClientCapabilities is what the client can do for the daemon.
type ClientCapabilities struct {
	EnvAsk     bool     `json:"envAsk,omitempty"`
	EventTypes []string `json:"eventTypes,omitempty"`
}

// HelloResult answers hello.
type HelloResult struct {
	Version   string   `json:"version"`
	PID       int      `json:"pid"`
	StartedAt int64    `json:"startedAt"`
	Draining  bool     `json:"draining"`
	BuildID   string   `json:"buildId,omitempty"`
	Packs     []string `json:"packs,omitempty"`
}

// PingParams: ping (either direction).
type PingParams struct{}

// PingResult answers ping.
type PingResult struct{}

// MethodProgress is the notification jkd sends while it serves a request that is not a job (jk
// new, jk toolchain install, a dependency question) and fetches something on the request's behalf:
// a pack's files on their first use, a runtime for a pack's host, a toolchain. One task's
// notifications share an ID, from its first download step to done or failed. A job carries the
// same as its Downloads rows and notes instead.
const MethodProgress = "daemon/progress"

// The phases of a ProgressParams.
const (
	PhaseDownload = "download"
	PhaseVerify   = "verify"
	PhaseUnpack   = "unpack"
	PhaseDone     = "done"
	PhaseFailed   = "failed"
)

// ProgressParams: daemon/progress.
type ProgressParams struct {
	// ID names one task across its notifications.
	ID string `json:"id"`
	// Title is what is fetched, as a person names it ("java pack 0.71.1", "JDK temurin-25.0.1").
	Title string `json:"title"`
	// Phase is download, verify, unpack, done or failed.
	Phase string `json:"phase"`
	// Done and Total are the bytes downloaded so far and in all (0: unknown).
	Done  int64 `json:"done,omitempty"`
	Total int64 `json:"total,omitempty"`
	// Detail is, on the first download step, where it comes from (a URL); on done, where it was
	// installed; on failed, why.
	Detail string `json:"detail,omitempty"`
}

// StatusParams: daemon/status.
type StatusParams struct{}

// StatusResult answers daemon/status.
type StatusResult struct {
	// Updates is the background update as the daemon holds it: "on", or "off (why)" (its own
	// setting, its starter's, or a client's that is connected or whose job runs).
	Updates        string          `json:"updates,omitempty"`
	Version        string          `json:"version"`
	PID            int             `json:"pid"`
	StartedAt      int64           `json:"startedAt"`
	BuildID        string          `json:"buildId,omitempty"`
	Identity       DaemonIdentity  `json:"identity"`
	Draining       bool            `json:"draining"`
	DrainDeadline  int64           `json:"drainDeadline,omitempty"`
	ActiveRequests int             `json:"activeRequests"`
	Jobs           []JobSummary    `json:"jobs,omitempty"`
	Memory         DaemonMemory    `json:"memory"`
	Host           HostVitals      `json:"host"`
	Log            *LogState       `json:"log,omitempty"`
	HTTP           *Endpoint       `json:"http,omitempty"`
	MCP            *Endpoint       `json:"mcp,omitempty"`
	Packs          []PackHostState `json:"packs,omitempty"`
	Workers        *WorkerCounts   `json:"workers,omitempty"`
	// Network is what jkd has asked each registry host since it started, and any cooldown in force.
	Network []HostTraffic `json:"network,omitempty"`
	// Background is work jkd runs or has queued that no job holds: the code graph's exact passes
	// (after a passing build, the refresh the anchors and the first question read).
	Background []BackgroundWork `json:"background,omitempty"`
	// Graphs is the code graphs' memory: their budget and settings, and what each loaded
	// workspace's graph holds.
	Graphs *GraphsMemory `json:"graphs,omitempty"`
}

// GraphsMemory is daemon/status's figures of the code graphs held in memory.
type GraphsMemory struct {
	// BudgetBytes is what the loaded graphs may hold together (0: no budget); HeldBytes what they
	// hold now.
	BudgetBytes int64 `json:"budgetBytes"`
	HeldBytes   int64 `json:"heldBytes"`
	// MaxLoaded caps how many are loaded at once: absent for no cap, -1 for none kept loaded
	// between requests.
	MaxLoaded int `json:"maxLoaded,omitempty"`
	// TTLMs is how long an unused graph stays loaded; absent: forever.
	TTLMs int64 `json:"ttlMs,omitempty"`
	// Loaded are the loaded workspaces' graphs, the most recently used first.
	Loaded []GraphMemory `json:"loaded,omitempty"`
}

// GraphMemory is one loaded workspace's graph in memory.
type GraphMemory struct {
	Dir string `json:"dir"`
	// HeapBytes is the heap it owns; MappedBytes the resident pages of its mapped files (read on
	// Linux only).
	HeapBytes   int64 `json:"heapBytes"`
	MappedBytes int64 `json:"mappedBytes"`
	// UsedAt is its last use (Unix milliseconds): a question, or a refresh or pass that updated it.
	UsedAt int64 `json:"usedAt,omitempty"`
	// Loads is how many times the daemon loaded it from disk.
	Loads int `json:"loads,omitempty"`
	// Working: an exact pass runs. Waiting: a heavy refresh or pass of it waits for its turn
	// under the budget.
	Working bool `json:"working,omitempty"`
	Waiting bool `json:"waiting,omitempty"`
}

// BackgroundWork is one piece of daemon/status's background work.
type BackgroundWork struct {
	// Kind is "graph-pass" (a member's exact pass) or "graph-refresh" (a workspace's walk and
	// relink, its passes not known at that moment).
	Kind   string `json:"kind"`
	Dir    string `json:"dir"`
	Member string `json:"member,omitempty"`
	// State is "running", "queued" (waiting for the workspace's jobs to end, or for another
	// member's pass) or "waiting" (for its turn under the graphs' memory budget: another
	// workspace's heavy refresh or pass holds it).
	State string `json:"state"`
	// Since is when it started running (Unix milliseconds; 0 when queued).
	Since int64 `json:"since,omitempty"`
	// Unasked: no question asked for it; it yields to the workspace's builds and reads only what
	// they compiled.
	Unasked bool `json:"unasked,omitempty"`
}

// DaemonIdentity names one daemon among several on a machine.
type DaemonIdentity struct {
	ID     string `json:"id"`
	Label  string `json:"label,omitempty"`
	Commit string `json:"commit,omitempty"`
}

// JobState of a job in a status listing.
type JobState string

// Job states.
const (
	JobQueuedState    JobState = "queued"
	JobLive           JobState = "live"
	JobSuspendedState JobState = "suspended"
	JobFinishing      JobState = "finishing"
	JobFinishedState  JobState = "finished" // settled; never in daemon/status, which lists live jobs
)

// JobSummary is one job in daemon/status.
type JobSummary struct {
	Job         int64    `json:"job"`
	Verb        string   `json:"verb"`
	Dir         string   `json:"dir"`
	State       JobState `json:"state"`
	Since       int64    `json:"since"`
	Workers     int      `json:"workers,omitempty"`
	LastEventAt int64    `json:"lastEventAt,omitempty"`
	Ahead       int      `json:"ahead,omitempty"`
}

// DaemonMemory is jkd's memory and its admission budget.
type DaemonMemory struct {
	RSSBytes    int64 `json:"rssBytes"`
	HeapBytes   int64 `json:"heapBytes,omitempty"`
	BudgetBytes int64 `json:"budgetBytes"`
	LeasedBytes int64 `json:"leasedBytes"`
	// Containment is how hosts, workers and processes are held to the budget on this host:
	// "cgroup (max 26 GiB, per-worker caps)", "score-only (why)" or "none".
	Containment string `json:"containment,omitempty"`
	// QueuedJobs is how many jobs wait for the daemon's own memory (heap admission).
	QueuedJobs int `json:"queuedJobs,omitempty"`
	// OverBudget, when LeasedBytes is above BudgetBytes, says what holds the part past it: leases
	// granted on the machine's free memory (overbooking), resident sets above their leases, other
	// daemons' leases.
	OverBudget string `json:"overBudget,omitempty"`
}

// HostVitals describe the machine.
type HostVitals struct {
	Cores                int     `json:"cores"`
	TotalMemoryBytes     int64   `json:"totalMemoryBytes"`
	AvailableMemoryBytes int64   `json:"availableMemoryBytes"`
	CPULoad              float64 `json:"cpuLoad,omitempty"`
	LoadAverage          float64 `json:"loadAverage,omitempty"`
}

// LogState describes the daemon's log file.
type LogState struct {
	Path     string `json:"path,omitempty"`
	Bytes    int64  `json:"bytes"`
	RolledAt int64  `json:"rolledAt,omitempty"`
}

// Endpoint is a served URL, or why it is not served.
type Endpoint struct {
	URL       string `json:"url,omitempty"`
	TokenPath string `json:"tokenPath,omitempty"` // the owner-only file holding its bearer token
	Error     string `json:"error,omitempty"`
}

// PackHostState is one running pack host.
type PackHostState struct {
	Pack      string `json:"pack"`
	Process   string `json:"process,omitempty"` // what the pack calls its host process (pack.json host.name)
	State     string `json:"state"`             // starting, ready, busy, stopping
	PID       int    `json:"pid,omitempty"`
	StartedAt int64  `json:"startedAt,omitempty"`
	RSSBytes  int64  `json:"rssBytes,omitempty"`
	// Workspace is the root of the workspace the host serves: an out-of-process host serves one
	// workspace, so a pack may have one running per workspace.
	Workspace string `json:"workspace,omitempty"`
}

// WorkerCounts summarise the worker pools.
type WorkerCounts struct {
	Busy     int   `json:"busy"`
	Idle     int   `json:"idle"`
	RSSBytes int64 `json:"rssBytes,omitempty"`
}

// HostTraffic is what jkd asked one registry host for packs (a pack's fetch/get, the package
// files a plan names): over one job in its outcome, since jkd started in daemon/status. A host
// that answered HTTP 429 cools down: jkd sends it nothing until CoolingUntil, and a run that
// waited on it says how long, so a measurement can tell product time from waiting.
type HostTraffic struct {
	Host     string `json:"host"`
	Requests int64  `json:"requests"`
	// RateLimited counts its HTTP 429 answers; Refused the requests not sent while it cooled down.
	RateLimited int64 `json:"rateLimited,omitempty"`
	Refused     int64 `json:"refused,omitempty"`
	// WaitedMs is time spent waiting on it: a short Retry-After waited out, a free slot.
	WaitedMs int64 `json:"waitedMs,omitempty"`
	// CoolingUntil is when jkd asks it again (epoch ms), while a cooldown is in force.
	CoolingUntil int64 `json:"coolingUntil,omitempty"`
}

// ShutdownParams: daemon/shutdown.
type ShutdownParams struct {
	Mode       string `json:"mode"` // "drain" or "now"
	DeadlineMs int64  `json:"deadlineMs,omitempty"`
	Wait       bool   `json:"wait,omitempty"`
	// Restart has the daemon end as one that failed does, which a service manager answers with a
	// start: the jk it finds then is another version's. The last request's word holds.
	Restart bool `json:"restart,omitempty"`
}

// ShutdownResult answers daemon/shutdown.
type ShutdownResult struct {
	Draining bool `json:"draining"`
	Jobs     int  `json:"jobs"`
}

// UpdateParams: daemon/update, a client's ask that the daemon update jk now for a project of a
// form newer than its own (docs/design/project-form.md, "The older jk"). The client asks again
// until the answer is not "waiting".
type UpdateParams struct {
	// Form is the project's form: a release that writes it or a newer one is taken.
	Form int `json:"form"`
}

// UpdateResult answers daemon/update.
type UpdateResult struct {
	// State is "swapped" (Version is current now: run it), "waiting" (Version is staged, and Jobs
	// jobs run: it is swapped in when none does), "none" (no release writes the form: At is the
	// last check, Why its failure), "refused" (Version, the release that would, is refused or set
	// aside on this machine since At, for Why), "off" (this daemon does not update jk: Why) or
	// "failed" (Why).
	State   string `json:"state"`
	Version string `json:"version,omitempty"`
	Jobs    int    `json:"jobs,omitempty"`
	At      int64  `json:"at,omitempty"`
	Why     string `json:"why,omitempty"`
}

// ---- jobs ----

// SubmitParams: job/submit. Unless Detach, the call stays open until the job settles and every
// job/event reaches the caller before the response.
type SubmitParams struct {
	Origin  string            `json:"origin"`
	Verb    string            `json:"verb"`
	Dir     string            `json:"dir"`
	Build   *BuildRequest     `json:"build,omitempty"`
	Args    json.RawMessage   `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Trigger string            `json:"trigger,omitempty"`
	Detach  bool              `json:"detach,omitempty"`
	// FailedCasesOnly streams only the test-case events of failed and aborted cases: a client
	// that shows failures and counts (containers carry them) needs no frame for each passing case
	// of a suite of millions. The job's record and tests.jsonl hold every case.
	FailedCasesOnly bool `json:"failedCasesOnly,omitempty"`
}

// TriggerJkd is the trigger of a job jkd starts by itself (a build a graph question needs): no
// client asked for it, so it does nothing more than it must (it never uploads to a remote cache),
// and it is there for the graph's facts, so a cached compile without them runs again.
const TriggerJkd = "jkd"

// BuildRequest holds the neutral settings of a build-shaped verb; a language's own go in Packs.
type BuildRequest struct {
	Members []string `json:"members,omitempty"`
	Offline bool     `json:"offline,omitempty"`
	Force   bool     `json:"force,omitempty"`
	// FailFast stops the job at the first failure. Without it, everything that does not depend on
	// a failed step runs, so one build reports every independent failure.
	FailFast             bool `json:"failFast,omitempty"`
	Verbose              bool `json:"verbose,omitempty"`
	Workers              int  `json:"workers,omitempty"`
	MaxMemberConcurrency int  `json:"maxMemberConcurrency,omitempty"`
	SkipTests            bool `json:"skipTests,omitempty"`
	// Check asks a verb that would rewrite sources (format) to verify instead: it reports what it
	// would change and fails.
	Check    bool `json:"check,omitempty"`
	TestOnly bool `json:"testOnly,omitempty"`
	// RerunTests runs every test action again, as Force does, while every other action keeps
	// its cache (jk test --rerun).
	RerunTests bool           `json:"rerunTests,omitempty"`
	Tests      *TestSelection `json:"tests,omitempty"`
	SkipKinds  []string       `json:"skipKinds,omitempty"`
	// MembersOnly builds the named members' actions and, of their dependencies', only those they
	// consume: a dependency's tests are not compiled (a refactoring's build of the members whose
	// tests it must read).
	MembersOnly bool     `json:"membersOnly,omitempty"`
	DirtyHint   []string `json:"dirtyHint,omitempty"`
	FreshenLock bool     `json:"freshenLock,omitempty"`
	// Update names the packages a freshened lock moves (each pack's spelling, or a name it
	// matches); empty moves every package. It implies FreshenLock.
	Update []string `json:"update,omitempty"`
	// LockMembers are members a lock job resolves beside those Members or its directory select, by
	// id: the ones an edit reaches (DepsEditResult.Relock). They keep the versions the lock holds
	// where those still fit, also where FreshenLock or Update moves the selected ones.
	LockMembers []string `json:"lockMembers,omitempty"`
	// Undo are the edits a lock job follows (DepsEditResult.Undo): unless it succeeds, each file one
	// wrote and nothing has changed since holds again what it held before, byte for byte.
	Undo []string `json:"undo,omitempty"`
	// Relock is that the lock job is jk lock itself, asked for by a person or an agent, and not the
	// relock after an edit or a release: with no Members it resolves every member of the workspace,
	// wherever it runs, and it alone writes over a lock that cannot be used.
	Relock           bool   `json:"relock,omitempty"`
	EphemeralActions bool   `json:"ephemeralActions,omitempty"`
	Profile          string `json:"profile,omitempty"`
	// Variants selects the members' build variants: each "<dimension>=<value>", or a bare value
	// where a member has one dimension, in the pack's spelling; empty builds each dimension's
	// default.
	Variants []string `json:"variants,omitempty"`
	// StartupCache asks the build to also train each program's startup cache (the harness's
	// form: an ahead-of-time cache recorded from a run of the program), beside its package.
	StartupCache bool `json:"startupCache,omitempty"`
	// Cut marks a request of jk release's own (its install, the publish it checks, the uninstall
	// of --undo): it builds the release being cut, whatever the tree.
	Cut bool `json:"cut,omitempty"`
	// Release is jkd's verdict on the request it hands the packs, and a client's value is
	// replaced: the build ships the version the manifest declares (a clean checkout of its
	// release tag, jk release's own jobs, jk publish outside git), not a snapshot of the next
	// release. What a snapshot means for an artifact's name is the pack's.
	Release   bool         `json:"release,omitempty"`
	TargetDir string       `json:"targetDir,omitempty"`
	CacheDir  string       `json:"cacheDir,omitempty"`
	Progress  string       `json:"progress,omitempty"`
	Packs     PackSections `json:"packs,omitempty"`
	// Publish is where and how the publish verb sends the members' artifacts.
	Publish *PublishRequest `json:"publish,omitempty"`
	// Audit is how the audit verb judges the locked packages' advisories.
	Audit *AuditRequest `json:"audit,omitempty"`
	// Guard is what the guard verb does beyond running the rules: explain one, or accept its sites.
	Guard *GuardRequest `json:"guard,omitempty"`
	// Format overrides the manifest's [format] style for the format verb.
	Format *FormatRequest `json:"format,omitempty"`
	// Assemble is the assemble verb's one-off bundle over the manifest's: "fat" (every runtime
	// dependency in one archive) or "minified" (shrunk, beside the fat one); empty keeps the
	// manifest's.
	Assemble *AssembleRequest `json:"assemble,omitempty"`
	// Image is where the image verb puts the members' container images.
	Image *ImageRequest `json:"image,omitempty"`
}

// AssembleRequest is jk assemble's one-off bundle mode: fat or minified.
type AssembleRequest struct {
	Mode string `json:"mode,omitempty"`
}

// ImageRequest is jk image's overrides of the manifest's image settings: the entry point, the
// registry and tag pushed to, or a local archive written instead of a push (Archive: at Tarball,
// absolute, else where the pack puts the member's outputs). Neither Registry nor Archive loads the image into the local container engine (Engine, or the
// pack's default). Sign asks for a signed push.
type ImageRequest struct {
	Main     string `json:"main,omitempty"`
	Registry string `json:"registry,omitempty"`
	Tag      string `json:"tag,omitempty"`
	Archive  bool   `json:"archive,omitempty"`
	Tarball  string `json:"tarball,omitempty"`
	Engine   string `json:"engine,omitempty"`
	Sign     bool   `json:"sign,omitempty"`
}

// FormatRequest is jk format's choice of style: a preset every pack knows (standard), or a style a
// pack names for its languages; empty keeps the manifest's.
type FormatRequest struct {
	Style string `json:"style,omitempty"`
}

// AuditRequest is jk audit's threshold and outputs. Severity is the lowest advisory severity that
// fails the job (critical, high, medium, low; default low; an advisory of unknown severity always
// fails); Vex, when set, is a file the pack writes an OpenVEX document to; Source is the advisory
// database's base URL (the pack's default when empty: tests point it at a local fake); Today is
// the date ignore entries are judged on (default the daemon's today).
type AuditRequest struct {
	Severity string `json:"severity,omitempty"`
	Vex      string `json:"vex,omitempty"`
	Source   string `json:"source,omitempty"`
	Today    string `json:"today,omitempty"`
}

// GuardRequest is jk guard's subcommand. Empty runs every rule. Explain prints a rule's card (or
// the catalogue when Rule is empty), Schema a rule kind's keys; Freeze accepts Rule's current
// violations into the baseline with Reason, Retire drops a removed rule's entries, AcceptScope
// accepts a rule whose population shrank.
type GuardRequest struct {
	Explain     bool   `json:"explain,omitempty"`
	Schema      string `json:"schema,omitempty"`
	Freeze      bool   `json:"freeze,omitempty"`
	Rule        string `json:"rule,omitempty"`
	Reason      string `json:"reason,omitempty"`
	Retire      bool   `json:"retire,omitempty"`
	AcceptScope bool   `json:"acceptScope,omitempty"`
}

// PublishRequest is jk publish's choice of repository, and whether it may send a snapshot or only
// say what it would send.
type PublishRequest struct {
	Repository    string `json:"repository,omitempty"`
	AllowSnapshot bool   `json:"allowSnapshot,omitempty"`
	DryRun        bool   `json:"dryRun,omitempty"`
}

// TestSelection chooses which tests run and how.
type TestSelection struct {
	Suites      []string `json:"suites,omitempty"`
	AllSuites   bool     `json:"allSuites,omitempty"`
	IncludeTags []string `json:"includeTags,omitempty"`
	ExcludeTags []string `json:"excludeTags,omitempty"`
	Containers  []string `json:"containers,omitempty"`
	Cases       []string `json:"cases,omitempty"`
	OnlyMembers []string `json:"onlyMembers,omitempty"`
	Parallel    *bool    `json:"parallel,omitempty"`
	Failures    string   `json:"failures,omitempty"`
	Coverage    bool     `json:"coverage,omitempty"`
	Guard       bool     `json:"guard,omitempty"`
	Debug       string   `json:"debug,omitempty"`
	Quarantined bool     `json:"quarantined,omitempty"`
}

// JobStatus is how a job settled.
type JobStatus string

// Job statuses.
const (
	JobSucceeded JobStatus = "succeeded"
	JobFailed    JobStatus = "failed"
	JobCancelled JobStatus = "cancelled"
	JobDetached  JobStatus = "detached"
)

// JobOutcome answers job/submit and job/attach, and is the job-finished event's payload.
type JobOutcome struct {
	Job    int64     `json:"job"`
	Status JobStatus `json:"status"`
	// ExitCode is the status the client exits with; the daemon decides it (see the Exit* codes).
	ExitCode    int    `json:"exitCode"`
	BuildNumber int64  `json:"buildNumber,omitempty"`
	DurationMs  int64  `json:"durationMs,omitempty"`
	Errors      int    `json:"errors,omitempty"`
	Noop        string `json:"noop,omitempty"`
	Warning     string `json:"warning,omitempty"`
	DetailsPath string `json:"detailsPath,omitempty"`
	ResultsPath string `json:"resultsPath,omitempty"`
	// Error is why the job failed without a step to blame, or, on a cancelled job, who cancelled
	// it (code -32800: job/cancel, its client going away, the daemon's forced stop).
	Error *ErrorObject `json:"error,omitempty"`
	// Run is the program a succeeded run job built (verb run): the client starts it in its own
	// working directory with the terminal attached and the user's arguments appended, and exits
	// with its status.
	Run *RunCommand `json:"run,omitempty"`
	// Network is the registry traffic jkd sent for the job, by host (HostTraffic).
	Network []HostTraffic `json:"network,omitempty"`
	// Rerun is what a failed job says to run next (Rerun); nil on a job that did not fail, or
	// failed with no member or test to blame.
	Rerun *Rerun `json:"rerun,omitempty"`
	// Checks are the checks the job ran, run or replayed from the cache: the labels its packs
	// declare for the step kinds of stage "check" ("type-check", "vet"), once each, sorted. A
	// passing test run that names one need not be followed by a check run.
	Checks []string `json:"checks,omitempty"`
	// SuitesLeft are the test suites a run that chose none left out although they hold tests of the
	// members it ran, sorted by name (SuiteLeft). Empty when the caller chose the suites.
	SuitesLeft []SuiteLeft `json:"suitesLeft,omitempty"`
	// Wrote is the project's own files the job wrote by itself (the lock, the agent wiring), in the
	// order it did, whether or not it succeeded.
	Wrote []FileWrite `json:"wrote,omitempty"`
}

// SuiteLeft is a test suite a run left out: its name, and what the run knows it holds. A pack that
// leaves a suite out of a run that named none says so for each member in a diagnostic of code
// CodeSuiteLeft among the action's results, its Data one SuiteLeft; the job's outcome holds their
// sum.
type SuiteLeft struct {
	Suite string `json:"suite"`
	// Tests is how many tests it holds, one that runs several cases counted once; Containers how
	// many test containers more, whose tests were not counted. Both zero: not known.
	Tests      int `json:"tests,omitempty"`
	Containers int `json:"containers,omitempty"`
	// Members are the members that hold them (the outcome's; a pack leaves it empty).
	Members []string `json:"members,omitempty"`
}

// CodeSuiteLeft is the code of the diagnostic that carries a SuiteLeft.
const CodeSuiteLeft = "core:suite-left"

// NoTestRanSuffix ends the code of a pack's warning that a test container the tool passed ran no test
// (go:no-test-ran): what sums the run up does not count the container as passed.
const NoTestRanSuffix = ":no-test-ran"

// FileWrite is one project file a job changed: its absolute path, and the SHA-256 (hex) of its
// bytes right before the write and of those written, absent for no file. A caller that has to take
// the job's writes back (jk release) knows by them what is the job's and what a person's.
type FileWrite struct {
	Path   string `json:"path"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// Rerun is a failed job's next step: how many of its members passed, which failed, and the call
// that runs only its failed tests. A member that passed is not run again by a later job either:
// its steps replay from the cache, so the same job run again after the fix costs only what
// failed and what the fix touched (a job naming the failed members alone costs the same).
type Rerun struct {
	// Members is how many members the job ran; Passed how many of them passed.
	Members int `json:"members"`
	Passed  int `json:"passed"`
	// Failed are the members that failed, by path, as jk's -m and the build tool's members take
	// them.
	Failed []string `json:"failed"`
	// Tests are the failed tests as jk test's -S and the build tool's tests take them
	// (<container>#<case>, or a container), beside the suites the job chose. Empty when a failure
	// is not a test's.
	Tests []string `json:"tests,omitempty"`
	// Wider says Tests run more than the failed tests: a selection reaches a container or a
	// template, so the cases of it that passed run again too.
	Wider bool `json:"wider,omitempty"`
	// Command is the call that runs only them on the command line, the job's choice of suites
	// included ("jk test -s integration -S …"); empty with Tests.
	Command string `json:"command,omitempty"`
}

// RunCommand is a built program as the client starts it.
type RunCommand struct {
	Member string `json:"member"`
	// Program is the Program.Name the pack gave it.
	Program string `json:"program"`
	// Argv is absolute: placeholders expanded, the program's path first.
	Argv []string `json:"argv"`
	// Hint is the pack's Program.Hint, for a program that ends with a failure.
	Hint string `json:"hint,omitempty"`
	// CapturedArgs are Program.CapturedArgs.
	CapturedArgs []string `json:"capturedArgs,omitempty"`
}

// Captured is the command for a program whose output is read as UTF-8 text and not handed the
// caller's own streams.
func (r *RunCommand) Captured() []string {
	return slices.Insert(slices.Clone(r.Argv), min(1, len(r.Argv)), r.CapturedArgs...)
}

// Exit codes a JobOutcome carries (sysexits.h where one applies; 130 is the shell's 128+SIGINT).
const (
	ExitOK          = 0   // succeeded, or nothing to do
	ExitFailed      = 1   // the job ran and failed
	ExitConfig      = 2   // bad project or configuration input
	ExitTestsFailed = 4   // the build ran and only tests failed
	ExitResolve     = 6   // dependency resolution failed
	ExitSoftware    = 70  // an internal error
	ExitCancelled   = 130 // cancelled
)

// ExitFor is the exit code of a status when nothing more specific is known.
func ExitFor(s JobStatus) int {
	switch s {
	case JobSucceeded, JobDetached:
		return ExitOK
	case JobCancelled:
		return ExitCancelled
	}
	return ExitFailed
}

// AttachParams: job/attach.
type AttachParams struct {
	Job     int64 `json:"job"`
	FromSeq int64 `json:"fromSeq,omitempty"`
	// FailedCasesOnly is SubmitParams.FailedCasesOnly.
	FailedCasesOnly bool `json:"failedCasesOnly,omitempty"`
}

// CancelParams: job/cancel, by Job or by Dir.
type CancelParams struct {
	Job int64  `json:"job,omitempty"`
	Dir string `json:"dir,omitempty"`
}

// CancelResult answers job/cancel; an unknown job is Cancelled false with a note.
type CancelResult struct {
	Jobs      []int64 `json:"jobs,omitempty"`
	Cancelled bool    `json:"cancelled"`
	Note      string  `json:"note,omitempty"`
}

// ControlParams: job/suspend and job/resume.
type ControlParams struct {
	Job int64 `json:"job"`
}

// ControlResult answers job/suspend and job/resume.
type ControlResult struct {
	Job     int64  `json:"job"`
	Applied bool   `json:"applied"`
	Note    string `json:"note,omitempty"`
}

// ---- project ----

// ProjectInfoParams: project/info.
type ProjectInfoParams struct {
	Dir    string `json:"dir"`
	Member string `json:"member,omitempty"`
}

// ProjectInfo answers project/info: neutral fields plus one section per pack.
type ProjectInfo struct {
	Dir           string            `json:"dir"`
	WorkspaceRoot string            `json:"workspaceRoot"`
	Name          string            `json:"name"`
	Version       string            `json:"version,omitempty"`
	Members       []MemberInfo      `json:"members,omitempty"`
	Toolchains    []MemberToolchain `json:"toolchains,omitempty"`
	Outputs       []ProjectOutput   `json:"outputs,omitempty"`
	EnvRefs       []string          `json:"envRefs,omitempty"`
	EnvReads      []string          `json:"envReads,omitempty"`
	Publish       *PublishInfo      `json:"publish,omitempty"`
	Release       *ReleaseInfo      `json:"release,omitempty"`
	Packs         PackSections      `json:"packs,omitempty"`
	// ProjectFiles are the names (or one-segment patterns) of the files that make a directory a
	// project: jk.toml and the loaded packs' own. A watcher tells by them a tool's output
	// directory from a source directory of the same name.
	ProjectFiles []string `json:"projectFiles,omitempty"`
}

// MemberInfo is one workspace member.
type MemberInfo struct {
	Member    string   `json:"member"`
	Name      string   `json:"name"`
	Version   string   `json:"version,omitempty"`
	Packs     []string `json:"packs,omitempty"`
	DependsOn []string `json:"dependsOn,omitempty"`
	PathDeps  []string `json:"pathDeps,omitempty"`
}

// MemberToolchain is the toolchain a member builds with.
type MemberToolchain struct {
	Member    string `json:"member"`
	Toolchain string `json:"toolchain"`
	Level     string `json:"level,omitempty"`
}

// ProjectOutput is one artefact a member produces.
type ProjectOutput struct {
	Member string `json:"member"`
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	Pack   string `json:"pack,omitempty"`
}

// PublishInfo is where and how the project publishes.
type PublishInfo struct {
	Repository    string   `json:"repository,omitempty"`
	SigningKey    string   `json:"signingKey,omitempty"`
	ImageRegistry string   `json:"imageRegistry,omitempty"`
	Skipped       []string `json:"skipped,omitempty"`
}

// ReleaseInfo is the project's release settings.
type ReleaseInfo struct {
	Line    string            `json:"line,omitempty"`
	Tag     string            `json:"tag,omitempty"`
	Publish string            `json:"publish,omitempty"`
	Files   map[string]string `json:"files,omitempty"`
}

// ---- prompt ----

// EnvAskParams: env/ask (jkd → client), by Names or by What ("names" or "all").
type EnvAskParams struct {
	Job   int64    `json:"job"`
	Names []string `json:"names,omitempty"`
	What  string   `json:"what,omitempty"`
}

// EnvAskResult answers env/ask; a name asked for and absent from Vars is unset.
type EnvAskResult struct {
	Vars  map[string]string `json:"vars,omitempty"`
	Names []string          `json:"names,omitempty"`
}
