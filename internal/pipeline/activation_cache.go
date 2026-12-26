package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// ActivationCache is a workspace's shell activation, kept in <home>/activation/<root key>.json for
// jk hook-env to answer a prompt without a daemon or the packs' descriptors. It answers while
// everything the computation read is as it was: the epoch (bumped when jk installs or removes a
// toolchain), the jk executable that wrote it, the workspace's files and listed directories, the
// directories toolchain discovery and the packs are found in, the asker's home variables, the
// marker files on the way up from the directory asked about, and every toolchain home it names.
type ActivationCache struct {
	Root   string            `json:"root"`
	Epoch  int64             `json:"epoch"`
	Binary ActivationStamp   `json:"binary"`
	Stamps []ActivationStamp `json:"stamps,omitempty"`
	// Hints are the asker's values of the variables toolchain discovery reads ("" when unset).
	Hints map[string]string `json:"hints,omitempty"`
	// Climb is the names a workspace's search looks for in each directory (workspace.ClimbNames).
	Climb []string `json:"climb,omitempty"`
	// Seen is every file of those names found above a directory this workspace answered for:
	// a directory with a file of them that is not here may be a workspace of its own.
	Seen    []ActivationStamp          `json:"seen,omitempty"`
	Default ActivationEntry            `json:"default"`
	Members map[string]ActivationEntry `json:"members,omitempty"`
}

// ActivationStamp is a file's or directory's size and modification time, or its absence.
type ActivationStamp struct {
	Path    string `json:"path"`
	Missing bool   `json:"missing,omitempty"`
	Size    int64  `json:"size,omitempty"`
	ModUnix int64  `json:"modUnix,omitempty"`
}

// ActivationEntry is the shell activation for one view of a workspace (its root or a member),
// and every toolchain home it names, which must still exist for it to answer.
type ActivationEntry struct {
	Env   protocol.ToolchainEnv `json:"env"`
	Homes []string              `json:"homes,omitempty"`
}

func activationDir(home string) string { return filepath.Join(home, "activation") }

func activationEpochPath(home string) string { return filepath.Join(activationDir(home), "epoch") }

func activationCachePath(home, root string) string {
	sum := sha256.Sum256([]byte(osfile.RealPath(root)))
	return filepath.Join(activationDir(home), hex.EncodeToString(sum[:12])+".json")
}

// ReadActivationEpoch is the epoch BumpActivationEpoch moves.
func ReadActivationEpoch(home string) int64 {
	b, err := os.ReadFile(activationEpochPath(home))
	if err != nil {
		return 0
	}
	v, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return v
}

// BumpActivationEpoch moves <home>/activation/epoch, so no cached activation answers the next
// prompt: jk installed or removed a toolchain.
func BumpActivationEpoch(home string) {
	if home == "" {
		return
	}
	next := time.Now().UnixNano()
	if cur := ReadActivationEpoch(home); next <= cur {
		next = cur + 1
	}
	_ = transport.WriteOwnerOnly(activationEpochPath(home), []byte(strconv.FormatInt(next, 10)+"\n"))
}

// ExecutableStamp is the running jk executable's stamp, which a cache it writes carries: a cache
// another build of jk wrote is not this one's answer.
func ExecutableStamp() ActivationStamp { return selfStamp() }

var selfStamp = sync.OnceValue(func() ActivationStamp {
	exe, err := os.Executable()
	if err != nil {
		return ActivationStamp{Missing: true}
	}
	return stampOf(exe)
})

// ReadCachedActivation is the cached activation for dir under home, for an asker whose environment
// is environ, without a daemon or the packs' descriptors: the nearest cache file at or above dir,
// when it is still valid (ActivationCache) for dir.
func ReadCachedActivation(home, dir string, environ []string) (*protocol.ToolchainEnv, bool) {
	if home == "" || dir == "" {
		return nil, false
	}
	realDir := osfile.RealPath(dir)
	for d := realDir; ; {
		if c, ok := readActivationCache(home, d); ok {
			if !c.valid(home, envLookupFunc(environ)) || !c.seenAll(realDir) {
				return nil, false
			}
			entry := pickCachedEntry(c, realDir)
			if !entryDirsExist(entry) {
				return nil, false
			}
			// A shell runs from these homes: a use of the store's installs among them, stamped at
			// most once a day (a stat each otherwise), or the age rule would take a toolchain only
			// shells use.
			toolchain.TouchHomes(filepath.Join(home, "toolchains"), entry.Homes, time.Now())
			env := entry.Env
			return &env, true
		}
		up := filepath.Dir(d)
		if up == d {
			return nil, false
		}
		d = up
	}
}

