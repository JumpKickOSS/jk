// Package dist makes a release of jk from one host: static binaries for every platform
// (CGO_ENABLED=0, -trimpath, no build id), archives whose bytes depend only on the source tree,
// the version and the commit time (sorted entries, fixed times, no owners), SHA256SUMS, the ed25519
// signatures the clients check (docs/design/release.md), the Homebrew formula and Scoop manifest,
// and a check of a published site against trusted keys.
//
// What a pack ships is the pack's own declaration, dist.toml in the pack directory:
//
//	files = ["pack.json", "describe.json", "lib/*.jar"]   # globs relative to the pack, ** for any depth
//	notices = "THIRD_PARTY_NOTICES.md"                      # required: the pack's third-party notices
//	payload = ["lib/*.jar"]                                # of those files, the ones fetched on first use
//
// A file a glob names that is missing, a glob that matches nothing, or a missing notices file
// fails the build: a release never ships half a pack.
//
// A pack with a payload ships in two parts. The files its payload globs match go into one archive
// of their own, jk-pack-<pack>-<v>.tar.gz, the same bytes for every platform, listed in SHA256SUMS
// and fetched the first time the pack's host starts (release.InstallPackPayload). The rest, with
// payload.json naming that archive's digest and size, goes into every platform's archive (the
// pack's stub). The pack's notices file travels in both.
package dist

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	toml "github.com/pelletier/go-toml/v2"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/release/notices"
)

// Platforms are the release's GOOS/GOARCH pairs.
var Platforms = notices.Platforms

// RootFiles are the repository files every archive carries at its top.
var RootFiles = []string{"LICENSE", "NOTICE", "THIRD_PARTY_NOTICES.md"}

// Options is one release build.
type Options struct {
	Root      string      // the repository
	Version   string      // without a leading v
	Out       string      // the site directory; the release lands in Out/<Version>/
	Platforms [][2]string // default Platforms
	Packs     []string    // pack directories to ship (each with a dist.toml)
	// Epoch is every archive entry's time; default the commit time of HEAD (SOURCE_DATE_EPOCH
	// when set).
	Epoch time.Time
	// AllowDirty builds from a tree with uncommitted changes (the binaries record "+dirty"), whose
	// dashboard may be another commit's or not built.
	AllowDirty bool
	// Keys are the release public keys (base64) built into the binaries (release.BuiltinKeys).
	// Each must also be in install.sh's BUILTIN_KEYS and install.ps1's $BuiltinKeys: a release
	// whose installers trust another key than its binaries is refused.
	Keys []string
	// Extra are files published in the version's directory as they are and listed in SHA256SUMS
	// (the SDK's jk-repo-<v>.sha256, which signs the Maven repository's files with the release).
	Extra []string
	Log   func(format string, args ...any)
	// Tags are build tags for the binaries: the e2e tests' test releases only (jke2e,
	// jkfailstart); a release is built with none.
	Tags []string
	// Overlay and Form make a test release of another project form: the binaries are built with
	// go build -overlay Overlay (internal/release/form.go replaced), and FORM says Form. The e2e
	// tests' test releases only; a release is built with neither (Form 0: release.Form).
	Overlay string
	Form    int
}

// Artifact is one file of a release version directory.
type Artifact struct {
	Name   string
	SHA256 string
	Size   int64
}

// PackSpec is a pack's dist.toml.
type PackSpec struct {
	Files   []string `toml:"files"`
	Notices string   `toml:"notices"`
	Payload []string `toml:"payload"`
}

// ReadPackSpec reads dir/dist.toml.
func ReadPackSpec(dir string) (PackSpec, error) {
	var s PackSpec
	b, err := os.ReadFile(filepath.Join(dir, "dist.toml"))
	if err != nil {
		return s, fmt.Errorf("pack %s: %w (a shipped pack declares its files in dist.toml)", dir, err)
	}
	if err := toml.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("%s/dist.toml: %w", dir, err)
	}
	if s.Notices == "" {
		return s, fmt.Errorf("%s/dist.toml: notices is required (the pack's third-party notices file)", dir)
	}
	return s, nil
}

