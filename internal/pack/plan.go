package pack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/phases"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
)

// Member is one workspace member to plan, as workspace discovery found it.
type Member struct {
	// ID is the member's workspace-relative directory with forward slashes; "." for the root.
	ID string
	// Dir is its absolute directory.
	Dir string
	// Pack is the pack that owns it.
	Pack string
	// Tables are the jk.toml tables the pack reads (parsed by jkd), as one JSON object.
	Tables json.RawMessage
	// RootTables are the same tables of the workspace root's jk.toml, for inheritance.
	RootTables json.RawMessage
	// NativeFiles are the member's native files the pack recognises, relative to Dir.
	NativeFiles []string
	// Name, Version and Description are the member's core manifest fields (member/read).
	Name, Version, Description string
	// Workspace is every member of the workspace (member/read), for packs that name siblings.
	Workspace []protocol.WorkspaceMember
	// Uses are the members its manifest's [uses] names.
	Uses []string
}

// ToolchainBinder pins a member's toolchain requests to installed toolchains, typically by asking
// the pack (toolchain/select through h.Call) and installing what it names.
type ToolchainBinder interface {
	Bind(ctx context.Context, h *Host, member string, reqs []protocol.ToolchainRequest) ([]protocol.BoundToolchain, error)
}

// PlanRequest is one plan across members of any packs.
type PlanRequest struct {
	Verb    string
	Members []Member
	Request *protocol.BuildRequest
	// ResolveMode is deps/resolve's mode: frozen (default), lock or update; Update names the
	// packages an update moves. ResolveModes overrides it per pack.
	ResolveMode  string
	ResolveModes map[string]string
	Update       []string
	// Moving are the members whose packages an update moves, with those they depend on; the others
	// keep what the lock holds (ResolveParams.Hold). Empty moves every member's.
	Moving []string
	// Repair lets a pack write a lock section it cannot use again (protocol.ResolveParams.Repair).
	Repair bool
	// Locks are each pack's stored lock section, handed back to it unread.
	Locks map[string]json.RawMessage
	// ReadOnly stops after member/read: the plan holds the members as their packs read them.
	ReadOnly bool
	// ResolveOnly stops after deps/resolve: the plan holds the members, their resolution's lock
	// sections and diagnostics, and no action (the lock verb).
	ResolveOnly bool
	// NoCache answers nothing from the plan cache: every host is asked (and the answers kept).
	NoCache bool
	// Bind, when set, binds each member's toolchain requests; a ResolveOnly plan binds them only
	// with BindResolved.
	Bind         ToolchainBinder
	BindResolved bool
	// OnEvent, when set, hears the pack/event notifications of the plan's streaming requests.
	OnEvent func(pack string, ev protocol.PackEventParams)
	// Offline is the job's --offline (as is Request.Offline): deps/resolve is told not to reach the network.
	Offline bool
	// Env is the job's environment; each pack's plan/actions gets the part its descriptor's
	// planEnv names.
	Env map[string]string
	// Early, when set, runs a pack's early actions while its resolve still runs: only for a
	// lock-mode resolve online, of a plan that goes on to actions, by a pack that declares early
	// step kinds. The caller seals it (Wait) before running the plan, or Stops it when Plan fails.
	Early *Early
	// Want, when set, keeps of the planned actions only these members' and those they consume
	// (BuildRequest.MembersOnly): the other members are planned for what the wanted ones read.
	Want []string
	// Images, for a verb that makes container images, says each member's [image] settings and turns
	// the images the packs plan into steps of jkd's own.
	Images ImagePlanner
}

// Plan is the joined action graph of every member's pack.
type Plan struct {
	Graph   *sched.Graph
	Actions map[string]*PlannedAction
	Members map[string]PlannedMember
	// Locks and Changes are what each resolving pack answered: its new lock section, for jkd to
	// store, and what moved.
	Locks       map[string]json.RawMessage
	Changes     map[string][]protocol.LockChange
	Diagnostics []PackDiagnostic
	// Reused and Asked count the planning answers taken from the plan cache and those a host gave.
	Reused, Asked int
	// AppliedTests is, per pack, the parts of the request's test selection its plan honoured.
	AppliedTests map[string][]string
	// UnmatchedTests are the request's test containers every plan/actions call said name no
	// test of its members (PlanResult.UnmatchedTests): a call that cannot tell lists none, so a
	// container one pack might hold is never among them.
	UnmatchedTests []string
	// UnknownSuites are the request's suites every plan/actions call said no member of its has
	// (PlanResult.UnknownSuites), as UnmatchedTests are; Suites every suite the calls said their
	// members have, sorted.
	UnknownSuites, Suites []string
	// Needs are the toolchains the packs' plans found they need and were not given
	// (PlanResult.Needs): a caller that can bind them plans again.
	Needs []Need
	// Packages is, per pack, what its deps/resolve answered, in its order.
	Packages map[string][]protocol.ResolvedPackage
	// Images are the container images the packs planned, as they planned them.
	Images []protocol.ImagePlan
	root   string // the workspace's
	// session holds the calls the plan answered from the plan cache, for Prime.
	session *planSession
}

// Need is a pack's PlanResult.Needs entry.
type Need struct {
	Pack string
	protocol.ToolchainNeed
}

// PlannedMember is a member and what its pack read of it.
type PlannedMember struct {
	Member
	Read      protocol.MemberReadResult
	Toolchain []protocol.BoundToolchain
}

// PlannedAction is a validated action as the graph carries it in Node.Data.
type PlannedAction struct {
	protocol.Action
	Pack string
	// Dir is the member's directory; OutDir its output directory; Root the workspace root.
	Dir, OutDir, Root string
	packages          map[string]protocol.ResolvedPackage
	// skip holds the absolute paths of the plan's in-tree outputs and jkd's output root, which no
	// glob walks.
	skip map[string]bool
	// Core runs the action in jkd itself, in place of Run: a step jkd plans (images.go).
	Core func(ctx context.Context, r *CoreRun) error `json:"-"`
}

