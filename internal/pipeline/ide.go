package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// synced is a workspace after a sync: its members as the packs read them, each pack's lock section
// and resolution, every resolved package file laid down (digest as the pack gave it → path), the
// members' bound toolchains.
type synced struct {
	w      *workspace.Workspace
	mgr    *pack.Manager
	plan   *pack.Plan
	files  map[string]string
	counts protocol.SyncCounts
	wrote  bool
	diags  []protocol.Diagnostic
	// release lets go of the plan's hosts, held from the plan on so that the packs asked next
	// (ide/model) are the hosts that read the members (holdAll). Never nil.
	release func()
}

// sync resolves every member of the workspace dir is in (the lock as a build keeps it: frozen
// while the manifests are unchanged, else solved and written), lays every package file of the
// resolution down under its own name, as a build would for its actions, and, with bind, binds
// the members' toolchains. A plan error is diagnostics, not an error.
func (p *Pipeline) sync(ctx context.Context, dir string, env map[string]string, offline, bind bool) (*synced, error) {
	ctx = asked(ctx, env, offline)
	e, _, err := p.workspace(dir)
	if err != nil {
		return nil, err
	}
	if err := e.run.Lock(ctx, nil); err != nil {
		return nil, err
	}
	defer e.run.Unlock()
	w, mgr := e.current()
	members, requests, err := packMembers(w, w.IDs(), func(protocol.JobEvent) {})
	if err != nil {
		return nil, err
	}
	out := &synced{w: w, mgr: mgr, files: map[string]string{}, release: func() {}}
	if len(members) == 0 {
		return out, nil
	}
	b := &binder{p: p, offline: offline, requests: requests, on: func(string) {}, jobEnv: env}
	ls, locks, modes := readLockState(p.cfg.Home, w, false, "")
	ls.ci = p.ciName(env)
	if err := ls.refusal(p.cfg.Version); err != nil {
		return nil, err
	}
	if d := ls.brokenWarning(); d != nil { // of a stale one settleLock warns
		out.diags = append(out.diags, *d)
	}
	if ls.lock != nil {
		b.pins = ls.lock.Toolchains
	}
	req := pack.PlanRequest{Verb: "lock", Members: members, Bind: b, BindResolved: bind,
		Locks: locks, ResolveModes: modes, Offline: offline, ResolveOnly: true, Request: &protocol.BuildRequest{Offline: offline}}
	// The packs are asked next (ide/model), after the toolchains are bound and the packages laid
	// down, either of which may take longer than a host's idle bound (a download): each host is
	// held from before the plan until then, so the host asked is the one that read the members.
	out.release = holdAll(ctx, mgr, members)
	ctx, _ = p.questionSecrets(ctx, w, dir, env)
	plan, err := mgr.Plan(ctx, req)
	if err == nil {
		// A host the plan cache answered for must hold the members it read.
		err = primeAll(ctx, mgr, plan)
		if errors.Is(err, pack.ErrStalePlan) {
			req.NoCache = true
			plan, err = mgr.Plan(ctx, req)
		}
	}
	var pe *pack.PlanError
	if errors.As(err, &pe) {
		for _, d := range pe.Diagnostics {
			out.diags = append(out.diags, d.Diagnostic)
		}
		for _, prob := range pe.Problems {
			out.diags = append(out.diags, protocol.Diagnostic{Severity: protocol.SeverityError, Message: prob, Code: "core:plan"})
		}
		out.release()
		out.release = func() {}
		return out, nil
	}
	if err != nil {
		out.release()
		return nil, err
	}
	out.plan = plan
	for _, d := range plan.Diagnostics {
		out.diags = append(out.diags, d.Diagnostic)
	}
	// The IDE sync writes the sections it resolved, never the form: no person's command asked
	// for the project's files. On a CI it writes nothing, as a job.
	out.wrote, _ = p.settleLock(ctx, w.Root, ls, plan, false, func(d protocol.Diagnostic) { out.diags = append(out.diags, d) }, func() {})
	p.layDown(ctx, mgr, plan, offline, out)
	return out, nil
}

