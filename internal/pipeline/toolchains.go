package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/phases"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/internal/webreq"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// registerToolchains gives the toolchain service each pack's toolchain kinds, as the packs
// describe them.
func (p *Pipeline) registerToolchains() {
	for _, d := range p.descs {
		for _, k := range d.Toolchains {
			td, err := toolchain.FromProtocol(k)
			if err != nil {
				p.log.Warn("toolchain kind not registered", "pack", d.Pack, "kind", k.Kind, "err", err)
				continue
			}
			if err := p.tools.Register(td); err != nil {
				p.log.Warn("toolchain kind not registered", "pack", d.Pack, "kind", k.Kind, "err", err)
			}
		}
	}
}

// binder binds a member's toolchain requests for one job: an installed toolchain the pack's
// toolchain/select picks among the installs jkd knows (discovered on this machine, or in jk's
// store), else the download it names, installed into the store unless the job is offline.
type binder struct {
	p        *Pipeline
	offline  bool
	requests map[string]map[string]string // member -> kind -> jk.toml request, which wins
	on       func(string)                 // a line about an install in progress
	// jobEnv is the job's environment (the client's): toolchain-download read from it, then jkd's
	// own and <home>/config.toml, turns a staged role's download off (downloadsOff).
	jobEnv map[string]string
	// pins are the lock's toolchain pins: a pin that still satisfies a member's request is kept
	// (toolchain.Request.Pin), and an exact one binds.
	pins []workspace.ToolchainPin
	// staged are the role requests with a Stage that nothing installed satisfied, per member: left
	// unbound until the plan shows the member runs actions of that stage (fetchStaged); each is
	// fetched in the background meanwhile (prefetch).
	staged map[string][]stagedRequest
	// fetch holds member+"\x00"+stage of the staged requests the plan needs: bound with a download.
	fetch map[string]bool
	// needs are, by member, the toolchains the packs' plans asked for (PlanResult.Needs), bound with
	// the member's own from then on; asked are those taken once, whatever came of it.
	needs map[string][]protocol.ToolchainRequest
	asked map[string]bool
	// refused holds the kinds whose refused homes the job has said (sayRefused).
	refused sync.Map
	// looked holds the kinds whose installs the job has looked for again (installsMoved).
	looked sync.Map
}

// sayRefused notes, once a job for each kind, the homes its variables name that are no install of it: the
// job runs on another one, which nothing else says.
func (b *binder) sayRefused(ctx context.Context, bt protocol.BoundToolchain) {
	kind, identity, err := toolchain.ParseToken(bt.Toolchain)
	if err != nil || b.on == nil {
		return
	}
	if _, said := b.refused.LoadOrStore(kind, true); said {
		return
	}
	for _, x := range b.p.tools.RefusedHomes(ctx, kind, jobHints(ctx)) {
		b.on(x.String() + "; " + identity + " serves")
	}
}

// stagedRequest is a staged role request and the host whose pack asked for it.
type stagedRequest struct {
	h *pack.Host
	r protocol.ToolchainRequest
}

// prefetch downloads a staged role request nothing installed satisfies in the background, as
// soon as a plan meets it: the job does not wait for it unless its plan runs the request's stage
// (fetchStaged, which then waits for this download through bind's single flight), and a later job
// that runs the stage (the tests after a build that skipped them) finds it installed or in
// flight. It runs past the job, until the pipeline closes; once per request and install count.
func (b *binder) prefetch(ctx context.Context, h *pack.Host, r protocol.ToolchainRequest) {
	if b.offline {
		return
	}
	if no, _ := b.p.downloadsOff(pack.WithJobEnv(ctx, b.jobEnv)); no {
		return // the job's fetch path says why, if its plan runs the stage
	}
	p := b.p
	fetched := false
	bg := &binder{p: p, on: func(string) { fetched = true }}
	key := bg.memoKey(ctx, h, r, nil, false)
	p.mu.Lock()
	at, tried := p.prefetched[key]
	if tried && at == p.installs {
		p.mu.Unlock()
		return
	}
	p.prefetched[key] = p.installs
	p.mu.Unlock()
	// The job's values (its environment's hints) without its cancellation; the pipeline's.
	c, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(p.bg, cancel)
	if !p.goBackground(func() {
		defer cancel()
		defer stop()
		if _, err := bg.bind(c, h, r, nil, false); err != nil {
			if c.Err() == nil {
				p.log.Info("toolchain not fetched in the background", "kind", r.Kind, "request", r.Request, "role", r.Role, "err", err)
			}
			return
		}
		if !fetched {
			return // an install was there by now: the request another job's download answered
		}
		p.log.Info("toolchain fetched in the background", "kind", r.Kind, "request", r.Request, "role", r.Role)
	}) {
		stop()
		cancel()
	}
}

