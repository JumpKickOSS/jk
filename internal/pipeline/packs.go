package pipeline

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/internal/webreq"
	"jumpkick.build/jk/protocol"
)

// PacksEnv lists extra pack directories (a path list), searched before the home's: how a
// development tree's packs/ reaches a jkd that a client spawned.
const PacksEnv = "JK_PACKS"

// PackDirs is where a pipeline looks for out-of-process packs: the directories of JK_PACKS (a
// path list, from getenv) first, then the person's own (pack.LocalDir), then the release's,
// <home>/packs. What two packs of one name make: pack.Find.
func PackDirs(home string, getenv func(string) string) []string {
	var out []string
	for _, d := range filepath.SplitList(getenv(PacksEnv)) {
		if d != "" {
			out = append(out, filepath.Clean(d)) // C:/x/packs and C:\x\packs are one directory
		}
	}
	return append(out, filepath.Join(home, pack.LocalDir), filepath.Join(home, "packs"))
}

// loadPacks reads <dir>/<pack>/pack.json under each of the configured directories. A pack's
// describe file (written by the pack's build from its host) supplies its claims and toolchain
// kinds before any host runs; a pack without one is still registered, but claims no member until
// it is rebuilt with one. One with the id of a pack hosted in jkd is an error: jkd would otherwise
// build with a pack the user did not mean. One that cannot be read, or shares its name (pack.Find),
// is left out, and what needs it says why (notLoaded).
func (p *Pipeline) loadPacks() error {
	builtin := map[string]bool{}
	for _, ip := range p.cfg.InProcess {
		builtin[ip.Descriptor.Pack] = true
	}
	found, err := p.findPacks()
	if err != nil {
		return err
	}
	for _, r := range found.Refused {
		if builtin[r.Pack] {
			return builtinClash(r.Pack, r.Dirs[0])
		}
		p.log.Warn("pack not loaded", "pack", r.Pack, "why", r.Why)
	}
	for _, d := range found.Shadowed {
		p.log.Info("pack shadowed by an earlier directory", "pack", d.Pack, "dir", d.Dir)
	}
	for _, d := range found.Packs {
		if builtin[d.Pack] {
			return builtinClash(d.Pack, d.Dir)
		}
		p.disk = append(p.disk, d)
		if d.Static == nil {
			p.log.Warn("pack has no describe file: it claims no member", "pack", d.Pack, "dir", d.Dir)
			continue
		}
		p.descs = append(p.descs, withHostDownloads(*d.Static, d))
		if d.HostDownloads != nil {
			if p.hostBoot == nil {
				p.hostBoot = map[string]*pack.Descriptor{}
			}
			if _, ok := p.hostBoot[d.Host.Toolchain]; !ok {
				dd := d
				p.hostBoot[d.Host.Toolchain] = &dd
			}
		}
		p.log.Info("pack loaded", "pack", d.Pack, "dir", d.Dir, "version", d.Static.Version)
	}
	return nil
}

func builtinClash(id, dir string) error {
	return fmt.Errorf("the pack in %s is named %q, as the pack built into jkd is; rename it or remove it from %s", dir, id, filepath.Dir(dir))
}

// findPacks reads the pack directories as they are now.
func (p *Pipeline) findPacks() (pack.Found, error) {
	return pack.Find(p.cfg.Packs, filepath.Join(p.cfg.Home, pack.LocalDir))
}

// notLoaded is, by name, why each pack that is in the pack directories now is not one this daemon
// loaded: it is refused, or it came or was mended since the daemon started, which reads them once.
func (p *Pipeline) notLoaded() map[string]string {
	out := map[string]string{}
	found, err := p.findPacks()
	if err != nil {
		return out
	}
	loaded := func(id string) bool {
		return slices.ContainsFunc(p.disk, func(d pack.Descriptor) bool { return d.Pack == id })
	}
	for _, r := range found.Refused {
		if !loaded(r.Pack) {
			out[r.Pack] = r.Why
		}
	}
	for _, d := range found.Packs {
		if !loaded(d.Pack) {
			out[d.Pack] = fmt.Sprintf("the %s pack in %s came after this daemon started; `jk daemon restart` loads it", d.Pack, d.Dir)
		}
	}
	return out
}

