package pack

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"sync"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

// ErrShutDown refuses work after Shutdown.
var ErrShutDown = errors.New("pack manager is shut down")

// ToolchainResolver turns a toolchain into the directory it is installed in. token is either a
// full toolchain token (toolchain:<kind>:<identity>, the toolchain an action names) or a bare
// kind (a pack host's runtime: any satisfying install). The toolchain store implements it.
type ToolchainResolver interface {
	Resolve(ctx context.Context, token string) (home string, err error)
}

// HostToolchainResolver is implemented by a ToolchainResolver that can also find the install a
// pack host process runs on from its descriptor's kind and request (pack.json host.toolchain and
// host.toolchainRequest), before any host has described a member. Without it the host's kind is
// resolved as a bare kind through Resolve.
type HostToolchainResolver interface {
	ResolveHost(ctx context.Context, kind, request string) (home string, err error)
	// HoldsHost reports whether home, which ResolveHost gave a job for the same kind and request (in
	// this daemon or an earlier one), is still an install that satisfies it, and makes it ready to
	// hand out as ResolveHost does.
	HoldsHost(ctx context.Context, kind, request, home string) bool
}

// ToolchainIdentifier is implemented by a ToolchainResolver that can name the install at a home
// (toolchain:<kind>:<identity>): the key of an exact action on a worker holds the identity of the
// install the worker runs on. Without it the home's path stands in.
type ToolchainIdentifier interface {
	Identify(ctx context.Context, kind, home string) (token string, err error)
}

// ToolchainResolverFunc adapts a function to ToolchainResolver.
type ToolchainResolverFunc func(ctx context.Context, token string) (string, error)

// Resolve calls f.
func (f ToolchainResolverFunc) Resolve(ctx context.Context, token string) (string, error) {
	return f(ctx, token)
}

