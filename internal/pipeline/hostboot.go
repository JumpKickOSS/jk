package pipeline

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// A pack host runs on a toolchain (a runtime) that the pack's own catalog would name, but the
// catalog is the host's to serve: with no satisfying install on the machine, nothing could start.
// A pack breaks the circle with host.toolchainDownloads (pack.HostDownloads): builds of the host's
// kind pinned by digest, which jkd downloads, verifies and installs into the toolchain store
// itself, as `jk toolchain install` would (the same identity, the same tree), so a later
// explicit install finds it and nothing is kept twice.

// withHostDownloads is a pack's describe answer with the builds its host.toolchainDownloads lists
// added to the inline catalog of the host's kind: `jk toolchain install <kind> <request>` and the
// host's own start find them without the host.
func withHostDownloads(st protocol.Descriptor, d pack.Descriptor) protocol.Descriptor {
	if d.HostDownloads == nil {
		return st
	}
	ts := slices.Clone(st.Toolchains)
	for i := range ts {
		if ts[i].Kind == d.Host.Toolchain {
			ts[i].Catalog.Entries = append(slices.Clone(ts[i].Catalog.Entries), d.HostDownloads.Resolved()...)
		}
	}
	st.Toolchains = ts
	return st
}

// mirror says where the downloads a pack lists for kind's host come from on ctx's behalf: a mirror
// the asker's environment names (lookupFor).
func (p *Pipeline) mirror(ctx context.Context, kind string) func(url string) string {
	d := p.hostBoot[kind]
	if d == nil {
		return nil
	}
	return func(url string) string { return d.HostDownloads.Mirrored(url, p.lookupFor(pack.JobEnvOf(ctx))) }
}

// lookupFor reads what one who asked with the environment env has set. A variable it lacks is unset,
// whatever jkd's own says: jkd's is that of the client which started it, or its service's. Jkd's
// answers only for work nobody asked for and for one who sent no environment (nil: the dashboard,
// the HTTP API). A setting meant for everyone is a line of the home's config.toml.
func (p *Pipeline) lookupFor(env map[string]string) func(string) (string, bool) {
	if env == nil {
		return p.cfg.LookupEnv
	}
	return newJobEnv(env, nil).lookup
}

type consentKey struct{}

// withConsent marks ctx as a call the user made to install a toolchain (`jk toolchain install`):
// the host's download it needs first is part of what they asked for, whatever the automatic
// downloads setting says.
func withConsent(ctx context.Context) context.Context {
	return context.WithValue(ctx, consentKey{}, true)
}

// ToolchainDownloadKey is the [config] key (and JK_TOOLCHAIN_DOWNLOAD the variable) that turns
// automatic toolchain downloads off: a host's runtime is then not fetched on first use; jk says
// what to install instead.
const ToolchainDownloadKey = "toolchain-download"

// askersConfig is the settings on ctx's behalf: the asker's environment (lookupFor) over the home's
// config.toml.
func (p *Pipeline) askersConfig(ctx context.Context) (*workspace.Config, error) {
	return workspace.LoadConfig(workspace.ConfigOptions{UserFile: filepath.Join(p.cfg.Home, "config.toml"), Env: p.lookupFor(pack.JobEnvOf(ctx))})
}

// offline says whether nothing is to be fetched on ctx's behalf, and why: it was asked for without
// the network, or the offline setting is on.
func (p *Pipeline) offline(ctx context.Context) (bool, string) {
	if pack.OfflineOf(ctx) {
		return true, "jk is offline; " + protocol.OnlineOnce
	}
	if cfg, err := p.askersConfig(ctx); err == nil && cfg.Bool("offline") {
		s, _ := cfg.Lookup("offline")
		return true, "offline is set (" + s.Source + ")"
	}
	return false, ""
}

// downloadsOff says whether a toolchain download on ctx's behalf is refused, and why: the job is
// offline, or the user turned automatic downloads off (the asker's environment, then
// <home>/config.toml). An explicit install (withConsent) is never refused here; offline still is.
func (p *Pipeline) downloadsOff(ctx context.Context) (bool, string) {
	if off, why := p.offline(ctx); off {
		return true, why
	}
	if ctx.Value(consentKey{}) != nil {
		return false, ""
	}
	cfg, err := p.askersConfig(ctx)
	if err != nil {
		return false, ""
	}
	if s, ok := cfg.Lookup(ToolchainDownloadKey); ok && !cfg.Bool(ToolchainDownloadKey) {
		if from, _ := p.lookupFor(pack.JobEnvOf(ctx))(workspace.ToolchainDownloadFrom); from != "" && s.Layer == workspace.LayerEnv {
			s.Source = from
		}
		return true, "automatic toolchain downloads are off (" + ToolchainDownloadKey + " = " + s.Value + ", " + s.Source + ")"
	}
	return false, ""
}

// errNoHostDownloads: no pack lists downloads for the kind.
var errNoHostDownloads = errors.New("no pack lists downloads for it")

