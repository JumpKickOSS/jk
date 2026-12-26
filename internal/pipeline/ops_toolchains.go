package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// ToolchainOp answers the toolchains/* family over the toolchain service: list what jkd knows (and
// a project's pins), install a request (the satisfying install, else the catalog's download,
// verified, into jk's store), uninstall store installs, verify them, and pin a project's lock.
// A kind whose catalog its pack serves (toolchain/catalog) is asked through the pack host of the
// project's workspace, or of a workspace of jkd's own when the call names none.
//
// The caller's environment (in.Env) is discovery's hints, as a job's is: a JDK only the caller's
// JAVA_HOME names is the one its build ran on, and listing, pinning or activating must see it too
// (ticket JK-EW7EM: on a Mac with no JDK in a standard place, `jk jdk` said no toolchain was found
// right after a build on that JDK).
func (p *Pipeline) ToolchainOp(ctx context.Context, method string, in protocol.ToolchainsParams) (protocol.ToolchainsResult, error) {
	ctx = pack.WithJobEnv(ctx, in.Env)
	switch method {
	case "toolchains/list":
		return p.toolchainList(ctx, in)
	case "toolchains/install":
		return p.toolchainInstall(ctx, in)
	case "toolchains/uninstall":
		return p.toolchainUninstall(ctx, in)
	case "toolchains/verify":
		return p.toolchainVerify(ctx, in)
	case "toolchains/pin":
		return p.toolchainPin(ctx, in)
	}
	return protocol.ToolchainsResult{}, rpc.Errorf(rpc.CodeMethodNotFound, "method not found: %s", method)
}

func installRow(i toolchain.Installed) protocol.ToolchainInstall {
	return protocol.ToolchainInstall{Toolchain: i.Token(), Kind: i.Kind, Identity: i.Identity, Version: i.Version.String(),
		Vendor: i.Vendor, Home: i.Home, Features: i.Features, Managed: i.Managed, Source: i.Source}
}

func pinRow(pin workspace.ToolchainPin) protocol.ToolchainPinRow {
	return protocol.ToolchainPinRow{Kind: pin.Kind, Toolchain: pin.Toolchain, Version: pin.Version, Vendor: pin.Vendor,
		Request: pin.Request, Exact: pin.Exact, Members: pin.Members}
}

// knownKind checks kind against the kinds the packs declare.
func (p *Pipeline) knownKind(kind string) error {
	kinds := p.tools.Kinds()
	if kind == "" {
		return rpc.Errorf(rpc.CodeInvalidParams, "name a toolchain kind (%s)", strings.Join(kinds, ", "))
	}
	if _, ok := p.tools.Descriptor(kind); !ok {
		return rpc.Errorf(rpc.CodeInvalidParams, "unknown toolchain kind %q (the packs declare: %s)", kind, strings.Join(kinds, ", "))
	}
	return nil
}

func (p *Pipeline) toolchainList(ctx context.Context, in protocol.ToolchainsParams) (protocol.ToolchainsResult, error) {
	res := protocol.ToolchainsResult{Kinds: p.tools.Kinds()}
	rows, err := p.toolchainRows(ctx, in.Kind, in.Discover)
	if err != nil {
		return res, rpc.Errorf(rpc.CodeInvalidParams, "%v", err)
	}
	res.Installs = rows
	if in.Discover {
		for _, k := range res.Kinds {
			if in.Kind != "" && k != in.Kind {
				continue
			}
			res.Refused = append(res.Refused, p.tools.RefusedHomes(ctx, k, jobHints(ctx))...)
		}
	}
	if in.Activate && in.Dir != "" {
		env, notes, err := p.activation(ctx, in.Dir)
		if err != nil {
			return res, err
		}
		res.Env, res.Notes = env, append(res.Notes, notes...)
	}
	if in.Dir != "" {
		pins, notes := p.projectPins(in.Dir)
		res.Notes = append(res.Notes, notes...)
		for _, pin := range pins {
			if in.Kind == "" || pin.Kind == in.Kind {
				res.Pins = append(res.Pins, pinRow(pin))
			}
		}
	}
	return res, nil
}

// toolchainRows is Toolchains as protocol rows.
func (p *Pipeline) toolchainRows(ctx context.Context, kind string, discover bool) ([]protocol.ToolchainInstall, error) {
	kinds := p.tools.Kinds()
	if kind != "" {
		if err := p.knownKind(kind); err != nil {
			return nil, err
		}
		kinds = []string{kind}
	}
	var out []protocol.ToolchainInstall
	for _, k := range kinds {
		insts, err := p.tools.AvailableFor(ctx, k, discover, jobHints(ctx))
		if err != nil {
			return out, err
		}
		for _, i := range insts {
			out = append(out, installRow(i))
		}
	}
	return out, nil
}

