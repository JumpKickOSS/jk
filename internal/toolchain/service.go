package toolchain

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/internal/webreq"
	"jumpkick.build/jk/protocol"
)

// Config configures a Service. Only Root is required.
type Config struct {
	// Root is the store: <jk home>/toolchains.
	Root string
	// HTTP sends every request (catalog indexes, checksums, archives). By default each goes
	// through its asker's proxy (netproxy.Transport).
	HTTP Doer
	// Platform is what installs are chosen for. Default HostPlatform().
	Platform Platform
	// Getenv reads the environment discovery looks in. Default os.Getenv.
	Getenv func(string) string
	// HomeDir expands "~" in discovery patterns. Default os.UserHomeDir().
	HomeDir string
	// Now and Sleep are the clock. Defaults: time.Now and a context-aware timer.
	Now   func() time.Time
	Sleep func(context.Context, time.Duration) error
	// Retry is the HTTP retry policy.
	Retry RetryPolicy
	// Decoders add compressed formats the standard library cannot read ("xz").
	Decoders map[string]Decoder
	// MaxUnpackedBytes bounds what one archive may unpack to. Default 32 GiB.
	MaxUnpackedBytes int64
	// ProbeTimeout bounds one probe command. Default 10s.
	ProbeTimeout time.Duration
	// Progress, when set, receives download and install progress.
	Progress func(Progress)
	// StallTimeout ends a download attempt that receives nothing for this long (the next attempt
	// resumes). Default 60s.
	StallTimeout time.Duration
	// Sync makes a finished tree durable before it is renamed into its install name. Default
	// cas.SyncTree.
	Sync func(dir string) error
	// Waiting, when set, is told when an install finds its lock held and begins to wait (tests).
	Waiting func()
}

// Progress is one step of an install.
type Progress struct {
	Kind, Identity string
	Phase          string // download, verify, unpack, installed
	Done, Total    int64  // bytes, for download
}

// Service is the toolchain store, discovery, catalog, installer and selector for every kind.
// Its methods are safe for concurrent use; installs are also exclusive across processes.
type Service struct {
	store       store
	http        Doer
	platform    Platform
	getenv      func(string) string
	homeDir     string
	now         func() time.Time
	sleep       func(context.Context, time.Duration) error
	retryPolicy RetryPolicy
	decoders    map[string]Decoder
	maxUnpacked int64
	probeTO     time.Duration
	progress    func(Progress)
	stall       time.Duration

	mu    sync.Mutex
	kinds map[string]Descriptor
	disc  map[string]*discoveryCache // by kind
	// packCatalogs serialises the asks of one kind's pack catalog (loadPackCatalog), so a job's
	// early warm (WarmPackCatalog) and its bind ask the pack once between them. Held only across
	// an ask of a pack already readied, never across a host start.
	packCatalogs map[string]*sync.Mutex
}

