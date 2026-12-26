package toolchain

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/protocol"
)

// discoveryCache remembers what inspecting a home found, keyed by the home's real path and
// invalidated when the home, its version file or its probe executable changes (its fstamp stat stamp).
type discoveryCache struct {
	mu      sync.Mutex
	loaded  bool
	entries map[string]cachedInspect
	silent  map[string]silence // the homes whose probe did not answer lately, by real path
}

type cachedInspect struct {
	Stamp    string   `json:"stamp"`
	Miss     string   `json:"miss,omitempty"` // why it is not an install of the kind
	Vendor   string   `json:"vendor,omitempty"`
	Version  string   `json:"version,omitempty"`
	Features []string `json:"features,omitempty"`
}

func (s *Service) cacheFor(kind string) *discoveryCache {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.disc[kind]
	if c == nil {
		c = &discoveryCache{entries: map[string]cachedInspect{}}
		s.disc[kind] = c
	}
	return c
}

func (s *Service) discoveryCachePath(kind string) string {
	return filepath.Join(s.store.stateDir(), "discover-"+kind+".json")
}

// Hints are variables of the asker's environment: the client's that submitted a job, which jkd,
// running in a minimal environment of its own, does not otherwise see. Discovery reads from them
// only the variables a kind's descriptor names as naming a home (discover.env); nothing else of
// the asker's environment (its PATH, its HOME) steers what is found.
type Hints map[string]string