// fetchStaged marks the staged role requests whose member's plan holds actions of their stage,
// so the next Bind downloads them; it reports whether there was any (the job plans again).
func (b *binder) fetchStaged(plan *pack.Plan) bool {
	if len(b.staged) == 0 || plan == nil {
		return false
	}
	stages := map[string]bool{}
	for _, a := range plan.Actions {
		if a.Stage != "" {
			stages[a.Member+"\x00"+a.Stage] = true
		}
	}
	more := false
	for member, reqs := range b.staged {
		for _, sr := range reqs {
			k := member + "\x00" + sr.r.Stage
			if stages[k] && !b.fetch[k] {
				if b.fetch == nil {
					b.fetch = map[string]bool{}
				}
				b.fetch[k] = true
				more = true
			}
		}
	}
	b.staged = nil
	return more
}

// takeNeeds adds the toolchains plan says it needs and was not given to what Bind binds, a
// download included; it reports whether there was a new one (the job plans again). One is taken
// once: what could not be bound is not asked for again, and the plan's own error then stands.
func (b *binder) takeNeeds(plan *pack.Plan) bool {
	if plan == nil {
		return false
	}
	more := false
	for _, n := range plan.Needs {
		key := n.Member + "\x00" + n.Request.Kind + "\x00" + n.Request.Role + "\x00" + n.Request.Request
		if b.asked[key] {
			continue
		}
		if b.asked == nil {
			b.asked, b.needs = map[string]bool{}, map[string][]protocol.ToolchainRequest{}
		}
		b.asked[key] = true
		b.needs[n.Member] = append(b.needs[n.Member], n.Request)
		more = true
	}
	return more
}

// pinFor is the lock's pin of kind for member: one naming the member, else one for every member.
func (b *binder) pinFor(kind, member string) *toolchain.Pin {
	var any *toolchain.Pin
	for _, p := range b.pins {
		if p.Kind != kind {
			continue
		}
		pin := toolchain.Pin(p.Protocol())
		if slices.Contains(p.Members, member) {
			return &pin
		}
		if len(p.Members) == 0 && any == nil {
			any = &pin
		}
	}
	return any
}