// New makes a Service over cfg.Root, creating it owner-only.
func New(cfg Config) (*Service, error) {
	if cfg.Root == "" {
		return nil, errors.New("toolchain: no store root")
	}
	s := &Service{
		http: cfg.HTTP, platform: cfg.Platform, getenv: cfg.Getenv, homeDir: cfg.HomeDir,
		now: cfg.Now, sleep: cfg.Sleep, retryPolicy: cfg.Retry.withDefaults(), decoders: cfg.Decoders,
		maxUnpacked: cfg.MaxUnpackedBytes, probeTO: cfg.ProbeTimeout, progress: cfg.Progress, stall: cfg.StallTimeout,
		kinds: map[string]Descriptor{}, disc: map[string]*discoveryCache{}, packCatalogs: map[string]*sync.Mutex{},
	}
	if s.http == nil {
		s.http = &http.Client{CheckRedirect: noPlainRedirect, Transport: defaultTransport()}
	}
	if s.stall <= 0 {
		s.stall = 60 * time.Second
	}
	if s.decoders["xz"] == nil {
		d := map[string]Decoder{"xz": XZ}
		for k, v := range cfg.Decoders {
			if v != nil {
				d[k] = v
			}
		}
		s.decoders = d
	}
	if s.platform.OS == "" {
		s.platform = HostPlatform()
	}
	if s.getenv == nil {
		s.getenv = os.Getenv
	}
	if s.homeDir == "" {
		s.homeDir, _ = os.UserHomeDir()
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.sleep == nil {
		s.sleep = sleepCtx
	}
	if s.probeTO <= 0 {
		s.probeTO = 10 * time.Second
	}
	root, err := filepath.Abs(cfg.Root)
	if err != nil {
		return nil, err
	}
	s.store = store{root: root, now: s.now, sync: cfg.Sync, waiting: cfg.Waiting}
	if s.store.sync == nil {
		s.store.sync = cas.SyncTree
	}
	if err := s.store.ensureRoot(); err != nil {
		return nil, err
	}
	return s, nil
}

// Root is the store's directory.
func (s *Service) Root() string { return s.store.root }

// Platform is the platform installs are chosen for.
func (s *Service) Platform() Platform { return s.platform }

// Register adds or replaces a kind's descriptor.
func (s *Service) Register(d Descriptor) error {
	if err := d.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.kinds[d.Kind] = d
	delete(s.disc, d.Kind)
	return nil
}

// Descriptor returns a registered kind's descriptor.
func (s *Service) Descriptor(kind string) (Descriptor, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, ok := s.kinds[kind]
	return d, ok
}

func (s *Service) descriptor(kind string) (Descriptor, error) {
	d, ok := s.Descriptor(kind)
	if !ok {
		return d, fmt.Errorf("toolchain: %q: %w", kind, ErrUnknownKind)
	}
	return d, nil
}

// Kinds lists the registered kinds.
func (s *Service) Kinds() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.kinds))
	for k := range s.kinds {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Installed is one toolchain on this machine: installed by the store, or discovered.
type Installed struct {
	Kind     string
	Identity string
	Vendor   string
	Version  Version
	// Home is the directory the toolchain is used from; Root the tree it lives in (the store
	// directory for a managed install, which differs from Home when the entry had a HomeSubdir).
	Home     string
	Root     string
	Managed  bool
	Source   string // "store", or where discovery found it: "env:NAME", "dir:PATTERN", "path:NAME"
	Platform Platform
	Features []string
	Channels []string
	SHA256   string // the archive's digest, for managed installs
}

// Token is toolchain:<kind>:<identity>.
func (i Installed) Token() string { return Token(i.Kind, i.Identity) }

func (i Installed) candidate() Candidate {
	return Candidate{Version: i.Version, Vendor: i.Vendor, Channels: i.Channels}
}

// Protocol is the install as the pack contract's Install.
func (i Installed) Protocol() protocol.Install {
	p := i.Platform
	return protocol.Install{Home: i.Home, Toolchain: i.Token(), Version: i.Version.String(),
		Vendor: i.Vendor, Platform: &p, Features: i.Features}
}

func (s *Service) fromMarker(m Marker) Installed {
	v, _ := ParseVersion(m.Version)
	root := s.store.dir(m.Kind, m.Identity)
	home := root
	if m.HomeSubdir != "" {
		home = filepath.Join(root, filepath.FromSlash(m.HomeSubdir))
	}
	return Installed{Kind: m.Kind, Identity: m.Identity, Vendor: m.Vendor, Version: v, Home: home,
		Root: root, Managed: true, Source: "store", Platform: m.Platform, Features: m.Features,
		Channels: m.Channels, SHA256: m.SHA256}
}

// Managed lists the store's complete installs of kind, newest first.
func (s *Service) Managed(kind string) []Installed {
	var out []Installed
	for _, m := range s.store.list(kind) {
		out = append(out, s.fromMarker(m))
	}
	sortNewest(out)
	return out
}

// Lookup returns the store's install of kind/identity.
func (s *Service) Lookup(kind, identity string) (Installed, bool) {
	if ValidIdentity(identity) != nil || !ValidKind(kind) {
		return Installed{}, false
	}
	m := s.store.marker(kind, identity)
	if m == nil {
		return Installed{}, false
	}
	return s.fromMarker(*m), true
}

func sortNewest(xs []Installed) {
	slices.SortStableFunc(xs, func(a, b Installed) int {
		if c := b.Version.Compare(a.Version); c != 0 {
			return c
		}
		return strings.Compare(a.Identity, b.Identity)
	})
}

// Touch records that an install was used, for garbage collection. Discovered installs are not
// tracked.
func (s *Service) Touch(i Installed) {
	if i.Managed {
		s.store.touch(i.Kind, i.Identity)
	}
}

// InstallOptions modify Install.
type InstallOptions struct {
	// AcceptUnverified installs an entry no checksum vouches for, records the digest it had, and
	// verifies every later download of that identity against the record.
	AcceptUnverified bool
	// Progress, when set, receives this install's progress as well as Config.Progress.
	Progress func(Progress)
	// Fetching, when set, is called once this caller holds the install lock and will download:
	// a caller that finds the identity installed, before or after waiting on the lock, never
	// hears it.
	Fetching func()
	// Mirror, when set, says where the entry's URL is downloaded from.
	Mirror func(url string) string
	// Login, when set, is the Authorization a download of url needs under an entry's realm ("" for
	// none); err is why one that may exist cannot be used, said when the host then refuses. It is sent
	// to url's origin alone (webreq.DropLogin), and never logged or kept.
	Login func(ctx context.Context, realm, url string) (authorization string, err error)
}

func (s *Service) report(p Progress) {
	if s.progress != nil {
		s.progress(p)
	}
}

// defaultTransport is jkd's transport (each asker's own proxy) with bounds on the steps that otherwise wait for
// the operating system's own timeouts: a host that drops packets fails in seconds, not minutes.
// A body that stops arriving is the download's stall timeout's.
func defaultTransport() http.RoundTripper {
	t := netproxy.Transport().Clone()
	t.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	t.TLSHandshakeTimeout = 15 * time.Second
	t.ResponseHeaderTimeout = 60 * time.Second
	return t
}

// Install puts one catalog entry into the store, unless it is there already, and returns it. Two
// callers installing the same identity, in this process or another, download it once: the second
// waits for the first and finds its install. The archive's sha256 is verified before anything is
// unpacked.
func (s *Service) Install(ctx context.Context, kind string, e Entry, opts InstallOptions) (Installed, error) {
	if opts.Mirror != nil {
		if from := opts.Mirror(e.URL); from != e.URL {
			e.URL, e.Realm = from, "" // the realm was the other address's
		}
	}
	report := s.report
	if opts.Progress != nil {
		report = func(p Progress) { s.report(p); opts.Progress(p) }
	}
	d, ok := s.Descriptor(kind)
	if !ok {
		d = Descriptor{Kind: kind} // a step tool needs no descriptor
	}
	if !ValidKind(kind) {
		return Installed{}, fmt.Errorf("toolchain: %q: %w", kind, ErrUnknownKind)
	}
	if err := e.validate(); err != nil {
		return Installed{}, fmt.Errorf("toolchain: %s: %w", kind, err)
	}
	id := e.identity(d)
	if err := ValidIdentity(id); err != nil {
		return Installed{}, err
	}
	if m := s.store.marker(kind, id); m != nil {
		inst := s.fromMarker(*m)
		s.Touch(inst)
		return inst, nil
	}
	release, err := s.store.lock(ctx, kind, id)
	if err != nil {
		return Installed{}, err
	}
	defer release()
	if m := s.store.marker(kind, id); m != nil { // installed while we waited
		inst := s.fromMarker(*m)
		s.Touch(inst)
		return inst, nil
	}

	if err := e.plainHTTPVouched(); err != nil {
		return Installed{}, fmt.Errorf("toolchain: %s %s: %w", kind, id, err)
	}
	want, err := s.expectedDigest(ctx, e)
	if err != nil {
		return Installed{}, err
	}
	unverified := false
	if want == "" {
		want = s.store.accepted(kind, id)
	}
	if want == "" && insecureURL(e.URL) {
		// Consent cannot vouch for bytes anyone on the path may have replaced.
		return Installed{}, fmt.Errorf("toolchain: %s %s from %s: %w: plain http and nothing vouches for the archive", kind, id, webreq.Redact(e.URL), ErrInsecure)
	}
	if want == "" {
		if !opts.AcceptUnverified {
			return Installed{}, fmt.Errorf("toolchain: %s %s from %s: %w", kind, id, webreq.Redact(e.URL), ErrUnverified)
		}
		unverified = true
	}

	dl, err := s.store.mkdir(downloadsDir)
	if err != nil {
		return Installed{}, err
	}
	if opts.Fetching != nil {
		opts.Fetching()
	}
	name := want
	if name == "" {
		h := sha256.Sum256([]byte(e.URL))
		name = "url-" + hexDigest(h)
	}
	part := filepath.Join(dl, name+".part")
	got, err := s.fetchVerified(ctx, kind, id, e, part, want, opts.Login, report)
	if err != nil {
		return Installed{}, err
	}

	stage, err := s.store.newStage(kind, id)
	if err != nil {
		return Installed{}, err
	}
	defer removeTree(stage)
	tree := filepath.Join(stage, "tree")
	if err := os.Mkdir(tree, 0o755); err != nil {
		return Installed{}, err
	}
	report(Progress{Kind: kind, Identity: id, Phase: "unpack"})
	fileName := e.FileName
	if fileName == "" {
		fileName = lastSegment(e.URL)
	}
	if err := extract(ctx, part, tree, extractOptions{format: e.Archive, strip: e.StripComponents,
		fileName: fileName, maxBytes: s.maxUnpacked, decoders: s.decoders}); err != nil {
		if errors.Is(err, ErrUnsafeArchive) {
			// The bytes are the ones the digest names and will never unpack: keep none of them.
			_ = os.Remove(part)
			_ = os.Remove(part + ".meta")
		}
		return Installed{}, err
	}
	home := tree
	if e.HomeSubdir != "" {
		home = filepath.Join(tree, filepath.FromSlash(e.HomeSubdir))
		if fi, err := os.Stat(home); err != nil || !fi.IsDir() {
			return Installed{}, fmt.Errorf("toolchain: %s %s: archive has no %s", kind, id, e.HomeSubdir)
		}
	}
	for _, m := range d.Inspect.Markers {
		if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(exeName(m, s.platformOf(e).OS)))); err != nil {
			return Installed{}, fmt.Errorf("toolchain: %s %s: archive has no %s", kind, id, m)
		}
	}
	features := slices.Clone(e.Features)
	for _, f := range d.Inspect.Features {
		if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(exeName(f.Marker, s.platformOf(e).OS)))); err == nil && !slices.Contains(features, f.Name) {
			features = append(features, f.Name)
		}
	}
	m := Marker{Kind: kind, Identity: id, Vendor: e.Vendor, Version: e.Version, Platform: e.Platform,
		HomeSubdir: e.HomeSubdir, URL: webreq.Redact(e.URL), SHA256: got, Unverified: unverified,
		Channels: e.Channels, Features: features, InstalledMs: s.now().UnixMilli()}
	mf, err := os.OpenFile(filepath.Join(tree, markerName), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return Installed{}, fmt.Errorf("toolchain: %s %s: archive carries %s: %w", kind, id, markerName, ErrUnsafeArchive)
	}
	b, _ := jsonIndent(m)
	_, err = mf.Write(b)
	if cerr := mf.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Installed{}, err
	}
	if err := s.store.place(tree, kind, id); err != nil {
		return Installed{}, err
	}
	if unverified {
		if err := s.store.recordAccepted(kind, id, got); err != nil {
			return Installed{}, err
		}
	}
	_ = os.Remove(part)
	_ = os.Remove(part + ".meta")
	mk := s.store.marker(kind, id)
	if mk == nil {
		return Installed{}, fmt.Errorf("toolchain: %s %s: %w", kind, id, errNoMarker)
	}
	inst := s.fromMarker(*mk)
	s.store.touch(kind, id)
	report(Progress{Kind: kind, Identity: id, Phase: "installed"})
	return inst, nil
}

