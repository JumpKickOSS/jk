package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"jumpkick.build/jk/protocol"
)

// JobRunner runs one job: the build pipeline plugs in here. Run emits the job's events between the
// job-started and job-finished events the daemon writes, and returns the outcome. The daemon fills
// the outcome's job id, its duration when zero, and its status when empty (succeeded; failed when
// err is not nil; cancelled when ctx ended). ctx ends when the job is cancelled (by the client,
// by job/cancel, or by a forced stop); context.Cause(ctx) says which.
type JobRunner interface {
	Run(ctx context.Context, job *Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error)
}

// RunnerFunc adapts a function to JobRunner.
type RunnerFunc func(ctx context.Context, job *Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error)

// Run calls f.
func (f RunnerFunc) Run(ctx context.Context, job *Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
	return f(ctx, job, emit)
}

// DepsService answers the deps/* family of the client contract: method is deps/tree, deps/why or
// deps/outdated for Deps. The build pipeline provides the real one, through each member's pack.
type DepsService interface {
	Deps(ctx context.Context, method string, p protocol.DepsParams) (protocol.DepsResult, error)
	DepsEdit(ctx context.Context, p protocol.DepsEditParams) (protocol.DepsEditResult, error)
}

// OpsService answers the housekeeping around a build: workspace/clean, workspace/group, storage/usage and
// storage/clean, the toolchains/* family, build/explain and build/affected. The build pipeline
// provides the real one.
type OpsService interface {
	Clean(ctx context.Context, p protocol.CleanParams) (protocol.CleanResult, error)
	// Group answers workspace/group: the members a verb at a group root runs.
	Group(ctx context.Context, p protocol.GroupParams) (protocol.GroupResult, error)
	StorageUsage(ctx context.Context, p protocol.StorageParams) (protocol.StorageResult, error)
	StorageClean(ctx context.Context, p protocol.StorageCleanParams) (protocol.StorageCleanResult, error)
	// ToolchainOp answers method (toolchains/list, …/install, …/uninstall, …/verify, …/pin).
	ToolchainOp(ctx context.Context, method string, p protocol.ToolchainsParams) (protocol.ToolchainsResult, error)
	Explain(ctx context.Context, p protocol.ExplainParams) (protocol.ExplainResult, error)
	// Affected answers build/affected from the workspace and g, its code graph (nil: no graph).
	Affected(ctx context.Context, p protocol.AffectedParams, g AffectedGraph) (protocol.AffectedResult, error)
	// ResolveTool answers tool/resolve: the program a tool spec names, by the pack that claims it.
	ResolveTool(ctx context.Context, p protocol.ToolResolveParams) (protocol.ToolResolveResult, error)
}

// AffectedGraph is what build/affected asks the code graph: what reaches the changed files
// (graph/impact), and the declarations of each test source that does (graph/outline), which
// name its tests as a test selection takes them. A GraphReader is one.
type AffectedGraph interface {
	GraphImpact(ctx context.Context, p protocol.GraphImpactParams) (protocol.GraphImpactResult, error)
	GraphOutline(ctx context.Context, p protocol.GraphOutlineParams) (protocol.GraphOutlineResult, error)
}

// ProjectService answers the project/* family: templates, a new project, template lint, an import.
type ProjectService interface {
	ProjectTemplates(ctx context.Context, p protocol.TemplatesParams) (protocol.TemplatesResult, error)
	ProjectNew(ctx context.Context, p protocol.NewProjectParams) (protocol.NewProjectResult, error)
	ProjectLint(ctx context.Context, p protocol.TemplateLintParams) (protocol.TemplateLintResult, error)
	ProjectImport(ctx context.Context, p protocol.ImportParams) (protocol.ImportResult, error)
	ProjectExport(ctx context.Context, p protocol.ExportParams) (protocol.ExportResult, error)
}

// IdeService answers ide/model (the packs' IDE models after a sync) and deps/sync.
type IdeService interface {
	IdeModel(ctx context.Context, p protocol.IdeModelParams) (protocol.IdeModelResult, error)
	Sync(ctx context.Context, p protocol.SyncParams) (protocol.SyncResult, error)
}

// ProjectReader answers project/info. The workspace package provides the real one.
type ProjectReader interface {
	ProjectInfo(ctx context.Context, p protocol.ProjectInfoParams) (protocol.ProjectInfo, error)
}

// JobJournal records jobs: Begin is called at submit, before the job-started event is written, so
// that event can carry the run's build number and details path. A nil Recording (and nil error)
// means the job is not recorded (a directory in no workspace, a verb nothing keeps).
type JobJournal interface {
	// NextJob is a job id above after that no other job of the home has or had, whichever of its
	// daemons ran it.
	NextJob(after int64) (int64, error)
	Begin(j *Job) (Recording, error)
}

