package protocol

import (
	"encoding/json"
	"fmt"
)

// MemoryBudgetEnv is the environment variable jkd sets on every worker and pack host: its memory
// budget in bytes.
const MemoryBudgetEnv = "JK_MEMORY_BUDGET_BYTES"

// ChannelInEnv and ChannelOutEnv are the environment variables that name a pack host's or a worker
// process's protocol channel: the file it opens to read jkd's messages from, and the one it writes
// its own to. Its standard output and error are its log, whoever prints there (a library, a process
// it started), and its standard input is empty. It hands neither variable to a process it starts.
const (
	ChannelInEnv  = "JK_PROTOCOL_IN"
	ChannelOutEnv = "JK_PROTOCOL_OUT"
)

// WorkerLaunch says how to start a worker of one pool. argv and env values may use ${toolchain},
// ${pack}, ${memoryBytes}, ${memoryMiB}, ${tmp} and the platform's ${exe}, ${os}, ${arch} and
// ${pathListSep}. The worker's environment is jkd's base environment with its toolchain's
// activation applied, then env.
type WorkerLaunch struct {
	Pool      string            `json:"pool"`
	Argv      []string          `json:"argv"`
	Env       map[string]string `json:"env,omitempty"`
	Toolchain string            `json:"toolchain,omitempty"`
	// ToolchainRequest is the level the worker process itself needs of Toolchain's kind (a worker
	// built for a newer runtime than the members it builds target). Set, the worker runs on an
	// install satisfying it, as a pack host does, whatever toolchain the action names; the action's
	// toolchain stays what it is keyed by and what the worker targets. Unset, the worker runs on
	// the action's.
	ToolchainRequest string     `json:"toolchainRequest,omitempty"`
	Memory           MemorySpec `json:"memory"`
	// Concurrency is the most executions one worker may run at once; jkd offers fewer when its
	// run slots, the pool's memory budget or the host's free memory allow fewer. Above 1 the
	// worker is shared, however many slots it was offered: jkd cancels one execution with
	// $/cancel and keeps the worker. A worker of concurrency 1 is stopped when its execution is
	// cancelled.
	Concurrency int    `json:"concurrency"`
	Reuse       string `json:"reuse"` // warm, single
	IdleMs      int64  `json:"idleMs,omitempty"`
	// Process, when set, names a worker process several pools share: jkd runs those pools'
	// executions in the same process, out of its one set of slots (the pack's tools host
	// compiling, packaging, driving tests and formatting in one runtime). The pools must launch it
	// alike (argv, env, toolchain); a pool that launches it otherwise gets a process of its own.
	Process string `json:"process,omitempty"`
	// ServedBy "host": the pack's host process serves the pool itself (worker/hello and
	// worker/execute arrive on its own connection; argv and env are not used), one program with
	// two roles where its runtime is better shared than split. jkd still leases the pool's memory
	// per slot, apart from the host's own.
	ServedBy string `json:"servedBy,omitempty"`
	// Scope "workspace": a worker serves one workspace only. Its processes are keyed by the
	// workspace too, and what jkd learns of their memory (the remembered peak, a ceiling a retry
	// raised) is the workspace's: a runtime whose warm state is a workspace's program and does not
	// share across workspaces, where one process for every workspace would only add eviction and
	// let one workspace's crash cost the others. The workspace has one process of the pool: an
	// execution or a pass that finds its slots taken waits for one rather than start a second
	// process, whose program would be cold. Unset: the daemon's, one process for every workspace
	// whose actions run on the pool (the identity names no workspace).
	Scope string `json:"scope,omitempty"`
}

// ScopeWorkspace is WorkerLaunch.Scope for a worker that serves one workspace.
const ScopeWorkspace = "workspace"