// Get is the hint's value of name: matched case-insensitively on Windows, where names are.
func (h Hints) Get(name string) string {
	if v, ok := h[name]; ok || runtime.GOOS != "windows" {
		return v
	}
	for k, v := range h {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return ""
}

// HintKey is what of h discovery of kind reads (the descriptor's discover.env names and their
// values, in the descriptor's order), for a caller that remembers a choice made with hints: two
// askers whose hints differ there may be answered differently. "" when h names none of them.
func (s *Service) HintKey(kind string, h Hints) string {
	if len(h) == 0 {
		return ""
	}
	d, err := s.descriptor(kind)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, v := range d.Discover.Env {
		if p := h.Get(v); p != "" {
			b.WriteString(v + "=" + p + "\x00")
		}
	}
	return b.String()
}

// Discover finds installs of kind already on this machine outside the store: the homes the
// descriptor's variables name, its directory patterns match and its executables on PATH imply.
// Each candidate is inspected (markers, version file, else the probe command); results are cached
// on disk until the home changes.
func (s *Service) Discover(ctx context.Context, kind string) ([]Installed, error) {
	return s.DiscoverFor(ctx, kind, nil)
}

// DiscoverFor is Discover that also reads the descriptor's variables from hints, the asker's
// environment: a home a hint names comes first (source "hint:<variable>"), then jkd's own.
// systemShimDirs are, per OS, directories whose executables forward to something installed
// elsewhere and are no toolchain's own: macOS's /usr/bin holds only Apple's tools and shims (it is
// sealed: nothing else installs there), and its java and javac shims run whichever JDK
// /usr/libexec/java_home picks for the account, whatever HOME and JAVA_HOME say, or wait on an
// install prompt when it finds none. Taking /usr for a JDK's home ran the pack's host through the
// shim: on another JDK than the one listed, or hung for good where no JDK was installed.
var systemShimDirs = map[string][]string{"darwin": {"/usr/bin"}}

// DiscoverEnv, set to "off" in jkd's environment, turns discovery off: only the store's installs
// are seen, not even a home variable's. A machine's JDKs, Node or Go installs are then never run
// or chosen: a CI that wants only what jk installed, or a first run proved on a machine that has
// toolchains.
const DiscoverEnv = "JK_TOOLCHAIN_DISCOVER"

func (s *Service) DiscoverFor(ctx context.Context, kind string, hints Hints) ([]Installed, error) {
	d, err := s.descriptor(kind)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(strings.TrimSpace(s.getenv(DiscoverEnv)), "off") {
		d.Discover = Discovery{}
	}
	type cand struct{ path, source string }
	var cands []cand
	for _, v := range d.Discover.Env {
		if p := hints.Get(v); p != "" && filepath.IsAbs(p) {
			cands = append(cands, cand{p, "hint:" + v})
		}
	}
	for _, v := range d.Discover.Env {
		if p := s.getenv(v); p != "" {
			cands = append(cands, cand{p, "env:" + v})
		}
	}
	for _, pat := range d.Discover.Dirs {
		matches, _ := filepath.Glob(s.expand(pat))
		sort.Strings(matches)
		for _, m := range matches {
			cands = append(cands, cand{m, "dir:" + pat})
		}
	}
	for _, pp := range d.Discover.OnPath {
		exe := s.lookPath(exeName(pp.Name+"{exe}", s.platform.OS))
		if exe == "" {
			continue
		}
		real, err := realPath(exe)
		if err != nil {
			continue
		}
		if slices.Contains(systemShimDirs[s.platform.OS], filepath.Dir(real)) {
			continue // the system's forwarding shim, never a toolchain's home
		}
		up := pp.Up
		if up == 0 {
			up = 1
		}
		home := filepath.Dir(real)
		for range up {
			home = filepath.Dir(home)
		}
		cands = append(cands, cand{home, "path:" + pp.Name})
	}

	cache := s.cacheFor(kind)
	s.loadDiscoveryCache(kind, cache)
	seen := map[string]bool{}
	storeRoot, _ := realPath(s.store.root)
	var out []Installed
	dirty := false
	for _, c := range cands {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		tries := []string{c.path}
		for _, sub := range d.Discover.HomeSubdirs {
			tries = append(tries, filepath.Join(c.path, filepath.FromSlash(sub)))
		}
		for _, home := range tries {
			real, err := realPath(home)
			if err != nil {
				continue
			}
			if seen[real] {
				break
			}
			if storeRoot != "" && within(storeRoot, real) {
				seen[real] = true
				break // the store's own installs are listed by Managed
			}
			inst, changed, ok := s.inspectCached(ctx, d, real, cache)
			dirty = dirty || changed
			if !ok {
				continue
			}
			seen[real] = true
			inst.Home = home
			inst.Root = home
			inst.Source = c.source
			out = append(out, inst)
			break
		}
	}
	if dirty {
		s.saveDiscoveryCache(kind, cache)
	}
	return out, nil
}

// RefusedHomes is the homes the kind's variables name, in the asker's environment (hints) and in
// jkd's own, that are no install of it: what the user pointed at and discovery did not take.
func (s *Service) RefusedHomes(ctx context.Context, kind string, hints Hints) []protocol.ToolchainRefused {
	d, err := s.descriptor(kind)
	if err != nil || strings.EqualFold(strings.TrimSpace(s.getenv(DiscoverEnv)), "off") {
		return nil
	}
	cache := s.cacheFor(kind)
	s.loadDiscoveryCache(kind, cache)
	var out []protocol.ToolchainRefused
	dirty := false
	for _, get := range []func(string) string{hints.Get, s.getenv} {
		for _, v := range d.Discover.Env {
			home := get(v)
			if home == "" || slices.ContainsFunc(out, func(r protocol.ToolchainRefused) bool { return r.Variable == v && r.Home == home }) {
				continue
			}
			why, changed := s.refusal(ctx, d, home, cache)
			dirty = dirty || changed
			if ctx.Err() != nil {
				return nil
			}
			if why != "" {
				out = append(out, protocol.ToolchainRefused{Kind: kind, Variable: v, Home: home, Reason: why})
			}
		}
	}
	if dirty {
		s.saveDiscoveryCache(kind, cache)
	}
	return out
}

// refusal is why home, nor any of the kind's subdirectories of it, is an install ("" when one is).
func (s *Service) refusal(ctx context.Context, d Descriptor, home string, cache *discoveryCache) (why string, changed bool) {
	if !filepath.IsAbs(home) {
		return "not an absolute path", false
	}
	real, err := realPath(home)
	if err != nil {
		return "no such directory", false
	}
	for _, sub := range append([]string{""}, d.Discover.HomeSubdirs...) {
		at, err := realPath(filepath.Join(real, filepath.FromSlash(sub)))
		if err != nil {
			continue
		}
		_, ch, ok := s.inspectCached(ctx, d, at, cache)
		changed = changed || ch
		if ok {
			return "", changed
		}
		if sub == "" {
			cache.mu.Lock()
			if why = cache.silent[at].why; why == "" {
				why = cache.entries[at].Miss
			}
			cache.mu.Unlock()
		}
	}
	if why == "" {
		why = "its version names no install"
	}
	return why, changed
}

// Available is every install of kind: the store's, then the discovered ones.
func (s *Service) Available(ctx context.Context, kind string, discover bool) ([]Installed, error) {
	return s.AvailableFor(ctx, kind, discover, nil)
}

// AvailableFor is Available with discovery reading hints too (DiscoverFor).
func (s *Service) AvailableFor(ctx context.Context, kind string, discover bool, hints Hints) ([]Installed, error) {
	out := s.Managed(kind)
	if !discover {
		return out, nil
	}
	found, err := s.DiscoverFor(ctx, kind, hints)
	return append(out, found...), err
}

// Inspect identifies the install at home, or says it is not one.
func (s *Service) Inspect(ctx context.Context, kind, home string) (Installed, error) {
	d, err := s.descriptor(kind)
	if err != nil {
		return Installed{}, err
	}
	real, err := realPath(home)
	if err != nil {
		return Installed{}, err
	}
	cache := s.cacheFor(kind)
	s.loadDiscoveryCache(kind, cache)
	inst, changed, ok := s.inspectCached(ctx, d, real, cache)
	if changed {
		s.saveDiscoveryCache(kind, cache)
	}
	if !ok {
		return Installed{}, fmt.Errorf("toolchain: %s is not a %s install", home, kind)
	}
	inst.Home, inst.Root, inst.Source = home, home, "explicit"
	return inst, nil
}

// realPath is existing p with its links resolved, Windows junctions included. filepath.EvalSymlinks
// fails on a path through a junction (Go takes a junction for neither a link nor a directory): the
// hosted Windows runners' tool cache links each version's directory to another drive with one
// (C:\hostedtoolcache\windows\go\1.27.3\x64), so the go on PATH was not seen and every first build
// downloaded a Go of its own, 40 s of a 54 s build.
func realPath(p string) (string, error) {
	if _, err := os.Stat(p); err != nil {
		return "", err
	}
	return osfile.RealPath(p), nil
}

func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// expand resolves "~" and environment references in a pattern.
// DiscoveryDirs is the directories whose entries discovery of kind lists: each directory pattern
// up to its first wildcard, expanded. An install unpacked into one, or removed from it, moves that
// directory's modification time. None when discovery is off.
func (s *Service) DiscoveryDirs(kind string) []string {
	d, err := s.descriptor(kind)
	if err != nil || strings.EqualFold(strings.TrimSpace(s.getenv(DiscoverEnv)), "off") {
		return nil
	}
	var out []string
	for _, pat := range d.Discover.Dirs {
		dir := s.expand(pat)
		if i := strings.IndexAny(dir, "*?["); i >= 0 {
			dir = filepath.Dir(dir[:i+1])
		}
		if !slices.Contains(out, dir) {
			out = append(out, dir)
		}
	}
	return out
}

func (s *Service) expand(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		p = s.homeDir + p[1:]
	}
	return filepath.FromSlash(os.Expand(p, s.getenv))
}

