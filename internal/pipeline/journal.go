package pipeline

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// Begin implements daemon.JobJournal: a job in a workspace is recorded in that workspace's
// journal (build number, details transcript, results file at <output tree>/jk-results.md: <root>/target, or jkd's home for a root with no jk.toml). A job
// whose directory is in no workspace is not recorded; it fails in Run with the reason.
func (p *Pipeline) Begin(j *daemon.Job) (daemon.Recording, error) {
	if !isPlannable(j.Verb) {
		return nil, nil
	}
	e, _, err := p.workspace(j.Dir)
	if err != nil {
		return nil, nil
	}
	// The latest copy of the results file is rewritten in the output tree after every run: never
	// through a link on the way to it (the journal keeps its own copy under the home regardless).
	out := p.outputDir(e.root)
	latest := filepath.Join(out, journal.ResultsFile)
	if err := pack.JudgeOutputPath("results file", latest, false, p.outputLinksInto(), e.root, out); err != nil {
		p.log.Warn("not writing the results file in the output tree", "err", err)
		latest = "-" // none (journal.Meta.LatestResults)
	}
	r, err := p.journal.Begin(journal.Meta{
		Workspace: e.root, Dir: j.Dir, Verb: j.Verb, Origin: j.Origin, Trigger: j.Request.Trigger,
		Version: p.cfg.Version, Request: j.Request.Build, Args: j.Request.Args,
		LatestResults: latest,
	})
	if err != nil {
		return nil, err
	}
	return recording{r}, nil
}

// NextJob implements daemon.JobJournal.
func (p *Pipeline) NextJob(after int64) (int64, error) { return p.journal.NextJob(after) }

type recording struct{ *journal.Recorder }

func (r recording) ResultsPath() string {
	if l := r.LatestResultsPath(); l != "" {
		return l
	}
	return r.Recorder.ResultsPath()
}

// priceModel prices a step from the workspace's step history: the median of its recent walls
// (cache hits included, so a step that keeps hitting is priced near zero). A step never seen is
// unpriced; Progress then leaves it out of the estimate.
type priceModel struct {
	walls map[string][]int64 // member \x00 step -> recent walls, newest first
	steps map[string]string  // action id -> member \x00 step
	// ran are the recent walls of the runs that did the work (no cache hit): what a step costs
	// when it does run, which orders the job's ready steps (runOrder).
	ran map[string][]int64
}

const priceSamples = 5

func (p *Pipeline) prices(root string) priceModel {
	pm := priceModel{walls: map[string][]int64{}, steps: map[string]string{}, ran: map[string][]int64{}}
	for _, run := range p.journal.StepRuns(root, 20) {
		for _, s := range run.Steps {
			if s.Suspended || (s.Status != "succeeded" && s.Status != "failed" && s.Status != "cached") {
				continue
			}
			k := s.Member + "\x00" + s.Step
			wall := max(0, s.DurationMs-s.WaitMs)
			if len(pm.walls[k]) < priceSamples {
				pm.walls[k] = append(pm.walls[k], wall)
			}
			if s.Status != "cached" && len(pm.ran[k]) < priceSamples {
				pm.ran[k] = append(pm.ran[k], wall)
			}
		}
	}
	return pm
}

// runOrder is the model the scheduler orders a job's ready steps by: a step costs the median wall
// of its recent runs that did the work, since one that is asked for again misses the cache. A step
// never run is unpriced (the scheduler then prices it by its weight; sched.Job.Price).
type runOrder struct{ pm priceModel }

// Price implements sched.PriceModel.
func (o runOrder) Price(n *sched.Node) (time.Duration, bool) {
	ws := o.pm.ran[o.pm.key(n)]
	if len(ws) == 0 {
		return 0, false
	}
	s := slices.Clone(ws)
	slices.Sort(s)
	return time.Duration(s[len(s)/2]) * time.Millisecond, true
}

func (pm priceModel) key(n *sched.Node) string {
	if a, ok := n.Data.(*pack.PlannedAction); ok {
		return a.Member + "\x00" + strings.TrimPrefix(a.ID, a.Member+":")
	}
	return n.ID
}

func (pm priceModel) known(n *sched.Node) (time.Duration, bool) {
	ws := pm.walls[pm.key(n)]
	if len(ws) == 0 {
		return 0, false
	}
	s := slices.Clone(ws)
	slices.Sort(s)
	return time.Duration(s[len(s)/2]) * time.Millisecond, true
}

