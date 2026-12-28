// Package release is how jk's Go binaries are published, installed and updated: the release
// layout on a site, its verification, and the install under a jk home that `jk self update`
// replaces and `jk self rollback` undoes. The layout is docs/design/release.md's:
//
//	<base>/latest/LATEST                      version <v>\nissued <unix-seconds>\n
//	<base>/latest/LATEST.sig                  SSH signature over LATEST (ed25519, namespace jk-release)
//	<base>/<v>/SHA256SUMS                     "<64 hex>  <name>" per artifact, LF
//	<base>/<v>/SHA256SUMS.sig                 SSH signature over SHA256SUMS
//	<base>/<v>/jk-<v>-<os>-<arch>.tar.gz      bin/jk, packs/… (.zip on Windows)
//
// A version directory never changes once published; LATEST is the only pointer that moves. The
// signatures are checked against the trusted keys (ed25519 public keys, base64): the ones a
// release build stamps into BuiltinKeys, and any the user trusts ($JK_RELEASE_KEYS, comma
// separated, or [release] trusted-keys in <home>/config.toml). An update with no key to check it
// against is refused; checksums alone prove nothing against the site that serves them.
//
// Under the home: <home>/versions/<v>/ holds each installed version as unpacked; <home>/bin holds
// the current version's executables (copies: a running binary is never written in place, the old
// one is renamed aside first, which Windows also allows); <home>/versions/current and previous
// name the two versions rollback swaps.
package release

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/pelletier/go-toml/v2"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/osfile"
)

// DefaultBase is the release site.
const DefaultBase = "https://jumpkick.build/releases"

// Executables are the binaries a release puts in <home>/bin: jk, the client, the daemon (jk
// daemon run) and the go command's cache program (jk gocacheprog) in one.
var Executables = []string{"jk"}

// ArchiveName is the release archive for a platform.
func ArchiveName(version, goos, goarch string) string {
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	return "jk-" + version + "-" + goos + "-" + goarch + ext
}

var versionRE = sync.OnceValue(func() *regexp.Regexp {
	const ids = `[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*`
	return regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-` + ids + `)?(\+` + ids + `)?$`)
})

// ValidVersion says v is a release version (major.minor.patch, an optional pre-release and
// build): the one reading of a version, for every argument and every file that names one, so a
// version is always one plain path element under versions/.
func ValidVersion(v string) bool { return len(v) <= 64 && versionRE().MatchString(v) }

// Latest is the parsed LATEST pointer.
type Latest struct {
	Version string
	Issued  time.Time
}

// ParseLatest reads "version <v>\nissued <unix>\n", strictly.
func ParseLatest(b []byte) (Latest, error) {
	lines := strings.Split(string(b), "\n")
	if len(lines) != 3 || lines[2] != "" {
		return Latest{}, errors.New("LATEST: want exactly two lines")
	}
	v, ok := strings.CutPrefix(lines[0], "version ")
	if !ok || !versionRE().MatchString(v) {
		return Latest{}, fmt.Errorf("LATEST: bad version line %q", lines[0])
	}
	s, ok := strings.CutPrefix(lines[1], "issued ")
	n, err := strconv.ParseInt(s, 10, 64)
	if !ok || err != nil {
		return Latest{}, fmt.Errorf("LATEST: bad issued line %q", lines[1])
	}
	return Latest{Version: v, Issued: time.Unix(n, 0)}, nil
}

var sumLine = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^([0-9a-f]{64})  ([A-Za-z0-9._+-]+)$`) })

// ParseSums reads SHA256SUMS: name to hex digest, no duplicates.
func ParseSums(b []byte) (map[string]string, error) {
	out := map[string]string{}
	if len(b) == 0 || b[len(b)-1] != '\n' {
		return nil, errors.New("SHA256SUMS: must end in a newline")
	}
	for _, l := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		m := sumLine().FindStringSubmatch(l)
		if m == nil {
			return nil, fmt.Errorf("SHA256SUMS: bad line %q", l)
		}
		if _, dup := out[m[2]]; dup {
			return nil, fmt.Errorf("SHA256SUMS: %s twice", m[2])
		}
		out[m[2]] = m[1]
	}
	return out, nil
}

// Keys are trusted ed25519 public keys.
type Keys []ed25519.PublicKey

