package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/gitsrc"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/minenv"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/internal/scratch"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// Config configures a Pipeline. Home is required.
type Config struct {
	// Home is the jk home; the pipeline's state lives under it (see the package documentation).
	Home string
	// Version is jkd's version, told to packs and recorded with every run.
	Version string
	// HelperDir holds the helpers that ship with jkd: ${pack} for the packs hosted in process
	// that name no Dir. Default: the directory of the running executable.
	HelperDir string
	// MemoryBudget is the bytes workers and processes may lease; default from the host's memory.
	MemoryBudget int64
	// Slots is how many actions run at once across every job; default runtime.GOMAXPROCS(0), the
	// CPUs this process may use (a cgroup's quota: a 7-CPU container on a 20-CPU host ran 20 go
	// test steps at once, each linking, 11 GiB where go test ./... took 3; docs/scoreboard.md).
	Slots int
	// Held gets what every job and question declares secret, for the daemon's log; nil keeps none.
	Held *secrets.Set
	// Logger receives the pipeline's log; nil discards it.
	Logger *slog.Logger
	// Env is the base environment of the processes the pipeline starts outside any one job (pack
	// hosts, workers shared across jobs) and the environment of a job whose submit carried none;
	// minenv.ForChildren(os.Environ()) by default (no signing passphrase, no remote-cache token). A job's own processes (exec actions) run in the
	// environment its client sent.
	Env func() []string
	// InProcess are the packs hosted inside jkd, registered in every workspace before the packs on
	// disk; an on-disk pack with one's id is refused (New fails, naming both).
	InProcess []InProcessPack
	// Containment holds hosts, workers and processes to the budget (proc.InstallContainment);
	// nil contains nothing.
	Containment *proc.Containment
	// HeapLimit is the most the daemon's own memory should reach, which jobs are admitted against
	// (proc.Admission over the runtime's soft limit); zero admits every job at once.
	HeapLimit int64
	// Pressure is the host's memory pressure (proc.LivePressure by default): idle hosts and workers
	// are shed under it, jobs wait at the machine gate while it is critical, and leases are
	// overbooked only while it is normal.
	Pressure proc.PressureSource
	// Memory reads the host's memory for the machine gate and overbooking; proc.LiveMemory by
	// default.
	Memory proc.MemoryReader
	// Packs are the directories holding out-of-process packs (<dir>/<pack>/pack.json), earlier
	// first; default PackDirs(Home, LookupEnv). A Go-only workspace never starts any of their
	// hosts: they start on a member's first use.
	Packs []string
	// VolumeSpace reads the volume holding Home, for the cache limit's default and the low-space
	// rule; nil: osfile.VolumeSpace.
	VolumeSpace func(path string) (osfile.Space, error)
	// LookupEnv reads jkd's own environment: its settings variables, the toolchain store's
	// discovery, mirrors and download switches. Default os.LookupEnv.
	LookupEnv func(string) (string, bool)
}

// Pipeline runs build-shaped jobs for the daemon: it is the daemon's JobRunner, ProjectReader and
// JobJournal. It is safe for concurrent jobs.
type Pipeline struct {
	cfg   Config
	log   *slog.Logger
	sched *sched.Scheduler
	// tiers are the jobs' remote caches (remote.go), each named by its own client and the home.
	tiers *remoteTiers

	// offTold is the roots whose older wiring this daemon told a person of once with updates
	// off (wiringNote): later jobs say it at info level, for the agents' channels alone.
	offTold sync.Map
	// rewireWarned is, by root, the last stopped regeneration this daemon warned of
	// (rewireWarning): the same stop again is info.
	rewireWarned sync.Map

	// git is the cache of git repositories members build projects from (gitStore).
	git     *gitsrc.Store
	gitOnce sync.Once

	scratch     *scratch.Dir // the temporary files of every process this daemon starts
	leases      *proc.Leases
	admit       *proc.Admission // nil: every job is admitted at once
	machine     *proc.MachineGate
	pools       *pack.Pools   // worker pools shared by every workspace's manager
	hosts       *pack.HostSet // the daemon's out-of-process pack hosts, one per identity for every workspace; the idle ones bounded per pack
	pressure    proc.PressureSource
	stopSampler context.CancelFunc
	store       *cas.Store
	cache       *action.Cache
	tools       *toolchain.Service
	journal     *journal.Journal
	claims      *workspace.Claims
	descs       []protocol.Descriptor
	disk        []pack.Descriptor // out-of-process packs, registered in every workspace's manager
	// hostBoot is, per toolchain kind a pack host runs on, the pack whose host.toolchainDownloads
	// jkd may download from when nothing installed satisfies the host (hostboot.go).
	hostBoot map[string]*pack.Descriptor

	// rewire regenerates a root's agent wiring of an older form (SetRewire); nil: not yet, and
	// rewireSet is closed when it is set (made by the first job that waits for it).
	rewire    Rewire
	rewireSet chan struct{}

	mu         sync.Mutex
	workspaces map[string]*wsEntry // by root
	dirRoots   map[string]string   // job directory -> workspace root, checked by fingerprint
	closed     bool
	bindings   map[string]protocol.BoundToolchain // binder memo: pack, kind, request, offline
	homes      map[string]string                  // toolchain token -> home
	// holds are the store installs this daemon handed to a job, a binding or a pack host, held on
	// disk for its life (useToolchain), by install root; holdMu guards them apart from mu.
	holdMu sync.Mutex
	holds  map[string]func()
	// unbound remembers the staged role requests nothing installed satisfied, by binder memo key,
	// at the installs count they were tried at (installs): a no-op does not ask the host again.
	unbound map[string]int
	// found is what discovery last had of a kind under a job's hints, and met the roles' requests
	// bound on the very line they name, by binder memo key: installsMoved.
	found    map[string]string
	met      map[string]string
	installs int
	// binding is the binder's downloads in flight, by memo key: a second job asking for the same
	// one waits for it (a job's tests arriving while a build fetches their toolchain in the
	// background). bg ends with the pipeline: what a background fetch runs under.
	binding map[string]chan struct{}
	// prefetched is the staged requests a background fetch was started for, at the installs count.
	prefetched map[string]int
	// bkeep keeps bindings and unbound across daemons (bindkeep.go).
	bkeep bindKeep
	// prefetchedFiles is the package files a background prefetch took on, by digest.
	prefetchedFiles map[string]bool
	// fetchLocks is one lock per package file digest: a file is downloaded once at a time.
	fetchLocks keyLocks
	bg         context.Context
	bgCancel   context.CancelFunc
	// background is every goroutine the pipeline starts that outlives the call starting it and
	// may write under the home (goBackground): Close waits for them, so nothing writes there
	// after it returns. Its own mutex: a manager is retired under its entry's, which is taken
	// under p.mu (entryOf).
	background   sync.WaitGroup
	backgroundMu sync.Mutex
	backgroundNo bool // Close has begun: no more

	pkgChecked sync.Map    // laid-down package file -> time.Time its use was last marked
	maint      maintenance // the cache's retention passes (maintain.go)
	// net is the daemon's ledger of registry hosts: every workspace's fetch/get and package
	// downloads share its cooldowns, slots and counts (netledger.go).
	net *hostLedger
	// undo is what manifests held before the edits whose lock job has not ended (undo.go).
	undo undoLog
}