// match reports whether rel (slash separated) matches glob, where ** matches any number of
// path elements.
func match(glob, rel string) bool {
	g, r := strings.Split(glob, "/"), strings.Split(rel, "/")
	var walk func(g, r []string) bool
	walk = func(g, r []string) bool {
		if len(g) == 0 {
			return len(r) == 0
		}
		if g[0] == "**" {
			for i := 0; i <= len(r); i++ {
				if walk(g[1:], r[i:]) {
					return true
				}
			}
			return false
		}
		if len(r) == 0 {
			return false
		}
		ok, err := path.Match(g[0], r[0])
		return err == nil && ok && walk(g[1:], r[1:])
	}
	return walk(g, r)
}

// PackFiles are the files (slash-separated, relative to dir) a pack ships: what its globs match,
// the notices file and dist.toml itself excluded from nothing. Sorted.
func PackFiles(dir string, s PackSpec) ([]string, error) {
	var all []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		all = append(all, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, g := range s.Files {
		n := 0
		for _, f := range all {
			if match(g, f) {
				set[f] = true
				n++
			}
		}
		if n == 0 {
			return nil, fmt.Errorf("pack %s: %q matches no file (build the pack first)", dir, g)
		}
	}
	if !slices.Contains(all, s.Notices) {
		return nil, fmt.Errorf("pack %s: its notices file %s is missing (generate it with the pack's build)", dir, s.Notices)
	}
	set[s.Notices] = true
	var out []string
	for f := range set {
		out = append(out, f)
	}
	slices.Sort(out)
	return out, nil
}

func (o *Options) logf(format string, args ...any) {
	if o.Log != nil {
		o.Log(format, args...)
	}
}

func git(root string, args ...string) (string, error) {
	cmd := proc.Command("git", args...)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, ee.Stderr)
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// Epoch is SOURCE_DATE_EPOCH when set, else HEAD's commit time.
func Epoch(root string) (time.Time, error) {
	if s := os.Getenv("SOURCE_DATE_EPOCH"); s != "" {
		var sec int64
		if _, err := fmt.Sscan(s, &sec); err != nil {
			return time.Time{}, fmt.Errorf("SOURCE_DATE_EPOCH=%q: %v", s, err)
		}
		return time.Unix(sec, 0).UTC(), nil
	}
	out, err := git(root, "log", "-1", "--format=%ct")
	if err != nil {
		return time.Time{}, err
	}
	var sec int64
	if _, err := fmt.Sscan(out, &sec); err != nil {
		return time.Time{}, fmt.Errorf("commit time %q: %v", out, err)
	}
	return time.Unix(sec, 0).UTC(), nil
}

// CheckPackVersion fails unless a shipped pack's descriptor reports the release's version: the
// describe answer the pack ships (the file its pack.json names under "describe", when it ships
// one) is the pack built for this release, not an older build left in the tree.
func CheckPackVersion(dir string, files []string, version string) error {
	if !slices.Contains(files, "pack.json") {
		return nil
	}
	var p struct {
		Describe string `json:"describe"`
	}
	b, err := os.ReadFile(filepath.Join(dir, "pack.json"))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return fmt.Errorf("%s/pack.json: %w", dir, err)
	}
	if p.Describe == "" || !slices.Contains(files, p.Describe) {
		return nil
	}
	var d struct {
		Version string `json:"version"`
	}
	b, err = os.ReadFile(filepath.Join(dir, filepath.FromSlash(p.Describe)))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &d); err != nil {
		return fmt.Errorf("%s/%s: %w", dir, p.Describe, err)
	}
	if d.Version != version {
		return fmt.Errorf("pack %s describes itself as version %q, the release is %s: set the pack's version and build it again", dir, d.Version, version)
	}
	return nil
}

// LDFlags are the link flags of a release binary: its version, the release keys it trusts and
// the packs its archives ship.
func LDFlags(version string, keys, packs []string) string {
	f := "-s -w -buildid= -X main.version=" + version
	if len(keys) > 0 {
		f += " -X jumpkick.build/jk/internal/release.BuiltinKeys=" + strings.Join(keys, ",")
	}
	if len(packs) > 0 {
		f += " -X jumpkick.build/jk/internal/release.Packs=" + strings.Join(packs, ",")
	}
	return f
}