// MemorySpec is a pool's memory needs in bytes. A worker offered n slots (WorkerLaunch.Concurrency)
// is sized at DefaultBytes + (n-1) * PerSlotBytes, held to MaxBytes.
type MemorySpec struct {
	DefaultBytes int64 `json:"defaultBytes"`
	MinBytes     int64 `json:"minBytes,omitempty"`
	MaxBytes     int64 `json:"maxBytes,omitempty"`
	PerSlotBytes int64 `json:"perSlotBytes,omitempty"`
	// OutOfMemory says how a worker of this pool dies of memory. jkd runs the executions such a
	// death cut short again on a worker with a larger budget (a bounded number of times, each a
	// warning on the step), and remembers the larger budget for the next run. Unset, a death is a
	// failure like any other.
	OutOfMemory *OutOfMemory `json:"outOfMemory,omitempty"`
}

// OutOfMemory is how a process of one runtime dies for lack of memory: an exit code it then exits
// with (a JVM's ExitOnOutOfMemoryError exits 3), a signal that ends it ("killed": the kernel's or
// a cgroup's OOM kill; "aborted": Node's heap-limit abort), or a text one of its last lines outside
// the protocol (stderr, and a worker's or host's stdout lines that are not protocol) contains ("java.lang.OutOfMemoryError", "JavaScript heap out of memory"). Any one matches.
// Limits are read first: a death one of them names is not cured by a larger ceiling.
type OutOfMemory struct {
	ExitCodes []int         `json:"exitCodes,omitempty"`
	Signals   []string      `json:"signals,omitempty"`
	Lines     []string      `json:"lines,omitempty"`
	Limits    []MemoryLimit `json:"limits,omitempty"`
}

// MemoryLimit is a limit of a runtime's memory apart from its ceiling, which a larger ceiling does
// not raise: a JVM's Metaspace or direct buffers, the threads the machine allows. A process that
// dies of one is not run again on a larger ceiling; the step's error says what ran out and Remedy.
// When Arg is set and exactly one argument of the process's launch sets the limit (the pack's own:
// none a person added sets it too), jkd runs it again once with that size doubled, and launches
// the process at the doubled size for as long as the daemon runs.
type MemoryLimit struct {
	// Name is what ran out, as the error says it ("Metaspace").
	Name string `json:"name"`
	// Lines are texts one of the process's last lines contains when it died of this limit.
	Lines []string `json:"lines"`
	// Remedy is what a person changes to give the limit more, said after the error.
	Remedy string `json:"remedy,omitempty"`
	// Arg is the start of the launch argument that sets the limit, a size following it: a number
	// of bytes, or of KiB, MiB, GiB or TiB with a suffix k, m, g or t ("-XX:MaxMetaspaceSize=").
	Arg string `json:"arg,omitempty"`
}

// WorkerHelloParams: worker/hello (jkd → worker), first on the pipe.
type WorkerHelloParams struct {
	// Contract is the contract version jkd speaks (ContractVersion).
	Contract          string `json:"contract,omitempty"`
	JkdVersion        string `json:"jkdVersion"`
	Pool              string `json:"pool"`
	MemoryBudgetBytes int64  `json:"memoryBudgetBytes"`
	Concurrency       int    `json:"concurrency"`
	Offline           bool   `json:"offline"`
	// Fetch says jkd answers fetch/get on this connection (as DescribeParams.Fetch).
	Fetch bool `json:"fetch,omitempty"`
}

// WorkerHelloResult answers worker/hello.
type WorkerHelloResult struct {
	// Contract is the contract version the worker speaks (ContractVersion).
	Contract    string `json:"contract"`
	PID         int    `json:"pid"`
	Runtime     string `json:"runtime,omitempty"`
	Concurrency int    `json:"concurrency"`
}