func (s *Service) platformOf(e Entry) Platform {
	if e.Platform.OS != "" {
		return e.Platform
	}
	return s.platform
}

// fetchVerified downloads (resuming) and checks the digest; a mismatch discards the partial and
// downloads once more from scratch before failing.
func (s *Service) fetchVerified(ctx context.Context, kind, id string, e Entry, part, want string, login func(context.Context, string, string) (string, error), report func(Progress)) (string, error) {
	var header http.Header
	var unused error
	if e.Realm != "" && login != nil {
		var auth string
		if auth, unused = login(ctx, e.Realm, e.URL); auth != "" {
			header = http.Header{"Authorization": {auth}}
		}
	}
	named := webreq.Redact(e.URL)
	for attempt := 0; ; attempt++ {
		_, err := s.downloadWith(ctx, e.URL, part, e.SizeBytes, func(done, total int64) {
			report(Progress{Kind: kind, Identity: id, Phase: "download", Done: done, Total: total})
		}, header, nil)
		if err != nil {
			if unused != nil {
				err = fmt.Errorf("%w (its login was not used: %w)", err, unused)
			}
			return "", fmt.Errorf("toolchain: download %s: %w", named, err)
		}
		report(Progress{Kind: kind, Identity: id, Phase: "verify"})
		sum, _, err := cas.SumFile(part)
		if err != nil {
			return "", err
		}
		got := hexDigest(sum)
		if want == "" || got == want {
			return got, nil
		}
		_ = os.Remove(part)
		_ = os.Remove(part + ".meta")
		if attempt > 0 {
			return "", fmt.Errorf("toolchain: %s: sha256 %s, want %s: %w", named, got, want, ErrDigestMismatch)
		}
	}
}