// lookPath finds name on the PATH the service's environment holds. It only ever returns an
// absolute path.
func (s *Service) lookPath(name string) string {
	for _, dir := range filepath.SplitList(s.getenv("PATH")) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue // a relative PATH entry is the current directory's say, not the machine's
		}
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && (runtime.GOOS == "windows" || fi.Mode()&0o111 != 0) {
			return p
		}
	}
	return ""
}

// stamp fingerprints what an inspection read.
func (s *Service) stamp(d Descriptor, home string) string {
	var b strings.Builder
	rules, _ := json.Marshal(d.Inspect) // a changed descriptor invalidates what it found
	fmt.Fprintf(&b, "%x;", sha256.Sum256(rules))
	add := func(p string) {
		st, _, err := fstamp.Stat(p)
		if err != nil {
			b.WriteString("-;")
			return
		}
		fmt.Fprintf(&b, "%x;", st.Append(nil))
	}
	add(home)
	if f := d.Inspect.VersionFile; f != nil {
		add(filepath.Join(home, filepath.FromSlash(f.Path)))
	}
	if p := d.Inspect.Probe; p != nil {
		add(filepath.Join(home, filepath.FromSlash(exeName(p.Argv[0], s.platform.OS))))
	}
	for _, m := range d.Inspect.Markers {
		add(filepath.Join(home, filepath.FromSlash(exeName(m, s.platform.OS))))
	}
	for _, f := range d.Inspect.Features {
		add(filepath.Join(home, filepath.FromSlash(exeName(f.Marker, s.platform.OS))))
	}
	return b.String()
}