// readActivationCache reads root's cache file; false when there is none or it is not root's.
func readActivationCache(home, root string) (*ActivationCache, bool) {
	b, err := os.ReadFile(activationCachePath(home, root))
	if err != nil {
		return nil, false
	}
	var c ActivationCache
	if json.Unmarshal(b, &c) != nil || osfile.RealPath(c.Root) != root {
		return nil, false
	}
	return &c, true
}

// valid reports whether nothing c was computed from has moved, for an asker whose environment
// lookup gives.
func (c *ActivationCache) valid(home string, lookup func(string) (string, bool)) bool {
	if c.Epoch != ReadActivationEpoch(home) || c.Binary != selfStamp() {
		return false
	}
	for k, v := range c.Hints {
		if got, _ := lookup(k); got != v {
			return false
		}
	}
	return stampsValid(c.Stamps)
}

// seenAll reports whether every file of the climb's names above dir (to the file system's root)
// is one c has seen, as it was: no directory on the way may be a workspace c does not know of.
func (c *ActivationCache) seenAll(dir string) bool {
	seen := make(map[string]ActivationStamp, len(c.Seen))
	for _, s := range c.Seen {
		seen[s.Path] = s
	}
	for d := dir; ; {
		for _, f := range workspace.ClimbFiles(d, c.Climb) {
			if s, ok := seen[f]; !ok || stampOf(f) != s {
				return false
			}
		}
		up := filepath.Dir(d)
		if up == d {
			return true
		}
		d = up
	}
}

// climbSeen stamps every file of names at and above dir, and in the directories of members, which
// are the workspace's whatever files of names they hold.
func climbSeen(dir string, names []string, members []*workspace.Member) []ActivationStamp {
	var out []ActivationStamp
	have := map[string]bool{}
	add := func(d string) {
		for _, f := range workspace.ClimbFiles(d, names) {
			if !have[f] {
				have[f] = true
				out = append(out, stampOf(f))
			}
		}
	}
	for _, m := range members {
		add(osfile.RealPath(m.Dir))
	}
	for d := dir; ; {
		add(d)
		up := filepath.Dir(d)
		if up == d {
			return out
		}
		d = up
	}
}

func stampOf(p string) ActivationStamp {
	fi, err := os.Stat(p)
	if err != nil {
		return ActivationStamp{Path: p, Missing: true}
	}
	return ActivationStamp{Path: p, Size: fi.Size(), ModUnix: fi.ModTime().UnixNano()}
}

func stampsValid(stamps []ActivationStamp) bool {
	for _, s := range stamps {
		if stampOf(s.Path) != s {
			return false
		}
	}
	return true
}

func entryDirsExist(e ActivationEntry) bool {
	for _, h := range e.Homes {
		if !dirExists(h) {
			return false
		}
	}
	for _, p := range e.Env.Path {
		if !dirExists(p) {
			return false
		}
	}
	return true
}

func pickCachedEntry(c *ActivationCache, realDir string) ActivationEntry {
	rel, err := filepath.Rel(osfile.RealPath(c.Root), realDir)
	if err != nil {
		return c.Default
	}
	rel = filepath.ToSlash(rel)
	bestID := ""
	var best ActivationEntry
	found := false
	for id, entry := range c.Members {
		matches := id == "." || rel == id || strings.HasPrefix(rel, id+"/")
		if !matches {
			continue
		}
		if !found || (bestID == "." && id != ".") || (id != "." && len(id) > len(bestID)) {
			bestID, best, found = id, entry, true
		}
	}
	if found {
		return best
	}
	return c.Default
}