// wsEntry is one workspace root the daemon has seen: the parsed workspace (reloaded when its
// fingerprint changes), its pack manager, and the lock that serialises jobs on it.
type wsEntry struct {
	root string
	run  *wsRun // one job at a time per workspace: they share the output tree
	// editing holds the one deps/edit under way: it reads, asks the pack and writes the manifests.
	editing chan struct{}

	mu     sync.Mutex
	gone   time.Time // when a pass first found the root gone (forgetGone); zero while it is there
	w      *workspace.Workspace
	mgr    *pack.Manager
	inproc map[string]InProcessHost // this workspace's in-process hosts, by pack
	// reports are the graph-fact reports (protocol.ReportGraph) of every action the workspace's
	// plans have declared, by action id and output: the graph service reads them (graphsvc.Report).
	reports map[string]graphsvc.Report
	// reportKeys are the keys the actions with graph reports last ran or were restored under in
	// this process, by action id (the records holding their reports: pack.ReportKey).
	reportKeys map[string]action.Key
	// dependsOn is the member edges the packs reported in their last plans (member/read's
	// dependsOn: a go.mod replace of a sibling), beside the manifests' [uses]: build/affected
	// widens a change over both. A member read that uses none has an empty entry.
	dependsOn map[string][]string
	// readW is the workspace whose members build/affected last read through their packs
	// (readMembers): the edges and included projects a fresh daemon has planned none of yet.
	readW *workspace.Workspace
	// sourceRoots are, by member, the source roots its pack named in its last plan (member/read's
	// sourceRoots): the graph service grades the member's files under none of them as files no
	// build compiles.
	sourceRoots map[string][]string
	// sourceFilters are, by member, the filters over those roots its pack named beside them
	// (member/read's sourceFilters): a file a root's filters leave out is one no build compiles.
	sourceFilters map[string][]protocol.SourceFilter
	// toolchains are, by member, the toolchains its last plan bound: an exact pass a worker pool
	// answers (protocol.GraphWorker) runs on the member's, the process its builds' executions use.
	toolchains map[string][]protocol.BoundToolchain
}