func (s *Service) inspectCached(ctx context.Context, d Descriptor, home string, c *discoveryCache) (Installed, bool, bool) {
	st := s.stamp(d, home)
	c.mu.Lock()
	ent, hit := c.entries[home]
	silent, wasSilent := c.silent[home]
	c.mu.Unlock()
	if wasSilent && silent.stamp == st && s.now().Before(silent.until) {
		return Installed{}, false, false
	}
	changed := false
	if !hit || ent.Stamp != st {
		ent = cachedInspect{Stamp: st}
		vendor, version, features, err := s.inspect(ctx, d, home)
		if err != nil {
			if ctx.Err() != nil {
				return Installed{}, false, false // do not cache a cancelled probe
			}
			var none *noAnswer
			if errors.As(err, &none) {
				return s.unanswered(home, st, none, c)
			}
			ent.Miss = err.Error()
		} else {
			ent.Vendor, ent.Version, ent.Features = vendor, version, features
		}
		c.mu.Lock()
		c.entries[home] = ent
		delete(c.silent, home)
		c.mu.Unlock()
		changed = true
	}
	if ent.Miss != "" {
		return Installed{}, changed, false
	}
	v, err := ParseVersion(ent.Version)
	if err != nil {
		return Installed{}, changed, false
	}
	id := d.IdentityOf(ent.Vendor, v.String(), s.platform)
	if ValidIdentity(id) != nil {
		return Installed{}, changed, false
	}
	return Installed{Kind: d.Kind, Identity: id, Vendor: ent.Vendor, Version: v, Platform: s.platform,
		Features: ent.Features}, changed, true
}

// noAnswer is a probe that did not say what the home is: it ran out of time, or did not start (a
// machine out of memory or processes). It says nothing about the home.
type noAnswer struct {
	exe string
	err error
}

func (e *noAnswer) Error() string { return fmt.Sprintf("probe %s: %v", e.exe, e.err) }
func (e *noAnswer) Unwrap() error { return e.err }

// silentFor is how long a home whose probe did not answer is not asked again: long enough that one
// job's many questions wait for it once, and short enough that a machine that was only busy finds
// its toolchain again.
const silentFor = time.Minute

// silence is a home's probe that did not answer, for jkd's memory alone.
type silence struct {
	stamp, why string
	until      time.Time
}

// unanswered notes that home's probe did not answer, for silentFor and never on disk: a machine
// under load is no reason to take an install for none until the next change of its files.
func (s *Service) unanswered(home, stamp string, e *noAnswer, c *discoveryCache) (Installed, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.silent == nil {
		c.silent = map[string]silence{}
	}
	c.silent[home] = silence{stamp: stamp, why: e.Error() + "; it is asked again in a minute", until: s.now().Add(silentFor)}
	return Installed{}, false, false
}

// inspect reads a home: markers, then the version file, then the probe.
func (s *Service) inspect(ctx context.Context, d Descriptor, home string) (vendor, version string, features []string, err error) {
	fi, err := os.Stat(home)
	if err != nil || !fi.IsDir() {
		return "", "", nil, errors.New("not a directory")
	}
	for _, m := range d.Inspect.Markers {
		if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(exeName(m, s.platform.OS)))); err != nil {
			return "", "", nil, fmt.Errorf("no %s", exeName(m, s.platform.OS))
		}
	}
	if f := d.Inspect.VersionFile; f != nil {
		if b, err := readLimited(filepath.Join(home, filepath.FromSlash(f.Path)), 1<<20); err == nil {
			vendor, version = findVersion(f.Version, f.Vendor, f.JSON, b)
		}
	}
	if version == "" && d.Inspect.Probe != nil {
		out, err := s.runProbe(ctx, d.Inspect.Probe, home)
		if err != nil {
			return "", "", nil, err
		}
		p := d.Inspect.Probe
		vendor, version = findVersion(p.Version, p.Vendor, p.JSON, out)
	}
	if version == "" {
		return "", "", nil, errors.New("no version")
	}
	if _, err := ParseVersion(version); err != nil {
		return "", "", nil, err
	}
	for _, f := range d.Inspect.Features {
		if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(exeName(f.Marker, s.platform.OS)))); err == nil {
			features = append(features, f.Name)
		}
	}
	id := d.vendorID(vendor)
	for _, f := range d.Inspect.Features {
		if v := f.Vendors[id]; v != "" && slices.Contains(features, f.Name) {
			id = v
			break
		}
	}
	return id, version, features, nil
}

func readLimited(p string, n int64) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, n))
}