// ExecuteParams: worker/execute (jkd → worker), one action.
type ExecuteParams struct {
	Exec    string           `json:"exec"`
	Action  string           `json:"action"`
	Kind    string           `json:"kind"`
	Member  string           `json:"member"`
	Spec    json.RawMessage  `json:"spec,omitempty"`
	Inputs  []MaterialInput  `json:"inputs,omitempty"`
	Outputs []MaterialOutput `json:"outputs,omitempty"`
	Cwd     string           `json:"cwd,omitempty"`
	// StateDir is the action's persistent directory when it asked for state (Action.state).
	StateDir string `json:"stateDir,omitempty"`
	// Env holds the action's environment inputs that are set, with their keyed values; Unset
	// names those keyed as unset. A worker that starts processes for an execution sets the one and
	// removes the other from what it passes on: its own environment is jkd's minimal one, never a
	// job's.
	Env   map[string]string `json:"env,omitempty"`
	Unset []string          `json:"unset,omitempty"`
	// JobEnv is the job's whole environment, for an action that asked for it (Action.jobEnv): the
	// base of the processes the execution starts, below Env and without Unset.
	JobEnv map[string]string `json:"jobEnv,omitempty"`
	// Activate is what the action's toolchains (Action.toolchain, then Action.tools) contribute to
	// the environment of a process the worker starts for it: PATH entries to put in front, and
	// variables to set or remove. Env and Unset win over it. Absent when they contribute nothing.
	Activate *EnvActivation `json:"activate,omitempty"`
	Offline  bool           `json:"offline"`
	// Settled are the outermost test containers that passed under this action's key in an
	// earlier run that was red: a test action may leave them out, says which in
	// ExecuteResult.leftOut, and jkd replays what they reported then.
	Settled []string `json:"settled,omitempty"`
	// ChildBytes is what jkd leased for the processes this execution starts (the action's
	// cost.childBytes, or more when an earlier run needed more): a worker sizes them to it.
	ChildBytes int64 `json:"childBytes,omitempty"`
	// Scale, when set, is less than the action's cost.scale: the budget leaves the processes it
	// starts less than they were expected to hold, and jkd reserved for this many of the action's
	// units of them (a test action's JVMs). A worker that can start fewer at once does (it runs
	// narrower); the ledger charges what they hold either way.
	Scale int64 `json:"scale,omitempty"`
	// ChildDemandBytes is what one of the processes this execution starts is predicted to need of
	// the memory the worker sizes them by (a test JVM's heap): the most an earlier run of the same
	// action under the same cost.childBasis said one needed (ExecuteResult.childDemandBytes), grown
	// by cost.childSize when this run is larger. 0: nothing remembered, the worker sizes them its
	// first way. The worker adds its own headroom; its own ladder still answers a death of memory.
	ChildDemandBytes int64 `json:"childDemandBytes,omitempty"`
}

// WorkerExtractParams: worker/extract (jkd → worker), a pack's exact pass run by a worker of the
// pool its descriptor names (GraphSupport.Worker). Exec ties the pass's worker/event
// notifications to it, as worker/execute's does; Cwd is the member's directory. The result is
// the pack contract's ExtractResult.
type WorkerExtractParams struct {
	Exec string `json:"exec"`
	ExtractParams
	Cwd string `json:"cwd"`
}

// EnvActivation is an environment change: directories put in front of PATH (absolute, first
// wins), variables set, variables removed.
type EnvActivation struct {
	Path  []string          `json:"path,omitempty"`
	Set   map[string]string `json:"set,omitempty"`
	Unset []string          `json:"unset,omitempty"`
}

// MaterialInput is an input as a path on disk.
type MaterialInput struct {
	Role   string `json:"role"`
	Path   string `json:"path"`
	Digest string `json:"digest,omitempty"`
	Name   string `json:"name,omitempty"`
}

// MaterialOutput is where an output must be written.
type MaterialOutput struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"` // file, dir
}