// Bind implements pack.ToolchainBinder.
func (b *binder) Bind(ctx context.Context, h *pack.Host, member string, reqs []protocol.ToolchainRequest) (out []protocol.BoundToolchain, err error) {
	if phases.On() {
		defer func(t0 time.Time) {
			var bound []string
			for _, bt := range out {
				bound = append(bound, bt.Toolchain)
			}
			phases.Mark("bind", t0, "member", member, "bound", strings.Join(bound, ","))
		}(time.Now())
	}
	needed := b.needs[member]
	for i, r := range append(slices.Clip(reqs), needed...) {
		if r.Role != "" {
			// A role's request is the pack's own: neither the member's manifest request nor the
			// lock's pin (both the member's) applies, and one that cannot be bound leaves the
			// role to the member's toolchain, with a note for the member. A staged role binds
			// from what is installed until the plan shows its stage runs (fetchStaged).
			deferred := r.Stage != "" && !b.offline && !b.fetch[member+"\x00"+r.Stage]
			var bt protocol.BoundToolchain
			var err error
			if deferred {
				bt, err = b.bindInstalled(ctx, h, r)
			} else {
				off := b.offline
				if !off && (r.Stage != "" || i >= len(reqs)) {
					// The download of a staged role, or of one a plan needs, is an automatic one:
					// toolchain-download = false refuses it as it refuses a host's (the pack then
					// names what to install).
					if no, why := b.p.downloadsOff(pack.WithJobEnv(ctx, b.jobEnv)); no {
						off = true
						if b.on != nil {
							b.on(fmt.Sprintf("member %s: %s %q for its %s not downloaded: %s", member, r.Kind, r.Request, r.Role, why))
						}
					}
				}
				bt, err = b.bind(ctx, h, r, nil, off)
				if err == nil && r.Stage != "" {
					// The plan runs the stage: the jobs after bind it too.
					b.p.mu.Lock()
					delete(b.p.unbound, b.memoKey(ctx, h, r, nil, true))
					b.p.bindingsChangedLocked()
					b.p.mu.Unlock()
				}
			}
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if deferred {
					if b.staged == nil {
						b.staged = map[string][]stagedRequest{}
					}
					b.staged[member] = append(b.staged[member], stagedRequest{h: h, r: r})
					b.prefetch(ctx, h, r)
					continue
				}
				if b.on != nil {
					instead := "; the member's own serves"
					if i >= len(reqs) {
						instead = "" // the pack asked because nothing else does
					}
					b.on(fmt.Sprintf("member %s: %s %q for its %s not bound (%v)%s", member, r.Kind, r.Request, r.Role, err, instead))
				}
				continue
			}
			bt.Member, bt.Role = member, r.Role
			// What the plan needs for a role replaces what the member's read asked for it.
			out = append(slices.DeleteFunc(out, func(o protocol.BoundToolchain) bool { return o.Role == r.Role && i >= len(reqs) }), bt)
			continue
		}
		if over := b.requests[member][r.Kind]; over != "" {
			r.Request = over
		}
		bt, err := b.bind(ctx, h, r, b.pinFor(r.Kind, member), b.offline)
		if err != nil {
			return nil, err
		}
		bt.Member = member
		out = append(out, bt)
		b.sayRefused(ctx, bt)
	}
	return out, nil
}

// errStagedUnbound: nothing installed satisfies a staged role's request (bindInstalled).
var errStagedUnbound = errors.New("nothing installed satisfies it")

// bindInstalled binds a staged role's request from what is installed, without a download. A
// request nothing satisfied is remembered as unbound, so a no-op asks no host again, and it stays
// unbound for the jobs after, even once its background download lands, until a job's plan runs
// its stage (Bind's fetch path clears it): the plans of the jobs between keep their inputs, and
// their plan cache. A binding made with the download allowed counts (its install is on disk).
func (b *binder) bindInstalled(ctx context.Context, h *pack.Host, r protocol.ToolchainRequest) (protocol.BoundToolchain, error) {
	p := b.p
	p.loadBindings(ctx)
	online := b.memoKey(ctx, h, r, nil, false)
	key := b.memoKey(ctx, h, r, nil, true)
	p.mu.Lock()
	memo, ok := p.bindings[online]
	_, tried := p.unbound[key]
	installs := p.installs
	p.mu.Unlock()
	if (tried || ok) && b.installsMoved(ctx, online, r, memo.Toolchain) {
		p.forgetBindings(r.Kind)
		tried, ok = false, false
	}
	if tried {
		return protocol.BoundToolchain{}, errStagedUnbound
	}
	if ok && dirExists(memo.Home) && p.handOut(memo.Home) == nil {
		return memo, nil
	}
	bt, err := b.bind(ctx, h, r, nil, true)
	if err != nil && ctx.Err() == nil {
		p.mu.Lock()
		p.unbound[key] = installs
		p.mu.Unlock()
		p.keepBinding(ctx, key, jobHints(ctx))
	}
	return bt, err
}

// installsMoved reports whether discovery has other installs of r's kind than when it last looked,
// for a role's request that the remembered binding (bound, "" for none) does not meet: nothing
// satisfied it, or an install of another line than the one it names serves. An install made
// while the daemon runs is then taken by the next job. A job looks once for each kind. A binding on the line itself is never
// looked at again, and what lands in jk's own store is not discovery's: its install forgets the
// bindings itself (forgetBindings), a background download's leaves them (bindInstalled).
func (b *binder) installsMoved(ctx context.Context, key string, r protocol.ToolchainRequest, bound string) bool {
	p := b.p
	if _, known := p.tools.Descriptor(r.Kind); !known {
		return false
	}
	p.mu.Lock()
	met := bound != "" && p.met[key] == bound
	p.mu.Unlock()
	if met {
		return false
	}
	if _, looked := b.looked.LoadOrStore(r.Kind, true); looked {
		return false
	}
	hints := jobHints(ctx)
	xs, err := p.tools.DiscoverFor(ctx, r.Kind, hints)
	if err != nil {
		return false
	}
	line, lineErr := toolchain.ParseVersion(r.Level)
	for _, x := range slices.Concat(p.tools.Managed(r.Kind), xs) {
		if lineErr == nil && x.Token() == bound && x.Version.HasPrefix(line) {
			p.mu.Lock()
			p.met[key] = bound
			p.mu.Unlock()
			return false
		}
	}
	now, scope := installsDigest(xs), r.Kind+"\x00"+p.tools.HintKey(r.Kind, hints)
	p.mu.Lock()
	defer p.mu.Unlock()
	was, looked := p.found[scope]
	p.found[scope] = now
	return looked && was != now
}