// runProbe runs the probe's executable, which must be a regular file below home, with only the
// variables the descriptor names, a timeout, and its output capped.
func (s *Service) runProbe(ctx context.Context, p *Probe, home string) ([]byte, error) {
	exe := filepath.Join(home, filepath.FromSlash(exeName(p.Argv[0], s.platform.OS)))
	fi, err := os.Stat(exe)
	if err != nil || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("probe %s is not a file", exe)
	}
	to := s.probeTO
	if p.TimeoutMs > 0 {
		to = time.Duration(p.TimeoutMs) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(ctx, to)
	defer cancel()
	args := make([]string, len(p.Argv)-1)
	for i, a := range p.Argv[1:] {
		args[i] = strings.ReplaceAll(a, "{home}", home)
	}
	cmd := proc.CommandContext(ctx, exe, args...)
	cmd.Dir = home
	cmd.Env = probeEnv(p.Env, home)
	cmd.WaitDelay = time.Second
	var stdout, stderr capped
	stdout.max, stderr.max = 256<<10, 256<<10
	switch p.Stream {
	case "stdout":
		cmd.Stdout = &stdout
	case "stderr":
		cmd.Stderr = &stderr
	default:
		cmd.Stdout = &stdout
		cmd.Stderr = &stdout
	}
	if err := proc.RunGroup(cmd); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, &noAnswer{exe, fmt.Errorf("no answer within %s", to)}
		}
		if cmd.Process == nil {
			return nil, &noAnswer{exe, err}
		}
	}
	// A non-zero exit still may have printed the version (some tools exit 1 on -version).
	if p.Stream == "stderr" {
		return stderr.Bytes(), nil
	}
	return stdout.Bytes(), nil
}

func probeEnv(extra map[string]string, home string) []string {
	var env []string
	if runtime.GOOS == "windows" {
		for _, k := range []string{"SystemRoot", "TEMP", "TMP"} {
			if v := os.Getenv(k); v != "" {
				env = append(env, k+"="+v)
			}
		}
	}
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+strings.ReplaceAll(extra[k], "{home}", home))
	}
	return env
}

type capped struct {
	bytes.Buffer
	max int
	mu  sync.Mutex
}

func (c *capped) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := c.max - c.Len(); room > 0 {
		if len(p) > room {
			c.Buffer.Write(p[:room])
		} else {
			c.Buffer.Write(p)
		}
	}
	return len(p), nil
}

func (c *capped) Bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.Buffer.Bytes())
}

// findVersion extracts vendor and version from text: by the expressions, or by the JSON paths
// when js is set.
func findVersion(versionRE, vendorRE string, js *JSONPaths, b []byte) (vendor, version string) {
	if js != nil {
		// The document may follow a banner line; read the first JSON object in the text.
		i := bytes.IndexByte(b, '{')
		if i < 0 {
			return "", ""
		}
		var doc any
		if json.NewDecoder(bytes.NewReader(b[i:])).Decode(&doc) != nil {
			return "", ""
		}
		return jsonPath(doc, js.Vendor), jsonPath(doc, js.Version)
	}
	return firstMatch(vendorRE, b), firstMatch(versionRE, b)
}

func firstMatch(expr string, b []byte) string {
	if expr == "" {
		return ""
	}
	re, err := regexp.Compile("(?m)" + expr)
	if err != nil {
		return ""
	}
	m := re.FindSubmatch(b)
	switch {
	case m == nil:
		return ""
	case len(m) > 1:
		return strings.TrimSpace(string(m[1]))
	default:
		return strings.TrimSpace(string(m[0]))
	}
}

func jsonPath(doc any, p string) string {
	if p == "" {
		return ""
	}
	cur := doc
	for seg := range strings.SplitSeq(p, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur = m[seg]
	}
	switch v := cur.(type) {
	case string:
		return v
	case float64:
		return fmt.Sprint(v)
	}
	return ""
}

func (s *Service) loadDiscoveryCache(kind string, c *discoveryCache) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.loaded {
		return
	}
	c.loaded = true
	b, err := os.ReadFile(s.discoveryCachePath(kind))
	if err != nil {
		return
	}
	var m map[string]cachedInspect
	if json.Unmarshal(b, &m) == nil {
		for k, v := range m {
			if _, ok := c.entries[k]; !ok {
				c.entries[k] = v
			}
		}
	}
}

func (s *Service) saveDiscoveryCache(kind string, c *discoveryCache) {
	c.mu.Lock()
	snapshot := make(map[string]cachedInspect, len(c.entries))
	for k, v := range c.entries {
		snapshot[k] = v
	}
	c.mu.Unlock()
	s.writeJSON(s.discoveryCachePath(kind), snapshot)
}
