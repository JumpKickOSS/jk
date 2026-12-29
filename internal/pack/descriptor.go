package pack

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"jumpkick.build/jk/protocol"
)

// DescriptorFile is the name of a pack's on-disk descriptor inside its install directory.
const DescriptorFile = "pack.json"

// Descriptor is a pack's on-disk descriptor: what jkd needs to know before the host runs.
//
//	{
//	  "pack": "acme",
//	  "describe": "describe.json",
//	  "host": {
//	    "argv": ["${toolchain}/bin/acme-run", "--heap=${memoryMiB}m", "${pack}/lib/host.img"],
//	    "env": {"ACME_PACK_LOG": "warn"},
//	    "toolchain": "acme",
//	    "toolchainRequest": "3",
//	    "memory": {"defaultBytes": 536870912},
//	    "idleMs": 600000
//	  }
//	}
//
// argv and env values may use ${pack} (the directory holding the file), ${toolchain} (the home of
// an install of the named toolchain kind, which the host itself runs on: the best install that
// satisfies toolchainRequest, when given), ${memoryBytes} and ${memoryMiB} (the host's memory
// lease), ${tmp} (the daemon's directory for temporary files), and the platform's ${exe} (".exe" on Windows, else nothing), ${os} and ${arch} (Go's
// spellings) and ${pathListSep} (";" on Windows, else ":"). JK_MEMORY_BUDGET_BYTES is set in its
// environment, and the toolchain's activation (its kind's PATH entries and variables) applied.
//
// host.platforms overrides argv and env per platform: a key is "<os>" or "<os>-<arch>", the more
// specific one wins, and an override's env adds to (and replaces keys of) host.env:
//
//	"platforms": {"windows": {"argv": ["${toolchain}/bin/acme-run.exe", "${pack}/lib/host.img"]}}
//
// describe names a file beside pack.json holding the host's pack/describe answer, written by the
// pack's own build from the host itself (so it cannot drift from it). jkd reads it before any host
// runs: its id (the name of its jk.toml table), that table's toolchain kind, the native files that
// make a directory its member, and the toolchain kinds, among them the one the host needs to start (the bootstrap). Without it the pack
// claims nothing until its host has run once. A live answer that disagrees is logged.
type Descriptor struct {
	Pack     string     `json:"pack"`
	Describe string     `json:"describe,omitempty"`
	Host     HostLaunch `json:"host"`
	// PlanCache declares what the pack's planning answers depend on (protocol.PlanCacheDecl), for
	// a host whose describe answer does not say; the live answer's declaration wins.
	PlanCache *protocol.PlanCacheDecl `json:"planCache,omitempty"`
	// Agents names a directory beside pack.json with what the pack adds to coding agents' wiring
	// (internal/agents.LoadPack: its AGENTS.md lines, the programs the hook turns back, skill
	// pages). Read by nothing that builds.
	Agents string `json:"agents,omitempty"`
	// Identity names the paths under the pack's directory (files or directories, "/"-separated)
	// whose files identify the pack for the plan cache: what its launch reads (its jars,
	// binaries, describe file). Empty: every file of the directory, up to a bound, which a pack
	// whose directory also holds its sources passes.
	Identity []string `json:"identity,omitempty"`

	// Verbs is the client verbs this pack's harness serves that the client lists only in a project
	// of this pack (jk --help), and Product the name they are listed under ("<Product>
	// commands:"). Read by the client alone, from the file.
	Verbs   []string `json:"verbs,omitempty"`
	Product string   `json:"product,omitempty"`
	// SnapshotSuffix is what the pack adds to a declared version in a build that is no release
	// ("-SNAPSHOT"; protocol.BuildRequest.Release), where it does not end so already: jkd says
	// the version a run was of with it.
	SnapshotSuffix string `json:"snapshotSuffix,omitempty"`
	// NoProgram is what `jk run` says where the pack planned no program to run: what makes one, in
	// the pack's words (the manifest key, the file it looks for).
	NoProgram string `json:"noProgram,omitempty"`
	// Dir is the pack's install directory, ${pack}. Set by ReadDescriptor; not in the file.
	Dir string `json:"-"`
	// Static is the describe file's descriptor (nil without one). Set by ReadDescriptor.
	Static *protocol.Descriptor `json:"-"`
	// HostDownloads is the file host.toolchainDownloads names (nil without one). Set by
	// ReadDescriptor.
	HostDownloads *HostDownloads `json:"-"`
}

