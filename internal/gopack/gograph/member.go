package gograph

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/tools/go/gcexportdata"
	"golang.org/x/tools/go/packages"

	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/gopack/golist"
	"jumpkick.build/jk/internal/gopack/gomod"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// Member extracts the exact facts of one workspace member's Go files, again and again, re-checking
// only what changed. It is what the Go pack's graph/extract runs; one Member per member, kept for
// the life of the pack. Safe for concurrent use (calls are serialized).
//
// # Passes
//
// Per module holding wanted files (the member's own, or a module nested in its tree, each checked
// in its own module; files the go command never builds are reported by [NeverBuilt]):
//
//  1. The host pass. One go list -export -deps -test (go/packages, no type-checking) of the
//     packages holding wanted files writes or finds every dependency's export data in the build
//     cache named by Env (pass the build's own GOCACHE or GOCACHEPROG so it hits). Each target
//     package (a matched package, as its test variant when it has tests, and its external test
//     package) has a key: its files' contents and its direct imports' export data. A target whose
//     key is unchanged since the last call is not parsed again; the others are parsed and
//     type-checked from source in parallel, importing dependencies from export data.
//  2. Only when files are left unread (excluded by build constraints on this platform): the passes
//     their build constraints call for, read before any listing (planPasses, passplan.go: each
//     file to the first configuration that builds it; a platform no file is for is not listed),
//     one go list -deps each, concurrently, for the packages holding their files, without
//     export data: the target packages owning their files are type-checked from source, their
//     dependencies from source without function bodies, keyed by every file of the closure (by
//     size and modification time), at most Parallel passes at a time. With ExportDeps the
//     listings compile the dependencies for each platform into the build cache and the targets
//     import them from export data as the host pass does.
//
// cgo sources are checked in the host pass through the files cgo writes for them (their //line
// directives give the sources' positions), where cgo runs; elsewhere with import "C" opaque.
//
// Facts: as the package documentation says. What a type implements is told last, over the
// summaries of every package of every pass and module (satisfy.go), so a package checked earlier
// keeps its share without being checked again, and a type of one platform's file is related to
// another's interfaces; a dependency's interfaces are kept by its export data's identity.
//
// Type-checker state is dropped when a call returns; the Member keeps per target its key, its
// fragment in binary form and its summary.
type Member struct {
	// GoBin is the go command: "" is "go" on PATH, else a file named go (go.exe).
	GoBin string
	// Env is added to the go command's environment (GOTOOLCHAIN, GOPROXY, GOFLAGS, GOCACHE,
	// GOCACHEPROG); GOOS and CGO_ENABLED are set per platform pass.
	Env []string
	// BuildFlags are passed to every go list.
	BuildFlags []string
	// Tags are the member's build tags (its builds' -tags): every pass lists with them, the
	// platform and tag passes with theirs added.
	Tags []string
	// Root is the workspace root (fragment paths are relative to it); Dir the member's directory.
	Root, Dir string
	// Platforms are the GOOS values of the extra passes, in order; nil is [DefaultPlatforms]
	// without this process's GOOS.
	Platforms []string
	// Parallel bounds the platform passes that type-check at once (each holds its dependency
	// closure's types); 0 is 2.
	Parallel int
	// ExportDeps makes the platform and tag passes list with export data, compiling every
	// dependency for each platform, instead of type-checking the dependencies from source without
	// function bodies. The same facts; the source checks hold about twice the heap in this process
	// (this repository: 424 against ~200 MiB) but compile nothing: after a build, caddy's pass
	// took 1.1 s and 651 MiB for the whole process tree from source, 11.8 s and 1.8 GiB with
	// export data (windows and freebsd compiles of its dependencies); helm 0.8 s and 425 MiB
	// against 3.3 s and 987 MiB.
	ExportDeps bool

	mu    sync.Mutex // one Extract at a time
	cmu   sync.Mutex // cache and last, shared by a call's concurrent modules and passes
	cache map[string]*cached
	last  []PassStat
	mods  map[string]*modAnswer // by module directory: the last answer and what it was read from
	// warming is, by module directory, the other platforms' listings an ExtractHost started
	// (closed when they are done): the next Extract lists after them, from a warm build cache.
	warming map[string]chan struct{}
	cgo     *bool // go env CGO_ENABLED, once read (hostCgo)
	minor   int   // and GOVERSION's minor, -1 unknown

	// keyed, in a test, is called between a pass's hashing of its files and its parsing of them.
	keyed func()
}

// modAnswer is a module's last answer with the fingerprint of its inputs (modFingerprint).
type modAnswer struct {
	fp    [32]byte
	facts *modFacts
}

// modFacts are what a module's passes read, before what its types satisfy is told (join).
type modFacts struct {
	frags []*graph.Fragment
	diags []protocol.Diagnostic
	// sums are its packages' summaries, each pass's, and deps those of the packages they depend on.
	sums, deps []*summary
	// kin are, of deps, the packages of other modules of the workspace, whose own facts do not know
	// this module's interfaces (kinRelations).
	kin []*summary
	// reach tells, for each of kin, the packages it depends on: its own facts know theirs.
	reach map[string]map[string]bool
	// pkgs are the import paths of the packages of its programs: its own and their dependencies.
	pkgs map[string]bool
	// rels are the relations of its types as last told, and joined its fragments with them.
	rels   []crossRef
	joined []*graph.Fragment
}

// join is the module's fragments with rels, each on the file it names: the last ones again when
// rels are the same.
func (f *modFacts) join(rels []crossRef) []*graph.Fragment {
	if f.joined != nil && slices.Equal(f.rels, rels) {
		return f.joined
	}
	type place struct{ frag, file int }
	at := map[string]place{}
	out := slices.Clone(f.frags)
	for i, fr := range out {
		if len(fr.Decls) == 0 {
			continue // never built, or not asked about: files alone
		}
		c := *fr
		c.Refs = slices.Clone(fr.Refs)
		out[i] = &c
		for j, file := range c.Files {
			at[file.Path] = place{i, j}
		}
	}
	touched := map[int]bool{}
	for _, x := range rels {
		if p, ok := at[x.path]; ok {
			x.ref.File = p.file
			out[p.frag].Refs = append(out[p.frag].Refs, x.ref)
			touched[p.frag] = true
		}
	}
	for i := range touched {
		out[i].Canonicalize()
	}
	f.rels, f.joined = rels, out
	return out
}

// satisfied tells, per module, what its types satisfy among the interfaces of every module: those
// of its own packages and their dependencies, and those of a module whose programs hold both.
func satisfied(mods []*modFacts) [][]crossRef {
	out := make([][]crossRef, len(mods))
	for i, m := range mods {
		ifaces := []ifaceSum{errorInterface()}
		for _, s := range slices.Concat(m.sums, m.deps) {
			ifaces = append(ifaces, s.ifaces...)
		}
		out[i] = relate(m.sums, ifaces, nil)
		var others []ifaceSum
		for j, o := range mods {
			if j != i {
				for _, s := range o.sums {
					others = append(others, s.ifaces...)
				}
			}
		}
		if len(others) > 0 {
			more := relate(m.sums, others, func(typ, iface string) bool {
				return slices.ContainsFunc(mods, func(o *modFacts) bool { return o.pkgs[typ] && o.pkgs[iface] })
			})
			known := map[crossRef]bool{}
			for _, x := range out[i] {
				known[x] = true
			}
			out[i] = append(out[i], slices.DeleteFunc(more, func(x crossRef) bool { return known[x] })...)
		}
		out[i] = append(out[i], m.kinRelations(mods)...)
	}
	return out
}

// kinRelations are the overrides edges from the methods of another member's types to the
// interfaces this module declares: that member is read without this module (a go.work's modules
// each depend one way), so the edge is told here, at the interface; one to an interface of a third
// member, where neither of the two depends on the other, at this module's first file.
func (f *modFacts) kinRelations(mods []*modFacts) []crossRef {
	here := map[string]bool{}
	for _, m := range mods {
		for _, s := range m.sums {
			here[s.pkg] = true
		}
	}
	var out []crossRef
	for _, s := range f.sums {
		at := map[string]ifaceSum{}
		for _, it := range s.ifaces {
			at[it.sym] = it
			for _, m := range it.methods {
				at[m.sym] = it
			}
		}
		for _, x := range relate(f.kin, s.ifaces, func(typ, iface string) bool { return !here[typ] && !f.reach[typ][iface] }) {
			it, ok := at[x.ref.To]
			if !ok || x.ref.Rel == graph.RelImplements || it.file == "" {
				continue
			}
			x.ref.Span, x.path = it.span, it.file
			out = append(out, x)
		}
	}
	i := slices.IndexFunc(f.frags, func(fr *graph.Fragment) bool { return len(fr.Decls) > 0 })
	if len(f.kin) < 2 || i < 0 {
		return out
	}
	var theirs []ifaceSum
	for _, s := range f.kin {
		theirs = append(theirs, s.ifaces...)
	}
	for _, x := range relate(f.kin, theirs, func(typ, iface string) bool {
		return !(here[typ] && here[iface]) && !f.reach[typ][iface] && !f.reach[iface][typ]
	}) {
		if x.ref.Rel != graph.RelImplements {
			x.ref.Span, x.path = graph.LineSpan(1), f.frags[i].Files[0].Path
			out = append(out, x)
		}
	}
	return out
}

// modFingerprint hashes what a module's answer depends on inside the workspace: the wanted
// files' paths and contents, the module's go.mod and go.sum, and the environment. ok is false when
// go.mod replaces a module with a local directory or a workspace file uses this one (the files of
// others would also count).
func (m *Member) modFingerprint(mod string, want map[string]bool) (fp [32]byte, ok bool) {
	if w, err := gomod.Work(m.env(), mod); err != nil {
		return fp, false
	} else if w != "" {
		if apart, err := gomod.Apart(m.env(), mod); err != nil || len(apart) == 0 {
			return fp, false
		}
	}
	h := newKey("module", strings.Join(append(slices.Clone(m.Env), m.hostFlags()...), "\x00"), strings.Join(m.Platforms, ","))
	for _, name := range []string{"go.mod", "go.sum"} {
		b, err := os.ReadFile(filepath.Join(mod, name))
		if err != nil {
			h.add(name, "")
			continue
		}
		if name == "go.mod" {
			for _, line := range strings.Split(string(b), "\n") {
				if _, to, found := strings.Cut(line, "=>"); found {
					if to = strings.TrimSpace(to); strings.HasPrefix(to, ".") || filepath.IsAbs(to) {
						return fp, false
					}
				}
			}
		}
		h.add(name, graph.Digest(b))
	}
	paths := make([]string, 0, len(want))
	for p := range want {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		b, err := os.ReadFile(filepath.Join(m.Root, filepath.FromSlash(p)))
		d := ""
		if err == nil {
			d = graph.Digest(b)
		}
		h.add(p, d)
	}
	return h.sum(), true
}