// CheckInstallerKeys fails unless install.sh and install.ps1 under root each name every key.
func CheckInstallerKeys(root string, keys []string) error {
	for _, f := range []string{"install.sh", "install.ps1"} {
		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			return err
		}
		var line string
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "BUILTIN_KEYS=") || strings.HasPrefix(l, "$BuiltinKeys =") {
				line = l
				break
			}
		}
		for _, k := range keys {
			if !strings.Contains(line, k) {
				return fmt.Errorf("%s does not build in the release key %s (its built-in key line: %q)", f, k, line)
			}
		}
	}
	return nil
}

// goBuild builds one command for one platform into out.
func goBuild(ctx context.Context, dir, goos, goarch, version string, keys, packs, tags []string, overlay, pkg, out string) error {
	argv := []string{"build", "-trimpath", "-ldflags", LDFlags(version, keys, packs)}
	if len(tags) > 0 {
		argv = append(argv, "-tags", strings.Join(tags, ","))
	}
	if overlay != "" {
		argv = append(argv, "-overlay", overlay)
	}
	cmd := proc.CommandContext(ctx, "go", append(argv, "-o", out, pkg)...)
	cmd.Dir = dir
	// PWD names dir as this process spells it: given an environment, os/exec leaves the parent's
	// PWD, and go then takes its working directory from getcwd, the real path. An overlay's paths
	// (spelled as the caller spells dir) then name no file go reads where dir is reached through a
	// link (macOS's /var is /private/var), and the build silently ignores them.
	pwd := dir
	if abs, err := filepath.Abs(dir); err == nil {
		pwd = abs
	}
	cmd.Env = append(os.Environ(), "PWD="+pwd, "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0", "GOFLAGS=", "GOAMD64=v1", "GOARM64=v8.0")
	if b, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("go build %s for %s/%s: %v\n%s", pkg, goos, goarch, err, b)
	}
	return nil
}

func exe(goos, name string) string {
	if goos == "windows" {
		return name + ".exe"
	}
	return name
}

