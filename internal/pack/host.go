package pack

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/internal/trust"
	"jumpkick.build/jk/protocol"
)

// DefaultHostMemory is the lease of a pack host process whose descriptor names none.
const DefaultHostMemory = 256 * proc.MiB

// HostError says a pack host (or worker) went away while jkd waited on it.
type HostError struct {
	Pack   string
	Method string
	How    string // "exited with code 3; last stderr: ..."
}

func (e *HostError) Error() string {
	return fmt.Sprintf("pack host %s %s during %s", e.Pack, e.How, e.Method)
}

// Host is one pack's host. It is started on first use, kept warm, shut down when idle, and
// started again on the next use after it exited or crashed. Its methods are safe for concurrent
// use.
type Host struct {
	m      *Manager
	name   string
	disk   *Descriptor
	inproc *InProcess

	mu       sync.Mutex
	ep       *hostConn
	starting chan struct{}
	// yieldOnStart is a yield the lease ledger asked while the host was starting (its lease
	// granted, its describe not yet answered): the run that starts takes it as asked while busy.
	// The ledger asks each lease once, so one dropped here was never asked again and the room
	// waited for the idle bound (ticket JK-ZTP8N).
	yieldOnStart bool
	inflight     int
	lastUsed     time.Time
	starts       int
	lastGone     string
	known        *protocol.Descriptor // the last descriptor the host gave
	runtime      string               // the toolchain home the host last started on

	subs sync.Map // token -> func(protocol.PackEventParams)
	// off is what is in flight on the host that asked for no network (fetch/get refuses for it).
	off offlineCalls
	// served is the worker of a pool the host serves itself (WorkerLaunch.ServedBy "host"), which
	// the host's worker/* notifications and requests reach.
	served atomic.Pointer[worker]
	// runDir, when set, is the directory the pack runs from instead of disk.Dir (Config.PackDir).
	runDir atomic.Pointer[string]
}

type hostConn struct {
	*endpoint
	desc  protocol.Descriptor
	grant *proc.Grant
	// mem is what jkd learns from the host process (learn.go): its peak, remembered when it
	// ends, and its ceiling, which a death of memory while it served a pool raises. Nil in process.
	mem   *workerMemory
	calls atomic.Int64
	// phases moves the host's reservation with what it serves (hostphase.go); nil in process.
	phases *hostPhases
	// yield is set when the lease ledger asked this run of the host to exit while it was busy: it
	// exits when its last request ends (Host.release). Under Host.mu.
	yield bool
}

// memoryKey is the memory key of pack's host process: "<pack>/<its name>", "<pack>/host"
// when its descriptor names none.
func (h *Host) memoryKey() string {
	if n := h.processName(); n != "" {
		return workerMemoryKey(h.name, n)
	}
	return workerMemoryKey(h.name, "host")
}

// hostLease is a host process's ceiling and what jkd learns under key (learn.go), and the
// reservation it starts with: the ceiling is declared (hostMemory), or what a retry raised it to
// after the host died of memory serving a pool, within the ledger's budget and the host's
// maxBytes; the reservation is the largest remembered peak of the host, scaled by its ceiling as a
// worker's is by its size, plus the margin, within minBytes and the ceiling, and with nothing
// remembered the host's declared size for one slot (firstReservation): a planning-only command
// is admitted beside a running build on a small machine, and the ledger charges what it holds.
func (m *Manager) hostLease(key string, declared int64, spec protocol.MemorySpec) (*workerMemory, int64) {
	samples := m.recall(key)
	mem, raisedNow := m.ceilingFor(key, declared, samples)
	limit := m.memoryLimit("", nil)
	if mx := spec.MaxBytes; mx > 0 && (limit <= 0 || mx < limit) {
		limit = mx
	}
	if limit > 0 && mem > limit {
		mem = max(declared, limit)
	}
	reserved := reservation(firstReservation(spec, mem, raisedNow), mem, spec.MinBytes, samples, mem)
	return &workerMemory{key: key, base: mem, ceiling: mem, raised: raisedNow, oom: spec.OutOfMemory, limit: limit}, reserved
}