// modStamps are the stamps of the files modFingerprint reads, in its order; none for the member's
// own module at dir, whose answer is not kept.
func (m *Member) modStamps(mod string, want map[string]bool, dir string) []fstamp.Stamp {
	if mod == dir {
		return nil
	}
	paths := []string{filepath.Join(mod, "go.mod"), filepath.Join(mod, "go.sum")}
	for _, p := range slices.Sorted(maps.Keys(want)) {
		paths = append(paths, filepath.Join(m.Root, filepath.FromSlash(p)))
	}
	out := make([]fstamp.Stamp, len(paths))
	for i, p := range paths {
		if s, _, err := fstamp.Stat(p); err == nil {
			out[i] = s
		}
	}
	return out
}

// lookup is the cached entry for ck when its key is key, marked used.
func (m *Member) lookup(ck string, key [32]byte) *cached {
	m.cmu.Lock()
	defer m.cmu.Unlock()
	if c := m.cache[ck]; c != nil && c.key == key {
		c.used = true
		return c
	}
	return nil
}

// keepModule marks every cache entry of mod used (its answer was reused whole).
func (m *Member) keepModule(mod string) {
	m.cmu.Lock()
	defer m.cmu.Unlock()
	for k, c := range m.cache {
		if _, rest, ok := strings.Cut(k, "\x00"); ok && strings.HasPrefix(rest, mod+"\x00") {
			c.used = true
		}
	}
}

func (m *Member) store(ck string, c *cached) {
	m.cmu.Lock()
	defer m.cmu.Unlock()
	c.used = true
	m.cache[ck] = c
}

func (m *Member) addStat(s PassStat) {
	m.cmu.Lock()
	defer m.cmu.Unlock()
	m.last = append(m.last, s)
}

// DefaultPlatforms are the GOOS values whose passes reach every file a build constraint can
// select on the platforms jk ships for: freebsd, solaris and plan9 read the files of "every other
// unix", "every other system" and "neither unix nor windows".
var DefaultPlatforms = []string{"linux", "darwin", "windows", "freebsd", "solaris", "plan9"}

// PassStat is one pass of the last Extract.
type PassStat struct {
	Module   string // workspace-relative
	Pass     string // host, GOOS=…, -tags=…
	Packages int    // targets the pass needed
	Checked  int    // of them type-checked now
	Reused   int    // of them from the last call
	Files    int    // files it read for the answer
	List     time.Duration
	Wall     time.Duration
}

func (p PassStat) String() string {
	return fmt.Sprintf("%-24s %-26s %3d packages (%3d checked, %3d reused), %3d files; list %v, wall %v",
		p.Module, p.Pass, p.Packages, p.Checked, p.Reused, p.Files, p.List.Round(time.Millisecond), p.Wall.Round(time.Millisecond))
}

// LastPasses are the passes of the last Extract.
func (m *Member) LastPasses() []PassStat {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.last)
}

// cached is one target's facts from an earlier call.
type cached struct {
	key   [32]byte
	frag  []byte // binary form, without cross-package implements
	sum   *summary
	diags []protocol.Diagnostic
	used  bool
}

// Extract returns the exact facts of files (workspace-relative, slash-separated; files that are
// not Go are ignored): one fragment per package and pass, restricted to files, plus the
// never-built fragment. An error is returned only when the host pass of the member's own module
// fails; other failures are warnings.
func (m *Member) Extract(ctx context.Context, files []string) (*Result, error) {
	return m.extract(ctx, files, false, false)
}

// ExtractHost is Extract without the platform and tag passes: the facts of the files this
// platform builds, which a build here has compiled (its export data is in the build cache), so
// they come in a fraction of a cold full pass's time (cobra: 0.3 s of 9.4 s; the others compile
// the standard library for each other platform). Result.Partial says files were left for those
// passes; a later Extract answers them.
func (m *Member) ExtractHost(ctx context.Context, files []string) (*Result, error) {
	return m.extract(ctx, files, true, false)
}

// ExtractBuilt is Extract (ExtractHost with hostOnly) for a call no question asked for: the
// member's own module, and a nested module only when its last answer still holds. A nested
// module (not a member: no jk build compiles it) is otherwise left out, Result.Partial saying so:
// its host pass would compile its whole dependency tree from cold (sentry-go: 17 nested modules,
// 91 s of CPU after the build that started the refresh had returned). A later Extract reads it.
func (m *Member) ExtractBuilt(ctx context.Context, files []string, hostOnly bool) (*Result, error) {
	return m.extract(ctx, files, hostOnly, true)
}

func (m *Member) extract(ctx context.Context, files []string, hostOnly, builtOnly bool) (*Result, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cache == nil {
		m.cache = map[string]*cached{}
	}
	for _, c := range m.cache {
		c.used = false
	}
	m.last = nil
	dir := m.Dir
	if dir == "" {
		dir = m.Root
	}
	byModule := map[string]map[string]bool{}
	skipped := map[string]map[string]bool{} // files the go command compiles only where something imports them
	hasMod := map[string]bool{}
	for _, f := range files {
		f = filepath.ToSlash(filepath.Clean(filepath.FromSlash(f)))
		if !strings.HasSuffix(f, ".go") {
			continue
		}
		abs := filepath.Join(m.Root, filepath.FromSlash(f))
		mod, ok := ModuleOf(dir, filepath.Dir(abs), hasMod)
		if !ok {
			if mod != "" {
				addTo(skipped, mod, f)
			}
			continue
		}
		addTo(byModule, mod, f)
	}
	res := &Result{}
	for mod, fs := range skipped {
		if byModule[mod] != nil {
			continue
		}
		if f := NeverBuilt(m.Root, slices.Sorted(maps.Keys(fs))); f != nil {
			res.Fragments = append(res.Fragments, f)
		}
	}
	mods := make([]string, 0, len(byModule))
	for mod := range byModule {
		mods = append(mods, mod)
	}
	slices.Sort(mods)
	type modResult struct {
		facts   *modFacts
		partial bool
		err     error
	}
	results := make([]modResult, len(mods))
	if m.mods == nil {
		m.mods = map[string]*modAnswer{}
	}
	prev := m.mods
	m.mods = map[string]*modAnswer{}
	var amu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i, mod := range mods {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			r := &results[i]
			all := maps.Clone(byModule[mod])
			maps.Copy(all, skipped[mod])
			// A nested module none of whose inputs changed answers as last time, without go list
			// (its packages' cache entries are kept with it).
			at := m.modStamps(mod, all, dir)
			fp, ok := m.modFingerprint(mod, all)
			if a := prev[mod]; ok && a != nil && a.fp == fp && mod != dir {
				r.facts = a.facts
				m.keepModule(mod)
				amu.Lock()
				m.mods[mod] = a
				amu.Unlock()
				return
			}
			if builtOnly && mod != dir {
				r.partial = true // left for a call a question asks for (ExtractBuilt)
				return
			}
			r.facts, r.partial, r.err = m.module(ctx, mod, byModule[mod], skipped[mod], hostOnly)
			// The member's own module changes with every edit, and a partial answer is no answer
			// to reuse: neither is kept. Nor is one a file was written during: its facts may be of
			// a text the fingerprint does not name.
			if r.err == nil && ok && mod != dir && !r.partial && slices.Equal(at, m.modStamps(mod, all, dir)) {
				amu.Lock()
				m.mods[mod] = &modAnswer{fp: fp, facts: r.facts}
				amu.Unlock()
			}
		}()
	}
	wg.Wait()
	var facts []*modFacts
	for _, r := range results {
		if r.facts != nil {
			facts = append(facts, r.facts)
		}
	}
	rels := satisfied(facts)
	for i, mod := range mods {
		err := results[i].err
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if mod == dir {
				return nil, err
			}
			res.Diagnostics = append(res.Diagnostics, warn(fmt.Sprintf("exact facts of %s (host): %v", relSlash(m.Root, mod), err), nil))
			continue
		}
		if f := results[i].facts; f != nil {
			res.Fragments = append(res.Fragments, f.join(rels[slices.Index(facts, f)])...)
			res.Diagnostics = append(res.Diagnostics, f.diags...)
		}
		res.Partial = res.Partial || results[i].partial
	}
	for k, c := range m.cache {
		if !c.used {
			delete(m.cache, k)
		}
	}
	slices.SortFunc(m.last, func(a, b PassStat) int { return strings.Compare(a.Module+"\x00"+a.Pass, b.Module+"\x00"+b.Pass) })
	return res, nil
}

func addTo(sets map[string]map[string]bool, key, f string) {
	if sets[key] == nil {
		sets[key] = map[string]bool{}
	}
	sets[key][f] = true
}