// NotLoaded is a sentence for each pack on disk that this daemon did not load, by name.
func (p *Pipeline) NotLoaded() []string {
	by := p.notLoaded()
	var out []string
	for _, id := range slices.Sorted(maps.Keys(by)) {
		out = append(out, by[id])
	}
	return out
}

// absentPack says why a manifest's table [id] names no pack this daemon loaded: what is wrong with
// the pack of that name on disk (notLoaded), or that it is one this jk's release ships and the home
// lacks, and the command that installs it. "" for a name it knows nothing of, and for a pack loaded
// without a describe file, which its warning says.
func (p *Pipeline) absentPack(id string) string {
	if slices.ContainsFunc(p.disk, func(d pack.Descriptor) bool { return d.Pack == id }) {
		return ""
	}
	if why := p.notLoaded()[id]; why != "" {
		return why
	}
	if slices.Contains(release.ShippedPacks(), id) {
		return fmt.Sprintf("the %s pack is not installed (%s has no %s); `jk self update %s` installs this jk's release, its packs with it (the installer, for a jk outside a home)",
			id, p.cfg.Home, filepath.Join("packs", id), p.cfg.Version)
	}
	return ""
}

// resolver is the pack managers' ToolchainResolver: the pipeline's bindings and discovery, and the
// installs pack hosts start on (HostToolchainResolver).
type resolver struct{ p *Pipeline }

func (r resolver) Resolve(ctx context.Context, token string) (string, error) {
	return r.p.resolveToolchain(ctx, token)
}

// Identify names the install at home (its token), from the toolchain service's inspection of it
// (cached by the home's stamps).
func (r resolver) Identify(ctx context.Context, kind, home string) (string, error) {
	inst, err := r.p.tools.Inspect(ctx, kind, home)
	if err != nil {
		return "", err
	}
	return inst.Token(), nil
}

// Activation is what an install of kind at home contributes to a process environment: the kind's
// descriptor's activate (PATH entries below the home, variables), so an action's processes run on
// the toolchains it names rather than whatever is first on jkd's PATH.
func (r resolver) Activation(_ context.Context, kind, home string) (protocol.EnvActivation, error) {
	e := r.p.tools.Activation(toolchain.Installed{Kind: kind, Home: home})
	return protocol.EnvActivation{Path: e.PathPrepend, Set: e.Set, Unset: e.Unset}, nil
}