// Config builds a Manager. Zero fields take the defaults named.
type Config struct {
	JkdVersion    string
	WorkspaceRoot string
	// Platform is the host's, in Go spellings (runtime.GOOS/GOARCH by default).
	Platform protocol.Platform
	Offline  bool
	// MemoryBudget is what pack/describe tells a host the daemon's workers may use, and the
	// capacity of the default lease ledger. 4 GiB by default.
	MemoryBudget int64
	// Leases is the daemon's memory ledger; a private one over MemoryBudget by default.
	Leases      *proc.Leases
	Containment *proc.Containment
	Toolchains  ToolchainResolver
	// Cache is the action cache. Nil runs every action (no lookups, no stores).
	Cache *action.Cache
	// PackCaches holds each pack's own cache directory (<PackCaches>/<pack>), and CAS is the
	// content-addressed store's root: what pack/describe offers every pack (DescribeParams.cache).
	// Empty offers nothing.
	PackCaches, CAS string
	// Home is the jk home hosts run with (JK_HOME): what a plan-cache input based on "home" is
	// relative to.
	Home string
	// Tmp is where hosts and workers keep their temporary files (${tmp} in a launch). Empty: the
	// system's temporary directory.
	Tmp string
	// OutputRoot holds every member's outputs: <OutputRoot>/<member>/<output path>. Default
	// <WorkspaceRoot>/target.
	OutputRoot string
	// StateRoot holds the persistent directories of actions that ask for state (Action.state).
	// Default <OutputRoot>/.state, so removing the output tree resets them.
	StateRoot string
	// OutputLinksInto are directories the user named in their own configuration (never a
	// repository's): a link on the way to an output that resolves inside one of them is accepted.
	// Any other link between the workspace root and an output refuses the action (JudgePath).
	OutputLinksInto []string
	// Fetch, when set, answers a host's fetch/get: the document at p.URL under jkd's credentials
	// for p.Realm, its body written to a new file in dir (the pack's cache directory). jkd then
	// tells every host it serves fetch (DescribeParams.fetch). It needs PackCaches.
	Fetch func(ctx context.Context, dir string, p protocol.FetchParams) (protocol.FetchResult, error)
	// Put, when set, answers a host's or worker's fetch/put: the file at p.Path sent to p.URL
	// under jkd's credentials for p.Realm (a publish).
	Put func(ctx context.Context, p protocol.PutParams) (protocol.PutResult, error)
	// Login, when set, is the login jkd holds for a request to url under realm (its store, then the
	// planning pack's creds/lookup, with the job's environment on ctx), for worker/logins, the
	// hand-over of a login to a step for a registry its action declared (Action.Logins), and for
	// creds/login, a host's own client. An error says why a login that is stored was not used.
	Login func(ctx context.Context, realm, url string) (protocol.RegistryLogin, bool, error)
	// ForgeToken, when set, answers a host's creds/forge: the token jkd holds for the git forge
	// (its id) at host, from the environment on ctx, the forge's own command or jkd's store.
	ForgeToken func(ctx context.Context, forge, host string) (token string, ok bool, err error)
	// Env is the base environment of hosts, workers and exec actions; os.Environ by default.
	Env func() []string
	// Held is what any job of the daemon declared secret: masked in what a host or worker prints, which
	// no one job's work is told apart in. Nil masks nothing.
	Held *secrets.Set
	// HostIdle is how long an idle out-of-process host stays up when its descriptor says
	// nothing (10 minutes by default); WorkerLinger the same for workers whose pool says nothing
	// (proc.DefaultLinger).
	HostIdle     time.Duration
	WorkerLinger time.Duration
	// HostIdleOverride, when positive, is how long every out-of-process host and every warm
	// worker stays up idle, whatever its descriptor says (HostIdleEnv: measurements and tests of
	// the idle-out).
	HostIdleOverride time.Duration
	// NoPlanCache asks every host for every planning answer (PlanCacheEnv=0: measurements, and a
	// way out should a cached plan ever be wrong).
	NoPlanCache bool
	// PlanCacheDir keeps the plan cache across daemons, one file per workspace and output root
	// (keep.go); DigestDir the digest memo's files, one per workspace and one for the paths
	// outside every workspace. Empty keeps them in memory only.
	PlanCacheDir, DigestDir string
	// TrimAfter is how long a warm worker sits idle before it is asked once to give memory back
	// (worker/trim); DefaultTrimAfter when zero, never when negative.
	TrimAfter time.Duration
	// ReapEvery is how often idle hosts and workers are looked at (1 s by default).
	ReapEvery time.Duration
	// Pressure, when set, is the host's memory pressure, read every PressureEvery (5 s by
	// default): under a warning hosts and workers idle a minute or more exit, under critical
	// pressure every idle one; busy ones never (ShedFor).
	Pressure      proc.PressureSource
	PressureEvery time.Duration
	Clock         proc.Clock
	Logf          func(format string, args ...any)
	// PoolMemory is the memory budget of each worker pool that has one, keyed "<pack>/<pool>" or
	// "<pool>" (WorkerMemoryEnv); read from that variable when nil.
	PoolMemory map[string]int64
	// HostMemory reads the host's memory when a worker is sized; proc.ReadHostMemory by default.
	HostMemory func() proc.HostMemory
	// Machine, when set, holds the launch of a host or worker remembered to need more memory
	// than the machine has available beside its reserve (MachineGate.WaitRoom): it waits, idle
	// processes shed (ShedIdle, else this manager's own), at most the gate's MaxWait, then starts
	// at the size it needs, saying why. Never under it: one started smaller dies of it.
	Machine  *proc.MachineGate
	ShedIdle func() int
	// Hosts, when set, is the out-of-process hosts of every manager of the same daemon, one
	// process per identity that every workspace of it reaches, the idle ones of each pack held to
	// a bound, and what jkd learns of its processes' memory (HostSet); the daemon stops it after
	// its managers (HostSet.Shutdown). Nil: the manager's own, with no bound but each host's
	// idle-out, stopped with the manager.
	Hosts *HostSet
	// Pools, when set, are worker pools shared with other managers (one per workspace) of the
	// same daemon: a worker's identity names no workspace (pack, pool, toolchain, launch), so two
	// workspaces share one set of worker processes. They are the daemon's, which shuts them down
	// after its managers (Pools.Shutdown): no manager's shutdown ends them, so a workspace whose
	// manager is made after every other one went (one retired when its output tree moved) gets
	// live pools. Nil: the manager's own, shut down with it.
	Pools *Pools
	// Tap, when set, sees every line on every host and worker connection (conformance checks,
	// wire logs).
	Tap Tap
	// Memory, when set, remembers what workers and the processes actions start held, so the next
	// run reserves that rather than what was declared, and the ceilings retries raised
	// (docs/design/leases.md). Nil learns nothing across managers.
	Memory MemoryBook
	// PackDir, when set, is where a pack on disk runs from when that is not the directory its
	// pack.json is in: a release's pack whose platform-independent part is fetched the first time
	// its host starts (internal/release, pack payloads). With fetch false it only looks ("" when
	// the pack is complete where it is, or not present yet); with fetch true it makes it present,
	// saying what it does through ctx's notes (WithNotes), or says why it cannot.
	PackDir func(ctx context.Context, d *Descriptor, fetch bool) (string, error)
}