// New opens the pipeline's stores under cfg.Home.
func New(cfg Config) (*Pipeline, error) {
	if cfg.Home == "" {
		return nil, errors.New("pipeline: no home")
	}
	if cfg.Version == "" {
		cfg.Version = "0.0.0-dev"
	}
	if cfg.HelperDir == "" {
		if exe, err := os.Executable(); err == nil {
			cfg.HelperDir = filepath.Dir(exe)
		}
	}
	if cfg.Slots <= 0 {
		cfg.Slots = runtime.GOMAXPROCS(0)
	}
	if cfg.Env == nil {
		minimal := minenv.ForChildren(os.Environ())
		cfg.Env = func() []string { return minimal }
	}
	if cfg.LookupEnv == nil {
		cfg.LookupEnv = os.LookupEnv
	}
	getenv := func(k string) string { v, _ := cfg.LookupEnv(k); return v }
	if cfg.Packs == nil {
		cfg.Packs = PackDirs(cfg.Home, getenv)
	}
	simulated := false
	if v := getenv(MemoryBudgetEnv); v != "" && cfg.MemoryBudget <= 0 {
		if b, err := pack.ParseSize(v); err == nil {
			cfg.MemoryBudget, simulated = b, true
		}
	}
	if cfg.MemoryBudget <= 0 {
		cfg.MemoryBudget = proc.WorkersBudget(proc.ReadHostMemory().Total, -1)
		if cfg.MemoryBudget <= 0 {
			cfg.MemoryBudget = 4 * proc.GiB
		}
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	p := &Pipeline{cfg: cfg, log: log, workspaces: map[string]*wsEntry{}, dirRoots: map[string]string{},
		bindings: map[string]protocol.BoundToolchain{}, homes: map[string]string{}, unbound: map[string]int{}, found: map[string]string{}, met: map[string]string{},
		binding: map[string]chan struct{}{}, prefetched: map[string]int{},
		prefetchedFiles: map[string]bool{}, net: newHostLedger()}
	p.bg, p.bgCancel = context.WithCancel(context.Background())
	if cfg.Containment == nil {
		cfg.Containment = proc.NoContainment()
		p.cfg.Containment = cfg.Containment
	}
	budget, slots := cfg.MemoryBudget, cfg.Slots
	// The ledger is shared with every daemon of this home through a file beside its socket: a
	// predecessor still draining and its successor lease from one budget, and the workers of a
	// daemon that died are stopped by the next to read the file.
	// A container has limits of its own, and so a file of its own (transport.Paths).
	files := transport.Paths(cfg.Home)
	_ = os.MkdirAll(files.Dir, 0o700) // jkd's transport made it already
	p.net.keepIn(filepath.Join(files.Dir, "cooldowns.json"))
	host := proc.NewHostLeases(proc.HostLeasesConfig{Dir: files.Dir,
		Alive: func(o proc.Owner) bool { return o.AliveIn(files.Alive) },
		Log:   func(s string) { log.Info(s) }})
	if cfg.Pressure == nil {
		cfg.Pressure = proc.LivePressure{}
	}
	if cfg.Memory == nil {
		cfg.Memory = proc.LiveMemory{}
	}
	p.pressure = &proc.CachedPressure{Source: cfg.Pressure}
	p.pools = pack.NewPools()
	p.hosts = pack.NewHostSet(idleHosts(cfg.LookupEnv))
	p.machine = &proc.MachineGate{Pressure: p.pressure, Memory: cfg.Memory}
	// Leases are charged at the larger of the lease and a worker's resident set (sampled every
	// 2 s), and may go past the budget only while the host has room and pressure is normal.
	var overbook proc.OverbookSource = &proc.HostOverbook{Memory: cfg.Memory, Pressure: p.pressure}
	if simulated {
		overbook = nil // a smaller machine than this one has none of its free memory to lend
	}
	p.leases = proc.NewLeases(proc.LeaseConfig{
		Capacity: func() int64 { return budget }, Slots: func() int { return slots },
		Host: host, Log: func(s string) { log.Info(s) },
		Overbook: overbook, RSS: proc.LiveRSS{},
	})
	sctx, stop := context.WithCancel(context.Background())
	p.stopSampler = stop
	p.goBackground(func() { p.leases.RunSampler(sctx, 2*time.Second) })
	if f := getenv(LeaseTraceEnv); f != "" {
		p.goBackground(func() { traceLeases(sctx, p.leases, f) })
	}
	if cfg.HeapLimit > 0 {
		p.admit = proc.NewAdmission(proc.AdmissionConfig{Heap: proc.RuntimeHeap{Limit: cfg.HeapLimit},
			Timing: proc.DefaultAdmissionTiming})
	}
	// A step whose remaining chain is far longer than the rest keeps half the slots from them while
	// that work fits beside it (sched.Scheduler.leadOver): a compile on the critical path ran
	// 1.4-2x slower beside a dozen members' work (JK-V11NE).
	p.sched = sched.New(sched.Config{Slots: slots, Headroom: slots / 2})
	var err error
	if p.store, err = cas.Open(filepath.Join(cfg.Home, "cache", "cas")); err != nil {
		return nil, fmt.Errorf("pipeline: %w", err)
	}
	if p.tools, err = toolchain.New(toolchain.Config{Root: filepath.Join(cfg.Home, "toolchains"), Getenv: getenv}); err != nil {
		return nil, fmt.Errorf("pipeline: %w", err)
	}
	if p.journal, err = journal.Open(filepath.Join(cfg.Home, "journal"), journalOptions(cfg.Home)); err != nil {
		return nil, fmt.Errorf("pipeline: %w", err)
	}
	if p.scratch, err = scratch.Open(cfg.Home); err != nil {
		return nil, fmt.Errorf("pipeline: temporary files: %w", err)
	}
	opened := false
	defer func() {
		if !opened {
			_ = p.scratch.Close()
		}
	}()
	// What a host or worker process held is the daemon's: one process serves every workspace.
	if getenv(MemoryLearnEnv) != "0" {
		if b := newProcessBook(p.journal); b != nil {
			p.hosts.SetMemory(b)
		}
	}
	for _, ip := range cfg.InProcess {
		p.descs = append(p.descs, ip.Descriptor)
	}
	if err := p.loadPacks(); err != nil {
		return nil, fmt.Errorf("pipeline: %w", err)
	}
	// The action cache; a job's remote tier is laid over it (jobCache). Every pack's step kinds are
	// known by now, so their records may be uploaded.
	p.tiers = newRemoteTiers(p.descs)
	if p.cache, err = action.New(filepath.Join(cfg.Home, "cache", "actions"), p.store,
		action.WithLogger(func(f string, a ...any) { log.Info(fmt.Sprintf(f, a...)) })); err != nil {
		return nil, fmt.Errorf("pipeline: %w", err)
	}
	if p.claims, err = workspace.ClaimsFromDescriptors(nil, p.descs...); err != nil {
		return nil, fmt.Errorf("pipeline: %w", err)
	}
	p.claims = p.claims.WithAbsent(p.absentPack).WithNotLoaded(p.NotLoaded)
	p.registerToolchains()
	opened = true
	return p, nil
}

// journalOptions ties running records to this process: a successor daemon leaves the runs of a
// predecessor still draining alone until that process (pid and start instant) is gone, and those of
// a daemon in another container until it lets go of its lock.
func journalOptions(home string) journal.Options {
	alive := transport.Paths(home).Alive
	return journal.Options{
		ProcessStart: proc.CurrentOwner().Start,
		OwnerAlive: func(o journal.Owner) bool {
			return proc.Owner{PID: o.PID, Start: o.Start}.AliveIn(alive)
		},
	}
}

// PackAgents is each loaded pack's agents directory (pack.json "agents"), absolute, by pack; a
// pack that names none is absent.
func (p *Pipeline) PackAgents() map[string]string {
	out := map[string]string{}
	for _, d := range p.disk {
		if d.Agents != "" {
			out[d.Pack] = filepath.Join(d.Dir, filepath.FromSlash(d.Agents))
		}
	}
	return out
}

// MemberPacks is the root of the workspace holding dir and the packs its members build with, in
// member order, each once: what the workspace's manifests and native files say, asking no pack.
// An error is a workspace that does not load.
func (p *Pipeline) MemberPacks(dir string) (string, []string, error) {
	e, _, err := p.workspace(dir)
	if err != nil {
		return "", nil, err
	}
	w, _ := e.current()
	var used []string
	for _, m := range w.MemberInfos() {
		for _, pk := range m.Packs {
			if !slices.Contains(used, pk) {
				used = append(used, pk)
			}
		}
	}
	return e.root, used, nil
}

// Signatures reports whether pack's refactoring rules say jkd changes its functions' parameters.
func (p *Pipeline) Signatures(pack string) bool {
	for _, d := range p.descs {
		if d.Pack == pack && d.Graph != nil && d.Graph.Refactor != nil {
			return d.Graph.Refactor.Signatures
		}
	}
	return false
}

// Packs names the packs this pipeline serves.
func (p *Pipeline) Packs() []string {
	var out []string
	for _, d := range p.descs {
		out = append(out, d.Pack)
	}
	return out
}

// StageKinds are the step kinds the loaded packs declare for stage (their descriptors'
// stepKinds): a build that skips the test stage's compiles the tests without running them.
func (p *Pipeline) StageKinds(stage string) []string {
	var out []string
	for _, d := range p.descs {
		for _, k := range d.StepKinds {
			if k.Stage == stage && !slices.Contains(out, k.Kind) {
				out = append(out, k.Kind)
			}
		}
	}
	return out
}

// CheckSteps is the step kinds the full check of the workspace holding dir plans that a build may
// skip, each with its label: those a loaded pack declares its check plans by default
// (StepKindDecl.CheckDefault) for a member of the workspace that uses the pack and has not turned
// it off ([<pack>] <checkKey> = false, in its jk.toml or its root's). Nil for a workspace that does
// not load.
func (p *Pipeline) CheckSteps(dir string) map[string]string {
	e, _, err := p.workspace(dir)
	if err != nil {
		return nil
	}
	w, _ := e.current()
	if w == nil {
		return nil
	}
	return checkSteps(p.descs, w, p.kindLabel)
}

// checkSteps is CheckSteps over the packs' descriptors and a loaded workspace.
func checkSteps(descs []protocol.Descriptor, w *workspace.Workspace, label func(string) string) map[string]string {
	out := map[string]string{}
	for _, d := range descs {
		for _, k := range d.StepKinds {
			if !k.CheckDefault || k.Stage != "check" {
				continue
			}
			for _, m := range w.Members() {
				if slices.Contains(m.Packs, d.Pack) && !turnedOff(w, m, d.Pack, k.CheckKey) {
					out[k.Kind] = label(k.Kind)
					break
				}
			}
		}
	}
	return out
}

// turnedOff reports whether member m sets [pack] key to false, in its jk.toml or, where it does
// not set it, its root's.
func turnedOff(w *workspace.Workspace, m *workspace.Member, pack, key string) bool {
	if key == "" {
		return false
	}
	root := w.Manifest
	if m.From != nil {
		root = m.From.Manifest
	}
	for _, mf := range []*workspace.Manifest{m.Manifest, root} {
		if mf == nil {
			continue
		}
		t, _ := mf.PackTables(pack)[pack].(map[string]any)
		if v, ok := t[key].(bool); ok {
			return !v
		}
	}
	return false
}

// kindLabel is the label a loaded pack declares for step kind ("type-check" for a kind of the
// check stage), else the kind's name past its namespace.
func (p *Pipeline) kindLabel(kind string) string {
	for _, d := range p.descs {
		for _, k := range d.StepKinds {
			if k.Kind == kind && k.Label != "" {
				return k.Label
			}
		}
	}
	if _, name, ok := strings.Cut(kind, ":"); ok {
		return name
	}
	return kind
}

// MemoryBudgetEnv is a measurement setting: the workers' memory budget as on a smaller machine
// (a size such as 16g), with no overbooking into this one's free memory.
const MemoryBudgetEnv = "JK_MEMORY_BUDGET"

// LeaseTraceEnv names a file jkd appends a line to every half second while it runs, for
// measurements: Unix ms, then the bytes reserved, charged (reservations or the larger resident
// sets), resident (the leased processes' sampled resident sets) and budgeted, and the leases
// waiting.
const LeaseTraceEnv = "JK_LEASE_TRACE"

func traceLeases(ctx context.Context, l *proc.Leases, path string) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			s := l.Snapshot()
			fmt.Fprintf(f, "%d %d %d %d %d %d\n", now.UnixMilli(), s.Reserved, s.Charged, s.Resident, s.Budget, s.Queued)
		}
	}
}