// planWidening plans req, widened as a build is when a pack finds member dependencies the
// workspace did not declare (a Java member's sibling, a go.mod replace): req.Members grows to
// their closure and the plan is made again. widened hears a workspace that took in projects from
// outside before the plan is.
func planWidening(ctx context.Context, mgr *pack.Manager, w *workspace.Workspace, req *pack.PlanRequest, fetch func(context.Context, []protocol.Include) ([]protocol.Include, error), widened func(*workspace.Workspace)) (*pack.Plan, error) {
	for round := 0; ; round++ {
		plan, err := mgr.Plan(ctx, *req)
		var pe *pack.PlanError
		if err == nil || round > 8 || !errors.As(err, &pe) || len(pe.Missing) == 0 && len(pe.Includes) == 0 {
			return plan, err
		}
		var ids []string
		for _, m := range req.Members {
			ids = append(ids, m.ID)
		}
		if len(pe.Includes) > 0 {
			// Projects a member builds from source: read and resolved with it, for this answer
			// (a build keeps them for the workspace's next jobs).
			incs, err2 := fetch(ctx, pe.Includes)
			if err2 != nil {
				return nil, err2
			}
			w2, err2 := w.Include(incs, workspace.LoadOptions{Claims: w.Claims})
			if err2 != nil {
				return nil, err2
			}
			w = w2
			widened(w)
			if req.Locks != nil {
				_, req.Locks, req.ResolveModes = readLockState("", w, false, "")
			}
		}
		members, _, err2 := packMembers(w, withIncluded(w, w.Graph().Closure(append(ids, pe.Missing...))), func(protocol.JobEvent) {})
		if err2 != nil {
			return nil, err2
		}
		req.Members = members
	}
}

// holdAll holds the host of every pack of members (pack.Host.Hold) and returns what lets go of
// them all. A host that cannot be held is left to the calls that follow, which start it and say
// why when they cannot.
func holdAll(ctx context.Context, mgr *pack.Manager, members []pack.Member) func() {
	var releases []func()
	seen := map[string]bool{}
	for _, m := range members {
		pk := m.Pack
		if seen[pk] {
			continue
		}
		seen[pk] = true
		if h, err := mgr.Host(pk); err == nil {
			if release, err := h.Hold(ctx); err == nil {
				releases = append(releases, release)
			}
		}
	}
	return func() {
		for _, r := range releases {
			r()
		}
	}
}

// primeAll primes the host of every pack whose members the plan holds (pack.Manager.Prime).
func primeAll(ctx context.Context, mgr *pack.Manager, plan *pack.Plan) error {
	seen := map[string]bool{}
	for _, id := range sortedPacks(plan.Members) {
		pk := plan.Members[id].Pack
		if seen[pk] {
			continue
		}
		seen[pk] = true
		if err := mgr.Prime(ctx, plan, pk); err != nil {
			return err
		}
	}
	return nil
}

// layDown fetches every file of the plan's resolved packages (at most a few at once), counting
// what was already on disk; a file that cannot be had is a warning and is left out of files.
func (p *Pipeline) layDown(ctx context.Context, mgr *pack.Manager, plan *pack.Plan, offline bool, out *synced) {
	type job struct {
		pack string
		pkg  protocol.ResolvedPackage
		file protocol.PackageFile
	}
	var jobs []job
	seen := map[string]bool{}
	for _, pk := range sortedPacks(plan.Packages) {
		for _, pkg := range plan.Packages[pk] {
			for _, f := range pkg.Files {
				if f.Digest == "" || seen[f.Digest] {
					continue
				}
				seen[f.Digest] = true
				jobs = append(jobs, job{pk, pkg, f})
			}
		}
	}
	f := &packageFetcher{p: p, offline: offline, logins: p.loginsOf(mgr)}
	ctx = pack.WithPlan(ctx, plan)
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, min(8, max(2, runtime.NumCPU()/2)))
	for _, j := range jobs {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			had := f.has(j.file)
			path, err := f.Fetch(pack.WithPack(ctx, j.pack), j.pkg, j.file)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				out.counts.Missing++
				out.diags = append(out.diags, protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "core:fetch",
					Message: fmt.Sprintf("%s %s: %s is not on this machine: %v", j.pkg.Package, j.pkg.Version, j.file.Name, err)})
				return
			}
			out.files[j.file.Digest] = path
			if had {
				out.counts.UpToDate++
				return
			}
			out.counts.Fetched++
			if fi, err := os.Stat(path); err == nil {
				out.counts.Bytes += fi.Size()
			}
		}()
	}
	wg.Wait()
	slices.SortFunc(out.diags, func(a, b protocol.Diagnostic) int { return strings.Compare(a.Message, b.Message) })
}

// has says the file is laid down already (its sha256 known and the file at its path).
func (f *packageFetcher) has(file protocol.PackageFile) bool {
	want, err := cas.ParseFileDigest(file.Digest)
	if err != nil {
		return false
	}
	d, known := want.SHA256, want.Alg == "sha256"
	if !known {
		d, known = f.indexed(want)
	}
	if !known || !f.p.store.Has(d) {
		return false
	}
	name := filepath.Base(filepath.FromSlash(file.Name))
	_, err = os.Stat(f.dst(d, name))
	return err == nil
}

