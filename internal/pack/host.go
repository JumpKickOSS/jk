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
	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/internal/trust"
	"jumpkick.build/jk/internal/webreq"
	"jumpkick.build/jk/protocol"
)

// DefaultHostMemory is the lease of a pack host process whose descriptor names none.
const DefaultHostMemory = 256 * proc.MiB

// HostError says a pack host (or worker) went away while jkd waited on it.
type HostError struct {
	Pack   string
	Method string
	How    string // "exited with code 3; last lines: ..."
}

func (e *HostError) Error() string {
	return fmt.Sprintf("pack host %s %s during %s", e.Pack, e.How, e.Method)
}

// Host is a workspace's handle on one pack's host. An out-of-process host is a process of the
// daemon's HostSet, one per identity (the pack, its directory, the toolchain home it runs on, its
// launch): every workspace whose plan needs that identity reaches the same process, and each
// request names its workspace's root (addressed), so the host keeps each workspace's state apart.
// The process is started on first use, kept warm, shut down when idle, and started again on the
// next use after it exited or crashed. An in-process host is the handle's own (Go code inside jkd,
// one per manager). Its methods are safe for concurrent use.
type Host struct {
	m      *Manager
	name   string
	disk   *Descriptor
	inproc *InProcess

	// runDir, when set, is the directory the pack runs from instead of disk.Dir (Config.PackDir).
	runDir atomic.Pointer[string]

	mu sync.Mutex
	// own is an in-process host's process (never in a HostSet); last is the process the handle
	// reached last (its status, the descriptor and runtime a plan works from).
	own, last *hostProc
}

// hostProc is one host process and what jkd keeps of it: shared by the handles of every workspace
// it serves (HostSet), or one in-process handle's own.
type hostProc struct {
	set    *HostSet // nil in process
	key    string   // its identity in the set
	name   string
	disk   *Descriptor
	inproc *InProcess
	dir    string // ${pack}
	home   string // the toolchain home it runs on ("" when its descriptor names none)

	mu sync.Mutex
	// m is the manager whose daemon-wide configuration its runs use (leases, containment, clock,
	// log): the one whose workspace started the current run.
	m        *Manager
	ep       *hostConn
	starting chan struct{}
	// yieldOnStart is a yield the lease ledger asked while the host was starting (its lease
	// granted, its describe not yet answered): the run that starts takes it as asked while busy.
	// The ledger asks each lease once, so one dropped here was never asked again and the room
	// waited for the idle bound (ticket JK-ZTP8N).
	yieldOnStart bool
	// stopping is closed when the stop of a process asked to yield while busy (release), run on
	// a goroutine of its own, has ended: stop waits for it, so a shutdown never returns with that
	// process still exiting.
	stopping chan struct{}
	inflight int
	lastUsed time.Time
	starts   int
	lastGone string
	known    *protocol.Descriptor // the last descriptor the host gave
	// descKey is what known holds for (descriptorKey): the plan cache's file keeps known under
	// it, and a later daemon takes it from there only for a process of the same key.
	descKey string
	// files are the stamps of the pack's files as they were when the running process started
	// (packStamp; "" when they moved while it did), build the build they are (Manager.PackBuild),
	// once asked.
	files, build string
	// users are the managers of the workspaces it serves, by root (the one that reached it last
	// for each); lastRoot is the root of its last request, for the status alone.
	users    map[string]*Manager
	lastRoot string
	// gone: the set dropped it (the last workspace it served shut down); a handle that still
	// points at it reaches the set's process of the identity again.
	gone bool

	// calls numbers the requests' and its served workers' executions' tokens, over every run of
	// the host.
	calls atomic.Int64
	subs  sync.Map // token -> func(protocol.PackEventParams)
	// off is what is in flight on the host that asked for no network (fetch/get refuses for it).
	off offlineCalls
	// watches are its streaming calls in flight: what jkd last heard of each and the fetches each
	// waits on, so a silent plan says what it waits on (watchSilence).
	watches callWatches
	// served is the worker of a pool the host serves itself (WorkerLaunch.ServedBy "host"), which
	// the host's worker/* notifications and requests reach.
	served atomic.Pointer[worker]
	// execs is the served worker each running execution is on, by its token, which calls numbers:
	// where a worker is offered fewer slots than run at once the host serves several, all of them
	// on this one connection.
	execs sync.Map // string → *worker
	// strays are the events that name no execution running here.
	strays strayEvents
}

// strayEvents says, once an execution, that a worker's event names one that is not running: what it
// held (a diagnostic, a line of output) reached no report. A cancelled execution's last events are
// such; of any other it is a defect.
type strayEvents struct{ said sync.Map } // the execution's token → struct{}

func (s *strayEvents) say(logf func(string, ...any), who string, ev protocol.WorkerEvent) {
	if _, before := s.said.LoadOrStore(ev.Exec, struct{}{}); !before {
		logf("%s: a %s event of execution %s was dropped: no such execution is running", who, ev.Type, ev.Exec)
	}
}

type hostConn struct {
	*endpoint
	p     *hostProc
	desc  protocol.Descriptor
	grant *proc.Grant
	// mem is what jkd learns from the host process (learn.go): its peak, remembered when it
	// ends, and its ceiling, which a death of memory while it served a pool raises. Nil in process.
	mem   *workerMemory
	calls atomic.Int64
	// phases moves the host's reservation with what it serves (hostphase.go); nil in process.
	phases *hostPhases
	// yield is set when the lease ledger asked this run of the host to exit while it was busy: it
	// exits when its last request ends (hostProc.release). Under hostProc.mu.
	yield bool
}