// MemoryLearnEnv=0 remembers no memory figures: every worker and child lease reserves what was
// declared, as before leases learned (measurements against that).
const MemoryLearnEnv = "JK_MEMORY_LEARN"

// memoryBook is root's remembered memory figures, nil without a journal (a nil *memoryBook must
// not become a non-nil interface).
func (p *Pipeline) memoryBook(root string) pack.MemoryBook {
	if p.getenv(MemoryLearnEnv) == "0" {
		return nil
	}
	if b := newMemoryBook(p.journal, root); b != nil {
		return b
	}
	return nil
}

// Journal is the pipeline's journal (for the daemon's history queries).
func (p *Pipeline) Journal() *journal.Journal { return p.journal }

// Workspaces are the workspaces jkd serves: the roots this process opened (for a client, a job,
// an agent's session) and those the journal keeps runs of. The HTTP routes' paths stay inside
// them (internal/front).
func (p *Pipeline) Workspaces() []string {
	p.mu.Lock()
	out := make([]string, 0, len(p.workspaces))
	for root := range p.workspaces {
		out = append(out, root)
	}
	p.mu.Unlock()
	if p.journal != nil {
		out = append(out, p.journal.Workspaces()...)
	}
	return out
}

// Close shuts every pack host and worker down (the drain's last step).
func (p *Pipeline) Close(ctx context.Context) error {
	defer p.scratch.Close() // last: hosts and workers write there
	p.stopSampler()
	p.bgCancel()
	// Uploads still queued for the remote tier get what is left of the close's time.
	p.tiers.flush(ctx)
	if err := p.flushBindings(); err != nil {
		p.log.Warn("toolchain bindings not kept", "err", err)
	}
	defer p.releaseToolchains()
	p.mu.Lock()
	p.closed = true
	ws := make([]*wsEntry, 0, len(p.workspaces))
	for _, e := range p.workspaces {
		ws = append(ws, e)
	}
	p.mu.Unlock()
	// The background work ends (its context is cancelled) and retired managers are shut down;
	// what they write lands before Close returns, not under a home its owner is removing.
	p.backgroundMu.Lock()
	p.backgroundNo = true
	p.backgroundMu.Unlock()
	waited := make(chan struct{})
	go func() { p.background.Wait(); close(waited) }()
	select {
	case <-waited:
	case <-ctx.Done():
		p.log.Warn("background work still running at close", "err", ctx.Err())
	}
	var errs []error
	for _, e := range ws {
		e.mu.Lock()
		m := e.mgr
		e.mu.Unlock()
		if m != nil {
			errs = append(errs, m.Shutdown(ctx))
		}
	}
	// The hosts and the worker pools are the daemon's, every workspace's managers refusing work now.
	p.pools.Shutdown()
	p.hosts.Shutdown(ctx)
	if p.journal != nil {
		p.journal.Synced() // the last runs' records reach the disk before jkd exits
	}
	return errors.Join(errs...)
}