// ExecuteResult answers worker/execute.
type ExecuteResult struct {
	Exec     string           `json:"exec"`
	Status   string           `json:"status"` // succeeded, failed, cancelled
	ExitCode *int             `json:"exitCode,omitempty"`
	Outputs  []ProducedOutput `json:"outputs,omitempty"`
	Retire   bool             `json:"retire,omitempty"`
	// Uncacheable says why the result must not be stored: the execution was found to read what
	// the action's key does not hold. jkd stores nothing for it; the result still counts.
	Uncacheable string `json:"uncacheable,omitempty"`
	// Reads are what the execution was found to read that the action's key does not hold, by
	// name: jkd keys the result again over their values as they are now and stores it under that
	// key, and keeps the names under the action's own key, so the next lookup of the same action
	// checks those reads' values and replays when they hold (a two-level key). Nil or empty: the
	// key held everything the execution read.
	Reads *ExecReads `json:"reads,omitempty"`
	// LeftOut are the Settled containers the execution did not run.
	LeftOut []string `json:"leftOut,omitempty"`
	// ChildPeakBytes is the most the processes the execution started held together, resident:
	// what jkd reserves for them next time. 0 is not measured.
	ChildPeakBytes int64 `json:"childPeakBytes,omitempty"`
	// ChildCeilingBytes is what the processes the execution started needed leased, when the
	// worker's own retry with more memory ended past what jkd leased them (ExecuteParams.childBytes
	// and what worker/lease granted): jkd leases that much for the next run's, which starts there.
	// 0 is no more than was leased.
	ChildCeilingBytes int64 `json:"childCeilingBytes,omitempty"`
	// ChildDemandBytes is the most one of the processes the execution started needed of what the
	// worker sizes them by (a test JVM's heap), as the worker measures it; after its own retry with
	// more memory, at least what that retry showed one needs. jkd hands it back to the next run of
	// the action (ExecuteParams.childDemandBytes). 0: not measured, or not the worker's to size.
	ChildDemandBytes int64 `json:"childDemandBytes,omitempty"`
}

// ExecReads names what one execution read beyond its action's key. jkd values each name itself,
// the same way when it stores the result and when it looks it up again.
type ExecReads struct {
	// Env are variables of the job's environment the execution looked up: each keyed by the
	// digest of its value, or as unset.
	Env []string `json:"env,omitempty"`
	// Files are absolute paths the execution read: each keyed by content, or as absent. A file
	// whose modification time is after the execution started is not keyed, and the result is not
	// stored.
	Files []string `json:"files,omitempty"`
	// Dirs are absolute directories whose listing the execution depends on (where a file it read
	// sits): each keyed by the names it holds, less Except.
	Dirs []ReadDir `json:"dirs,omitempty"`
	// Material names entries of the action's KeyMaterial.Readable the execution read: each keyed by
	// the value or digest the plan gave it.
	Material []string `json:"material,omitempty"`
	// Inputs names inputs the action takes by interface (Input.Name) whose whole content the
	// execution depended on after all (code of one ran in it): each keyed by its content's digest.
	Inputs []string `json:"inputs,omitempty"`
}

// ReadDir is one directory listing an execution read.
type ReadDir struct {
	Path string `json:"path"`
	// Except are names the listing leaves out (an output the build itself makes and removes).
	Except []string `json:"except,omitempty"`
}

// Empty reports whether r names nothing.
func (r *ExecReads) Empty() bool {
	return r == nil || len(r.Env) == 0 && len(r.Files) == 0 && len(r.Dirs) == 0 && len(r.Material) == 0 && len(r.Inputs) == 0
}

// ProducedOutput is what an execution produced for one declared output.
type ProducedOutput struct {
	Name      string `json:"name"`
	Digest    string `json:"digest,omitempty"`
	SizeBytes int64  `json:"sizeBytes,omitempty"`
	Absent    bool   `json:"absent,omitempty"`
	// InterfaceDigest is the output's interface digest, for an output whose interface is declared
	// "reported".
	InterfaceDigest string `json:"interfaceDigest,omitempty"`
}

// MethodWorkerEvent is the notification worker events travel in.
const MethodWorkerEvent = "worker/event"

