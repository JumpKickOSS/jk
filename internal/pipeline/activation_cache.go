package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// ActivationCache is the per-workspace cached shell activation written under
// <home>/activation/<ws-key>.json. The daemon updates it when computing activation and bumps the
// epoch when toolchains are installed or uninstalled; jk hook-env reads it directly on every
// prompt without talking to the daemon while its stamps, epoch and referenced homes remain valid.
type ActivationCache struct {
	Root    string                     `json:"root"`
	Epoch   int64                      `json:"epoch"`
	Stamps  []ActivationStamp          `json:"stamps,omitempty"`
	Default ActivationEntry            `json:"default"`
	Members map[string]ActivationEntry `json:"members,omitempty"`
}

// ActivationStamp records one manifest, lock or native claim file whose change invalidates the
// cached activation.
type ActivationStamp struct {
	Path    string `json:"path"`
	Missing bool   `json:"missing,omitempty"`
	Size    int64  `json:"size,omitempty"`
	ModUnix int64  `json:"modUnix,omitempty"`
}

// ActivationEntry is the shell activation for one view of a workspace (its root or a member),
// plus every toolchain home it references so hook-env can verify none were deleted.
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

// ReadActivationEpoch returns the monotonic epoch bumped whenever managed toolchains change.
func ReadActivationEpoch(home string) int64 {
	b, err := os.ReadFile(activationEpochPath(home))
	if err != nil {
		return 0
	}
	v, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return v
}

// BumpActivationEpoch advances <home>/activation/epoch so cached workspace activations refresh
// on the next prompt after a toolchain install or uninstall.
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

// ReadCachedActivation looks up a fresh cached activation for dir under home without dialing a
// daemon or loading pack descriptors. It walks upward from dir to find the nearest cached
// workspace root, checks epoch, manifest/lock stamps, and that every referenced toolchain home and
// PATH directory still exists.
func ReadCachedActivation(home, dir string) (*protocol.ToolchainEnv, bool) {
	if home == "" || dir == "" {
		return nil, false
	}
	realDir := osfile.RealPath(dir)
	for d := realDir; ; {
		b, err := os.ReadFile(activationCachePath(home, d))
		if err == nil {
			var c ActivationCache
			if json.Unmarshal(b, &c) != nil || osfile.RealPath(c.Root) != d {
				return nil, false
			}
			if c.Epoch != ReadActivationEpoch(home) {
				return nil, false
			}
			if !stampsValid(c.Stamps) {
				return nil, false
			}
			entry := pickCachedEntry(&c, realDir)
			if !entryDirsExist(entry) {
				return nil, false
			}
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

func stampsValid(stamps []ActivationStamp) bool {
	for _, s := range stamps {
		fi, err := os.Stat(s.Path)
		if s.Missing {
			if err == nil || !os.IsNotExist(err) {
				return false
			}
			continue
		}
		if err != nil || fi.Size() != s.Size || fi.ModTime().UnixNano() != s.ModUnix {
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
	for _, p := range e.PathDirs() {
		if !dirExists(p) {
			return false
		}
	}
	return true
}

// PathDirs returns the PATH directories in e.Env.
func (e ActivationEntry) PathDirs() []string { return e.Env.Path }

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

func collectActivationStamps(w *workspace.Workspace) []ActivationStamp {
	seen := map[string]bool{}
	var paths []string
	add := func(p string) {
		p = filepath.Clean(p)
		if !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	add(filepath.Join(w.Root, workspace.ManifestName))
	add(filepath.Join(w.Root, workspace.LockName))
	for _, m := range w.Members() {
		add(filepath.Join(m.Dir, workspace.ManifestName))
		for _, n := range m.Native {
			add(filepath.Join(m.Dir, n.File))
		}
	}
	sort.Strings(paths)
	stamps := make([]ActivationStamp, 0, len(paths))
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			if os.IsNotExist(err) {
				stamps = append(stamps, ActivationStamp{Path: p, Missing: true})
			}
			continue
		}
		stamps = append(stamps, ActivationStamp{Path: p, Size: fi.Size(), ModUnix: fi.ModTime().UnixNano()})
	}
	return stamps
}

// computeAndCacheActivation computes the shell activation for dir in workspace w using tools (with
// offline selection, lock pins, feature activations and supplemental features), writes the full
// workspace's cache file under home, and returns the activation and notes for dir.
func computeAndCacheActivation(ctx context.Context, home string, tools *toolchain.Service, w *workspace.Workspace, dir string, pins []workspace.ToolchainPin, hints toolchain.Hints) (*protocol.ToolchainEnv, []string) {
	b := &binder{pins: pins}
	type selKey struct {
		kind, req, pinID string
	}
	type selVal struct {
		inst     *toolchain.Installed
		env      toolchain.Env
		supHomes []string
	}
	memo := map[selKey]selVal{}
	lookup := func(kind, req string, pin *toolchain.Pin) selVal {
		pid := ""
		if pin != nil {
			pid = pin.Identity
		}
		k := selKey{kind: kind, req: req, pinID: pid}
		if v, ok := memo[k]; ok {
			return v
		}
		sel, err := tools.Select(ctx, toolchain.Request{Kind: kind, Requirement: req, Offline: true, Pin: pin, Hints: hints})
		if err != nil || sel.Installed == nil {
			memo[k] = selVal{}
			return selVal{}
		}
		base := tools.Activation(*sel.Installed)
		sup, supHomes := tools.SupplementActivation(ctx, *sel.Installed, req, hints)
		v := selVal{
			inst:     sel.Installed,
			env:      toolchain.MergeEnv(base, sup),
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
				v := lookup(t.Kind, t.Request, b.pinFor(t.Kind, m.ID))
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

	here := w.MemberAt(osfile.RealPath(dir))
	cache := ActivationCache{
		Root:    osfile.RealPath(w.Root),
		Epoch:   ReadActivationEpoch(home),
		Stamps:  collectActivationStamps(w),
		Members: map[string]ActivationEntry{},
	}
	var wantEntry ActivationEntry
	var wantNotes []string
	wantEntry, wantNotes = evalFor(here)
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
	if home != "" {
		if data, err := json.Marshal(cache); err == nil {
			_ = transport.WriteOwnerOnly(activationCachePath(home, w.Root), append(data, '\n'))
		}
	}
	env := wantEntry.Env
	return &env, wantNotes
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
	if l, err := readLockCached(filepath.Join(loc.Root, workspace.LockName)); err == nil && l != nil {
		pins = l.Toolchains
	}
	hints := toolchain.Hints(environMap(environ))
	return computeAndCacheActivation(ctx, home, tools, w, realDir, pins, hints)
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