// Manager owns the registered packs: their hosts, their worker pools, planning and execution.
type Manager struct {
	cfg Config
	// here is where the workspace is, for what the cache keeps of a report (checkout.go).
	here *checkout
	// raised holds the ceilings retries raised (learn.go).
	raised raised
	// killOf says who killed a process this manager started and contained
	// (cfg.Containment.MemoryKillOf); replaced in tests.
	killOf func(*proc.Exit) proc.MemoryKill

	// ownsHosts: the HostSet is the manager's alone (Config.Hosts nil), shut down with it.
	ownsHosts bool
	// ownsPools: the Pools are the manager's alone (Config.Pools nil), shut down with it.
	ownsPools bool

	mu     sync.Mutex
	hosts  map[string]*Host
	pools  *Pools
	closed bool

	memo *planMemo // planning answers reused without the host (plancache.go)
	// digestShards are the digest memo's files this manager reads (digestkeep.go).
	digestShards []*digestShard
	// lastReads is the read set that last matched, by stable key (action.Key -> its JSON): a
	// lookup tries it first (reads.go).
	lastReads sync.Map

	// life ends at Shutdown (stop): the reap loop, and the worker/trim calls the manager sent on
	// goroutines of its own (goBackground), counted in background, which Shutdown waits for.
	life       context.Context
	stop       context.CancelFunc
	reapDone   chan struct{}
	background sync.WaitGroup
}

// Pools are worker pools by "<pack>/<pool>", and the workers they started: per manager, or
// shared by the managers of one daemon (Config.Pools), whose owner shuts them down (Shutdown).
type Pools struct {
	mu     sync.Mutex
	pools  map[string]*proc.Pool[*worker]
	closed bool
	live   sync.Map // *worker -> struct{}: started and not yet closed
}

// NewPools returns an empty set of pools to share between managers.
func NewPools() *Pools { return &Pools{pools: map[string]*proc.Pool[*worker]{}} }

// Shutdown shuts every pool down: idle workers now, busy ones when their runs end. Their owner
// calls it after its managers' Shutdown; a pool asked for after it is refused (ErrShutDown).
func (ps *Pools) Shutdown() {
	ps.mu.Lock()
	ps.closed = true
	ps.mu.Unlock()
	var wg sync.WaitGroup
	for _, p := range ps.all() {
		wg.Go(p.Shutdown)
	}
	wg.Wait()
}

// pool is the pool of key, made with linger when there is none yet; nil after Shutdown.
func (ps *Pools) pool(key string, linger time.Duration, clock proc.Clock) *proc.Pool[*worker] {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.closed {
		return nil
	}
	p := ps.pools[key]
	if p == nil {
		p = proc.NewPool[*worker](proc.PoolConfig{Linger: linger, Clock: clock})
		ps.pools[key] = p
	}
	return p
}

func (ps *Pools) all() []*proc.Pool[*worker] {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	out := make([]*proc.Pool[*worker], 0, len(ps.pools))
	for _, p := range ps.pools {
		out = append(out, p)
	}
	return out
}

// Workers reports idle and busy workers across the pools.
func (ps *Pools) Workers() (idle, busy int) {
	for _, p := range ps.all() {
		idle += p.Idle()
		busy += p.Busy()
	}
	return idle, busy
}

// Waiting is how many runs wait for a worker's slot, or for room to start one, across the pools.
func (ps *Pools) Waiting() int {
	n := 0
	for _, p := range ps.all() {
		n += p.Waiting()
	}
	return n
}

// WorkerRSS is the resident memory of the live workers as they last reported it.
func (ps *Pools) WorkerRSS() int64 {
	var n int64
	ps.live.Range(func(k, _ any) bool {
		w := k.(*worker)
		if r := w.report.Load(); r != nil && w.Alive() {
			n += r.RSSBytes
		}
		return true
	})
	return n
}