// Build cross-builds every platform's archive into Out/<Version>/ and writes its SHA256SUMS
// (unsigned: Sign signs). It returns the artifacts, archives and SHA256SUMS.
func Build(ctx context.Context, o Options) ([]Artifact, error) {
	if o.Version == "" || strings.HasPrefix(o.Version, "v") {
		return nil, fmt.Errorf("version %q: give it without a leading v", o.Version)
	}
	if o.Platforms == nil {
		o.Platforms = Platforms
	}
	web, err := readWeb(o.Root)
	if err != nil {
		return nil, err
	}
	if !o.AllowDirty {
		st, err := git(o.Root, "status", "--porcelain", "--untracked-files=no")
		if err != nil {
			return nil, err
		}
		if st != "" {
			return nil, fmt.Errorf("the tree has uncommitted changes; a release is built from a commit (--allow-dirty to build anyway)")
		}
		head, err := git(o.Root, "rev-parse", "HEAD")
		if err != nil {
			return nil, err
		}
		if err := checkWeb(web, head); err != nil {
			return nil, err
		}
	}
	if len(o.Keys) > 0 {
		if _, err := release.ParseKeys(strings.Join(o.Keys, ",")); err != nil {
			return nil, err
		}
		if err := CheckInstallerKeys(o.Root, o.Keys); err != nil {
			return nil, err
		}
	}
	if o.Epoch.IsZero() {
		ep, err := Epoch(o.Root)
		if err != nil {
			return nil, err
		}
		o.Epoch = ep
	}
	var rootEntries []release.Entry
	for _, f := range RootFiles {
		b, err := os.ReadFile(filepath.Join(o.Root, f))
		if err != nil {
			return nil, fmt.Errorf("every archive carries %s: %w", f, err)
		}
		rootEntries = append(rootEntries, release.Entry{Path: f, Data: b, Mode: 0o644})
	}
	// The project form this release reads (release.Form), which the cleanup of installed versions
	// and the release index go by.
	form := release.Form
	if o.Form != 0 {
		form = o.Form
	}
	rootEntries = append(rootEntries, release.Entry{Path: release.FormFile, Data: []byte(strconv.Itoa(form) + "\n"), Mode: 0o644})
	type packIn struct {
		name    string
		dir     string
		spec    PackSpec
		files   []string // in every platform's archive
		payload []byte   // payload.json, when the pack has a payload
	}
	var packs []packIn
	vdir := filepath.Join(o.Out, o.Version)
	if err := os.MkdirAll(vdir, 0o755); err != nil {
		return nil, err
	}
	var arts []Artifact
	for _, d := range o.Packs {
		s, err := ReadPackSpec(d)
		if err != nil {
			return nil, err
		}
		fs, err := PackFiles(d, s)
		if err != nil {
			return nil, err
		}
		if err := CheckPackVersion(d, fs, o.Version); err != nil {
			return nil, err
		}
		pk := packIn{name: filepath.Base(filepath.Clean(d)), dir: d, spec: s, files: fs}
		if len(s.Payload) > 0 {
			stub, art, desc, err := buildPayload(d, pk.name, s, fs, o.Version, o.Epoch, vdir)
			if err != nil {
				return nil, err
			}
			o.logf("pack %s: payload %s, %d MiB", pk.name, art.Name, art.Size>>20)
			pk.files, pk.payload = stub, desc
			arts = append(arts, art)
		}
		packs = append(packs, pk)
	}
	var names []string
	for _, pk := range packs {
		names = append(names, pk.name)
	}
	for _, f := range web {
		o.logf("dashboard, in every executable: %s %s", digest(f.data), f.name)
	}
	work, err := os.MkdirTemp("", "jk-dist-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	for _, p := range o.Platforms {
		goos, goarch := p[0], p[1]
		var es []release.Entry
		for _, c := range release.Executables {
			out := filepath.Join(work, goos+"-"+goarch, exe(goos, c))
			o.logf("building %s for %s/%s", c, goos, goarch)
			if err := goBuild(ctx, o.Root, goos, goarch, o.Version, o.Keys, names, o.Tags, o.Overlay, "./cmd/"+c, out); err != nil {
				return nil, err
			}
			b, err := os.ReadFile(out)
			if err != nil {
				return nil, err
			}
			if err := checkEmbedded(b, web); err != nil {
				return nil, fmt.Errorf("%s for %s/%s: %w", c, goos, goarch, err)
			}
			es = append(es, release.Entry{Path: "bin/" + exe(goos, c), Data: b, Mode: 0o755})
		}
		es = append(es, rootEntries...)
		for _, pk := range packs {
			for _, f := range pk.files {
				b, err := os.ReadFile(filepath.Join(pk.dir, filepath.FromSlash(f)))
				if err != nil {
					return nil, err
				}
				es = append(es, release.Entry{Path: "packs/" + pk.name + "/" + f, Data: b, Mode: 0o644})
			}
			if pk.payload != nil {
				es = append(es, release.Entry{Path: "packs/" + pk.name + "/" + release.PayloadFile, Data: pk.payload, Mode: 0o644})
			}
		}
		name := release.ArchiveName(o.Version, goos, goarch)
		data, err := Archive(name, es, o.Epoch)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(vdir, name), data, 0o644); err != nil {
			return nil, err
		}
		h := sha256.Sum256(data)
		arts = append(arts, Artifact{Name: name, SHA256: hex.EncodeToString(h[:]), Size: int64(len(data))})
	}
	for _, f := range append([]string{filepath.Join(o.Root, InstallSh), filepath.Join(o.Root, InstallPs1)}, o.Extra...) {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		name := filepath.Base(f)
		if slices.ContainsFunc(arts, func(a Artifact) bool { return a.Name == name }) {
			return nil, fmt.Errorf("%s is a release file already", name)
		}
		if err := os.WriteFile(filepath.Join(vdir, name), b, 0o644); err != nil {
			return nil, err
		}
		h := sha256.Sum256(b)
		arts = append(arts, Artifact{Name: name, SHA256: hex.EncodeToString(h[:]), Size: int64(len(b))})
	}
	slices.SortFunc(arts, func(a, b Artifact) int { return strings.Compare(a.Name, b.Name) })
	var sums bytes.Buffer
	for _, a := range arts {
		fmt.Fprintf(&sums, "%s  %s\n", a.SHA256, a.Name)
	}
	if err := os.WriteFile(filepath.Join(vdir, "SHA256SUMS"), sums.Bytes(), 0o644); err != nil {
		return nil, err
	}
	h := sha256.Sum256(sums.Bytes())
	arts = append(arts, Artifact{Name: "SHA256SUMS", SHA256: hex.EncodeToString(h[:]), Size: int64(sums.Len())})
	return arts, nil
}