// HostDownloads is the file a pack's host.toolchainDownloads names: the builds of the host's
// toolchain kind jkd may download, without the host, to start it.
//
//	{
//	  "source": "Eclipse Adoptium",
//	  "baseUrl": "https://example.org/releases/download/",
//	  "baseUrlEnv": "ACME_PACK_RUNTIME_URL",
//	  "entries": [{"vendor": "acme", "version": "3.4.1", "platform": {"os": "linux", "arch": "amd64"},
//	               "url": "v3.4.1/acme-3.4.1-linux-x64.tar.gz", "sha256": "…", "sizeBytes": 1234,
//	               "archive": "tar.gz", "stripComponents": 1}]
//	}
//
// Entries are the protocol's catalog entries; every one carries its sha256. A relative url is
// resolved against baseUrl, and downloaded from under the value of the variable baseUrlEnv names
// when the job's environment sets it (a mirror, a test's server). Unknown fields are refused.
type HostDownloads struct {
	// Source names who publishes the builds, for the line that says what is downloaded.
	Source     string                           `json:"source,omitempty"`
	BaseURL    string                           `json:"baseUrl,omitempty"`
	BaseURLEnv string                           `json:"baseUrlEnv,omitempty"`
	Entries    []protocol.ToolchainCatalogEntry `json:"entries"`
}

// Resolved is the entries with their URLs absolute: a relative one joined to baseUrl.
func (h HostDownloads) Resolved() []protocol.ToolchainCatalogEntry {
	out := make([]protocol.ToolchainCatalogEntry, 0, len(h.Entries))
	for _, e := range h.Entries {
		e.URL = joined(h.BaseURL, e.URL)
		out = append(out, e)
	}
	return out
}

// Mirrored is where url, one of Resolved's, is downloaded from: under the value lookup has for
// baseUrlEnv when the entry's url is relative and the variable is set. Any other url is itself.
func (h HostDownloads) Mirrored(url string, lookup func(string) (string, bool)) string {
	v, _ := lookup(h.BaseURLEnv)
	if v = strings.TrimSpace(v); v == "" || h.BaseURLEnv == "" {
		return url
	}
	for _, e := range h.Entries {
		if joined(h.BaseURL, e.URL) == url {
			return joined(v, e.URL)
		}
	}
	return url
}

// joined is url, joined to base when it is relative.
func joined(base, url string) string {
	if strings.Contains(url, "://") {
		return url
	}
	return strings.TrimSuffix(base, "/") + "/" + strings.TrimPrefix(url, "/")
}

// ReadHostDownloads reads and checks a HostDownloads file.
func ReadHostDownloads(path string) (*HostDownloads, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var h HostDownloads
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&h); err != nil {
		return nil, err
	}
	for i, e := range h.Entries {
		switch {
		case e.Version == "" || e.Platform.OS == "" || e.Platform.Arch == "" || e.URL == "" || e.Archive == "":
			return nil, fmt.Errorf("entry %d: version, platform, url and archive are required", i)
		case len(e.SHA256) != 64 || strings.Trim(e.SHA256, "0123456789abcdef") != "":
			return nil, fmt.Errorf("entry %d: sha256 %q is not 64 lower-case hex digits", i, e.SHA256)
		case !strings.Contains(e.URL, "://") && h.BaseURL == "":
			return nil, fmt.Errorf("entry %d: url %q is relative and there is no baseUrl", i, e.URL)
		}
	}
	return &h, nil
}