// activationStamps stamps what the activation of w read besides its toolchains' homes: the
// workspace's files and listed directories, the directories toolchain discovery lists for the
// kinds asked for, and the directories the packs are found in.
func activationStamps(w *workspace.Workspace, tools *toolchain.Service, kinds, packDirs []string) []ActivationStamp {
	var paths []string
	if fp := w.Fingerprint(); fp != nil {
		files, dirs := fp.Paths()
		paths = append(append(paths, files...), dirs...)
	} else {
		paths = append(paths, filepath.Join(w.Root, workspace.ManifestName), filepath.Join(w.Root, workspace.LockName))
	}
	for _, k := range kinds {
		paths = append(paths, tools.DiscoveryDirs(k)...)
	}
	paths = append(paths, packDirs...)
	for i, p := range paths {
		paths[i] = filepath.Clean(p)
	}
	sort.Strings(paths)
	paths = slices.Compact(paths)
	stamps := make([]ActivationStamp, len(paths))
	for i, p := range paths {
		stamps[i] = stampOf(p)
	}
	return stamps
}

// activationInput is what computing a workspace's activation needs besides the workspace.
type activationInput struct {
	home  string
	tools *toolchain.Service
	pins  []workspace.ToolchainPin
	hints toolchain.Hints
	// climb is the names the workspace's search looks for (workspace.ClimbNames of the claims).
	climb []string
	// packDirs are the directories the packs were found in.
	packDirs []string
}

// featureAsks are, by kind, the requests member's manifest makes for a feature of a toolchain
// (ToolchainFeature.Table), by feature.
func featureAsks(tools *toolchain.Service, m *workspace.Member) map[string]map[string]string {
	if m.Manifest == nil {
		return nil
	}
	out := map[string]map[string]string{}
	for _, t := range m.Toolchains {
		d, ok := tools.Descriptor(t.Kind)
		if !ok || out[t.Kind] != nil {
			continue
		}
		for _, f := range d.Inspect.Features {
			if f.Table == "" {
				continue
			}
			var at any = map[string]any(m.Manifest.PackTables(t.Pack))
			for _, k := range append([]string{t.Pack}, strings.Split(f.Table, ".")...) {
				tab, _ := at.(map[string]any)
				at = tab[k]
			}
			tab, ok := at.(map[string]any)
			if !ok {
				continue
			}
			vendor, _ := tab["vendor"].(string)
			version, _ := tab["version"].(string)
			required, _ := tab["required"].(bool)
			if req := d.TableRequest(vendor, version, required); req != "" {
				if out[t.Kind] == nil {
					out[t.Kind] = map[string]string{}
				}
				out[t.Kind][f.Name] = req
			}
		}
	}
	return out
}