// buildPayload writes the payload archive of the pack in dir (the files of files its payload globs
// match, and its notices) into vdir. It returns the files left for the stub, the archive and the
// stub's payload.json.
func buildPayload(dir, name string, s PackSpec, files []string, version string, epoch time.Time, vdir string) ([]string, Artifact, []byte, error) {
	in := map[string]bool{}
	for _, g := range s.Payload {
		n := 0
		for _, f := range files {
			if match(g, f) {
				in[f] = true
				n++
			}
		}
		if n == 0 {
			return nil, Artifact{}, nil, fmt.Errorf("pack %s: payload %q matches none of the files it ships", dir, g)
		}
	}
	if in["pack.json"] || in[release.PayloadFile] {
		return nil, Artifact{}, nil, fmt.Errorf("pack %s: pack.json stays in the platform archive; the payload cannot take it", dir)
	}
	var stub []string
	var es []release.Entry
	for _, f := range files {
		if !in[f] && f != s.Notices {
			stub = append(stub, f)
			continue
		}
		if f == s.Notices {
			stub = append(stub, f)
		}
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f)))
		if err != nil {
			return nil, Artifact{}, nil, err
		}
		es = append(es, release.Entry{Path: f, Data: b, Mode: 0o644})
	}
	an := release.PackArchiveName(name, version)
	data, err := Archive(an, es, epoch)
	if err != nil {
		return nil, Artifact{}, nil, err
	}
	if err := os.WriteFile(filepath.Join(vdir, an), data, 0o644); err != nil {
		return nil, Artifact{}, nil, err
	}
	h := sha256.Sum256(data)
	art := Artifact{Name: an, SHA256: hex.EncodeToString(h[:]), Size: int64(len(data))}
	desc, err := json.MarshalIndent(release.PackPayload{Pack: name, Version: version, Archive: an, SHA256: art.SHA256, Size: art.Size}, "", "  ")
	if err != nil {
		return nil, Artifact{}, nil, err
	}
	return stub, art, append(desc, '\n'), nil
}

// Archive packs entries as a .tar.gz or .zip whose bytes depend only on the entries and epoch:
// entries sorted by path, every time the epoch, no owner names or ids, directories implied.
func Archive(name string, es []release.Entry, epoch time.Time) ([]byte, error) {
	es = slices.Clone(es)
	slices.SortFunc(es, func(a, b release.Entry) int { return strings.Compare(a.Path, b.Path) })
	for i := 1; i < len(es); i++ {
		if es[i].Path == es[i-1].Path {
			return nil, fmt.Errorf("%s: %s twice", name, es[i].Path)
		}
	}
	epoch = epoch.UTC().Truncate(2 * time.Second) // zip keeps two-second times
	var buf bytes.Buffer
	if strings.HasSuffix(name, ".zip") {
		zw := zip.NewWriter(&buf)
		for _, e := range es {
			h := &zip.FileHeader{Name: e.Path, Method: zip.Deflate, Modified: epoch}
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
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	tw := tar.NewWriter(gz)
	for _, e := range es {
		h := &tar.Header{Name: e.Path, Mode: e.Mode, Size: int64(len(e.Data)), Typeflag: tar.TypeReg,
			ModTime: epoch}
		if err := tw.WriteHeader(h); err != nil {
			return nil, err
		}
		if _, err := tw.Write(e.Data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	err = gz.Close()
	return buf.Bytes(), err
}