// HostLaunch says how to start a pack host process.
type HostLaunch struct {
	// Name is what the host process is called where people see it (jk status, jkd's log): the
	// product's name for its runtime. Empty: "pack host <pack>".
	Name      string            `json:"name,omitempty"`
	Argv      []string          `json:"argv"`
	Env       map[string]string `json:"env,omitempty"`
	Toolchain string            `json:"toolchain,omitempty"`
	// ToolchainRequest is what the host's runtime must satisfy, in the kind's request syntax
	// ("25": a JDK 25 or later under a floor level rule). Empty: any install of the kind.
	ToolchainRequest string `json:"toolchainRequest,omitempty"`
	// ToolchainDownloads names a file beside pack.json (HostDownloads) listing builds of the
	// host's toolchain kind, pinned by digest, that jkd downloads itself when no install satisfies
	// ToolchainRequest: the host cannot serve the catalog it would need to start. Empty: jkd
	// says what to install and stops.
	ToolchainDownloads string              `json:"toolchainDownloads,omitempty"`
	Memory             protocol.MemorySpec `json:"memory"`
	IdleMs             int64               `json:"idleMs,omitempty"`
	// Platforms override Argv and Env on one platform ("<os>" or "<os>-<arch>").
	Platforms map[string]LaunchOverride `json:"platforms,omitempty"`
	// ArgsEnv names a variable of jkd's own environment whose value, split on white space, is
	// added to argv before its first element equal to ArgsBefore (at the end when none is): a
	// diagnostic switch for the host's runtime (a JVM's memory tracking or GC log). Honoured only
	// when set; it keys nothing (no action, plan or lease reads it).
	ArgsEnv    string `json:"argsEnv,omitempty"`
	ArgsBefore string `json:"argsBefore,omitempty"`
}

// envLookup is the value of name in environ ("" when unset).
func envLookup(environ []string, name string) string {
	for i := len(environ) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(environ[i], "="); ok && k == name {
			return v
		}
	}
	return ""
}

// withExtraArgs is argv with the words of extra inserted before the first element equal to
// before (appended when before is empty or absent).
func withExtraArgs(argv []string, extra, before string) []string {
	words := strings.Fields(extra)
	if len(words) == 0 {
		return argv
	}
	at := len(argv)
	if before != "" {
		if i := slices.Index(argv, before); i > 0 {
			at = i
		}
	}
	out := make([]string, 0, len(argv)+len(words))
	out = append(out, argv[:at]...)
	out = append(out, words...)
	return append(out, argv[at:]...)
}

// LaunchOverride replaces a host's argv (when given) and adds to its env on one platform.
type LaunchOverride struct {
	Argv []string          `json:"argv,omitempty"`
	Env  map[string]string `json:"env,omitempty"`
}

// For is the launch on platform p: the "<os>-<arch>" override, else the "<os>" one, applied.
func (h HostLaunch) For(p protocol.Platform) HostLaunch {
	o, ok := h.Platforms[p.OS+"-"+p.Arch]
	if !ok {
		o, ok = h.Platforms[p.OS]
	}
	if !ok {
		return h
	}
	if len(o.Argv) > 0 {
		h.Argv = o.Argv
	}
	if len(o.Env) > 0 {
		env := map[string]string{}
		for k, v := range h.Env {
			env[k] = v
		}
		for k, v := range o.Env {
			env[k] = v
		}
		h.Env = env
	}
	return h
}

// Serve runs a pack host or a worker in this process: it speaks the contract on rwc until rwc
// closes or ctx ends. An in-process peer goes through the same framing and the same code paths as
// a process, so nothing else in this package can tell them apart. Serve should return soon after
// rwc is closed.
type Serve func(ctx context.Context, rwc io.ReadWriteCloser) error

// InProcess registers a pack whose host (and optionally workers) run inside jkd.
type InProcess struct {
	Pack string
	Host Serve
	// Workers serve pools by name. A pool the host's descriptor names that is absent here is
	// started from the descriptor's argv.
	Workers map[string]Serve
	// IdleMs: an idle in-process host is shut down after this long (default: kept until drain).
	IdleMs int64
	// Dir is the pack's directory, ${pack} in its exec actions and worker launches: where its
	// helpers ship. Default: the directory holding the running executable.
	Dir string
}

