package pipeline

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/phases"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/releasetree"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// Run implements daemon.JobRunner for the build-shaped verbs: load the workspace, select members,
// plan through their packs, run the plan on the shared scheduler, and settle the outcome.
func (p *Pipeline) Run(ctx context.Context, job *daemon.Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
	if job.Verb == protocol.VerbDev {
		return p.dev(ctx, job, emit)
	}
	if !isPlannable(job.Verb) {
		return protocol.JobOutcome{}, rpc.Errorf(rpc.CodeUnsupported, "jkd cannot %s yet (it runs %s)", job.Verb, strings.Join(plannable, ", "))
	}
	req := protocol.BuildRequest{}
	if job.Request.Build != nil {
		req = *job.Request.Build
	}
	if check, ok := p.formatsFirst(job, &req); ok {
		// The guard lanes read the tree as the formatter leaves it: [format] enforce formats first
		// (under CI it only checks), as the rules' sizes and spellings are of formatted code.
		freq := req
		freq.Check, freq.Guard, freq.Members = check, nil, nil
		out, err := p.runVerb(ctx, job, "format", freq, emit)
		return afterFormat(check, out, err, func() (protocol.JobOutcome, error) { return p.runVerb(ctx, job, job.Verb, req, emit) })
	}
	return p.runVerb(ctx, job, job.Verb, req, emit)
}

// afterFormat runs verb after the format-first pass, which ended in out (or err), and settles the
// job's outcome. A failed check stops the guard. A failed rewrite (a file the formatter cannot
// read, a formatter it cannot fetch offline) does not: the rules judge the tree as it is, as under
// jk's engine. But a failed step fails the verb, so the job then fails, with the pass's errors
// counted beside the rules', where jk's engine exited 0.
func afterFormat(check bool, out protocol.JobOutcome, err error, verb func() (protocol.JobOutcome, error)) (protocol.JobOutcome, error) {
	if err != nil || (check && out.Status != protocol.JobSucceeded) || out.Status == protocol.JobCancelled {
		return out, err
	}
	res, err := verb()
	if err != nil || out.Status == protocol.JobSucceeded || res.Status == protocol.JobCancelled {
		return res, err
	}
	res.Errors += out.Errors
	if res.Status == protocol.JobSucceeded {
		res.Status = out.Status
		res.ExitCode = out.ExitCode
		res.Noop = ""
		if res.Error == nil {
			res.Error = out.Error
		}
	}
	if res.ExitCode == protocol.ExitOK {
		res.ExitCode = protocol.ExitFor(res.Status)
	}
	return res, nil
}

// runVerb plans and runs verb for job's workspace with req. The registry traffic jkd sent meanwhile
// is the outcome's Network, and a host that rate-limited this machine is said once, as a note the
// run record keeps: a measurement then tells the job's own time from waiting on a registry.
func (p *Pipeline) runVerb(ctx context.Context, job *daemon.Job, verb string, req protocol.BuildRequest, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
	if p.net == nil {
		return p.runVerbOnce(ctx, job, verb, req, emit)
	}
	mark := p.net.mark()
	out, err := p.runVerbOnce(ctx, job, verb, req, emit)
	traffic := p.net.since(mark)
	for _, line := range trafficNotes(traffic) {
		emit(&protocol.Note{Text: line})
	}
	out.Network = append(out.Network, traffic...)
	return out, err
}