// Price implements sched.PriceModel.
func (pm priceModel) Price(n *sched.Node) (time.Duration, bool) { return pm.known(n) }

// ProjectInfo implements daemon.ProjectReader from the workspace and, for the member asked for (or
// the one holding dir), its pack's reading of it (the plan cache's when its inputs are unmoved).
func (p *Pipeline) ProjectInfo(ctx context.Context, in protocol.ProjectInfoParams) (protocol.ProjectInfo, error) {
	e, loc, err := p.workspace(in.Dir)
	if err != nil {
		return protocol.ProjectInfo{}, err
	}
	w, mgr := e.current()
	info := protocol.ProjectInfo{Dir: in.Dir, WorkspaceRoot: w.Root, Members: w.MemberInfos(), ProjectFiles: workspace.ClimbNames(p.claims)}
	if w.Manifest != nil {
		info.Name, info.Version = w.Manifest.Name, w.Manifest.Version
	}
	member := in.Member
	if member == "" {
		member = loc.Member
	}
	if member == "" && len(w.IDs()) == 1 {
		member = w.IDs()[0]
	}
	m := w.Member(member)
	if m == nil {
		if info.Name == "" {
			info.Name = w.Root
		}
		return info, nil
	}
	if info.Name == "" {
		info.Name = m.Label()
		info.Version = m.Version
	}
	if m.Primary == "" {
		return info, nil
	}
	if _, err := mgr.Host(m.Primary); err != nil {
		return info, nil
	}
	params, err := w.MemberRead(m.ID, m.Primary)
	if err != nil {
		return info, err
	}
	// Through the plan cache: a member a build planned with unmoved inputs is read without its
	// pack's host.
	rd, err := mgr.ReadMember(ctx, m.Primary, params)
	if err != nil {
		return info, err
	}
	if rd.Name != "" && (w.Manifest == nil || w.Manifest.Name == "") {
		info.Name = rd.Name
	}
	if len(rd.Section) > 0 {
		info.Packs = protocol.PackSections{m.Primary: rd.Section}
	}
	for _, t := range rd.Toolchains {
		mt := protocol.MemberToolchain{Member: m.ID, Toolchain: "toolchain:" + t.Kind + ":" + t.Request, Level: t.Level}
		p.mu.Lock()
		for _, b := range p.bindings {
			if b.Member == m.ID && strings.HasPrefix(b.Toolchain, "toolchain:"+t.Kind+":") {
				mt.Toolchain = b.Toolchain
			}
		}
		p.mu.Unlock()
		info.Toolchains = append(info.Toolchains, mt)
	}
	return info, nil
}

// Status adds the pipeline's figures to daemon/status: the memory budget and what is leased, the
// pack hosts, the workers.
func (p *Pipeline) Status(r *protocol.StatusResult) {
	snap := p.leases.Snapshot()
	r.Memory.BudgetBytes, r.Memory.LeasedBytes = snap.Budget, snap.Charged
	r.Memory.OverBudget = overBudget(snap)
	r.Memory.Containment = p.cfg.Containment.Report().String()
	if p.admit != nil {
		r.Memory.QueuedJobs = p.admit.Queued()
	}
	p.mu.Lock()
	ws := make([]*wsEntry, 0, len(p.workspaces))
	for _, e := range p.workspaces {
		ws = append(ws, e)
	}
	p.mu.Unlock()
	busy, idle := 0, 0
	var rss int64
	// Every running host once: an out-of-process host serves every workspace of its identity (each
	// workspace's manager reaches it; the workspace listed is the one it served last), and an
	// in-process one is the same process in every workspace.
	seen := map[int]bool{}
	for _, e := range ws {
		_, mgr := e.current()
		if mgr == nil {
			continue
		}
		for _, h := range mgr.Status() {
			if !h.Running || seen[h.PID] {
				continue
			}
			if h.PID == 0 {
				if slices.ContainsFunc(r.Packs, func(s protocol.PackHostState) bool { return s.Pack == h.Pack && s.PID == 0 }) {
					continue
				}
			} else {
				seen[h.PID] = true
			}
			state := "ready"
			if h.Inflight > 0 {
				state = "busy"
			}
			st := protocol.PackHostState{Pack: h.Pack, Process: h.Name, State: state, PID: h.PID, RSSBytes: h.RSSBytes}
			if h.PID != 0 {
				st.Workspace = h.Workspace
			}
			r.Packs = append(r.Packs, st)
		}
		if p.sharedPools() == nil {
			i, b := mgr.Workers()
			idle, busy = idle+i, busy+b
			rss += mgr.WorkerRSS()
		}
	}
	slices.SortFunc(r.Packs, func(a, b protocol.PackHostState) int {
		return cmp.Or(cmp.Compare(a.Pack, b.Pack), cmp.Compare(a.Workspace, b.Workspace), cmp.Compare(a.PID, b.PID))
	})
	if p.sharedPools() != nil { // the daemon's pools, shared by every workspace
		idle, busy = p.pools.Workers()
		rss = p.pools.WorkerRSS()
	}
	r.Workers = &protocol.WorkerCounts{Busy: busy, Idle: idle, RSSBytes: rss}
	if p.net != nil {
		r.Network = p.net.since(nil)
	}
}