// bootHost downloads and installs the build of kind that satisfies request from the host's
// pinned downloads, saying on the job (when ctx is one) what is downloaded, from where and how
// large, with its progress. Refused offline or with downloads off, with the command that installs
// it. Two callers download once: the store's install lock serialises them across processes, and
// the second finds the first's install without a word on its job or in the log (JK-71W0D).
func (p *Pipeline) bootHost(ctx context.Context, kind, request string) (string, error) {
	d := p.hostBoot[kind]
	if d == nil {
		return "", errNoHostDownloads
	}
	cmd := strings.TrimSpace("jk toolchain install " + kind + " " + request)
	yours := "install one yourself"
	if td, ok := p.tools.Descriptor(kind); ok && len(td.Discover.Env) > 0 {
		yours += " and set " + strings.Join(td.Discover.Env, " or ")
	}
	if off, why := p.downloadsOff(ctx); off {
		return "", fmt.Errorf("not downloaded: %s. Run `%s` to install it (verified by digest), or %s", why, cmd, yours)
	}
	sel, err := p.tools.Select(ctx, toolchain.Request{Kind: kind, Requirement: request, NoDiscover: true})
	if errors.Is(err, toolchain.ErrNotFound) {
		return "", fmt.Errorf("the %s pack pins no build for %s (%v): %s", d.Pack, toolchain.PlatformKey(p.tools.Platform()), err, yours)
	}
	if err != nil {
		return "", err
	}
	if sel.Installed != nil {
		return sel.Installed.Home, nil // held by its caller (ResolveHost)
	}
	e := *sel.Download
	e.URL = p.mirror(ctx, kind)(e.URL)
	td, _ := p.tools.Descriptor(kind)
	label := td.Label
	if label == "" {
		label = kind
	}
	from := e.URL
	if u, err := url.Parse(e.URL); err == nil && u.Host != "" {
		from = u.Host
	}
	if d.HostDownloads.Source != "" {
		from = d.HostDownloads.Source + ", " + from
	}
	size := "size unknown"
	if e.SizeBytes > 0 {
		size = proc.FormatBytes(e.SizeBytes)
	}
	id := sel.Pin.Identity
	who := "the " + d.Pack + " pack's host"
	if d.Product != "" {
		who = d.Product
	}
	line := fmt.Sprintf("%s runs on %s %s and none is installed: downloading %s %s for %s (%s) from %s into %s, once (%s=false refuses)",
		who, label, displayRequest(request), label, id, toolchain.PlatformKey(p.tools.Platform()), size, from, p.tools.Root(), ToolchainDownloadKey)
	// Only the caller that takes the store's install lock and finds nothing downloads: it alone
	// reports the download and says it installed. The others wait on the lock and find its
	// install, saying nothing.
	rep := newFetchReport(ctx, kind+"-"+id, label+" "+id)
	fetching := func() {
		rep.start(e.URL, 0, e.SizeBytes, line)
		p.log.Info("host toolchain download", "pack", d.Pack, "kind", kind, "identity", id, "url", e.URL, "bytes", e.SizeBytes)
	}
	start := time.Now()
	inst, err := p.installToolchain(ctx, kind, e, toolchain.InstallOptions{Fetching: fetching, Progress: rep.toolchain})
	if err != nil {
		rep.finish("", "", err)
		p.log.Warn("host toolchain download", "pack", d.Pack, "identity", id, "err", err)
		return "", fmt.Errorf("could not download %s %s: %w; nothing was installed. Run `%s` when the network is back, or install one yourself", label, id, err, cmd)
	}
	if rep.begun() {
		took := time.Since(start).Round(100 * time.Millisecond)
		rep.finish(inst.Home, fmt.Sprintf("%s %s is installed in %s (%s in %s)", label, id, inst.Home, size, took), nil)
		p.log.Info("host toolchain installed", "pack", d.Pack, "identity", id, "home", inst.Home, "took", took.String())
	}
	p.mu.Lock()
	p.installs++
	p.mu.Unlock()
	return inst.Home, nil
}

func displayRequest(r string) string {
	if r == "" {
		return "(any)"
	}
	return r
}

// downloadProgress turns an install's progress into the job's live Downloads rows (at most four
// a second, then one that settles it). Without a job it does nothing.
func downloadProgress(emit func(protocol.JobEvent), name string) func(toolchain.Progress) {
	if emit == nil {
		return func(toolchain.Progress) {}
	}
	var mu sync.Mutex
	var last time.Time
	var done, total int64
	settled := false
	return func(pr toolchain.Progress) {
		mu.Lock()
		defer mu.Unlock()
		if settled {
			return
		}
		switch pr.Phase {
		case "download":
			done, total = pr.Done, pr.Total
			if time.Since(last) < 250*time.Millisecond && (total == 0 || done < total) {
				return
			}
			last = time.Now()
			emit(&protocol.Downloads{Files: 1, Bytes: done, TotalBytes: total,
				Rows: []protocol.DownloadRow{{Name: name, Bytes: done, TotalBytes: total}}})
		case "verify", "unpack", "installed", "done":
			settled = true
			emit(&protocol.Downloads{Files: 1, Settled: 1, Bytes: done, TotalBytes: total})
		}
	}
}