// module runs the passes of one module; hostOnly runs the host pass alone, partial when it left
// files for the others. skipped are the files asked about that ./... leaves out (SkippedBelow):
// read where a package of the module imports theirs, else never built.
func (m *Member) module(ctx context.Context, mod string, want, skipped map[string]bool, hostOnly bool) (_ *modFacts, partial bool, _ error) {
	remaining := make(map[string]bool, len(want))
	for f := range want {
		remaining[f] = true
	}
	rd := newReads()
	// The platform and tag passes are listed as soon as the host listing says which files it will
	// not read, beside the host's type-checking (a listing may compile); they type-check once the
	// host pass is done, so the two passes' types and syntax are not in memory at once.
	var wg sync.WaitGroup
	var more []*graph.Fragment
	var moreSums []*summary
	var warns []protocol.Diagnostic
	hostDone := make(chan struct{})
	facts, err := m.hostPass(ctx, mod, remaining, skipped, rd, func(left, built map[string]bool) {
		if hostOnly {
			// The listings compile what the other platforms' passes import (the standard library
			// for each, on a cold cache): started now, beside the host's type-checking as in a
			// whole pass, so the Extract that follows does not start them only then.
			partial = true
			m.warm(ctx, mod, left)
			return
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			more, moreSums, warns = m.otherPasses(ctx, mod, left, built, rd, hostDone)
		}()
	})
	close(hostDone)
	wg.Wait()
	if err != nil {
		return nil, false, err
	}
	facts.frags = append(facts.frags, more...)
	facts.sums = append(facts.sums, moreSums...)
	facts.diags = append(facts.diags, warns...)
	// A file no configuration of this toolchain builds (one that requires the ignore tag, the go
	// command's convention for a file that is not part of its package, or a fallback for older
	// Go versions): never built, as files under testdata are.
	read := map[string]bool{}
	for _, f := range facts.frags {
		for _, fl := range f.Files {
			read[fl.Path] = true
		}
	}
	var never []string
	for f := range skipped {
		if !read[f] {
			never = append(never, f)
		}
	}
	minor := m.goVersion(ctx)
	for f := range remaining {
		if !read[f] && neverBuilt(filepath.Join(m.Root, filepath.FromSlash(f)), minor) {
			never = append(never, f)
		}
	}
	if nb := NeverBuilt(m.Root, never); nb != nil {
		facts.frags = append(facts.frags, nb)
	}
	return facts, partial, nil
}

// warm starts the other platforms' listings of mod's files left, unless some are running. They
// outlive the call (a bounded time): the next Extract waits for them. Caller holds m.mu.
func (m *Member) warm(ctx context.Context, mod string, left map[string]bool) {
	m.cmu.Lock()
	defer m.cmu.Unlock()
	if m.warming == nil {
		m.warming = map[string]chan struct{}{}
	}
	if _, ok := m.warming[mod]; ok {
		return
	}
	done := make(chan struct{})
	m.warming[mod] = done
	files := maps.Clone(left)
	go func() {
		defer close(done)
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), warmLimit)
		defer cancel()
		m.listOthers(wctx, mod, files)
	}()
}

// warmLimit bounds the listings an ExtractHost leaves running.
const warmLimit = 10 * time.Minute

// warmed waits for the listings an ExtractHost started for mod, if any (ctx ending stops the
// wait, not them).
func (m *Member) warmed(ctx context.Context, mod string) {
	m.cmu.Lock()
	done := m.warming[mod]
	delete(m.warming, mod)
	m.cmu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
		}
	}
}

// ---- listing ----

const listMode = packages.NeedName | packages.NeedFiles | packages.NeedImports | packages.NeedDeps |
	packages.NeedModule | packages.NeedForTest

func (m *Member) env(extra ...string) []string {
	env := append(netproxy.Without(os.Environ()), "GOTOOLCHAIN=local")
	env = append(env, m.Env...)
	return golist.CommandEnv(m.GoBin, append(env, extra...))
}

// apart is what the go command needs beside env to read the module at mod: the member's own is
// read as its builds are, a nested one no workspace file uses without that file (gomod.Apart).
func (m *Member) apart(mod string) ([]string, error) {
	if dir := cmp.Or(m.Dir, m.Root); mod == dir {
		return nil, nil
	}
	return gomod.Apart(m.env(), mod)
}

// hostFlags are the host pass's build flags: BuildFlags and the member's tags.
func (m *Member) hostFlags() []string {
	flags := slices.Clone(m.BuildFlags)
	if len(m.Tags) > 0 {
		flags = append(flags, "-tags="+strings.Join(m.Tags, ","))
	}
	return flags
}

// list runs go list (through go/packages, no type-checking) in dir.
func (m *Member) list(ctx context.Context, dir string, mode packages.LoadMode, env, flags, patterns []string) ([]*packages.Package, error) {
	cfg := &packages.Config{Context: ctx, Mode: mode, Dir: dir, Env: env, BuildFlags: flags, Tests: true}
	var roots []*packages.Package
	err := golist.OnPath(m.GoBin, func() error {
		var err error
		roots, err = packages.Load(cfg, patterns...)
		return err
	})
	return roots, err
}

// targetsOf picks the packages to check among roots and indexes every
// package of the load by import path (plain packages preferred over test variants).
func targetsOf(roots []*packages.Package) ([]target, map[string]*packages.Package) {
	byPath := map[string]*packages.Package{}
	packages.Visit(roots, nil, func(p *packages.Package) {
		if prev := byPath[p.PkgPath]; prev == nil || !strings.Contains(p.ID, " ") && !(prev.Module != nil && prev.Module.Main) {
			byPath[p.PkgPath] = p
		}
	})
	ids := map[string]bool{}
	for _, p := range roots {
		ids[p.ID] = true
	}
	var targets []target
	for _, p := range roots {
		if isTestMain(p) || p.Module == nil && isStd(p.PkgPath) {
			continue
		}
		switch {
		case p.ForTest == "" && p.ID == p.PkgPath:
			if ids[p.PkgPath+" ["+p.PkgPath+".test]"] {
				continue
			}
		case p.ForTest != "" && (p.PkgPath == p.ForTest || p.PkgPath == p.ForTest+"_test"):
		default:
			continue
		}
		targets = append(targets, target{pkg: p, unit: p.PkgPath})
	}
	slices.SortFunc(targets, func(a, b target) int { return strings.Compare(a.unit, b.unit) })
	return targets, byPath
}

// related are the targets asked about, and of the others those that use one of them or that one of
// them uses, through any number of packages: a build compiles the rest too (a Go package in an
// ignored node_modules), but no fact of theirs is about the code asked about.
func related(targets []target, asked func(target) bool) []target {
	in := make([]bool, len(targets))
	n := 0
	uses := map[*packages.Package]bool{} // by those asked about
	var walk func(p *packages.Package)
	walk = func(p *packages.Package) {
		if !uses[p] {
			uses[p] = true
			for _, ip := range p.Imports {
				walk(ip)
			}
		}
	}
	paths := map[string]bool{}
	for i, t := range targets {
		if in[i] = asked(t); in[i] {
			paths[t.pkg.PkgPath] = true
			n++
			walk(t.pkg)
		}
	}
	if n == len(targets) {
		return targets
	}
	used := map[string]bool{}
	for p := range uses {
		used[p.PkgPath] = true
	}
	memo := map[*packages.Package]bool{}
	var reaches func(p *packages.Package) bool
	reaches = func(p *packages.Package) bool {
		if r, ok := memo[p]; ok {
			return r
		}
		memo[p] = paths[p.PkgPath]
		for _, ip := range p.Imports {
			memo[p] = memo[p] || reaches(ip)
		}
		return memo[p]
	}
	var out []target
	for i, t := range targets {
		if in[i] || used[t.pkg.PkgPath] || reaches(t.pkg) {
			out = append(out, t)
		}
	}
	return out
}

// imported are the packages targets import, through any number of others, from directories of the
// workspace that ./... passes over (SkippedBelow).
func (m *Member) imported(targets []target) []target {
	have := map[string]bool{}
	for _, t := range targets {
		have[t.pkg.PkgPath] = true
	}
	byPath := map[string]*packages.Package{}
	seen := map[*packages.Package]bool{}
	var walk func(p *packages.Package)
	walk = func(p *packages.Package) {
		if seen[p] {
			return
		}
		seen[p] = true
		if len(p.GoFiles) > 0 && !have[p.PkgPath] {
			// A test may see its package's variant compiled for it: the plain one is read if listed.
			if was := byPath[p.PkgPath]; (was == nil || p.ID == p.PkgPath || was.ID != was.PkgPath && p.ID < was.ID) && SkippedBelow(m.Root, filepath.Dir(p.GoFiles[0])) {
				byPath[p.PkgPath] = p
			}
		}
		for _, ip := range p.Imports {
			walk(ip)
		}
	}
	for _, t := range targets {
		walk(t.pkg)
	}
	var out []target
	for _, path := range slices.Sorted(maps.Keys(byPath)) {
		out = append(out, target{pkg: byPath[path], unit: path})
	}
	return out
}

// belowRoot are the files of f in the workspace.
func belowRoot(f *graph.Fragment) map[string]bool {
	out := map[string]bool{}
	for _, file := range f.Files {
		if !strings.HasPrefix(file.Path, "../") {
			out[file.Path] = true
		}
	}
	return out
}

// ---- reads shared by one call's passes ----

// reads memoizes file contents, stats and parses for one module's passes.
type reads struct {
	mu      sync.Mutex
	digests map[string]string
	moved   map[string]bool // files read after their digest was taken, with another content
	stats   map[string]fstamp.Stamp
	fset    *token.FileSet
	parsed  map[parseKey]*parsed
	written map[string]*writtenMembers // by path
	lines   map[string][]string        // by path
}

type parseKey struct {
	path     string
	comments bool
}

type parsed struct {
	once sync.Once
	f    *ast.File
	src  []byte
	err  error
}

func newReads() *reads {
	return &reads{digests: map[string]string{}, moved: map[string]bool{}, stats: map[string]fstamp.Stamp{}, fset: token.NewFileSet(), parsed: map[parseKey]*parsed{},
		written: map[string]*writtenMembers{}, lines: map[string][]string{}}
}

// digest is the content digest of path ("" when unreadable).
func (r *reads) digest(path string) string {
	r.mu.Lock()
	d, ok := r.digests[path]
	r.mu.Unlock()
	if ok {
		return d
	}
	b, err := os.ReadFile(path)
	if err == nil {
		d = graph.Digest(b)
	}
	r.mu.Lock()
	r.digests[path] = d
	r.mu.Unlock()
	return d
}

// read is path's content, for facts kept under a key that holds its digest: a file written since
// the digest was taken is noted (unmoved).
func (r *reads) read(path string) ([]byte, error) {
	b, err := os.ReadFile(path)
	d := ""
	if err == nil {
		d = graph.Digest(b)
	}
	r.mu.Lock()
	if want, ok := r.digests[path]; ok && want != d {
		r.moved[path] = true
	}
	r.mu.Unlock()
	return b, err
}

