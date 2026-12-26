package toolchain

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/webreq"
	"jumpkick.build/jk/protocol"
)

// Archive formats an Entry may name.
const (
	ArchiveTarGz = "tar.gz"
	ArchiveTarXz = "tar.xz"
	ArchiveTar   = "tar"
	ArchiveZip   = "zip"
	ArchiveNone  = "none" // a single file, installed as Entry.FileName
)

// Entry is one downloadable build of a kind for one platform: the protocol's catalog entry.
// Identity defaults to the descriptor's template. SHA256 is the archive's digest (lower-case hex);
// when empty, ChecksumURL must name a file that holds it (a bare digest, or "digest  filename"
// lines as sha256sum writes). HomeSubdir is where the home is inside the unpacked tree
// ("Contents/Home"); FileName names the installed file of an ArchiveNone entry (default: the URL's
// last segment).
type Entry protocol.ToolchainCatalogEntry

// Signature is an Ed25519 signature over the bytes of the entry's checksum file, checked against
// a public key the catalog carries.
type Signature = protocol.Signature

// entries converts the protocol's catalog entries.
func entries(xs []protocol.ToolchainCatalogEntry) []Entry {
	out := make([]Entry, len(xs))
	for i, x := range xs {
		out[i] = Entry(x)
	}
	return out
}

func (e Entry) validate() error {
	if e.URL == "" {
		return errors.New("no url")
	}
	if _, err := ParseVersion(e.Version); err != nil {
		return err
	}
	switch e.Archive {
	case ArchiveTarGz, ArchiveTarXz, ArchiveTar, ArchiveZip, ArchiveNone:
	default:
		return fmt.Errorf("archive %q is not one of tar.gz, tar.xz, tar, zip, none", e.Archive)
	}
	if e.SHA256 != "" && !validHex(e.SHA256) {
		return fmt.Errorf("sha256 %q is not 64 lower-case hex digits", e.SHA256)
	}
	if e.StripComponents < 0 {
		return errors.New("negative stripComponents")
	}
	if e.HomeSubdir != "" && !relInside(e.HomeSubdir) {
		return fmt.Errorf("homeSubdir %q is not below the tree", e.HomeSubdir)
	}
	if e.FileName != "" && ValidIdentity(e.FileName) != nil {
		return fmt.Errorf("fileName %q is not one path segment", e.FileName)
	}
	if s := e.Signature; s != nil && (s.Alg != "ed25519" || s.URL == "" || s.PublicKey == "" || e.ChecksumURL == "") {
		return errors.New("signature needs alg ed25519, url, publicKey and a checksumUrl it signs")
	}
	return nil
}

// ErrInsecure refuses an archive whose digest would come over plain http: whoever can change
// the bytes on the way can change the checksum served beside them.
var ErrInsecure = errors.New("insecure download")

// plainHTTPAllowed reports whether plain http to host is as good as https: loopback, where
// nothing sits on the path (tests, a local mirror).
var plainHTTPAllowed = func(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// insecureURL reports a plain-http URL to a host that is not loopback.
func insecureURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && strings.EqualFold(u.Scheme, "http") && !plainHTTPAllowed(u.Hostname())
}

// noPlainRedirect is the default client's redirect rule: Go's limit of ten, and never from https
// to a plain-http host that is not loopback. The plain-http rules above judge the URLs a catalog
// names; a redirect must not take a checksum file, an index or an archive asked for over https
// onto plain http behind their back. A package's login stays at the origin it was given for.
func noPlainRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if len(via) > 0 && strings.EqualFold(via[0].URL.Scheme, "https") && insecureURL(req.URL.String()) {
		return fmt.Errorf("%w: %s redirected to plain http (%s)", ErrInsecure, webreq.Redact(via[0].URL.String()), webreq.Redact(req.URL.String()))
	}
	webreq.DropLogin(req, via)
	return nil
}

// plainHTTPVouched refuses an entry whose archive digest would be read from a checksum file
// served over plain http with no signature over it: the entry's own sha256 or a signature
// checked against the catalog's key vouch whatever the transport, https vouches for the server.
func (e Entry) plainHTTPVouched() error {
	if e.SHA256 != "" || e.ChecksumURL == "" || e.Signature != nil || !insecureURL(e.ChecksumURL) {
		return nil
	}
	return fmt.Errorf("%w: the checksum file %s is plain http and unsigned", ErrInsecure, e.ChecksumURL)
}

func validHex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !isDigit(c) && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (e Entry) version() Version { v, _ := ParseVersion(e.Version); return v }

// identity is the entry's identity under descriptor d.
func (e Entry) identity(d Descriptor) string {
	if e.Identity != "" {
		return e.Identity
	}
	return d.IdentityOf(e.Vendor, e.Version, e.Platform)
}