// runVerbOnce is runVerb's work.
func (p *Pipeline) runVerbOnce(ctx context.Context, job *daemon.Job, verb string, req protocol.BuildRequest, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
	ctx = pack.WithNotes(ctx, func(s string) { emit(&protocol.Note{Text: s}) })
	ctx = pack.WithEvents(ctx, emit)
	if req.Offline {
		ctx = pack.WithOffline(ctx)
	}
	wsStart := time.Now()
	e, loc, err := p.workspace(job.Dir)
	phases.Mark("workspace", wsStart)
	if err != nil {
		return configFailure(emit, err), nil
	}
	probeWindows(workspace.OutputDir(p.cfg.Home, loc.Root), filepath.Join(p.cfg.Home, "cache"))
	if p.admit != nil {
		// Waits only while jkd's own memory is near its limit (after a collection shows it is):
		// a job started then would push the daemon past it.
		v := p.admit.Admit(ctx, proc.Job{ID: job.ID, Kind: verb, Dir: job.Dir}, func(ahead int, waited time.Duration) {
			emit(&protocol.Note{Text: fmt.Sprintf("waiting for jkd's memory (%d ahead, %s)", ahead, waited.Round(time.Second))})
		}, nil)
		if v != proc.Admitted {
			if err := ctx.Err(); err != nil {
				return protocol.JobOutcome{}, err
			}
			return protocol.JobOutcome{}, rpc.Errorf(rpc.CodeQueueWait, "not admitted: %s", v)
		}
		defer p.admit.Release(job.ID)
	}
	// The machine's memory, not only jkd's: while pressure is critical or the host is under its
	// reserve, idle hosts and workers are shed and the job waits (at most proc.MachineGate's
	// MaxWait, then it starts saying so).
	if _, err := p.machine.Wait(ctx, p.shedIdle, func(s string) { emit(&protocol.Note{Text: s}) }); err != nil {
		return protocol.JobOutcome{}, err
	}
	e.run.Lock()
	defer e.run.Unlock()
	w, mgr := e.current()

	if req.Profile != "" {
		if w.Manifest == nil {
			return configFailure(emit, fmt.Errorf("profile %q: the workspace root has no %s to declare it", req.Profile, workspace.ManifestName)), nil
		}
		if _, err := w.Manifest.Profile(req.Profile); err != nil {
			return configFailure(emit, err), nil
		}
	}
	if req.Tests != nil && req.Tests.Quarantined {
		t := *req.Tests
		if err := selectQuarantined(w.Root, &t); err != nil {
			return configFailure(emit, err), nil
		}
		req.Tests = &t
	}
	if req.Tests != nil && len(req.Tests.OnlyMembers) > 0 {
		// A client names the members whose tests run as -m does (paths or names): the packs get ids.
		t := *req.Tests
		var only []string
		for _, spec := range t.OnlyMembers {
			if w.Member(spec) != nil {
				only = append(only, spec)
				continue
			}
			got, err := w.Select(spec)
			if err != nil {
				return configFailure(emit, err), nil
			}
			only = append(only, got...)
		}
		t.OnlyMembers = only
		req.Tests = &t
	}
	ids, restrict, err := selectMembers(w, loc, req.Members)
	if err != nil {
		return configFailure(emit, err), nil
	}
	if len(restrict) > 0 {
		t := protocol.TestSelection{}
		if req.Tests != nil {
			t = *req.Tests
		}
		t.Containers = append(slices.Clone(t.Containers), restrict...)
		req.Tests = &t
	}
	members, requests, err := packMembers(w, ids, emit)
	if err != nil {
		return configFailure(emit, err), nil
	}
	if len(members) == 0 {
		return configFailure(emit, errors.New("nothing to build: no selected member belongs to a pack")), nil
	}
	// A release build or a snapshot, one rule for every front (releasetree): the packs read the
	// verdict from the request, and a publish ships only a release.
	if verb != "lock" {
		v := releaseVerdict(ctx, w, verb, req.Cut)
		req.Release = v.Release
		if verb == "publish" {
			if why := v.PublishRefusal(ctx); why != "" {
				return configFailure(emit, errors.New(why)), nil
			}
		}
		if v.Line != "" {
			emit(&protocol.Note{Text: v.Line})
		}
	}

	env := newJobEnv(maps.Clone(job.Request.Env), p.cfg.Env()).withoutSecrets(verb)
	r := newRun(p, job, w, emit)
	planStart := time.Now()
	bind := &binder{p: p, offline: req.Offline, requests: requests, on: func(s string) { emit(&protocol.Note{Text: s}) }, jobEnv: job.Request.Env}
	ls, locks, modes := readLockState(w, req.FreshenLock || len(req.Update) > 0)
	ls.replace = verb == "lock" // jk lock and jk update write over another version's lock
	if verb == "lock" {
		relock(modes)
	}
	if err := ls.legacyLockStop(verb, os.Getenv); err != nil {
		return configFailure(emit, err), nil
	}
	if verb == "lock" && ls.legacy != nil {
		// The old file is set aside while the packs read the workspace, so they read it as the
		// migrated workspace it becomes (a pack that read the old lock as its own would read the
		// members its old way), and put back unless the new lock is written.
		restore, err := ls.setAside()
		if err != nil {
			return configFailure(emit, err), nil
		}
		defer restore()
		ls.adoptLegacy(locks, modes)
	}
	if ls.lock != nil {
		bind.pins = ls.lock.Toolchains
	}
	bind.warmCatalogs(ctx, mgr, members)
	procs := newProcGroup()
	job.SetControl(procs.control)
	defer job.SetControl(nil)
	fetcher := &packageFetcher{p: p, offline: req.Offline, creds: creds.Store{Dir: filepath.Join(p.cfg.Home, "creds")}, asker: newCredsAsker(mgr)}
	// A member's compiles may run while the rest of the resolve downloads (pack.Early): on this
	// job's scheduler, leases and context; the plan's own schedule takes them over.
	var early *pack.Early
	if p.runsEarly(req) {
		early = mgr.NewEarly(pack.WithJobEnv(ctx, env.vars), pack.EarlyOptions{
			Options: pack.RunOptions{LookupEnv: env.lookup, Env: env.environ(), Force: req.Force, Packages: fetcher, OnProcess: procs.add},
			Run: func(ctx context.Context, sj sched.Job) (*sched.Result, error) {
				sj.ID, sj.MaxParallel = "job-"+strconv.FormatInt(job.ID, 10)+"-early", req.Workers
				run := sj.Runner
				sj.Runner = sched.RunnerFunc(func(ctx context.Context, n *sched.Node, step *sched.Step) error {
					if err := job.WaitRunnable(ctx); err != nil {
						return err
					}
					return run.Run(ctx, n, step)
				})
				return p.sched.Run(ctx, sj)
			}})
		defer early.Stop() // a plan that failed, or a job that ended before its schedule
	}
	var plan *pack.Plan
	for round := 0; ; round++ {
		// jk lock -F asks every pack again: no resolution is answered from the plan cache.
		plan, err = mgr.Plan(ctx, pack.PlanRequest{Verb: verb, Members: members, Request: &req, Bind: bind,
			Locks: locks, ResolveModes: modes, Update: req.Update, Env: env.vars, Offline: req.Offline, ResolveOnly: verb == "lock",
			NoCache: verb == "lock" && req.Force, Early: early})
		if err == nil && round <= 8 && bind.fetchStaged(plan) {
			// The plan runs a stage whose toolchain role nothing installed satisfied (the
			// tests' own JDK): plan again with it downloaded and bound.
			continue
		}
		var pe *pack.PlanError
		if err != nil && round <= 8 && errors.As(err, &pe) && pe.Planned != nil && bind.fetchStaged(pe.Planned) {
			// The same, when the pack said an error about it: a member's tests held to a JDK range
			// nothing installed is in (the error is the pack's word for "unbound"; bound, it goes).
			continue
		}
		if err == nil || round > 8 || !errors.As(err, &pe) || len(pe.Missing) == 0 {
			break
		}
		// A pack found member dependencies the workspace did not declare (a go.mod replace of a
		// sibling): plan again with them.
		ids = w.Graph().Closure(append(ids, pe.Missing...))
		var err2 error
		if members, bind.requests, err2 = packMembers(w, ids, func(protocol.JobEvent) {}); err2 != nil {
			return configFailure(emit, err2), nil
		}
	}
	if err != nil {
		// Nothing an early run made is the build's: they stop before the failure is said.
		early.Stop()
		if ctx.Err() != nil {
			return protocol.JobOutcome{Status: protocol.JobCancelled}, nil
		}
		var pe *pack.PlanError
		if errors.As(err, &pe) {
			// Judged before the diagnostics are emitted, which makes their files relative.
			converting := verb == "lock" && ls.legacy != nil
			partial := converting && len(pe.Locks) > 0 && someMemberResolved(pe, members)
			allRefused := converting && !partial && everyMemberRefused(pe, members)
			for _, d := range pe.Diagnostics {
				r.diagnostic("", "", d.Diagnostic)
			}
			switch {
			case partial:
				// Converting an old lock where some members are refused (a member this jk does not
				// build): the members that resolved keep their pins in the new lock, recorded as
				// not fresh, so the next resolve takes them as preferences; the refused are named
				// above and the job still fails.
				if wrote, err := ls.write(&pack.Plan{Locks: pe.Locks}); err == nil && wrote {
					emit(&protocol.Note{Text: "wrote " + workspace.LockName + " for the members that resolved; the members refused above are not in it"})
				}
			case allRefused:
				// Converting an old lock where every member is refused: the new lock pins nothing of
				// theirs, as for the refused members of a partial conversion. Kept, the old lock
				// would stop every other verb with "run jk migrate" in place of the refusal, and
				// jk migrate would send the user to jk lock, which refuses again.
				if wrote, err := ls.write(&pack.Plan{Locks: pe.Locks}); err == nil && wrote {
					emit(&protocol.Note{Text: "wrote " + workspace.LockName + " in place of " + ls.legacy.GeneratedBy + "'s: every member is refused above, so it pins nothing of theirs (version control keeps the old one)"})
				}
			}
			for _, prob := range pe.Problems {
				r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityError, Message: prob, Code: "core:plan"})
			}
			emit(&protocol.Phase{Phase: "plan", Status: "failed", Label: plural(r.errors, "error")})
			out := protocol.JobOutcome{Status: protocol.JobFailed, Errors: r.errors}
			for _, d := range pe.Diagnostics {
				if d.Phase == pack.PhaseResolve && d.Severity == protocol.SeverityError {
					out.ExitCode = protocol.ExitResolve
				}
			}
			return out, nil
		}
		return protocol.JobOutcome{}, err
	}
	for _, d := range plan.Diagnostics {
		r.diagnostic("", "", d.Diagnostic)
	}
	if msg := unappliedSelection(plan, req.Tests); msg != "" {
		r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityError, Message: msg, Code: "core:test-selection"})
		emit(&protocol.Phase{Phase: "plan", Status: "failed", Label: msg})
		return protocol.JobOutcome{Status: protocol.JobFailed, ExitCode: protocol.ExitConfig, Errors: r.errors}, nil
	}
	wroteLock := false
	if wrote, err := ls.write(plan); err != nil {
		r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityWarning, Message: "the lock was not written: " + err.Error(), Code: "core:lock"})
	} else if wrote {
		wroteLock = true
		if ls.legacy != nil && len(plan.Locks) == 0 {
			emit(&protocol.Note{Text: "wrote " + workspace.LockName + ": no pack of this workspace keeps anything of the old one (" + ls.legacy.GeneratedBy + "'s), which it replaces"})
		} else {
			emit(&protocol.Note{Text: "wrote " + workspace.LockName})
		}
	}
	e.noteReports(plan)
	e.noteDependsOn(plan)
	if st := mgr.PlanCacheStats(); st.Entries > 0 {
		p.log.Info("plan cache", "reused", plan.Reused, "asked", plan.Asked, "entries", st.Entries, "bytes", st.Bytes)
	}
	if verb == "lock" {
		// jk lock: the members resolved and the lock written, nothing built.
		emit(&protocol.Phase{Phase: "plan", Status: "finished", Label: fmt.Sprintf("resolved %d members in %d ms", len(plan.Members), since(planStart))})
		if !wroteLock && ls.foreign == nil {
			emit(&protocol.Note{Text: workspace.LockName + " is up to date"})
		}
		return protocol.JobOutcome{Status: protocol.JobSucceeded}, nil
	}
	plan.TracePackages()
	phases.Mark("plan", planStart, "actions", len(plan.Actions), "reused", plan.Reused, "asked", plan.Asked, "planCacheEntries", mgr.PlanCacheStats().Entries)
	label := fmt.Sprintf("%d actions in %d ms", len(plan.Actions), since(planStart))
	if plan.Reused > 0 && plan.Asked == 0 {
		label += ", from the plan cache"
	}
	emit(&protocol.Phase{Phase: "plan", Status: "finished", Label: label})
	r.start(plan)

	// The early runs end before the schedule starts: it finds their results under its own keys.
	// The wait is said, not silent: nothing else is on screen until it ends.
	if left := early.Unfinished(); len(left) > 0 {
		more := ""
		if len(left) > 3 {
			left, more = left[:3], fmt.Sprintf(" and %d more", len(left)-3)
		}
		emit(&protocol.Note{Text: "finishing what started while the dependencies downloaded: " + strings.Join(left, ", ") + more})
	}
	early.Wait()
	p.prefetchPackages(ctx, plan, fetcher)
	x := mgr.Executor(plan, pack.RunOptions{Sink: pack.EventSinkFunc(r.packEvent), LookupEnv: env.lookup, Env: env.environ(), Publishing: publishes(verb), Force: req.Force, Offline: req.Offline,
		Packages: fetcher, OnProcess: procs.add,
		Quarantined: r.quarantineHolds(w.Root), RerunTests: req.RerunTests, Early: early,
		// A submitter that streams only failed cases needs no replayed passing case: the
		// containers carry the counts, the restored report each case.
		ReplayCounts: job.Request.FailedCasesOnly})
	mode := sched.FailFast
	if req.KeepGoing {
		mode = sched.KeepGoing
	}
	r.x = x
	defer x.Done()
	schedStart := time.Now()
	defer func() {
		st := mgr.PlanCacheStats()
		phases.Mark("outcome", schedStart, "planCacheEntries", st.Entries, "reportEntries", st.Reports)
	}()
	res, err := p.sched.Run(ctx, sched.Job{
		ID: "job-" + strconv.FormatInt(job.ID, 10), Graph: plan.Graph, Mode: mode, MaxParallel: req.Workers,
		Runner: sched.RunnerFunc(func(ctx context.Context, n *sched.Node, step *sched.Step) error {
			// Suspension is cooperative: a suspended job starts nothing new.
			if err := job.WaitRunnable(ctx); err != nil {
				return err
			}
			return x.Run(ctx, n, step)
		}),
		Cache: x, Sink: sched.SinkFunc(r.schedEvent),
		// The steps' remembered walls order what is ready, longest remaining chain first.
		Price: runOrder{r.prices},
	})
	if err != nil {
		return protocol.JobOutcome{}, err
	}
	phases.Mark("sched", schedStart)
	r.quarantineFlaky(w, p.journal, x.Reruns(), time.Now())
	out := r.outcome(ctx, res)
	if verb == "run" && out.Status == protocol.JobSucceeded {
		cmd, err := program(plan, restrict, x.Outputs, func(token string) string {
			h, _ := p.resolveToolchain(ctx, token)
			return h
		})
		if err != nil {
			r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityError, Message: err.Error(), Code: "core:run"})
			return protocol.JobOutcome{Status: protocol.JobFailed, ExitCode: protocol.ExitConfig, Errors: r.errors,
				BuildNumber: out.BuildNumber, DurationMs: out.DurationMs, DetailsPath: out.DetailsPath, ResultsPath: out.ResultsPath}, nil
		}
		out.Run = cmd
	}
	return out, nil
}