// hostDeclared is the size a host of key launches at under spec (hostMemory): sized to the machine
// now, never under what the host is remembered to need because others hold its free memory.
func (m *Manager) hostDeclared(key string, spec protocol.MemorySpec) int64 {
	return hostMemory(spec, m.cfg.Leases.SlotCap(), m.cfg.Leases.CapacityBytes(),
		rememberedNeed(m.recall(key), spec.MinBytes), m.cfg.HostMemory())
}

// remember records what the host process held at most, before its lease goes back.
func (h *Host) remember(c *hostConn) {
	if c.grant == nil || c.mem == nil {
		return
	}
	c.phases.remember()
	if peak := c.grant.Peak(); h.m.rememberPeak(c.mem, peak) {
		h.m.logf("%s: peak %s resident of a %s ceiling remembered", h.label(), proc.FormatBytes(peak), proc.FormatBytes(c.mem.ceiling))
	}
}

// HostStatus is a host as a status line reads it.
type HostStatus struct {
	Pack     string
	Name     string // the descriptor's name for the host process ("" when it gives none)
	Running  bool
	PID      int // 0 in process
	Inflight int
	Starts   int
	LastGone string // how the last run of it ended, when it ended on its own
	// Workspace is the root of the workspace the host serves (each workspace has its own).
	Workspace string
	// RSSBytes is the host process's resident set at the ledger's last sample (0 in process).
	RSSBytes int64
}

// Name is the pack's name.
func (h *Host) Name() string { return h.name }

// label is the host process as jkd's log names it: the descriptor's name for it, else "pack host
// <pack>".
func (h *Host) label() string {
	if n := h.processName(); n != "" {
		return n + " (pack " + h.name + ")"
	}
	return "pack host " + h.name
}

// processName is the descriptor's name for the host process, "" when it gives none.
func (h *Host) processName() string {
	if h.disk != nil {
		return h.disk.Host.Name
	}
	return ""
}

// Status reads the host's state.
func (h *Host) Status() HostStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := HostStatus{Pack: h.name, Name: h.processName(), Inflight: h.inflight, Starts: h.starts, LastGone: h.lastGone}
	if h.m != nil {
		s.Workspace = h.m.cfg.WorkspaceRoot
	}
	if h.ep != nil && h.ep.alive() {
		s.Running, s.PID = true, h.ep.pid
		if h.ep.grant != nil {
			s.RSSBytes = h.ep.grant.Resident()
		}
	}
	return s
}

// Describe returns the host's descriptor, starting the host if it is not running.
func (h *Host) Describe(ctx context.Context) (protocol.Descriptor, error) {
	c, err := h.acquire(ctx)
	if err != nil {
		return protocol.Descriptor{}, err
	}
	h.release()
	return c.desc, nil
}

// Call sends any pack-contract request (toolchain/*, test/collect, graph/extract, ...). The
// host is started if needed; a host that dies during the call fails it with a *HostError.
func (h *Host) Call(ctx context.Context, method string, params, result any) error {
	c, err := h.acquire(ctx)
	if err != nil {
		return err
	}
	defer h.release()
	c.calls.Add(1)
	defer h.off.begin("", offlineParams(params))()
	return h.wrap(ctx, c, method, c.conn.Call(ctx, method, withRoot(params, h.m.cfg.WorkspaceRoot), result))
}

// ReadMember is member/read.
func (h *Host) ReadMember(ctx context.Context, p protocol.MemberReadParams) (protocol.MemberReadResult, error) {
	var r protocol.MemberReadResult
	err := h.Call(ctx, "member/read", p, &r)
	return r, err
}

// ResolveTool is tool/resolve.
func (h *Host) ResolveTool(ctx context.Context, p protocol.ToolResolveParams) (protocol.ToolResolveResult, error) {
	var r protocol.ToolResolveResult
	err := h.Call(ctx, "tool/resolve", p, &r)
	return r, err
}

// WorkspaceMembers is workspace/members.
func (h *Host) WorkspaceMembers(ctx context.Context, p protocol.WorkspaceMembersParams) (protocol.WorkspaceMembersResult, error) {
	var r protocol.WorkspaceMembersResult
	err := h.Call(ctx, "workspace/members", p, &r)
	return r, err
}

