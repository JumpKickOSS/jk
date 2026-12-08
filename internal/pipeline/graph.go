package pipeline

import (
	"cmp"
	"context"
	"maps"
	"slices"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/pack"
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
	e.mu.Unlock()
	out := graphsvc.Workspace{Root: loc.Root, Reports: e.graphReports()}
	envNames := map[string][]string{}
	for _, m := range w.Members() {
		out.Members = append(out.Members, graphsvc.Member{Dir: m.ID, Packs: slices.Clone(m.Packs), SourceRoots: roots[m.ID], SourceFilters: filters[m.ID]})
	}
	for _, d := range g.p.descs {
		if d.Graph != nil && len(d.Graph.SkipDirs) > 0 {
			if out.SkipDirs == nil {
				out.SkipDirs = map[string][]string{}
			}
			out.SkipDirs[d.Pack] = slices.Clone(d.Graph.SkipDirs)
		}
		if d.Graph != nil && d.Graph.Unextracted != nil && len(d.Graph.Unextracted.Suffixes) > 0 {
			if out.Unextracted == nil {
				out.Unextracted = map[string]protocol.UnextractedSources{}
			}
			out.Unextracted[d.Pack] = *d.Graph.Unextracted
		}
		if d.Graph != nil && d.Graph.Refactor != nil {
			if out.Refactor == nil {
				out.Refactor = map[string]*protocol.RefactorRules{}
			}
			out.Refactor[d.Pack] = d.Graph.Refactor
		}
		if d.Graph != nil && d.Graph.Exact && slices.Contains(d.Methods, "graph/extract") {
			out.ExactPacks = append(out.ExactPacks, d.Pack)
			envNames[d.Pack] = d.PlanEnv
			if d.Graph.Env != nil {
				envNames[d.Pack] = d.Graph.Env
			}
		}
	}
	out.PackEnv = func(name string, env map[string]string) map[string]string {
		if env == nil {
			env = newJobEnv(nil, g.p.cfg.Env()).vars
		}
		return pack.SelectEnv(envNames[name], env)
	}
	if len(out.ExactPacks) > 0 && mgr != nil {
		out.Extract = func(ctx context.Context, pack string, params protocol.ExtractParams) (protocol.ExtractResult, error) {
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
				frags, diags, partial, err := fx.ExtractFragments(ctx, params)
				return graphsvc.Typed{Fragments: frags, Diagnostics: diags, Partial: partial}, true, err
			}
		}
	}
	return out, nil
}

// Store is jkd's content-addressed store (the graph service caches fragments in it).
func (p *Pipeline) Store() *cas.Store { return p.store }

// noteReports records the graph-fact reports a plan declares (protocol.ReportGraph), keeping
// those of actions an earlier plan of another selection declared.
// noteDependsOn keeps the member edges the plan's packs reported (member/read's dependsOn), and
// the source roots they named (sourceRoots).
func (e *wsEntry) noteDependsOn(plan *pack.Plan) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, m := range plan.Members {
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
		if len(m.Read.DependsOn) == 0 {
			continue
		}
		if e.dependsOn == nil {
			e.dependsOn = map[string][]string{}
		}
		e.dependsOn[id] = slices.Clone(m.Read.DependsOn)
	}
}

func (e *wsEntry) noteReports(plan *pack.Plan) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, pa := range plan.Actions {
		for _, path := range pa.GraphReports() {
			if e.reports == nil {
				e.reports = map[string]graphsvc.Report{}
			}
			e.reports[id+"\x00"+path] = graphsvc.Report{Action: id, Member: pa.Member, Dir: pa.Dir, Pack: pa.Pack, Path: path}
		}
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
	slices.SortFunc(out, func(a, b graphsvc.Report) int { return cmp.Compare(a.Action+"\x00"+a.Path, b.Action+"\x00"+b.Path) })
	return out
}