// Uninstall removes a store install. Only trees the store installed are ever deleted, and never
// one another process holds (ErrInUse): a caller that holds the install itself lets go first.
func (s *Service) Uninstall(ctx context.Context, kind, identity string) error {
	if !ValidKind(kind) {
		return fmt.Errorf("toolchain: %q: %w", kind, ErrUnknownKind)
	}
	if err := ValidIdentity(identity); err != nil {
		return err
	}
	release, err := s.store.lock(ctx, kind, identity)
	if err != nil {
		return err
	}
	defer release()
	if s.store.marker(kind, identity) == nil {
		return fmt.Errorf("toolchain: %s: %w", Token(kind, identity), ErrNotManaged)
	}
	// An install another process holds (Hold) stays: its jobs or pack hosts run from it.
	unclaim, ok := s.store.claimForRemoval(kind, identity)
	if !ok {
		return fmt.Errorf("toolchain: %s: %w; it stays until that jk lets go of it (it exits, or its daemon stops)", Token(kind, identity), ErrInUse)
	}
	defer unclaim()
	return s.store.remove(kind, identity)
}

// GCOptions say what garbage collection may remove.
type GCOptions struct {
	// Unused is how long an install must have gone unused to be removed. Default 60 days.
	Unused time.Duration
	// Keep spares installs regardless of age, as its caller decides. An install held on disk
	// (Hold) is spared whatever Keep says.
	Keep func(Installed) bool
	// DryRun reports without removing.
	DryRun bool
}

