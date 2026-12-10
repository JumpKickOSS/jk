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
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cas"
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
	// Base is the release site (DefaultBase when empty); the payload is <base>/<v>/<archive>.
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
		"JK_RELEASES_URL names a mirror of the release site, and JK_PACKS a directory holding an unpacked %s pack",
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
	p := f.Payload
	if p == nil {
		return f.Stub, nil
	}
	if f.Progress == nil {
		f.Progress = func(Step) {}
	}
	if dir, ok := PackPayloadInstalled(f.Home, p); ok {
		return dir, nil
	}
	parent := filepath.Dir(PackPayloadDir(f.Home, p))
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", err
	}
	unlock, err := cas.LockFile(filepath.Join(parent, "."+p.Version+".lock"))
	if err != nil {
		return "", err
	}
	defer unlock()
	if dir, ok := PackPayloadInstalled(f.Home, p); ok {
		return dir, nil // another install finished while this one waited
	}
	archive := f.From
	if archive == "" {
		if f.Offline {
			return "", fmt.Errorf("the %s pack %s is not on this machine and this build is offline: %s", p.Pack, p.Version, PackRemedy(p.Pack, p.Version))
		}
		archive = filepath.Join(parent, "."+p.Version+".download")
		if err := download(ctx, f, archive); err != nil {
			return "", err
		}
	}
	f.Progress(Step{Phase: "verify", Done: p.Size, Total: p.Size})
	got, err := fileSHA256(archive)
	if err != nil {
		return "", err
	}
	if got != p.SHA256 {
		if f.From == "" {
			_ = os.Remove(archive) // never resumed from: its bytes are wrong
		}
		return "", fmt.Errorf("%s: sha256 %s, the release's pack names %s: refused, nothing unpacked", filepath.Base(archive), got, p.SHA256)
	}
	f.Progress(Step{Phase: "unpack", Done: p.Size, Total: p.Size})
	dest := PackPayloadDir(f.Home, p)
	tmp := dest + ".part-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	fail := func(err error) (string, error) {
		_ = os.RemoveAll(tmp)
		return "", err
	}
	if err := unpackFile(archive, p.Archive, tmp); err != nil {
		return fail(err)
	}
	if err := copyStub(f.Stub, tmp); err != nil {
		return fail(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, payloadMarker), []byte(p.SHA256+"\n"), 0o644); err != nil {
		return fail(err)
	}
	_ = os.RemoveAll(dest) // one without its marker: an older layout or a hand-made copy
	if err := os.Rename(tmp, dest); err != nil {
		return fail(err)
	}
	if f.From == "" {
		_ = os.Remove(archive)
	}
	cleanParts(parent, p.Version)
	return dest, nil
}

// copyStub copies the stub's files into dir. A file the payload already put there must be the same
// bytes (the pack's notices travel in both halves); any other is refused.
func copyStub(stub, dir string) error {
	return filepath.Walk(stub, func(path string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(stub, path)
		t := filepath.Join(dir, rel)
		if fi.IsDir() {
			return os.MkdirAll(t, 0o755)
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		if _, err := os.Lstat(t); err == nil {
			a, _ := os.ReadFile(path)
			b, _ := os.ReadFile(t)
			if bytes.Equal(a, b) {
				return nil
			}
			return fmt.Errorf("the pack's payload and its stub hold different %s", filepath.ToSlash(rel))
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(t, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fi.Mode().Perm())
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

// cleanParts removes the unpack directories an interrupted install of version left in parent.
func cleanParts(parent, version string) {
	ents, _ := os.ReadDir(parent)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), version+".part-") {
			_ = os.RemoveAll(filepath.Join(parent, e.Name()))
		}
	}
}

func fileSHA256(file string) (string, error) {
	in, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer in.Close()
	h := sha256.New()
	if _, err := io.Copy(h, in); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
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

// download fetches f's payload into file, resuming a partial one when the server answers a range
// request with 206, never writing more than the payload's size.
func download(ctx context.Context, f PackFetch, file string) error {
	p := f.Payload
	base := strings.TrimRight(f.Base, "/")
	if base == "" {
		base = DefaultBase
	}
	url := base + "/" + p.Version + "/" + p.Archive
	client := f.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Minute, CheckRedirect: noDowngrade}
	}
	var have int64
	if fi, err := os.Stat(file); err == nil {
		have = fi.Size()
		if have > p.Size {
			_ = os.Remove(file)
			have = 0
		}
	}
	if have == p.Size {
		return nil // complete from an interrupted run; the digest decides
	}
	refuse := func(err error) error {
		return fmt.Errorf("the %s pack %s is not on this machine and could not be fetched from %s: %v; %s", p.Pack, p.Version, url, err, PackRemedy(p.Pack, p.Version))
	}
	if strings.HasPrefix(url, "file://") {
		return refuse(errors.New("file:// is not a release site; give the file to --from"))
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
	out, err := os.OpenFile(file, flags, 0o644)
	if err != nil {
		return err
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
		_ = os.Remove(file)
		return fmt.Errorf("%s: the server sent more than the %d bytes the release's pack is: refused, nothing unpacked", url, p.Size)
	}
	if have+n < p.Size {
		return refuse(fmt.Errorf("the download stopped at %d of %d bytes; the next attempt resumes it", have+n, p.Size))
	}
	return nil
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

// PrunePackPayloads removes the payloads under home of every version keep refuses (the self-update
// keeps the current version's and the one rollback returns to).
func PrunePackPayloads(home string, keep func(version string) bool) []string {
	var gone []string
	root := filepath.Join(home, "pack-payloads")
	packs, _ := os.ReadDir(root)
	for _, pk := range packs {
		if !pk.IsDir() {
			continue
		}
		vs, _ := os.ReadDir(filepath.Join(root, pk.Name()))
		for _, v := range vs {
			if !v.IsDir() || strings.Contains(v.Name(), ".part-") || keep(v.Name()) {
				continue
			}
			if os.RemoveAll(filepath.Join(root, pk.Name(), v.Name())) == nil {
				gone = append(gone, pk.Name()+" "+v.Name())
			}
		}
	}
	return gone
}