// ---- workspaces ----

// workspace returns the loaded workspace of dir and the location of dir in it. A directory seen
// before is answered from the cache while its workspace's fingerprint holds (one stat per stamped
// file); otherwise the workspace is found and loaded again.
//
// dir is taken by its real path (osfile.RealPath): a workspace is one directory however it is
// reached, so a client in it through a link (macOS's /var is one, and its temporary directory is
// under it) and a client, an agent's tool call or jkd itself naming it by its own path share one
// entry, one pack host, one plan cache and one graph. Before, each spelling had its own, and facts
// a build recorded under one were not there for a question asked under the other.
func (p *Pipeline) workspace(dir string) (*wsEntry, workspace.Location, error) {
	dir = osfile.RealPath(dir)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, workspace.Location{}, rpc.Errorf(rpc.CodeShuttingDown, "jkd is stopping")
	}
	var e *wsEntry
	if root, ok := p.dirRoots[dir]; ok {
		e = p.workspaces[root]
	}
	p.mu.Unlock()
	if e != nil {
		e.mu.Lock()
		w := e.w
		e.mu.Unlock()
		if w != nil {
			if changed, err := w.Fingerprint().Changed(); err == nil && !changed {
				return e, workspace.Location{Start: dir, Root: e.root, Member: w.MemberAt(dir)}, nil
			}
		}
	}
	w, loc, err := workspace.Open(dir, workspace.LocateOptions{Load: workspace.LoadOptions{Claims: p.claims, NativeMembers: p.nativeMembers},
		Ceilings: workspace.Ceilings(p.getenv("JK_CEILING_DIRECTORIES")), Home: p.getenv(transport.UserHomeVar())})
	if err != nil {
		return nil, loc, err
	}
	if w == nil || loc.Root == "" {
		msg := fmt.Sprintf("%s is in no jk workspace or project (no %s, and no file a pack recognises%s)", dir, workspace.ManifestName, p.recognised())
		if loc.Home != "" {
			msg += fmt.Sprintf("; the search ended at your home, %s: a %s there makes it a project", loc.Home, workspace.ManifestName)
		}
		for _, f := range loc.Foreign {
			msg += "; " + f.String()
		}
		msg += p.claims.NotLoaded()
		return nil, loc, &noWorkspaceError{&workspace.Error{Msg: msg}}
	}
	p.mu.Lock()
	e = p.workspaces[loc.Root]
	if e == nil {
		e = p.newEntry(loc.Root)
		p.workspaces[loc.Root] = e
	}
	p.dirRoots[dir] = loc.Root
	p.mu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.w = w
	if e.mgr == nil || e.mgr.OutputRoot() != p.outputDir(loc.Root) {
		// The root's output tree moved (a jk.toml appeared, as after jk import, or went): the
		// manager plans under the old one, so it is replaced by one made first, and shut down
		// once the job that may still hold it ends.
		// The new manager reads the same remembered memory (the journal's, per root) and takes
		// the ceilings the old one's retries raised.
		mgr, inproc, err := p.newManager(loc.Root)
		if err != nil {
			return nil, loc, err
		}
		if e.mgr != nil {
			mgr.InheritRaised(e.mgr)
			p.retireManager(e, e.mgr)
		}
		e.mgr, e.inproc = mgr, inproc
	}
	return e, loc, nil
}

