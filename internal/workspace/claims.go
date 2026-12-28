package workspace

import (
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/protocol"
)

// Native file roles, as protocol.NativeFile spells them.
const (
	RoleTruth  = "truth"  // the native manifest is authoritative (intercept)
	RoleLock   = "lock"   // a native lock file
	RoleImport = "import" // jk import can translate it
	RoleMarker = "marker" // its presence makes a directory a member of the pack
	// RoleBuild is another build tool's build file (a pom.xml) that a delegate-depth pack drives
	// unmodified: it makes a directory with no jk.toml a member of the pack, as a marker does. Beside
	// a jk.toml it makes nothing: the project chose jk's manifest, and the file is what jk import
	// read.
	RoleBuild = "build"
	// RoleWrapper is the project's own launcher of a build tool, committed beside its build file,
	// which fetches and runs the version the project pins. It makes nothing a member; where build
	// files of several packs share a directory, the one pack whose wrapper is there takes it.
	RoleWrapper = "wrapper"
	// RoleWorkspace is a native workspace file listing modules (go.work, a package.json with
	// workspaces); it does not make its directory a member by itself.
	RoleWorkspace = "workspace"
)

// NativeFile is a file a pack recognises in a member directory: a file name or a one-segment
// glob (go.mod, package.json, *.csproj).
type NativeFile struct {
	Pattern string
	Role    string
	// Contains, for role workspace, is text the file must hold to be one (protocol.NativeFile).
	Contains string
}

// PackClaim is what one pack's descriptor says about manifests and member directories. A pack
// owns exactly one top-level table, named for the pack ([java], [go]), and the subtrees of that
// name under the core tables that take them ([workspace.java], [profiles.ci.java]). What a pack's
// table holds is the pack's to judge; the core reads only its version key, when Toolchain is set.
type PackClaim struct {
	Pack string
	// Toolchain is the toolchain kind [<pack>] version requests ("jdk"); "" when the pack's table
	// holds no toolchain request.
	Toolchain string
	// Keys are the keys of the pack's table, for suggestions only: a top-level name, or a name
	// under a core table, that is one of them is refused with "did you mean [<pack>.<name>]?".
	// They claim nothing.
	Keys []string
	// NativeFiles are the files the pack recognises in a member directory.
	NativeFiles []NativeFile
}

// Claims is the runtime map of pack tables and native files to packs, built from the pack
// descriptors. It is immutable and safe for concurrent use.
type Claims struct {
	packs []PackClaim
	byID  map[string]int
	lanes []string // opaque core tables: defaultLanes, then the extra lanes
	// absent says why a table is named for a pack the claims lack (WithAbsent); nil knows nothing.
	absent func(name string) string
	// notLoaded is a sentence for each pack that is there and claims nothing (WithNotLoaded).
	notLoaded func() []string
}

// WithNotLoaded is c whose refusal of a directory no pack recognises ends with what notLoaded
// answers: the packs that are there and were not loaded, and why, any of which may be the one that
// would have.
func (c *Claims) WithNotLoaded(notLoaded func() []string) *Claims {
	out := *c
	out.notLoaded = notLoaded
	return &out
}

// NotLoaded is WithNotLoaded's sentences, each after "; ".
func (c *Claims) NotLoaded() string {
	if c.notLoaded == nil {
		return ""
	}
	var b strings.Builder
	for _, why := range c.notLoaded() {
		b.WriteString("; " + why)
	}
	return b.String()
}

// WithAbsent is c whose refusal of a name no pack claims asks why(name) first: a sentence saying
// the pack of that name is not installed, or not loaded yet, and what gets it; "" for a name it
// knows nothing of, which is refused as before.
func (c *Claims) WithAbsent(why func(name string) string) *Claims {
	out := *c
	out.absent = why
	return &out
}

// absentWhy is WithAbsent's sentence for name, or "".
func (c *Claims) absentWhy(name string) string {
	if c.absent == nil || c.IsPack(name) {
		return ""
	}
	return c.absent(name)
}

// coreKeys are the top-level names the core owns and reads itself.
var coreKeys = []string{"name", "version", "description", "pack", "workspace", "workspaces", "env", "config", "profiles", "uses"}