var packName = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z][a-z0-9-]*$`) })

// named is name when it can be a pack's, else "".
func named(name string) string {
	if packName().MatchString(name) {
		return name
	}
	return ""
}

// ReadDescriptor reads one pack.json. Unknown fields are refused: the file is jk's own format. Beside
// an error the descriptor has the pack's name alone, when the file says it.
func ReadDescriptor(path string) (Descriptor, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Descriptor{}, err
	}
	var d Descriptor
	if name, err := otherContract(filepath.Dir(path), data); err != nil {
		return Descriptor{Pack: name}, fmt.Errorf("pack descriptor %s: %w", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return Descriptor{}, fmt.Errorf("pack descriptor %s: %w", path, err)
	}
	abs, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return Descriptor{}, err
	}
	d.Dir = abs
	if err := d.Validate(); err != nil {
		return Descriptor{Pack: named(d.Pack)}, fmt.Errorf("pack descriptor %s: %w", path, err)
	}
	if d.Describe != "" {
		st, err := readStatic(filepath.Join(abs, filepath.FromSlash(d.Describe)))
		if err != nil {
			return Descriptor{Pack: d.Pack}, fmt.Errorf("pack descriptor %s: describe: %w", path, err)
		}
		if st.Pack != d.Pack {
			return Descriptor{Pack: d.Pack}, fmt.Errorf("pack descriptor %s: %s describes pack %q", path, d.Describe, st.Pack)
		}
		if err := validateDescriptor(d.Pack, *st); err != nil {
			return Descriptor{Pack: d.Pack}, fmt.Errorf("pack descriptor %s: %s: %w", path, d.Describe, err)
		}
		d.Static = st
	}
	if d.Host.ToolchainDownloads != "" {
		h, err := ReadHostDownloads(filepath.Join(abs, filepath.FromSlash(d.Host.ToolchainDownloads)))
		if err != nil {
			return Descriptor{Pack: d.Pack}, fmt.Errorf("pack descriptor %s: host.toolchainDownloads: %w", path, err)
		}
		d.HostDownloads = h
	}
	return d, nil
}

// otherContract is the ContractError of a pack whose describe file speaks another contract, with the
// pack's name. It is asked before the files are read as this contract has them: one of another may
// have fields this one lacks.
func otherContract(dir string, data []byte) (string, error) {
	var d struct{ Pack, Describe string }
	if json.Unmarshal(data, &d) != nil || d.Describe == "" {
		return "", nil // what is wrong with it is said where it is read
	}
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(d.Describe)))
	var st struct{ Contract string }
	if err != nil || json.Unmarshal(b, &st) != nil {
		return "", nil
	}
	return named(d.Pack), CheckContract(st.Contract)
}

// readStatic reads a describe file: one pack/describe result.
func readStatic(path string) (*protocol.Descriptor, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var st protocol.Descriptor
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// LocalDir is the directory of a jk home that holds a person's own packs. jk reads it and never
// writes it: an install, an update, a rollback and the removal of an old version leave it alone,
// where <home>/packs is the release's and changes with it.
const LocalDir = "local-packs"

// Found is what the pack directories of a search hold.
type Found struct {
	Packs []Descriptor
	// Refused are the packs that are not loaded, and why. Their names load nothing.
	Refused []Refused
	// Shadowed are the packs an earlier directory's of the same name stands before.
	Shadowed []Descriptor
}

// Refused is a pack that is not loaded.
type Refused struct {
	Pack string
	Dirs []string
	Why  string // a sentence naming the pack, its directory and what to do
}

// Find reads <dir>/*/pack.json of each of dirs, sorted by name within one. A directory that is not
// there holds none. local is the one of dirs that holds the person's own packs (LocalDir). Those
// before it are named on purpose (--packs, $JK_PACKS) and stand before every pack of the same name;
// otherwise a name the person's own directory shares with another pack, or that two packs of one
// directory have, loads neither. The release's own directories hold the same packs twice, and the
// first stands.
func Find(dirs []string, local string) (Found, error) {
	var out Found
	type at struct {
		dir string // of dirs
		d   Descriptor
		err error
	}
	first := map[string]at{}
	var names []string
	clash := map[string][]string{}
	for i, dir := range dirs {
		if slices.Contains(dirs[:i], dir) {
			continue
		}
		paths, err := filepath.Glob(filepath.Join(dir, "*", DescriptorFile))
		if err != nil {
			return out, err
		}
		here := make([]at, 0, len(paths))
		for _, p := range paths {
			d, err := ReadDescriptor(p)
			if err != nil {
				d.Dir = filepath.Dir(p)
				if d.Pack == "" {
					d.Pack = filepath.Base(d.Dir)
				}
			}
			here = append(here, at{dir, d, err})
		}
		slices.SortFunc(here, func(a, b at) int { return strings.Compare(a.d.Pack, b.d.Pack) })
		for _, x := range here {
			was, seen := first[x.d.Pack]
			switch {
			case !seen:
				first[x.d.Pack] = x
				names = append(names, x.d.Pack)
			case was.dir == x.dir || was.dir == local:
				if len(clash[x.d.Pack]) == 0 {
					clash[x.d.Pack] = []string{was.d.Dir}
				}
				clash[x.d.Pack] = append(clash[x.d.Pack], x.d.Dir)
			default:
				out.Shadowed = append(out.Shadowed, x.d)
			}
		}
	}
	for _, name := range names {
		x := first[name]
		switch both := clash[name]; {
		case len(both) > 0:
			out.Refused = append(out.Refused, Refused{Pack: name, Dirs: both,
				Why: fmt.Sprintf("the packs in %s are all named %s, so none of them is loaded: keep one, or give yours another name", strings.Join(both, " and "), name)})
		case x.err != nil:
			out.Refused = append(out.Refused, Refused{Pack: name, Dirs: []string{x.d.Dir}, Why: notLoaded(name, x.d.Dir, x.err)})
		default:
			out.Packs = append(out.Packs, x.d)
		}
	}
	return out, nil
}

// notLoaded says why the pack name in dir, which failed to read with err, is not loaded.
func notLoaded(name, dir string, err error) string {
	var c *ContractError
	if !errors.As(err, &c) {
		return fmt.Sprintf("the %s pack in %s is not loaded: %v", name, dir, err)
	}
	remedy := "its author must rebuild it for " + protocol.ContractVersion
	if c.newer() {
		remedy = "it needs a newer jk (`jk self update`)"
	}
	return fmt.Sprintf("the %s pack in %s is not loaded: it %v; %s", name, dir, c, remedy)
}

// Validate checks the descriptor's shape.
func (d Descriptor) Validate() error {
	if !packName().MatchString(d.Pack) {
		return fmt.Errorf("pack %q: want a lower-case word", d.Pack)
	}
	if len(d.Host.Argv) == 0 || d.Host.Argv[0] == "" {
		return errors.New("host.argv is empty")
	}
	if d.Host.Memory.DefaultBytes < 0 || d.Host.IdleMs < 0 {
		return errors.New("host memory and idleMs must not be negative")
	}
	for _, rel := range d.Identity {
		c := path.Clean(rel)
		if rel == "" || path.IsAbs(rel) || filepath.IsAbs(rel) || c == ".." || strings.HasPrefix(c, "../") {
			return fmt.Errorf("identity %q: want a path inside the pack's directory", rel)
		}
	}
	for _, s := range append(append([]string{}, d.Host.Argv...), mapValues(d.Host.Env)...) {
		if err := checkVars(s, launchVars); err != nil {
			return err
		}
	}
	for k, o := range d.Host.Platforms {
		goos, arch, _ := strings.Cut(k, "-")
		if !packName().MatchString(goos) || (arch != "" && !packName().MatchString(arch)) {
			return fmt.Errorf("host.platforms: key %q: want <os> or <os>-<arch>", k)
		}
		for _, s := range append(append([]string{}, o.Argv...), mapValues(o.Env)...) {
			if err := checkVars(s, launchVars); err != nil {
				return fmt.Errorf("host.platforms.%s: %w", k, err)
			}
		}
	}
	if strings.Contains(strings.Join(d.Host.Argv, " "), "${toolchain}") && d.Host.Toolchain == "" {
		return errors.New("host.argv uses ${toolchain} but host.toolchain names no kind")
	}
	if d.Host.ToolchainRequest != "" && d.Host.Toolchain == "" {
		return errors.New("host.toolchainRequest without host.toolchain")
	}
	if d.Host.ToolchainDownloads != "" && (d.Host.Toolchain == "" || !validRel(d.Host.ToolchainDownloads)) {
		return fmt.Errorf("host.toolchainDownloads %q: want a path inside the pack's directory, and host.toolchain", d.Host.ToolchainDownloads)
	}
	if d.Describe != "" && !validRel(d.Describe) {
		return fmt.Errorf("describe %q: want a path inside the pack's directory", d.Describe)
	}
	return nil
}

func validRel(p string) bool {
	if p == "" || filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.Contains(p, `\`) {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

var launchVars = map[string]bool{"pack": true, "toolchain": true, "memoryBytes": true, "memoryMiB": true, "tmp": true,
	"exe": true, "os": true, "arch": true, "pathListSep": true}

var varRef = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\$\{([^}]*)\}`) })