// retireManager shuts old, a manager e no longer serves through, down after the job running in
// e (which took it before it was replaced) has ended: jobs take e.run before they read e.mgr.
func (p *Pipeline) retireManager(e *wsEntry, old *pack.Manager) {
	// Its pack hosts are the daemon's: the new manager reaches the same processes, and one only
	// the old manager used is stopped with it.
	p.log.Info("the workspace's output tree moved; its pack manager is replaced", "workspace", e.root, "was", old.OutputRoot())
	shutdown := func() { shutManager(old) }
	started := p.goBackground(func() {
		// Close ends the wait (p.bg): the drain before it ended this daemon's jobs, or gave up on
		// one that did not settle, whose manager is then shut down with the rest.
		if e.run.Lock(p.bg, nil) == nil {
			defer e.run.Unlock()
		}
		shutdown()
	})
	if !started {
		shutdown() // Close has begun: no job runs on old now
	}
}

// shutManager shuts down a manager no job uses.
func shutManager(m *pack.Manager) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = m.Shutdown(ctx)
}

// goBackground runs f on a goroutine Close waits for, unless Close has begun (false; f does not
// run).
func (p *Pipeline) goBackground(f func()) bool {
	p.backgroundMu.Lock()
	defer p.backgroundMu.Unlock()
	if p.backgroundNo {
		return false
	}
	p.background.Add(1)
	go func() {
		defer p.background.Done()
		f()
	}()
	return true
}

// nativeMembers answers the workspace loader's question for a directory with no jk.toml and a
// native workspace file (go.work): the members the file names, by the pack that recognises it,
// asked through the manager of the workspace rooted there.
func (p *Pipeline) nativeMembers(packID, dir, file string) ([]string, error) {
	mgr, err := p.managerAt(dir)
	if err != nil {
		return nil, err
	}
	h, err := mgr.Host(packID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	r, err := h.WorkspaceMembers(ctx, protocol.WorkspaceMembersParams{Root: dir, File: file})
	if err != nil {
		return nil, err
	}
	var bad []string
	for _, d := range r.Diagnostics {
		if d.Severity == protocol.SeverityError {
			bad = append(bad, d.Message)
		}
	}
	if len(bad) > 0 {
		return nil, errors.New(strings.Join(bad, "; "))
	}
	return r.Members, nil
}

// managerAt is the pack manager of the workspace entry rooted at root, made (with the entry)
// when there is none yet.
func (p *Pipeline) managerAt(root string) (*pack.Manager, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, rpc.Errorf(rpc.CodeShuttingDown, "jkd is stopping")
	}
	e := p.workspaces[root]
	if e == nil {
		e = p.newEntry(root)
		p.workspaces[root] = e
	}
	p.mu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.mgr == nil {
		if err := p.attachManager(e); err != nil {
			return nil, err
		}
	}
	return e.mgr, nil
}

