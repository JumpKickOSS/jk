package gopack

import (
	"context"
	"encoding/json"
	"fmt"
	"go/version"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// Kind is the toolchain kind the pack provides: toolchain:go:<identity>.
const Kind = "go"

// Identity is "<version>-<goos>-<goarch>" ("1.27.3-linux-amd64"): what pins a Go toolchain
// exactly. The version is spelled without the "go" prefix.
func Identity(ver string, p protocol.Platform) string {
	return strings.TrimPrefix(ver, "go") + "-" + p.OS + "-" + p.Arch
}

// Token is the toolchain token of a Go install.
func Token(ver string, p protocol.Platform) string {
	return "toolchain:" + Kind + ":" + Identity(ver, p)
}

// ParseToken splits a toolchain:go: token into its version and platform.
func ParseToken(tok string) (ver string, p protocol.Platform, ok bool) {
	id, found := strings.CutPrefix(tok, "toolchain:"+Kind+":")
	if !found {
		return "", p, false
	}
	parts := strings.Split(id, "-")
	if len(parts) < 3 {
		return "", p, false
	}
	n := len(parts)
	return strings.Join(parts[:n-2], "-"), protocol.Platform{OS: parts[n-2], Arch: parts[n-1]}, true
}

// goVer adds the "go" prefix go/version wants.
func goVer(v string) string {
	if v == "" || strings.HasPrefix(v, "go") {
		return v
	}
	return "go" + v
}

// CompareVersions compares two Go versions ("1.21" < "1.21rc1" < "1.21.0" < "1.21.1"), with
// or without the "go" prefix, as the go command does.
func CompareVersions(a, b string) int { return version.Compare(goVer(a), goVer(b)) }

// Request is a parsed toolchain request: a minimum, or an exact version.
type Request struct {
	Min   string // a version that satisfies; "" accepts any
	Exact bool
}

// ParseRequest reads a request in the pack's spelling: "1.25" or ">=1.25" (a minimum, which is
// what a go.mod go or toolchain line means), "=1.27.3" (exactly), "" (any).
func ParseRequest(s string) (Request, error) {
	s = strings.TrimSpace(s)
	switch {
	case s == "":
		return Request{}, nil
	case strings.HasPrefix(s, ">="):
		s = strings.TrimSpace(s[2:])
	case strings.HasPrefix(s, "="):
		v := strings.TrimSpace(s[1:])
		if !version.IsValid(goVer(v)) {
			return Request{}, fmt.Errorf("not a Go version: %q", v)
		}
		return Request{Min: strings.TrimPrefix(v, "go"), Exact: true}, nil
	}
	if !version.IsValid(goVer(s)) {
		return Request{}, fmt.Errorf("not a Go version: %q", s)
	}
	return Request{Min: strings.TrimPrefix(s, "go")}, nil
}

// String is the request in the pack's spelling.
func (r Request) String() string {
	switch {
	case r.Min == "":
		return ""
	case r.Exact:
		return "=" + r.Min
	default:
		return ">=" + r.Min
	}
}

// Satisfied reports whether a version satisfies the request.
func (r Request) Satisfied(ver string) bool {
	if r.Min == "" {
		return true
	}
	if r.Exact {
		return CompareVersions(ver, r.Min) == 0
	}
	return CompareVersions(ver, r.Min) >= 0
}

// Floor is the oldest Go toolchain the pack drives. Its build step runs go build -json and go
// install -json, which Go 1.24 introduced (older go commands stop with "flag provided but not
// defined: -json"); go test -json reports build failures as JSON events from 1.24 on, and
// GOCACHEPROG (the jk gocacheprog helper) is on by default from 1.24 (1.21 to 1.23 need
// GOEXPERIMENT=cacheprog). Everything else the pack relies on is older: go list -json=<fields>
// (1.19), GOTOOLCHAIN=local and the toolchain line (1.21), go vet -json, go env -json. A go.mod's
// go line is a minimum, so a module that says go 1.21 builds with any Go from Floor on; an install
// older than Floor is never selected, and an exact request below it is refused before anything
// runs (docs/user/go.md, "Which Go builds a module").
const Floor = "1.24"

// BelowFloor reports whether a toolchain version is older than Floor.
func BelowFloor(ver string) bool { return CompareVersions(ver, Floor) < 0 }

// floorError is the refusal for a toolchain older than Floor: what asked for it, and what to do.
func floorError(what, todo string) error {
	return fmt.Errorf("%s, but the Go harness needs Go %s or newer (its build step runs go build -json, new in Go 1.24); %s", what, Floor, todo)
}

// exactTodo is what to do about an exact version below Floor.
const exactTodo = "ask for a newer one in jk.toml's [go] version (\">=" + Floor + "\" takes any Go from " + Floor + " on), or remove it so go.mod's go line decides"

// floored is the request with Floor as its least minimum. An exact request below Floor is an error.
func (r Request) floored() (Request, error) {
	if r.Exact {
		if BelowFloor(r.Min) {
			return r, floorError(fmt.Sprintf("Go %s is asked for exactly", r.Min), exactTodo)
		}
		return r, nil
	}
	if r.Min == "" || BelowFloor(r.Min) {
		r.Min = Floor
	}
	return r, nil
}

// MemberRequest is the toolchain request a go.mod makes: the higher of its go and toolchain lines,
// as a minimum (GOTOOLCHAIN=auto semantics), unless override (the [go] table's toolchain) is set.
func MemberRequest(mf *ModFile, override string) (req Request, level string, err error) {
	level = mf.Go
	if override != "" {
		req, err = ParseRequest(override)
		return req, level, err
	}
	min := mf.Go
	if mf.Toolchain != "" && (min == "" || CompareVersions(mf.Toolchain, min) > 0) {
		min = mf.Toolchain
	}
	if min == "" {
		return Request{}, level, nil
	}
	req, err = ParseRequest(min)
	return req, level, err
}

// ---- discovery ----

// DiscoverRules is where Go installs may live, for the daemon's toolchain store to expand.
func DiscoverRules(p protocol.Platform) protocol.DiscoverResult {
	globs := []string{
		"~/sdk/go*", // golang.org/dl/goX.Y.Z downloads
		"~/go/pkg/mod/golang.org/toolchain@v0.0.1-go*", // GOTOOLCHAIN switches (default GOMODCACHE)
		"$GOMODCACHE/golang.org/toolchain@v0.0.1-go*",
	}
	switch p.OS {
	case "windows":
		globs = append(globs, `C:\Program Files\Go`, `C:\Go`, "~/scoop/apps/go/*")
	case "darwin":
		globs = append(globs, "/usr/local/go", "/opt/homebrew/opt/go/libexec", "/usr/local/opt/go/libexec")
	default:
		globs = append(globs, "/usr/local/go", "/usr/lib/go", "/usr/lib/golang", "/usr/lib/go-*", "/snap/go/current")
	}
	return protocol.DiscoverResult{Globs: globs, EnvVars: []string{"GOROOT"}, OnPath: []string{"go"}}
}

// KindDecl is the pack's complete description of the "go" toolchain kind for pack/describe, for
// installs that run on p (the host when p is zero): identities "<version>-<goos>-<goarch>" as
// Identity spells them; a soft request is a minimum at the precision it is written ("1.26" takes
// any 1.26.x or newer, "1.26.2" takes 1.26.2 or newer), as a go.mod go line is; installs are found as DiscoverRules says and identified,
// without running anything, by bin/go and the VERSION file; activation puts bin on PATH and sets
// GOROOT. Downloads come from toolchain/select over the go.dev index, so no catalog is declared.
func KindDecl(p protocol.Platform) protocol.ToolchainKindDecl {
	if p.OS == "" {
		p = protocol.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
	}
	rules := DiscoverRules(p)
	var onPath []protocol.PathProbe
	for _, exe := range rules.OnPath {
		onPath = append(onPath, protocol.PathProbe{Name: exe, Up: 1}) // <home>/bin/go
	}
	return protocol.ToolchainKindDecl{
		Kind: Kind, Label: "Go", Download: true,
		Level:    protocol.ToolchainLevel{Components: 3, Compat: "floor"},
		Identity: "{version}-{os}-{arch}",
		Discover: protocol.ToolchainDiscovery{
			Env: rules.EnvVars, Dirs: rules.Globs, OnPath: onPath,
			HomeSubdirs: []string{"go"}, // an unpacked archive's go/ directory
		},
		Inspect: protocol.ToolchainInspection{
			Markers:     []string{"bin/go{exe}", "pkg/tool"},
			VersionFile: &protocol.ToolchainVersionFile{Path: "VERSION", Version: `^go(\d\S*)`},
		},
		Activate: protocol.ToolchainActivation{Path: []string{"bin"}, Env: map[string]string{"GOROOT": "{home}"}},
	}
}

// InspectHome identifies the Go install at home without running it: the version from
// home/VERSION, the platform from the one host directory under home/pkg/tool. It returns false
// when home is not a Go install.
func InspectHome(home string) (protocol.Install, bool) {
	data, err := os.ReadFile(filepath.Join(home, "VERSION"))
	if err != nil {
		return protocol.Install{}, false
	}
	first, _, _ := strings.Cut(string(data), "\n")
	ver := strings.TrimSpace(first)
	if !strings.HasPrefix(ver, "go") || !version.IsValid(ver) {
		return protocol.Install{}, false
	}
	exe := "go"
	if runtime.GOOS == "windows" {
		exe = "go.exe"
	}
	if fi, err := os.Stat(filepath.Join(home, "bin", exe)); err != nil || fi.IsDir() {
		if fi, err := os.Stat(filepath.Join(home, "bin", "go")); err != nil || fi.IsDir() {
			return protocol.Install{}, false
		}
	}
	plat, ok := hostPlatform(home)
	if !ok {
		return protocol.Install{}, false
	}
	return protocol.Install{
		Home:      home,
		Toolchain: Token(ver, plat),
		Version:   strings.TrimPrefix(ver, "go"),
		Platform:  &plat,
	}, true
}

// hostPlatform reads the platform a Go install runs on from home/pkg/tool/<goos>_<goarch>. An
// install holds one host directory (cross-compiling needs none).
func hostPlatform(home string) (protocol.Platform, bool) {
	entries, err := os.ReadDir(filepath.Join(home, "pkg", "tool"))
	if err != nil {
		return protocol.Platform{}, false
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		goos, goarch, ok := strings.Cut(e.Name(), "_")
		if ok && goos != "" && goarch != "" && !strings.Contains(goarch, "_") {
			return protocol.Platform{OS: goos, Arch: goarch}, true
		}
	}
	return protocol.Platform{}, false
}

// FindInstalls expands DiscoverRules on this machine (globs, GOROOT, go on PATH) and inspects
// what it finds. It is what the daemon would do with the rules; the pack uses it when a plan
// arrives without a bound toolchain.
func FindInstalls(env func(string) string) []protocol.Install {
	if env == nil {
		env = os.Getenv
	}
	p := protocol.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
	rules := DiscoverRules(p)
	home := env("HOME")
	if runtime.GOOS == "windows" && home == "" {
		home = env("USERPROFILE")
	}
	seen := map[string]bool{}
	var out []protocol.Install
	add := func(h string) {
		if h == "" {
			return
		}
		if r, err := osfile.EvalLinks(h); err == nil {
			h = r
		}
		if seen[h] {
			return
		}
		seen[h] = true
		if in, ok := InspectHome(h); ok {
			out = append(out, in)
		}
	}
	for _, v := range rules.EnvVars {
		add(env(v))
	}
	for _, exe := range rules.OnPath {
		if p, err := exec.LookPath(exe); err == nil {
			if r, err := osfile.EvalLinks(p); err == nil {
				p = r
			}
			add(filepath.Dir(filepath.Dir(p)))
		}
	}
	for _, g := range rules.Globs {
		if strings.Contains(g, "$GOMODCACHE") {
			mc := env("GOMODCACHE")
			if mc == "" {
				continue
			}
			g = strings.ReplaceAll(g, "$GOMODCACHE", mc)
		}
		if strings.HasPrefix(g, "~") {
			if home == "" {
				continue
			}
			g = filepath.Join(home, g[1:])
		}
		matches, _ := filepath.Glob(g)
		slices.Sort(matches)
		for _, m := range matches {
			add(m)
			add(filepath.Join(m, "go")) // ~/sdk/go1.27.3/go
		}
	}
	slices.SortFunc(out, func(a, b protocol.Install) int { return -CompareVersions(a.Version, b.Version) })
	return out
}

// ---- selection ----

// Release is one entry of the official download index (https://go.dev/dl/?mode=json&include=all).
type Release struct {
	Version string        `json:"version"`
	Stable  bool          `json:"stable"`
	Files   []ReleaseFile `json:"files"`
}

// ReleaseFile is one file of a release.
type ReleaseFile struct {
	Filename string `json:"filename"`
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	Version  string `json:"version"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
	Kind     string `json:"kind"` // archive, installer, source
}

// IndexURL is the official download index.
const IndexURL = "https://go.dev/dl/?mode=json&include=all"

// DownloadBase is where release files are served from.
const DownloadBase = "https://go.dev/dl/"

// ReleaseIndex supplies the download index.
type ReleaseIndex interface {
	Releases(ctx context.Context) ([]Release, error)
}

// ParseReleases reads the download index JSON.
func ParseReleases(data []byte) ([]Release, error) {
	var rs []Release
	if err := json.Unmarshal(data, &rs); err != nil {
		return nil, fmt.Errorf("go download index: %w", err)
	}
	return rs, nil
}

// StaticIndex is a fixed index (tests, or one the daemon fetched).
type StaticIndex []Release

// Releases implements ReleaseIndex.
func (s StaticIndex) Releases(context.Context) ([]Release, error) { return s, nil }

// HTTPIndex fetches the index, keeping a copy in CacheFile for MaxAge (and using it whatever
// its age when the fetch fails).
type HTTPIndex struct {
	URL       string // default IndexURL
	CacheFile string // "" keeps no copy
	MaxAge    time.Duration
	Client    *http.Client
}

// Releases implements ReleaseIndex.
func (h *HTTPIndex) Releases(ctx context.Context) ([]Release, error) {
	if h.CacheFile != "" {
		if fi, err := os.Stat(h.CacheFile); err == nil && time.Since(fi.ModTime()) < h.MaxAge {
			if data, err := os.ReadFile(h.CacheFile); err == nil {
				if rs, err := ParseReleases(data); err == nil {
					return rs, nil
				}
			}
		}
	}
	data, ferr := h.fetch(ctx)
	if ferr == nil {
		rs, err := ParseReleases(data)
		if err == nil {
			if h.CacheFile != "" {
				_ = os.MkdirAll(filepath.Dir(h.CacheFile), 0o700)
				_ = os.WriteFile(h.CacheFile, data, 0o600)
			}
			return rs, nil
		}
		ferr = err
	}
	if h.CacheFile != "" {
		if data, err := os.ReadFile(h.CacheFile); err == nil {
			return ParseReleases(data)
		}
	}
	return nil, ferr
}

func (h *HTTPIndex) fetch(ctx context.Context) ([]byte, error) {
	u := h.URL
	if u == "" {
		u = IndexURL
	}
	c := h.Client
	if c == nil {
		c = &http.Client{Timeout: 30 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", u, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 64<<20))
}

// DownloadFor is the archive of release ver for platform p, as the daemon's installer wants it:
// URL, sha256 digest, size, archive type and the one top-level directory ("go") to strip.
func DownloadFor(releases []Release, ver string, p protocol.Platform) (*protocol.Download, bool) {
	want := goVer(ver)
	for _, r := range releases {
		if r.Version != want {
			continue
		}
		for _, f := range r.Files {
			if f.Kind != "archive" || f.OS != p.OS || f.Arch != p.Arch {
				continue
			}
			archive := "tar.gz"
			if strings.HasSuffix(f.Filename, ".zip") {
				archive = "zip"
			}
			return &protocol.Download{
				URL:             DownloadBase + f.Filename,
				Digest:          "sha256:" + strings.ToLower(f.SHA256),
				SizeBytes:       f.Size,
				Archive:         archive,
				StripComponents: 1,
			}, true
		}
	}
	return nil, false
}

// Select turns a request into a pin, in this order: the lock's pin when it still satisfies and
// is installed; an installed toolchain for the platform that satisfies (the oldest that does, so
// the pin stays close to the go.mod's own minimum); otherwise a download: the pin when it still
// satisfies, the exact version asked for, or a current release (pickRelease). An exact pin that
// still satisfies, or an exact request, binds: nothing else is chosen, and the result says so.
// Every request is raised to Floor first: nothing older is chosen, and an exact request below it
// is refused.
func Select(ctx context.Context, p protocol.SelectParams, index ReleaseIndex) (protocol.SelectResult, error) {
	asked, err := ParseRequest(p.Request)
	if err != nil {
		return protocol.SelectResult{}, err
	}
	req, err := asked.floored()
	if err != nil {
		return protocol.SelectResult{}, err
	}
	pinned, pinExact := "", false
	if p.Pin != nil && p.Pin.Kind == Kind {
		if v, plat, ok := ParseToken("toolchain:" + Kind + ":" + p.Pin.Identity); ok && plat.OS == p.Platform.OS && plat.Arch == p.Platform.Arch && req.Satisfied(v) {
			pinned, pinExact = Token(v, plat), p.Pin.Exact
		}
	}
	if p.Pin != nil && p.Pin.Kind == Kind && p.Pin.Exact && pinned == "" {
		if v, _, ok := ParseToken("toolchain:" + Kind + ":" + p.Pin.Identity); ok && asked.Satisfied(v) && BelowFloor(v) {
			return protocol.SelectResult{}, floorError(fmt.Sprintf("Go %s is pinned exactly", v), "pin a newer one, or drop the exact pin so any satisfying Go builds")
		}
	}
	res, err := selectToolchain(ctx, p, req, pinned, pinExact, index)
	if err != nil && pinned == "" && !req.Exact {
		err = tooOldNote(err, p, asked)
	}
	res.Exact = err == nil && (req.Exact || (pinExact && res.Toolchain == pinned))
	return res, err
}

// tooOldNote adds to a selection error the installs that satisfy the go.mod but are older than
// Floor, and what to do about them, so a machine with only an old Go hears why it is passed over.
func tooOldNote(err error, p protocol.SelectParams, asked Request) error {
	var old []string
	for _, in := range p.Installed {
		v, plat, ok := ParseToken(in.Toolchain)
		if ok && plat.OS == p.Platform.OS && plat.Arch == p.Platform.Arch && asked.Satisfied(v) && BelowFloor(v) {
			old = append(old, "go "+v+" at "+in.Home)
		}
	}
	if len(old) == 0 {
		return err
	}
	return fmt.Errorf("%w; passed over: %s, older than Go %s: %w", err, strings.Join(old, ", "), Floor,
		floorError("the module asks for "+asked.String(), "install Go "+Floor+" or newer, or let jk download one (not --offline)"))
}

func selectToolchain(ctx context.Context, p protocol.SelectParams, req Request, pinned string, pinExact bool, index ReleaseIndex) (protocol.SelectResult, error) {
	var cands []protocol.Install
	for _, in := range p.Installed {
		v, plat, ok := ParseToken(in.Toolchain)
		if !ok || plat.OS != p.Platform.OS || plat.Arch != p.Platform.Arch {
			continue
		}
		if req.Satisfied(v) {
			cands = append(cands, in)
		}
	}
	if pinned != "" {
		for _, in := range cands {
			if in.Toolchain == pinned {
				return protocol.SelectResult{Toolchain: in.Toolchain, Home: in.Home}, nil
			}
		}
	}
	if len(cands) > 0 && !pinExact {
		// A toolchain is a soft preference: any install that satisfies builds, before a download.
		slices.SortFunc(cands, func(a, b protocol.Install) int { return CompareVersions(a.Version, b.Version) })
		return protocol.SelectResult{Toolchain: cands[0].Toolchain, Home: cands[0].Home}, nil
	}
	if p.Offline {
		return protocol.SelectResult{}, fmt.Errorf("no installed Go toolchain for %s/%s satisfies %q, and the build is offline", p.Platform.OS, p.Platform.Arch, req.String())
	}
	if index == nil {
		return protocol.SelectResult{}, fmt.Errorf("no installed Go toolchain satisfies %q and no download index is configured", req.String())
	}
	releases, err := index.Releases(ctx)
	if err != nil {
		return protocol.SelectResult{}, err
	}
	ver := pickRelease(releases, req, pinned, p.Platform)
	if pinExact && Token(ver, p.Platform) != pinned {
		return protocol.SelectResult{}, fmt.Errorf("%s is pinned exactly, is not installed, and the download index does not have it", pinned)
	}
	if ver == "" {
		return protocol.SelectResult{}, fmt.Errorf("no Go release for %s/%s satisfies %q", p.Platform.OS, p.Platform.Arch, req.String())
	}
	dl, _ := DownloadFor(releases, ver, p.Platform)
	return protocol.SelectResult{Toolchain: Token(ver, p.Platform), Download: dl}, nil
}

func pickRelease(releases []Release, req Request, pinned string, plat protocol.Platform) string {
	has := func(v string) bool { _, ok := DownloadFor(releases, v, plat); return ok }
	if pv, pp, ok := ParseToken(pinned); ok && pp.OS == plat.OS && pp.Arch == plat.Arch && req.Satisfied(pv) && has(pv) {
		return pv
	}
	if req.Exact {
		if has(req.Min) {
			return req.Min
		}
		return ""
	}
	// A go line is a minimum, so a current release builds the module: the newest stable patch of
	// the request's minor line while that line is still supported (one of the two newest stable
	// minor lines, as the Go project supports them), else the newest stable release that
	// satisfies. A go 1.21 module gets a current Go, not 1.21's last patch.
	var lines []string
	for _, r := range releases {
		if l := version.Lang(r.Version); r.Stable && !slices.Contains(lines, l) {
			lines = append(lines, l)
		}
	}
	slices.SortFunc(lines, func(a, b string) int { return -version.Compare(a, b) })
	supported := lines[:min(2, len(lines))]
	lang := version.Lang(goVer(req.Min))
	best, bestAny := "", ""
	for _, r := range releases {
		v := strings.TrimPrefix(r.Version, "go")
		if !r.Stable || !req.Satisfied(v) || !has(v) {
			continue
		}
		if req.Min != "" && version.Lang(r.Version) == lang && slices.Contains(supported, lang) && (best == "" || CompareVersions(v, best) > 0) {
			best = v
		}
		if bestAny == "" || CompareVersions(v, bestAny) > 0 {
			bestAny = v
		}
	}
	if best != "" {
		return best
	}
	return bestAny
}
