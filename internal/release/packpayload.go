package release

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cas"

	"jumpkick.build/jk/internal/osfile"
)

// A pack's payload is the part of a pack that a release does not put in every platform's archive:
// the platform-independent files (a JVM pack's jars) that most users of jk never load. The
// platform archive carries the pack's stub (its pack.json, describe file, agent texts, per-platform
// helpers and PayloadFile); the payload is its own archive in the version's directory, listed in
// the signed SHA256SUMS, and fetched the first time a host of the pack starts (or by
// `jk pack install <pack>`):
//
//	<base>/<v>/jk-pack-<pack>-<v>.tar.gz        the payload, the same bytes for every platform
//	<stub>/payload.json                         {"pack","version","archive","sha256","size"}
//
// The stub pins the payload's digest, and the stub came from an archive verified against the
// signed SHA256SUMS, so a fetched payload is checked against bytes the release key vouched for
// without fetching SHA256SUMS again (and without any key: a mirror or a copy on a USB stick serves).
// A payload is unpacked under the home by pack and version, beside a copy of its stub, into the
// directory the pack's host then runs from:
//
//	<home>/pack-payloads/<pack>/<v>/            the whole pack: stub and payload
//	<home>/pack-payloads/<pack>/<v>/.payload    the digest it was unpacked from, written last
//
// A binary only loads the payload its own stub names, so a self-update's next host start fetches
// the new version's payload; the old one stays for rollback until PrunePackPayloads.

// PayloadFile is the stub's description of its payload.
const PayloadFile = "payload.json"

// payloadMarker, inside an unpacked payload, is the digest of the archive it came from. It is
// written last, before the directory is renamed into place: a directory without it is not one.
const payloadMarker = ".payload"