// New returns a Manager. It starts nothing until a pack is used.
func New(cfg Config) *Manager {
	if cfg.Platform.OS == "" {
		cfg.Platform = protocol.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
	}
	if cfg.JkdVersion == "" {
		cfg.JkdVersion = "0.0.0-dev"
	}
	if cfg.MemoryBudget <= 0 {
		cfg.MemoryBudget = 4 * proc.GiB
	}
	if cfg.Clock == nil {
		cfg.Clock = proc.SystemClock()
	}
	if cfg.Leases == nil {
		budget := cfg.MemoryBudget
		cfg.Leases = proc.NewLeases(proc.LeaseConfig{
			Capacity: func() int64 { return budget },
			Slots:    func() int { return runtime.GOMAXPROCS(0) }, // the CPUs this process may use
			Clock:    cfg.Clock,
		})
	}
	if cfg.Containment == nil {
		cfg.Containment = proc.NoContainment()
	}
	if cfg.OutputRoot == "" && cfg.WorkspaceRoot != "" {
		cfg.OutputRoot = cfg.WorkspaceRoot + string(os.PathSeparator) + "target"
	}
	if cfg.StateRoot == "" && cfg.OutputRoot != "" {
		cfg.StateRoot = cfg.OutputRoot + string(os.PathSeparator) + ".state"
	}
	if cfg.HostIdle <= 0 {
		cfg.HostIdle = 10 * time.Minute
	}
	if cfg.WorkerLinger == 0 {
		cfg.WorkerLinger = proc.DefaultLinger
	}
	if cfg.TrimAfter == 0 {
		cfg.TrimAfter = DefaultTrimAfter
	}
	if cfg.ReapEvery <= 0 {
		cfg.ReapEvery = time.Second
	}
	if cfg.PressureEvery <= 0 {
		cfg.PressureEvery = 5 * time.Second
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if cfg.PoolMemory == nil {
		pm, err := ParsePoolMemory(os.Getenv(WorkerMemoryEnv))
		if err != nil {
			cfg.Logf("%v; no pool budgets", err)
		}
		cfg.PoolMemory = pm
	}
	if cfg.HostMemory == nil {
		cfg.HostMemory = proc.ReadHostMemory
	}
	ctx, cancel := context.WithCancel(context.Background())
	ownsPools := cfg.Pools == nil
	if ownsPools {
		cfg.Pools = NewPools()
	}
	ownsHosts := cfg.Hosts == nil
	if ownsHosts {
		// Its processes serve this manager alone: what they hold is remembered in its book.
		cfg.Hosts = NewHostSet(0)
		cfg.Hosts.SetMemory(cfg.Memory)
	}
	m := &Manager{
		here: newCheckout(cfg.WorkspaceRoot, cfg.OutputRoot),
		cfg:  cfg, hosts: map[string]*Host{}, pools: cfg.Pools, memo: newPlanMemo(), ownsHosts: ownsHosts, ownsPools: ownsPools,
		killOf: cfg.Containment.MemoryKillOf,
		life:   ctx, stop: cancel, reapDone: make(chan struct{}),
	}
	m.keepPlans()
	m.keepDigests()
	go m.reapLoop(ctx)
	return m
}

// Register adds an out-of-process pack from its on-disk descriptor.
func (m *Manager) Register(d Descriptor) error {
	if err := d.Validate(); err != nil {
		return err
	}
	h := &Host{m: m, name: d.Pack, disk: &d}
	if m.cfg.PackDir != nil {
		if dir, err := m.cfg.PackDir(context.Background(), &d, false); err == nil && dir != "" {
			h.runDir.Store(&dir)
		}
	}
	return m.add(h)
}

// RegisterInProcess adds a pack whose host runs inside jkd.
func (m *Manager) RegisterInProcess(p InProcess) error {
	if !packName().MatchString(p.Pack) || p.Host == nil {
		return fmt.Errorf("in-process pack %q: want a lower-case name and a host", p.Pack)
	}
	if p.Dir == "" {
		if exe, err := os.Executable(); err == nil {
			p.Dir = filepath.Dir(exe)
		}
	}
	h := &Host{m: m, name: p.Pack, inproc: &p}
	h.own = &hostProc{name: p.Pack, inproc: &p, dir: p.Dir, m: m}
	return m.add(h)
}

func (m *Manager) add(h *Host) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrShutDown
	}
	if _, dup := m.hosts[h.name]; dup {
		return fmt.Errorf("pack %s is already registered", h.name)
	}
	m.hosts[h.name] = h
	return nil
}