// memoKey is the binder memo's key for r: the pack, the request, offline, the pin and the job's
// hints for the kind.
func (b *binder) memoKey(ctx context.Context, h *pack.Host, r protocol.ToolchainRequest, pin *toolchain.Pin, offline bool) string {
	pinned := ""
	if pin != nil {
		pinned = pin.Token() + fmt.Sprint(pin.Exact)
	}
	// The job's environment (the client's) may name a home jkd's own does not: discovery reads
	// the kind's home variables from it, and the binding is remembered per those values.
	return strings.Join([]string{h.Name(), r.Kind, r.Request, strings.Join(r.Features, ","), fmt.Sprint(offline), pinned, b.p.tools.HintKey(r.Kind, jobHints(ctx))}, "\x00")
}

func (b *binder) bind(ctx context.Context, h *pack.Host, r protocol.ToolchainRequest, pin *toolchain.Pin, offline bool) (protocol.BoundToolchain, error) {
	p := b.p
	p.loadBindings(ctx)
	hints := jobHints(ctx)
	key := b.memoKey(ctx, h, r, pin, offline)
	p.mu.Lock()
	memo, ok := p.bindings[key]
	p.mu.Unlock()
	if ok && r.Role != "" && b.installsMoved(ctx, key, r, memo.Toolchain) {
		p.forgetBindings(r.Kind)
		ok = false
	}
	if ok && dirExists(memo.Home) && p.handOut(memo.Home) == nil {
		return memo, nil
	}
	// The host is started and held before the bind's single flight is taken: other jobs wait on
	// that flight holding the hosts their plans hold, and a start may wait for the memory those
	// hold (ticket JK-ZTP8N). The flight's holder only asks a running host.
	release, err := h.Hold(ctx)
	if err != nil {
		return protocol.BoundToolchain{}, err
	}
	defer release()
	for {
		p.mu.Lock()
		memo, ok := p.bindings[key]
		ok = ok && dirExists(memo.Home)
		wait, busy := p.binding[key]
		if !busy && !ok {
			done := make(chan struct{})
			p.binding[key] = done
			defer func() {
				p.mu.Lock()
				delete(p.binding, key)
				p.mu.Unlock()
				close(done)
			}()
		}
		p.mu.Unlock()
		if ok {
			if p.handOut(memo.Home) == nil {
				return memo, nil
			}
			continue // removed since it was bound: forgotten, bound anew
		}
		if !busy {
			break
		}
		// Another job binds the same request (a download): its answer is this one's.
		select {
		case <-wait:
		case <-ctx.Done():
			return protocol.BoundToolchain{}, ctx.Err()
		}
	}
	// A job without hints for the kind (the graph's fresh compile, an MCP or HTTP submit, all in
	// jkd's minimal environment) that finds nothing installed takes what an earlier job's hints
	// bound for the same request, as a pack host does (ResolveHost), rather than downloading one:
	// on the Mac test host, whose only JDK the client's JAVA_HOME named, every fresh compile
	// downloaded a JDK into jk's store, 5 s and 300 MB each time (ticket JK-EW7EM).
	if _, known := p.tools.Descriptor(r.Kind); known && p.tools.HintKey(r.Kind, hints) == "" {
		sel, err := p.tools.Select(ctx, toolchain.Request{Kind: r.Kind, Requirement: r.Request, Features: r.Features, Offline: true, Pin: pin})
		if err != nil || sel.Installed == nil {
			if bt, ok := p.hintedBinding(key); ok && p.handOut(bt.Home) == nil {
				return bt, nil
			}
		}
	}
	if r.Role != "" {
		b.installsMoved(ctx, key, r, "") // what this binding is made from
	}
	desc, err := h.Describe(ctx)
	if err != nil {
		return protocol.BoundToolchain{}, err
	}
	if _, known := p.tools.Descriptor(r.Kind); known && !slices.Contains(desc.Methods, "toolchain/select") {
		bt, err := b.selectHere(ctx, h, desc, r, pin, hints, offline)
		if err != nil {
			return bt, err
		}
		p.mu.Lock()
		p.bindings[key] = bt
		p.homes[bt.Toolchain] = bt.Home
		p.mu.Unlock()
		if err := p.handOut(bt.Home); err != nil {
			return protocol.BoundToolchain{}, err
		}
		p.keepBinding(ctx, key, hints)
		return bt, nil
	}
	if _, known := p.tools.Descriptor(r.Kind); !known && !slices.Contains(desc.Methods, "toolchain/select") {
		// A pack that asks for a kind it does not serve (a delegate pack's runtime) relies on the
		// pack that declares it; without that pack installed there is nothing to bind.
		return protocol.BoundToolchain{}, fmt.Errorf("no installed pack provides toolchain kind %q, which pack %s needs: install the pack that declares it", r.Kind, h.Name())
	}
	installed, err := b.installed(ctx, h, r.Kind, hints)
	if err != nil {
		return protocol.BoundToolchain{}, err
	}
	var sel protocol.SelectResult
	if err := h.Call(ctx, "toolchain/select", protocol.SelectParams{
		Kind: r.Kind, Request: r.Request, Installed: installed, Platform: p.tools.Platform(), Offline: offline,
		Proxies: netproxy.Asked(netproxy.With(ctx, b.jobEnv)),
	}, &sel); err != nil {
		return protocol.BoundToolchain{}, err
	}
	bt := protocol.BoundToolchain{Toolchain: sel.Toolchain, Home: sel.Home}
	if sel.Home == "" {
		if sel.Download == nil {
			return bt, fmt.Errorf("%s answered toolchain/select with neither a home nor a download", h.Name())
		}
		if offline {
			return bt, errors.New(protocol.NotHere(fmt.Sprintf("%s (%s)", sel.Toolchain, webreq.Redact(sel.Download.URL))))
		}
		kind, identity, err := toolchain.ParseToken(sel.Toolchain)
		if err != nil {
			return bt, err
		}
		plat := p.tools.Platform()
		if sel.Download.Platform != nil {
			plat = *sel.Download.Platform
		}
		e, err := toolchain.EntryFromDownload(identity, "", versionOf(identity), plat, *sel.Download)
		if err != nil {
			return bt, err
		}
		if b.on != nil {
			b.on("installing " + sel.Toolchain)
		}
		inst, err := p.installToolchain(pack.WithJobEnv(ctx, b.jobEnv), kind, e, toolchain.InstallOptions{})
		if err != nil {
			return bt, err
		}
		p.mu.Lock()
		p.installs++
		p.mu.Unlock()
		bt.Home = inst.Home
	}
	p.mu.Lock()
	p.bindings[key] = bt
	p.homes[bt.Toolchain] = bt.Home
	p.mu.Unlock()
	if err := p.handOut(bt.Home); err != nil {
		return protocol.BoundToolchain{}, err
	}
	p.keepBinding(ctx, key, hints)
	return bt, nil
}