// Root is the workspace root holding dir (the daemon's history queries key runs by it).
func (p *Pipeline) Root(dir string) (string, error) {
	e, _, err := p.workspace(dir)
	if err != nil {
		return "", err
	}
	return e.root, nil
}

// ToolchainRow is one known toolchain install, as the dashboard and the toolchain tool list them.
type ToolchainRow struct {
	Token    string   `json:"token"` // toolchain:<kind>:<identity>
	Kind     string   `json:"kind"`
	Identity string   `json:"identity"`
	Version  string   `json:"version,omitempty"`
	Vendor   string   `json:"vendor,omitempty"`
	Home     string   `json:"home"`
	Managed  bool     `json:"managed"`
	Source   string   `json:"source,omitempty"`
	Channels []string `json:"channels,omitempty"`
}

// ToolchainKinds is every toolchain kind the registered packs declare.
func (p *Pipeline) ToolchainKinds() []string { return p.tools.Kinds() }

// Toolchains lists the installs jkd knows of kind ("" every kind): the store's, and with
// discover the ones found on the machine (PATH, environment, well-known directories).
func (p *Pipeline) Toolchains(ctx context.Context, kind string, discover bool) ([]ToolchainRow, error) {
	kinds := p.tools.Kinds()
	if kind != "" {
		if _, ok := p.tools.Descriptor(kind); !ok {
			return nil, fmt.Errorf("unknown toolchain kind %q (known: %s)", kind, strings.Join(kinds, ", "))
		}
		kinds = []string{kind}
	}
	var out []ToolchainRow
	for _, k := range kinds {
		insts, err := p.tools.Available(ctx, k, discover)
		if err != nil {
			return out, err
		}
		for _, i := range insts {
			out = append(out, ToolchainRow{
				Token: "toolchain:" + i.Kind + ":" + i.Identity, Kind: i.Kind, Identity: i.Identity,
				Version: i.Version.String(), Vendor: i.Vendor, Home: i.Home, Managed: i.Managed, Source: i.Source,
				Channels: i.Channels,
			})
		}
	}
	return out, nil
}

// overBudget says what holds the leased memory past the budget ("" when it is within it): the
// leases granted on the machine's free memory, resident sets above their leases, other daemons'.
func overBudget(s proc.Snapshot) string {
	if s.Overbooked <= 0 {
		return ""
	}
	var why []string
	if s.OverbookedLeases > 0 {
		why = append(why, fmt.Sprintf("%d lease(s) of %s granted past it while the machine had the memory free", s.OverbookedLeases, proc.FormatBytes(s.OverbookedBytes)))
	}
	if s.Excess > 0 {
		why = append(why, proc.FormatBytes(s.Excess)+" resident above leases")
	}
	if s.Others > 0 {
		why = append(why, proc.FormatBytes(s.Others)+" leased by other daemons")
	}
	if len(why) == 0 {
		return proc.FormatBytes(s.Overbooked) + " past it"
	}
	return proc.FormatBytes(s.Overbooked) + " past it: " + strings.Join(why, "; ")
}

// Holds names the processes the pipeline keeps between jobs: running out-of-process pack hosts
// and pooled workers. A daemon that stopped under them would stop them too, and the next build
// would start each again (daemon.Config.Holds). Hosts in this process hold nothing.
func (p *Pipeline) Holds() []string {
	var r protocol.StatusResult
	p.Status(&r)
	var held []string
	hosts := 0
	for _, h := range r.Packs {
		if h.PID != 0 {
			hosts++
		}
	}
	if hosts > 0 {
		held = append(held, fmt.Sprintf("%d pack host(s) running", hosts))
	}
	if w := r.Workers; w != nil && w.Busy+w.Idle > 0 {
		held = append(held, fmt.Sprintf("%d worker(s) running", w.Busy+w.Idle))
	}
	return held
}