// ParseKeys reads base64 keys, comma or space separated.
func ParseKeys(s string) (Keys, error) {
	var out Keys
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' }) {
		b, err := base64.StdEncoding.DecodeString(f)
		if err != nil || len(b) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("release key %q is not a base64 ed25519 public key", f)
		}
		out = append(out, ed25519.PublicKey(b))
	}
	return out, nil
}

// Config is one install or update.
type Config struct {
	// Home is the home installed into and updated (Own): its kept LATEST time and index are
	// written there. Zero: nothing is written (a check of what is published).
	Home Owned
	// Base is the release site (DefaultBase when empty).
	Base string
	// Version to install ("" the latest).
	Version string
	Keys    Keys
	Client  *http.Client
	GOOS    string
	GOARCH  string
	// Progress hears each step of an install (nil: nothing).
	Progress func(Step)
	// Installed is the version installed now ("" none). Resolving the latest refuses a LATEST
	// that names an older one: a stale or replayed index, from a mirror, a cache or an attacker,
	// cannot downgrade jk. A version asked for by name is the user's choice and may be older.
	Installed string
	// Wait is how Install waits for the activation lock (nil: tried).
	Wait *Wait
	// Running is the version of the jk asking: a release index that does not name it is refused
	// (servedIndex), but for a development build.
	Running string
}

// Step is one step of an install (a release, a pack's payload): "download" (Done of Total bytes,
// Total 0 when unknown; the first carries From, the URL, and Resumed when it continues an
// interrupted download), then "verify" and "unpack".
type Step struct {
	Phase       string
	Done, Total int64
	From        string
	Resumed     bool
}

// Installed is the home's install state.
type Installed struct {
	Current, Previous string
}

func versionsDir(home string) string { return filepath.Join(home, "versions") }

// State reads which versions are current and previous.
func State(home string) Installed {
	read := func(n string) string {
		b, _ := os.ReadFile(filepath.Join(versionsDir(home), n))
		return strings.TrimSpace(string(b))
	}
	valid := func(v string) string {
		if ValidVersion(v) {
			return v
		}
		return ""
	}
	return Installed{Current: valid(read("current")), Previous: valid(read("previous"))}
}

// CheckHome fails when a pointer under <home>/versions names something that is not a release
// version (written by hand, or by something that is not jk): the home is corrupt, and only the
// installer (or jk self update, which supersedes it) repairs it.
func CheckHome(home string) error {
	return checkPointers(home, readPointers(home))
}

func checkPointers(home string, p pointers) error {
	for _, n := range []string{"current", "previous", stagedFile} {
		if v := p[n]; v != "" && !ValidVersion(v) {
			return corrupt(home, n, v)
		}
	}
	if t := p[trialFile]; t != "" {
		if _, ok := parseTrial(t); !ok {
			return corrupt(home, trialFile, t)
		}
	}
	if n := p[noticeFile]; n != "" {
		f := strings.Fields(n)
		if len(f) != 2 || !ValidVersion(f[0]) || !ValidVersion(f[1]) {
			return corrupt(home, noticeFile, n)
		}
	}
	return nil
}

func corrupt(home, name, val string) error {
	return fmt.Errorf("%s names %q, which is not a release version: this jk home is corrupt; run the installer (or jk self update) to repair it",
		filepath.Join(versionsDir(home), name), val)
}

func (c *Config) fill() {
	if c.Base == "" {
		c.Base = DefaultBase
	}
	c.Base = strings.TrimRight(c.Base, "/")
	if c.Client == nil {
		c.Client = siteClient()
	}
	if c.GOOS == "" {
		c.GOOS = runtime.GOOS
	}
	if c.GOARCH == "" {
		c.GOARCH = runtime.GOARCH
	}
	if c.Progress == nil {
		c.Progress = func(Step) {}
	}
}

func (c *Config) get(ctx context.Context, rel string, limit int64) ([]byte, error) {
	b, _, err := c.getStatus(ctx, rel, limit)
	return b, err
}

