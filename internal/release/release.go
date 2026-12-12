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
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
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

	"jumpkick.build/jk/internal/cli/args"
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

var versionRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$`) })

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
	Home string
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
	return Installed{Current: read("current"), Previous: read("previous")}
}

func (c *Config) fill() {
	if c.Base == "" {
		c.Base = DefaultBase
	}
	c.Base = strings.TrimRight(c.Base, "/")
	if c.Client == nil {
		c.Client = &http.Client{Timeout: 5 * time.Minute}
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
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.Base+"/"+rel, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", rel, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

// download is get of a release archive with its progress: a first step naming the URL and the
// size the server gives, then the bytes as they arrive.
func (c *Config) download(ctx context.Context, rel string, limit int64) ([]byte, error) {
	url := c.Base + "/" + rel
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", rel, resp.Status)
	}
	total := max(resp.ContentLength, 0)
	c.Progress(Step{Phase: "download", Total: total, From: url})
	pr := &progressWriter{total: total, report: func(done, total int64) {
		c.Progress(Step{Phase: "download", Done: done, Total: total})
	}}
	b, err := io.ReadAll(io.TeeReader(io.LimitReader(resp.Body, limit), pr))
	if err == nil && pr.last != int64(len(b)) {
		c.Progress(Step{Phase: "download", Done: int64(len(b)), Total: max(total, int64(len(b)))})
	}
	return b, err
}

// Resolve is the version to install: the one asked for, else LATEST's, verified.
func Resolve(ctx context.Context, c Config) (string, error) {
	c.fill()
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
	seen := seenIssued(c.Home)
	if l.Issued.Before(seen) {
		return "", fmt.Errorf("LATEST was issued %s, before the one this jk already saw (%s): a stale or replayed release index; refusing it (jk self update <version> installs a version by name)",
			l.Issued.UTC().Format(time.RFC3339), seen.UTC().Format(time.RFC3339))
	}
	if c.Installed != "" && versionRE().MatchString(c.Installed) && CompareVersions(l.Version, c.Installed) < 0 {
		return "", fmt.Errorf("LATEST names %s, older than the installed %s: refusing a downgrade from the release index (jk self update %s installs it on purpose, jk self rollback returns to the version before)",
			l.Version, c.Installed, l.Version)
	}
	if c.Home != "" && l.Issued.After(seen) {
		_ = os.MkdirAll(versionsDir(c.Home), 0o755)
		_ = os.WriteFile(filepath.Join(versionsDir(c.Home), seenLatestFile), []byte(strconv.FormatInt(l.Issued.Unix(), 10)+"\n"), 0o644)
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
	v, err := Resolve(ctx, c)
	if err != nil {
		return "", err
	}
	sums, err := c.get(ctx, v+"/SHA256SUMS", 1<<20)
	if err != nil {
		return "", err
	}
	sig, err := c.get(ctx, v+"/SHA256SUMS.sig", 4096)
	if err != nil {
		return "", err
	}
	if err := c.Keys.Verify(sums, sig); err != nil {
		return "", fmt.Errorf("%s/SHA256SUMS: %w", v, err)
	}
	table, err := ParseSums(sums)
	if err != nil {
		return "", err
	}
	name := ArchiveName(v, c.GOOS, c.GOARCH)
	want, ok := table[name]
	if !ok {
		return "", fmt.Errorf("release %s has no build for %s/%s", v, c.GOOS, c.GOARCH)
	}
	archive, err := c.download(ctx, v+"/"+name, 2<<30)
	if err != nil {
		return "", err
	}
	c.Progress(Step{Phase: "verify", Done: int64(len(archive)), Total: int64(len(archive))})
	got := sha256.Sum256(archive)
	if hex.EncodeToString(got[:]) != want {
		return "", fmt.Errorf("%s: sha256 %s, SHA256SUMS says %s", name, hex.EncodeToString(got[:]), want)
	}
	dest := filepath.Join(versionsDir(c.Home), v)
	if _, err := os.Stat(filepath.Join(dest, "bin")); err != nil {
		c.Progress(Step{Phase: "unpack", Done: int64(len(archive)), Total: int64(len(archive))})
		tmp := dest + ".part-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		if err := unpack(archive, name, tmp); err != nil {
			_ = os.RemoveAll(tmp)
			return "", err
		}
		_ = os.RemoveAll(dest)
		if err := os.Rename(tmp, dest); err != nil {
			_ = os.RemoveAll(tmp)
			return "", err
		}
	}
	if err := Activate(c.Home, v); err != nil {
		return "", err
	}
	return v, nil
}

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

// unpackFile is unpack of an archive on disk, read as it is extracted: a pack archive is too
// large to hold in memory for nothing.
func unpackFile(file, name, dir string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	return unpackFrom(f, fi.Size(), name, dir)
}

func unpackFrom(data archiveReader, size int64, name, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	left := maxUnpacked
	place := func(rel string, mode os.FileMode, r io.Reader) error {
		rel = path.Clean(strings.TrimPrefix(rel, "./"))
		if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || path.IsAbs(rel) || strings.ContainsAny(rel, "\\:") {
			return fmt.Errorf("%s: entry %q escapes the archive", name, rel)
		}
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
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

// Activate makes an installed version current: its executables copied into <home>/bin (the one
// there renamed aside first) with jkx linked beside jk, its packs into <home>/packs, and the
// current and previous pointers moved.
func Activate(home, v string) error {
	src := filepath.Join(versionsDir(home), v)
	if _, err := os.Stat(filepath.Join(src, "bin")); err != nil {
		return fmt.Errorf("version %s is not installed under %s", v, versionsDir(home))
	}
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return err
	}
	ents, err := os.ReadDir(filepath.Join(src, "bin"))
	if err != nil {
		return err
	}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		if err := replace(filepath.Join(src, "bin", e.Name()), filepath.Join(bin, e.Name())); err != nil {
			return err
		}
		switch e.Name() {
		case "jk":
			if err := linkAlias(bin, "jk", args.JkxName); err != nil {
				return err
			}
		case "jk.exe":
			if err := linkAlias(bin, "jk.exe", args.JkxName+".exe"); err != nil {
				return err
			}
		}
	}
	if packs := filepath.Join(src, "packs"); dirExists(packs) {
		dst := filepath.Join(home, "packs")
		old := dst + ".old-" + strconv.FormatInt(time.Now().UnixNano(), 36)
		if dirExists(dst) {
			if err := os.Rename(dst, old); err != nil {
				return err
			}
		}
		if err := copyTree(packs, dst); err != nil {
			return err
		}
		_ = os.RemoveAll(old)
	}
	st := State(home)
	if st.Current != v {
		if st.Current != "" {
			if err := os.WriteFile(filepath.Join(versionsDir(home), "previous"), []byte(st.Current+"\n"), 0o644); err != nil {
				return err
			}
		}
		if err := os.WriteFile(filepath.Join(versionsDir(home), "current"), []byte(v+"\n"), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Rollback makes the previous version current again.
func Rollback(home string) (string, error) {
	st := State(home)
	if st.Previous == "" {
		return "", errors.New("no previous version to roll back to")
	}
	if err := Activate(home, st.Previous); err != nil {
		return "", err
	}
	return st.Previous, nil
}

// replace puts src at dst: the old dst renamed aside (a running program keeps its file), the new
// written beside and renamed in.
func replace(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	tmp := dst + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fi.Mode().Perm()|0o700)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if _, err := os.Stat(dst); err == nil {
		old := dst + ".old"
		_ = os.Remove(old)
		if err := renameHeld(dst, old); err != nil {
			return err
		}
	}
	return renameHeld(tmp, dst)
}

// renameHeld renames src to dst, trying again for up to two seconds while another process holds
// the file open ([heldOpen]).
func renameHeld(src, dst string) error {
	delay := 10 * time.Millisecond
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := os.Rename(src, dst)
		if err == nil || !heldOpen(err) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(delay)
		if delay < 160*time.Millisecond {
			delay *= 2
		}
	}
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func copyTree(src, dst string) error {
	return filepath.Walk(src, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		t := filepath.Join(dst, rel)
		if fi.IsDir() {
			return os.MkdirAll(t, 0o755)
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(t, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fi.Mode().Perm())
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

// TrustedKeys reads the keys a home trusts: $JK_RELEASE_KEYS, then [release] trusted-keys lines
// of <home>/config.toml, then BuiltinKeys.
func TrustedKeys(home string, getenv func(string) string) (Keys, error) {
	ks, err := userKeys(home, getenv)
	if err != nil {
		return nil, err
	}
	built, err := ParseKeys(BuiltinKeys)
	if err != nil {
		return nil, fmt.Errorf("the keys built into this jk: %w", err)
	}
	return append(ks, built...), nil
}

func userKeys(home string, getenv func(string) string) (Keys, error) {
	ks, err := ParseKeys(getenv("JK_RELEASE_KEYS"))
	if err != nil {
		return nil, err
	}
	f, err := os.Open(filepath.Join(home, "config.toml"))
	if err != nil {
		return ks, nil
	}
	defer f.Close()
	in := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(l, "[") {
			in = l == "[release]"
			continue
		}
		if k, v, ok := strings.Cut(l, "="); in && ok && strings.TrimSpace(k) == "trusted-keys" {
			v = strings.Trim(strings.TrimSpace(v), "[]")
			v = strings.NewReplacer(`"`, " ", "'", " ").Replace(v)
			more, err := ParseKeys(v)
			if err != nil {
				return nil, err
			}
			ks = append(ks, more...)
		}
	}
	return ks, nil
}

// PacksBeside is the packs directory of the release an executable belongs to: <dir>/packs for an
// executable in <dir>/bin, through symlinks (a Homebrew prefix links bin/jk into the formula's
// libexec/bin, beside libexec/packs); "" when there is none.
func PacksBeside(exe string) string {
	if real, err := filepath.EvalSymlinks(exe); err == nil {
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