// computeAndCacheActivation is the shell activation for dir in workspace w, and its notes: for
// each toolchain request of w's members (the member holding dir first), the install selected
// without downloading (the lock's pin honoured), activated with its features and supplements. It
// writes w's cache file under in.home with the activation of every member.
func computeAndCacheActivation(ctx context.Context, in activationInput, w *workspace.Workspace, dir string) (*protocol.ToolchainEnv, []string) {
	tools, hints := in.tools, in.hints
	b := &binder{pins: in.pins}
	type selKey struct {
		kind, req, pinID, asks string
	}
	type selVal struct {
		inst     *toolchain.Installed
		env      toolchain.Env
		supHomes []string
	}
	memo := map[selKey]selVal{}
	lookup := func(kind, req string, pin *toolchain.Pin, asks map[string]string) selVal {
		pid := ""
		if pin != nil {
			pid = pin.Identity
		}
		k := selKey{kind: kind, req: req, pinID: pid, asks: fmt.Sprint(asks)}
		if v, ok := memo[k]; ok {
			return v
		}
		sel, err := tools.Select(ctx, toolchain.Request{Kind: kind, Requirement: req, Offline: true, Pin: pin, Hints: hints})
		if err != nil || sel.Installed == nil {
			memo[k] = selVal{}
			return selVal{}
		}
		tools.Touch(*sel.Installed) // a shell runs from it: a use, as a build's
		base := tools.Activation(*sel.Installed)
		sup, supHomes := tools.SupplementActivation(ctx, *sel.Installed, req, asks, hints)
		env := toolchain.MergeEnv(base, sup)
		maps.Copy(env.Set, sup.Set) // a supplement the project asked for is before the install's own
		v := selVal{
			inst:     sel.Installed,
			env:      env,
			supHomes: supHomes,
		}
		memo[k] = v
		return v
	}

	allMembers := w.Members()
	evalFor := func(here string) (ActivationEntry, []string) {
		members := slices.Clone(allMembers)
		slices.SortStableFunc(members, func(a, c *workspace.Member) int {
			switch {
			case a.ID == here && c.ID != here:
				return -1
			case c.ID == here && a.ID != here:
				return 1
			}
			return 0
		})
		asks := map[string]map[string]string{} // kind -> feature -> request
		for _, m := range members {
			for kind, fs := range featureAsks(tools, m) {
				if asks[kind] == nil {
					asks[kind] = fs
				}
			}
		}
		var envs []toolchain.Env
		var homes []string
		var notes []string
		out := protocol.ToolchainEnv{}
		seen := map[string]bool{}
		for _, m := range members {
			for _, t := range m.Toolchains {
				if _, ok := tools.Descriptor(t.Kind); !ok {
					continue
				}
				key := t.Kind + "\x00" + t.Request
				if seen[key] {
					continue
				}
				seen[key] = true
				v := lookup(t.Kind, t.Request, b.pinFor(t.Kind, m.ID), asks[t.Kind])
				if v.inst == nil {
					notes = append(notes, fmt.Sprintf("no installed %s satisfies %s (member %s): jk toolchain install %s %s", t.Kind, t.Request, m.ID, t.Kind, t.Request))
					continue
				}
				envs = append(envs, v.env)
				if !slices.Contains(homes, v.inst.Home) {
					homes = append(homes, v.inst.Home)
				}
				for _, sh := range v.supHomes {
					if !slices.Contains(homes, sh) {
						homes = append(homes, sh)
					}
				}
				if !slices.Contains(out.Toolchains, v.inst.Token()) {
					out.Toolchains = append(out.Toolchains, v.inst.Token())
				}
			}
		}
		merged := toolchain.MergeEnv(envs...)
		out.Path, out.Set, out.Unset = merged.PathPrepend, merged.Set, merged.Unset
		return ActivationEntry{Env: out, Homes: homes}, notes
	}

	realDir := osfile.RealPath(dir)
	here := w.MemberAt(realDir)
	var kinds []string
	hintVals := map[string]string{}
	for _, m := range allMembers {
		for _, t := range m.Toolchains {
			d, ok := tools.Descriptor(t.Kind)
			if !ok || slices.Contains(kinds, t.Kind) {
				continue
			}
			kinds = append(kinds, t.Kind)
			for _, v := range d.Discover.Env {
				hintVals[v] = hints.Get(v)
			}
		}
	}
	cache := ActivationCache{
		Root:    osfile.RealPath(w.Root),
		Epoch:   ReadActivationEpoch(in.home),
		Binary:  selfStamp(),
		Stamps:  activationStamps(w, tools, kinds, in.packDirs),
		Hints:   hintVals,
		Climb:   in.climb,
		Seen:    climbSeen(realDir, in.climb, allMembers),
		Members: map[string]ActivationEntry{},
	}
	wantEntry, wantNotes := evalFor(here)
	if here == "" {
		cache.Default = wantEntry
	} else {
		cache.Default, _ = evalFor("")
	}
	for _, m := range allMembers {
		if m.ID == here {
			cache.Members[m.ID] = wantEntry
		} else {
			cache.Members[m.ID], _ = evalFor(m.ID)
		}
	}
	if in.home != "" {
		writeActivationCache(in.home, &cache, realDir)
	}
	env := wantEntry.Env
	return &env, wantNotes
}