// ResolveHost picks the install a pack host (or a shared worker pool) runs on: the best install of
// kind on this machine or in jk's store that satisfies request, chosen by the toolchain service
// from the kind's descriptor (the pack's describe file), its home variables read from the job's
// environment too when a job asks (jobHints). It never downloads: the catalog of a kind may be
// served by the very host that needs it. A job without hints that finds nothing (an MCP or HTTP
// submit, in jkd's minimal environment) takes an install an earlier job's hints found for the
// same request, which jkd has seen exist. When nothing satisfies the request and the pack lists
// downloads for its host (host.toolchainDownloads), jkd downloads one itself (bootHost).
func (r resolver) ResolveHost(ctx context.Context, kind, request string) (string, error) {
	p := r.p
	if _, ok := p.tools.Descriptor(kind); !ok {
		return p.resolveToolchain(ctx, kind)
	}
	hints := jobHints(ctx)
	base := "host\x00" + kind + "\x00" + request + "\x00"
	key := base + p.tools.HintKey(kind, hints)
	p.mu.Lock()
	home, ok := p.homes[key]
	p.mu.Unlock()
	if ok && dirExists(home) && p.handOut(home) == nil {
		return home, nil
	}
	sel, err := p.tools.Select(ctx, toolchain.Request{Kind: kind, Requirement: request, Offline: true, Hints: hints})
	if (err != nil || sel.Installed == nil) && key == base {
		if home, ok := p.hintedHost(base); ok && p.handOut(home) == nil {
			return home, nil
		}
	}
	if err != nil || sel.Installed == nil {
		want := kind
		if request != "" {
			want += " " + request
		}
		if err == nil {
			err = errors.New("nothing installed")
		}
		home, berr := p.bootHost(ctx, kind, request)
		switch {
		case berr == nil:
			p.mu.Lock()
			p.homes[key] = home
			p.mu.Unlock()
			if err := p.handOut(home); err != nil {
				return "", err
			}
			return home, nil
		case errors.Is(berr, errNoHostDownloads):
			return "", fmt.Errorf("no %s is installed to run the pack host on (%v); install one, or point the kind's discovery at it", want, err)
		}
		for _, x := range p.tools.RefusedHomes(ctx, kind, hints) {
			want += " (" + x.String() + ")"
		}
		return "", fmt.Errorf("no usable %s is installed to run the pack host on: %w", want, berr)
	}
	// The host names the install it runs on as an action's toolchain (a run on the pack's own
	// runtime): its token resolves to it for the jobs after, with or without the hints.
	p.mu.Lock()
	p.homes[key] = sel.Installed.Home
	p.homes[sel.Installed.Token()] = sel.Installed.Home
	p.mu.Unlock()
	if err := p.handOut(sel.Installed.Home); err != nil {
		return "", err
	}
	return sel.Installed.Home, nil
}

// HoldsHost is pack.HostToolchainResolver's: an install a job chose is taken again while it is there
// and satisfies request. Its token resolves to it from then on, as after ResolveHost.
func (r resolver) HoldsHost(ctx context.Context, kind, request, home string) bool {
	in, ok := r.p.tools.HomeSatisfies(ctx, kind, request, home)
	if !ok {
		return false
	}
	r.p.mu.Lock()
	r.p.homes[in.Token()] = home
	r.p.mu.Unlock()
	return r.p.handOut(home) == nil
}

// hintedHost is the home some job's hints resolved for a host request (keys under base), the first
// by key that still exists.
func (p *Pipeline) hintedHost(base string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var keys []string
	for k := range p.homes {
		if len(k) > len(base) && strings.HasPrefix(k, base) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		if dirExists(p.homes[k]) {
			return p.homes[k], true
		}
	}
	return "", false
}

// packageFetcher lays resolved package files down for actions: from the CAS when it holds the
// file, else fetched (a file: URL read, an https URL downloaded with the toolchain service's
// retries and, when there is one for its realm or origin, the login a registry request of its pack
// gets: logins.find) into the CAS and materialised under <home>/cache/packages/<sha256>/<name>, a path that
// keeps the file's name. A digest of another algorithm (sha512, sha1, an npm integrity string) is
// verified on the download; the file's sha256 is then remembered under
// <home>/cache/packages/.digests, so the next build finds it in the CAS without a fetch.
type packageFetcher struct {
	p       *Pipeline
	offline bool
	logins  logins
}