// release ends one call in flight on the connection's host.
func (c *hostConn) release() { c.p.release() }

// memoryKey is the memory key of pack's host process: "<pack>/<its name>", "<pack>/host"
// when its descriptor names none.
func (p *hostProc) memoryKey() string {
	if n := processName(p.disk); n != "" {
		return workerMemoryKey(p.name, n)
	}
	return workerMemoryKey(p.name, "host")
}

// hostLease is a host process's ceiling and what jkd learns under key (learn.go), and the
// reservation it starts with: the ceiling is declared (hostMemory), or what a retry raised it to
// after the host died of memory serving a pool, within the ledger's budget and the host's
// maxBytes; the reservation is the largest remembered peak of the host, scaled by its ceiling as a
// worker's is by its size, plus the margin, within minBytes and the ceiling, and with nothing
// remembered the host's declared size for one slot (firstReservation): a planning-only command
// is admitted beside a running build on a small machine, and the ledger charges what it holds.
// A host's memory is the daemon's (HostSet), whichever workspace starts it.
func (m *Manager) hostLease(key string, declared int64, spec protocol.MemorySpec) (*workerMemory, int64) {
	samples := m.recallProcess(key)
	mem, raisedNow := m.ceilingForProcess(key, declared, samples)
	limit := m.memoryLimit("", nil)
	if mx := spec.MaxBytes; mx > 0 && (limit <= 0 || mx < limit) {
		limit = mx
	}
	if limit > 0 && mem > limit {
		mem = max(declared, limit)
	}
	reserved := reservation(firstReservation(spec, mem, 0, raisedNow), mem, spec.MinBytes, samples, mem)
	return &workerMemory{key: key, base: mem, ceiling: mem, raised: raisedNow, oom: spec.OutOfMemory, limit: limit}, reserved
}

// hostDeclared is the size a host of key launches at under spec (hostMemory): sized to the machine
// now, never under what the host is remembered to need because others hold its free memory.
func (m *Manager) hostDeclared(key string, spec protocol.MemorySpec) int64 {
	return hostMemory(spec, m.cfg.Leases.SlotCap(), m.cfg.Leases.CapacityBytes(),
		rememberedNeed(m.recallProcess(key), spec.MinBytes), m.cfg.HostMemory())
}