// Recording is one job's record in progress. The daemon tees every event of the job into
// Consume, in order, job-finished last (Consume of job-finished settles the record, so the results
// file exists when the submit is answered), then calls Close.
type Recording interface {
	BuildNumber() int64
	DetailsPath() string
	// ResultsPath is where the run's results file is written (the latest copy when there is one).
	ResultsPath() string
	// Rerun is what the job settling with out says to run next (protocol.Rerun), from the events
	// consumed so far; nil when there is nothing to say.
	Rerun(out protocol.JobOutcome) *protocol.Rerun
	Consume(protocol.JobEvent)
	Close() error
}

// VerbSelftest is the hidden verb served by SelftestRunner whatever runner the daemon has, so the
// whole client ↔ daemon path can be exercised without a build pipeline.
const VerbSelftest = "selftest"

// SelftestArgs are job/submit.args for VerbSelftest.
type SelftestArgs struct {
	Steps  int      `json:"steps,omitempty"`  // steps to run; default 3
	StepMs int      `json:"stepMs,omitempty"` // how long each step takes
	Output []string `json:"output,omitempty"` // lines each step prints
	Fail   bool     `json:"fail,omitempty"`   // the last step fails
	Block  bool     `json:"block,omitempty"`  // the last step runs until cancelled
	AskEnv []string `json:"askEnv,omitempty"` // names asked of the client with env/ask
}

// SelftestRunner is the built-in echo runner: a plan of N steps in the root member, each with a
// start, optional output lines and a finish; it honours cancel and suspend, and can ask the
// client for environment variables (it reports only whether each is set, never a value).
type SelftestRunner struct{}

// Run implements JobRunner.
func (SelftestRunner) Run(ctx context.Context, job *Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
	var a SelftestArgs
	if len(job.Request.Args) > 0 {
		if err := json.Unmarshal(job.Request.Args, &a); err != nil {
			return protocol.JobOutcome{}, fmt.Errorf("selftest args: %w", err)
		}
	}
	if a.Steps <= 0 {
		a.Steps = 3
	}
	const kind = "core:selftest"
	steps := make([]protocol.PlanStep, a.Steps)
	for i := range steps {
		steps[i] = protocol.PlanStep{Step: "s" + strconv.Itoa(i+1), Kind: kind}
	}
	emit(&protocol.Plan{Weight: int64(a.Steps), Members: []protocol.PlanMember{{
		Member: protocol.RootMember, Name: "selftest", Weight: int64(a.Steps), Steps: steps,
	}}})
	memberStart := time.Now()
	emit(&protocol.MemberStarted{Member: protocol.RootMember})
	finishMember := func(status string) {
		emit(&protocol.MemberFinished{Member: protocol.RootMember, Status: status, DurationMs: time.Since(memberStart).Milliseconds()})
	}

	if len(a.AskEnv) > 0 {
		vars, err := job.AskEnv(ctx, a.AskEnv)
		if err != nil {
			emit(&protocol.Output{Stream: "stderr", Line: "env/ask failed: " + err.Error()})
		} else {
			for _, n := range a.AskEnv {
				state := "unset"
				if _, ok := vars[n]; ok {
					state = "set"
				}
				emit(&protocol.Output{Stream: "stdout", Line: n + " is " + state})
			}
		}
	}

	for i, st := range steps {
		if err := job.WaitRunnable(ctx); err != nil {
			finishMember("cancelled")
			return protocol.JobOutcome{Status: protocol.JobCancelled}, nil
		}
		ref := protocol.StepRef{Member: protocol.RootMember, Step: st.Step}
		t0 := time.Now()
		emit(&protocol.StepStarted{StepRef: ref, Kind: kind, Ticks: 1})
		for _, line := range a.Output {
			emit(&protocol.Output{Member: ref.Member, Step: ref.Step, Stream: "stdout", Line: line})
		}
		last := i == len(steps)-1
		var wait <-chan time.Time
		if a.StepMs > 0 {
			t := time.NewTimer(time.Duration(a.StepMs) * time.Millisecond)
			defer t.Stop()
			wait = t.C
		}
		if last && a.Block {
			wait = nil
		} else if wait == nil {
			c := make(chan time.Time)
			close(c)
			wait = c
		}
		select {
		case <-wait:
		case <-ctx.Done():
			emit(&protocol.StepFinished{StepRef: ref, Status: "cancelled", DurationMs: time.Since(t0).Milliseconds()})
			finishMember("cancelled")
			return protocol.JobOutcome{Status: protocol.JobCancelled}, nil
		}
		if last && a.Fail {
			emit(&protocol.StepFinished{StepRef: ref, Status: "failed", DurationMs: time.Since(t0).Milliseconds()})
			finishMember("failed")
			return protocol.JobOutcome{Status: protocol.JobFailed, Errors: 1}, nil
		}
		emit(&protocol.StepFinished{StepRef: ref, Status: "succeeded", DurationMs: time.Since(t0).Milliseconds()})
	}
	finishMember("succeeded")
	return protocol.JobOutcome{}, nil
}