// hintedBinding is a binding some job's hints made for the request a hint-less memo key names
// (keys that extend it by a hint part), the first by key whose home still exists.
func (p *Pipeline) hintedBinding(base string) (protocol.BoundToolchain, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var keys []string
	for k := range p.bindings {
		if len(k) > len(base) && strings.HasPrefix(k, base) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		if bt := p.bindings[k]; dirExists(bt.Home) {
			return bt, true
		}
	}
	return protocol.BoundToolchain{}, false
}

// selectHere binds a request with jkd's own toolchain service, for a pack that describes the kind
// as data and serves no toolchain/select: an install that satisfies the request, else a catalog
// entry (the pack's toolchain/catalog when the kind's catalog says fromPack) downloaded, verified
// and installed into jk's store unless the job is offline.
func (b *binder) selectHere(ctx context.Context, h *pack.Host, desc protocol.Descriptor, r protocol.ToolchainRequest, pin *toolchain.Pin, hints toolchain.Hints, offline bool) (protocol.BoundToolchain, error) {
	p := b.p
	req := toolchain.Request{Kind: r.Kind, Requirement: r.Request, Features: r.Features, Offline: offline, Pin: pin, Hints: hints}
	if slices.Contains(desc.Methods, "toolchain/catalog") {
		req.Index = pack.CatalogIndex(func() (*pack.Host, error) { return h, nil }, r.Kind, p.tools.Platform())
	}
	sel, err := p.tools.Select(ctx, req)
	if err != nil {
		return protocol.BoundToolchain{}, err
	}
	if sel.Installed != nil {
		return protocol.BoundToolchain{Toolchain: sel.Installed.Token(), Home: sel.Installed.Home}, nil
	}
	if sel.Download == nil {
		return protocol.BoundToolchain{}, fmt.Errorf("no %s satisfies %q", r.Kind, r.Request)
	}
	if b.on != nil {
		b.on("installing " + sel.Pin.Token())
	}
	p.log.Info("toolchain download for a job", "toolchain", sel.Pin.Token(), "request", r.Kind+" "+r.Request)
	inst, err := p.installToolchain(pack.WithJobEnv(ctx, b.jobEnv), r.Kind, *sel.Download,
		toolchain.InstallOptions{Login: p.downloadLogin(func() (*pack.Host, error) { return h, nil })})
	if err != nil {
		return protocol.BoundToolchain{}, err
	}
	p.log.Info("toolchain installed for a job", "toolchain", inst.Token(), "home", inst.Home)
	p.mu.Lock()
	p.installs++
	p.mu.Unlock()
	return protocol.BoundToolchain{Toolchain: inst.Token(), Home: inst.Home}, nil
}