// request is the call's toolchain request, with the project's pin for the kind.
func (p *Pipeline) request(ctx context.Context, in protocol.ToolchainsParams) (toolchain.Request, error) {
	if err := p.knownKind(in.Kind); err != nil {
		return toolchain.Request{}, err
	}
	req := toolchain.Request{Kind: in.Kind, Requirement: in.Request, Exact: in.Exact, Offline: in.Offline, Hints: jobHints(ctx)}
	host, err := p.catalogHost(in.Dir, in.Kind)
	if err != nil {
		return req, err
	}
	if host != nil {
		req.Index = pack.CatalogIndex(host, in.Kind, p.tools.Platform())
	}
	return req, nil
}

// catalogHost names the host of the pack that serves kind's catalog (toolchain/catalog), when the
// kind's catalog says fromPack: dir's workspace's, else jkd's own. nil when none does.
func (p *Pipeline) catalogHost(dir, kind string) (func() (*pack.Host, error), error) {
	d, ok := p.tools.Descriptor(kind)
	if !ok || !d.Catalog.FromPack {
		return nil, nil
	}
	owner := ""
	for _, desc := range p.descs {
		for _, k := range desc.Toolchains {
			if k.Kind == kind && slices.Contains(desc.Methods, "toolchain/catalog") {
				owner = desc.Pack
			}
		}
	}
	if owner == "" {
		return nil, nil
	}
	var e *wsEntry
	if dir != "" {
		if we, _, err := p.workspace(dir); err == nil {
			e = we
		}
	}
	if e == nil {
		var err error
		if e, err = p.machineEntry(); err != nil {
			return nil, err
		}
	}
	return func() (*pack.Host, error) { return e.mgr.Host(owner) }, nil
}

// machineRoot is the root of jkd's own workspace, which hosts the packs a call outside any project
// needs (a toolchain catalog).
func (p *Pipeline) machineRoot() string { return filepath.Join(p.cfg.Home, "daemon", "machine") }

// machineEntry is jkd's own workspace entry: a pack manager with no members, closed and shed with
// the others.
func (p *Pipeline) machineEntry() (*wsEntry, error) {
	root := p.machineRoot()
	p.mu.Lock()
	e := p.workspaces[root]
	if e == nil {
		e = p.newEntry(root)
		p.workspaces[root] = e
	}
	p.mu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.mgr == nil {
		mgr, inproc, err := p.newManager(root)
		if err != nil {
			return nil, err
		}
		e.mgr, e.inproc = mgr, inproc
	}
	return e, nil
}

func (p *Pipeline) toolchainInstall(ctx context.Context, in protocol.ToolchainsParams) (protocol.ToolchainsResult, error) {
	var res protocol.ToolchainsResult
	req, err := p.request(ctx, in)
	if err != nil {
		return res, err
	}
	before := map[string]bool{}
	for _, m := range p.tools.Managed(in.Kind) {
		before[m.Identity] = true
	}
	// The pack host that serves the kind's catalog may itself need a toolchain downloaded first
	// (bootHost): the user asked for an install, so it is not refused. Its download and this
	// install's are reported as the request's progress.
	ctx = withConsent(ctx)
	if in.Offline {
		ctx = pack.WithOffline(ctx)
	}
	var mu sync.Mutex
	var rep *fetchReport
	label := in.Kind
	if td, ok := p.tools.Descriptor(in.Kind); ok && td.Label != "" {
		label = td.Label
	}
	progress := func(pr toolchain.Progress) {
		mu.Lock()
		if rep == nil && pr.Phase == protocol.PhaseDownload {
			rep = newFetchReport(ctx, pr.Kind+"-"+pr.Identity, label+" "+pr.Identity)
			mu.Unlock()
			rep.start("", pr.Done, pr.Total, "")
			return
		}
		r := rep
		mu.Unlock()
		if r != nil {
			r.toolchain(pr)
		}
	}
	opts := toolchain.InstallOptions{Progress: progress, Mirror: p.mirror(ctx, in.Kind)}
	if host, err := p.catalogHost(in.Dir, in.Kind); err == nil && host != nil {
		opts.Login = p.downloadLogin(host)
	}
	inst, _, err := p.tools.Ensure(ctx, req, opts)
	mu.Lock()
	r := rep
	mu.Unlock()
	if r != nil {
		r.finish(inst.Home, "", err)
	}
	if err != nil {
		return res, toolchainErr(err)
	}
	res.Installs = []protocol.ToolchainInstall{installRow(inst)}
	if inst.Managed && !before[inst.Identity] {
		res.Changed = true
		res.Notes = append(res.Notes, "installed "+inst.Token()+" into "+inst.Home)
		p.forgetBindings(inst.Kind)
		BumpActivationEpoch(p.cfg.Home)
	} else {
		res.Notes = append(res.Notes, inst.Token()+" is installed already ("+inst.Source+")")
	}
	return res, nil
}