// probeWindows learns, off the job's path, the racy window of the file systems of the workspace's
// output directory (where its outputs are written, and on most machines its sources) and of jkd's
// cache, once per device (fstamp.Probe): until it lands, a stamp keeps the 2 s window. A directory
// that is not there yet (no build has written outputs) is probed by a later job.
func probeWindows(dirs ...string) {
	for _, d := range dirs {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			go fstamp.Probe(d)
		}
	}
}

// packMembers turns member ids into the pack manager's members, and collects the toolchain
// requests their jk.toml writes.
func packMembers(w *workspace.Workspace, ids []string, emit func(protocol.JobEvent)) ([]pack.Member, map[string]map[string]string, error) {
	var members []pack.Member
	requests := map[string]map[string]string{}
	for _, id := range ids {
		m := w.Member(id)
		if m == nil {
			continue
		}
		if m.Primary == "" {
			emit(&protocol.Note{Text: fmt.Sprintf("member %s: no pack claims it; skipped", id)})
			continue
		}
		mr, err := w.MemberRead(id, m.Primary)
		if err != nil {
			return nil, nil, err
		}
		members = append(members, pack.Member{ID: id, Dir: m.Dir, Pack: m.Primary, Tables: mr.Tables, RootTables: mr.RootTables, NativeFiles: mr.NativeFiles,
			Name: mr.Name, Version: mr.Version, Description: mr.Description, Workspace: mr.Workspace})
		for _, t := range m.Toolchains {
			if requests[id] == nil {
				requests[id] = map[string]string{}
			}
			requests[id][t.Kind] = t.Request
		}
	}
	return members, requests, nil
}