// attachManager gives e (locked by the caller) its pack manager: the packs on disk and in process,
// rooted at e.root.
func (p *Pipeline) attachManager(e *wsEntry) error {
	mgr, inproc, err := p.newManager(e.root)
	if err != nil {
		return err
	}
	e.mgr, e.inproc = mgr, inproc
	return nil
}

// newManager is a pack manager for the workspace at root, with every pack registered: the ones
// hosted in process (their hosts returned by pack) and the ones on disk.
func (p *Pipeline) newManager(root string) (*pack.Manager, map[string]InProcessHost, error) {
	return p.newManagerOut(root, p.outputDir(root))
}

// newManagerOut is newManager planning every member's outputs under out.
func (p *Pipeline) newManagerOut(root, out string) (*pack.Manager, map[string]InProcessHost, error) {
	if out == p.outputDir(root) {
		if err := workspace.NoteOutputDir(p.cfg.Home, root); err != nil {
			p.log.Warn("cannot note the output tree's root", "workspace", root, "err", err)
		}
	}
	registry := newRegistryFetch(creds.Store{Dir: filepath.Join(p.cfg.Home, "creds")}, p.log, p.net)
	registry.keep = p.store
	mgr := pack.New(pack.Config{
		Held:       p.cfg.Held,
		JkdVersion: p.cfg.Version, WorkspaceRoot: root, OutputRoot: out, OutputLinksInto: p.outputLinksInto(), MemoryBudget: p.cfg.MemoryBudget,
		Leases: p.leases, Containment: p.cfg.Containment, Cache: p.cache, Toolchains: resolver{p},
		PackCaches: filepath.Join(p.cfg.Home, "cache", "packs"), CAS: p.store.Root(), Home: p.cfg.Home, Tmp: p.scratch.Path,
		PlanCacheDir: filepath.Join(p.cfg.Home, "cache", "plan"), DigestDir: filepath.Join(p.cfg.Home, "cache", "digests"),
		Pressure: p.pressure, Pools: p.sharedPools(), Hosts: p.hosts, Memory: p.memoryBook(root),
		Machine: p.machine, ShedIdle: p.shedIdle,
		Fetch: registry.fetch, Put: registry.put, Login: registry.login, ForgeToken: registry.forgeToken,
		Env: p.sharedEnv, HostIdleOverride: hostIdleOverride(p.getenv), NoPlanCache: p.getenv(PlanCacheEnv) == "0",
		Logf:    func(f string, a ...any) { p.log.Info(fmt.Sprintf(f, a...), "workspace", root) },
		PackDir: p.packDir,
	})
	registry.logins = p.loginsOf(mgr)
	inproc := map[string]InProcessHost{}
	for _, ip := range p.cfg.InProcess {
		dir := ip.Dir
		if dir == "" {
			dir = p.cfg.HelperDir
		}
		h := ip.New()
		if err := mgr.RegisterInProcess(pack.InProcess{Pack: ip.Descriptor.Pack, Host: h.Serve, Dir: dir}); err != nil {
			return nil, nil, err
		}
		inproc[ip.Descriptor.Pack] = h
	}
	for _, d := range p.disk {
		if err := mgr.Register(d); err != nil {
			p.log.Warn("pack not registered", "pack", d.Pack, "err", err)
		}
	}
	return mgr, inproc, nil
}

// shedIdle asks every idle host and worker of every workspace to exit, as critical pressure
// would; it says how many went.
func (p *Pipeline) shedIdle() int {
	p.mu.Lock()
	ws := make([]*wsEntry, 0, len(p.workspaces))
	for _, e := range p.workspaces {
		ws = append(ws, e)
	}
	p.mu.Unlock()
	n := 0
	for _, e := range ws {
		if _, mgr := e.current(); mgr != nil {
			n += mgr.ShedFor(proc.PressureCritical)
		}
	}
	return n
}

// PoolsPerWorkspaceEnv=1 gives every workspace worker pools of its own (as before pools were the
// daemon's), to measure what sharing them saves.
const PoolsPerWorkspaceEnv = "JK_POOLS_PER_WORKSPACE"

func (p *Pipeline) sharedPools() *pack.Pools {
	if p.getenv(PoolsPerWorkspaceEnv) == "1" {
		return nil
	}
	return p.pools
}

// getenv reads jkd's environment through Config.LookupEnv.
func (p *Pipeline) getenv(k string) string {
	v, _ := p.cfg.LookupEnv(k)
	return v
}

func (e *wsEntry) current() (*workspace.Workspace, *pack.Manager) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.w, e.mgr
}

// ---- helpers ----

// HostIdleEnv overrides how long an idle pack host or warm worker stays up, in milliseconds,
// whatever its descriptor says: for measuring and testing what an idle-out costs.
const HostIdleEnv = "JK_PACK_HOST_IDLE_MS"

// IdleHostsEnv is how many idle out-of-process hosts of one pack the daemon keeps across its
// workspaces (pack.DefaultIdleHosts when unset; 0 keeps every one until its own idle-out, as
// before the bound): for measuring what the bound costs and saves.
const IdleHostsEnv = "JK_PACK_IDLE_HOSTS"