// remember records what the host process held at most, before its lease goes back.
func (p *hostProc) remember(c *hostConn) {
	if c.grant == nil || c.mem == nil {
		return
	}
	c.phases.remember()
	m := p.manager()
	if peak := c.grant.Peak(); m.rememberPeak(c.mem, peak) {
		m.logf("%s: peak %s resident of a %s ceiling remembered", p.label(), proc.FormatBytes(peak), proc.FormatBytes(c.mem.ceiling))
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
	// Workspace is the root of the workspace the host process served last (one process serves
	// every workspace of its identity).
	Workspace string
	// RSSBytes is the host process's resident set at the ledger's last sample (0 in process).
	RSSBytes int64
}

// Name is the pack's name.
func (h *Host) Name() string { return h.name }

// label is the host process as jkd's log names it: the descriptor's name for it, else "pack host
// <pack>".
func (h *Host) label() string { return hostLabel(h.name, h.disk) }

func (p *hostProc) label() string { return hostLabel(p.name, p.disk) }

func hostLabel(name string, disk *Descriptor) string {
	if n := processName(disk); n != "" {
		return n + " (pack " + name + ")"
	}
	return "pack host " + name
}

// processName is the descriptor's name for the host process, "" when it gives none.
func processName(disk *Descriptor) string {
	if disk != nil {
		return disk.Host.Name
	}
	return ""
}

func (p *hostProc) manager() *Manager {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.m
}

// current is the process the handle reached last (an in-process host's own), nil before any.
func (h *Host) current() *hostProc {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.own != nil {
		return h.own
	}
	return h.last
}

// Status reads the host's state: the process the handle reached last.
func (h *Host) Status() HostStatus {
	s := HostStatus{Pack: h.name, Name: processName(h.disk)}
	if h.m != nil {
		s.Workspace = h.m.cfg.WorkspaceRoot
	}
	p := h.current()
	if p == nil {
		return s
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	s.Inflight, s.Starts, s.LastGone = p.inflight, p.starts, p.lastGone
	if p.lastRoot != "" && p.set != nil {
		s.Workspace = p.lastRoot
	}
	if p.ep != nil && p.ep.alive() {
		s.Running, s.PID = true, p.ep.pid
		if p.ep.grant != nil {
			s.RSSBytes = p.ep.grant.Resident()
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
	c.release()
	return c.desc, nil
}

// Call sends any pack-contract request (toolchain/*, test/collect, graph/extract, ...). The
// host is started if needed; a host that dies during the call fails it with a *HostError.
func (h *Host) Call(ctx context.Context, method string, params, result any) error {
	c, err := h.acquire(ctx)
	if err != nil {
		return err
	}
	defer c.release()
	return h.send(ctx, c, method, params, result)
}

// send sends one request on a connection the caller holds, under a token of its own (opening).
func (h *Host) send(ctx context.Context, c *hostConn, method string, params, result any) error {
	tok, end := h.opening(ctx, c, params)
	defer end()
	return h.wrap(ctx, c, method, c.conn.Call(ctx, method, addressed(params, h.m.cfg.WorkspaceRoot, tok), result))
}

// opening gives a request to the host its token ("r" and its number among this process's, never
// used again, by a later run of the host neither) and records, until end, the job it is for: what
// the pack asks jkd while it answers (a fetch, a login) is answered for that job's workspace, with
// its environment, and an offline one's is refused.
func (h *Host) opening(ctx context.Context, c *hostConn, params any) (tok string, end func()) {
	c.calls.Add(1)
	tok = "r" + strconv.FormatInt(c.p.calls.Add(1), 10)
	online := c.p.off.begin(tok, offlineParams(params))
	served := c.p.off.serving(tok, callJob{env: JobEnvOf(ctx), by: h.m})
	return tok, func() { served(); online() }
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
	err := h.watchedCall(ctx, "deps/resolve", p, &r, onEvent)
	return r, err
}

// PlanActions is plan/actions; onEvent (may be nil) hears the call's pack/event notifications.
func (h *Host) PlanActions(ctx context.Context, p protocol.PlanParams, onEvent func(protocol.PackEventParams)) (protocol.PlanResult, error) {
	var r protocol.PlanResult
	err := h.watchedCall(ctx, "plan/actions", p, &r, onEvent)
	return r, err
}

// watchedCall sends a streaming request, routing the pack/event notifications that carry its token
// to onEvent, and says on the log when it goes silent (watchSilence).
func (h *Host) watchedCall(ctx context.Context, method string, params, result any, onEvent func(protocol.PackEventParams)) error {
	c, err := h.acquire(ctx)
	if err != nil {
		return err
	}
	defer c.release()
	tok, ended := h.opening(ctx, c, params)
	defer ended()
	if onEvent != nil {
		c.p.subs.Store(tok, onEvent)
		defer c.p.subs.Delete(tok)
	}
	w, end := c.p.watches.begin(tok)
	defer end()
	stop := make(chan struct{})
	defer close(stop)
	go h.watchSilence(ctx, method, w, silentAfter, stop)
	return h.wrap(ctx, c, method, c.conn.Call(ctx, method, addressed(params, h.m.cfg.WorkspaceRoot, tok), result))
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

// Stop shuts the host process the handle reached last down (pack/shutdown, then a stop) if it
// runs, whichever workspaces it serves. The next use starts it again.
func (h *Host) Stop(ctx context.Context) {
	if p := h.current(); p != nil {
		p.stop(ctx)
	}
}

func (p *hostProc) stop(ctx context.Context) {
	p.mu.Lock()
	c := p.ep
	p.ep = nil
	stopping := p.stopping
	p.mu.Unlock()
	if c != nil {
		p.stopConn(ctx, c)
	}
	if stopping != nil {
		// Bounded: stopConn ends the process at its grace.
		<-stopping
	}
}

func (p *hostProc) stopConn(ctx context.Context, c *hostConn) {
	grace := 5 * time.Second
	if d, ok := ctx.Deadline(); ok {
		grace = time.Until(d)
	}
	c.shutdown("pack/shutdown", grace)
	p.remember(c)
	if c.grant != nil {
		c.grant.Release()
	}
}

// proc is the host process the handle's next call reaches: an in-process host's own; else the
// process it reached last while that one runs or starts and is still the set's (a call without a
// job's hints, a background graph pass, stays on the host the job's hints chose, as when the home
// was resolved only at a start); else the set's process of the identity the pack resolves to now
// (its directory made complete, its toolchain home hostHome's), made when no workspace reached it yet. Nothing is started.
func (h *Host) proc(ctx context.Context) (*hostProc, error) {
	if h.inproc != nil {
		return h.own, nil
	}
	if p := h.live(); p != nil {
		return p, nil
	}
	if err := h.ensureDir(ctx); err != nil {
		return nil, err
	}
	m := h.m
	d := h.disk
	var home string
	if d.Host.Toolchain != "" {
		var err error
		if home, err = m.hostHome(ctx, d.Host.Toolchain, d.Host.ToolchainRequest); err != nil {
			return nil, fmt.Errorf("pack host %s: toolchain %s: %w", h.name, d.Host.Toolchain, err)
		}
	}
	dir := h.dir()
	launch := d.Host.For(m.cfg.Platform)
	key := hostIdentity(h.name, dir, home, launch.Argv, launch.Env)
	p := m.cfg.Hosts.procFor(key, func() *hostProc {
		return &hostProc{set: m.cfg.Hosts, key: key, name: h.name, disk: d, dir: dir, home: home, m: m}
	})
	h.mu.Lock()
	h.last = p
	h.mu.Unlock()
	return p, nil
}

// hostHome is the install a pack host, or a worker pool that names a level of its own, runs on: of
// kind, satisfying request. A call with a job's environment resolves it with that job's hints. One
// without (project/info, the AGENTS.md refresh, a background graph pass, a job submitted with no
// environment) takes the one the last job's hints chose for the same request while it is still
// such an install, rather than what jkd's own environment would pick: this daemon's job, or an
// earlier daemon's (the plan cache's file keeps it, keep.go). Two installs of one version (one
// named by the client's home variable, one found by discovery) otherwise gave one workspace two
// identities: the plan-cache answers under the other were missed, and a host was started for what
// was known.
func (m *Manager) hostHome(ctx context.Context, kind, request string) (string, error) {
	r, _ := m.cfg.Toolchains.(HostToolchainResolver)
	job := JobEnvOf(ctx) != nil
	if !job {
		if home := m.memo.chosenHome(kind, request); home != "" {
			if r != nil && r.HoldsHost(ctx, kind, request, home) || r == nil && isDir(home) {
				return home, nil
			}
		}
	}
	var home string
	var err error
	if r != nil {
		home, err = r.ResolveHost(ctx, kind, request)
	} else {
		home, err = m.resolveToolchain(ctx, kind)
	}
	if err == nil && job {
		m.memo.choseHome(kind, request, home)
	}
	return home, err
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// live is the process the handle reached last when it runs or starts and the set still holds it.
func (h *Host) live() *hostProc {
	h.mu.Lock()
	p := h.last
	h.mu.Unlock()
	if p == nil || p.set == nil {
		return nil
	}
	p.set.mu.Lock()
	held := p.set.procs[p.key] == p
	p.set.mu.Unlock()
	if !held {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.gone || (p.starting == nil && (p.ep == nil || !p.ep.alive())) {
		return nil
	}
	return p
}

// hostIdentity is what makes two workspaces' host the same process: the pack, its directory, the
// toolchain home it runs on and its launch for this platform. Anything else that differs (another
// home, another launch) is another process.
func hostIdentity(pack, dir, home string, argv []string, env map[string]string) string {
	return strings.Join([]string{pack, dir, home, strings.Join(argv, "\x00"), strings.Join(envPairs(env), "\x00")}, "\x01")
}

// acquire returns the running host the handle reaches, starting it if needed, and counts a call
// in flight (released by the connection's release).
func (h *Host) acquire(ctx context.Context) (*hostConn, error) {
	for {
		p, err := h.proc(ctx)
		if err != nil {
			return nil, err
		}
		c, err := p.acquire(ctx, h)
		if errors.Is(err, errProcGone) {
			continue
		}
		if wh, _ := ctx.Value(workspaceHoldsKey{}).(*workspaceHolds); err == nil && wh != nil {
			wh.tell(ctx, c, h.m.cfg.WorkspaceRoot)
		}
		return c, err
	}
}

// errProcGone refuses a call on a process the set dropped: the caller reaches the set again.
var errProcGone = errors.New("the host process was dropped from its set")

// acquire returns the running process, starting it if needed, and counts a call in flight. h is
// the handle of the workspace that asks (nil: a worker the process serves, for no one workspace).
func (p *hostProc) acquire(ctx context.Context, h *Host) (*hostConn, error) {
	p.mu.Lock()
	for {
		if p.gone {
			p.mu.Unlock()
			return nil, errProcGone
		}
		if h != nil && h.m.isClosed() {
			p.mu.Unlock()
			return nil, fmt.Errorf("pack %s: %w", p.name, ErrShutDown)
		}
		if h != nil {
			root := h.m.cfg.WorkspaceRoot
			if p.users == nil {
				p.users = map[string]*Manager{}
			}
			p.users[root] = h.m
			p.lastRoot = root
		}
		if p.ep != nil && p.ep.alive() {
			p.inflight++
			if planHoldsFrom(ctx).take(p) {
				p.inflight++ // the plan's hold, let go when the plan ends
			}
			c := p.ep
			p.mu.Unlock()
			return c, nil
		}
		if p.starting != nil {
			ch := p.starting
			p.mu.Unlock()
			select {
			case <-ch:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			p.mu.Lock()
			continue
		}
		dead := p.ep
		p.ep = nil
		ch := make(chan struct{})
		p.starting = ch
		if h != nil {
			p.m = h.m
		}
		m := p.m
		p.mu.Unlock()
		if dead != nil {
			p.reap(dead)
		}
		// The descriptor is kept under the pack's files as they were before and after the start
		// that gave it; files that moved meanwhile keep it under no key.
		descKey, files := "", ""
		if p.set != nil {
			descKey, files = m.descriptorKey(p), packStamp(p.dir, p.disk)
		}
		p.mu.Lock()
		p.files, p.build = files, ""
		p.mu.Unlock()
		c, err := p.start(ctx, m)
		if err == nil && descKey != "" && m.descriptorKey(p) != descKey {
			descKey = ""
			p.mu.Lock()
			p.files = ""
			p.mu.Unlock()
		}
		p.mu.Lock()
		p.starting = nil
		close(ch)
		yield := p.yieldOnStart
		p.yieldOnStart = false
		if err != nil {
			p.mu.Unlock()
			return nil, err
		}
		c.yield = yield
		p.ep = c
		p.starts++
		d := c.desc
		p.known, p.descKey = &d, descKey
	}
}

// known is the descriptor the host the handle reaches gave last, without starting it (nil when
// it was never described): any workspace's describe of the same process stands.
// A process never described by this daemon takes the descriptor the plan cache's file kept for a
// process of its key (rememberedDescriptor).
func (h *Host) known(ctx context.Context) *protocol.Descriptor {
	p, err := h.proc(ctx)
	if err != nil {
		return nil
	}
	p.mu.Lock()
	d := p.known
	p.mu.Unlock()
	if d != nil || p.set == nil {
		return d
	}
	return h.m.rememberedDescriptor(h, p)
}

// runtime is the toolchain home of the host process the handle reached last ("" before any, or
// when its descriptor names none).
func (h *Host) runtime() string {
	if p := h.current(); p != nil {
		return p.home
	}
	return ""
}

// descriptor is the host's last descriptor, without starting it again when it was described
// before (workers outlive an idle host).
func (h *Host) descriptor(ctx context.Context) (protocol.Descriptor, error) {
	if d := h.known(ctx); d != nil {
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
	held  []*hostProc
}

type planHoldsKey struct{}

func withPlanHolds(ctx context.Context, ph *planHolds) context.Context {
	return context.WithValue(ctx, planHoldsKey{}, ph)
}

func planHoldsFrom(ctx context.Context) *planHolds {
	ph, _ := ctx.Value(planHoldsKey{}).(*planHolds)
	return ph
}

// take says whether p is to be held for the plan: its first call in a plan not yet ended. Called
// with p.mu held.
func (ph *planHolds) take(p *hostProc) bool {
	if ph == nil {
		return false
	}
	ph.mu.Lock()
	defer ph.mu.Unlock()
	if ph.ended || slices.Contains(ph.held, p) {
		return false
	}
	ph.held = append(ph.held, p)
	return true
}

// end lets go of every host the plan holds; a call after it holds nothing more.
func (ph *planHolds) end() {
	ph.mu.Lock()
	held := ph.held
	ph.ended, ph.held = true, nil
	ph.mu.Unlock()
	for _, p := range held {
		p.release()
	}
}

// Hold keeps the host running until release is called, starting it if it is not: a caller whose
// later calls rely on what earlier ones told the host (the members a plan read, then a model of
// them) holds it across the work between, so the host does not idle out and come back empty. An
// idle bound shorter than that work (a sync laying packages down over a slow network) made a Mac's
// jk ide fail with "member lib was not read" (ticket JK-EW7EM). release may be called more than once.
func (h *Host) Hold(ctx context.Context) (release func(), err error) {
	c, err := h.acquire(ctx)
	if err != nil {
		return nil, err
	}
	var once sync.Once
	return func() { once.Do(c.release) }, nil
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
		return h.send(ctx, c, method, params, result)
	}
	return call, func() { once.Do(c.release) }, nil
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
			err := call(ctx, "toolchain/catalog", protocol.CatalogParams{Kind: kind, Platform: plat, Proxies: netproxy.Asked(ctx)}, &res)
			return res, err
		}
		return ask, release, nil
	}
}

func (p *hostProc) release() {
	p.mu.Lock()
	p.inflight--
	p.lastUsed = p.m.cfg.Clock.Now()
	c := p.ep
	if c == nil || p.inflight > 0 || !c.yield {
		p.mu.Unlock()
		return
	}
	p.ep = nil
	m := p.m
	prev, done := p.stopping, make(chan struct{})
	p.stopping = done
	p.mu.Unlock()
	m.logf("%s asked to exit while busy is idle: shutting down", p.label())
	go func() {
		defer close(done)
		p.stopConn(context.Background(), c)
		if prev != nil {
			<-prev // an earlier process's stop still under way ends before this one says it has
		}
	}()
}

// reap settles a host that ended on its own: its lease goes back, and how it ended is kept.
func (p *hostProc) reap(c *hostConn) {
	how := c.gone()
	c.close()
	p.remember(c)
	if c.grant != nil {
		c.grant.Release()
	}
	p.mu.Lock()
	p.lastGone = how
	m := p.m
	p.mu.Unlock()
	m.logf("%s %s", p.label(), how)
}

// detach forgets m as a user of the process (its manager shut down); true when m was its last
// user and it is idle, which marks it gone.
func (p *hostProc) detach(m *Manager) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	was := false
	for root, u := range p.users {
		if u == m {
			delete(p.users, root)
			was = true
		}
	}
	if was && len(p.users) == 0 && p.inflight == 0 && p.starting == nil {
		p.gone = true
	}
	return p.gone
}

// answersFor is the manager a request the process sends is answered by: the one of the call or the
// served pool's execution its token names; for one that names neither but a workspace's root, that
// workspace's; for one that names nothing, the only workspace the process serves. An error for a
// token of nothing that runs, for a root it serves no workspace of, and for a request that names
// nothing while it serves several: guessing would hand one workspace's login to another's.
func (p *hostProc) answersFor(token, root string) (*Manager, error) {
	if m := p.off.jobOf(token).by; m != nil {
		return m, nil
	}
	if token != "" {
		return nil, fmt.Errorf("the request %s it names is not running", token)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var one *Manager
	for r, m := range p.users {
		if m.isClosed() || root != "" && r != root {
			continue
		}
		if one != nil {
			return nil, errors.New("it names no request and no workspace, and the host serves several")
		}
		one = m
	}
	if one == nil {
		return nil, errors.New("it names no request, and the host serves no workspace it could be for")
	}
	return one, nil
}

// registryMethods registers what jkd serves a pack's host and workers to reach a package
// registry under jkd's credentials: fetch/get (Config.Fetch, into the pack's cache directory) and
// fetch/put (Config.Put), each answered by the manager route finds for the request's token and root (the
// workspace it is for), with that call's job environment for the login, and refused when route finds
// none. Both are refused, sending nothing, when jkd is offline or
// the request they serve asked for no network (off: by its token, or while an offline call that
// carries none is in flight on the connection); a fetch is recorded in watches (nil: nowhere) under
// its token while it runs. job/env answers variables of that call's job environment, or all of them. With a Config.Home it also serves trust/plugins:
// the plugin trust list under <Home>/state, checked and read by jkd.
func (m *Manager) registryMethods(pack string, off *offlineCalls, watches *callWatches, route func(token, root string) (*Manager, error)) func(*rpc.Mux) {
	return func(mux *rpc.Mux) {
		if cache := m.packCache(pack); m.cfg.Fetch != nil && cache != nil {
			dir := filepath.Join(cache.Dir, "fetch")
			mux.Register("fetch/get", rpc.Typed(func(ctx context.Context, p protocol.FetchParams) (protocol.FetchResult, error) {
				u, err := route(p.Token, p.Root)
				if err != nil {
					return protocol.FetchResult{}, fmt.Errorf("fetch/get %s: %w; nothing is sent", webreq.Redact(p.URL), err)
				}
				job := off.jobOf(p.Token)
				if u.cfg.Offline || off.refuses(p.Token) {
					return protocol.FetchResult{}, fmt.Errorf("fetch/get %s: jk is offline and nothing is sent: %s", webreq.Redact(p.URL), protocol.OnlineOnce)
				}
				if err := os.MkdirAll(dir, 0o755); err != nil {
					return protocol.FetchResult{}, err
				}
				defer watches.fetching(p.Token, p.URL)()
				// The credential path may ask this pack for a login (creds/lookup), with the job's
				// environment when the request that sent it carried one.
				r, err := u.cfg.Fetch(WithPlan(WithJobEnv(WithPack(ctx, pack), job.env), job.plan), dir, p)
				return r, refusedByRegistry(err)
			}))
		}
		mux.Register("job/env", rpc.Typed(func(_ context.Context, p protocol.JobEnvParams) (protocol.JobEnvResult, error) {
			if _, err := route(p.Token, p.Root); err != nil {
				return protocol.JobEnvResult{}, err
			}
			env := off.jobOf(p.Token).env
			if p.All {
				if env == nil {
					return protocol.JobEnvResult{Vars: netproxy.Asked(context.Background()), Unknown: true}, nil
				}
				return protocol.JobEnvResult{Vars: env}, nil
			}
			r := protocol.JobEnvResult{Vars: map[string]string{}, Unknown: env == nil}
			for _, n := range p.Names {
				if v, ok := env[n]; ok {
					r.Vars[n] = v
				}
			}
			return r, nil
		}))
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
				u, err := route(p.Token, p.Root)
				if err != nil {
					return protocol.PutResult{}, fmt.Errorf("fetch/put %s: %w; nothing is sent", webreq.Redact(p.URL), err)
				}
				job := off.jobOf(p.Token)
				if u.cfg.Offline || off.refuses(p.Token) {
					return protocol.PutResult{}, fmt.Errorf("fetch/put %s: jk is offline and nothing is sent: %s", webreq.Redact(p.URL), protocol.OnlineOnce)
				}
				r, err := u.cfg.Put(WithPlan(WithJobEnv(WithPack(ctx, pack), job.env), job.plan), p)
				return r, refusedByRegistry(err)
			}))
		}
	}
}

// refusedByRegistry is err as a host or worker reads it: when a registry answered, with the status
// it answered as the error's data (protocol.FetchErrorData).
func refusedByRegistry(err error) error {
	var answered interface{ HTTPStatus() int }
	if !errors.As(err, &answered) || answered.HTTPStatus() == 0 {
		return err
	}
	data := protocol.FetchErrorData{Status: answered.HTTPStatus()}
	var login interface{ LoginSaid() string }
	if errors.As(err, &login) {
		data.Login = login.LoginSaid()
	}
	var store interface{ StoreCode() string }
	if errors.As(err, &store) {
		data.Code = store.StoreCode()
	}
	return rpc.Errorf(rpc.CodeRequestFailed, "%v", err).WithData(data)
}

// loginMethods registers what a pack's host asks jkd's login store, which jkd alone reads:
// creds/login (Config.Login) and creds/forge (Config.ForgeToken), each for the call its token names.
// A worker has neither: it is handed the logins its action declared (worker/logins).
func (p *hostProc) loginMethods(mux *rpc.Mux) {
	serving := func(ctx context.Context, token, root string) (context.Context, *Manager, error) {
		m, err := p.answersFor(token, root)
		return WithJobEnv(WithPack(ctx, p.name), p.off.jobOf(token).env), m, err
	}
	mux.Register("creds/login", rpc.Typed(func(ctx context.Context, q protocol.CredsLoginParams) (protocol.CredsLookupResult, error) {
		ctx, m, err := serving(ctx, q.Token, q.Root)
		if err != nil || m.cfg.Login == nil {
			return protocol.CredsLookupResult{}, err
		}
		l, ok, err := m.cfg.Login(ctx, q.Realm, q.URL)
		if !ok {
			return protocol.CredsLookupResult{}, err
		}
		return protocol.CredsLookupResult{Scheme: l.Scheme, Username: l.Username, Secret: l.Secret}, nil
	}))
	mux.Register("creds/forge", rpc.Typed(func(ctx context.Context, q protocol.CredsForgeParams) (protocol.CredsLookupResult, error) {
		ctx, m, err := serving(ctx, q.Token, q.Root)
		if err != nil || m.cfg.ForgeToken == nil {
			return protocol.CredsLookupResult{}, err
		}
		tok, ok, err := m.cfg.ForgeToken(ctx, q.Forge, q.Host)
		if !ok {
			return protocol.CredsLookupResult{}, err
		}
		return protocol.CredsLookupResult{Scheme: "bearer", Secret: tok}, nil
	}))
}

// executing is the served worker the execution exec runs on, nil when none does.
func (p *hostProc) executing(exec string) *worker {
	w, ok := p.execs.Load(exec)
	if !ok {
		return nil
	}
	return w.(*worker)
}

func (p *hostProc) start(ctx context.Context, m *Manager) (*hostConn, error) {
	mux := rpc.NewMux()
	mux.Register("pack/event", rpc.Notification(func(_ context.Context, ev protocol.PackEventParams) {
		p.watches.heard(ev.Token)
		if f, ok := p.subs.Load(ev.Token); ok {
			f.(func(protocol.PackEventParams))(ev)
		}
	}))
	m.registryMethods(p.name, &p.off, &p.watches, p.answersFor)(mux)
	p.loginMethods(mux)
	// A pool the host serves itself: its executions' events, reports and lease requests arrive here.
	mux.Register(protocol.MethodWorkerEvent, rpc.Notification(func(_ context.Context, ev protocol.WorkerEvent) {
		if w := p.executing(ev.Exec); w != nil {
			if f, ok := w.subs.Load(ev.Exec); ok {
				f.(func(protocol.WorkerEvent))(ev)
			}
			return
		}
		p.strays.say(m.logf, p.label(), ev)
	}))
	mux.Register("worker/report", rpc.Notification(func(_ context.Context, r protocol.WorkerReport) {
		if w := p.served.Load(); w != nil {
			w.report.Store(&r)
		}
	}))
	mux.Register("worker/lease", rpc.Typed(func(ctx context.Context, lp protocol.WorkerLeaseParams) (protocol.WorkerLeaseResult, error) {
		var g any
		if w := p.executing(lp.Exec); w != nil {
			g, _ = w.growers.Load(lp.Exec)
		}
		if g == nil {
			return protocol.WorkerLeaseResult{Refused: "no execution " + lp.Exec + " is running"}, nil
		}
		return g.(leaseGrower)(ctx, lp), nil
	}))
	mux.Register("worker/logins", rpc.Typed(func(ctx context.Context, lp protocol.WorkerLoginsParams) (protocol.WorkerLoginsResult, error) {
		w := p.executing(lp.Exec)
		if w == nil {
			return protocol.WorkerLoginsResult{}, fmt.Errorf("worker/logins: no execution %s is running", lp.Exec)
		}
		return w.grantLogins(ctx, lp)
	}))
	// The served worker's fetch/get names its executions: the host's own requests and the
	// worker's share one offline record (tokens "r…" and execution ids "e…" do not collide).
	spec := peerSpec{label: p.label(), tap: m.cfg.Tap, held: m.cfg.Held}
	var grant *proc.Grant
	var mem0 *workerMemory
	if p.inproc != nil {
		spec.serve = p.inproc.Host
	} else {
		d := p.disk
		declared := m.hostDeclared(p.memoryKey(), d.Host.Memory)
		// Leases that learn (learn.go), as for a worker: the ceiling is the declared size, or what
		// a retry raised it to after the host died of memory serving a pool (the whole host, its
		// slots' memory not added again); the reservation is what the host last held.
		var reserved int64
		mem0, reserved = m.hostLease(p.memoryKey(), declared, d.Host.Memory)
		mem, raisedNow := mem0.ceiling, mem0.raised
		vals := launchVals{pack: p.dir, toolchain: p.home, tmp: m.cfg.Tmp, memoryBytes: mem, platform: m.cfg.Platform}
		launch := d.Host.For(m.cfg.Platform)
		if err := m.machineRoom(ctx, spec.label, rememberedNeed(m.recallProcess(p.memoryKey()), d.Host.Memory.MinBytes), mem, nil); err != nil {
			return nil, fmt.Errorf("pack host %s: %w", p.name, err)
		}
		g, err := m.cfg.Leases.Acquire(ctx, proc.Demand{
			Bytes: reserved, Ceiling: mem, Owner: spec.label, Resident: hostResident{p},
		})
		if err != nil {
			return nil, fmt.Errorf("pack host %s: memory lease: %w", p.name, err)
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
		spec.argv = withRaisedLimits(spec.argv, mem0.key, &m.cfg.Hosts.raised)
		mem0.argv = spec.argv
		spec.env = vals.environ(applyActivation(m.baseEnv(), m.homeActivation(ctx, d.Host.Toolchain, p.home)), launch.Env)
		spec.dir = p.dir
		spec.memory = mem
		spec.onStart = func(pid int) {
			g.Watch(pid)
			m.cfg.Containment.Contain(pid, proc.WorkerCap(mem, m.cfg.Leases.CapacityBytes()), spec.label)
		}
		spec.killOf = m.killOf
		spec.onLine = func(line string) { m.logf("%s: %s", p.label(), line) }
	}
	ep, err := startEndpoint(spec, mux, m.logf)
	if err != nil {
		if grant != nil {
			grant.Release()
		}
		return nil, err
	}
	c := &hostConn{endpoint: ep, p: p, grant: grant, mem: mem0}
	if grant != nil && mem0 != nil {
		c.phases = newHostPhases(m, grant, mem0.key, grant.Bytes(), mem0.ceiling, p.disk.Host.Memory.MinBytes)
	}
	c.calls.Add(1)
	err = ep.conn.Call(ctx, "pack/describe", m.describeParams(p.name), &c.desc)
	if err == nil {
		err = validateDescriptor(p.name, c.desc)
	} else if errors.Is(err, rpc.ErrClosed) && ctx.Err() == nil {
		err = &HostError{Pack: p.name, Method: "pack/describe", How: c.gone()}
	}
	if err != nil {
		c.close()
		if grant != nil {
			grant.Release()
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("pack %s: describe: %w", p.name, err)
	}
	if p.disk != nil && p.disk.Static != nil {
		if why := staticDrift(*p.disk.Static, c.desc); why != "" {
			m.logf("pack %s: %s disagrees with the running host (%s); rebuild the pack", p.name, p.disk.Describe, why)
		}
	}
	if p.set != nil {
		m.logf("%s started (pid %d), %s; one process for every workspace of its identity", p.label(), ep.pid, p.identityLine())
	}
	go p.watch(c)
	return c, nil
}

// identityLine names what the process's identity holds beyond the pack, for the log.
func (p *hostProc) identityLine() string {
	if p.home == "" {
		return "from " + p.dir
	}
	return "from " + p.dir + " on " + p.home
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
func (p *hostProc) watch(c *hostConn) {
	<-c.done
	p.mu.Lock()
	mine := p.ep == c
	if mine {
		p.ep = nil
	}
	p.mu.Unlock()
	closed := c.wasClosed()
	if mine && !closed {
		p.reap(c)
	}
}

// idleFor is how long the host may sit idle; 0 keeps it until drain.
func (p *hostProc) idleFor() time.Duration {
	if p.inproc != nil {
		return time.Duration(p.inproc.IdleMs) * time.Millisecond
	}
	m := p.manager()
	if m.cfg.HostIdleOverride > 0 {
		return m.cfg.HostIdleOverride
	}
	if p.disk.Host.IdleMs > 0 {
		return time.Duration(p.disk.Host.IdleMs) * time.Millisecond
	}
	return m.cfg.HostIdle
}

// reapIdle stops the host when it has been idle past its bound.
func (p *hostProc) reapIdle(now time.Time) {
	idle := p.idleFor()
	if idle <= 0 {
		return
	}
	p.mu.Lock()
	c := p.ep
	if c == nil || p.inflight > 0 || now.Sub(p.lastUsed) < idle {
		p.mu.Unlock()
		return
	}
	p.ep = nil
	m := p.m
	p.mu.Unlock()
	m.logf("%s idle for %s: shutting down", p.label(), idle)
	p.stopConn(context.Background(), c)
}

// stopIdle stops the host when it runs and has been idle at least minIdle, saying why in the
// log (why and its arguments); true when it did.
func (p *hostProc) stopIdle(now time.Time, minIdle time.Duration, why string, args ...any) bool {
	p.mu.Lock()
	c := p.ep
	if c == nil || p.inflight > 0 || now.Sub(p.lastUsed) < minIdle {
		p.mu.Unlock()
		return false
	}
	p.ep = nil
	m := p.m
	p.mu.Unlock()
	m.logf(why, args...)
	p.stopConn(context.Background(), c)
	return true
}

// hostResident lets the lease ledger ask a host to exit when a waiter needs its memory: at once
// when it is idle, when its last request ends when it is busy, and a busy one gives back what
// the pool it serves keeps warm meanwhile.
type hostResident struct{ p *hostProc }

func (r hostResident) Idle() bool {
	r.p.mu.Lock()
	defer r.p.mu.Unlock()
	return r.p.inflight == 0
}

func (r hostResident) Yield() {
	p := r.p
	p.mu.Lock()
	c := p.ep
	if c == nil {
		if p.starting != nil {
			p.yieldOnStart = true
		}
		p.mu.Unlock()
		return
	}
	if p.inflight > 0 {
		// It exits when its last request ends; meanwhile the pool it serves gives back what it
		// keeps warm (giveBack), as the waiter needs the room now.
		c.yield = true
		m := p.m
		p.mu.Unlock()
		if w := p.served.Load(); w != nil && m != nil {
			m.giveBack(context.Background(), w, "a waiting lease needs the memory its host holds", 0)
		}
		return
	}
	p.ep = nil
	p.mu.Unlock()
	p.stopConn(context.Background(), c)
}

// CheckContract says whether a peer answering contract version v can be spoken to: only one
// answering protocol.ContractVersion. jkd and the packs it ships change together before 1.0.
func CheckContract(v string) error {
	if v == protocol.ContractVersion {
		return nil
	}
	return &ContractError{v}
}

// ContractError is a peer of another contract version than protocol.ContractVersion.
type ContractError struct{ Version string }

func (e *ContractError) Error() string {
	if e.Version == "" {
		return "names no contract version; this jkd speaks " + protocol.ContractVersion
	}
	return fmt.Sprintf("speaks contract %s; this jkd speaks %s", e.Version, protocol.ContractVersion)
}

// newer reports whether the peer's contract is a later one than this jkd's.
func (e *ContractError) newer() bool {
	number := func(v string) int {
		n, _ := strconv.Atoi(strings.TrimPrefix(v, "pack/"))
		return n
	}
	return number(e.Version) > number(protocol.ContractVersion)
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
		if w.Scope != "" && (w.Scope != protocol.ScopeWorkspace || w.ServedBy != "") {
			bad("worker pool %s: scope %q (only %q, and not on a pool the host serves)", w.Pool, w.Scope, protocol.ScopeWorkspace)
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