// installed lists the installs of kind jkd knows: the toolchain service's (discovery under the
// pack's descriptor, and the store) when the kind is registered, else the pack's own discovery
// rules read through toolchain/discover and toolchain/inspect. A home variable is read from the
// job's environment (hints) as well as jkd's.
func (b *binder) installed(ctx context.Context, h *pack.Host, kind string, hints toolchain.Hints) ([]protocol.Install, error) {
	p := b.p
	var out []protocol.Install
	if _, ok := p.tools.Descriptor(kind); ok {
		xs, err := p.tools.AvailableFor(ctx, kind, true, hints)
		if err == nil {
			for _, x := range xs {
				out = append(out, x.Protocol())
			}
			return out, nil
		}
		p.log.Warn("toolchain discovery", "kind", kind, "err", err)
	}
	var disc protocol.DiscoverResult
	if err := h.Call(ctx, "toolchain/discover", protocol.DiscoverParams{Kind: kind, Platform: p.tools.Platform()}, &disc); err != nil {
		return nil, err
	}
	var homes []string
	add := func(dir string) {
		if dir != "" && dirExists(dir) && !slices.Contains(homes, dir) {
			homes = append(homes, dir)
		}
	}
	for _, g := range disc.Globs {
		if strings.HasPrefix(g, "~") {
			if hd, err := os.UserHomeDir(); err == nil {
				g = hd + g[1:]
			}
		}
		ms, _ := filepath.Glob(g)
		for _, m := range ms {
			add(m)
		}
	}
	for _, e := range disc.EnvVars {
		if v := hints.Get(e); filepath.IsAbs(v) {
			add(v)
		}
		add(b.p.getenv(e))
	}
	for _, name := range disc.OnPath {
		for _, d := range filepath.SplitList(b.p.getenv("PATH")) {
			if exe := filepath.Join(d, exeName(name)); osfile.IsFile(exe) {
				if r, err := osfile.EvalLinks(exe); err == nil {
					exe = r
				}
				add(filepath.Dir(filepath.Dir(exe)))
				break
			}
		}
	}
	for _, m := range p.tools.Managed(kind) {
		add(m.Home)
	}
	if len(homes) == 0 {
		return nil, nil
	}
	var insp protocol.InspectResult
	if err := h.Call(ctx, "toolchain/inspect", protocol.InspectParams{Kind: kind, Homes: homes}, &insp); err != nil {
		return nil, err
	}
	return insp.Installs, nil
}