// PackPayload is a stub's payload.json.
type PackPayload struct {
	Pack    string `json:"pack"`
	Version string `json:"version"`
	Archive string `json:"archive"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
}

var (
	hex64       = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[0-9a-f]{64}$`) })
	payloadName = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^jk-pack-[a-z][a-z0-9-]*-[0-9A-Za-z.+-]+\.tar\.gz$`) })
)

// PackArchiveName is the payload archive of pack at version.
func PackArchiveName(pack, version string) string {
	return "jk-pack-" + pack + "-" + version + ".tar.gz"
}

// ReadPackPayload reads stub/payload.json: nil, nil when the pack ships whole (a checkout's
// assembled pack, a test's).
func ReadPackPayload(stub string) (*PackPayload, error) {
	b, err := os.ReadFile(filepath.Join(stub, PayloadFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p PackPayload
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Join(stub, PayloadFile), err)
	}
	if p.Pack == "" || !versionRE().MatchString(p.Version) || !hex64().MatchString(p.SHA256) || p.Size <= 0 ||
		!payloadName().MatchString(p.Archive) || p.Archive != PackArchiveName(p.Pack, p.Version) {
		return nil, fmt.Errorf("%s: not a pack payload description", filepath.Join(stub, PayloadFile))
	}
	return &p, nil
}

// PackPayloadDir is where p is unpacked under home.
func PackPayloadDir(home string, p *PackPayload) string {
	return filepath.Join(home, "pack-payloads", p.Pack, p.Version)
}

// PackPayloadInstalled is p's directory under home when it holds exactly p (its marker names
// p's digest).
func PackPayloadInstalled(home string, p *PackPayload) (string, bool) {
	dir := PackPayloadDir(home, p)
	b, err := os.ReadFile(filepath.Join(dir, payloadMarker))
	return dir, err == nil && strings.TrimSpace(string(b)) == p.SHA256
}

// PackFetch is one payload install.
type PackFetch struct {
	Home string
	// Stub is the pack's directory in the release (where payload.json is).
	Stub    string
	Payload *PackPayload
	// Base is the release site the caller names (JK_RELEASES_URL), "" for the home's (HomeRelease:
	// [release] site, else DefaultBase); the payload is <base>/<v>/<archive>.
	Base string
	// From is a payload archive on disk to install instead of downloading one (an air-gapped
	// machine's copy); it is verified the same way.
	From string
	// Offline refuses a download.
	Offline bool
	Client  *http.Client
	// Progress hears each step of the install (nil: nothing). An install that finds the payload
	// already there has none; one from a file has no download step.
	Progress func(Step)
}

// PackRemedy is what a refused or failed payload install tells the user to do.
func PackRemedy(pack, version string) string {
	return fmt.Sprintf("fetch it with `jk pack install %s` while online; on a machine without the network, copy %s from the release site and run `jk pack install %s --from <file>`; "+
		"[release] site in the home's config.toml (or JK_RELEASES_URL) names a mirror of the release site, and JK_PACKS a directory holding an unpacked %s pack",
		pack, PackArchiveName(pack, version), pack, pack)
}

// InstallPackPayload makes the payload f.Payload present under f.Home and returns the pack's
// directory there. Two installs of one payload (two daemons, a daemon and `jk pack install`) take
// a lock and the second finds the first's. The archive is downloaded beside its destination (an
// interrupted download is resumed from where it stopped when the server allows, else restarted),
// checked against the stub's digest before a byte of it is unpacked, unpacked by the extractor
// the self-update uses into a fresh directory with the stub copied in, and renamed into place
// once complete: nothing ever loads half a pack.
func InstallPackPayload(ctx context.Context, f PackFetch) (string, error) {
	if f.Payload == nil {
		return f.Stub, nil
	}
	if dir, ok := PackPayloadInstalled(f.Home, f.Payload); ok {
		return dir, nil
	}
	// A cache of the home the person named, wherever its pack-payloads leads: the root is opened
	// at its real path, and nothing written leaves it.
	dir := filepath.Join(f.Home, "pack-payloads")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	real, err := osfile.EvalLinks(dir)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(real)
	if err != nil {
		return "", err
	}
	defer root.Close()
	return installPayload(ctx, f, root, dir)
}

// InstallOwnedPackPayload is InstallPackPayload for an update (the background one, jk self update):
// into the home o owns, through its root, checked with pack-payloads one of its own directories.
func InstallOwnedPackPayload(ctx context.Context, o Owned, f PackFetch) (string, error) {
	f.Home = o.Dir()
	h, err := ownFS(o)
	if err != nil {
		return "", err
	}
	defer h.close()
	if err := h.mkdirAll(payloadsDir); err != nil {
		return "", err
	}
	root, err := h.root.OpenRoot(payloadsDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	return installPayload(ctx, f, root, h.abs(payloadsDir))
}

// payloadsDir is the home's directory of pack payloads.
const payloadsDir = "pack-payloads"

// installPayload installs f.Payload into root, a home's pack-payloads (at dir), every path relative
// to it.
func installPayload(ctx context.Context, f PackFetch, root *os.Root, dir string) (string, error) {
	p := f.Payload
	if f.Progress == nil {
		f.Progress = func(Step) {}
	}
	installed := func() bool {
		b, err := root.ReadFile(filepath.Join(p.Pack, p.Version, payloadMarker))
		return err == nil && strings.TrimSpace(string(b)) == p.SHA256
	}
	dest := filepath.Join(dir, p.Pack, p.Version)
	if installed() {
		return dest, nil
	}
	if err := root.MkdirAll(p.Pack, 0o755); err != nil {
		return "", err
	}
	unlock, err := lockIn(ctx, root, filepath.Join(p.Pack, "."+p.Version+".lock"))
	if err != nil {
		return "", err
	}
	defer unlock()
	if installed() {
		return dest, nil // another install finished while this one waited
	}
	open := func() (*os.File, error) { return os.Open(f.From) }
	download := filepath.Join(p.Pack, "."+p.Version+".download")
	from := f.From // what a refusal names: the user's copy, or the URL asked
	if f.From == "" {
		if f.Offline {
			return "", fmt.Errorf("the %s pack %s is not on this machine and this build is offline: %s", p.Pack, p.Version, PackRemedy(p.Pack, p.Version))
		}
		if from, err = f.url(); err != nil {
			return "", err
		}
		if err := fetchPayload(ctx, f, from, root, download); err != nil {
			return "", err
		}
		open = func() (*os.File, error) { return root.Open(download) }
	}
	f.Progress(Step{Phase: "verify", Done: p.Size, Total: p.Size})
	in, err := open()
	if err != nil {
		return "", err
	}
	defer in.Close()
	h := sha256.New()
	if _, err := io.Copy(h, in); err != nil {
		return "", err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != p.SHA256 {
		if f.From == "" {
			in.Close()
			_ = root.Remove(download) // never resumed from: its bytes are wrong
		}
		return "", fmt.Errorf("%s: sha256 %s, the release's pack names %s: refused, nothing unpacked", from, got, p.SHA256)
	}
	f.Progress(Step{Phase: "unpack", Done: p.Size, Total: p.Size})
	rel := path.Join(p.Pack, p.Version)
	tmp := rel + ".part-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	fail := func(err error) (string, error) {
		_ = root.RemoveAll(filepath.FromSlash(tmp))
		return "", err
	}
	fi, err := in.Stat()
	if err != nil {
		return fail(err)
	}
	if _, err := in.Seek(0, io.SeekStart); err != nil {
		return fail(err)
	}
	if err := unpackIn(in, fi.Size(), p.Archive, root, tmp); err != nil {
		return fail(err)
	}
	if err := copyStub(f.Stub, root, tmp); err != nil {
		return fail(err)
	}
	if err := root.WriteFile(filepath.FromSlash(path.Join(tmp, payloadMarker)), []byte(p.SHA256+"\n"), 0o644); err != nil {
		return fail(err)
	}
	_ = root.RemoveAll(filepath.FromSlash(rel)) // one without its marker: an older layout or a hand-made copy
	if err := root.Rename(filepath.FromSlash(tmp), filepath.FromSlash(rel)); err != nil {
		return fail(err)
	}
	if f.From == "" {
		_ = root.Remove(download)
	}
	cleanParts(root, p.Pack, p.Version)
	return dest, nil
}

// lockIn takes the lock file rel under root, waiting for another holder (or ctx).
func lockIn(ctx context.Context, root *os.Root, rel string) (func(), error) {
	lf, err := openLockFile(root, rel, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		unlock, ok, err := cas.TryLockOpen(lf)
		if err != nil {
			lf.Close()
			return nil, err
		}
		if ok {
			return func() { unlock(); lf.Close() }, nil
		}
		select {
		case <-ctx.Done():
			lf.Close()
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// openLockFile opens the lock file rel under root for reading and writing, creating it when it is
// not there. It never opens with O_CREAT alone: macOS answers openat(dir, name, O_CREAT) with
// ENOENT when another thread or process creates name in dir at the same moment (two installs of
// one payload did, nearly every time, on macOS 27). An existing file is opened plainly; a missing
// one is created exclusively, and the install that loses that race opens the winner's.
func openLockFile(root *os.Root, rel string, perm os.FileMode) (*os.File, error) {
	var err error
	for range 8 {
		var f *os.File
		if f, err = root.OpenFile(rel, os.O_RDWR, 0); err == nil || !errors.Is(err, os.ErrNotExist) {
			return f, err
		}
		if f, err = root.OpenFile(rel, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm); err == nil || !errors.Is(err, os.ErrExist) {
			return f, err
		}
	}
	return nil, err
}

// copyStub copies the stub's files into dir under root. A file the payload already put there must
// be the same bytes (the pack's notices travel in both halves); any other is refused.
func copyStub(stub string, root *os.Root, dir string) error {
	return filepath.Walk(stub, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(stub, p)
		t := filepath.Join(filepath.FromSlash(dir), rel)
		if fi.IsDir() {
			return root.MkdirAll(t, 0o755)
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		if _, err := root.Lstat(t); err == nil {
			a, _ := os.ReadFile(p)
			b, _ := root.ReadFile(t)
			if bytes.Equal(a, b) {
				return nil
			}
			return fmt.Errorf("the pack's payload and its stub hold different %s", filepath.ToSlash(rel))
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := root.OpenFile(t, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fi.Mode().Perm())
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		return err
	})
}

// cleanParts removes the unpack directories an interrupted install of version left in pack's
// directory under root.
func cleanParts(root *os.Root, pack, version string) {
	d, err := root.Open(pack)
	if err != nil {
		return
	}
	names, _ := d.Readdirnames(-1)
	d.Close()
	for _, n := range names {
		if strings.HasPrefix(n, version+".part-") {
			_ = root.RemoveAll(filepath.Join(pack, n))
		}
	}
}

// noDowngrade refuses a redirect from https to http: the bytes are checked anyway, but a
// downgrade is never what a release site means.
func noDowngrade(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("too many redirects")
	}
	if len(via) > 0 && via[0].URL.Scheme == "https" && req.URL.Scheme != "https" {
		return fmt.Errorf("refusing a redirect from %s to %s", via[0].URL, req.URL)
	}
	return nil
}

// url is where f's payload is downloaded from: the site alone, since the stub's digest is what the
// payload is checked against and no key is needed. A config.toml that does not read stops the
// fetch: the default site would be asked in place of the one it may name.
func (f *PackFetch) url() (string, error) {
	p, site := f.Payload, f.Base
	var err error
	if site == "" {
		site, err = HomeSite(f.Home)
	} else {
		err = CheckSite(site)
	}
	if err != nil {
		return "", fmt.Errorf("the %s pack %s is not on this machine and was not fetched: %w", p.Pack, p.Version, err)
	}
	return strings.TrimRight(site, "/") + "/" + p.Version + "/" + p.Archive, nil
}

// fetchPayload downloads f's payload from url into file under root, resuming what an earlier attempt
// left. That may be another site's bytes: when the whole does not have the payload's digest, it is
// deleted and url is asked for all of it, so a site is blamed only for what it served.
func fetchPayload(ctx context.Context, f PackFetch, url string, root *os.Root, file string) error {
	resumed, err := downloadPayload(ctx, f, url, root, file)
	if err != nil || !resumed {
		return err
	}
	in, err := root.Open(file)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(h, in)
	in.Close()
	if err != nil || hex.EncodeToString(h.Sum(nil)) == f.Payload.SHA256 {
		return err
	}
	if err := root.Remove(file); err != nil {
		return err
	}
	_, err = downloadPayload(ctx, f, url, root, file)
	return err
}

// downloadPayload is one download of f's payload from url into file under root. It goes on from a
// partial file when the server answers a range request with 206, and never writes more than the
// payload's size. resumed: file holds bytes an earlier attempt left.
func downloadPayload(ctx context.Context, f PackFetch, url string, root *os.Root, file string) (resumed bool, err error) {
	p := f.Payload
	client := f.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Minute, CheckRedirect: noDowngrade}
	}
	var have int64
	if fi, err := root.Stat(file); err == nil {
		have = fi.Size()
		if have > p.Size {
			_ = root.Remove(file)
			have = 0
		}
	}
	if have == p.Size {
		return true, nil // complete from an interrupted run; the digest decides
	}
	refuse := func(err error) (bool, error) {
		return false, fmt.Errorf("the %s pack %s is not on this machine and could not be fetched from %s: %v; %s", p.Pack, p.Version, url, err, PackRemedy(p.Pack, p.Version))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return refuse(err)
	}
	if have > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(have, 10)+"-")
	}
	resp, err := client.Do(req)
	if err != nil {
		return refuse(err)
	}
	defer resp.Body.Close()
	flags := os.O_CREATE | os.O_WRONLY
	switch {
	case resp.StatusCode == http.StatusPartialContent && have > 0:
		flags |= os.O_APPEND
		f.Progress(Step{Phase: "download", Done: have, Total: p.Size, From: url, Resumed: true})
	case resp.StatusCode == http.StatusOK:
		flags |= os.O_TRUNC
		have = 0
		f.Progress(Step{Phase: "download", Total: p.Size, From: url})
	default:
		return refuse(errors.New(resp.Status))
	}
	out, err := root.OpenFile(file, flags, 0o644)
	if err != nil {
		return false, err
	}
	pr := &progressWriter{done: have, total: p.Size, report: func(done, total int64) {
		f.Progress(Step{Phase: "download", Done: done, Total: total})
	}}
	n, err := io.Copy(io.MultiWriter(out, pr), io.LimitReader(resp.Body, p.Size-have+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return refuse(fmt.Errorf("the download stopped at %s of %s (%v); the next attempt resumes it", mib(have+n), mib(p.Size), err))
	}
	if have+n > p.Size {
		_ = root.Remove(file)
		return false, fmt.Errorf("%s: the server sent more than the %d bytes the release's pack is: refused, nothing unpacked", url, p.Size)
	}
	if have+n < p.Size {
		return refuse(fmt.Errorf("the download stopped at %d of %d bytes; the next attempt resumes it", have+n, p.Size))
	}
	return have > 0, nil
}

func mib(n int64) string { return fmt.Sprintf("%.1f MB", float64(n)/1e6) }

// progressWriter reports a download's bytes at most every 2% (and at the end), or every MB when
// the size is unknown.
type progressWriter struct {
	done, total, last int64
	report            func(done, total int64)
}

func (w *progressWriter) Write(b []byte) (int, error) {
	w.done += int64(len(b))
	step := w.total / 50
	if w.total <= 0 {
		step = 1 << 20
	}
	if w.report != nil && (w.done-w.last >= step || w.done == w.total) {
		w.last = w.done
		w.report(w.done, w.total)
	}
	return len(b), nil
}

// PrunePackPayloads removes the payloads of the home o owns of every version keep refuses (the
// self-update keeps the current version's and the one rollback returns to), through its root.
func PrunePackPayloads(o Owned, keep func(version string) bool) []string {
	h, err := ownFS(o)
	if err != nil {
		return nil
	}
	defer h.close()
	return h.prunePayloads(keep)
}

// prunePayloads is PrunePackPayloads in h.
func (h *homeFS) prunePayloads(keep func(version string) bool) []string {
	var gone []string
	for _, pk := range h.readDir(payloadsDir) {
		if !pk.IsDir() {
			continue
		}
		for _, v := range h.readDir(path.Join(payloadsDir, pk.Name())) {
			if !v.IsDir() || strings.Contains(v.Name(), ".part-") || keep(v.Name()) {
				continue
			}
			if h.removeAll(path.Join(payloadsDir, pk.Name(), v.Name())) == nil {
				gone = append(gone, pk.Name()+" "+v.Name())
			}
		}
	}
	return gone
}