func (f *packageFetcher) Fetch(ctx context.Context, pkg protocol.ResolvedPackage, file protocol.PackageFile) (string, error) {
	want, err := cas.ParseFileDigest(file.Digest)
	if err != nil {
		return "", fmt.Errorf("%s: file %s: %w", pkg.Package, file.Name, err)
	}
	name := filepath.Base(filepath.FromSlash(file.Name))
	if name == "." || name == string(filepath.Separator) || name == "" {
		name = "file"
	}
	// One download per file at a time across every fetcher of the pipeline (a job's, a background
	// prefetch's, a sync's): they share the file's partial download path.
	defer f.p.fetchLocks.lock(want.Key())()
	store := f.p.store
	d, known := want.SHA256, want.Alg == "sha256"
	if !known {
		d, known = f.indexed(want)
	}
	if known {
		dst := f.dst(d, name)
		if fi, err := os.Stat(dst); err == nil && fi.Mode().IsRegular() {
			// Hashed once per daemon run: a file a crash tore keeps its name, and the pack reads it
			// unhashed. A file that does not match is laid down again.
			if f.p.packageChecked(dst) {
				return dst, nil
			}
			if got, _, err := cas.SumFile(dst); err == nil && got == d {
				f.p.packageUsed(dst)
				return dst, nil
			}
			_ = os.Chmod(dst, 0o600)
			if err := os.Remove(dst); err != nil {
				return "", fmt.Errorf("%s: %s: torn and not removable: %w", pkg.Package, file.Name, err)
			}
		}
	}
	if !known || !store.Has(d) {
		got, err := f.fetch(ctx, pkg, file, want)
		if err != nil {
			return "", err
		}
		d = got
	}
	dst := f.dst(d, name)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	opts := cas.MaterializeOptions{Mode: cas.CloneLinkOrCopy, Verify: true}
	_, err = store.Materialize(d, dst, opts)
	if errors.Is(err, cas.ErrCorrupt) {
		// The stored blob itself was torn: fetch it once more.
		_ = store.Delete(d)
		if d, err = f.fetch(ctx, pkg, file, want); err == nil {
			_, err = store.Materialize(d, dst, opts)
		}
	}
	if err != nil {
		return "", fmt.Errorf("%s: %s: %w", pkg.Package, file.Name, err)
	}
	f.p.packageUsed(dst)
	return dst, nil
}

func (f *packageFetcher) dst(d cas.Digest, name string) string {
	h := d.String()
	return filepath.Join(f.p.cfg.Home, "cache", "packages", h[:2], h, name)
}

// indexed is the sha256 a file of another digest was found to have, when the CAS still holds it.
func (f *packageFetcher) indexed(want cas.FileDigest) (cas.Digest, bool) {
	b, err := os.ReadFile(filepath.Join(f.p.cfg.Home, "cache", "packages", ".digests", want.Key()))
	if err != nil {
		return cas.Digest{}, false
	}
	d, err := cas.ParseDigest(strings.TrimSpace(string(b)))
	if err != nil || !f.p.store.Has(d) {
		return cas.Digest{}, false
	}
	return d, true
}

func (f *packageFetcher) index(want cas.FileDigest, d cas.Digest) {
	dir := filepath.Join(f.p.cfg.Home, "cache", "packages", ".digests")
	if os.MkdirAll(dir, 0o755) == nil {
		_ = os.WriteFile(filepath.Join(dir, want.Key()), []byte(d.String()+"\n"), 0o644)
	}
}

