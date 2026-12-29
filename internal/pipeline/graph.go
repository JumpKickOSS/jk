package pipeline

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/action"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// GraphSource is the pipeline as the graph service's Source: a directory's workspace, its
// members and their packs, and graph/extract on the packs that offer the exact tier, typed from
// an in-process host that can hand fragments over (FragmentExtractor). A pack's exact pass gets
// the asker's environment as far as its descriptor's graph.env (else planEnv) names, as a plan
// gets the job's; an asker that sent none stands for jkd's minimal environment (Config.Env).
func (p *Pipeline) GraphSource() graphsvc.Source { return graphSource{p} }

type graphSource struct{ p *Pipeline }

func (g graphSource) Workspace(ctx context.Context, dir string) (graphsvc.Workspace, error) {
	e, loc, err := g.p.workspace(dir)
	if err != nil {
		return graphsvc.Workspace{}, err
	}
	w, mgr := e.current()
	e.mu.Lock()
	inproc := e.inproc
	roots, filters := maps.Clone(e.sourceRoots), maps.Clone(e.sourceFilters)
	apart := apartIn(w, e.dependsOn)
	e.mu.Unlock()
	out := graphsvc.Workspace{Root: loc.Root, Apart: apart, Reports: e.graphReports(), OpenReport: g.p.openReport,
		ReportKey: func(id, output, build string) string { return g.p.reportKey(e, id, output, build) }}
	envNames := map[string][]string{}
	identities := map[string]bool{} // the packs that answer their facts' identity for an environment
	workers := map[string]bool{}    // the packs a worker pool answers the exact tier of
	for _, m := range w.Members() {
		if m.From != nil {
			continue // an included project's files are its own workspace's graph, not this one's
		}
		out.Members = append(out.Members, graphsvc.Member{Dir: m.ID, Packs: slices.Clone(m.Packs), SourceRoots: roots[m.ID], SourceFilters: filters[m.ID]})
	}
	for _, d := range g.p.descs {
		if d.Graph != nil && len(d.Graph.SkipDirs) > 0 {
			if out.SkipDirs == nil {
				out.SkipDirs = map[string][]string{}
			}
			out.SkipDirs[d.Pack] = slices.Clone(d.Graph.SkipDirs)
		}
		if d.Graph != nil && len(d.Graph.AsideDirs) > 0 {
			if out.AsideDirs == nil {
				out.AsideDirs = map[string][]string{}
			}
			out.AsideDirs[d.Pack] = slices.Clone(d.Graph.AsideDirs)
		}
		if d.Graph != nil && d.Graph.Unextracted != nil && len(d.Graph.Unextracted.Suffixes) > 0 {
			if out.Unextracted == nil {
				out.Unextracted = map[string]protocol.UnextractedSources{}
			}
			out.Unextracted[d.Pack] = *d.Graph.Unextracted
		}
		if d.Graph != nil && d.Graph.Embedded != nil && d.Graph.Embedded.Pattern != "" {
			if out.Embedded == nil {
				out.Embedded = map[string]protocol.EmbeddedSources{}
			}
			out.Embedded[d.Pack] = *d.Graph.Embedded
		}
		if d.Graph != nil && len(d.Graph.Suffixes) > 0 {
			if out.Suffixes == nil {
				out.Suffixes = map[string][]string{}
			}
			out.Suffixes[d.Pack] = slices.Clone(d.Graph.Suffixes)
		}
		if d.Graph != nil && len(d.Graph.Installed) > 0 {
			if out.Installed == nil {
				out.Installed = map[string][]string{}
			}
			out.Installed[d.Pack] = slices.Clone(d.Graph.Installed)
		}
		if d.Graph != nil && d.Graph.Refactor != nil {
			if out.Refactor == nil {
				out.Refactor = map[string]*protocol.RefactorRules{}
			}
			out.Refactor[d.Pack] = d.Graph.Refactor
		}
		if d.Graph != nil && d.Graph.Exact && (slices.Contains(d.Methods, "graph/extract") || d.Graph.Worker != nil) {
			out.ExactPacks = append(out.ExactPacks, d.Pack)
			workers[d.Pack] = d.Graph.Worker != nil
			envNames[d.Pack] = d.Graph.Env
			identities[d.Pack] = d.Graph.EnvIdentity
		} else if d.Graph != nil && slices.Contains(d.Methods, "graph/extract") {
			out.AskPacks = append(out.AskPacks, d.Pack)
			envNames[d.Pack] = d.Graph.Env
		}
	}
	out.PackEnv = func(name string, env map[string]string) map[string]string {
		if env == nil {
			env = newJobEnv(nil, g.p.cfg.Env()).vars
		}
		return pack.SelectEnv(envNames[name], env)
	}
	if mgr != nil {
		out.ExtractorBuild = mgr.PackBuild
	}
	// A pass reads the member as its builds do: the pack gets its manifest tables, as member/read
	// does, whether or not a plan has read the member.
	tables := func(params *protocol.ExtractParams, pack string) {
		if r, err := w.MemberRead(params.Member, pack); err == nil {
			params.Tables, params.RootTables = r.Tables, r.RootTables
		}
	}
	if len(identities) > 0 && mgr != nil {
		// The identity of a pack's facts under an environment, from its host (whichever answers the
		// facts themselves): graph/extract asking for no facts.
		out.EnvIdentity = func(ctx context.Context, pack string, env map[string]string) (string, bool, error) {
			if !identities[pack] {
				return "", false, nil
			}
			h, err := mgr.Host(pack)
			if err != nil {
				return "", true, err
			}
			var r protocol.ExtractResult
			if err := h.Call(ctx, "graph/extract", protocol.ExtractParams{Root: loc.Root, Tier: "exact", Files: []string{}, Env: env, Identity: true}, &r); err != nil {
				return "", true, err
			}
			if r.Identity == "" {
				return "", true, fmt.Errorf("pack %s answered no identity for its facts' environment", pack)
			}
			return r.Identity, true, nil
		}
	}
	if len(out.ExactPacks)+len(out.AskPacks) > 0 && mgr != nil {
		out.Extract = func(ctx context.Context, pack string, params protocol.ExtractParams) (protocol.ExtractResult, error) {
			tables(&params, pack)
			if workers[pack] {
				// The pack's checker is a worker of one of its pools: on the member's toolchain of
				// the pool's kind, the process its builds use.
				params.Root = loc.Root
				return mgr.ExtractOnWorker(ctx, pack, func(kind string) string { return g.p.graphToolchain(ctx, e, loc.Root, params.Member, kind) }, params)
			}
			h, err := mgr.Host(pack)
			if err != nil {
				return protocol.ExtractResult{}, err
			}
			var r protocol.ExtractResult
			err = h.Call(ctx, "graph/extract", params, &r)
			return r, err
		}
		typed := map[string]FragmentExtractor{}
		for name, h := range inproc {
			if fx, ok := h.(FragmentExtractor); ok {
				typed[name] = fx
			}
		}
		if len(typed) > 0 {
			// A pack running in this process hands its fragments over typed. Describe starts its
			// host first, as a call over the contract would (it names the root).
			out.ExtractFragments = func(ctx context.Context, pack string, params protocol.ExtractParams) (graphsvc.Typed, bool, error) {
				fx := typed[pack]
				if fx == nil {
					return graphsvc.Typed{}, false, nil
				}
				h, err := mgr.Host(pack)
				if err != nil {
					return graphsvc.Typed{}, true, err
				}
				if _, err := h.Describe(ctx); err != nil {
					return graphsvc.Typed{}, true, err
				}
				params.Root = loc.Root // as the contract's call names it (pack.Host)
				tables(&params, pack)
				frags, diags, partial, err := fx.ExtractFragments(ctx, params)
				return graphsvc.Typed{Fragments: frags, Diagnostics: diags, Partial: partial}, true, err
			}
		}
	}
	return out, nil
}