// toolchainErr gives the toolchain service's refusals the invalid-params code: they are about the
// request, not jkd.
func toolchainErr(err error) error {
	for _, e := range []error{toolchain.ErrNotFound, toolchain.ErrOffline, toolchain.ErrNotManaged, toolchain.ErrUnknownKind} {
		if errors.Is(err, e) {
			return rpc.Errorf(rpc.CodeInvalidParams, "%v", err)
		}
	}
	if errors.Is(err, toolchain.ErrInUse) {
		return rpc.Errorf(rpc.CodeRequestFailed, "%v", err)
	}
	return err
}

// matching is the store installs of kind that spec names: an identity, a token, or a version
// prefix (25 names every 25.x).
func (p *Pipeline) matching(kind, spec string) []toolchain.Installed {
	spec = strings.TrimPrefix(spec, toolchain.Token(kind, ""))
	var out []toolchain.Installed
	for _, m := range p.tools.Managed(kind) {
		v := m.Version.String()
		if spec == "" || m.Identity == spec || v == spec || strings.HasPrefix(v, spec+".") ||
			strings.HasSuffix(m.Identity, "-"+spec) || strings.Contains(m.Identity, "-"+spec+".") {
			out = append(out, m)
		}
	}
	return out
}

func (p *Pipeline) toolchainUninstall(ctx context.Context, in protocol.ToolchainsParams) (protocol.ToolchainsResult, error) {
	var res protocol.ToolchainsResult
	if err := p.knownKind(in.Kind); err != nil {
		return res, err
	}
	if in.Request == "" {
		return res, rpc.Errorf(rpc.CodeInvalidParams, "name the install to remove (an identity or a version; `jk toolchain list %s`)", in.Kind)
	}
	ms := p.matching(in.Kind, in.Request)
	if len(ms) == 0 {
		return res, rpc.Errorf(rpc.CodeInvalidParams, "no %s install in jk's store matches %q (only installs jk made are removed)", in.Kind, in.Request)
	}
	for _, m := range ms {
		// An uninstall asked of this daemon may take an install its own jobs used: its hold goes
		// first. Another running jk's hold refuses it (toolchain.ErrInUse).
		p.letGo(m.Root)
		if err := p.tools.Uninstall(ctx, m.Kind, m.Identity); err != nil {
			return res, toolchainErr(err)
		}
		p.forgetHome(m.Home)
		res.Installs = append(res.Installs, installRow(m))
		res.Notes = append(res.Notes, "removed "+m.Token())
		res.Changed = true
	}
	if res.Changed {
		BumpActivationEpoch(p.cfg.Home)
	}
	return res, nil
}

// forgetBindings drops the binder's memos of kind, after an install of it: a request a newer line
// served (a soft request for 17 bound to 25 when no 17 was installed) binds again on the next plan,
// to the install that now matches it best, rather than to what was there when the daemon first
// bound it (ticket JK-SXAGQ: on the Mac, commons-text's tests stayed on 25 after jk installed 17,
// until jkd restarted).
func (p *Pipeline) forgetBindings(kind string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k := range p.bindings {
		if memoKind(k) == kind {
			delete(p.bindings, k)
		}
	}
	for k := range p.unbound {
		if memoKind(k) == kind {
			delete(p.unbound, k)
		}
	}
	p.bindingsChangedLocked()
}

// memoKind is the kind a binder memo key (binder.memoKey) is for.
func memoKind(key string) string {
	parts := strings.SplitN(key, "\x00", 3)
	if len(parts) < 2 {
		return ""
	}
	return parts[1]
}

// forgetHome drops the binder's memo of a home that is gone.
func (p *Pipeline) forgetHome(home string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, b := range p.bindings {
		if b.Home == home {
			delete(p.bindings, k)
		}
	}
	for k, h := range p.homes {
		if h == home {
			delete(p.homes, k)
		}
	}
	p.bindingsChangedLocked()
}