// Resolve is deps/resolve; onEvent (may be nil) hears the pack/event notifications of the call.
func (h *Host) Resolve(ctx context.Context, p protocol.ResolveParams, onEvent func(protocol.PackEventParams)) (protocol.ResolveResult, error) {
	var r protocol.ResolveResult
	err := h.tokenCall(ctx, "deps/resolve", p.Offline, func(tok string) any { p.Token = tok; return p }, &r, onEvent)
	return r, err
}

// PlanActions is plan/actions; onEvent (may be nil) hears the call's pack/event notifications.
func (h *Host) PlanActions(ctx context.Context, p protocol.PlanParams, onEvent func(protocol.PackEventParams)) (protocol.PlanResult, error) {
	var r protocol.PlanResult
	err := h.tokenCall(ctx, "plan/actions", p.Request != nil && p.Request.Offline, func(tok string) any { p.Token = tok; return p }, &r, onEvent)
	return r, err
}

// tokenCall sends a streaming request with a token chosen here ("r" and the call's number on this
// connection), routing the pack/event notifications that carry it to onEvent. An offline call's
// token is refused every fetch/get it sends.
func (h *Host) tokenCall(ctx context.Context, method string, offline bool, params func(token string) any, result any, onEvent func(protocol.PackEventParams)) error {
	c, err := h.acquire(ctx)
	if err != nil {
		return err
	}
	defer h.release()
	tok := "r" + strconv.FormatInt(c.calls.Add(1), 10)
	if onEvent != nil {
		h.subs.Store(tok, onEvent)
		defer h.subs.Delete(tok)
	}
	defer h.off.begin(tok, offline)()
	defer h.off.withEnv(tok, JobEnvOf(ctx))()
	return h.wrap(ctx, c, method, c.conn.Call(ctx, method, withRoot(params(tok), h.m.cfg.WorkspaceRoot), result))
}

func (h *Host) wrap(ctx context.Context, c *hostConn, method string, err error) error {
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, rpc.ErrClosed):
		return &HostError{Pack: h.name, Method: method, How: c.gone()}
	default:
		return fmt.Errorf("pack %s: %s: %w", h.name, method, err)
	}
}

// Stop shuts the host down (pack/shutdown, then a stop) if it runs. The next use starts it again.
func (h *Host) Stop(ctx context.Context) {
	h.mu.Lock()
	c := h.ep
	h.ep = nil
	h.mu.Unlock()
	if c != nil {
		h.stopConn(ctx, c)
	}
}

func (h *Host) stopConn(ctx context.Context, c *hostConn) {
	grace := 5 * time.Second
	if d, ok := ctx.Deadline(); ok {
		grace = time.Until(d)
	}
	c.shutdown("pack/shutdown", grace)
	h.remember(c)
	if c.grant != nil {
		c.grant.Release()
	}
}