// apartIn is graphsvc.Workspace.Apart of w, by what its manifests and packs say each member uses:
// nil while the pack of one has not said (no plan of this process read it).
func apartIn(w *workspace.Workspace, reported map[string][]string) func(a, b string) bool {
	for _, m := range w.Members() {
		if _, read := reported[m.ID]; !read && m.Primary != "" {
			return nil
		}
	}
	uses := usesOf(w, reported)
	closures := sync.OnceValue(func() []map[string]bool { // no question asks but one about a use by name
		var out []map[string]bool
		for _, id := range uses.order {
			c := map[string]bool{}
			for _, used := range uses.closure(id) {
				c[used] = true
			}
			out = append(out, c)
		}
		return out
	})
	return func(a, b string) bool {
		return a != b && !slices.ContainsFunc(closures(), func(c map[string]bool) bool { return c[a] && c[b] })
	}
}

// graphToolchain is the toolchain of kind an exact pass of member runs on: the one its last plan
// bound, else the install a build would bind without downloading (selectInstalled) for the
// member's request of the kind in its manifest and the lock's pin; "" when it asks for none or
// nothing installed satisfies it: the resolver then takes any install of the kind, and when there
// is none its error says so in the answer. A question before any build gets exact facts
// (JK-7Y9NK).
func (p *Pipeline) graphToolchain(ctx context.Context, e *wsEntry, root, member, kind string) string {
	if t := e.boundToolchain(member, kind); t != "" || kind == "" {
		return t
	}
	w, _ := e.current()
	if w == nil {
		return ""
	}
	request := ""
	for _, m := range w.Members() {
		if m.ID != member {
			continue
		}
		for _, t := range m.Toolchains {
			if t.Kind == kind {
				request = t.Request
				break
			}
		}
	}
	var pin *toolchain.Pin
	if l, _, err := readLockAsJob(filepath.Join(root, workspace.LockName)); err == nil && l != nil {
		pin = (&binder{pins: l.Toolchains}).pinFor(kind, member)
	}
	if request == "" && pin == nil {
		return ""
	}
	inst, err := p.selectInstalled(ctx, kind, request, pin)
	if err != nil {
		return ""
	}
	return inst.Token()
}