// toolchainVerify checks every store install of the kind (every kind): its home is there and its
// probe still reports the version it was installed at; and each of the project's pins against the
// install it names.
func (p *Pipeline) toolchainVerify(ctx context.Context, in protocol.ToolchainsParams) (protocol.ToolchainsResult, error) {
	var res protocol.ToolchainsResult
	kinds := p.tools.Kinds()
	if in.Kind != "" {
		if err := p.knownKind(in.Kind); err != nil {
			return res, err
		}
		kinds = []string{in.Kind}
	}
	for _, k := range kinds {
		for _, m := range p.tools.Managed(k) {
			if in.Request != "" && len(p.matching(k, in.Request)) > 0 && !slices.ContainsFunc(p.matching(k, in.Request), func(x toolchain.Installed) bool { return x.Identity == m.Identity }) {
				continue
			}
			row := installRow(m)
			row.Verified = true
			got, err := p.tools.Inspect(ctx, k, m.Home)
			switch {
			case err != nil:
				row.Problem = "does not run: " + err.Error()
			case got.Version.String() != m.Version.String():
				row.Problem = fmt.Sprintf("reports version %s, installed as %s", got.Version, m.Version)
			}
			res.Installs = append(res.Installs, row)
		}
	}
	if in.Dir != "" {
		pins, notes := p.projectPins(in.Dir)
		res.Notes = append(res.Notes, notes...)
		for _, pin := range pins {
			if in.Kind != "" && pin.Kind != in.Kind {
				continue
			}
			row := pinRow(pin)
			if _, err := p.tools.VerifyPin(ctx, toolchain.Pin(pin.Protocol())); err != nil {
				row.Problem = err.Error()
			}
			res.Pins = append(res.Pins, row)
		}
	}
	return res, nil
}

// projectPins are the toolchain pins a job of dir's workspace binds, and a note where its lock is of
// a form this jk does not read, whose pins bind nothing.
func (p *Pipeline) projectPins(dir string) ([]workspace.ToolchainPin, []string) {
	_, loc, err := p.workspace(dir)
	if err != nil {
		return nil, nil
	}
	l, form, err := readLockAsJob(filepath.Join(loc.Root, workspace.LockName))
	switch {
	case form > 0:
		return nil, []string{unreadPinsNote(form)}
	case err != nil:
		return nil, []string{brokenPinsNote}
	case l == nil:
		return nil, nil
	}
	return l.Toolchains, nil
}

// brokenPinsNote is the note of a lock that does not parse where its pins were asked for.
const brokenPinsNote = workspace.LockName + " does not parse, nor are its pins read: run jk lock"

// unreadPinsNote is the note of a lock at form, which this jk does not read, where its pins were
// asked for.
func unreadPinsNote(form int) string {
	remedy := "run jk lock"
	if form > release.Form {
		remedy = "update jk"
	}
	return fmt.Sprintf("%s (form %d) is not read, nor its pins: %s", workspace.LockName, form, remedy)
}