// Packs lists the registered packs, sorted.
func (m *Manager) Packs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Sorted(maps.Keys(m.hosts))
}

// Host returns a pack's host handle. Nothing starts until it is called.
func (m *Manager) Host(pack string) (*Host, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.hosts[pack]
	if !ok {
		return nil, fmt.Errorf("no pack named %q is registered", pack)
	}
	return h, nil
}

// Status lists every host's state, sorted by pack.
func (m *Manager) Status() []HostStatus {
	m.mu.Lock()
	hosts := make([]*Host, 0, len(m.hosts))
	for _, h := range m.hosts {
		hosts = append(hosts, h)
	}
	m.mu.Unlock()
	out := make([]HostStatus, 0, len(hosts))
	for _, h := range hosts {
		out = append(out, h.Status())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pack < out[j].Pack })
	return out
}

// Workers reports idle and busy workers across pools.
func (m *Manager) Workers() (idle, busy int) { return m.pools.Workers() }

// WorkerRSS is the resident memory of the live workers as they last reported it (worker/report,
// or the answer to worker/trim); a worker that has not reported counts nothing.
func (m *Manager) WorkerRSS() int64 { return m.pools.WorkerRSS() }

// OutputRoot is the directory the manager plans every member's outputs under.
func (m *Manager) OutputRoot() string { return m.cfg.OutputRoot }

// Shutdown is the drain: new work is refused, idle workers and every host are shut down
// (pack/shutdown, worker/shutdown), and busy workers close when their execution returns. It
// returns when the hosts are down or ctx ends.
func (m *Manager) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	hosts := make([]*Host, 0, len(m.hosts))
	for _, h := range m.hosts {
		hosts = append(hosts, h)
	}
	m.mu.Unlock()
	// What changed since the last write behind goes to the files before the hosts go (their
	// descriptors are part of the plan cache's).
	if err := m.memo.close(); err != nil {
		m.logf("plan cache: not written: %v", err)
	}
	if err := m.releaseDigests(); err != nil {
		m.logf("digest memo: not written: %v", err)
	}
	m.stop()
	<-m.reapDone
	var wg sync.WaitGroup
	// No goroutine of the manager's outlives it: closed is set, so none starts after this.
	wg.Go(m.background.Wait)
	// Shared pools are the daemon's to shut down (Config.Pools).
	if m.ownsPools {
		wg.Go(m.pools.Shutdown)
	}
	// An in-process host is the manager's own; the processes of the set serve other workspaces
	// too, and are the set's to stop (HostSet.Shutdown), unless the set is this manager's alone.
	for _, h := range hosts {
		if h.own != nil {
			wg.Add(1)
			go func() { defer wg.Done(); h.own.stop(ctx) }()
		}
	}
	if m.ownsHosts {
		wg.Add(1)
		go func() { defer wg.Done(); m.cfg.Hosts.Shutdown(ctx) }()
	} else {
		wg.Add(1)
		go func() { defer wg.Done(); m.cfg.Hosts.detach(ctx, m) }()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Manager) isClosed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

func (m *Manager) reapLoop(ctx context.Context) {
	defer close(m.reapDone)
	var lastPressure time.Time
	for {
		ch, stop := m.cfg.Clock.Timer(m.cfg.ReapEvery)
		select {
		case <-ctx.Done():
			stop()
			return
		case <-ch:
		}
		now := m.cfg.Clock.Now()
		m.mu.Lock()
		hosts := make([]*Host, 0, len(m.hosts))
		for _, h := range m.hosts {
			hosts = append(hosts, h)
		}
		m.mu.Unlock()
		pools := m.pools.all()
		for _, h := range hosts {
			if h.own != nil {
				h.own.reapIdle(now)
			}
		}
		// The set's hosts idle past their bound, then those of a pack past the daemon's bound
		// (HostSet): one pass a tick, whichever manager's loop makes it.
		m.cfg.Hosts.reap(now, m.cfg.ReapEvery)
		// Exited workers' own cgroups: their kill counts and peaks are read, the groups removed.
		m.cfg.Containment.Sweep()
		for _, p := range pools {
			p.Reap()
			p.EachIdle(func(w *worker, since time.Time) {
				m.trimIdle(w, since, now)
				if w.retire.Load() {
					// It released what it kept warm and asked to go (WorkerReport.Retire).
					w.retire.Store(false)
					m.logf("%s keeps nothing warm: retiring it", w.label)
					p.Resident(w).Yield()
				}
			})
		}
		if m.cfg.Pressure != nil && now.Sub(lastPressure) >= m.cfg.PressureEvery {
			lastPressure = now
			if lvl := m.cfg.Pressure.Level(); lvl != proc.PressureNormal {
				if n := m.ShedFor(lvl); n > 0 {
					m.logf("memory pressure %s: %d idle host(s) and worker(s) asked to exit", lvl, n)
				}
				m.giveBackAll(fmt.Sprintf("memory pressure %s", lvl))
			}
		}
	}
}