// boundToolchain is the toolchain token of kind member's last plan bound (its own before a role's), "" when no plan of this
// process bound one.
func (e *wsEntry) boundToolchain(member, kind string) string {
	if kind == "" {
		return ""
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	other := ""
	for _, b := range e.toolchains[member] {
		if tc, err := action.ParseToolchain(b.Toolchain); err == nil && tc.Kind == kind {
			if b.Role == "" {
				return b.Toolchain
			}
			other = cmp.Or(other, b.Toolchain)
		}
	}
	return other
}

// Store is jkd's content-addressed store (the graph service caches fragments in it).
func (p *Pipeline) Store() *cas.Store { return p.store }

// noteDependsOn keeps the member edges the plan's packs reported (member/read's dependsOn), the
// source roots they named (sourceRoots) and the toolchains the plan bound.
func (e *wsEntry) noteDependsOn(plan *pack.Plan) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, m := range plan.Members {
		if len(m.Toolchain) > 0 {
			if e.toolchains == nil {
				e.toolchains = map[string][]protocol.BoundToolchain{}
			}
			e.toolchains[id] = slices.Clone(m.Toolchain)
		}
		if m.Read.SourceRoots != nil {
			if e.sourceRoots == nil {
				e.sourceRoots = map[string][]string{}
			}
			e.sourceRoots[id] = slices.Clone(m.Read.SourceRoots)
			if len(m.Read.SourceFilters) > 0 {
				if e.sourceFilters == nil {
					e.sourceFilters = map[string][]protocol.SourceFilter{}
				}
				e.sourceFilters[id] = slices.Clone(m.Read.SourceFilters)
			} else {
				delete(e.sourceFilters, id)
			}
		}
		if e.dependsOn == nil {
			e.dependsOn = map[string][]string{}
		}
		e.dependsOn[id] = slices.Clone(m.Read.DependsOn)
	}
}

// noteReports records the graph-fact reports a plan declares (protocol.ReportGraph), keeping
// those of actions an earlier plan of another selection declared.
func (e *wsEntry) noteReports(plan *pack.Plan) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, pa := range plan.Actions {
		for _, name := range pa.GraphReports() {
			if e.reports == nil {
				e.reports = map[string]graphsvc.Report{}
			}
			e.reports[id+"\x00"+name] = graphsvc.Report{Action: id, Member: pa.Member, Dir: pa.Dir, Pack: pa.Pack, Output: name}
		}
	}
}

// noteReportKeys records the key each action of the plan with a graph report settled under in
// this job (key: the executor's Key), so the graph reads that run's report.
func (e *wsEntry) noteReportKeys(plan *pack.Plan, key func(id string) string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, pa := range plan.Actions {
		if len(pa.GraphReports()) == 0 {
			continue
		}
		k, err := action.ParseKey(key(id))
		if err != nil {
			continue // not settled in this job (skipped, failed before it was keyed)
		}
		if e.reportKeys == nil {
			e.reportKeys = map[string]action.Key{}
		}
		e.reportKeys[id] = k
	}
}

// graphReports is every graph-fact report the workspace's plans declared, sorted by action.
func (e *wsEntry) graphReports() []graphsvc.Report {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]graphsvc.Report, 0, len(e.reports))
	for _, r := range e.reports {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b graphsvc.Report) int { return cmp.Compare(a.Action+"\x00"+a.Output, b.Action+"\x00"+b.Output) })
	return out
}

// reportKey names the record holding output of action's last build as build of its pack writes it
// (graphsvc.Workspace.ReportKey):
// under the key this process last settled the action under, else the one its task's pointer names
// (a build of an earlier daemon: the pointer moves on a run and on a restore).
func (p *Pipeline) reportKey(e *wsEntry, id, output, build string) string {
	e.mu.Lock()
	k, ok := e.reportKeys[id]
	e.mu.Unlock()
	if !ok {
		var err error
		if k, ok, err = p.cache.PointerOf(id); err != nil || !ok {
			return ""
		}
	}
	key := pack.ReportKey(k, output, build).String()
	// The report's key is made of the action's: it may be asked of a remote cache when that may.
	if r, err := p.cache.Lookup(context.Background(), k, action.Want{LocalOnly: true}); err != nil || r == nil || r.HostOnly {
		return homeKey + key
	}
	return key
}

// homeKey starts a report key (reportKey) that never leaves this machine: the action's record
// says so, or is gone and says nothing.
const homeKey = "home:"

// openReport opens the report the record key holds, from a remote cache when this host lacks it
// (graphsvc.Workspace.OpenReport: the graph refreshes only a graph-active workspace).
func (p *Pipeline) openReport(ctx context.Context, key string) (io.ReadCloser, time.Time, error) {
	key, home := strings.CutPrefix(key, homeKey)
	k, err := action.ParseKey(key)
	if err != nil {
		return nil, time.Time{}, err
	}
	return pack.OpenReport(ctx, p.cache, k, !home)
}