func idleHosts(lookup func(string) (string, bool)) int {
	v, ok := lookup(IdleHostsEnv)
	if !ok {
		return pack.DefaultIdleHosts
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 {
		return pack.DefaultIdleHosts
	}
	return n
}

// PlanCacheEnv set to 0 turns the plan cache off: every planning answer comes from the pack host.
const PlanCacheEnv = "JK_PLAN_CACHE"

// EarlyEnv set to 0 in jkd's environment runs nothing ahead of a resolve's end (pack.Early): for
// measuring what the early runs save, and a way out if one misbehaves.
const EarlyEnv = "JK_EARLY"

// runsEarly says whether a job of req may run anything ahead of its resolve's end: online, and
// not switched off. Which plans then ask, of which pack, is pack.Manager's (a lock-mode resolve of
// a verb the pack's early kinds name). Not the job's CPUs: assertj gains 6 to 14 s from early
// runs on 1, 2, 4, 6, 8 and 24 CPUs alike (e2e/BENCH.md, branch early-build), its resolve waiting
// on the network, not the cores.
func (p *Pipeline) runsEarly(req protocol.BuildRequest) bool {
	return !req.Offline && p.getenv(EarlyEnv) != "0"
}

func hostIdleOverride(getenv func(string) string) time.Duration {
	n, err := strconv.ParseInt(getenv(HostIdleEnv), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return time.Duration(n) * time.Millisecond
}

func exeName(n string) string {
	if runtime.GOOS == "windows" {
		return n + ".exe"
	}
	return n
}

// verbEffect is what a verb's job leaves for others, which decides what it does at a release tag
// whose lock its commit does not hold (runVerbOnce).
type verbEffect int

const (
	_ verbEffect = iota // a verb nobody placed: TestEveryVerbIsPlaced fails
	// makesArtifacts is a verb that makes, installs or ships what a release is: refused there.
	makesArtifacts
	// checksOnly is a verb whose answer is its own: it runs there as a snapshot, and whatever it
	// packages on the way is named for one.
	checksOnly
	// takesBack is a verb that removes a release and makes nothing: it runs there as it is.
	takesBack
)

// plannableVerb is a verb planned through the packs.
type plannableVerb struct {
	name   string
	effect verbEffect
	// delivers is a verb that exists for one thing its packs mark (protocol.Action.Delivers): a job
	// of it that would make none is refused (undelivered).
	delivers bool
}

// plannables is the one list of job kinds jkd runs (the MCP build tool and the front take theirs
// from Verbs), each with its effect.
var plannables = []plannableVerb{
	{name: "build", effect: makesArtifacts}, {name: "test", effect: checksOnly}, {name: "run", effect: checksOnly},
	{name: "compile", effect: checksOnly}, {name: "check", effect: checksOnly}, {name: "vet", effect: checksOnly},
	{name: "lint", effect: checksOnly}, {name: "package", effect: makesArtifacts}, {name: "dist", effect: makesArtifacts},
	{name: "format", effect: checksOnly}, {name: "lock", effect: checksOnly},
	{name: "install", effect: makesArtifacts, delivers: true}, {name: "publish", effect: makesArtifacts, delivers: true},
	{name: "uninstall", effect: takesBack},
	{name: "native", effect: makesArtifacts, delivers: true}, {name: "docs", effect: makesArtifacts, delivers: true},
	{name: "assemble", effect: makesArtifacts, delivers: true}, {name: "image", effect: makesArtifacts, delivers: true},
	{name: "guard", effect: checksOnly}, {name: "audit", effect: checksOnly}, {name: "deny", effect: checksOnly},
}

// effectOf is verb's effect, 0 for a verb jkd does not run.
func effectOf(verb string) verbEffect {
	for _, v := range plannables {
		if v.name == verb {
			return v.effect
		}
	}
	return 0
}

// Verbs are the job kinds the pipeline plans and runs.
func Verbs() []string {
	out := make([]string, len(plannables))
	for i, v := range plannables {
		out[i] = v.name
	}
	return out
}

// delivers reports whether verb exists for one thing its packs mark (protocol.Action.Delivers).
func delivers(verb string) bool {
	return slices.ContainsFunc(plannables, func(v plannableVerb) bool { return v.name == verb && v.delivers })
}

func isPlannable(verb string) bool { return effectOf(verb) != 0 }

func since(t time.Time) int64 { return time.Since(t).Milliseconds() }

// recognised is ", such as <a>, <b>" naming the files the loaded packs mark a member by (their
// truth, marker and build native files), for an error; "" when none.
func (p *Pipeline) recognised() string {
	var names []string
	for _, d := range p.descs {
		for _, f := range d.NativeFiles {
			if (f.Role == workspace.RoleTruth || f.Role == workspace.RoleMarker || f.Role == workspace.RoleBuild) && !slices.Contains(names, f.Pattern) {
				names = append(names, f.Pattern)
			}
		}
	}
	if len(names) == 0 {
		return ""
	}
	slices.Sort(names)
	return ", such as " + strings.Join(names, ", ")
}