// unmoved reports whether what was read of p's files is what p's key was made of. If not, p's
// facts are of a text the key does not name, and must not be kept under it: the text it names may
// come back.
func (r *reads) unmoved(p *packages.Package) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	moved := func(f string) bool { return r.moved[f] }
	return !slices.ContainsFunc(p.CompiledGoFiles, moved) && !slices.ContainsFunc(p.GoFiles, moved) && !slices.ContainsFunc(asmFiles(p), moved)
}

// stat is path's stamp (zero when missing).
func (r *reads) stat(path string) fstamp.Stamp {
	r.mu.Lock()
	s, ok := r.stats[path]
	r.mu.Unlock()
	if ok {
		return s
	}
	if st, _, err := fstamp.Stat(path); err == nil {
		s = st
	}
	r.mu.Lock()
	r.stats[path] = s
	r.mu.Unlock()
	return s
}

// parse parses path. With comments (a target's files, whose facts are emitted) the tree is parsed
// once for every pass of the call and shared read-only (the type checker does not change it).
// Without comments the tree is a dependency's, which is only ever checked with IgnoreFuncBodies
// and needed until its package is checked: it is not kept (each platform pass parses its own
// dependencies once and drops them), and its function bodies and source are dropped at once, so a
// pass holds the declarations of the packages being checked rather than every dependency of every
// platform.
func (r *reads) parse(path string, comments bool) (*ast.File, []byte, error) {
	if !comments {
		src, err := os.ReadFile(path)
		if err != nil {
			return nil, nil, err
		}
		f, err := parser.ParseFile(r.fset, path, src, parser.SkipObjectResolution)
		if f == nil {
			return nil, nil, err
		}
		stripBodies(f)
		return f, nil, nil // a partial tree is still checked; the type checker reports what is wrong
	}
	k := parseKey{path, comments}
	r.mu.Lock()
	p := r.parsed[k]
	if p == nil {
		p = &parsed{}
		r.parsed[k] = p
	}
	r.mu.Unlock()
	p.once.Do(func() {
		p.src, p.err = r.read(path)
		if p.err != nil {
			return
		}
		p.f, p.err = parser.ParseFile(r.fset, path, p.src, parser.SkipObjectResolution|parser.ParseComments)
		if p.f != nil {
			p.err = nil // a partial tree is still checked; the type checker reports what is wrong
		}
	})
	return p.f, p.src, p.err
}

// stripBodies drops the bodies of f's functions and methods (a declaration-only tree, as
// IgnoreFuncBodies reads it).
func stripBodies(f *ast.File) {
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok {
			fd.Body = nil
		}
	}
}

// ---- keys ----

func newKey(parts ...string) *hasher {
	h := &hasher{}
	h.add(Name, Version)
	h.add(parts...)
	return h
}

type hasher struct{ b []byte }

func (h *hasher) add(parts ...string) {
	for _, p := range parts {
		h.b = binary.AppendUvarint(h.b, uint64(len(p)))
		h.b = append(h.b, p...)
	}
}

func (h *hasher) addInt(n ...int64) {
	for _, v := range n {
		h.b = binary.AppendVarint(h.b, v)
	}
}

func (h *hasher) sum() [32]byte { return sha256.Sum256(h.b) }

func (m *Member) cacheKey(pass, mod string, t target) string {
	return pass + "\x00" + mod + "\x00" + t.pkg.ID
}

// ---- the host pass ----

// hostPass runs the host pass over remaining, deleting the files it read. listed, when some files
// are left that no host target builds, is called with them and the files the host targets build
// (maps of its own) once the listing is in.
//
// It reads what the go command compiles, whatever the call named: its facts also cover the
// packages of ./... in directories with no file asked about (the project's ignore files name them)
// that use the others or are used by them, and every package of the workspace one of these imports
// from a directory ./... leaves out (SkippedBelow).
func (m *Member) hostPass(ctx context.Context, mod string, remaining, skipped map[string]bool, rd *reads, listed func(left, built map[string]bool)) (*modFacts, error) {
	start := time.Now()
	stat := PassStat{Module: relSlash(m.Root, mod), Pass: "host"}
	patterns := packagePatterns(mod, m.Root, remaining)
	if len(patterns) == 0 {
		return &modFacts{}, nil
	}
	patterns = append(patterns, "./...")
	apart, err := m.apart(mod)
	if err != nil {
		return nil, err
	}
	roots, err := m.list(ctx, mod, listMode|packages.NeedCompiledGoFiles|packages.NeedExportFile, m.env(apart...), m.hostFlags(), patterns)
	if err != nil {
		return nil, err
	}
	declared := declarePaths(roots, mod)
	stat.List = time.Since(start)
	rel := (&runState{root: m.Root}).rel
	targets, byPath := targetsOf(roots)
	targets = related(targets, func(t target) bool {
		files := slices.Concat(t.pkg.GoFiles, t.pkg.IgnoredFiles)
		return len(files) == 0 || slices.ContainsFunc(files, func(f string) bool { return remaining[rel(f)] })
	})
	targets = append(targets, m.imported(targets)...)
	stat.Packages = len(targets)
	if len(targets) == 0 {
		// go list failed as a whole (a GOCACHEPROG that does not start, a broken go.mod): it
		// answers with a package that has no files and the error. Say so rather than answer
		// nothing as if there were nothing to read.
		if err := listFailure(roots); err != nil {
			return nil, err
		}
	}
	envKey := strings.Join(append(append(slices.Clone(m.Env), m.hostFlags()...), declared), "\x00")
	if listed != nil {
		built := map[string]bool{}
		left := map[string]bool{}
		dirs := map[string]bool{}
		for _, t := range targets {
			// Every source the listing selected is checked here, a cgo source through the file
			// cgo wrote for it (ownFiles).
			for _, f := range t.pkg.GoFiles {
				built[rel(f)] = true
				dirs[path.Dir(rel(f))] = true
			}
			// Of a package read here, a file another configuration builds that nobody named.
			for _, f := range t.pkg.IgnoredFiles {
				if r := rel(f); strings.HasSuffix(r, ".go") && !strings.HasPrefix(r, "../") {
					left[r] = true
				}
			}
		}
		for f := range remaining {
			left[f] = true
		}
		for f := range skipped {
			if dirs[path.Dir(f)] {
				left[f] = true
			}
		}
		maps.DeleteFunc(left, func(f string, _ bool) bool { return built[f] })
		if len(left) > 0 {
			listed(left, built)
		}
	}

	type job struct {
		t    target
		ck   string
		key  [32]byte
		frag *graph.Fragment
		sum  *summary
		diag []protocol.Diagnostic
		err  error
	}
	jobs := make([]*job, len(targets))
	var need []*job
	for i, t := range targets {
		h := newKey("host", envKey, t.pkg.ID, goVersionOf(t.pkg))
		for _, f := range t.pkg.CompiledGoFiles {
			h.add(f, rd.digest(f))
		}
		for _, f := range t.pkg.GoFiles {
			// A cgo source: checked through the file cgo wrote for it, its digest the facts'.
			if !slices.Contains(t.pkg.CompiledGoFiles, f) {
				h.add(f, rd.digest(f))
			}
		}
		for _, f := range asmFiles(t.pkg) {
			h.add(f, rd.digest(f))
		}
		paths := make([]string, 0, len(t.pkg.Imports))
		for p := range t.pkg.Imports {
			paths = append(paths, p)
		}
		slices.Sort(paths)
		for _, p := range paths {
			ip := t.pkg.Imports[p]
			s := rd.stat(ip.ExportFile)
			h.add(p, ip.ID, ip.ExportFile)
			h.addInt(s.Size, s.Mtime, s.Ctime, int64(s.Dev), int64(s.Ino))
		}
		for _, e := range t.pkg.Errors {
			h.add(e.Msg)
		}
		j := &job{t: t, ck: m.cacheKey("host", mod, t), key: h.sum()}
		jobs[i] = j
		if c := m.lookup(j.ck, j.key); c != nil {
			if f, err := decodeFrag(c.frag); err == nil || c.frag == nil {
				j.frag, j.sum, j.diag = f, c.sum, c.diags
				stat.Reused++
				continue
			}
		}
		need = append(need, j)
	}
	if m.keyed != nil {
		m.keyed()
	}
	var ld *exportLoader
	if len(need) > 0 {
		ld = newExportLoader(rd.fset)
		for _, j := range need {
			for _, ip := range j.t.pkg.Imports {
				ld.load(ip)
			}
		}
		sizes := sizesFor(m.Env)
		parallel(ctx, len(need), func(i int) {
			j := need[i]
			cp, diags := m.checkExport(j.t, ld, rd, sizes, "")
			j.diag = diags
			if cp == nil {
				return
			}
			rs := &runState{root: m.Root, byPath: byPath, fset: rd.fset, rd: rd, fieldOwner: map[*types.Var]*types.TypeName{}, scanned: map[*types.Package]bool{}}
			j.frag, j.sum, j.err = rs.emit(cp, false)
		})
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for _, j := range need {
			if j.err != nil {
				return nil, j.err
			}
			c := &cached{key: j.key, sum: j.sum, diags: j.diag}
			if j.frag != nil {
				b, err := j.frag.MarshalBinary()
				if err != nil {
					return nil, err
				}
				c.frag = b
			}
			if rd.unmoved(j.t.pkg) {
				m.store(j.ck, c)
			}
			stat.Checked++
		}
	}

	out := &modFacts{deps: m.depInterfaces(mod, envKey, targets, byPath, rd, ld), pkgs: map[string]bool{}}
	for p := range byPath {
		out.pkgs[p] = true
	}
	out.reach = map[string]map[string]bool{}
	deps := &runState{root: m.Root, byPath: byPath}
	for _, s := range out.deps {
		if deps.workspace(s.pkg) {
			out.kin = append(out.kin, s)
			out.reach[s.pkg] = reached(byPath[s.pkg])
		}
	}
	read := map[string]bool{}
	for _, j := range jobs {
		out.diags = append(out.diags, j.diag...)
		if j.sum != nil {
			out.sums = append(out.sums, j.sum)
		}
		if j.frag == nil {
			continue
		}
		if g := Restrict(j.frag, belowRoot(j.frag)); g != nil {
			out.frags = append(out.frags, g)
			for _, file := range g.Files {
				read[file.Path] = true
			}
		}
	}
	for p := range read {
		delete(remaining, p)
	}
	stat.Files = len(read)
	stat.Wall = time.Since(start)
	m.addStat(stat)
	return out, nil
}