// GCReport is what garbage collection removed (or would have).
type GCReport struct {
	Removed []Installed
	Bytes   int64    // the removed installs' files
	Scratch []string // stale staging trees, partial downloads, trash
}

// GC removes store installs unused for longer than opts.Unused that Keep does not spare, and
// stale scratch. An install held (Hold) or whose install lock another holds is skipped.
func (s *Service) GC(ctx context.Context, opts GCOptions) (GCReport, error) {
	if opts.Unused <= 0 {
		opts.Unused = 60 * 24 * time.Hour
	}
	var rep GCReport
	now := s.now()
	for _, kind := range s.store.kinds() {
		for _, m := range s.store.list(kind) {
			if err := ctx.Err(); err != nil {
				return rep, err
			}
			inst := s.fromMarker(m)
			if now.Sub(s.store.lastUsed(m)) < opts.Unused || (opts.Keep != nil && opts.Keep(inst)) {
				continue
			}
			size := treeBytes(s.store.dir(kind, m.Identity))
			if opts.DryRun {
				rep.Removed = append(rep.Removed, inst)
				rep.Bytes += size
				continue
			}
			if s.removeIfUnused(kind, m.Identity, func(mm Marker) bool { return now.Sub(s.store.lastUsed(mm)) >= opts.Unused }) {
				rep.Removed = append(rep.Removed, inst)
				rep.Bytes += size
			}
		}
	}
	if !opts.DryRun {
		rep.Scratch = append(rep.Scratch, s.store.sweep(stageDir, 6*time.Hour)...)
		rep.Scratch = append(rep.Scratch, s.store.sweep(downloadsDir, 7*24*time.Hour)...)
		rep.Scratch = append(rep.Scratch, s.store.sweep(trashDir, 0)...)
	}
	return rep, nil
}