// writeActivationCache writes c, keeping what the root's earlier cache had seen when nothing else
// of it moved (another directory of the same workspace was asked about), and removes the cache of
// any directory between dir and the root: it is no workspace now, and would shadow this one.
func writeActivationCache(home string, c *ActivationCache, dir string) {
	if old, ok := readActivationCache(home, c.Root); ok && old.valid(home, func(k string) (string, bool) { v, ok := c.Hints[k]; return v, ok }) &&
		slices.Equal(old.Climb, c.Climb) && slices.Equal(old.Stamps, c.Stamps) {
		have := map[string]bool{}
		for _, s := range c.Seen {
			have[s.Path] = true
		}
		for _, s := range old.Seen {
			if !have[s.Path] && stampOf(s.Path) == s {
				c.Seen = append(c.Seen, s)
			}
		}
	}
	for d := dir; d != c.Root && osfile.Holds(c.Root, d); d = filepath.Dir(d) {
		_ = os.Remove(activationCachePath(home, d))
	}
	if data, err := json.Marshal(c); err == nil {
		_ = transport.WriteOwnerOnly(activationCachePath(home, c.Root), append(data, '\n'))
	}
}

// OfflineActivation computes the shell activation for dir in-process without starting a daemon or
// any pack host, writes the workspace's activation cache under home, and returns the result.
// Returns nil when dir is not inside any workspace.
func OfflineActivation(ctx context.Context, home, dir string, environ []string, inProcess []InProcessPack) (*protocol.ToolchainEnv, []string) {
	if home == "" || dir == "" {
		return nil, nil
	}
	lookupEnv := envLookupFunc(environ)
	getenv := func(k string) string { v, _ := lookupEnv(k); return v }
	descs := offlineDescriptors(home, inProcess, getenv)
	claims, err := workspace.ClaimsFromDescriptors(nil, descs...)
	if err != nil {
		return nil, nil
	}
	realDir := osfile.RealPath(dir)
	w, loc, err := workspace.Open(realDir, workspace.LocateOptions{
		Load:     workspace.LoadOptions{Claims: claims},
		Ceilings: workspace.Ceilings(getenv("JK_CEILING_DIRECTORIES")),
		Home:     getenv(transport.UserHomeVar()),
	})
	if err != nil || w == nil || loc.Root == "" {
		return nil, nil
	}
	homeDir := getenv("HOME")
	if filepath.Separator == '\\' {
		if up := getenv("USERPROFILE"); up != "" {
			homeDir = up
		}
	}
	tools, err := toolchain.New(toolchain.Config{
		Root:    filepath.Join(home, "toolchains"),
		Getenv:  getenv,
		HomeDir: homeDir,
	})
	if err != nil {
		return nil, nil
	}
	for _, desc := range descs {
		for _, k := range desc.Toolchains {
			_ = tools.Register(toolchain.Descriptor(k))
		}
	}
	var pins []workspace.ToolchainPin
	if l, _, err := readLockAsJob(filepath.Join(loc.Root, workspace.LockName)); err == nil && l != nil {
		pins = l.Toolchains
	}
	in := activationInput{home: home, tools: tools, pins: pins, hints: toolchain.Hints(environMap(environ)),
		climb: workspace.ClimbNames(claims), packDirs: PackDirs(home, getenv)}
	return computeAndCacheActivation(ctx, in, w, realDir)
}

func offlineDescriptors(home string, inProcess []InProcessPack, getenv func(string) string) []protocol.Descriptor {
	var descs []protocol.Descriptor
	builtin := map[string]bool{}
	for _, ip := range inProcess {
		builtin[ip.Descriptor.Pack] = true
		descs = append(descs, ip.Descriptor)
	}
	seen := map[string]bool{}
	for _, dir := range PackDirs(home, getenv) {
		ds, _ := pack.LoadDir(dir)
		for _, d := range ds {
			if builtin[d.Pack] || seen[d.Pack] || d.Static == nil {
				continue
			}
			seen[d.Pack] = true
			descs = append(descs, *d.Static)
		}
	}
	return descs
}

func envLookupFunc(environ []string) func(string) (string, bool) {
	m := environMap(environ)
	return func(k string) (string, bool) {
		if v, ok := m[k]; ok {
			return v, true
		}
		if filepath.Separator == '\\' {
			for ek, ev := range m {
				if strings.EqualFold(ek, k) {
					return ev, true
				}
			}
		}
		return "", false
	}
}

func environMap(environ []string) map[string]string {
	m := make(map[string]string, len(environ))
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return m
}