// decodeFrag is a cached fragment; nil for a target that had no facts.
func decodeFrag(b []byte) (*graph.Fragment, error) {
	if b == nil {
		return nil, errors.New("no fragment")
	}
	f := &graph.Fragment{}
	return f, f.UnmarshalBinary(b)
}

func goVersionOf(p *packages.Package) string {
	if p.Module != nil && p.Module.GoVersion != "" {
		return "go" + p.Module.GoVersion
	}
	return ""
}

// sizesFor is the gc sizes of env's GOARCH (else this process's).
func sizesFor(env []string) types.Sizes {
	arch := runtime.GOARCH
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "GOARCH="); ok && v != "" {
			arch = v
		}
	}
	if s := types.SizesFor("gc", arch); s != nil {
		return s
	}
	return types.SizesFor("gc", "amd64")
}

// parallel runs f(0..n-1) on GOMAXPROCS goroutines.
func parallel(ctx context.Context, n int, f func(i int)) {
	var wg sync.WaitGroup
	next := make(chan int)
	for range min(runtime.GOMAXPROCS(0), n) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				f(i)
			}
		}()
	}
	for i := 0; i < n && ctx.Err() == nil; i++ {
		next <- i
	}
	close(next)
	wg.Wait()
}

// newInfo is what a check keeps for emit: what names resolve to, and the types of expressions, by
// which a declaration is used where its name is not written (implicit.go).
func newInfo() *types.Info {
	return &types.Info{Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{}, Implicits: map[ast.Node]types.Object{},
		Types: map[ast.Expr]types.TypeAndValue{}, Selections: map[*ast.SelectorExpr]*types.Selection{}, Instances: map[*ast.Ident]types.Instance{}}
}

// checkExport parses and type-checks one target from source, its imports from export data. pass
// is "" for the host pass, whose diagnostics include the listing's errors; else " <pass name>"
// (another platform's listing reports what the type checker does again, as compile errors).
func (m *Member) checkExport(t target, ld *exportLoader, rd *reads, sizes types.Sizes, pass string) (*checkedPkg, []protocol.Diagnostic) {
	var diags []protocol.Diagnostic
	rs := &runState{root: m.Root}
	key := "go:types:" + t.pkg.PkgPath + pass
	for _, e := range t.pkg.Errors {
		if pass != "" || constrainedAway(t.pkg) {
			break
		}
		d := warn(e.Msg, rs.location(e.Pos))
		d.Key = key
		diags = append(diags, d)
	}
	var files []*ast.File
	var srcs [][]byte
	for _, fn := range t.pkg.CompiledGoFiles {
		f, src, err := rd.parse(fn, true)
		if f == nil {
			if err != nil {
				d := warn(err.Error(), nil)
				d.Key = key
				diags = append(diags, d)
			}
			continue
		}
		files = append(files, f)
		srcs = append(srcs, src)
	}
	info := newInfo()
	tc := &types.Config{
		Importer: importerFunc(func(path string) (*types.Package, error) {
			if path == "unsafe" {
				return types.Unsafe, nil
			}
			ip := t.pkg.Imports[path]
			if ip == nil {
				return nil, fmt.Errorf("no metadata for %s", path)
			}
			return ld.get(ip)
		}),
		Sizes:     sizes,
		GoVersion: goVersionOf(t.pkg),
		Error: func(err error) {
			if te, ok := err.(types.Error); ok {
				p := te.Fset.Position(te.Pos)
				d := warn(te.Msg, &protocol.Location{File: rs.rel(p.Filename), Line: p.Line, Col: p.Column})
				d.Key = key
				diags = append(diags, d)
			}
		},
	}
	tp := types.NewPackage(t.pkg.PkgPath, t.pkg.Name)
	_ = types.NewChecker(tc, rd.fset, tp, info).Files(files)
	return ownFiles(t, tp, info, files, srcs, rd, m.Root), diags
}

// constrainedAway reports whether this configuration builds none of p's files, all of them
// excluded by their build constraints: the go command's "build constraints exclude all Go files"
// is then no problem of any file, which the passes their constraints call for read (a tools.go
// behind //go:build tools), or which stay unread and are counted so.
func constrainedAway(p *packages.Package) bool {
	return len(p.GoFiles) == 0 && len(p.CompiledGoFiles) == 0 && len(p.IgnoredFiles) > 0
}

// ownFiles is the checked package restricted to its own sources. A file cgo wrote for one of
// them (x.cgo1.go: the source with C names rewritten, //line directives back to it) stands for
// that source: its positions are the source's, its digest the source's bytes; the other files
// cgo wrote are not facts (checkedPkg.cgo).
func ownFiles(t target, tp *types.Package, info *types.Info, files []*ast.File, srcs [][]byte, rd *reads, root string) *checkedPkg {
	own := map[string]bool{}
	for _, f := range t.pkg.GoFiles {
		own[f] = true
	}
	rs := &runState{root: root}
	cp := &checkedPkg{t: t, types: tp, info: info}
	for i, f := range files {
		tf := rd.fset.File(f.Pos())
		if tf == nil {
			continue
		}
		name, src := tf.Name(), srcs[i]
		if !own[name] {
			orig := rd.fset.Position(f.Package).Filename // through cgo's //line directive
			b, err := rd.read(orig)
			if orig == name || !own[orig] || err != nil {
				if cp.cgo == nil {
					cp.cgo = map[string]bool{}
				}
				cp.cgo[name] = true
				continue
			}
			name, src = orig, b
		}
		cp.files = append(cp.files, f)
		cp.srcs = append(cp.srcs, src)
		cp.paths = append(cp.paths, rs.rel(name))
	}
	if len(cp.files) == 0 {
		return nil
	}
	for _, f := range asmFiles(t.pkg) {
		b, err := rd.read(f)
		if err != nil {
			continue // the go command, which builds it, says so
		}
		if cp.asm == nil {
			cp.asm = map[string]bool{}
		}
		for _, w := range asmWord.FindAll(b, -1) {
			cp.asm[string(w)] = true
		}
	}
	return cp
}

type importerFunc func(path string) (*types.Package, error)

func (f importerFunc) Import(path string) (*types.Package, error) { return f(path) }

// exportLoader reads dependencies' export data once per pass, by package id (test variants are
// distinct), dependencies first, so a read never changes a package another checker sees.
type exportLoader struct {
	fset *token.FileSet
	mu   sync.Mutex
	pkgs map[string]*types.Package // by id: placeholder, then complete
	errs map[string]error
	done map[string]bool
}

func newExportLoader(fset *token.FileSet) *exportLoader {
	return &exportLoader{fset: fset, pkgs: map[string]*types.Package{}, errs: map[string]error{}, done: map[string]bool{}}
}

func (ld *exportLoader) placeholder(p *packages.Package) *types.Package {
	if p.PkgPath == "unsafe" {
		return types.Unsafe
	}
	tp := ld.pkgs[p.ID]
	if tp == nil {
		tp = types.NewPackage(p.PkgPath, p.Name)
		ld.pkgs[p.ID] = tp
	}
	return tp
}

// load reads p's export data after its imports'. Not concurrent with get.
func (ld *exportLoader) load(p *packages.Package) {
	ld.mu.Lock()
	defer ld.mu.Unlock()
	ld.loadLocked(p)
}

func (ld *exportLoader) loadLocked(p *packages.Package) {
	if ld.done[p.ID] || p.PkgPath == "unsafe" {
		return
	}
	ld.done[p.ID] = true
	for _, ip := range p.Imports {
		ld.loadLocked(ip)
	}
	tp := ld.placeholder(p)
	if p.ExportFile == "" {
		ld.errs[p.ID] = noExport(p)
		return
	}
	view := map[string]*types.Package{}
	seen := map[string]bool{}
	var visit func(m map[string]*packages.Package)
	visit = func(m map[string]*packages.Package) {
		for _, ip := range m {
			if !seen[ip.ID] {
				seen[ip.ID] = true
				view[listedPath(ip)] = ld.placeholder(ip)
				visit(ip.Imports)
			}
		}
	}
	visit(p.Imports)
	view[listedPath(p)] = tp
	f, err := os.Open(p.ExportFile)
	if err != nil {
		ld.errs[p.ID] = err
		return
	}
	defer f.Close()
	r, err := gcexportdata.NewReader(bufio.NewReader(f))
	if err != nil {
		ld.errs[p.ID] = fmt.Errorf("reading %s: %v", p.ExportFile, err)
		return
	}
	if _, err := gcexportdata.Read(r, ld.fset, view, listedPath(p)); err != nil {
		ld.errs[p.ID] = fmt.Errorf("reading %s: %v", p.ExportFile, err)
	}
}

// noExport is the error of a package go list wrote no export data for, with the go command's reason:
// its own, or that of a package it imports, which then did not compile either.
func noExport(p *packages.Package) error {
	seen := map[string]bool{}
	var why func(p *packages.Package) string
	why = func(p *packages.Package) string {
		if seen[p.ID] {
			return ""
		}
		seen[p.ID] = true
		if len(p.Errors) > 0 {
			e := p.Errors[0]
			msg := strings.TrimSpace(e.Msg)
			if e.Pos != "" && e.Pos != "-" {
				msg = e.Pos + ": " + msg
			}
			if more := len(p.Errors) - 1; more > 0 {
				msg += fmt.Sprintf(" (and %d more)", more)
			}
			return msg
		}
		for _, path := range slices.Sorted(maps.Keys(p.Imports)) {
			if ip := p.Imports[path]; ip.ExportFile == "" && ip.PkgPath != "unsafe" {
				if w := why(ip); w != "" {
					return ip.PkgPath + ": " + w
				}
			}
		}
		return ""
	}
	if w := why(p); w != "" {
		return fmt.Errorf("no export data for %s: %s", p.PkgPath, w)
	}
	return fmt.Errorf("no export data for %s, and go list gave no reason", p.PkgPath)
}