// Download is the entry as the protocol's toolchain/select download.
func (e Entry) Download() protocol.Download {
	d := protocol.Download{URL: e.URL, SizeBytes: e.SizeBytes, Archive: e.Archive,
		StripComponents: e.StripComponents, HomeSubdir: e.HomeSubdir, ChecksumURL: e.ChecksumURL,
		FileName: e.FileName}
	if e.SHA256 != "" {
		d.Digest = "sha256:" + e.SHA256
	}
	if e.Signature != nil {
		sig := *e.Signature
		d.Signature = &sig
	}
	if e.Platform.OS != "" {
		p := e.Platform
		d.Platform = &p
	}
	return d
}

// EntryFromDownload turns a pack's toolchain/select download into an entry. Only sha256 digests
// can be verified; a download without a digest must name a checksum file. The download's own
// platform, when it names one, wins over p.
func EntryFromDownload(identity, vendor, version string, p Platform, dl protocol.Download) (Entry, error) {
	e := Entry{Identity: identity, Vendor: vendor, Version: version, Platform: p, URL: dl.URL,
		ChecksumURL: dl.ChecksumURL, SizeBytes: dl.SizeBytes, Archive: dl.Archive,
		StripComponents: dl.StripComponents, HomeSubdir: dl.HomeSubdir, FileName: dl.FileName}
	switch alg, hexd, ok := strings.Cut(dl.Digest, ":"); {
	case dl.Digest == "" && dl.ChecksumURL != "":
	case dl.Digest == "":
		return Entry{}, errors.New("toolchain: download has neither a digest nor a checksumUrl")
	case !ok || alg != "sha256":
		return Entry{}, fmt.Errorf("toolchain: digest %q is not sha256", dl.Digest)
	default:
		e.SHA256 = hexd
	}
	if dl.Signature != nil {
		sig := *dl.Signature
		e.Signature = &sig
	}
	if dl.Platform != nil {
		e.Platform = *dl.Platform
	}
	return e, e.validate()
}

// Catalog is the downloadable builds of one kind.
type Catalog struct {
	Kind    string  `json:"kind"`
	Entries []Entry `json:"entries"`
}

// ParseCatalog reads a catalog document.
func ParseCatalog(data []byte) (Catalog, error) {
	var c Catalog
	if err := json.Unmarshal(data, &c); err != nil {
		return c, fmt.Errorf("toolchain: catalog: %w", err)
	}
	for i, e := range c.Entries {
		if err := e.validate(); err != nil {
			return c, fmt.Errorf("toolchain: catalog %s entry %d: %w", c.Kind, i, err)
		}
	}
	return c, nil
}

// For returns the entries for platform p, newest first.
func (c Catalog) For(p Platform) []Entry {
	var out []Entry
	for _, e := range c.Entries {
		if PlatformMatches(e.Platform, p) {
			out = append(out, e)
		}
	}
	slices.SortStableFunc(out, func(a, b Entry) int { return b.version().Compare(a.version()) })
	return out
}

// ResolveChannel turns a channel into the version line of the newest entry carrying it ("latest":
// the newest stable entry). ok is false when no entry carries it.
func (c Catalog) ResolveChannel(channel string, p Platform, rule LevelRule) (Version, bool) {
	for _, e := range c.For(p) {
		v := e.version()
		if channel == ChannelLatest {
			if !v.Prerelease() {
				return v.Level(levelComponents(rule)), true
			}
			continue
		}
		if slices.Contains(e.Channels, channel) {
			return v.Level(levelComponents(rule)), true
		}
	}
	return Version{}, false
}

// Doer sends HTTP requests; *http.Client is one.
type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

// catalogCache is the on-disk copy of a fetched index.
type catalogCache struct {
	URL       string  `json:"url"`
	FetchedMs int64   `json:"fetchedMs"`
	ETag      string  `json:"etag,omitempty"`
	TTLMs     int64   `json:"ttlMs,omitempty"`
	Catalog   Catalog `json:"catalog"`
	// Reads are the files a pack's answer was made from, each as fileState saw it then.
	Reads map[string]string `json:"reads,omitempty"`
}

// readsHold reports whether every file the answer was made from is as it was.
func (c catalogCache) readsHold() bool {
	for p, st := range c.Reads {
		if fileState(p) != st {
			return false
		}
	}
	return true
}

// fileState says whether path is as it was: its size and modification time, "" when there is none.
func fileState(path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixNano())
}

const defaultCatalogTTL = 12 * time.Hour