// defaultLanes are the core tables every claims set has that the core keeps as Table values for
// the subsystem that runs them: formatting and guards, releases, tests and publishing (whose
// language halves sit in each pack's table, [java.test], [java.publish]), container images, the code graph, what
// jk run and jk dev know about a running application, and the dependency audit.
var defaultLanes = []string{"format", "guards", "release", "test", "publish", "image", "graph", "run", "dev", "audit"}

// laneKeys are the keys a split core table may hold: what any language's tests, publishing,
// formatting and images have. A key outside the list belongs to a pack's half ([<pack>.test], …). A lane not
// listed here is opaque.
var laneKeys = map[string][]string{
	"test":    {"suites", "guard-suites", "fast-method-budget", "cache", "idle-timeout", "network", "quarantine", "failures", "env", "workers", "serial-tags", "tools", "locale", "timezone", "coverage"},
	"publish": {"sign", "key-file", "sbom", "provenance", "skip"},
	"format":  {"style", "enforce", "ratchet-from", "exclude"},
	"image":   {"base", "name", "registry", "tag", "user", "ports", "env", "labels", "platforms", "engine", "files", "referrers"},
}

// suiteKeys are the keys of one [test.suites.<name>] table the core holds; a pack's keys for the
// suite sit under [<pack>.test.suites.<name>].
var suiteKeys = []string{"tags", "exclude-tags", "env", "timeout", "explicit"}

// sharedLanes are the lanes handed to every pack of a member in member/read beside the pack's own
// tables: the neutral halves of what the packs run (a pack's tests, its publication, its
// formatting, its images).
var sharedLanes = []string{"test", "publish", "format", "image"}