// get is p's types, loaded by load before the checkers started.
func (ld *exportLoader) get(p *packages.Package) (*types.Package, error) {
	ld.mu.Lock()
	defer ld.mu.Unlock()
	if !ld.done[p.ID] {
		ld.loadLocked(p)
	}
	if err := ld.errs[p.ID]; err != nil {
		return nil, err
	}
	tp := ld.pkgs[p.ID]
	if tp == nil || !tp.Complete() {
		return nil, fmt.Errorf("no complete export data for %s", p.PkgPath)
	}
	return tp, nil
}

// hasExportData reports whether every package p imports, directly or not, has export data.
func hasExportData(p *packages.Package) bool {
	seen := map[string]bool{}
	var visit func(m map[string]*packages.Package) bool
	visit = func(m map[string]*packages.Package) bool {
		for _, ip := range m {
			if seen[ip.ID] || ip.PkgPath == "unsafe" {
				continue
			}
			seen[ip.ID] = true
			if ip.ExportFile == "" || !visit(ip.Imports) {
				return false
			}
		}
		return true
	}
	return visit(p.Imports)
}

// ---- platform and tag passes ----

// passArchs are the architectures the go command takes for each of [DefaultPlatforms] (go tool
// dist list); linux takes every one.
var passArchs = map[string][]string{
	"darwin":  {"amd64", "arm64"},
	"windows": {"386", "amd64", "arm64"},
	"freebsd": {"386", "amd64", "arm", "arm64", "riscv64"},
	"solaris": {"amd64"},
	"plan9":   {"386", "amd64", "arm"},
}

// passArch is the GOARCH a GOOS pass lists with: the host's where that platform has it, else
// amd64, which every one has. On an arm64 host the plan9 and solaris passes failed ("unsupported
// GOOS/GOARCH pair plan9/arm64"), and the files only they build kept syntactic facts.
func passArch(goos, host string) string {
	archs, ok := passArchs[goos]
	if !ok || slices.Contains(archs, host) {
		return host
	}
	return "amd64"
}

type otherPass struct {
	name   string
	env    []string
	flags  []string
	source bool // listed without export data: dependencies from source, import "C" opaque
	roots  []*packages.Package
	// targets and byPath are the roots' (targetsOf), with what they import (imported).
	targets []target
	byPath  map[string]*packages.Package
	err     error
	list    time.Duration
	files   map[string]bool // files assigned to this pass
	want    map[string]bool // files the constraints predict it builds (planPasses)
	named   []string        // a program's files, listed by name (planPasses)
	// declared is the replaced modules its packages were renamed from (declarePaths).
	declared string
}

// mainModule is the module go.mod in dir declares, as the go command describes a main module;
// nil when it declares none.
func mainModule(dir string) *packages.Module {
	b, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return nil
	}
	m := &packages.Module{Main: true, Dir: dir, GoMod: filepath.Join(dir, "go.mod")}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		v := f[1]
		if u, err := strconv.Unquote(v); err == nil {
			v = u
		}
		switch f[0] {
		case "module":
			m.Path = v
		case "go":
			m.GoVersion = v
		}
	}
	if m.Path == "" {
		return nil
	}
	return m
}

// asPackage gives the package the go command lists for files named on its command line
// (command-line-arguments, of no module) the import path of their directory dir in module mod,
// and the module, so the facts of a program of named files are about the package its directory
// is: its uses of the other files' declarations are of the symbols the package's own pass
// declares.
func asPackage(roots []*packages.Package, mod, dir string) error {
	for _, p := range roots {
		if p.PkgPath != "command-line-arguments" {
			continue
		}
		m := mainModule(mod)
		rel, ok := osfile.Below(mod, dir)
		if m == nil || !ok {
			return fmt.Errorf("files named in %s: no module path in %s", dir, filepath.Join(mod, "go.mod"))
		}
		path := m.Path
		if rel != "." {
			path += "/" + filepath.ToSlash(rel)
		}
		p.PkgPath, p.ID, p.Module = path, path, m
	}
	return nil
}

// listOthers lists the passes planPasses gives remaining's files of mod, each for the packages
// holding the files predicted for it.
func (m *Member) listOthers(ctx context.Context, mod string, remaining map[string]bool) []*otherPass {
	plats := m.Platforms
	if plats == nil {
		for _, p := range DefaultPlatforms {
			if p != runtime.GOOS {
				plats = append(plats, p)
			}
		}
	}
	var passes []*otherPass
	apart, apartErr := m.apart(mod)
	for _, s := range planPasses(m.Root, remaining, plats, m.hostCgo(ctx), m.Tags) {
		env := append(slices.Clone(apart), "CGO_ENABLED=0")
		if s.cgo {
			env[len(env)-1] = "CGO_ENABLED=1"
		}
		if s.goos != runtime.GOOS {
			env = append(env, "GOOS="+s.goos)
		}
		if s.goarch != runtime.GOARCH {
			env = append(env, "GOARCH="+s.goarch)
		}
		flags := slices.Clone(m.BuildFlags)
		if len(s.tags) > 0 {
			flags = append(flags, "-tags="+strings.Join(s.tags, ","))
		}
		passes = append(passes, &otherPass{name: s.name, env: env, flags: flags, source: s.source || !m.ExportDeps, want: s.files, named: s.named})
	}
	// A listing with export data compiles what the build cache lacks for its platform (the
	// standard library, on a cold cache: a minute of CPU and a gigabyte per platform at once):
	// two at a time, each with half the cores, so a cold cache costs one build's worth of
	// processes, not one per platform.
	var wg sync.WaitGroup
	lists := make(chan struct{}, 2)
	for _, p := range passes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lists <- struct{}{}
			defer func() { <-lists }()
			t0 := time.Now()
			patterns := p.named
			if patterns == nil {
				patterns = packagePatterns(mod, m.Root, p.want)
			}
			if p.err = apartErr; p.err != nil {
				return
			}
			p.roots, p.err = m.list(ctx, mod, p.mode(), m.env(p.env...), p.listFlags(), patterns)
			p.declared = declarePaths(p.roots, mod)
			if p.named != nil && p.err == nil {
				p.err = asPackage(p.roots, mod, filepath.Dir(p.named[0]))
			}
			p.list = time.Since(t0)
		}()
	}
	wg.Wait()
	return passes
}

// mode is what a pass lists: with export data (compiling the dependencies for its platform)
// unless it checks from source.
func (p *otherPass) mode() packages.LoadMode {
	if p.source {
		return listMode
	}
	return listMode | packages.NeedCompiledGoFiles | packages.NeedExportFile
}

// listFlags are a listing's build flags: with export data, half the cores each (two run at once).
func (p *otherPass) listFlags() []string {
	if p.source {
		return p.flags
	}
	return append(slices.Clone(p.flags), fmt.Sprintf("-p=%d", max(1, runtime.GOMAXPROCS(0)/2)))
}

// otherPasses runs the passes of remaining, the files the host pass did not build (built are those
// it did). What only these passes' packages import from a directory ./... leaves out is read too.
func (m *Member) otherPasses(ctx context.Context, mod string, remaining, built map[string]bool, rd *reads, hostDone <-chan struct{}) ([]*graph.Fragment, []*summary, []protocol.Diagnostic) {
	m.warmed(ctx, mod)
	passes := m.listOthers(ctx, mod, remaining)
	var diags []protocol.Diagnostic
	unread := make(map[string]bool, len(remaining))
	for f := range remaining {
		unread[f] = true
	}
	read := map[string]bool{} // by a pass before
	assign := func(p *otherPass) {
		p.files = map[string]bool{}
		if p.err != nil {
			diags = append(diags, warn(fmt.Sprintf("exact facts of %s (%s): %v", relSlash(m.Root, mod), p.name, p.err), nil))
			return
		}
		p.targets, p.byPath = targetsOf(p.roots)
		beside := m.imported(p.targets)
		rs := &runState{root: m.Root}
		for _, t := range beside {
			for _, fn := range t.pkg.GoFiles {
				if r := rs.rel(fn); !built[r] && !read[r] {
					unread[r] = true
				}
			}
		}
		p.targets = append(p.targets, beside...)
		for _, t := range p.targets {
			for _, fn := range t.pkg.GoFiles {
				if r := rs.rel(fn); unread[r] {
					p.files[r], read[r] = true, true
					delete(unread, r)
				}
			}
		}
	}
	for _, p := range passes {
		assign(p)
	}
	select {
	case <-hostDone:
	case <-ctx.Done():
	}
	limit := m.Parallel
	if limit <= 0 {
		limit = 2
	}
	sem := make(chan struct{}, limit)
	cpu := make(chan struct{}, runtime.GOMAXPROCS(0))
	results := make([][]*graph.Fragment, len(passes))
	sums := make([][]*summary, len(passes))
	problems := make([][]protocol.Diagnostic, len(passes))
	stats := make([]PassStat, len(passes))
	var wg sync.WaitGroup
	for i, p := range passes {
		if len(p.files) == 0 {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[i], sums[i], problems[i], stats[i] = m.sourcePass(ctx, mod, p, rd, cpu)
		}()
	}
	wg.Wait()
	var out []*graph.Fragment
	for i, p := range passes {
		if len(p.files) == 0 {
			continue
		}
		out = append(out, results[i]...)
		diags = append(diags, problems[i]...)
		for _, f := range results[i] {
			for _, file := range f.Files {
				delete(remaining, file.Path)
			}
		}
		m.addStat(stats[i])
	}
	return out, slices.Concat(sums...), diags
}