func checkVars(s string, known map[string]bool) error {
	for _, m := range varRef().FindAllStringSubmatch(s, -1) {
		if !known[m[1]] {
			return fmt.Errorf("%q: unknown substitution ${%s}", s, m[1])
		}
	}
	return nil
}

// launchVals are the substitutions of a host or worker launch.
type launchVals struct {
	pack, toolchain string
	tmp             string
	memoryBytes     int64
	platform        protocol.Platform // the zero value is this process's
}

// platformVar is one of the platform's substitutions (${exe}, ${os}, ${arch}, ${pathListSep}).
func platformVar(p protocol.Platform, name string) (string, bool) {
	if p.OS == "" {
		p = protocol.Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
	}
	switch name {
	case "exe":
		if p.OS == "windows" {
			return ".exe", true
		}
		return "", true
	case "os":
		return p.OS, true
	case "arch":
		return p.Arch, true
	case "pathListSep":
		if p.OS == "windows" {
			return ";", true
		}
		return ":", true
	}
	return "", false
}

func (v launchVals) expand(s string) string {
	return varRef().ReplaceAllStringFunc(s, func(m string) string {
		if pv, ok := platformVar(v.platform, m[2:len(m)-1]); ok {
			return pv
		}
		switch m[2 : len(m)-1] {
		case "pack":
			return v.pack
		case "toolchain":
			return v.toolchain
		case "tmp":
			if v.tmp == "" {
				return os.TempDir()
			}
			return v.tmp
		case "memoryBytes":
			return strconv.FormatInt(v.memoryBytes, 10)
		case "memoryMiB":
			return strconv.FormatInt(v.memoryBytes>>20, 10)
		}
		return m
	})
}

func (v launchVals) argv(in []string) []string {
	out := make([]string, len(in))
	for i, a := range in {
		out[i] = v.expand(a)
	}
	return out
}

// environ is overlaid with env expanded.
func (v launchVals) environ(base []string, env map[string]string) []string {
	expanded := make(map[string]string, len(env))
	for k, s := range env {
		expanded[k] = v.expand(s)
	}
	return overlaid(base, expanded, v.memoryBytes)
}

// overlaid is base plus env plus the memory budget, later entries winning.
func overlaid(base []string, env map[string]string, memoryBytes int64) []string {
	out := make([]string, 0, len(base)+len(env)+1)
	drop := map[string]bool{protocol.MemoryBudgetEnv: true}
	for k := range env {
		drop[k] = true
	}
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if !drop[k] {
			out = append(out, kv)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(env)) {
		out = append(out, k+"="+env[k])
	}
	return append(out, protocol.MemoryBudgetEnv+"="+strconv.FormatInt(memoryBytes, 10))
}

func mapValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, k := range slices.Sorted(maps.Keys(m)) {
		out = append(out, m[k])
	}
	return out
}