// WorkerEvent is one worker/event payload: a progress tick, a label, an output line, a
// diagnostic, a test result or a part of an exact pass's fragments, tied to an execution (or a
// worker/extract) by Exec. Exactly the fields of its Type are set.
type WorkerEvent struct {
	Exec       string               `json:"exec"`
	Type       string               `json:"type"` // progress, label, output, diagnostic, test-case, test-container, fragments
	Done       *int64               `json:"done,omitempty"`
	Total      int64                `json:"total,omitempty"`
	Text       string               `json:"text,omitempty"`
	Stream     string               `json:"stream,omitempty"`
	Line       *string              `json:"line,omitempty"`
	Diagnostic *Diagnostic          `json:"diagnostic,omitempty"`
	Case       *TestResult          `json:"-"`
	Container  *TestContainerResult `json:"-"`
	// Fragments, in a fragments event, are some of a worker/extract's fragments, sent before its
	// result: every message is one line under the framing's bound (64 MiB), and a large member's
	// answer is past it. jkd takes the fragments of a pass's events, in order, before its result's.
	Fragments []json.RawMessage `json:"fragments,omitempty"`
}

// The worker event types.
const (
	WevProgress      = "progress"
	WevLabel         = "label"
	WevOutput        = "output"
	WevDiagnostic    = "diagnostic"
	WevTestCase      = "test-case"
	WevTestContainer = "test-container"
	WevFragments     = "fragments"
)

type workerEventWire struct {
	Exec       string            `json:"exec"`
	Type       string            `json:"type"`
	Done       *int64            `json:"done,omitempty"`
	Total      int64             `json:"total,omitempty"`
	Text       *string           `json:"text,omitempty"`
	Stream     string            `json:"stream,omitempty"`
	Line       *string           `json:"line,omitempty"`
	Diagnostic *Diagnostic       `json:"diagnostic,omitempty"`
	Result     json.RawMessage   `json:"result,omitempty"`
	Fragments  []json.RawMessage `json:"fragments,omitempty"`
}

// MarshalJSON writes the fields of the event's type; test results go under "result".
func (e WorkerEvent) MarshalJSON() ([]byte, error) {
	w := workerEventWire{Exec: e.Exec, Type: e.Type}
	switch e.Type {
	case WevProgress:
		w.Done, w.Total = e.Done, e.Total
		if w.Done == nil {
			var zero int64
			w.Done = &zero
		}
	case WevLabel:
		w.Text = &e.Text
	case WevOutput:
		w.Stream, w.Line = e.Stream, e.Line
		if w.Line == nil {
			empty := ""
			w.Line = &empty
		}
	case WevDiagnostic:
		w.Diagnostic = e.Diagnostic
	case WevFragments:
		w.Fragments = e.Fragments
	case WevTestCase, WevTestContainer:
		var v any = e.Case
		if e.Type == WevTestContainer {
			v = e.Container
		}
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		w.Result = b
	default:
		return nil, fmt.Errorf("worker event: unknown type %q", e.Type)
	}
	return json.Marshal(w)
}

// UnmarshalJSON reads any worker event; a type this package does not know keeps only Exec and
// Type.
func (e *WorkerEvent) UnmarshalJSON(b []byte) error {
	var w workerEventWire
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*e = WorkerEvent{Exec: w.Exec, Type: w.Type, Done: w.Done, Total: w.Total, Stream: w.Stream, Line: w.Line, Diagnostic: w.Diagnostic, Fragments: w.Fragments}
	if w.Text != nil {
		e.Text = *w.Text
	}
	switch w.Type {
	case WevTestCase:
		e.Case = new(TestResult)
		return json.Unmarshal(w.Result, e.Case)
	case WevTestContainer:
		e.Container = new(TestContainerResult)
		return json.Unmarshal(w.Result, e.Container)
	}
	return nil
}