// sourcePass type-checks from source the targets of p that own its files, their dependencies
// from export data when every one has it, else from source without function bodies. Its
// diagnostics are the problems the checker reported in p's files.
func (m *Member) sourcePass(ctx context.Context, mod string, p *otherPass, rd *reads, cpu chan struct{}) ([]*graph.Fragment, []*summary, []protocol.Diagnostic, PassStat) {
	start := time.Now()
	stat := PassStat{Module: relSlash(m.Root, mod), Pass: p.name, List: p.list}
	targets, byPath := p.targets, p.byPath
	rs0 := &runState{root: m.Root}
	envKey := strings.Join(append(append(append(slices.Clone(m.Env), p.env...), p.flags...), p.declared), "\x00")
	type job struct {
		t      target
		ck     string
		key    [32]byte
		export bool // dependencies from export data
		frag   *graph.Fragment
		sum    *summary
		diag   []protocol.Diagnostic
		err    error
	}
	var jobs, need []*job
	for _, t := range targets {
		mine := false
		for _, fn := range t.pkg.GoFiles {
			if p.files[rs0.rel(fn)] {
				mine = true
			}
		}
		if !mine {
			continue
		}
		if !p.source && hasExportData(t.pkg) {
			// As the host pass: the files and the direct imports' export data.
			h := newKey("export", envKey, t.pkg.ID, goVersionOf(t.pkg))
			for _, fn := range t.pkg.GoFiles {
				h.add(fn, rd.digest(fn))
			}
			for _, fn := range asmFiles(t.pkg) {
				h.add(fn, rd.digest(fn))
			}
			paths := make([]string, 0, len(t.pkg.Imports))
			for ip := range t.pkg.Imports {
				paths = append(paths, ip)
			}
			slices.Sort(paths)
			for _, ip := range paths {
				x := t.pkg.Imports[ip]
				s := rd.stat(x.ExportFile)
				h.add(ip, x.ID, x.ExportFile)
				h.addInt(s.Size, s.Mtime, s.Ctime, int64(s.Dev), int64(s.Ino))
			}
			j := &job{t: t, ck: m.cacheKey(p.name, mod, t), key: h.sum(), export: true}
			jobs = append(jobs, j)
			if c := m.lookup(j.ck, j.key); c != nil {
				if f, err := decodeFrag(c.frag); err == nil {
					j.frag, j.sum, j.diag = f, c.sum, c.diags
					stat.Reused++
					continue
				}
			}
			need = append(need, j)
			continue
		}
		h := newKey("source", envKey, t.pkg.ID, goVersionOf(t.pkg))
		for _, fn := range t.pkg.GoFiles {
			h.add(fn, rd.digest(fn))
		}
		for _, fn := range asmFiles(t.pkg) {
			h.add(fn, rd.digest(fn))
		}
		// The dependency closure, by size and modification time.
		var ids []string
		closure := map[string]*packages.Package{}
		var visit func(m map[string]*packages.Package)
		visit = func(m map[string]*packages.Package) {
			for _, ip := range m {
				if closure[ip.ID] == nil {
					closure[ip.ID] = ip
					ids = append(ids, ip.ID)
					visit(ip.Imports)
				}
			}
		}
		visit(t.pkg.Imports)
		slices.Sort(ids)
		for _, id := range ids {
			h.add(id)
			for _, fn := range closure[id].GoFiles {
				s := rd.stat(fn)
				h.add(fn)
				h.addInt(s.Size, s.Mtime, s.Ctime, int64(s.Dev), int64(s.Ino))
			}
		}
		j := &job{t: t, ck: m.cacheKey(p.name, mod, t), key: h.sum()}
		jobs = append(jobs, j)
		if c := m.lookup(j.ck, j.key); c != nil {
			if f, err := decodeFrag(c.frag); err == nil {
				j.frag, j.sum, j.diag = f, c.sum, c.diags
				stat.Reused++
				continue
			}
		}
		need = append(need, j)
	}
	stat.Packages = len(jobs)
	if m.keyed != nil {
		m.keyed()
	}
	if len(need) > 0 {
		sizes := sizesFor(append(slices.Clone(m.Env), p.env...))
		sl := &sourceLoader{rd: rd, sizes: sizes, cpu: cpu, pkgs: map[string]*srcPkg{}}
		ld := newExportLoader(rd.fset)
		for _, j := range need {
			if j.export {
				for _, ip := range j.t.pkg.Imports {
					ld.load(ip)
				}
			}
		}
		var wg sync.WaitGroup
		for _, j := range need {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var cp *checkedPkg
				var diags []protocol.Diagnostic
				if j.export {
					cpu <- struct{}{}
					cp, diags = m.checkExport(j.t, ld, rd, sizes, " "+p.name)
					<-cpu
				} else {
					cp, diags = sl.checkTarget(j.t, m.Root, p.name)
				}
				for _, d := range diags {
					if d.Location != nil && p.files[d.Location.File] {
						j.diag = append(j.diag, d)
					}
				}
				if cp == nil {
					return
				}
				rs := &runState{root: m.Root, byPath: byPath, fset: rd.fset, rd: rd, fieldOwner: map[*types.Var]*types.TypeName{}, scanned: map[*types.Package]bool{}}
				j.frag, j.sum, j.err = rs.emit(cp, true)
			}()
		}
		wg.Wait()
		for _, j := range need {
			if j.err != nil || j.frag == nil {
				continue
			}
			b, err := j.frag.MarshalBinary()
			if err != nil {
				continue
			}
			if rd.unmoved(j.t.pkg) {
				m.store(j.ck, &cached{key: j.key, frag: b, sum: j.sum, diags: j.diag})
			}
			stat.Checked++
		}
	}
	var out []*graph.Fragment
	var sums []*summary
	var diags []protocol.Diagnostic
	for _, j := range jobs {
		diags = append(diags, j.diag...)
		if j.sum != nil {
			sums = append(sums, j.sum)
		}
		if j.frag == nil {
			continue
		}
		if g := Restrict(j.frag, p.files); g != nil {
			out = append(out, g)
			stat.Files += len(g.Files)
		}
	}
	stat.Wall = time.Since(start)
	_ = ctx
	return out, sums, diags, stat
}

// sourceLoader type-checks dependencies from source without function bodies, each once per
// pass, dependencies concurrently (cpu bounds the checks running at once).
type sourceLoader struct {
	rd    *reads
	sizes types.Sizes
	cpu   chan struct{}
	mu    sync.Mutex
	pkgs  map[string]*srcPkg
}

type srcPkg struct {
	once  sync.Once
	types *types.Package
}

func (sl *sourceLoader) load(p *packages.Package) *types.Package {
	if p.PkgPath == "unsafe" {
		return types.Unsafe
	}
	sl.mu.Lock()
	sp := sl.pkgs[p.ID]
	if sp == nil {
		sp = &srcPkg{}
		sl.pkgs[p.ID] = sp
	}
	sl.mu.Unlock()
	sp.once.Do(func() {
		sl.loadImports(p)
		sl.cpu <- struct{}{}
		defer func() { <-sl.cpu }()
		var files []*ast.File
		for _, fn := range p.GoFiles {
			if f, _, _ := sl.rd.parse(fn, false); f != nil {
				files = append(files, f)
			}
		}
		tc := &types.Config{IgnoreFuncBodies: true, FakeImportC: true, Importer: sl.importer(p), Sizes: sl.sizes, GoVersion: goVersionOf(p), Error: func(error) {}}
		sp.types = types.NewPackage(p.PkgPath, p.Name)
		_ = types.NewChecker(tc, sl.rd.fset, sp.types, nil).Files(files)
	})
	return sp.types
}

func (sl *sourceLoader) loadImports(p *packages.Package) {
	var wg sync.WaitGroup
	for _, ip := range p.Imports {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sl.load(ip)
		}()
	}
	wg.Wait()
}

func (sl *sourceLoader) importer(p *packages.Package) types.Importer {
	return importerFunc(func(path string) (*types.Package, error) {
		if path == "unsafe" {
			return types.Unsafe, nil
		}
		ip := p.Imports[path]
		if ip == nil {
			return nil, fmt.Errorf("no metadata for %s", path)
		}
		return sl.load(ip), nil
	})
}

// checkTarget type-checks t with bodies and facts, and returns the problems the checker reported
// in t's files (pass names the build configuration in their key).
func (sl *sourceLoader) checkTarget(t target, root, pass string) (*checkedPkg, []protocol.Diagnostic) {
	sl.loadImports(t.pkg)
	sl.cpu <- struct{}{}
	defer func() { <-sl.cpu }()
	var files []*ast.File
	var srcs [][]byte
	importsC := map[string]bool{}
	for _, fn := range t.pkg.GoFiles {
		if f, src, _ := sl.rd.parse(fn, true); f != nil {
			files = append(files, f)
			srcs = append(srcs, src)
			for _, im := range f.Imports {
				if im.Path.Value == `"C"` {
					importsC[fn] = true
				}
			}
		}
	}
	info := newInfo()
	rs := &runState{root: root}
	key := "go:types:" + t.pkg.PkgPath + " " + pass
	var diags []protocol.Diagnostic
	// cgo does not run for a pass checked from source: import "C" is an opaque package, whose
	// names no Go symbol can be (planPasses).
	tc := &types.Config{FakeImportC: true, Importer: sl.importer(t.pkg), Sizes: sl.sizes, GoVersion: goVersionOf(t.pkg), Error: func(err error) {
		if te, ok := err.(types.Error); ok {
			p := te.Fset.Position(te.Pos)
			if importsC[p.Filename] && cgoBlind(te.Msg) {
				return
			}
			d := warn(te.Msg, &protocol.Location{File: rs.rel(p.Filename), Line: p.Line, Col: p.Column})
			d.Key = key
			diags = append(diags, d)
		}
	}}
	tp := types.NewPackage(t.pkg.PkgPath, t.pkg.Name)
	_ = types.NewChecker(tc, sl.rd.fset, tp, info).Files(files)
	return ownFiles(t, tp, info, files, srcs, sl.rd, root), diags
}

// ---- the interfaces of dependencies ----