// PackDiagnostic is a diagnostic a pack reported while reading, resolving or planning.
type PackDiagnostic struct {
	Pack string
	// Member is the member read when it was reported, "" outside member/read.
	Member string
	// Phase is where it was reported: PhaseRead (member/read), PhaseResolve (deps/resolve) or
	// PhasePlan (plan/actions).
	Phase string
	protocol.Diagnostic
}

// Phases of a plan, as PackDiagnostic.Phase names them.
const (
	PhaseRead    = "read"
	PhaseResolve = "resolve"
	PhasePlan    = "plan"
)

// PlanError is a plan refused for the pack diagnostics of error severity it holds, or for
// actions that do not validate.
type PlanError struct {
	Problems    []string
	Diagnostics []PackDiagnostic
	// Missing are members a planned member depends on (by its pack's member/read) that the
	// request did not include; a caller may plan again with them added.
	Missing []string
	// Includes are projects outside the workspace that planned members build from source
	// (member/read's includes) and the workspace does not hold yet: a caller includes them
	// (workspace.Include) and plans again with their members added. Planning stopped after the
	// reads.
	Includes []protocol.Include
	// HeldIncludes are the names of those only members ask for that an update does not move
	// (PlanRequest.Moving).
	HeldIncludes []string
	// Planned is the plan the packs answered when they planned actions but said an error (a
	// member's tests need a JDK nothing installed satisfies): a caller that can still bind what
	// the error is about (a toolchain role staged until its stage runs) reads which stages the
	// actions run and plans again. Nil when planning stopped before actions.
	Planned *Plan
	// Resolved is the members and their packs' lock sections when planning stopped only on what a pack
	// said of a resolution: a caller that writes the lock writes those (protocol.ResolveResult), though
	// it plans nothing from them. Nil when it stopped for anything else.
	Resolved *Plan
}

func (e *PlanError) Error() string {
	var parts []string
	for _, d := range e.Diagnostics {
		if d.Severity == protocol.SeverityError {
			parts = append(parts, d.Pack+": "+d.Message)
		}
	}
	parts = append(parts, e.Problems...)
	for _, in := range e.Includes {
		parts = append(parts, "a member builds "+in.Dir+" from source, which this request does not include")
	}
	return "plan: " + strings.Join(parts, "; ")
}

// readRounds numbers the passes over a workspace's members (MemberReadParams.Round).
var readRounds atomic.Int64

// Plan reads every member through its pack, resolves where a pack owns resolution, asks each
// pack to plan its members, validates the actions, and joins them into one graph. Packs whose
// members depend on another pack's members plan after them and are told those members' outputs
// (PlanParams.upstream).
func (m *Manager) Plan(ctx context.Context, req PlanRequest) (*Plan, error) {
	ctx = WithJobEnv(ctx, req.Env)
	if req.Offline {
		ctx = WithOffline(ctx)
	}
	bypass := m.cfg.NoPlanCache || req.NoCache
	plan, ps, err := m.planHeld(ctx, req, bypass)
	var stale *errStaleCache
	if errors.As(err, &stale) {
		bypass = true
		plan, ps, err = m.planHeld(ctx, req, bypass)
	}
	// A host that went away mid-plan (a crash, its runtime's death of memory) took what the plan
	// told it: the plan is made again from the start, once, on a fresh host (the next call starts
	// one). A host shared by every workspace of its identity may die of another workspace's work;
	// a second death planning the same request is this plan's, and the job's error.
	var he *HostError
	if errors.As(err, &he) && ctx.Err() == nil {
		m.logf("%v; planning again once on a fresh host", err)
		plan, ps, err = m.planHeld(ctx, req, bypass)
		if errors.As(err, &he) && ctx.Err() == nil {
			err = fmt.Errorf("%w (planned again on a fresh host, which went away too)", err)
		}
	}
	if plan != nil {
		plan.session = ps
	}
	return plan, err
}

// planHeld is one plan of req with the hosts it calls held until it ends (planHolds).
func (m *Manager) planHeld(ctx context.Context, req PlanRequest, bypass bool) (*Plan, *planSession, error) {
	ctx, end := HoldHosts(ctx)
	defer end()
	ps := &planSession{bypass: bypass, deferred: map[string][]deferredCall{}}
	plan, err := m.plan(ctx, req, ps)
	return plan, ps, err
}

// Prime replays to pack's host what the plan answered for it from the plan cache (its member
// reads, its resolution), so a method the plan did not make (ide/model, deps/tree) finds the
// host holding what a live plan would have left it. A replayed answer that differs from the
// cached one is ErrStalePlan: plan again with NoCache.
func (m *Manager) Prime(ctx context.Context, plan *Plan, pack string) error {
	if plan == nil || plan.session == nil {
		return nil
	}
	err := m.replayAll(ctx, plan.session, pack)
	var stale *errStaleCache
	if errors.As(err, &stale) {
		return fmt.Errorf("%w: %v", ErrStalePlan, err)
	}
	return err
}

// ErrStalePlan is a plan whose cached answers a host no longer gives (Prime).
var ErrStalePlan = errors.New("the plan's cached answers are stale")