func sortedPacks[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Sync answers deps/sync: the lock fresh and every resolved package file on this machine. With
// Sources the packs that model IDEs fetch the libraries' sources too (their ide/model, its model
// dropped).
func (p *Pipeline) Sync(ctx context.Context, in protocol.SyncParams) (protocol.SyncResult, error) {
	if in.Sources {
		r, err := p.IdeModel(ctx, protocol.IdeModelParams{Dir: in.Dir, Env: in.Env, Sources: true, Offline: in.Offline})
		out := protocol.SyncResult{Diagnostics: r.Diagnostics}
		if r.Sync != nil {
			out.Counts = *r.Sync
		}
		return out, err
	}
	s, err := p.sync(ctx, in.Dir, in.Env, in.Offline, false)
	if err != nil {
		return protocol.SyncResult{}, err
	}
	s.release()
	return protocol.SyncResult{Counts: s.counts, LockWritten: s.wrote, Diagnostics: s.diags}, nil
}

// IdeModel answers ide/model: a sync with the toolchains bound, then each pack of the workspace's
// members whose descriptor lists ide/model is asked for its model of its members, given where
// every package file and toolchain is. A pack that does not answer it is a warning naming its
// members; a workspace none of whose packs answers it is an error.
func (p *Pipeline) IdeModel(ctx context.Context, in protocol.IdeModelParams) (protocol.IdeModelResult, error) {
	var out protocol.IdeModelResult
	if in.Dir == "" {
		return out, errors.New("ide/model: no directory")
	}
	ctx = asked(ctx, in.Env, in.Offline)
	ctx, end := pack.HoldWorkspaces(ctx) // the hosts' processes are held by what the sync returns
	defer end()
	s, err := p.sync(ctx, in.Dir, in.Env, in.Offline, true)
	if err != nil {
		return out, err
	}
	defer s.release()
	out.Diagnostics = s.diags
	out.Sync = &s.counts
	if s.plan == nil {
		return out, nil
	}
	// In the workspace's order (its members list), as the IDE shows them.
	byPack := map[string][]string{}
	for _, id := range s.w.IDs() {
		if m, ok := s.plan.Members[id]; ok {
			byPack[m.Pack] = append(byPack[m.Pack], id)
		}
	}
	var served []string
	for _, pk := range sortedPacks(byPack) {
		h, err := s.mgr.Host(pk)
		if err != nil {
			return out, err
		}
		desc, err := h.Describe(ctx)
		if err != nil {
			return out, err
		}
		if !slices.Contains(desc.Methods, "ide/model") {
			out.Diagnostics = append(out.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "core:unsupported",
				Message: fmt.Sprintf("the %s pack makes no IDE model (members %s)", pk, strings.Join(byPack[pk], ", "))})
			continue
		}
		served = append(served, pk)
		params := in
		params.Dir, params.Env = "", nil
		params.Root, params.Members, params.Files = s.w.Root, byPack[pk], s.files
		params.OutputRoot = s.mgr.OutputRoot()
		if s.w.Manifest != nil {
			params.Name = s.w.Manifest.Name
		}
		params.Lock = s.plan.Locks[pk]
		if len(params.Lock) == 0 {
			_, locks, _ := readLockState("", s.w, false, "")
			params.Lock = locks[pk]
		}
		params.Toolchains = nil
		for _, id := range byPack[pk] {
			params.Toolchains = append(params.Toolchains, s.plan.Members[id].Toolchain...)
		}
		var r protocol.IdeModelResult
		if err := h.Call(ctx, "ide/model", params, &r); err != nil {
			return out, fmt.Errorf("the %s pack's IDE model: %w", pk, err)
		}
		for _, m := range r.Models {
			if m.Pack == "" {
				m.Pack = pk
			}
			out.Models = append(out.Models, m)
		}
		out.Diagnostics = append(out.Diagnostics, r.Diagnostics...)
	}
	if len(served) == 0 && !hasError(out.Diagnostics) {
		return out, fmt.Errorf("no pack of this workspace makes an IDE model (%s)", strings.Join(sortedPacks(byPack), ", "))
	}
	return out, nil
}

func hasError(ds []protocol.Diagnostic) bool {
	return slices.ContainsFunc(ds, func(d protocol.Diagnostic) bool { return d.Severity == protocol.SeverityError })
}