// configFailure is a job refused for its project input: the error as a located diagnostic, exit 2.
func configFailure(emit func(protocol.JobEvent), err error) protocol.JobOutcome {
	d := protocol.Diagnostic{Severity: protocol.SeverityError, Message: err.Error(), Code: "core:config"}
	var we *workspace.Error
	if errors.As(err, &we) {
		d.Message = we.Msg
		if we.Pos.File != "" {
			d.Location = &protocol.Location{File: we.Pos.File, Line: we.Pos.Line, Col: we.Pos.Col}
		}
	}
	var re *rpc.Error
	if errors.As(err, &re) {
		return protocol.JobOutcome{Status: protocol.JobFailed, Error: &protocol.ErrorObject{Code: int64(re.Code), Message: re.Message}}
	}
	emit(&protocol.DiagnosticEvent{Diagnostic: d})
	return protocol.JobOutcome{Status: protocol.JobFailed, ExitCode: protocol.ExitConfig, Errors: 1}
}

// selectMembers resolves -m selectors. With none, a job started inside a member builds that
// member, anywhere else every member. A token that names no member but a directory inside one
// selects that member and restricts its tests to that directory ("./<dir>/..." container
// selectors), so `jk test -m internal/cas` in a single-module repository tests one package. The
// result holds every selected member's dependencies, in dependency order.
func selectMembers(w *workspace.Workspace, loc workspace.Location, specs []string) ([]string, []string, error) {
	var picked, restrict []string
	switch {
	case len(specs) == 0 && loc.Member != "" && loc.Member != "." && loc.Start != w.Root:
		picked = []string{loc.Member}
	case len(specs) == 0:
		picked = w.IDs()
	default:
		for _, spec := range specs {
			ids, err := w.Select(spec)
			if err == nil {
				picked = append(picked, ids...)
				continue
			}
			id, sub, ok := dirInMember(w, loc.Start, spec)
			if !ok {
				return nil, nil, err
			}
			picked = append(picked, id)
			restrict = append(restrict, "./"+sub+"/...")
		}
	}
	return w.Graph().Closure(picked), restrict, nil
}