// pressureGiveBackEvery is the least time between two of a worker's give-backs under memory
// pressure: each costs a collection in the worker, and pressure lasts.
const pressureGiveBackEvery = 30 * time.Second

// giveBackAll asks every live worker, busy or idle, that ShedFor left running to give back what
// it keeps warm (giveBack), each on its own goroutine.
func (m *Manager) giveBackAll(why string) {
	m.pools.live.Range(func(k, _ any) bool {
		m.goBackground(func(ctx context.Context) { m.giveBack(ctx, k.(*worker), why, pressureGiveBackEvery) })
		return true
	})
}

// goBackground runs f on a goroutine of the manager's own: ctx ends at Shutdown, which returns
// after f has. False, and f does not run, once the manager is shut down.
func (m *Manager) goBackground(f func(ctx context.Context)) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false
	}
	m.background.Go(func() { f(m.life) })
	return true
}

// ShedFor ends idle hosts and workers as a pressure level asks: under a warning those idle
// proc.PressureWarnIdle or more, under critical pressure every idle one. Busy ones are left to
// finish. It says how many it ended.
func (m *Manager) ShedFor(level proc.PressureLevel) int {
	var minIdle time.Duration
	switch level {
	case proc.PressureWarn:
		minIdle = proc.PressureWarnIdle
	case proc.PressureCritical:
	default:
		return 0
	}
	m.mu.Lock()
	hosts := make([]*Host, 0, len(m.hosts))
	for _, h := range m.hosts {
		hosts = append(hosts, h)
	}
	m.mu.Unlock()
	pools := m.pools.all()
	n := 0
	for _, p := range pools {
		n += p.ShedFor(level)
	}
	now := m.cfg.Clock.Now()
	for _, h := range hosts {
		if p := h.current(); h.inproc == nil && p != nil && p.stopIdle(now, minIdle, "%s: memory is short; shutting it down while idle", h.label()) {
			n++
		}
	}
	return n
}

func (m *Manager) baseEnv() []string {
	if m.cfg.Env != nil {
		return m.cfg.Env()
	}
	return os.Environ()
}

func (m *Manager) resolveToolchain(ctx context.Context, token string) (string, error) {
	if m.cfg.Toolchains == nil {
		return "", errors.New("no toolchain resolver is configured")
	}
	return m.cfg.Toolchains.Resolve(ctx, token)
}

func (m *Manager) logf(format string, args ...any) { m.cfg.Logf(format, args...) }

// dir is the pack's directory: ${pack}.
func (h *Host) dir() string {
	if h.inproc != nil {
		return h.inproc.Dir
	}
	if d := h.runDir.Load(); d != nil {
		return *d
	}
	return h.disk.Dir
}

// ensureDir makes the pack's directory complete before its host starts (Config.PackDir).
func (h *Host) ensureDir(ctx context.Context) error {
	if h.inproc != nil || h.m.cfg.PackDir == nil || h.runDir.Load() != nil {
		return nil
	}
	dir, err := h.m.cfg.PackDir(ctx, h.disk, true)
	if err != nil {
		return fmt.Errorf("pack %s: %w", h.name, err)
	}
	if dir != "" {
		h.runDir.Store(&dir)
	}
	return nil
}

// packCache is what pack/describe offers a pack of jkd's caches; its directory is created.
func (m *Manager) packCache(pack string) *protocol.PackCache {
	if m.cfg.PackCaches == "" {
		return nil
	}
	dir := filepath.Join(m.cfg.PackCaches, pack)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		m.logf("pack %s: cache directory: %v", pack, err)
		return nil
	}
	return &protocol.PackCache{Dir: dir, CAS: m.cfg.CAS}
}