// getStatus is get with the response's status code (0 when there was no response).
func (c *Config) getStatus(ctx context.Context, rel string, limit int64) ([]byte, int, error) {
	if err := CheckSite(c.Base); err != nil {
		return nil, 0, err
	}
	ctx, alive, why, stop := watchStall(ctx)
	defer stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/"+rel, nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := c.Client.Do(req)
	if err != nil {
		return nil, 0, why(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("%s: %s", rel, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(heard{resp.Body, alive}, limit))
	return b, resp.StatusCode, why(err)
}

// Resolve is the version to install: the one asked for, else LATEST's, verified (the home c.Home
// keeps the newest LATEST it accepted: a replayed one is refused).
func Resolve(ctx context.Context, c Config) (string, error) {
	c.fill()
	return resolve(ctx, c)
}

// resolve is Resolve of a filled c, its home keeping the newest LATEST accepted
// (versions/latest-issued; the zero Owned keeps none).
func resolve(ctx context.Context, c Config) (string, error) {
	if c.Version != "" {
		if !versionRE().MatchString(c.Version) {
			return "", fmt.Errorf("%q is not a version", c.Version)
		}
		return c.Version, nil
	}
	b, err := c.get(ctx, "latest/LATEST", 4096)
	if err != nil {
		return "", err
	}
	sig, err := c.get(ctx, "latest/LATEST.sig", 4096)
	if err != nil {
		return "", err
	}
	if err := c.Keys.Verify(b, sig); err != nil {
		return "", fmt.Errorf("LATEST: %w", err)
	}
	l, err := ParseLatest(b)
	if err != nil {
		return "", err
	}
	// Downgrade protection: LATEST is signed, but an old signed LATEST is still a valid one. One
	// issued before the newest this home accepted, or naming a version older than the installed
	// one, is refused.
	seen := seenIssued(c.Home.dir)
	if l.Issued.Before(seen) {
		return "", fmt.Errorf("LATEST was issued %s, before the one this jk already saw (%s): a stale or replayed LATEST; refusing it (jk self update <version> installs a version by name)",
			l.Issued.UTC().Format(time.RFC3339), seen.UTC().Format(time.RFC3339))
	}
	if c.Installed != "" && versionRE().MatchString(c.Installed) && CompareVersions(l.Version, c.Installed) < 0 {
		return "", fmt.Errorf("LATEST names %s, older than the installed %s: refusing a downgrade from LATEST (jk self update %s installs it on purpose, jk self rollback returns to the version before)",
			l.Version, c.Installed, l.Version)
	}
	if l.Issued.After(seen) {
		_ = c.Home.writeLine(seenLatestFile, strconv.FormatInt(l.Issued.Unix(), 10))
	}
	return l.Version, nil
}

// seenLatestFile, in <home>/versions, is the issue time (Unix seconds) of the newest LATEST this
// home accepted.
const seenLatestFile = "latest-issued"

// seenIssued is when the newest LATEST home accepted was issued (the zero time when none).
func seenIssued(home string) time.Time {
	if home == "" {
		return time.Time{}
	}
	b, err := os.ReadFile(filepath.Join(versionsDir(home), seenLatestFile))
	if err != nil {
		return time.Time{}
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

// CompareVersions orders two versions of the form versionRE accepts: by major, minor and patch
// numerically, then a pre-release ("-rc.1") before the release itself, pre-releases by their
// dot-separated identifiers (numbers numerically, below words); build metadata ("+…") is ignored.
func CompareVersions(a, b string) int {
	split := func(v string) (nums [3]int, pre string) {
		v, _, _ = strings.Cut(v, "+")
		core, pre, _ := strings.Cut(v, "-")
		for i, p := range strings.SplitN(core, ".", 3) {
			nums[i], _ = strconv.Atoi(p)
		}
		return nums, pre
	}
	an, ap := split(a)
	bn, bp := split(b)
	for i := range an {
		if an[i] != bn[i] {
			if an[i] < bn[i] {
				return -1
			}
			return 1
		}
	}
	switch {
	case ap == bp:
		return 0
	case ap == "":
		return 1
	case bp == "":
		return -1
	}
	as, bs := strings.Split(ap, "."), strings.Split(bp, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		x, xerr := strconv.Atoi(as[i])
		y, yerr := strconv.Atoi(bs[i])
		switch {
		case xerr == nil && yerr == nil && x != y:
			if x < y {
				return -1
			}
			return 1
		case xerr == nil && yerr != nil:
			return -1
		case xerr != nil && yerr == nil:
			return 1
		case xerr != nil && as[i] != bs[i]:
			return strings.Compare(as[i], bs[i])
		}
	}
	switch {
	case len(as) < len(bs):
		return -1
	case len(as) > len(bs):
		return 1
	}
	return 0
}

// Install fetches version (Resolve), verifies its archive against the signed SHA256SUMS, unpacks
// it into <home>/versions/<v>, and makes it current. It returns the version installed.
func Install(ctx context.Context, c Config) (string, error) {
	c.fill()
	v, err := resolve(ctx, c)
	if err != nil {
		return "", err
	}
	if err := fetch(ctx, c, v); err != nil {
		return "", err
	}
	if err := Activate(c.Home, v, c.Wait, c.Keys); err != nil {
		return "", err
	}
	return v, nil
}

// fetch downloads version v, verifies its archive against the signed SHA256SUMS and unpacks it
// into c.Home's versions/<v> with the record of what it unpacked (INSTALLED), without making it
// current. One already there is kept only when its record names the same archive and digest and
// its files still match it.
func fetch(ctx context.Context, c Config, v string) error {
	if c.Home.IsZero() {
		return errNotOwned
	}
	if !versionRE().MatchString(v) {
		return fmt.Errorf("%q is not a version", v)
	}
	sums, err := c.get(ctx, v+"/SHA256SUMS", 1<<20)
	if err != nil {
		return err
	}
	sig, err := c.get(ctx, v+"/SHA256SUMS.sig", 4096)
	if err != nil {
		return err
	}
	if err := c.Keys.Verify(sums, sig); err != nil {
		return fmt.Errorf("%s/SHA256SUMS: %w", v, err)
	}
	table, err := ParseSums(sums)
	if err != nil {
		return err
	}
	name := ArchiveName(v, c.GOOS, c.GOARCH)
	want, ok := table[name]
	if !ok {
		return fmt.Errorf("release %s has no build for %s/%s", v, c.GOOS, c.GOARCH)
	}
	// A version unpacked before is kept when it was unpacked from this very archive and its files
	// are still the ones it was unpacked with; anything else is fetched and unpacked again.
	if n, d := installedArchive(c.Home.dir, v); n == name && d == want && VerifyInstalled(c.Home.dir, v, c.Keys) == nil {
		return nil
	}
	// Everything is written through the home's root (no link in it leads the files out). The archive
	// is downloaded to a file of the home, under a lock, so that a slow link goes on from where the
	// last attempt stopped and two fetchers of one home make one download.
	h, err := ownFS(c.Home)
	if err != nil {
		return err
	}
	defer h.close()
	if err := h.mkdirAll("versions"); err != nil {
		return err
	}
	unlock, err := lockIn(ctx, h.root, fromSlash("versions/"+downloadLock))
	if err != nil {
		return err
	}
	defer unlock()
	if n, d := installedArchive(c.Home.dir, v); n == name && d == want && VerifyInstalled(c.Home.dir, v, c.Keys) == nil {
		return nil // another fetch placed it while this one waited
	}
	if err := CheckSite(c.Base); err != nil {
		return err
	}
	file := "versions/." + name + downloadSuffix
	for _, other := range h.glob("versions/.*" + downloadSuffix) {
		if other != file {
			_ = h.remove(other) // of a version no longer asked for
		}
	}
	err = download{client: c.Client, url: c.Base + "/" + v + "/" + name, root: h.root, file: fromSlash(file), sha256: want, progress: c.Progress}.fetch(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w", v+"/"+name, err)
	}
	archive, err := h.root.Open(fromSlash(file))
	if err != nil {
		return err
	}
	defer archive.Close()
	fi, err := archive.Stat()
	if err != nil {
		return err
	}
	size := fi.Size()
	c.Progress(Step{Phase: "verify", Done: size, Total: size})
	sum := sha256.New()
	if _, err := io.Copy(sum, archive); err != nil {
		return err
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != want {
		archive.Close()
		_ = h.remove(file) // never resumed from: its bytes are wrong
		return fmt.Errorf("%s: sha256 %s, SHA256SUMS says %s", name, got, want)
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return err
	}
	// Unpacked beside its place, then renamed in.
	dest := "versions/" + v
	c.Progress(Step{Phase: "unpack", Done: size, Total: size})
	tmp := dest + ".part-" + tempSuffix()
	if err := unpackIn(archive, size, name, h.root, tmp); err != nil {
		_ = h.removeAll(tmp)
		return err
	}
	archive.Close()
	_ = h.remove(file)
	// A release from before forms (no FORM at its archive's root) is never made current (verify
	// refuses its record): nothing of it is placed, and the refusal says why, not to fetch it again.
	if !h.exists(tmp + "/" + FormFile) {
		_ = h.removeAll(tmp)
		return fmt.Errorf("jk %s's archive has no %s: this jk does not install it", v, FormFile)
	}
	if err := writeInstalledIn(h.root, tmp, name, want, sums, sig); err != nil {
		_ = h.removeAll(tmp)
		return err
	}
	// One placed meanwhile from this very archive, intact (another process fetching the same
	// version at once: two CI jobs on one home), stays: it may already run, and its fetcher may be
	// verifying it. Only one that is not intact (unpacked from another archive, or changed since)
	// goes aside: it may be the rollback target, never the running version (fetch is never asked
	// for that one). A rename that loses to another fetcher's finds that one intact.
	intact := func() bool {
		n, d := installedArchive(c.Home.dir, v)
		return n == name && d == want && VerifyInstalled(c.Home.dir, v, c.Keys) == nil
	}
	for attempt := 0; ; attempt++ {
		old := ""
		if h.exists(dest) {
			if intact() {
				_ = h.removeAll(tmp)
				return nil
			}
			old = dest + ".old-" + tempSuffix()
			if err := h.renameHeld(dest, old, dest); err != nil && h.exists(dest) {
				_ = h.removeAll(tmp)
				return err
			}
		}
		err := h.renameHeld(tmp, dest, dest)
		if old != "" {
			_ = h.removeAll(old)
		}
		if err == nil {
			return nil
		}
		if !h.exists(dest) || attempt == 1 {
			_ = h.removeAll(tmp)
			return err
		}
	}
}

// A download of a platform archive is versions/.<archive>.download until it is unpacked, held by
// versions/.download.lock.
const (
	downloadSuffix = ".download"
	downloadLock   = ".download.lock"
)

// maxUnpacked bounds what one release archive may unpack to, all entries together: a release is a
// few hundred MiB, and a decompression bomb (a signed archive is checked before this, so it would
// take a compromised release) must not fill the disk.
var maxUnpacked int64 = 4 << 30

// archiveReader is what unpack reads an archive from: a file or bytes in memory.
type archiveReader interface {
	io.Reader
	io.ReaderAt
}

// unpack extracts a release archive into dir; every entry must stay inside it, and all of them
// together within maxUnpacked bytes.
func unpack(data []byte, name, dir string) error {
	return unpackFrom(bytes.NewReader(data), int64(len(data)), name, dir)
}

// unpackFrom is unpack from data, into dir (made).
func unpackFrom(data archiveReader, size int64, name, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer r.Close()
	return unpackIn(data, size, name, r, ".")
}

// UnpackFile extracts the release archive at file (a .tar.gz or a .zip, by its name) into dir
// (made), as an install unpacks it, without verifying it: the caller vouches for the archive.
func UnpackFile(file, dir string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	return unpackFrom(f, fi.Size(), filepath.Base(file), dir)
}

// unpackIn is unpack into dir under root, every file written through it.
func unpackIn(data archiveReader, size int64, name string, root *os.Root, dir string) error {
	if err := root.MkdirAll(filepath.FromSlash(dir), 0o755); err != nil {
		return err
	}
	left := maxUnpacked
	place := func(rel string, mode os.FileMode, r io.Reader) error {
		rel = path.Clean(strings.TrimPrefix(rel, "./"))
		if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || path.IsAbs(rel) || strings.ContainsAny(rel, "\\:") {
			return fmt.Errorf("%s: entry %q escapes the archive", name, rel)
		}
		p := filepath.FromSlash(path.Join(dir, rel))
		if err := root.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		f, err := root.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		n, err := io.Copy(f, io.LimitReader(r, left+1))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if left -= n; err == nil && left < 0 {
			err = fmt.Errorf("%s unpacks to more than %d MiB; not installing it", name, maxUnpacked>>20)
		}
		if err == nil && mode&0o111 != 0 {
			osfile.ReleasedIn(root, p) // jk itself is among the files
		}
		return err
	}
	if strings.HasSuffix(name, ".zip") {
		zr, err := zip.NewReader(data, size)
		if err != nil {
			return err
		}
		for _, f := range zr.File {
			if f.FileInfo().IsDir() {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return err
			}
			err = place(f.Name, f.Mode().Perm()|0o600, rc)
			rc.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}
	gz, err := gzip.NewReader(data)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeReg:
			if err := place(h.Name, os.FileMode(h.Mode).Perm()|0o600, tr); err != nil {
				return err
			}
		case tar.TypeDir:
		default:
			return fmt.Errorf("%s: entry %q is not a file or directory", name, h.Name)
		}
	}
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// Layout writes a release into dir as the site serves it: one archive per platform (files maps
// an archive name to its entries, entry path to content and mode), SHA256SUMS and the
// signatures, and LATEST pointing at version when latest is set.
func Layout(dir, version string, priv ed25519.PrivateKey, archives map[string][]Entry, latest bool, issued time.Time) error {
	vdir := filepath.Join(dir, version)
	if err := os.MkdirAll(vdir, 0o755); err != nil {
		return err
	}
	var names []string
	for n := range archives {
		names = append(names, n)
	}
	slices.Sort(names)
	var sums bytes.Buffer
	for _, n := range names {
		data, err := pack(n, archives[n])
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(vdir, n), data, 0o644); err != nil {
			return err
		}
		h := sha256.Sum256(data)
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(h[:]), n)
	}
	if err := os.WriteFile(filepath.Join(vdir, "SHA256SUMS"), sums.Bytes(), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(vdir, "SHA256SUMS.sig"), Sign(priv, sums.Bytes()), 0o644); err != nil {
		return err
	}
	if !latest {
		return nil
	}
	ldir := filepath.Join(dir, "latest")
	if err := os.MkdirAll(ldir, 0o755); err != nil {
		return err
	}
	l := []byte(fmt.Sprintf("version %s\nissued %d\n", version, issued.Unix()))
	if err := os.WriteFile(filepath.Join(ldir, "LATEST"), l, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(ldir, "LATEST.sig"), Sign(priv, l), 0o644)
}

// Entry is one file of a release archive.
type Entry struct {
	Path string
	Data []byte
	Mode int64
}

func pack(name string, es []Entry) ([]byte, error) {
	var buf bytes.Buffer
	if strings.HasSuffix(name, ".zip") {
		zw := zip.NewWriter(&buf)
		for _, e := range es {
			h := &zip.FileHeader{Name: e.Path, Method: zip.Deflate}
			h.SetMode(os.FileMode(e.Mode))
			w, err := zw.CreateHeader(h)
			if err != nil {
				return nil, err
			}
			if _, err := w.Write(e.Data); err != nil {
				return nil, err
			}
		}
		err := zw.Close()
		return buf.Bytes(), err
	}
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range es {
		if err := tw.WriteHeader(&tar.Header{Name: e.Path, Mode: e.Mode, Size: int64(len(e.Data)), Typeflag: tar.TypeReg}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(e.Data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	err := gz.Close()
	return buf.Bytes(), err
}

// BuiltinKeys are the release keys this binary trusts without being told (base64, comma
// separated), stamped by a release build: -ldflags "-X jumpkick.build/jk/internal/release.BuiltinKeys=…"
// (internal/release/dist does it from the keys it is given). A development build has none.
var BuiltinKeys = ""

// Packs are the packs this binary's release ships under its archive's packs/ (comma separated
// names, a pack's jk.toml table among them), stamped by a release build as BuiltinKeys is. A home
// without one of them was not installed from this release, and what reads a manifest says so. A
// development build has none.
var Packs = ""

// ShippedPacks are Packs as a list.
func ShippedPacks() []string {
	var out []string
	for _, p := range strings.Split(Packs, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// TrustedKeys reads the keys a person's jk self update trusts: $JK_RELEASE_KEYS, then those of
// the home (HomeKeys). The background update never reads the environment (HomeRelease).
func TrustedKeys(home string, getenv func(string) string) (Keys, error) {
	ks, err := ParseKeys(getenv("JK_RELEASE_KEYS"))
	if err != nil {
		return nil, err
	}
	more, err := HomeKeys(home)
	if err != nil {
		return nil, err
	}
	return append(ks, more...), nil
}

// HomeRelease is the release site (HomeSite) and the trusted keys (HomeKeys) of home's background
// update. Nothing else changes them: no environment variable (a daemon's environment is whatever
// the client that started it had: a project's .envrc, a script), and nothing a workspace says.
func HomeRelease(home string) (site string, keys Keys, err error) {
	if site, err = HomeSite(home); err != nil {
		return "", nil, err
	}
	if keys, err = HomeKeys(home); err != nil {
		return "", nil, err
	}
	return site, keys, nil
}

// HomeSite is the release site of home: [release] site in <home>/config.toml, else DefaultBase. A
// config.toml that is there and does not read is an error, never the default: it may name another.
func HomeSite(home string) (string, error) {
	r, err := readHomeRelease(home)
	if err != nil {
		return "", err
	}
	site := strings.TrimSpace(r.Site)
	if site == "" {
		return DefaultBase, nil
	}
	if err := CheckSite(site); err != nil {
		return "", fmt.Errorf("%s: [release] site: %w", filepath.Join(home, "config.toml"), err)
	}
	return site, nil
}

// HomeKeys are the release keys home trusts: [release] trusted-keys in <home>/config.toml, and
// those built into this jk.
func HomeKeys(home string) (Keys, error) {
	r, err := readHomeRelease(home)
	if err != nil {
		return nil, err
	}
	keys, err := ParseKeys(strings.Join(r.TrustedKeys, ","))
	if err != nil {
		return nil, fmt.Errorf("%s: [release] trusted-keys: %w", filepath.Join(home, "config.toml"), err)
	}
	built, err := ParseKeys(BuiltinKeys)
	if err != nil {
		return nil, fmt.Errorf("the keys built into this jk: %w", err)
	}
	return append(keys, built...), nil
}

// CheckSite refuses a release site that is not an http or https URL, or that carries a login: the
// site is named in progress, notes and refusals. The error never repeats the URL.
func CheckSite(site string) error {
	u, err := url.Parse(site)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("the release site is not an http:// or https:// URL")
	}
	if u.User != nil {
		return errors.New("the release site's URL carries a login, which jk would print: name the site without it")
	}
	return nil
}

// homeRelease is the [release] table of a home's config.toml.
type homeRelease struct {
	Site        string   `toml:"site"`
	TrustedKeys []string `toml:"trusted-keys"`
}

// readHomeRelease reads [release] of <home>/config.toml, empty when there is no such file (TOML: a
// key list over several lines, comments, either quoting).
func readHomeRelease(home string) (homeRelease, error) {
	b, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if errors.Is(err, fs.ErrNotExist) {
		return homeRelease{}, nil
	}
	if err != nil {
		return homeRelease{}, err // names the file
	}
	var cfg struct {
		Release homeRelease `toml:"release"`
	}
	if err := toml.Unmarshal(b, &cfg); err != nil {
		return homeRelease{}, fmt.Errorf("%s: %w", filepath.Join(home, "config.toml"), err)
	}
	return cfg.Release, nil
}

// PacksBeside is the packs directory of the release an executable belongs to: <dir>/packs for an
// executable in <dir>/bin (a version's own, <home>/versions/<v>/bin, or an archive unpacked
// anywhere), through symlinks; "" when there is none.
func PacksBeside(exe string) string {
	if real, err := osfile.EvalLinks(exe); err == nil {
		exe = real
	}
	bin := filepath.Dir(exe)
	if filepath.Base(bin) != "bin" {
		return ""
	}
	p := filepath.Join(filepath.Dir(bin), "packs")
	if fi, err := os.Stat(p); err != nil || !fi.IsDir() {
		return ""
	}
	return p
}

// OwnPacks is the packs directory of version's own install when exe is home's installed jk
// (<home>/bin) and <home>/versions/<version>/packs exists, else "": a daemon reads its packs there
// for its whole life, since <home>/packs changes under it at the next activation.
func OwnPacks(home, version, exe string) string {
	real := func(p string) string {
		if r, err := osfile.EvalLinks(p); err == nil {
			return r
		}
		return p
	}
	if filepath.Dir(real(exe)) != real(filepath.Join(home, "bin")) {
		return ""
	}
	p := filepath.Join(versionsDir(home), version, "packs")
	if !dirExists(p) {
		return ""
	}
	return p
}
