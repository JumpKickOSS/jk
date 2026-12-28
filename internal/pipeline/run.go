package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/callform"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/netproxy"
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
func (p *Pipeline) Run(ctx context.Context, job *daemon.Job, emit func(protocol.JobEvent)) (out protocol.JobOutcome, err error) {
	if job.Verb != protocol.VerbDev && !isPlannable(job.Verb) {
		return protocol.JobOutcome{}, rpc.Errorf(rpc.CodeUnsupported, "jkd cannot %s yet (it runs %s)", job.Verb, strings.Join(Verbs(), ", "))
	}
	// The proxies the job's requests go through, the remote cache it looks in and whether what it
	// stores goes there are its own (remote.go); why nothing does under a CI set by hand is an info
	// fact, once. What a proxy's URL holds of a login is masked in all the job says.
	held := job.Secrets()
	if held == nil {
		held = p.cfg.Held.Part()
	}
	// A build waits between its plan's questions (a download, a lease) while other workspaces are
	// served, and asks the packs again after its plan (a login).
	ctx, end := pack.HoldWorkspaces(ctx)
	defer end()
	held.Add(netproxy.Logins(job.Request.Env))
	ctx, note := p.jobRemote(netproxy.With(pack.WithSecrets(ctx, held), job.Request.Env), job)
	if note != "" {
		emit(&protocol.Note{Text: note})
	}
	defer func() { sayUploads(ctx, emit) }()
	// The volume holding the home, read once a job (one statfs): low, the job carries a warning
	// once per episode, and the next idle boundary prunes the cache to half its limit.
	if d := p.spaceCheck(); d != nil {
		emit(&protocol.DiagnosticEvent{Diagnostic: *d})
	}
	if job.Verb == protocol.VerbDev {
		return p.dev(ctx, job, emit)
	}
	req := protocol.BuildRequest{}
	if job.Request.Build != nil {
		req = *job.Request.Build
	}
	if len(req.Undo) > 0 {
		defer func() { p.settleEdits(job.Dir, req.Undo, err == nil && out.Status == protocol.JobSucceeded, emit) }()
	}
	if check, ok := p.formatsFirst(ctx, job, &req); ok {
		// The guard lanes read the tree as the formatter leaves it: [format] enforce formats first
		// (under CI, and at a release's checkout, it only checks), as the rules' sizes and spellings
		// are of formatted code.
		freq := req
		freq.Check, freq.Guard, freq.Members = check, nil, nil
		emit = saidOnce(emit)
		out, err := p.runVerb(ctx, job, "format", freq, emit)
		return afterFormat(check, out, err, func() (protocol.JobOutcome, error) { return p.runVerb(ctx, job, job.Verb, req, emit) })
	}
	return p.runVerb(ctx, job, job.Verb, req, emit)
}