// dirInMember reads spec as a directory (relative to start, else to the root) inside a member.
func dirInMember(w *workspace.Workspace, start, spec string) (string, string, bool) {
	for _, base := range []string{start, w.Root} {
		d := filepath.Join(base, filepath.FromSlash(spec))
		if !dirExists(d) {
			continue
		}
		id := w.MemberAt(d)
		if id == "" {
			continue
		}
		rel, err := filepath.Rel(w.Member(id).Dir, d)
		if err != nil || rel == "." {
			continue
		}
		return id, filepath.ToSlash(rel), true
	}
	return "", "", false
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return strconv.Itoa(n) + " " + what + "s"
}

// selectionParts names the parts of a test selection that are set, as PlanResult.appliedTests
// names them.
func selectionParts(t *protocol.TestSelection) []string {
	if t == nil {
		return nil
	}
	var out []string
	add := func(set bool, name string) {
		if set {
			out = append(out, name)
		}
	}
	add(len(t.Suites) > 0, protocol.TestSelectionSuites)
	add(t.AllSuites, protocol.TestSelectionAllSuites)
	add(len(t.IncludeTags) > 0, protocol.TestSelectionIncludeTags)
	add(len(t.ExcludeTags) > 0, protocol.TestSelectionExcludeTags)
	add(len(t.Containers) > 0, protocol.TestSelectionContainers)
	add(len(t.Cases) > 0, protocol.TestSelectionCases)
	add(t.Guard, protocol.TestSelectionGuard)
	return out
}