// depInterfaces are the summaries, interfaces alone, of every package the targets depend on that
// is not one of them, the standard library included: a library may check a value against one of
// its interfaces only at run time (encoding/json's Marshaler, fmt's Stringer), so a type
// satisfying one is related to it though the type's package imports none of the interface's.
// An exported interface is read from export data, one its code keeps to itself (errors.Is's
// interface{ Is(error) bool }) from its sources (hiddenInterfaces): export data keeps those only
// where the compiler needed them. Internal packages count: a library names its own under another
// name (yaml.Unmarshaler is an alias of one), or hands a value on to one that asks.
// Each package's are kept by its export data's identity and read again only when that changes;
// a pass that type-checks has loaded its targets' dependency closures already (ld; nil when it
// type-checked none).
func (m *Member) depInterfaces(mod, envKey string, targets []target, byPath map[string]*packages.Package, rd *reads, ld *exportLoader) []*summary {
	own := map[string]bool{}
	for _, t := range targets {
		own[t.pkg.PkgPath] = true
	}
	paths := make([]string, 0, len(byPath))
	for p := range byPath {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	type job struct {
		p   *packages.Package
		ck  string
		key [32]byte
		tp  *types.Package
		c   *cached
	}
	var jobs, need []*job
	for _, path := range paths {
		p := byPath[path]
		if own[path] || path == "unsafe" || p.ExportFile == "" || isTestMain(p) {
			continue
		}
		// What the symbols are named by (modulePrefix): the module, its version and its replacement.
		h := newKey("deps", envKey, p.ID, p.ExportFile)
		if mo := p.Module; mo != nil {
			h.add(mo.Path, mo.Version, strconv.FormatBool(mo.Main))
			if r := mo.Replace; r != nil {
				h.add(r.Path, r.Version)
			}
		}
		st := rd.stat(p.ExportFile)
		h.addInt(st.Size, st.Mtime, st.Ctime, int64(st.Dev), int64(st.Ino))
		j := &job{p: p, ck: "deps\x00" + mod + "\x00" + p.ID, key: h.sum()}
		if j.c = m.lookup(j.ck, j.key); j.c == nil {
			if ld == nil {
				ld = newExportLoader(rd.fset)
			}
			tp, err := ld.get(p)
			if err != nil {
				continue // read again next time
			}
			j.tp = tp
			need = append(need, j)
		}
		jobs = append(jobs, j)
	}
	parallel(context.Background(), len(need), func(i int) {
		j := need[i]
		rs := &runState{root: m.Root, byPath: byPath, fset: rd.fset, rd: rd}
		j.c = &cached{key: j.key}
		is := append(scopeInterfaces(rs, j.tp, true), hiddenInterfaces(rs, j.p, j.tp, writtenInterfaces)...)
		var ts []typeSum
		if rs.workspace(j.p.PkgPath) {
			ts = typesOf(rs, j.tp, func(o types.Object) (string, graph.Span, bool) { return "", graph.Span{}, o.Pkg() == j.tp })
		}
		if len(is)+len(ts) > 0 {
			j.c.sum = &summary{pkg: j.p.PkgPath, types: ts, ifaces: is}
		}
		m.store(j.ck, j.c)
	})
	var out []*summary
	for _, j := range jobs {
		if j.c.sum != nil {
			out = append(out, j.c.sum)
		}
	}
	return out
}

// reached are the packages p depends on, itself among them.
func reached(p *packages.Package) map[string]bool {
	out := map[string]bool{}
	var walk func(p *packages.Package)
	walk = func(p *packages.Package) {
		if p == nil || out[p.PkgPath] {
			return
		}
		out[p.PkgPath] = true
		for _, i := range p.Imports {
			walk(i)
		}
	}
	walk(p)
	return out
}

// asksForMethod reports whether src writes an interface that is not empty.
func asksForMethod(src []byte) bool {
	word := []byte("interface")
	for {
		i := bytes.Index(src, word)
		if i < 0 {
			return false
		}
		src = src[i+len(word):]
		rest, ok := bytes.CutPrefix(bytes.TrimLeft(src, " \t"), []byte("{"))
		if rest = bytes.TrimLeft(rest, " \t\r\n"); ok && len(rest) > 0 && rest[0] != '}' {
			return true
		}
	}
}

// writtenInterfaces is a dependency's file parsed, nil when it writes no interface that asks for
// anything: most do not, and are only read.
func writtenInterfaces(path string) *ast.File {
	src, err := os.ReadFile(path)
	if err != nil || !asksForMethod(src) {
		return nil
	}
	f, _ := parser.ParseFile(token.NewFileSet(), path, src, parser.SkipObjectResolution)
	return f
}

// ---- helpers shared with the Go pack ----

// ModuleOf is the module directory holding the package directory pkg: the nearest directory at
// or above it, up to and including the member directory dir, with a go.mod (the member itself
// when none is nearer). ok is false outside dir (mod "") and for directories the go command
// passes over in ./... (testdata outside a nested module, names starting with "_" or "."; mod is
// then the module around them): it compiles a package there only where another imports it. hasMod
// memoizes go.mod lookups.
func ModuleOf(dir, pkg string, hasMod map[string]bool) (string, bool) {
	rel, ok := osfile.Below(dir, pkg)
	if !ok {
		return "", false
	}
	if rel == "." {
		return dir, true
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	mod := dir
	ignored := false
	for i := range parts {
		sub := filepath.Join(dir, filepath.Join(parts[:i+1]...))
		has, ok := hasMod[sub]
		if !ok {
			_, err := os.Stat(filepath.Join(sub, "go.mod"))
			has = err == nil
			hasMod[sub] = has
		}
		if has {
			mod, ignored = sub, false // a nested module starts afresh
			continue
		}
		ignored = ignored || skippedDir(parts[i])
	}
	return mod, !ignored
}

// skippedDir reports whether ./... passes over a directory of this name.
func skippedDir(name string) bool {
	return name == "testdata" || strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".")
}

// SkippedBelow reports whether dir is below root in a directory ./... passes over, and in no
// vendor directory. A package there is an ordinary one to whatever imports it.
func SkippedBelow(root, dir string) bool {
	rel, ok := osfile.Below(root, dir)
	if !ok || rel == "." {
		return false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	return slices.ContainsFunc(parts, skippedDir) && !slices.Contains(parts, "vendor")
}

// NeverBuilt is the exact-tier fragment of Go files the go command never builds (under testdata
// or a directory starting with "_" or ".", with nothing importing them): the files with their
// digests and no facts. It is the toolchain's statement that no use can be in them, so an answer
// may count them as read; their syntactic facts (declarations included) stay in the graph, since
// an exact fragment without facts supersedes nothing. nil when there are none.
func NeverBuilt(root string, files []string) *graph.Fragment {
	if len(files) == 0 {
		return nil
	}
	files = slices.Clone(files)
	slices.Sort(files)
	f := &graph.Fragment{Unit: "go:never-built", Tier: graph.Exact, Extractor: Name, Version: Version}
	for _, p := range files {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil {
			continue
		}
		f.Files = append(f.Files, graph.File{Path: p, Digest: graph.Digest(b), Kind: "code"})
	}
	if len(f.Files) == 0 {
		return nil
	}
	return f
}

// packagePatterns are the "./dir" patterns of the packages holding files, relative to mod.
func packagePatterns(mod, root string, files map[string]bool) []string {
	set := map[string]bool{}
	for f := range files {
		rel, err := filepath.Rel(mod, filepath.Join(root, filepath.FromSlash(filepath.Dir(f))))
		if err != nil {
			continue
		}
		set["./"+filepath.ToSlash(rel)] = true
	}
	out := make([]string, 0, len(set))
	for d := range set {
		out = append(out, d)
	}
	slices.Sort(out)
	return out
}

// knownConstraint are build-constraint words a tags pass does not set: platforms (other passes
// cover them), cgo and the go version tags.
var knownConstraint = map[string]bool{"cgo": true, "unix": true, "ignore": true, "gc": true, "gccgo": true,
	"linux": true, "darwin": true, "windows": true, "freebsd": true, "netbsd": true, "openbsd": true, "dragonfly": true,
	"solaris": true, "illumos": true, "aix": true, "android": true, "ios": true, "plan9": true, "js": true, "wasip1": true,
	"amd64": true, "arm64": true, "386": true, "arm": true, "wasm": true, "riscv64": true, "ppc64le": true, "s390x": true}

// BuildTags are the custom tags (race, integration, …) named by the //go:build lines of files.
func BuildTags(root string, files map[string]bool) []string {
	set := map[string]bool{}
	for f := range files {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f)))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "//") {
				break // constraints come before the package clause
			}
			expr, ok := strings.CutPrefix(line, "//go:build ")
			if !ok {
				continue
			}
			for _, w := range strings.FieldsFunc(expr, func(r rune) bool { return strings.ContainsRune(" !&|()", r) }) {
				if !knownConstraint[w] && !strings.HasPrefix(w, "go1.") {
					set[w] = true
				}
			}
		}
	}
	out := make([]string, 0, len(set))
	for t := range set {
		out = append(out, t)
	}
	slices.Sort(out)
	return out
}

func relSlash(root, p string) string {
	if r, err := filepath.Rel(root, p); err == nil {
		return filepath.ToSlash(r)
	}
	return p
}

// Restrict keeps only the facts of f on files in keep, renumbering file indices; nil when no
// file is kept.
func Restrict(f *graph.Fragment, keep map[string]bool) *graph.Fragment {
	idx := map[int]int{}
	g := &graph.Fragment{Unit: f.Unit, Tier: f.Tier, Extractor: f.Extractor, Version: f.Version}
	for i, file := range f.Files {
		if keep[file.Path] {
			idx[i] = len(g.Files)
			g.Files = append(g.Files, file)
		}
	}
	if len(g.Files) == 0 {
		return nil
	}
	if len(g.Files) == len(f.Files) {
		return f
	}
	for _, d := range f.Decls {
		if j, ok := idx[d.File]; ok {
			d.File = j
			g.Decls = append(g.Decls, d)
		}
	}
	for _, r := range f.Refs {
		if j, ok := idx[r.File]; ok {
			r.File = j
			g.Refs = append(g.Refs, r)
		}
	}
	for _, mn := range f.Mentions {
		if j, ok := idx[mn.File]; ok {
			mn.File = j
			g.Mentions = append(g.Mentions, mn)
		}
	}
	for _, a := range f.Anchors {
		if j, ok := idx[a.File]; ok {
			a.File = j
			g.Anchors = append(g.Anchors, a)
		}
	}
	return g
}

// listFailure is the error of a go list that read nothing: the errors of root packages that have
// no files; nil when there are none.
func listFailure(roots []*packages.Package) error {
	var msgs []string
	for _, p := range roots {
		if len(p.GoFiles)+len(p.CompiledGoFiles) > 0 {
			continue
		}
		for _, e := range p.Errors {
			if !slices.Contains(msgs, e.Msg) {
				msgs = append(msgs, e.Msg)
			}
		}
	}
	if len(msgs) == 0 {
		return nil
	}
	return fmt.Errorf("go list: %s", strings.Join(msgs, "; "))
}