// saidOnce is emit, a diagnostic about the lock said once however many passes of the job meet it.
func saidOnce(emit func(protocol.JobEvent)) func(protocol.JobEvent) {
	var said sync.Map
	return func(e protocol.JobEvent) {
		if d, ok := e.(*protocol.DiagnosticEvent); ok && d.Diagnostic.Code == LockCode {
			if _, again := said.LoadOrStore(d.Diagnostic.Message, true); again {
				return
			}
		}
		emit(e)
	}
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
// is the outcome's Network, and a host that rate-limited this machine is said once, as a network
// note the run record keeps (a person's terminal shows it when the run failed): a measurement then
// tells the job's own time from waiting on a registry.
func (p *Pipeline) runVerb(ctx context.Context, job *daemon.Job, verb string, req protocol.BuildRequest, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
	if p.net == nil {
		return p.runOrBuild(ctx, job, verb, req, emit)
	}
	mark := p.net.mark()
	out, err := p.runOrBuild(ctx, job, verb, req, emit)
	traffic := p.net.since(mark)
	for _, n := range networkNotes(traffic) {
		emit(n)
	}
	out.Network = append(out.Network, traffic...)
	return out, err
}

// runOrBuild is runVerbOnce, and a release's install where a member's pack installs nothing: those
// members are built and tested first, since the install would not touch them, then the rest is
// installed, if there is any. A release is never cut of what was neither built nor tested.
func (p *Pipeline) runOrBuild(ctx context.Context, job *daemon.Job, verb string, req protocol.BuildRequest, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
	out, err := p.runVerbOnce(ctx, job, verb, req, false, emit)
	var first *buildFirst
	if !errors.As(err, &first) {
		return out, err
	}
	emit(&protocol.Note{Text: first.Error()})
	breq := req
	if !first.all {
		breq.Members = first.members
	}
	out, err = p.runVerbOnce(ctx, job, "build", breq, false, emit)
	if err != nil || out.Status != protocol.JobSucceeded || first.all {
		return out, err
	}
	return p.runVerbOnce(ctx, job, verb, req, true, emit)
}

// networkNotes are trafficNotes as the job's network notes.
func networkNotes(ts []protocol.HostTraffic) []*protocol.Note {
	var out []*protocol.Note
	for _, line := range trafficNotes(ts) {
		out = append(out, &protocol.Note{Text: line, Kind: protocol.NoteNetwork})
	}
	return out
}

// lockNote says the lock was written, or (wrote false) that it was up to date, or that there is
// none and nothing to write in one (exists false: the packs planned lock nothing in it). Under jk
// lock it is the verb's answer (a result note, which a person's terminal shows); a lock another verb wrote on
// its way is operational, for agents and -v.
func lockNote(verb string, wrote, exists bool) *protocol.Note {
	n := &protocol.Note{Text: workspace.LockName + " is up to date"}
	switch {
	case wrote:
		n.Text = "wrote " + workspace.LockName
	case !exists:
		n.Text = "nothing for " + workspace.LockName + ": these members' own tools lock their packages"
	}
	if verb == "lock" {
		n.Kind = protocol.NoteResult
	}
	return n
}

// runVerbOnce is runVerb's work; built says a release has built the members its install leaves out
// (else the error is a buildFirst naming them).
func (p *Pipeline) runVerbOnce(ctx context.Context, job *daemon.Job, verb string, req protocol.BuildRequest, built bool, emit func(protocol.JobEvent)) (out protocol.JobOutcome, err error) {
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
	// From here to its turn the job may be joined: what it read above it reads again then. Not a guard:
	// whether it formats first is decided from the manifest already (formatsFirst).
	if job.Verb != "guard" {
		job.Waits()
	}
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
	for {
		if err := e.run.Lock(ctx, func(s string) { emit(&protocol.Note{Text: s}) }); err != nil {
			return protocol.JobOutcome{}, err
		}
		job.Begin()
		// The workspace as it is now: a manifest may have been edited while the job waited.
		again, l, err := p.workspace(job.Dir)
		if err != nil {
			e.run.Unlock()
			return configFailure(emit, err), nil
		}
		loc = l
		if again == e {
			break
		}
		e.run.Unlock() // the directory is another workspace's now
		e = again
	}
	defer e.run.Unlock()
	p.probeWindows(workspace.OutputDir(p.cfg.Home, loc.Root), filepath.Join(p.cfg.Home, "cache"))
	// Every job, not only the first: a clean may have taken the output tree's ignore file with it.
	if err := workspace.NoteOutputDir(p.cfg.Home, loc.Root); err != nil {
		p.log.Warn("cannot mark the output tree", "workspace", loc.Root, "err", err)
	}
	w, mgr := e.current()
	for _, f := range w.Foreign {
		emit(&protocol.DiagnosticEvent{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: CodeForeignManifest, Message: f.String()}})
	}
	env := newJobEnv(maps.Clone(job.Request.Env), p.cfg.Env())
	// What is held secret grows with what the job knows of its workspace, before a pack is asked
	// about it: the masks, the planning answers and the runs, the early ones too, share the set.
	held := pack.SecretsOf(ctx)
	held.Add(p.declaredSecrets(w, job.Given, env.lookup))

	if req.Profile != "" {
		if w.Manifest == nil {
			return configFailure(emit, fmt.Errorf("profile %q: the workspace root has no %s to declare it", req.Profile, workspace.ManifestName)), nil
		}
		if _, err := w.Manifest.Profile(req.Profile); err != nil {
			return configFailure(emit, err), nil
		}
	}
	var asked *askedTests // the caller's own test selection, before the quarantine's and -m's containers
	if runsTests(verb, &req) {
		asked = askedOf(req.Tests)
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
	picked, restrict, err := selectMembers(w, loc, req.Members)
	if err != nil {
		return configFailure(emit, err), nil
	}
	freshen := req.FreshenLock || len(req.Update) > 0
	// jk lock with no -m is about the workspace's one lock, wherever it is run: every member's rows
	// are in it, and one written over a lock that cannot be used must hold them all. A lock job after
	// an edit or a release's (no Relock) keeps the scope of where it runs.
	wholeLock := verb == "lock" && req.Relock && !freshen && len(req.Members) == 0
	if wholeLock {
		picked = w.IDs()
	}
	var moving []string // the members a freshened lock moves, with those they depend on; none: every one
	if freshen {
		moving = movingOf(w, picked)
	}
	if verb == "lock" {
		reached := req.LockMembers
		if len(moving) > 0 {
			// What uses a member that moves is locked beside it, as it is, for its pack to say what
			// stays behind.
			var uses memberUses
			var unread []unreadMember
			w, uses, unread = p.readMembers(pack.WithJobEnv(ctx, job.Request.Env), e, func(w *workspace.Workspace) {
				held.Add(p.declaredSecrets(w, job.Given, env.lookup))
			})
			moved := uses.closure(moving...)
			reached = append(slices.Clone(reached), usersToLock(uses, moved, unread)...)
			for _, d := range notLocked(uses, unread, slices.Concat(moved, reached)) {
				emit(&protocol.DiagnosticEvent{Diagnostic: d})
			}
		}
		for _, id := range reached {
			if w.Member(id) == nil {
				return configFailure(emit, fmt.Errorf("no member %s", id)), nil
			}
			if !slices.Contains(picked, id) {
				picked = append(picked, id)
			}
		}
	}
	ids := withIncluded(w, w.Graph().Closure(picked))
	var want []string // the members whose actions the plan keeps, with what they consume
	if req.MembersOnly && len(req.Members) > 0 {
		want = picked
	}
	wanted := func() []string { return wantOwn(w, ids, want) }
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
	var v releasetree.Verdict
	effect := effectOf(verb)
	sealed := false // at a release's checkout: nothing is written into the tree by itself
	if verb != "lock" {
		v = releaseVerdict(ctx, w, verb, req.Cut)
		sealed = v.Release && v.Checkout != ""
		req.Release = v.Release
		if verb == "publish" {
			if why := v.PublishRefusal(ctx); why != "" {
				return configFailure(emit, errors.New(why)), nil
			}
		}
	}

	env = env.withoutSecrets(verb)
	r := newRun(p, job, w, emit)
	planStart := time.Now()
	bind := &binder{p: p, offline: req.Offline, requests: requests, on: func(s string) { emit(&protocol.Note{Text: s}) }, jobEnv: job.Request.Env}
	frozen := p.FormFrozen(job.Request.Env)
	// Git is asked once a job, and only by one at a release's checkout, whatever the rounds of its
	// plan (lockState.fault).
	atHead := sync.OnceValue(func() error {
		return releasetree.Committed(ctx, filepath.Join(w.Root, workspace.LockName))
	})
	readLock := func() (*lockState, map[string]json.RawMessage, map[string]string) {
		ls, locks, modes := readLockState(p.cfg.Home, w, freshen, frozen)
		ls.ci, ls.asked = p.ciName(job.Request.Env), freshen
		ls.atHead, ls.tag, ls.verb, ls.cut = atHead, v.Tag, verb, req.Cut
		ls.sealed = sealed
		ls.explicit = verb == "lock" // jk lock, jk update: the write is the command's purpose
		return ls, locks, modes
	}
	ls, locks, modes := readLock()
	// However the job ends, its outcome names what it wrote in the project.
	defer func() { out.Wrote = ls.wrote }()
	if err := ls.refusal(p.cfg.Version); err != nil {
		return configFailure(emit, err), nil
	}
	if n := ls.absentNote(); n != "" {
		emit(&protocol.Note{Text: n})
	}
	if n, notice := ls.wiringNote(w.Root); notice {
		r.diagnostic("", "", protocol.Diagnostic{Severity: p.offNotice(w.Root), Code: FormCode, Message: n})
	} else if n != "" {
		emit(&protocol.Note{Text: n})
	}
	ls.replace = verb == "lock"
	// jk release's own jobs (Cut), with no commit whose lock they are held to (held): the relock that
	// ends the release would refuse only once it is out.
	cut := req.Cut && effect != takesBack && v.Checkout == ""
	if verb == "lock" && !wholeLock || cut {
		if err := ls.unusable(); err != nil {
			return configFailure(emit, err), nil
		}
	}
	if d := ls.brokenWarning(); d != nil {
		r.diagnostic("", "", *d)
	}
	if verb == "lock" {
		relock(modes)
	}
	if ls.lock != nil {
		bind.pins = ls.lock.Toolchains
	}
	procs := newProcGroup()
	job.SetControl(procs.control)
	defer job.SetControl(nil)
	fetcher := &packageFetcher{p: p, offline: req.Offline, logins: p.loginsOf(mgr)}
	// A member's compiles may run while the rest of the resolve downloads (pack.Early): on this
	// job's scheduler, leases and context; the plan's own schedule takes them over.
	var early *pack.Early
	if p.runsEarly(req) {
		early = mgr.NewEarly(pack.WithJobEnv(ctx, env.vars), pack.EarlyOptions{
			Options: pack.RunOptions{Cache: jobCacheOf(ctx), LookupEnv: env.lookup, Env: env.environ(), Secrets: held, Force: req.Force, Packages: fetcher, OnProcess: procs.add},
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
	// settle writes the lock of a plan this job may write one of, and says so.
	settle := func(plan *pack.Plan) (bool, error) {
		// The project's form is not moved by a job at a release's checkout, whatever its verb, nor by one
		// that uploads: the lock's form line and the wiring would differ from the commit, and the publish
		// after a build or a dry run be refused for it. The next job off the release moves it. A lock of a
		// form jk does not read as it is has to be written anew for an upload that writes one.
		move := !sealed && (!ls.ships || ls.stale)
		return p.settleLock(ctx, w.Root, ls, plan, move, func(d protocol.Diagnostic) { r.diagnostic("", "", d) },
			func() { emit(lockNote(verb, true, true)) })
	}
	releases := v.Checkout != "" && effect != takesBack
	var plan *pack.Plan
	var imgs *images // a jk image job's
	if verb == "image" {
		imgs = p.newImages(ctx, w, mgr, req, picked, env.vars)
		more, err := imgs.takes() // what goes into an image is built with it
		if err != nil {
			return configFailure(emit, err), nil
		}
		if ids = w.Graph().Closure(append(slices.Clone(ids), more...)); len(more) > 0 {
			if members, bind.requests, err = packMembers(w, ids, func(protocol.JobEvent) {}); err != nil {
				return configFailure(emit, err), nil
			}
		}
	}
	for round := 0; ; round++ {
		// jk lock -F asks every pack again: no resolution is answered from the plan cache.
		var planner pack.ImagePlanner
		if imgs != nil {
			imgs.w = w
			planner = imgs
		}
		plan, err = mgr.Plan(ctx, pack.PlanRequest{Verb: verb, Images: planner, Members: members, Request: &req, Bind: bind,
			Locks: locks, ResolveModes: modes, Update: req.Update, Moving: moving, Env: env.vars, Offline: req.Offline, ResolveOnly: verb == "lock",
			Repair:  wholeLock,
			NoCache: verb == "lock" && req.Force, Early: early, Want: wanted()})
		if err == nil && round <= 8 && bind.takeNeeds(plan) {
			continue
		}
		if err == nil && round <= 8 && bind.fetchStaged(plan) {
			// The plan runs a stage whose toolchain role nothing installed satisfied (the
			// tests' own JDK): plan again with it downloaded and bound.
			continue
		}
		if err == nil && round <= 8 {
			// A planned action takes in what a member nobody selected builds: plan again with it, for
			// that output alone (its tests and checks are not what was asked for).
			more, err2 := builtOutside(ctx, mgr, w, plan)
			if err2 != nil {
				return protocol.JobOutcome{}, err2
			}
			if len(more) > 0 {
				if want = wanted(); len(want) == 0 {
					want = ids
				}
				ids = w.Graph().Closure(append(slices.Clone(ids), more...))
				if members, bind.requests, err2 = packMembers(w, ids, func(protocol.JobEvent) {}); err2 != nil {
					return configFailure(emit, err2), nil
				}
				continue
			}
		}
		if err == nil {
			// A release is made only from the lock its commit holds (lockState.held). A verb that
			// makes none for others (jk test at the tag) runs all the same, planned again as a
			// snapshot, so what it packages on the way carries no release's name.
			ls.release = releases && req.Release
			if ls.release && effect == checksOnly && !req.Cut {
				if f := ls.fault(plan); f.state != "" {
					if verb == job.Verb { // the format pass before a guard's rules leaves it to them
						r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: SnapshotCode,
							Message: ls.snapshotWarning(f, p.snapshotOf(w, members))})
					}
					ls.release, req.Release, v.Line = false, false, ""
					continue
				}
			}
		}
		var pe *pack.PlanError
		if err != nil && round <= 8 && errors.As(err, &pe) && len(pe.Includes) > 0 {
			// A member builds a project outside the workspace from source: include it, and plan
			// again with its members, the lock read for the workspace that holds them.
			srcs := &sourceFetch{lock: ls.lock, update: freshen, names: req.Update, held: pe.HeldIncludes,
				offline: req.Offline, env: env.environ(), note: func(s string) { emit(&protocol.Note{Text: s}) }, pinned: ls.sources,
				warn: func(s string) {
					r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "core:submodules", Message: s})
				}}
			w2, err2 := p.include(ctx, e, w, pe.Includes, srcs)
			if err2 == nil && w2 == w {
				// Included already, yet asked for again: the pack found none of its members.
				err2 = fmt.Errorf("%s is included already and a member asks for it again: its root is no member any pack reads", pe.Includes[0].Dir+pe.Includes[0].Git)
			}
			if err2 != nil {
				return configFailure(emit, err2), nil
			}
			w, r.w = w2, w2
			held.Add(p.declaredSecrets(w, job.Given, env.lookup))
			ids = withIncluded(w, ids)
			if members, bind.requests, err2 = packMembers(w, ids, func(protocol.JobEvent) {}); err2 != nil {
				return configFailure(emit, err2), nil
			}
			ls, locks, modes = readLock()
			ls.sources = srcs.pinned
			ls.replace = verb == "lock"
			if verb == "lock" {
				relock(modes)
			}
			if ls.lock != nil {
				bind.pins = ls.lock.Toolchains
			}
			continue
		}
		if err != nil && round <= 8 && errors.As(err, &pe) && pe.Planned != nil && bind.takeNeeds(pe.Planned) {
			// A pack's plan needs a toolchain only this verb does, and says as an error what is
			// wrong without it: bound, the error goes.
			continue
		}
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
	if v.Line != "" {
		emit(&protocol.Note{Text: v.Line})
	}
	if err != nil {
		// Nothing an early run made is the build's: they stop before the failure is said.
		early.Stop()
		if ctx.Err() != nil {
			return protocol.JobOutcome{Status: protocol.JobCancelled}, nil
		}
		var pe *pack.PlanError
		if errors.As(err, &pe) {
			for _, d := range pe.Diagnostics {
				r.diagnostic("", "", d.Diagnostic)
			}
			for _, prob := range pe.Problems {
				r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityError, Message: prob, Code: "core:plan"})
			}
			if pe.Resolved != nil && len(pe.Resolved.Locks) > 0 {
				// A pack made its lock and refuses to build from it here: the lock is written, for the
				// next run and for other machines, by a job that would have written it going on.
				ls.release = releases && req.Release
				ls.ships = ls.release || shipping(verb, pe.Resolved)
				if ls.held(pe.Resolved) == nil {
					_, _ = settle(pe.Resolved) // only jk lock, which plans nothing, fails for the lock
				}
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
	form := callform.MCP // how a refusal says the call to make: the asking channel's
	if job != nil && job.Request.Trigger == "cli" {
		form = callform.CLI
	}
	if msg := unappliedSelection(plan, req.Tests, form); msg != "" {
		r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityError, Message: msg, Code: "core:test-selection"})
		emit(&protocol.Phase{Phase: "plan", Status: "failed", Label: msg})
		return protocol.JobOutcome{Status: protocol.JobFailed, ExitCode: protocol.ExitConfig, Errors: r.errors}, nil
	}
	if runsTests(verb, &req) {
		if msg := uncovered(plan, req.Tests); msg != "" {
			r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityWarning, Message: msg, Code: "core:coverage"})
		}
	}
	if msg := unknownSuites(plan.UnknownSuites, plan.Suites, form); msg != "" && runsTests(verb, &req) {
		r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityError, Message: msg, Code: "core:test-selection"})
		emit(&protocol.Phase{Phase: "plan", Status: "failed", Label: msg})
		return protocol.JobOutcome{Status: protocol.JobFailed, ExitCode: protocol.ExitConfig, Errors: r.errors}, nil
	}
	if msg := unmatchedSelection(asked, plan.UnmatchedTests, form); msg != "" {
		r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityError, Message: msg, Code: "core:test-selection"})
		emit(&protocol.Phase{Phase: "plan", Status: "failed", Label: msg})
		return protocol.JobOutcome{Status: protocol.JobFailed, ExitCode: protocol.ExitConfig, Errors: r.errors}, nil
	}
	if delivers(verb) {
		why, left := undelivered(plan, verb, picked)
		if first := leftOut(why, left, picked); req.Cut && verb == "install" && !built && first != nil {
			early.Stop()
			return protocol.JobOutcome{}, first
		}
		if why != "" {
			early.Stop()
			r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityError, Message: why, Code: DeliverCode, Data: membersData(picked)})
			emit(&protocol.Phase{Phase: "plan", Status: "failed", Label: why})
			return protocol.JobOutcome{Status: protocol.JobFailed, ExitCode: protocol.ExitConfig, Errors: r.errors}, nil
		}
		for _, d := range left {
			r.diagnostic("", "", d)
		}
	}
	// A job that makes a release (uninstalling makes none) never does so from a lock its commit does
	// not hold, nor uploads on a CI from one that is not the file: it stops here, with nothing
	// scheduled and nothing written.
	ls.ships = ls.release || shipping(verb, plan)
	if err := ls.held(plan); err != nil && ls.ships {
		early.Stop()
		r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityError, Message: err.Error(), Code: LockCode})
		emit(&protocol.Phase{Phase: "plan", Status: "failed", Label: err.Error()})
		return protocol.JobOutcome{Status: protocol.JobFailed, ExitCode: protocol.ExitConfig, Errors: r.errors}, nil
	}
	wroteLock, err := settle(plan)
	if err != nil {
		r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityError, Message: err.Error(), Code: LockCode})
		emit(&protocol.Phase{Phase: "plan", Status: "failed", Label: workspace.LockName + " was not written"})
		return protocol.JobOutcome{Status: protocol.JobFailed, ExitCode: protocol.ExitConfig, Errors: r.errors}, nil
	}
	e.noteReports(plan)
	e.noteDependsOn(plan)
	if st := mgr.PlanCacheStats(); st.Entries > 0 {
		p.log.Info("plan cache", "reused", plan.Reused, "asked", plan.Asked, "entries", st.Entries, "bytes", st.Bytes, "loaded", st.Loaded)
	}
	if verb == "lock" {
		// jk lock: the members resolved and the lock written, nothing built.
		emit(&protocol.Phase{Phase: "plan", Status: "finished", Label: fmt.Sprintf("resolved %d members in %d ms", len(plan.Members), since(planStart))})
		if !wroteLock {
			emit(lockNote(verb, false, ls.exists))
		}
		return protocol.JobOutcome{Status: protocol.JobSucceeded}, nil
	}
	if imgs != nil {
		for _, l := range imgs.rode {
			emit(&protocol.Note{Text: l})
		}
	}
	for _, d := range p.unbuiltEmbeds(ctx, mgr, w, plan) {
		r.diagnostic("", "", d)
	}
	plan.TracePackages()
	phases.Mark("plan", planStart, "actions", len(plan.Actions), "reused", plan.Reused, "asked", plan.Asked, "planCacheEntries", mgr.PlanCacheStats().Entries)
	label := fmt.Sprintf("%s in %d ms", plural(len(plan.Actions), "action"), since(planStart))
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
	p.prefetchPackages(pack.WithJobEnv(ctx, env.vars), plan, fetcher)
	x := mgr.Executor(plan, pack.RunOptions{Sink: pack.EventSinkFunc(r.packEvent), Cache: jobCacheOf(ctx), LookupEnv: env.lookup, Env: env.environ(), Secrets: held, Publishing: publishes(verb), Force: req.Force, Offline: req.Offline,
		Packages: fetcher, OnProcess: procs.add,
		Quarantined: r.quarantineHolds(w.Root, held), RerunTests: req.RerunTests, Early: early, TestTimes: p.testTimes(w.Root), ContainerTimes: p.containerTimes(w.Root),
		GraphReports: job.Request.Trigger == protocol.TriggerJkd,
		// A submitter that streams only failed cases needs no replayed passing case: the
		// containers carry the counts, the restored report each case.
		ReplayCounts: job.Request.FailedCasesOnly})
	mode := schedMode(req)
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
	e.noteReportKeys(plan, x.Key)
	if !sealed { // the quarantine is a file of the tree; the marks are the journal's, and count
		r.quarantineFlaky(w, p.journal, x.Reruns(), held, time.Now())
	}
	out = r.outcome(ctx, res)
	left := callform.SuitesLeft(out.SuitesLeft, callform.CLI, true)
	if out.Status == protocol.JobSucceeded && asked != nil && !r.ranTests() {
		msg := noTestRan(asked, r.skippedFor())
		if left != "" {
			msg += "; " + callform.SuitesLeft(out.SuitesLeft, form, false)
		}
		r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityError, Message: msg, Code: "core:test-selection"})
		out.Status, out.ExitCode, out.Errors, out.Noop = protocol.JobFailed, protocol.ExitConfig, r.errorCount(), ""
	}
	if left != "" && (verb == "test" || verb == "build") && out.Status != protocol.JobCancelled {
		emit(&protocol.Note{Kind: protocol.NoteResult, Text: left})
	}
	if imgs != nil && out.Status == protocol.JobSucceeded {
		imgs.say(x.Outputs, r)
	}
	if verb == "run" && out.Status == protocol.JobSucceeded {
		cmd, err := program(plan, restrict, x.Outputs, func(token string) string {
			h, _ := p.resolveToolchain(ctx, token)
			return h
		}, p.noProgram)
		if err != nil {
			r.diagnostic("", "", protocol.Diagnostic{Severity: protocol.SeverityError, Message: err.Error(), Code: "core:run"})
			return protocol.JobOutcome{Status: protocol.JobFailed, ExitCode: protocol.ExitConfig, Errors: r.errors,
				BuildNumber: out.BuildNumber, DurationMs: out.DurationMs, DetailsPath: out.DetailsPath, ResultsPath: out.ResultsPath}, nil
		}
		out.Run = cmd
	}
	return out, nil
}