// unappliedSelection is why a job whose test selection a pack planning tests did not honour must
// not run ("" when every such pack applied every part): running every test instead of the ones
// asked for would answer a different question than the one put.
func unappliedSelection(plan *pack.Plan, sel *protocol.TestSelection) string {
	parts := selectionParts(sel)
	if len(parts) == 0 {
		return ""
	}
	testing := map[string]bool{}
	for _, a := range plan.Actions {
		if a.Tests != nil {
			testing[a.Pack] = true
		}
	}
	var lines []string
	for _, pk := range slices.Sorted(maps.Keys(testing)) {
		var missing []string
		for _, part := range parts {
			if !slices.Contains(plan.AppliedTests[pk], part) {
				missing = append(missing, part)
			}
		}
		if len(missing) > 0 {
			lines = append(lines, fmt.Sprintf("pack %s does not apply the test selection's %s", pk, strings.Join(missing, ", ")))
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "; ") + ": nothing was run, since every test would run instead of the ones asked for"
}

// someMemberResolved reports whether a failed resolve-only plan still answered for some member:
// every error names the manifest of the member it is about, and some planned member's manifest is
// named by none. Only then may the sections it answered replace an old lock: a failure of the whole
// resolve (offline, a solver conflict at the root) keeps the old lock, pins and all.
func someMemberResolved(pe *pack.PlanError, members []pack.Member) bool {
	if len(pe.Problems) > 0 {
		return false
	}
	failed := map[string]bool{}
	for _, d := range pe.Diagnostics {
		if d.Severity != protocol.SeverityError {
			continue
		}
		if d.Location == nil || d.Location.File == "" {
			return false
		}
		failed[filepath.Clean(d.Location.File)] = true
	}
	for _, m := range members {
		if !failed[filepath.Join(m.Dir, workspace.ManifestName)] {
			return true
		}
	}
	return false
}

// everyMemberRefused reports whether a failed resolve-only plan refused every planned member and
// failed for nothing else: every error is a refusal (protocol.IsRefusal) naming the manifest of a
// member, and every member's manifest is named. A failure to resolve (offline, a conflict) is no
// refusal: the old lock is kept for it.
func everyMemberRefused(pe *pack.PlanError, members []pack.Member) bool {
	if len(pe.Problems) > 0 || len(members) == 0 {
		return false
	}
	refused := map[string]bool{}
	for _, d := range pe.Diagnostics {
		if d.Severity != protocol.SeverityError {
			continue
		}
		if !protocol.IsRefusal(d.Code) || d.Location == nil || d.Location.File == "" {
			return false
		}
		refused[filepath.Clean(d.Location.File)] = true
	}
	for _, m := range members {
		if !refused[filepath.Join(m.Dir, workspace.ManifestName)] {
			return false
		}
	}
	return true
}

// releaseVerdict is what verb builds of workspace w: the release its root manifest declares or a
// snapshot (releasetree.Decide), cut true for jk release's own jobs.
func releaseVerdict(ctx context.Context, w *workspace.Workspace, verb string, cut bool) releasetree.Verdict {
	kind := releasetree.Build
	switch {
	case cut:
		kind = releasetree.Cut
	case verb == "publish":
		kind = releasetree.Publish
	}
	version, template := "", ""
	if m := w.Manifest; m != nil {
		version = m.Version
		for _, l := range m.Lanes {
			if t, ok := l.Value.(map[string]any); ok && l.Name == "release" {
				template, _ = t["tag"].(string)
			}
		}
	}
	return releasetree.Decide(ctx, w.Root, version, template, kind)
}