// loadCatalog returns the descriptor's catalog: inline entries, then the index at Catalog.URL,
// fetched at most once per TTL and kept on disk. A failed refresh falls back to the copy on disk
// however old; with neither, the error. Offline uses only the copy on disk.
func (s *Service) loadCatalog(ctx context.Context, d Descriptor, offline bool) (Catalog, error) {
	c := Catalog{Kind: d.Kind, Entries: entries(d.Catalog.Entries)}
	if d.Catalog.URL == "" {
		return c, nil
	}
	path := filepath.Join(s.store.stateDir(), "catalog-"+d.Kind+".json")
	var cached catalogCache
	haveCache := false
	if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &cached) == nil && cached.URL == d.Catalog.URL {
		haveCache = true
	}
	ttl := defaultCatalogTTL
	if d.Catalog.TTLMs > 0 {
		ttl = time.Duration(d.Catalog.TTLMs) * time.Millisecond
	}
	fresh := haveCache && s.now().Sub(time.UnixMilli(cached.FetchedMs)) < ttl
	if !fresh && !offline {
		fetched, etag, notModified, err := s.fetchIndex(ctx, d.Catalog.URL, cached.ETag)
		switch {
		case err == nil && notModified && haveCache:
			cached.FetchedMs = s.now().UnixMilli()
			s.writeJSON(path, cached)
		case err == nil && !notModified:
			fetched.Kind = d.Kind
			cached = catalogCache{URL: d.Catalog.URL, FetchedMs: s.now().UnixMilli(), ETag: etag, Catalog: fetched}
			haveCache = true
			s.writeJSON(path, cached)
		case !haveCache:
			if err == nil {
				err = errors.New("not modified, but nothing cached")
			}
			return c, fmt.Errorf("toolchain: %s catalog %s: %w", d.Kind, d.Catalog.URL, err)
		}
	}
	if !haveCache && offline {
		return c, nil
	}
	c.Entries = append(c.Entries, cached.Catalog.Entries...)
	return c, nil
}

// loadPackCatalog is the entries the pack serves through toolchain/catalog: asked at most once per
// TTL (the answer's, else the descriptor's, else 12 hours), sooner when a file the answer was made
// from (CatalogResult.Reads) changed, and kept on disk; a failed ask falls
// back to the copy on disk however old; offline uses only that copy. Callers that find the copy
// stale ready their pack (index) first, outside the kind's lock, then ask one at a time under it:
// the first ready asks, and the others find its answer on disk. No caller waits under the lock for
// a pack host to start (ticket JK-ZTP8N: a group root's warm-up held it while its host waited for
// memory the other workspaces' plans held, they waiting on the lock).
func (s *Service) loadPackCatalog(ctx context.Context, d Descriptor, offline bool, index PackIndex) ([]Entry, error) {
	s.mu.Lock()
	mu := s.packCatalogs[d.Kind]
	if mu == nil {
		mu = &sync.Mutex{}
		if s.packCatalogs == nil {
			s.packCatalogs = map[string]*sync.Mutex{}
		}
		s.packCatalogs[d.Kind] = mu
	}
	s.mu.Unlock()
	path := filepath.Join(s.store.stateDir(), "catalog-"+d.Kind+"-pack.json")
	read := func() (cached catalogCache, have, fresh bool) {
		if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &cached) == nil && cached.URL == packIndexURL {
			have = true
		}
		ttl := defaultCatalogTTL
		if d.Catalog.TTLMs > 0 {
			ttl = time.Duration(d.Catalog.TTLMs) * time.Millisecond
		}
		if cached.TTLMs > 0 {
			ttl = time.Duration(cached.TTLMs) * time.Millisecond
		}
		return cached, have, have && s.now().Sub(time.UnixMilli(cached.FetchedMs)) < ttl && (offline || cached.readsHold())
	}
	answer := func(cached catalogCache, have bool) []Entry {
		if !have {
			return nil
		}
		return cached.Catalog.Entries
	}
	cached, have, fresh := read()
	if fresh || offline {
		return answer(cached, have), nil
	}
	ask, done, err := index(ctx)
	if err != nil {
		if cached, have, _ = read(); have { // another caller's answer, while this one readied
			return answer(cached, have), nil
		}
		return nil, fmt.Errorf("toolchain: %s catalog from its pack: %w", d.Kind, err)
	}
	defer done()
	mu.Lock()
	defer mu.Unlock()
	if cached, have, fresh = read(); fresh {
		return answer(cached, have), nil
	}
	r, err := ask(ctx)
	switch {
	case err == nil:
		var es []Entry
		for _, e := range entries(r.Entries) {
			if e.validate() == nil {
				es = append(es, e)
			}
		}
		cached = catalogCache{URL: packIndexURL, FetchedMs: s.now().UnixMilli(), TTLMs: r.TTLMs, Catalog: Catalog{Kind: d.Kind, Entries: es}}
		for _, p := range r.Reads {
			if cached.Reads == nil {
				cached.Reads = map[string]string{}
			}
			cached.Reads[p] = fileState(p)
		}
		have = true
		s.writeJSON(path, cached)
	case !have:
		return nil, fmt.Errorf("toolchain: %s catalog from its pack: %w", d.Kind, err)
	}
	return answer(cached, have), nil
}