// ManagedInstall is a store install with its last use and its size, for a cache limit's pass.
type ManagedInstall struct {
	Installed
	LastUsed time.Time
	Bytes    int64
}

// ByUse lists every store install of every kind (never a discovered one), least recently used
// first.
func (s *Service) ByUse(ctx context.Context) []ManagedInstall {
	var out []ManagedInstall
	for _, kind := range s.store.kinds() {
		for _, m := range s.store.list(kind) {
			if ctx.Err() != nil {
				return out
			}
			out = append(out, ManagedInstall{Installed: s.fromMarker(m), LastUsed: s.store.lastUsed(m),
				Bytes: treeBytes(s.store.dir(kind, m.Identity))})
		}
	}
	slices.SortStableFunc(out, func(a, b ManagedInstall) int { return a.LastUsed.Compare(b.LastUsed) })
	return out
}

// Evict removes a store install a cache limit takes, unless it was used after m.LastUsed (since
// the listing) or another process holds its install lock; it reports whether it went.
func (s *Service) Evict(m ManagedInstall) bool {
	return s.removeIfUnused(m.Kind, m.Identity, func(mm Marker) bool { return !s.store.lastUsed(mm).After(m.LastUsed) })
}

// removeIfUnused removes an install when nobody holds it (Hold), its install lock is free, and
// still (judged under both, as it is on disk now) unused says it may go. It reports whether it
// went. The tree is moved aside under the locks and deleted after them.
func (s *Service) removeIfUnused(kind, id string, unused func(Marker) bool) bool {
	unclaim, ok := s.store.claimForRemoval(kind, id)
	if !ok {
		return false
	}
	release, ok := s.store.tryLockNow(kind, id)
	if !ok {
		unclaim()
		return false
	}
	var moved string
	if mm := s.store.marker(kind, id); mm != nil && unused(*mm) {
		if dir, err := s.store.mkdir(trashDir); err == nil {
			moved, _ = s.store.moveAside(dir, kind, id)
		}
	}
	release()
	unclaim()
	if moved == "" {
		return false
	}
	removeTree(moved)
	return true
}

// treeBytes is the size of the regular files under dir; links are not followed.
func treeBytes(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}