// WorkerReport is worker/report (worker → jkd) and the result of worker/trim.
type WorkerReport struct {
	RSSBytes           int64    `json:"rssBytes"`
	HeapUsedBytes      int64    `json:"heapUsedBytes,omitempty"`
	HeapCommittedBytes int64    `json:"heapCommittedBytes,omitempty"`
	HeapLimitBytes     int64    `json:"heapLimitBytes,omitempty"`
	GCFraction         *float64 `json:"gcFraction,omitempty"`
	Inflight           int      `json:"inflight"`
	// Retire, in a report sent with nothing in flight, says the worker keeps nothing a next
	// execution would reuse (it released what it had warmed): jkd ends it while it stays idle,
	// rather than after its idleMs. An execution started since cancels it.
	Retire bool `json:"retire,omitempty"`
}

// WorkerLeaseParams: worker/lease (worker → jkd, request). An execution whose processes need more
// memory than jkd leased for them (cost.childBytes) asks for Bytes more, for the reason Why (a test
// JVM that ran out of its heap, to run again on a larger one). jkd decides: it leases the bytes
// under the execution's lease, waiting for room as for any lease, and holds them until the
// execution ends, or refuses. The worker then sizes what it starts to what was granted.
type WorkerLeaseParams struct {
	Exec  string `json:"exec"`
	Bytes int64  `json:"bytes"`
	Why   string `json:"why,omitempty"`
}

// WorkerLeaseResult answers worker/lease: Granted, or Refused saying why (over the budget, waited too
// long, the execution is gone).
type WorkerLeaseResult struct {
	Granted bool   `json:"granted"`
	Refused string `json:"refused,omitempty"`
}

// WorkerLoginsParams: worker/logins (worker → jkd). An execution whose action declared registries
// (Action.Logins) asks for their logins at run time, to hand them to the step's own client by a
// channel no process listing, plan, key, event or record shows. jkd answers only for a registry
// the action declared, by realm and URL as declared, and only while the execution runs.
type WorkerLoginsParams struct {
	Exec   string     `json:"exec"`
	Logins []LoginRef `json:"logins"`
}

// WorkerLoginsResult answers worker/logins: a login for each asked registry jkd holds one for, in
// the order asked; one it holds none for is absent.
type WorkerLoginsResult struct {
	Logins []RegistryLogin `json:"logins,omitempty"`
}

// RegistryLogin is one registry's login (Scheme "basic": Username and Secret; "bearer": Secret),
// or, Withheld, only the word that one exists. String and GoString print the realm and scheme
// alone, so a login printed by mistake leaks nothing.
type RegistryLogin struct {
	Realm    string `json:"realm"`
	URL      string `json:"url"`
	Scheme   string `json:"scheme,omitempty"`
	Username string `json:"username,omitempty"`
	Secret   string `json:"secret,omitempty"`
	Withheld bool   `json:"withheld,omitempty"`
}

// String names the realm and scheme only.
func (l RegistryLogin) String() string { return "login(" + l.Realm + ", " + l.Scheme + ")" }

// GoString is String, for %#v.
func (l RegistryLogin) GoString() string { return l.String() }

// TrimParams: worker/trim: nothing is in flight, or memory is wanted (MemoryWanted).
type TrimParams struct {
	// RunEnded: the run that used the worker ended (some of its actions never ran), not an idle
	// wait. A process that serves several pools or jobs gives nothing back while any of them runs
	// anything in it.
	RunEnded bool `json:"runEnded,omitempty"`
	// MemoryWanted: memory is wanted now (a lease waits for room this process holds, the
	// processes an execution here is about to start would pass the budget, or the machine is
	// under memory pressure): give back also what is kept warm only for speed (what an idle or
	// RunEnded trim keeps for the next run), even while other work runs in the process.
	MemoryWanted bool `json:"memoryWanted,omitempty"`
}

// WorkerShutdownParams: worker/shutdown.
type WorkerShutdownParams struct{}

// WorkerShutdownResult answers worker/shutdown.
type WorkerShutdownResult struct{}