// movingOf is the members an update of picked moves, picked and what they depend on, or none where
// picked is the whole workspace: every member then moves, those it includes too.
func movingOf(w *workspace.Workspace, picked []string) []string {
	for _, id := range w.IDs() {
		if !slices.Contains(picked, id) {
			return w.Graph().Closure(picked)
		}
	}
	return nil
}

// withIncluded is ids and every member w included from outside it (workspace.Include): a project
// is included only because a member builds it from source, and the plan reads and resolves it
// with them. What of it runs is what a member consumes (wantOwn).
func withIncluded(w *workspace.Workspace, ids []string) []string {
	out := slices.Clone(ids)
	for _, id := range w.IncludedIDs() {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// wantOwn is the plan's Want: want when the request narrowed it, else, when the plan holds
// included members, every planned member of the workspace's own, so an included project builds
// only what they consume (its compile and jar, never its tests); nil (everything) otherwise.
func wantOwn(w *workspace.Workspace, ids, want []string) []string {
	if len(want) > 0 || len(w.IncludedIDs()) == 0 {
		return want
	}
	var own []string
	for _, id := range ids {
		if !workspace.IsIncluded(id) {
			own = append(own, id)
		}
	}
	return own
}

// include is w with incs included (workspace.Include). An include from a git repository is
// fetched first, at the commit src's lock pins (or its reference names now, pinned for the lock
// this job writes). The projects on disk stay included in e's workspace while e still holds w, so
// the next job starts with them; those from git repositories are included anew by every job,
// which so reads the lock's pin (moved by jk update, or by a hand) each time.
func (p *Pipeline) include(ctx context.Context, e *wsEntry, w *workspace.Workspace, incs []protocol.Include, src *sourceFetch) (*workspace.Workspace, error) {
	opts := workspace.LoadOptions{Claims: p.claims, NativeMembers: p.nativeMembers}
	var onDisk []protocol.Include
	for _, in := range incs {
		if in.Git == "" {
			onDisk = append(onDisk, in)
		}
	}
	keep := w
	if len(onDisk) > 0 {
		var err error
		if keep, err = w.Include(onDisk, opts); err != nil {
			return nil, err
		}
		e.mu.Lock()
		if e.w == w {
			e.w = keep
		}
		e.mu.Unlock()
	}
	if len(onDisk) == len(incs) {
		return keep, nil
	}
	fetched, err := src.fetch(ctx, p.gitStore(), incs)
	if err != nil {
		return nil, err
	}
	return keep.Include(fetched, opts)
}

// probeWindows learns, off the job's path, the racy window of the file systems of the workspace's
// output directory (where its outputs are written, and on most machines its sources) and of jkd's
// cache, once per device (fstamp.Probe): until it lands, a stamp keeps the 2 s window. A directory
// that is not there yet (no build has written outputs) is probed by a later job. A probe writes a
// scratch file in the directory: Close waits for it.
func (p *Pipeline) probeWindows(dirs ...string) {
	for _, d := range dirs {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			p.goBackground(func() { fstamp.Probe(d) })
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
			// The verb asked for a member it does not build: a warning at the job's level (the
			// member never starts), with what to write.
			emit(&protocol.DiagnosticEvent{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "core:unclaimed",
				Message: fmt.Sprintf("member %s: no pack claims it, so it is not built (pack = \"<id>\" in its %s names one)", id, workspace.ManifestName)}})
			continue
		}
		mr, err := w.MemberRead(id, m.Primary)
		if err != nil {
			return nil, nil, err
		}
		var uses []string
		for _, u := range m.Uses {
			uses = append(uses, u.Member)
		}
		members = append(members, pack.Member{ID: id, Dir: m.Dir, Pack: m.Primary, Uses: uses, Tables: mr.Tables, RootTables: mr.RootTables, NativeFiles: mr.NativeFiles,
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
// CodeForeignManifest is the warning that a workspace file above the project belongs to another user
// and was left aside.
const CodeForeignManifest = "core:foreign-manifest"

func configFailure(emit func(protocol.JobEvent), err error) protocol.JobOutcome {
	d := protocol.Diagnostic{Severity: protocol.SeverityError, Message: err.Error(), Code: "core:config"}
	var fe formRefusal
	if errors.As(err, &fe) {
		d.Code = FormCode
	}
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
// result is the selected members; the graph's Closure adds their dependencies.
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
	return picked, restrict, nil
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
func unappliedSelection(plan *pack.Plan, sel *protocol.TestSelection, form callform.Form) string {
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
	suites := false // a pack does not apply the suites asked for
	for _, pk := range slices.Sorted(maps.Keys(testing)) {
		var missing []string
		for _, part := range parts {
			if !slices.Contains(plan.AppliedTests[pk], part) {
				missing = append(missing, part)
				suites = suites || part == protocol.TestSelectionSuites
			}
		}
		if len(missing) > 0 {
			lines = append(lines, fmt.Sprintf("pack %s does not apply the test selection's %s", pk, strings.Join(missing, ", ")))
		}
	}
	if len(lines) == 0 {
		return ""
	}
	msg := strings.Join(lines, "; ") + ": nothing was run, since every test would run instead of the ones asked for"
	if suites {
		msg += suiteHints(sel.Suites, form)
	}
	return msg
}

// uncovered says which members' tests run without the coverage asked for, since their pack
// measures none ("" for none): their tests answer all the same, so the job goes on.
func uncovered(plan *pack.Plan, sel *protocol.TestSelection) string {
	if sel == nil || !sel.Coverage {
		return ""
	}
	members := map[string][]string{}
	for _, a := range plan.Actions {
		if a.Tests != nil && !slices.Contains(plan.AppliedTests[a.Pack], protocol.TestSelectionCoverage) && !slices.Contains(members[a.Pack], a.Member) {
			members[a.Pack] = append(members[a.Pack], a.Member)
		}
	}
	var lines []string
	for _, pk := range slices.Sorted(maps.Keys(members)) {
		ms := members[pk]
		slices.Sort(ms)
		lines = append(lines, fmt.Sprintf("--coverage does nothing for the tests of pack %s, which measures none (%s)", pk, someMembers(ms)))
	}
	return strings.Join(lines, "; ")
}

// snapshotOf is the version the packs of members give a snapshot of w's declared version
// (pack.Descriptor.SnapshotSuffix), or "a snapshot of <version>" where none says.
func (p *Pipeline) snapshotOf(w *workspace.Workspace, members []pack.Member) string {
	version := w.Manifest.Version // a release's checkout: the manifest declares one
	for _, d := range p.disk {
		if d.SnapshotSuffix != "" && slices.ContainsFunc(members, func(m pack.Member) bool { return m.Pack == d.Pack }) {
			return strings.TrimSuffix(version, d.SnapshotSuffix) + d.SnapshotSuffix
		}
	}
	return "a snapshot of " + version
}

// AtRelease reports whether dir is in a release's checkout, whose tree nothing jk does by itself may
// change: a publish from it would be refused as a snapshot.
func (p *Pipeline) AtRelease(ctx context.Context, dir string) bool {
	e, _, err := p.workspace(dir)
	if err != nil {
		return false
	}
	w, _ := e.current()
	return atRelease(ctx, w)
}

func atRelease(ctx context.Context, w *workspace.Workspace) bool {
	v := releaseVerdict(ctx, w, "build", false)
	return v.Release && v.Checkout != ""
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

// schedMode is how a failure ends the job. By default it keeps going: one build reports every
// failure that does not depend on another, so an agent or a person fixes them in one pass instead
// of one build each, and a step that needs a failed one is not run (said so, with why). Failing
// fast is asked for.
func schedMode(req protocol.BuildRequest) sched.Mode {
	if req.FailFast {
		return sched.FailFast
	}
	return sched.KeepGoing
}

// testTimes and containerTimes are the executor's TestTimes and ContainerTimes over the
// workspace's test history: what a case cut as hung took before, and what a test action's
// containers took, from which its pack bounds a hung test. Nil without a journal.
func (p *Pipeline) testTimes(root string) func(member string, tests []protocol.TestID) [][]int64 {
	if p.journal == nil {
		return nil
	}
	return func(member string, tests []protocol.TestID) [][]int64 {
		return p.journal.TestDurations(root, member, tests)
	}
}

func (p *Pipeline) containerTimes(root string) func(member string) map[string]protocol.ContainerTimes {
	if p.journal == nil {
		return nil
	}
	return func(member string) map[string]protocol.ContainerTimes {
		return p.journal.ContainerTimes(root, member)
	}
}