// ReadMember is member/read for one member outside a plan (project/info), through the plan cache:
// a plan's answer for the same request is reused under the plan's own rule (the same request to a
// pack of the same identity, every input it depends on unmoved), so reading a member a build just
// planned starts no host. Otherwise the host is asked, and its answer kept as a plan's would be.
// The manager's offline setting is part of the request, as in a plan.
func (m *Manager) ReadMember(ctx context.Context, pack string, params protocol.MemberReadParams) (protocol.MemberReadResult, error) {
	var r protocol.MemberReadResult
	h, err := m.Host(pack)
	if err != nil {
		return r, err
	}
	params.Offline = params.Offline || m.cfg.Offline
	d, err := h.planDescriptor(ctx)
	if err != nil {
		return r, err
	}
	ident := ""
	if h.planCacheDecl(d) != nil {
		ident = m.packIdentity(h, d)
	}
	ps := &planSession{bypass: m.cfg.NoPlanCache, deferred: map[string][]deferredCall{}}
	_, err = m.planCall(ctx, ps, h, d, ident, "member/read", []string{params.Dir}, params, &r,
		true, func() bool { return true }, func(ctx context.Context) (err error) { r, err = h.ReadMember(ctx, params); return err },
		func() *protocol.PlanReads { return r.Reads })
	return r, err
}