// NewClaims builds a claims set. lanes names extra opaque core tables that daemon subsystems
// read, beyond defaultLanes. A pack id that is not one lower-case name, one the core owns, two
// packs with one id, and a malformed native pattern are errors.
func NewClaims(lanes []string, packs ...PackClaim) (*Claims, error) {
	c := &Claims{byID: map[string]int{}, lanes: slices.Clone(defaultLanes)}
	core := map[string]bool{}
	for _, k := range coreKeys {
		core[k] = true
	}
	for _, l := range defaultLanes {
		core[l] = true
	}
	for _, l := range lanes {
		if l == "" || strings.Contains(l, ".") {
			return nil, fmt.Errorf("lane table %q: a lane is one top-level name", l)
		}
		if core[l] {
			continue
		}
		core[l] = true
		c.lanes = append(c.lanes, l)
	}
	for _, p := range packs {
		if p.Pack == "" {
			return nil, fmt.Errorf("a pack claim needs a pack id")
		}
		if !isPackID(p.Pack) {
			return nil, fmt.Errorf("pack %q: a pack id is one lower-case name (its jk.toml table is named for it)", p.Pack)
		}
		if core[p.Pack] {
			return nil, fmt.Errorf("pack %q: the core owns the table [%s]", p.Pack, p.Pack)
		}
		if _, dup := c.byID[p.Pack]; dup {
			return nil, fmt.Errorf("pack %q is described twice", p.Pack)
		}
		for _, nf := range p.NativeFiles {
			if nf.Pattern == "" || strings.ContainsAny(nf.Pattern, `/\`) {
				return nil, fmt.Errorf("pack %s: native file %q: a pattern is a file name or a one-segment glob", p.Pack, nf.Pattern)
			}
			if _, err := path.Match(nf.Pattern, ""); err != nil {
				return nil, fmt.Errorf("pack %s: native file %q: %v", p.Pack, nf.Pattern, err)
			}
			switch nf.Role {
			case RoleTruth, RoleLock, RoleImport, RoleMarker, RoleBuild, RoleWrapper, RoleWorkspace:
			default:
				return nil, fmt.Errorf("pack %s: native file %q: unknown role %q", p.Pack, nf.Pattern, nf.Role)
			}
			if nf.Contains != "" && nf.Role != RoleWorkspace {
				return nil, fmt.Errorf("pack %s: native file %q: contains is for role workspace only", p.Pack, nf.Pattern)
			}
		}
		c.byID[p.Pack] = -1
		c.packs = append(c.packs, clonePack(p))
	}
	sort.Slice(c.packs, func(i, j int) bool { return c.packs[i].Pack < c.packs[j].Pack })
	for i, p := range c.packs {
		c.byID[p.Pack] = i
	}
	return c, nil
}

// isPackID reports whether s is a lower-case name: a letter, then letters, digits and dashes.
func isPackID(s string) bool {
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
		case i > 0 && (r >= '0' && r <= '9' || r == '-'):
		default:
			return false
		}
	}
	return s != ""
}

func clonePack(p PackClaim) PackClaim {
	p.Keys = slices.Clone(p.Keys)
	p.NativeFiles = slices.Clone(p.NativeFiles)
	return p
}

// Packs is every pack claim, sorted by pack id.
func (c *Claims) Packs() []PackClaim {
	out := make([]PackClaim, len(c.packs))
	for i, p := range c.packs {
		out[i] = clonePack(p)
	}
	return out
}

// Lanes is the opaque core tables: defaultLanes, then the extra lanes.
func (c *Claims) Lanes() []string { return slices.Clone(c.lanes) }

func (c *Claims) isLane(name string) bool { return slices.Contains(c.lanes, name) }

// IsPack reports whether id is an installed pack, so [id] is its table.
func (c *Claims) IsPack(id string) bool {
	_, ok := c.byID[id]
	return ok
}

// pack is the claim of the pack id, or nil.
func (c *Claims) pack(id string) *PackClaim {
	if i, ok := c.byID[id]; ok {
		return &c.packs[i]
	}
	return nil
}

// packIDs is every pack id, sorted.
func (c *Claims) packIDs() []string {
	out := make([]string, len(c.packs))
	for i, p := range c.packs {
		out[i] = p.Pack
	}
	return out
}

// topNames is every top-level name a manifest may write: core keys, lanes, pack tables.
func (c *Claims) topNames() []string {
	out := slices.Clone(coreKeys)
	out = append(out, c.lanes...)
	return append(out, c.packIDs()...)
}

// hint is the packs whose table lists key among its Keys, sorted.
func (c *Claims) hint(key string) []string {
	var out []string
	for _, p := range c.packs {
		if slices.Contains(p.Keys, key) {
			out = append(out, p.Pack)
		}
	}
	return out
}

// closestHint is the pack key nearest to key by spelling ("dependncies" → java, dependencies).
func (c *Claims) closestHint(key string) (pack, name string, ok bool) {
	var all []string
	owner := map[string]string{}
	for _, p := range c.packs {
		for _, k := range p.Keys {
			if _, seen := owner[k]; !seen {
				owner[k] = p.Pack
				all = append(all, k)
			}
		}
	}
	if best, found := args.Closest(key, all); found {
		return owner[best], best, true
	}
	return "", "", false
}

// nativeMatch is a native file found in a directory.
type nativeMatch struct {
	Pack     string
	File     string
	Role     string
	Contains string
}

// matchNative is the native files among names (one directory's entries), in pack then name
// order.
func (c *Claims) matchNative(names []string) []nativeMatch {
	var out []nativeMatch
	for _, p := range c.packs {
		for _, nf := range p.NativeFiles {
			for _, n := range names {
				if ok, _ := path.Match(nf.Pattern, n); ok {
					out = append(out, nativeMatch{Pack: p.Pack, File: n, Role: nf.Role, Contains: nf.Contains})
				}
			}
		}
	}
	return out
}

// ClaimsFromDescriptors builds a claims set from pack descriptors.
func ClaimsFromDescriptors(lanes []string, ds ...protocol.Descriptor) (*Claims, error) {
	var packs []PackClaim
	for _, d := range ds {
		p := PackClaim{Pack: d.Pack, Toolchain: d.Manifest.Toolchain, Keys: d.Manifest.Keys}
		for _, nf := range d.NativeFiles {
			p.NativeFiles = append(p.NativeFiles, NativeFile{Pattern: nf.Pattern, Role: nf.Role, Contains: nf.Contains})
		}
		packs = append(packs, p)
	}
	return NewClaims(lanes, packs...)
}