// resolveToolchain is the pack manager's ToolchainResolver: the home of a toolchain bound for a
// job or a pack host started on (a full token), or of any install of a kind (a bare kind). A token
// neither names is looked for as binding found it: in jk's store, then by discovery reading the
// job's home variables (jobHints) as well as jkd's, so an install the client's environment alone
// names resolves in a daemon run that bound nothing (a plan cache hit). A bare kind nothing bound
// takes the install a build would choose without downloading (selectInstalled): a graph question
// before any build runs its pass on it (JK-7Y9NK).
func (p *Pipeline) resolveToolchain(ctx context.Context, token string) (string, error) {
	p.mu.Lock()
	home, ok := p.homes[token]
	if !ok && !strings.HasPrefix(token, toolchain.TokenPrefix) {
		for tok, h := range p.homes {
			if k, _, err := toolchain.ParseToken(tok); err == nil && k == token {
				home, ok = h, true
				break
			}
		}
	}
	p.mu.Unlock()
	if ok && p.handOut(home) == nil {
		return home, nil
	}
	kind, identity, err := toolchain.ParseToken(token)
	if err != nil {
		if _, ok := p.tools.Descriptor(token); !ok {
			return "", fmt.Errorf("toolchain %s is not bound to an install", token)
		}
		inst, err := p.selectInstalled(ctx, token, "", nil)
		if err != nil {
			return "", err
		}
		return inst.Home, nil
	}
	if inst, ok := p.tools.Lookup(kind, identity); ok && p.handOut(inst.Home) == nil {
		return inst.Home, nil
	}
	if xs, err := p.tools.AvailableFor(ctx, kind, true, jobHints(ctx)); err == nil {
		for _, x := range xs {
			if x.Token() == token && p.handOut(x.Home) == nil {
				return x.Home, nil
			}
		}
	}
	return "", fmt.Errorf("toolchain %s is not bound to an install", token)
}

// selectInstalled is the install of kind a build would bind for request (any install when empty)
// and the lock's pin, chosen as the binder chooses but never downloading: on this machine
// (discovery, reading the job's home variables as well as jkd's) or in jk's store. Its token
// resolves to it from then on, as a bound one does. When none is installed, the error says so and
// what installs one.
func (p *Pipeline) selectInstalled(ctx context.Context, kind, request string, pin *toolchain.Pin) (toolchain.Installed, error) {
	sel, err := p.tools.Select(ctx, toolchain.Request{Kind: kind, Requirement: request, Pin: pin, Offline: true, Hints: jobHints(ctx)})
	if err == nil && sel.Installed == nil {
		err = errors.New("nothing installed satisfies it")
	}
	if err != nil {
		want := kind
		if request != "" {
			want += " " + request
		}
		return toolchain.Installed{}, fmt.Errorf("no %s is installed on this machine or in jk's store (%v); a build installs the one it binds, or `jk toolchain install %s`", want, err, strings.TrimSpace(kind+" "+request))
	}
	p.mu.Lock()
	p.homes[sel.Installed.Token()] = sel.Installed.Home
	p.mu.Unlock()
	if err := p.handOut(sel.Installed.Home); err != nil {
		return toolchain.Installed{}, err
	}
	return *sel.Installed, nil
}

// jobHints is the job's environment as toolchain discovery's hints: the client's that submitted
// the job (pack.JobEnvOf, which planning carries), nil outside a job.
func jobHints(ctx context.Context) toolchain.Hints {
	return toolchain.Hints(pack.JobEnvOf(ctx))
}

// dirExists reports whether p is a directory (following links). It runs for every action and
// binding a job checks against a remembered install, so it stats by name (fstamp.Stat): os.Stat
// of a directory on Windows opens it, two calls more each time.
func dirExists(p string) bool {
	st, _, err := fstamp.Stat(p)
	return err == nil && st.Dir
}

// versionOf reads the version from an identity: its first segment that starts with a digit,
// up to the next "-" (1.27.3-linux-amd64, temurin-25.0.4).
func versionOf(identity string) string {
	for _, part := range strings.Split(identity, "-") {
		if part != "" && part[0] >= '0' && part[0] <= '9' {
			return part
		}
	}
	return identity
}