// toolchainPin writes the kind's pin into the project's lock: the install (or catalog build) that
// satisfies the request now, soft unless Exact, for Members (every member when none). Remove drops
// the kind's pins for those members instead. The binder keeps a soft pin while it still satisfies
// a member's request, and an exact one binds (toolchains.go).
func (p *Pipeline) toolchainPin(ctx context.Context, in protocol.ToolchainsParams) (protocol.ToolchainsResult, error) {
	var res protocol.ToolchainsResult
	if in.Dir == "" {
		return res, rpc.Errorf(rpc.CodeInvalidParams, "toolchains/pin: dir is required")
	}
	if err := p.knownKind(in.Kind); err != nil {
		return res, err
	}
	e, loc, err := p.workspace(in.Dir)
	if err != nil {
		return res, err
	}
	if !e.run.TryLock() {
		return res, rpc.Errorf(rpc.CodeInvalidRequest, "a job is running on %s: pin after it", loc.Root)
	}
	defer e.run.Unlock()
	file := filepath.Join(loc.Root, workspace.LockName)
	// A pin rewrites one row and never the form (only a job brings a project to this jk's form,
	// with the wiring beside it: settleLock): a new lock names none, an existing one keeps its
	// form, and the next job writes the form line.
	if form, _, _ := workspace.ReadForm(file); form > release.Form {
		return res, rpc.Errorf(rpc.CodeInvalidRequest, "%s", release.NewerRefusal(workspace.LockName, form, p.cfg.Version))
	} else if form > 0 && form < release.ReadsSince {
		return res, rpc.Errorf(rpc.CodeInvalidRequest, "%s is at form %d, older than any this jk reads as it is: run jk lock, then pin", workspace.LockName, form)
	}
	l, err := readLockCached(file)
	switch {
	case err != nil && isNotExist(err):
		l = &workspace.Lock{}
	case err != nil:
		return res, rpc.Errorf(rpc.CodeInvalidRequest, "%s is not a lock jkd writes (%v)", workspace.LockName, err)
	case l == nil:
		l = &workspace.Lock{}
	}
	members := slices.Clone(in.Members)
	slices.Sort(members)
	keep := l.Toolchains[:0:0]
	for _, pin := range l.Toolchains {
		if pin.Kind == in.Kind && slices.Equal(sortedIDs(pin.Members), members) {
			res.Changed = true // replaced (or removed)
			continue
		}
		keep = append(keep, pin)
	}
	if in.Remove {
		l.Toolchains = keep
		if res.Changed {
			if err := writeLockFile(p.cfg.Home, file, l); err != nil {
				return res, err
			}
			res.Notes = append(res.Notes, "removed the "+in.Kind+" pin from "+workspace.LockName)
		} else {
			res.Notes = append(res.Notes, "no "+in.Kind+" pin to remove")
		}
		return res, nil
	}
	if in.Request == "" {
		return res, rpc.Errorf(rpc.CodeInvalidParams, "name what to pin (a version, a range or an identity)")
	}
	req, err := p.request(ctx, in)
	if err != nil {
		return res, err
	}
	req.Digests = true
	sel, err := p.tools.Select(ctx, req)
	if err != nil {
		return res, toolchainErr(err)
	}
	row := workspace.ToolchainPin{Kind: in.Kind, Toolchain: sel.Pin.Token(), Vendor: sel.Pin.Vendor, Version: sel.Pin.Version,
		Request: in.Request, Exact: in.Exact, Members: members}
	for plat, sum := range sel.Pin.SHA256 {
		dl := workspace.ToolchainDownload{Platform: strings.ReplaceAll(plat, "-", "/"), Digest: "sha256:" + sum}
		if sel.Download != nil && plat == toolchain.PlatformKey(p.tools.Platform()) {
			dl.URL = sel.Download.URL
		}
		if dl.URL == "" {
			// A row needs platform, url and digest (the lock reader refuses one without): a
			// digest the catalog knows for an install that was found, not downloaded, has no URL
			// here, and a lock that jkd cannot read back would leave the pin unwritten.
			continue
		}
		row.Downloads = append(row.Downloads, dl)
	}
	slices.SortFunc(row.Downloads, func(a, b workspace.ToolchainDownload) int { return strings.Compare(a.Platform, b.Platform) })
	l.Toolchains = append(keep, row)
	if err := writeLockFile(p.cfg.Home, file, l); err != nil {
		return res, err
	}
	res.Changed = true
	res.Pins = []protocol.ToolchainPinRow{pinRow(row)}
	how := "a preference"
	if in.Exact {
		how = "exact: only it builds"
	}
	res.Notes = append(res.Notes, fmt.Sprintf("pinned %s in %s (%s; %s)", row.Toolchain, workspace.LockName, how, sel.Reason))
	if sel.Download != nil {
		res.Notes = append(res.Notes, "not installed yet: the next build installs it",
			"`jk toolchain install "+in.Kind+" "+sel.Pin.Identity+"` installs it now")
	}
	return res, nil
}

func sortedIDs(m []string) []string {
	m = slices.Clone(m)
	slices.Sort(m)
	return m
}

func isNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }

// activation is the environment the project's toolchains give a shell (computeAndCacheActivation),
// cached under <home>/activation/ for the prompts that follow.
func (p *Pipeline) activation(ctx context.Context, dir string) (*protocol.ToolchainEnv, []string, error) {
	e, loc, err := p.workspace(dir)
	if err != nil {
		return nil, nil, err
	}
	e.mu.Lock()
	w := e.w
	e.mu.Unlock()
	var pins []workspace.ToolchainPin
	if l, _, err := readLockAsJob(filepath.Join(loc.Root, workspace.LockName)); err == nil && l != nil {
		pins = l.Toolchains
	}
	in := activationInput{home: p.cfg.Home, tools: p.tools, pins: pins, hints: jobHints(ctx),
		climb: workspace.ClimbNames(p.claims), packDirs: p.cfg.Packs}
	env, notes := computeAndCacheActivation(ctx, in, w, dir)
	return env, notes, nil
}