// fetch puts the file's bytes into the CAS, verified against its declared digest, and returns
// their sha256.
func (f *packageFetcher) fetch(ctx context.Context, pkg protocol.ResolvedPackage, file protocol.PackageFile, want cas.FileDigest) (cas.Digest, error) {
	if file.URL == "" {
		// A pack gives no URL for a file it may not fetch (it plans offline, or for the reason it
		// gives): the step that takes the file is the one that fails.
		if file.Unavailable != "" {
			return cas.Digest{}, fmt.Errorf("%s %s (%s) is not on this machine: %s", pkg.Package, pkg.Version, file.Name, file.Unavailable)
		}
		return cas.Digest{}, fmt.Errorf("%s %s (%s) is not on this machine and its pack plans offline: build once with the network to fetch it", pkg.Package, pkg.Version, file.Name)
	}
	u, err := url.Parse(file.URL)
	if err != nil {
		return cas.Digest{}, fmt.Errorf("%s: file %s: %w", pkg.Package, file.Name, err)
	}
	switch u.Scheme {
	case "file":
		path := filepath.FromSlash(u.Path)
		if runtime.GOOS == "windows" {
			path = strings.TrimPrefix(path, `\`)
		}
		return f.putVerified(path, want, pkg, file)
	case "http", "https":
		if f.offline {
			return cas.Digest{}, fmt.Errorf("%s: %s is not in jk's store and the build is offline", pkg.Package, file.Name)
		}
		// A mirror first (the digest vouches for its bytes; the registry's login does not go
		// there, only one held for the mirror's own host), then the URL.
		var mirrorErr error
		for _, m := range file.Mirrors {
			mu, err := url.Parse(m)
			if err != nil || (mu.Scheme != "https" && mu.Scheme != "http") || mu.Host == "" {
				continue
			}
			d, err := f.download(ctx, pkg, protocol.PackageFile{Name: file.Name, URL: m, Digest: file.Digest, SizeBytes: file.SizeBytes}, want)
			if err == nil {
				return d, nil
			}
			if ctx.Err() != nil {
				return cas.Digest{}, ctx.Err()
			}
			mirrorErr = err
			f.p.log.Info("package mirror did not answer; asking the registry", "package", pkg.Package, "file", file.Name, "err", err)
		}
		d, err := f.download(ctx, pkg, file, want)
		if err != nil && mirrorErr != nil {
			err = fmt.Errorf("%w (its mirror: %v)", err, mirrorErr)
		}
		return d, err
	default:
		return cas.Digest{}, fmt.Errorf("%s: file %s: unsupported URL scheme %q", pkg.Package, file.Name, u.Scheme)
	}
}

// download fetches file.URL (http or https) under the login jkd holds for its realm or origin,
// verified against want.
func (f *packageFetcher) download(ctx context.Context, pkg protocol.ResolvedPackage, file protocol.PackageFile, want cas.FileDigest) (cas.Digest, error) {
	{
		var header http.Header
		cred, ok, cerr := f.logins.find(ctx, file.Realm, file.URL)
		if ok {
			header = http.Header{"Authorization": {cred.Authorization()}}
		}
		partDir := filepath.Join(f.p.cfg.Home, "cache", "packages", ".part")
		if err := os.MkdirAll(partDir, 0o755); err != nil {
			return cas.Digest{}, err
		}
		part := filepath.Join(partDir, want.Key())
		defer os.Remove(part)
		defer os.Remove(part + ".meta")
		_, err := f.p.downloadCounted(ctx, file.URL, part, file.SizeBytes, header)
		if ok && errors.As(err, new(*deniedError)) {
			if fresh, renewed := f.logins.asker.again(ctx, file.Realm, file.URL, cred); renewed {
				header = http.Header{"Authorization": {fresh.Authorization()}}
				_, err = f.p.downloadCounted(ctx, file.URL, part, file.SizeBytes, header)
			}
		}
		if err != nil {
			switch {
			case !ok && cerr != nil:
				return cas.Digest{}, fmt.Errorf("%s: %w (the login stored for it was not used: %v)", pkg.Package, err, cerr)
			case file.Realm != "" && !ok:
				return cas.Digest{}, fmt.Errorf("%s: %w (realm %s: %s)", pkg.Package, err, file.Realm, noLogin(file.Realm, file.URL))
			case ok:
				return cas.Digest{}, fmt.Errorf("%s: %w (sent the %s login jkd holds for it)", pkg.Package, err, cred.Scheme())
			}
			return cas.Digest{}, fmt.Errorf("%s: %w", pkg.Package, err)
		}
		return f.putVerified(part, want, pkg, file)
	}
}

// putVerified stores the file at path, checked against want, and returns its sha256.
func (f *packageFetcher) putVerified(path string, want cas.FileDigest, pkg protocol.ResolvedPackage, file protocol.PackageFile) (cas.Digest, error) {
	fh, err := os.Open(path)
	if err != nil {
		return cas.Digest{}, fmt.Errorf("%s: %w", pkg.Package, err)
	}
	defer fh.Close()
	if want.Alg == "sha256" {
		if _, err := f.p.store.PutVerified(fh, want.SHA256); err != nil {
			var mm *cas.MismatchError
			if errors.As(err, &mm) {
				return cas.Digest{}, fmt.Errorf("%s: %s does not have the digest the resolution recorded (%s): %w", pkg.Package, file.URL, file.Digest, err)
			}
			return cas.Digest{}, fmt.Errorf("%s: %w", pkg.Package, err)
		}
		return want.SHA256, nil
	}
	h := want.Hash()
	info, err := f.p.store.Put(io.TeeReader(fh, h))
	if err != nil {
		return cas.Digest{}, fmt.Errorf("%s: %w", pkg.Package, err)
	}
	if got := h.Sum(nil); !bytes.Equal(got, want.Sum) {
		// The blob is content-addressed, so it harms nothing, but nothing names it: leave it to
		// the CAS sweep rather than delete what another file might share.
		return cas.Digest{}, fmt.Errorf("%s: %s does not have the digest the resolution recorded (%s; got %s:%s)", pkg.Package, file.URL, file.Digest, want.Alg, hex.EncodeToString(got))
	}
	f.index(want, info.Digest)
	return info.Digest, nil
}

// downloadCounted downloads url into part through the daemon's host ledger: nothing is sent to a
// host that is cooling down, one of the host's slots is held while it downloads, every request is
// counted, a short Retry-After is waited out (and counted as waiting), and a 429 that asks for a
// longer pause, or names none, cools the host down and fails now, so the caller asks no further
// and a build is not held for minutes by one file.
func (p *Pipeline) downloadCounted(ctx context.Context, rawURL, part string, size int64, header http.Header) (int64, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || p.net == nil {
		return p.tools.DownloadWith(ctx, rawURL, part, size, header)
	}
	if until := p.net.coolUntil(u.Host); !until.IsZero() {
		p.net.refused(u.Host)
		return 0, &coolingError{host: u.Host, until: until}
	}
	release, err := p.net.acquire(ctx, u.Host)
	if err != nil {
		return 0, err
	}
	defer release()
	seen := ledgerAttempts{p: p, host: u.Host, url: rawURL, denied: new(bool)}
	n, err := p.tools.DownloadObserved(ctx, rawURL, part, size, header, seen)
	if err != nil && *seen.denied {
		err = &deniedError{err}
	}
	return n, err
}

// deniedError is a download its host refused for its login, or for want of one (401, 403).
type deniedError struct{ error }

func (e *deniedError) Unwrap() error { return e.error }

// coolingError is a request not sent, or stopped, because its host rate-limited this machine.
type coolingError struct {
	host  string
	until time.Time
}

func (e *coolingError) Error() string {
	return fmt.Sprintf("%s is rate-limiting this machine (HTTP 429); jkd asks it again after %s", e.host, e.until.Format(time.TimeOnly))
}

// ledgerAttempts reports a package download's requests to the daemon's host ledger.
type ledgerAttempts struct {
	p      *Pipeline
	host   string
	url    string
	denied *bool // set by an answer of 401 or 403, cleared by any other
}

func (a ledgerAttempts) Sent() error {
	if until := a.p.net.coolUntil(a.host); !until.IsZero() {
		a.p.net.refused(a.host)
		return &coolingError{host: a.host, until: until}
	}
	a.p.net.sent(a.host)
	return nil
}

func (a ledgerAttempts) Answered(status int, header string) error {
	*a.denied = denied(status)
	if status != http.StatusTooManyRequests {
		return nil
	}
	// A pause asked for and short enough is waited out by the download's retries; none named
	// (Maven Central names none), or a longer one, is a quota window.
	retryAfter := retryAfter(header, a.p.net.now())
	if strings.TrimSpace(header) != "" && retryAfter <= maxRetryAfter {
		a.p.net.rateLimited(a.host, 0)
		a.p.net.wait(a.host, retryAfter)
		return nil
	}
	d := retryAfter
	if d <= 0 {
		d = defaultCooldown
	}
	until := a.p.net.rateLimited(a.host, d)
	a.p.log.Warn("registry rate-limited this machine", "host", a.host, "until", until.Format(time.TimeOnly), "url", webreq.Redact(a.url))
	return &coolingError{host: a.host, until: until}
}