func (m *Manager) plan(ctx context.Context, req PlanRequest, ps *planSession) (*Plan, error) {
	if len(req.Members) == 0 {
		return nil, errors.New("plan: no members")
	}
	m.loadDigests()
	if !filepath.IsAbs(m.cfg.OutputRoot) {
		return nil, errors.New("plan: the manager has no absolute output root (Config.OutputRoot or WorkspaceRoot)")
	}
	plan := &Plan{
		Actions: map[string]*PlannedAction{}, Members: map[string]PlannedMember{},
		Locks: map[string]json.RawMessage{}, Changes: map[string][]protocol.LockChange{}, root: m.cfg.WorkspaceRoot,
	}
	byPack := map[string][]string{}
	hosts := map[string]*Host{}
	descs := map[string]protocol.Descriptor{}
	idents := map[string]string{} // pack -> identity, for the plan cache
	for _, mem := range req.Members {
		if mem.ID == "" || strings.Contains(mem.ID, `\`) || !filepath.IsAbs(mem.Dir) {
			return nil, fmt.Errorf("plan: member %q: want a workspace-relative id and an absolute dir", mem.ID)
		}
		if _, dup := plan.Members[mem.ID]; dup {
			return nil, fmt.Errorf("plan: member %s listed twice", mem.ID)
		}
		h, err := m.Host(mem.Pack)
		if err != nil {
			return nil, fmt.Errorf("plan: member %s: %w", mem.ID, err)
		}
		if _, ok := descs[mem.Pack]; !ok {
			d, err := h.planDescriptor(ctx)
			if err != nil {
				return nil, err
			}
			hosts[mem.Pack], descs[mem.Pack] = h, d
			if h.planCacheDecl(d) != nil {
				idents[mem.Pack] = m.packIdentity(h, d)
				m.memo.mu.Lock()
				was := m.memo.idents[mem.Pack]
				m.memo.idents[mem.Pack] = idents[mem.Pack]
				m.memo.mu.Unlock()
				if planCacheDebug && was != "" && was != idents[mem.Pack] {
					runtime := h.runtime()
					debugCache("pack %s: its identity changed (the descriptor, its files or its runtime, now %q): no answer kept under the old one is reused", mem.Pack, runtime)
				}
			}
		}
		plan.Members[mem.ID] = PlannedMember{Member: mem}
		byPack[mem.Pack] = append(byPack[mem.Pack], mem.ID)
	}
	packs := slices.Sorted(maps.Keys(byPack))
	var problems []string
	diagOf := func(pack, phase, member string, ds []protocol.Diagnostic) {
		for _, d := range ds {
			plan.Diagnostics = appendNew(plan.Diagnostics, PackDiagnostic{Pack: pack, Member: member, Phase: phase, Diagnostic: d})
		}
	}
	diag := func(pack, phase string, ds []protocol.Diagnostic) { diagOf(pack, phase, "", ds) }
	tally := func(reused bool) {
		if reused {
			plan.Reused++
		} else {
			plan.Asked++
		}
	}

	// member/read
	round := "p" + strconv.FormatInt(readRounds.Add(1), 10)
	for _, mem := range req.Members {
		h := hosts[mem.Pack]
		params := protocol.MemberReadParams{
			Member: mem.ID, Dir: mem.Dir, Name: mem.Name, Version: mem.Version, Description: mem.Description,
			Tables: mem.Tables, RootTables: mem.RootTables, NativeFiles: mem.NativeFiles, Workspace: mem.Workspace,
			Offline: m.cfg.Offline || req.Offline || req.Request != nil && req.Request.Offline,
		}
		var r protocol.MemberReadResult
		reused, err := m.planCall(ctx, ps, h, descs[mem.Pack], idents[mem.Pack], "member/read", []string{mem.Dir}, params, &r,
			true, func() bool { return true }, func(ctx context.Context) (err error) {
				// Not in params, which key the kept answer: a round is this plan's alone.
				p := params
				p.Round = round
				r, err = h.ReadMember(ctx, p)
				return err
			}, func() *protocol.PlanReads { return r.Reads })
		if err != nil {
			return nil, err
		}
		tally(reused)
		diagOf(mem.Pack, PhaseRead, mem.ID, r.Diagnostics)
		pm := plan.Members[mem.ID]
		pm.Read = r
		plan.Members[mem.ID] = pm
	}
	moves := movingMembers(req.Moving, plan.Members)
	// A member builds a project outside the workspace from source: the caller includes it in the
	// workspace and plans again (the members read again list it, and name it in dependsOn).
	if incs := newIncludes(req.Members, plan.Members); len(incs) > 0 && !hasErrors(plan.Diagnostics) {
		return nil, &PlanError{Includes: incs, HeldIncludes: heldIncludes(incs, plan.Members, moves), Diagnostics: plan.Diagnostics}
	}
	// Projects built from source that depend on each other (one included project on another, or
	// on the member that includes it) are a cycle no build order breaks: refused naming it, before
	// anything resolves.
	if cyc := includedCycle(req.Members, plan.Members); cyc != nil {
		return nil, &PlanError{Diagnostics: plan.Diagnostics, Problems: []string{
			"projects built from source depend on each other in a cycle: " + strings.Join(cyc, " → ") +
				"; a project built from source cannot depend on one that builds it"}}
	}
	if req.ReadOnly {
		if hasErrors(plan.Diagnostics) {
			return nil, &PlanError{Diagnostics: plan.Diagnostics}
		}
		return plan, nil
	}
	var missing []string
	for _, id := range slices.Sorted(maps.Keys(plan.Members)) {
		for _, d := range plan.Members[id].Read.DependsOn {
			if _, ok := plan.Members[d]; !ok {
				problems = append(problems, fmt.Sprintf("member %s depends on %s, which is not in the plan", id, d))
				if !slices.Contains(missing, d) {
					missing = append(missing, d)
				}
			}
		}
	}

	// deps/resolve
	binds := newBindMemo(req.Bind, m.logf)
	resolved := map[string]map[string]protocol.ResolvedPackage{}
	frozen := map[string]bool{} // packs whose lock is the truth: their plans may be cached
	for _, p := range packs {
		resolved[p] = map[string]protocol.ResolvedPackage{}
		if descs[p].Resolution == "none" {
			frozen[p] = true
			continue
		}
		mode := req.ResolveMode
		if m := req.ResolveModes[p]; m != "" {
			mode = m
		}
		if mode == "" {
			mode = protocol.ResolveFrozen
		}
		params := protocol.ResolveParams{
			Mode: mode, Members: byPack[p], Workspace: workspaceOf(p, req.Members), Update: req.Update, Lock: req.Locks[p], Repair: req.Repair, Builds: !req.ResolveOnly, Offline: m.cfg.Offline || req.Offline || req.Request != nil && req.Request.Offline,
			Force: req.Request != nil && req.Request.Force && mode != protocol.ResolveFrozen,
		}
		if mode == protocol.ResolveUpdate {
			for _, id := range byPack[p] {
				if !moves(id) {
					params.Hold = append(params.Hold, id)
				}
			}
		}
		var r protocol.ResolveResult
		onEvent := packEvents(req.OnEvent, p)
		// Early runs: the pack keeps each member's early resolution and says so. Asked of a resolve
		// that may download (lock mode, online), never frozen, offline, update or a lock alone, and
		// only for a verb whose plan may hold an early kind; the flag is outside the plan cache's
		// key (params), which is the request's identity.
		early := req.Early != nil && !req.ResolveOnly && mode == protocol.ResolveLock && !params.Offline && earlyKinds(descs[p], req.Verb) != nil
		if early {
			c := &earlyCall{h: hosts[p], pack: p, desc: descs[p], members: map[string]PlannedMember{}, verb: req.Verb,
				request: req.Request, env: SelectEnv(descs[p].PlanEnv, req.Env), platform: m.cfg.Platform, binds: binds}
			for _, id := range byPack[p] {
				c.members[id] = plan.Members[id]
			}
			onEvent = req.Early.events(c, onEvent)
		}
		// A resolution may be reused when it moved nothing: frozen, or a lock-mode answer that kept
		// the lock it was given (a pack whose lock lives in a file it declares answers no section).
		moved := func() bool {
			return len(r.Changes) > 0 || len(r.Lock) > 0 && !sameAnswer(r.Lock, params.Lock)
		}
		reused, err := m.planCall(ctx, ps, hosts[p], descs[p], idents[p], "deps/resolve", memberDirs(plan.Members, byPack[p]), params, &r,
			mode != protocol.ResolveUpdate, func() bool {
				// A resolve that failed may do better when it asks again; one from the lock alone will not.
				return mode == protocol.ResolveFrozen || mode == protocol.ResolveLock && !moved() && !failed(r.Diagnostics)
			},
			func(ctx context.Context) (err error) {
				live := params
				live.Early = early && req.Early.open()
				if live.Early && phases.On() {
					phases.Mark("early.ask", time.Now(), "pack", p, "verb", req.Verb)
				}
				r, err = hosts[p].Resolve(ctx, live, onEvent)
				return err
			},
			func() *protocol.PlanReads { return r.Reads }, memberReads(plan.Members, byPack[p])...)
		if err != nil {
			return nil, err
		}
		tally(reused)
		frozen[p] = mode != protocol.ResolveUpdate && !moved()
		diag(p, PhaseResolve, r.Diagnostics)
		if len(r.Lock) > 0 {
			plan.Locks[p] = r.Lock
		}
		if len(r.Changes) > 0 {
			plan.Changes[p] = r.Changes
		}
		if plan.Packages == nil {
			plan.Packages = map[string][]protocol.ResolvedPackage{}
		}
		plan.Packages[p] = r.Packages
		for _, pkg := range r.Packages {
			resolved[p][pkg.Package+"@"+pkg.Version] = pkg
			resolved[p][pkg.Package] = pkg
		}
	}

	if req.ResolveOnly {
		if hasErrors(plan.Diagnostics) || len(problems) > 0 {
			return nil, &PlanError{Problems: problems, Diagnostics: plan.Diagnostics, Missing: missing}
		}
		// A resolution that asks for them (the IDE model) binds the toolchains too.
		if req.Bind != nil && req.BindResolved {
			for _, mem := range req.Members {
				pm := plan.Members[mem.ID]
				if len(pm.Read.Toolchains) == 0 {
					continue
				}
				b, err := req.Bind.Bind(ctx, hosts[mem.Pack], mem.ID, pm.Read.Toolchains)
				if err != nil {
					return nil, fmt.Errorf("plan: member %s: %w", mem.ID, err)
				}
				pm.Toolchain = b
				plan.Members[mem.ID] = pm
			}
		}
		return plan, nil
	}

	// toolchains
	var bound []protocol.BoundToolchain
	if req.Bind != nil {
		for _, mem := range req.Members {
			pm := plan.Members[mem.ID]
			if len(pm.Read.Toolchains) == 0 {
				continue
			}
			// An early plan of the member may have bound it already, or be binding it: once.
			b, err := binds.bind(ctx, hosts[mem.Pack], mem.ID, pm.Read.Toolchains)
			if err != nil {
				return nil, fmt.Errorf("plan: member %s: %w", mem.ID, err)
			}
			pm.Toolchain = b
			plan.Members[mem.ID] = pm
			bound = append(bound, b...)
		}
	}
	if hasErrors(plan.Diagnostics) || len(problems) > 0 {
		refused := &PlanError{Problems: problems, Diagnostics: plan.Diagnostics, Missing: missing}
		if len(problems) == 0 && !slices.ContainsFunc(plan.Diagnostics, func(d PackDiagnostic) bool {
			return d.Severity == protocol.SeverityError && d.Phase != PhaseResolve
		}) {
			refused.Resolved = plan
		}
		return nil, refused
	}

	// plan/actions, in rounds (planRounds): each call plans members whose other-pack dependencies
	// are planned, a pack's members together where the workspace lets them be.
	byMember := map[string][]*PlannedAction{}
	deps := map[string][]string{}
	for id, pm := range plan.Members {
		deps[id] = pm.Read.DependsOn
	}
	calls, left := planRounds(packs, byPack, deps)
	for i, c := range calls {
		p, ids := c.pack, c.members
		cand := map[string]bool{}
		for _, id := range ids {
			cand[id] = true
		}
		params := protocol.PlanParams{Verb: req.Verb, Request: req.Request, Platform: m.cfg.Platform,
			Env: SelectEnv(descs[p].PlanEnv, req.Env), Later: c.later}
		upSeen := map[string]bool{}
		for _, id := range ids {
			mi := protocol.PlanInput{Member: id, Dir: plan.Members[id].Dir}
			if req.Images != nil {
				set, err := req.Images.Settings(plan.Members[id])
				if err != nil {
					problems = append(problems, err.Error())
				}
				mi.Image = set
			}
			params.Members = append(params.Members, mi)
			for _, b := range bound {
				if b.Member == id {
					params.Toolchains = append(params.Toolchains, b)
				}
			}
			for _, d := range plan.Members[id].Read.DependsOn {
				if plan.Members[d].Pack == p || upSeen[d] {
					continue
				}
				upSeen[d] = true
				for _, a := range byMember[d] {
					for _, o := range a.Outputs {
						params.Upstream = append(params.Upstream, protocol.UpstreamOutput{Action: a.ID, Output: o.Name, Member: d})
					}
				}
			}
		}
		var r protocol.PlanResult
		reused, err := m.planCall(ctx, ps, hosts[p], descs[p], idents[p], "plan/actions", memberDirs(plan.Members, ids), params, &r,
			frozen[p], func() bool { return frozen[p] }, func(ctx context.Context) (err error) {
				r, err = hosts[p].PlanActions(ctx, params, packEvents(req.OnEvent, p))
				return err
			},
			func() *protocol.PlanReads { return r.Reads }, memberReads(plan.Members, ids)...)
		if err != nil {
			return nil, err
		}
		tally(reused)
		if plan.AppliedTests == nil {
			plan.AppliedTests = map[string][]string{}
		}
		plan.AppliedTests[p] = append(plan.AppliedTests[p], r.AppliedTests...)
		plan.UnmatchedTests = unmatchedTests(plan.UnmatchedTests, r.UnmatchedTests, i == 0)
		plan.UnknownSuites = unmatchedTests(plan.UnknownSuites, r.UnknownSuites, i == 0)
		for _, s := range r.Suites {
			if !slices.Contains(plan.Suites, s) {
				plan.Suites = append(plan.Suites, s)
			}
		}
		slices.Sort(plan.Suites)
		for _, n := range r.Needs {
			if cand[n.Member] && n.Request.Role != "" {
				plan.Needs = append(plan.Needs, Need{Pack: p, ToolchainNeed: n})
			}
		}
		diag(p, PhasePlan, r.Diagnostics)
		v := validator{pack: p, desc: descs[p], members: cand, known: plan.Actions, packages: resolved[p]}
		fresh := v.check(r.Actions)
		problems = append(problems, v.problems...)
		for _, a := range fresh {
			mem := plan.Members[a.Member]
			pa := &PlannedAction{Action: a, Pack: p, Dir: mem.Dir, OutDir: m.outDir(a.Member), Root: m.cfg.WorkspaceRoot, packages: resolved[p]}
			plan.Actions[a.ID] = pa
			byMember[a.Member] = append(byMember[a.Member], pa)
		}
		if req.Images != nil {
			iv := validator{pack: p, desc: descs[p], members: cand, known: plan.Actions, packages: resolved[p]}
			plan.Images = append(plan.Images, iv.images(r.Images)...)
			problems = append(problems, iv.problems...)
		}
	}
	if len(left) > 0 {
		problems = append(problems, "members depend on each other across packs in a cycle: "+strings.Join(left, ", "))
	}
	problems = append(problems, checkOverlaps(byMember)...)
	inTree, treeProblems := checkTreeOutputs(plan.Actions, m.cfg.OutputRoot)
	problems = append(problems, treeProblems...)
	if m.cfg.OutputRoot != "" {
		// jkd's output directory (no in-tree output may overlap it) holds every member's outputs,
		// the actions' state and the results file the journal rewrites after every run: a glob
		// over a member at the workspace root ("**") reading it keyed the action on the last
		// run's report, so it ran on every build.
		inTree[filepath.Clean(m.cfg.OutputRoot)] = true
	}
	for _, pa := range plan.Actions {
		pa.skip = inTree
	}
	if len(problems) == 0 {
		treeInputs(plan.Actions)
		if req.Images != nil && !hasErrors(plan.Diagnostics) {
			acts, refused := req.Images.Actions(ctx, plan)
			problems = append(problems, refused...)
			for _, pa := range acts {
				pa.skip = inTree
				plan.Actions[pa.ID] = pa
			}
		}
	}
	if hasErrors(plan.Diagnostics) || len(problems) > 0 {
		return nil, &PlanError{Problems: problems, Diagnostics: plan.Diagnostics, Planned: plan}
	}

	if len(req.Want) > 0 || slices.ContainsFunc(slices.Collect(maps.Values(plan.Actions)), func(pa *PlannedAction) bool { return pa.OnDemand }) {
		keepConsumed(plan.Actions, req.Want, func(id string) []string { return onOthers(plan.Members, id) })
	}
	ids := slices.Sorted(maps.Keys(plan.Actions))
	nodes := make([]*sched.Node, 0, len(ids))
	for _, id := range ids {
		pa := plan.Actions[id]
		nodes = append(nodes, node(pa, descs[pa.Pack]))
	}
	g, err := sched.NewGraph(nodes...)
	if err != nil {
		return nil, fmt.Errorf("plan: %w", err)
	}
	plan.Graph = g
	return plan, nil
}

// treeInputs makes a path input that lies inside another action's in-tree output an input of
// that output: the action runs after the one that writes it and is keyed on what it wrote. A
// member's own pack cannot name another member's action, so it names the files it reads as they
// are at planning (a Go package's //go:embed of the bundle the web member's build writes into
// web/dist): read as paths, they were whatever was on disk while the other member's build
// replaced them, a race that failed the build with a missing input or ran it on half a bundle.
// The inputs of one output under one role become one. A tree input (Input.Tree) stays, and every
// other action's in-tree output under it becomes an input of the same role: the tree is digested
// without them when the action is about to run (prepare), and they are keyed as what their writer
// produced, so the digest holds whatever that writer puts there, and a build that rewrote them
// after the tree was last keyed does not move the key on the next.
func treeInputs(actions map[string]*PlannedAction) {
	type tree struct{ action, output, path string }
	var trees []tree
	for _, id := range slices.Sorted(maps.Keys(actions)) {
		pa := actions[id]
		for _, o := range pa.Outputs {
			if o.Base == protocol.BaseMember || o.Base == protocol.BaseWorkspace {
				trees = append(trees, tree{pa.ID, o.Name, filepath.Clean(pa.outputPath(o))})
			}
		}
	}
	if len(trees) == 0 {
		return
	}
	sep := string(filepath.Separator)
	for _, pa := range actions {
		var ins []protocol.Input
		have := map[string]bool{}
		var under []protocol.Input // the outputs inside its tree inputs
		for i, in := range pa.Inputs {
			if in.Tree {
				dir, _ := pa.inputBase(in.Base)
				root := filepath.Clean(filepath.Join(dir, filepath.FromSlash(in.Path)))
				for _, o := range trees {
					if o.action != pa.ID && strings.HasPrefix(o.path, root+sep) {
						if k := in.Role + "\x00" + o.action + "/" + o.output; !have[k] {
							have[k] = true
							under = append(under, protocol.Input{Role: in.Role, Action: o.action, Output: o.output})
						}
					}
				}
				if ins != nil {
					ins = append(ins, in)
				}
				continue
			}
			t := -1
			if in.Path != "" {
				dir, _ := pa.inputBase(in.Base)
				abs := filepath.Join(dir, filepath.FromSlash(in.Path))
				t = slices.IndexFunc(trees, func(o tree) bool {
					return o.action != pa.ID && (abs == o.path || strings.HasPrefix(abs, o.path+sep))
				})
			}
			if t < 0 {
				if ins != nil {
					ins = append(ins, in)
				}
				continue
			}
			if ins == nil {
				ins = append(make([]protocol.Input, 0, len(pa.Inputs)), pa.Inputs[:i]...)
			}
			if k := in.Role + "\x00" + trees[t].action + "/" + trees[t].output; !have[k] {
				have[k] = true
				ins = append(ins, protocol.Input{Role: in.Role, Action: trees[t].action, Output: trees[t].output})
			}
		}
		if ins == nil && len(under) > 0 {
			ins = slices.Clone(pa.Inputs)
		}
		ins = append(ins, under...)
		if ins != nil {
			pa.Inputs = ins
		}
	}
}

// keepConsumed drops the actions nothing asked for needs. What is asked for are the actions of the
// members in want (every member's when it is empty) that are not made on demand (Action.OnDemand); they
// need what they and their needs name (Deps, an action's output as an input), whoever's it is, and what
// is made on demand of the members theirs depend on unnamed (onOthers).
func keepConsumed(actions map[string]*PlannedAction, want []string, onOthers func(member string) []string) {
	keep := map[string]bool{}
	entered := map[string]bool{}
	var walk func(id string)
	walk = func(id string) {
		pa := actions[id]
		if pa == nil || keep[id] {
			return
		}
		keep[id] = true
		for _, d := range pa.Deps {
			walk(d)
		}
		for _, in := range pa.Inputs {
			if in.Action != "" {
				walk(in.Action)
			}
		}
		if entered[pa.Member] {
			return
		}
		entered[pa.Member] = true
		for _, d := range onOthers(pa.Member) {
			for other, o := range actions {
				if o.OnDemand && o.Member == d {
					walk(other)
				}
			}
		}
	}
	for id, pa := range actions {
		if !pa.OnDemand && (len(want) == 0 || slices.Contains(want, pa.Member)) {
			walk(id)
		}
	}
	maps.DeleteFunc(actions, func(id string, _ *PlannedAction) bool { return !keep[id] })
}

// onOthers are the members a member depends on whose actions its own need not name: what its manifest
// uses, and those of another pack.
func onOthers(members map[string]PlannedMember, id string) []string {
	m := members[id]
	out := slices.Clone(m.Uses)
	for _, d := range m.Read.DependsOn {
		if members[d].Pack != m.Pack {
			out = append(out, d)
		}
	}
	return out
}

// planCall is one plan/actions call of a plan: a pack, the members it plans, and its members a
// later call plans (PlanParams.Later).
type planCall struct {
	pack    string
	members []string
	later   []string
}

// planRounds orders the plan/actions calls of a plan. A call plans members whose dependencies in
// other packs are planned by an earlier call. A pack plans all its members in one call whenever
// the other packs' members they depend on can be planned first, so an action over a whole
// workspace (a guard over every member) sees all of it; only members interleaved across packs (A
// in one pack, B in another depending on A, C in the first depending on B) split a pack's members
// over calls, and then each call names the members that come later. left is the members a cycle
// across packs leaves unplanned, sorted.
func planRounds(packs []string, byPack map[string][]string, deps map[string][]string) (calls []planCall, left []string) {
	planned := map[string]bool{}
	total := 0
	for _, ids := range byPack {
		total += len(ids)
	}
	ready := func(p string) (cand map[string]bool, waiting int) {
		cand = map[string]bool{}
		for _, id := range byPack[p] {
			if !planned[id] {
				cand[id] = true
				waiting++
			}
		}
		for changed := true; changed; {
			changed = false
			for id := range cand {
				for _, d := range deps[id] {
					if !planned[d] && !cand[d] {
						delete(cand, id)
						changed = true
						break
					}
				}
			}
		}
		return cand, waiting
	}
	whole := true
	for len(planned) < total {
		progress := false
		for _, p := range packs {
			cand, waiting := ready(p)
			if len(cand) == 0 || whole && len(cand) < waiting {
				continue
			}
			progress = true
			c := planCall{pack: p, members: slices.Sorted(maps.Keys(cand))}
			for _, id := range byPack[p] {
				if !planned[id] && !cand[id] {
					c.later = append(c.later, id)
				}
			}
			slices.Sort(c.later)
			for id := range cand {
				planned[id] = true
			}
			calls = append(calls, c)
		}
		switch {
		case progress:
			whole = true
		case whole:
			whole = false // no pack can plan all it holds: plan the members that are ready
		default:
			for _, ids := range byPack {
				for _, id := range ids {
					if !planned[id] {
						left = append(left, id)
					}
				}
			}
			slices.Sort(left)
			return calls, left
		}
	}
	return calls, nil
}

func (m *Manager) outDir(member string) string {
	return filepath.Join(m.cfg.OutputRoot, filepath.FromSlash(member))
}

// workspaceOf is every member of the workspace pack builds, as the members of a plan list it, sorted
// (protocol.ResolveParams.Workspace).
func workspaceOf(pack string, members []Member) []string {
	var ids []string
	for _, m := range members {
		for _, w := range m.Workspace {
			if slices.Contains(w.Packs, pack) {
				ids = append(ids, w.Member)
			}
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// movingMembers says which members an update moves: those named and what they depend on, by the
// members read; every one where none is named.
func movingMembers(named []string, read map[string]PlannedMember) func(id string) bool {
	if len(named) == 0 {
		return func(string) bool { return true }
	}
	reached := map[string]bool{}
	var visit func(id string)
	visit = func(id string) {
		if !reached[id] {
			reached[id] = true
			for _, d := range read[id].Read.DependsOn {
				visit(d)
			}
		}
	}
	for _, id := range named {
		visit(id)
	}
	return func(id string) bool { return reached[id] }
}

// heldIncludes are the names of the includes of incs that no member an update moves asks for.
func heldIncludes(incs []protocol.Include, read map[string]PlannedMember, moves func(id string) bool) []string {
	moved := map[string]bool{}
	for id, m := range read {
		for _, in := range m.Read.Includes {
			moved[in.Name] = moved[in.Name] || moves(id)
		}
	}
	var out []string
	for _, in := range incs {
		if !moved[in.Name] {
			out = append(out, in.Name)
		}
	}
	return out
}

// includedCycle is a cycle of the members' dependsOn edges through an included member (its ids,
// the first repeated last), or nil. Cycles among the workspace's own members are left to the
// checks that know them.
func includedCycle(members []Member, read map[string]PlannedMember) []string {
	included := map[string]bool{}
	for _, mem := range members {
		for _, o := range mem.Workspace {
			if o.Included {
				included[o.Member] = true
			}
		}
	}
	if len(included) == 0 {
		return nil
	}
	const (
		unseen = iota
		open
		done
	)
	state := map[string]int{}
	var stack []string
	var found []string
	var visit func(id string) bool
	visit = func(id string) bool {
		state[id] = open
		stack = append(stack, id)
		deps := slices.Clone(read[id].Read.DependsOn)
		slices.Sort(deps)
		for _, d := range deps {
			if _, ok := read[d]; !ok {
				continue
			}
			switch state[d] {
			case open:
				i := slices.Index(stack, d)
				cyc := append(slices.Clone(stack[i:]), d)
				if slices.ContainsFunc(cyc, func(c string) bool { return included[c] }) {
					found = cyc
					return true
				}
			case unseen:
				if visit(d) {
					return true
				}
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = done
		return false
	}
	for _, id := range slices.Sorted(maps.Keys(read)) {
		if state[id] == unseen && visit(id) {
			return found
		}
	}
	return nil
}

// newIncludes is the includes the members read ask for that their workspace does not hold, by
// directory, in member order. A project from a git repository (no directory yet) is held when a member is included under its
// name ("@<name>", "@<name>/<id>").
func newIncludes(members []Member, read map[string]PlannedMember) []protocol.Include {
	have := map[string]bool{}
	for _, mem := range members {
		for _, o := range mem.Workspace {
			have[filepath.Clean(o.Dir)] = true
			if o.Included {
				name, _, _ := strings.Cut(o.Member, "/")
				have[name] = true
			}
		}
	}
	var out []protocol.Include
	for _, mem := range members {
		for _, in := range read[mem.ID].Read.Includes {
			k := "@" + in.Name
			if in.Dir != "" {
				k = filepath.Clean(in.Dir)
			}
			if !have[k] {
				have[k] = true
				out = append(out, in)
			}
		}
	}
	return out
}

func packEvents(f func(string, protocol.PackEventParams), pack string) func(protocol.PackEventParams) {
	if f == nil {
		return nil
	}
	return func(ev protocol.PackEventParams) { f(pack, ev) }
}

func hasErrors(ds []PackDiagnostic) bool {
	for _, d := range ds {
		if d.Severity == protocol.SeverityError {
			return true
		}
	}
	return false
}

func failed(ds []protocol.Diagnostic) bool {
	return slices.ContainsFunc(ds, func(d protocol.Diagnostic) bool { return d.Severity == protocol.SeverityError })
}

// node turns a planned action into a scheduler node: its deps are its declared deps plus the
// actions its inputs name.
func node(pa *PlannedAction, d protocol.Descriptor) *sched.Node {
	deps := append([]string{}, pa.Deps...)
	for _, in := range pa.Inputs {
		if in.Action != "" {
			deps = append(deps, in.Action)
		}
	}
	sort.Strings(deps)
	deps = compact(deps)
	stage := pa.Stage
	if stage == "" {
		for _, k := range d.StepKinds {
			if k.Kind == pa.Kind {
				stage = k.Stage
			}
		}
	}
	n := &sched.Node{ID: pa.ID, Kind: pa.Kind, Stage: sched.Stage(stage), Deps: deps, Data: pa}
	if c := pa.Cost; c != nil {
		n.Weight = c.Weight
		n.Needs = sched.Needs{Memory: c.MemoryBytes + c.ChildBytes, Slots: c.Threads, Locks: c.Locks}
	}
	return n
}

func compact(s []string) []string {
	out := s[:0]
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}

// SelectEnv is the part of env that patterns (a descriptor's planEnv or graph.env: names, NAME*
// prefixes in any letter case, "*") name; nil when none. Windows takes a name in any letter case, and
// calls PATH Path: there a variable goes to the pack under the name the pack asks for.
func SelectEnv(patterns []string, env map[string]string) map[string]string {
	return selectEnv(patterns, env, runtime.GOOS == "windows")
}

func selectEnv(patterns []string, env map[string]string, fold bool) map[string]string {
	out := map[string]string{}
	for _, p := range patterns {
		prefix, isPrefix := strings.CutSuffix(p, "*")
		if v, ok := env[p]; ok && !isPrefix {
			out[p] = v
			continue
		}
		if !isPrefix && !fold {
			continue
		}
		for k, v := range env {
			if isPrefix && len(k) >= len(prefix) && strings.EqualFold(k[:len(prefix)], prefix) {
				out[k] = v
			} else if !isPrefix && strings.EqualFold(k, p) {
				out[p] = v
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// TracePackages writes, when JK_PHASES is on, one "plan.inputs" line per action: its member, kind,
// deps and the base names of its package files (what a trace pairs with fetch.get lines to say
// when an action's own inputs were in).
func (p *Plan) TracePackages() {
	if !phases.On() || p == nil {
		return
	}
	now := time.Now()
	for _, id := range slices.Sorted(maps.Keys(p.Actions)) {
		pa := p.Actions[id]
		var files []string
		deps := slices.Clone(pa.Deps)
		for _, in := range pa.Inputs {
			if in.Action != "" && !slices.Contains(deps, in.Action) {
				deps = append(deps, in.Action)
			}
			if in.Package == "" {
				continue
			}
			key := in.Package
			if in.Version != "" {
				key += "@" + in.Version
			}
			for _, f := range pa.packages[key].Files {
				u := f.URL
				if i := strings.LastIndexByte(u, '/'); i >= 0 {
					u = u[i+1:]
				}
				files = append(files, u)
			}
		}
		phases.Mark("plan.inputs", now, "action", id, "member", pa.Member, "kind", pa.Kind, "deps", strings.Join(deps, ","), "files", strings.Join(files, ","))
	}
}

// unmatchedTests folds one plan/actions call's unmatched test containers into those of the calls
// before it (first: there were none): a container stays unmatched only while every call lists it.
func unmatchedTests(sofar, call []string, first bool) []string {
	if first {
		return slices.Clone(call)
	}
	return slices.DeleteFunc(sofar, func(c string) bool { return !slices.Contains(call, c) })
}

// appendNew is ds with d, unless the pack said d in an earlier phase: resolving and planning both
// read a member, and each answer says what is wrong with it.
func appendNew(ds []PackDiagnostic, d PackDiagnostic) []PackDiagnostic {
	if slices.ContainsFunc(ds, func(e PackDiagnostic) bool {
		return e.Pack == d.Pack && e.Phase != d.Phase && reflect.DeepEqual(e.Diagnostic, d.Diagnostic)
	}) {
		return ds
	}
	return append(ds, d)
}