// acquire returns the running host, starting it if needed, and counts a call in flight.
func (h *Host) acquire(ctx context.Context) (*hostConn, error) {
	h.mu.Lock()
	for {
		if h.m.isClosed() {
			h.mu.Unlock()
			return nil, fmt.Errorf("pack %s: %w", h.name, ErrShutDown)
		}
		if h.ep != nil && h.ep.alive() {
			h.inflight++
			if planHoldsFrom(ctx).take(h) {
				h.inflight++ // the plan's hold, let go when the plan ends
			}
			c := h.ep
			h.mu.Unlock()
			return c, nil
		}
		if h.starting != nil {
			ch := h.starting
			h.mu.Unlock()
			select {
			case <-ch:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			h.mu.Lock()
			continue
		}
		dead := h.ep
		h.ep = nil
		ch := make(chan struct{})
		h.starting = ch
		h.mu.Unlock()
		if dead != nil {
			h.reap(dead)
		}
		c, err := h.start(ctx)
		h.mu.Lock()
		h.starting = nil
		close(ch)
		yield := h.yieldOnStart
		h.yieldOnStart = false
		if err != nil {
			h.mu.Unlock()
			return nil, err
		}
		c.yield = yield
		h.ep = c
		h.starts++
		d := c.desc
		h.known = &d
	}
}

// descriptor is the host's last descriptor, without starting it again when it was described
// before (workers outlive an idle host).
func (h *Host) descriptor(ctx context.Context) (protocol.Descriptor, error) {
	h.mu.Lock()
	d := h.known
	h.mu.Unlock()
	if d != nil {
		return *d, nil
	}
	return h.Describe(ctx)
}

// planHolds are the hosts one plan has called, each held (counted in flight) from its first call
// until the plan ends: a host answers plan/actions from what member/read and deps/resolve told it,
// so one that exited between them (asked to yield by a waiting lease, or past the idle bound,
// while a group root's members plan at once) came back without them ("member . was not read").
// A plan answered from the plan cache calls no host and holds none.
type planHolds struct {
	mu    sync.Mutex
	ended bool
	held  []*Host
}

type planHoldsKey struct{}

func withPlanHolds(ctx context.Context, ph *planHolds) context.Context {
	return context.WithValue(ctx, planHoldsKey{}, ph)
}

func planHoldsFrom(ctx context.Context) *planHolds {
	ph, _ := ctx.Value(planHoldsKey{}).(*planHolds)
	return ph
}

// take says whether h is to be held for the plan: its first call in a plan not yet ended. Called
// with h.mu held.
func (ph *planHolds) take(h *Host) bool {
	if ph == nil {
		return false
	}
	ph.mu.Lock()
	defer ph.mu.Unlock()
	if ph.ended || slices.Contains(ph.held, h) {
		return false
	}
	ph.held = append(ph.held, h)
	return true
}

// end lets go of every host the plan holds; a call after it holds nothing more.
func (ph *planHolds) end() {
	ph.mu.Lock()
	held := ph.held
	ph.ended, ph.held = true, nil
	ph.mu.Unlock()
	for _, h := range held {
		h.release()
	}
}

// Hold keeps the host running until release is called, starting it if it is not: a caller whose
// later calls rely on what earlier ones told the host (the members a plan read, then a model of
// them) holds it across the work between, so the host does not idle out and come back empty. An
// idle bound shorter than that work (a sync laying packages down over a slow network) made a Mac's
// jk ide fail with "member lib was not read" (ticket JK-EW7EM). release may be called more than once.
func (h *Host) Hold(ctx context.Context) (release func(), err error) {
	if _, err := h.acquire(ctx); err != nil {
		return nil, err
	}
	var once sync.Once
	return func() { once.Do(h.release) }, nil
}

// Ready starts the host if it is not running, which may wait for a memory lease, and holds it
// until release is called; call sends a request to that same running host and never starts one
// (a host that died since fails it with a *HostError). A caller that will ask under a lock others
// wait on readies the host first, outside the lock: a host start waits for room that the waiters'
// own held hosts may be keeping, and they let it go only once the lock does (ticket JK-ZTP8N).
// release may be called more than once.
func (h *Host) Ready(ctx context.Context) (call func(ctx context.Context, method string, params, result any) error, release func(), err error) {
	c, err := h.acquire(ctx)
	if err != nil {
		return nil, nil, err
	}
	var once sync.Once
	call = func(ctx context.Context, method string, params, result any) error {
		c.calls.Add(1)
		defer h.off.begin("", offlineParams(params))()
		return h.wrap(ctx, c, method, c.conn.Call(ctx, method, withRoot(params, h.m.cfg.WorkspaceRoot), result))
	}
	return call, func() { once.Do(h.release) }, nil
}

// CatalogIndex is kind's catalog as the pack's host answers it (toolchain/catalog), for the
// toolchain service: host names the host, readied (started and held) before the service takes
// its catalog lock and asked under it.
func CatalogIndex(host func() (*Host, error), kind string, plat protocol.Platform) toolchain.PackIndex {
	return func(ctx context.Context) (func(context.Context) (protocol.CatalogResult, error), func(), error) {
		h, err := host()
		if err != nil {
			return nil, nil, err
		}
		call, release, err := h.Ready(ctx)
		if err != nil {
			return nil, nil, err
		}
		ask := func(ctx context.Context) (protocol.CatalogResult, error) {
			var res protocol.CatalogResult
			err := call(ctx, "toolchain/catalog", protocol.CatalogParams{Kind: kind, Platform: plat}, &res)
			return res, err
		}
		return ask, release, nil
	}
}

func (h *Host) release() {
	h.mu.Lock()
	h.inflight--
	h.lastUsed = h.m.cfg.Clock.Now()
	c := h.ep
	if c == nil || h.inflight > 0 || !c.yield {
		h.mu.Unlock()
		return
	}
	h.ep = nil
	h.mu.Unlock()
	h.m.logf("%s asked to exit while busy is idle: shutting down", h.label())
	go h.stopConn(context.Background(), c)
}

// reap settles a host that ended on its own: its lease goes back, and how it ended is kept.
func (h *Host) reap(c *hostConn) {
	how := c.gone()
	c.close()
	h.remember(c)
	if c.grant != nil {
		c.grant.Release()
	}
	h.mu.Lock()
	h.lastGone = how
	h.mu.Unlock()
	h.m.logf("%s %s", h.label(), how)
}

// registryMethods registers what jkd serves a pack's host and workers to reach a package
// registry under jkd's credentials: fetch/get (Config.Fetch, into the pack's cache directory) and
// fetch/put (Config.Put). Both are refused, sending nothing, when jkd is offline or the request
// they serve asked for no network (off: by its token, or while an offline call that carries none
// is in flight on the connection). With a Config.Home it also serves trust/plugins: the plugin
// trust list under <Home>/state, checked and read by jkd.
func (m *Manager) registryMethods(pack string, off *offlineCalls) func(*rpc.Mux) {
	return func(mux *rpc.Mux) {
		if cache := m.packCache(pack); m.cfg.Fetch != nil && cache != nil {
			dir := filepath.Join(cache.Dir, "fetch")
			mux.Register("fetch/get", rpc.Typed(func(ctx context.Context, p protocol.FetchParams) (protocol.FetchResult, error) {
				if m.cfg.Offline || off.refuses(p.Token) {
					return protocol.FetchResult{}, fmt.Errorf("fetch/get %s: offline: nothing is sent (the request asked for no network)", redactURL(p.URL))
				}
				if err := os.MkdirAll(dir, 0o755); err != nil {
					return protocol.FetchResult{}, err
				}
				// The credential path may ask this pack for a login (creds/lookup), with the job's
				// environment when the request that sent it carried one.
				return m.cfg.Fetch(WithJobEnv(WithPack(ctx, pack), off.envOf(p.Token)), dir, p)
			}))
		}
		if m.cfg.Home != "" {
			// The plugin trust list, checked and read here (trust.LoadPlugins: no other account may
			// write it, by owner and mode, or owner and ACL on Windows, which a pack's runtime may
			// not read): a pack runs a third-party plugin only if the answer lists it, and never
			// opens the file itself, so there is one check and the entries are the bytes checked.
			state := filepath.Join(m.cfg.Home, "state")
			mux.Register("trust/plugins", rpc.Typed(func(_ context.Context, _ protocol.TrustPluginsParams) (protocol.TrustPluginsResult, error) {
				r := protocol.TrustPluginsResult{File: filepath.Join(state, trust.PluginsFileName)}
				p, err := trust.LoadPlugins(state)
				if err != nil {
					r.Refused = err.Error()
					return r, nil
				}
				r.Entries = p.List()
				return r, nil
			}))
		}
		if m.cfg.Put != nil {
			mux.Register("fetch/put", rpc.Typed(func(ctx context.Context, p protocol.PutParams) (protocol.PutResult, error) {
				if m.cfg.Offline {
					return protocol.PutResult{}, fmt.Errorf("fetch/put: jkd is offline; nothing is sent")
				}
				return m.cfg.Put(ctx, p)
			}))
		}
	}
}

func (h *Host) start(ctx context.Context) (*hostConn, error) {
	m := h.m
	mux := rpc.NewMux()
	mux.Register("pack/event", rpc.Notification(func(_ context.Context, p protocol.PackEventParams) {
		if f, ok := h.subs.Load(p.Token); ok {
			f.(func(protocol.PackEventParams))(p)
		}
	}))
	cache := m.packCache(h.name)
	m.registryMethods(h.name, &h.off)(mux)
	// A pool the host serves itself: its executions' events, reports and lease requests arrive here.
	mux.Register(protocol.MethodWorkerEvent, rpc.Notification(func(_ context.Context, ev protocol.WorkerEvent) {
		if w := h.served.Load(); w != nil {
			if f, ok := w.subs.Load(ev.Exec); ok {
				f.(func(protocol.WorkerEvent))(ev)
			}
		}
	}))
	mux.Register("worker/report", rpc.Notification(func(_ context.Context, r protocol.WorkerReport) {
		if w := h.served.Load(); w != nil {
			w.report.Store(&r)
		}
	}))
	mux.Register("worker/lease", rpc.Typed(func(ctx context.Context, p protocol.WorkerLeaseParams) (protocol.WorkerLeaseResult, error) {
		w := h.served.Load()
		if w == nil {
			return protocol.WorkerLeaseResult{Refused: "the host serves no pool"}, nil
		}
		g, ok := w.growers.Load(p.Exec)
		if !ok {
			return protocol.WorkerLeaseResult{Refused: "no execution " + p.Exec + " is running"}, nil
		}
		return g.(leaseGrower)(ctx, p), nil
	}))
	mux.Register("worker/logins", rpc.Typed(func(ctx context.Context, p protocol.WorkerLoginsParams) (protocol.WorkerLoginsResult, error) {
		w := h.served.Load()
		if w == nil {
			return protocol.WorkerLoginsResult{}, fmt.Errorf("worker/logins: the host serves no pool")
		}
		return w.grantLogins(ctx, p)
	}))
	// The served worker's fetch/get names its executions: the host's own requests and the
	// worker's share one offline record (tokens "r…" and execution ids "e…" do not collide).
	spec := peerSpec{label: h.label(), tap: m.cfg.Tap}
	var grant *proc.Grant
	var mem0 *workerMemory
	if h.inproc != nil {
		spec.serve = h.inproc.Host
	} else {
		if err := h.ensureDir(ctx); err != nil {
			return nil, err
		}
		d := h.disk
		declared := m.hostDeclared(h.memoryKey(), d.Host.Memory)
		// Leases that learn (learn.go), as for a worker: the ceiling is the declared size, or what
		// a retry raised it to after the host died of memory serving a pool (the whole host, its
		// slots' memory not added again); the reservation is what the host last held.
		var reserved int64
		mem0, reserved = m.hostLease(h.memoryKey(), declared, d.Host.Memory)
		mem, raisedNow := mem0.ceiling, mem0.raised
		vals := launchVals{pack: h.dir(), memoryBytes: mem, platform: m.cfg.Platform}
		launch := d.Host.For(m.cfg.Platform)
		if d.Host.Toolchain != "" {
			var home string
			var err error
			if r, ok := m.cfg.Toolchains.(HostToolchainResolver); ok {
				home, err = r.ResolveHost(ctx, d.Host.Toolchain, d.Host.ToolchainRequest)
			} else {
				home, err = m.resolveToolchain(ctx, d.Host.Toolchain)
			}
			if err != nil {
				return nil, fmt.Errorf("pack host %s: toolchain %s: %w", h.name, d.Host.Toolchain, err)
			}
			vals.toolchain = home
			h.mu.Lock()
			h.runtime = home
			h.mu.Unlock()
		}
		g, err := m.cfg.Leases.Acquire(ctx, proc.Demand{
			Bytes: reserved, Ceiling: mem, Owner: spec.label, Resident: hostResident{h},
		})
		if err != nil {
			return nil, fmt.Errorf("pack host %s: memory lease: %w", h.name, err)
		}
		grant = g
		if reserved < mem || raisedNow {
			m.logf("%s: %s ceiling, %s reserved (remembered)", spec.label, proc.FormatBytes(mem), proc.FormatBytes(reserved))
		}
		spec.argv = vals.argv(launch.Argv)
		if launch.ArgsEnv != "" {
			if extra := envLookup(m.baseEnv(), launch.ArgsEnv); strings.TrimSpace(extra) != "" {
				spec.argv = withExtraArgs(spec.argv, extra, launch.ArgsBefore)
				m.logf("%s: %s adds %s to its launch", spec.label, launch.ArgsEnv, strings.TrimSpace(extra))
			}
		}
		spec.env = vals.environ(applyActivation(m.baseEnv(), m.homeActivation(ctx, d.Host.Toolchain, vals.toolchain)), launch.Env)
		spec.dir = h.dir()
		spec.memory = mem
		spec.onStart = func(pid int) {
			g.Watch(pid)
			m.cfg.Containment.Contain(pid, proc.WorkerCap(mem, m.cfg.Leases.CapacityBytes()), spec.label)
		}
		spec.onLine = func(line string) { m.logf("%s: %s", h.label(), line) }
	}
	ep, err := startEndpoint(spec, mux, m.logf)
	if err != nil {
		if grant != nil {
			grant.Release()
		}
		return nil, err
	}
	c := &hostConn{endpoint: ep, grant: grant, mem: mem0}
	if grant != nil && mem0 != nil {
		c.phases = newHostPhases(m, grant, mem0.key, grant.Bytes(), mem0.ceiling, h.disk.Host.Memory.MinBytes)
		c.phases.mem = mem0
	}
	c.calls.Add(1)
	err = ep.conn.Call(ctx, "pack/describe", protocol.DescribeParams{
		Contract:          protocol.ContractVersion,
		JkdVersion:        m.cfg.JkdVersion,
		MemoryBudgetBytes: m.cfg.MemoryBudget,
		Offline:           m.cfg.Offline,
		Platform:          m.cfg.Platform,
		Cache:             cache,
		Fetch:             m.cfg.Fetch != nil && cache != nil,
	}, &c.desc)
	if err == nil {
		err = validateDescriptor(h.name, c.desc)
	} else if errors.Is(err, rpc.ErrClosed) && ctx.Err() == nil {
		err = &HostError{Pack: h.name, Method: "pack/describe", How: c.gone()}
	}
	if err != nil {
		c.close()
		if grant != nil {
			grant.Release()
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("pack %s: describe: %w", h.name, err)
	}
	if h.disk != nil && h.disk.Static != nil {
		if why := staticDrift(*h.disk.Static, c.desc); why != "" {
			m.logf("pack %s: %s disagrees with the running host (%s); rebuild the pack", h.name, h.disk.Describe, why)
		}
	}
	go h.watch(c)
	return c, nil
}

// staticDrift names what a describe file says differently from the live descriptor, in the parts
// jkd uses before a host runs: claims and toolchain kinds.
func staticDrift(st, live protocol.Descriptor) string {
	var why []string
	if !reflect.DeepEqual(st.Manifest, live.Manifest) {
		why = append(why, "manifest")
	}
	if !reflect.DeepEqual(st.NativeFiles, live.NativeFiles) {
		why = append(why, "native files")
	}
	if !reflect.DeepEqual(st.Toolchains, live.Toolchains) {
		why = append(why, "toolchains")
	}
	if st.Version != live.Version {
		why = append(why, "version "+st.Version+" against "+live.Version)
	}
	return strings.Join(why, ", ")
}

// watch settles the host's lease as soon as it exits on its own.
func (h *Host) watch(c *hostConn) {
	<-c.done
	h.mu.Lock()
	mine := h.ep == c
	if mine {
		h.ep = nil
	}
	h.mu.Unlock()
	closed := c.wasClosed()
	if mine && !closed {
		h.reap(c)
	}
}

// idleFor is how long the host may sit idle; 0 keeps it until drain.
func (h *Host) idleFor() time.Duration {
	if h.inproc != nil {
		return time.Duration(h.inproc.IdleMs) * time.Millisecond
	}
	if h.m.cfg.HostIdleOverride > 0 {
		return h.m.cfg.HostIdleOverride
	}
	if h.disk.Host.IdleMs > 0 {
		return time.Duration(h.disk.Host.IdleMs) * time.Millisecond
	}
	return h.m.cfg.HostIdle
}

// reapIdle stops the host when it has been idle past its bound.
func (h *Host) reapIdle(now time.Time) {
	idle := h.idleFor()
	if idle <= 0 {
		return
	}
	h.mu.Lock()
	c := h.ep
	if c == nil || h.inflight > 0 || now.Sub(h.lastUsed) < idle {
		h.mu.Unlock()
		return
	}
	h.ep = nil
	h.mu.Unlock()
	h.m.logf("%s idle for %s: shutting down", h.label(), idle)
	h.stopConn(context.Background(), c)
}

// stopIdle stops the host when it runs and has been idle at least minIdle, saying why in the
// log (why and its arguments); true when it did.
func (h *Host) stopIdle(now time.Time, minIdle time.Duration, why string, args ...any) bool {
	h.mu.Lock()
	c := h.ep
	if c == nil || h.inflight > 0 || now.Sub(h.lastUsed) < minIdle {
		h.mu.Unlock()
		return false
	}
	h.ep = nil
	h.mu.Unlock()
	h.m.logf(why, args...)
	h.stopConn(context.Background(), c)
	return true
}

// hostResident lets the lease ledger ask a host to exit when a waiter needs its memory: at once
// when it is idle, when its last request ends when it is busy.
type hostResident struct{ h *Host }

func (r hostResident) Idle() bool {
	r.h.mu.Lock()
	defer r.h.mu.Unlock()
	return r.h.inflight == 0
}

func (r hostResident) Yield() {
	h := r.h
	h.mu.Lock()
	c := h.ep
	if c == nil {
		if h.starting != nil {
			h.yieldOnStart = true
		}
		h.mu.Unlock()
		return
	}
	if h.inflight > 0 {
		c.yield = true
		h.mu.Unlock()
		return
	}
	h.ep = nil
	h.mu.Unlock()
	h.stopConn(context.Background(), c)
}

// CheckContract says whether a peer answering contract version v can be spoken to: only one
// answering protocol.ContractVersion. jkd and the packs it ships change together before 1.0.
func CheckContract(v string) error {
	switch v {
	case protocol.ContractVersion:
		return nil
	case "":
		return fmt.Errorf("names no contract version; this jkd speaks %s", protocol.ContractVersion)
	}
	return fmt.Errorf("speaks contract %s; this jkd speaks %s", v, protocol.ContractVersion)
}

// validateDescriptor checks what jkd relies on in a pack/describe answer.
func validateDescriptor(name string, d protocol.Descriptor) error {
	var errs []string
	bad := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }
	if d.Pack != name {
		bad("describes itself as pack %q", d.Pack)
	}
	if err := CheckContract(d.Contract); err != nil {
		bad("%v", err)
	}
	switch d.Depth {
	case protocol.DepthOwn, protocol.DepthIntercept, protocol.DepthDelegate, protocol.DepthObserve:
	default:
		bad("depth %q", d.Depth)
	}
	switch d.Resolution {
	case "own", "lock-adapter", "none":
	default:
		bad("resolution %q", d.Resolution)
	}
	for _, k := range d.StepKinds {
		if !action.ValidKind(k.Kind) {
			bad("step kind %q is not <namespace>:<step>", k.Kind)
		}
	}
	pools := map[string]bool{}
	for _, w := range d.Workers {
		if w.Pool == "" || pools[w.Pool] {
			bad("worker pool %q empty or repeated", w.Pool)
		}
		pools[w.Pool] = true
		if len(w.Argv) == 0 {
			bad("worker pool %s: empty argv", w.Pool)
		}
		if w.Reuse != "warm" && w.Reuse != "single" {
			bad("worker pool %s: reuse %q", w.Pool, w.Reuse)
		}
		if w.Concurrency < 1 || w.Memory.DefaultBytes <= 0 {
			bad("worker pool %s: concurrency and memory.defaultBytes must be positive", w.Pool)
		}
		for _, s := range append(append([]string{}, w.Argv...), mapValues(w.Env)...) {
			if err := checkVars(s, launchVars); err != nil {
				bad("worker pool %s: %v", w.Pool, err)
			}
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}