// packIndexURL marks a cached catalog as the pack's answer.
const packIndexURL = "pack:toolchain/catalog"

func (s *Service) fetchIndex(ctx context.Context, url, etag string) (Catalog, string, bool, error) {
	var body []byte
	var newTag string
	notModified := false
	err := s.retry(ctx, func() (bool, time.Duration, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return false, 0, err
		}
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		resp, err := s.http.Do(req)
		if err != nil {
			return true, 0, err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotModified {
			notModified = true
			return false, 0, nil
		}
		if resp.StatusCode != http.StatusOK {
			return retryable(resp.StatusCode), retryAfter(resp, s.now()), fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		body, err = io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		newTag = resp.Header.Get("ETag")
		return true, 0, err
	})
	if err != nil || notModified {
		return Catalog{}, "", notModified, err
	}
	c, err := ParseCatalog(body)
	return c, newTag, false, err
}

func jsonIndent(v any) ([]byte, error) { return json.MarshalIndent(v, "", "  ") }

func (s *Service) writeJSON(path string, v any) {
	b, err := jsonIndent(v)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	_ = cas.WriteFileAtomic(path, b, 0o600)
}

// fetchSmall GETs a small document (a checksum file, a signature) with the retry policy.
func (s *Service) fetchSmall(ctx context.Context, url string) ([]byte, error) {
	var body []byte
	err := s.retry(ctx, func() (bool, time.Duration, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return false, 0, err
		}
		resp, err := s.http.Do(req)
		if err != nil {
			return true, 0, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return retryable(resp.StatusCode), retryAfter(resp, s.now()), fmt.Errorf("%s: HTTP %d", url, resp.StatusCode)
		}
		body, err = io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		return true, 0, err
	})
	return body, err
}

// expectedDigest settles the sha256 an entry's archive must have: the entry's own, else the one
// its checksum file lists (for the file named by the URL's last segment). A declared signature is
// checked over the checksum file before it is believed. "" means nothing vouches for the archive.
func (s *Service) expectedDigest(ctx context.Context, e Entry) (string, error) {
	if e.ChecksumURL == "" {
		return e.SHA256, nil
	}
	sums, err := s.fetchSmall(ctx, e.ChecksumURL)
	if err != nil {
		return "", err
	}
	if e.Signature != nil {
		if err := s.checkSignature(ctx, e.Signature, sums); err != nil {
			return "", err
		}
	}
	d, err := findChecksum(sums, lastSegment(e.URL))
	if err != nil {
		return "", fmt.Errorf("toolchain: %s: %w", e.ChecksumURL, err)
	}
	if e.SHA256 != "" && e.SHA256 != d {
		return "", fmt.Errorf("toolchain: %s lists %s, the entry says %s: %w", e.ChecksumURL, d, e.SHA256, ErrDigestMismatch)
	}
	return d, nil
}

func (s *Service) checkSignature(ctx context.Context, sig *Signature, signed []byte) error {
	raw, err := s.fetchSmall(ctx, sig.URL)
	if err != nil {
		return err
	}
	if len(raw) != ed25519.SignatureSize {
		dec, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if derr != nil {
			return fmt.Errorf("toolchain: signature %s is neither raw nor base64", sig.URL)
		}
		raw = dec
	}
	pub, err := base64.StdEncoding.DecodeString(sig.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("toolchain: signature public key is not a base64 Ed25519 key")
	}
	if !ed25519.Verify(ed25519.PublicKey(pub), signed, raw) {
		return fmt.Errorf("toolchain: signature %s does not verify: %w", sig.URL, ErrBadSignature)
	}
	return nil
}

// findChecksum reads a bare digest or sha256sum lines ("<hex>  [*]<name>").
func findChecksum(b []byte, name string) (string, error) {
	sc := bufio.NewScanner(bytes.NewReader(b))
	var only string
	lines := 0
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 {
			continue
		}
		lines++
		h := strings.ToLower(f[0])
		if !validHex(h) {
			continue
		}
		if len(f) == 1 {
			only = h
			continue
		}
		if strings.TrimPrefix(f[1], "*") == name || baseName(strings.TrimPrefix(f[1], "*")) == name {
			return h, nil
		}
	}
	if only != "" && lines == 1 {
		return only, nil
	}
	return "", fmt.Errorf("no sha256 for %s", name)
}

func baseName(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

func lastSegment(url string) string {
	u := url
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	return baseName(u)
}

// hexDigest is a cas.Digest as lower-case hex.
func hexDigest(d cas.Digest) string { return hex.EncodeToString(d[:]) }
