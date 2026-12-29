package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/protocol"

	"jumpkick.build/jk/internal/cas"
)

// LockName is the file name of the lock, beside the workspace root's manifest.
const LockName = "jk-lock.toml"

// Member is one workspace member.
type Member struct {
	// ID is the member's directory relative to the workspace root, "/"-separated; "." is the
	// root.
	ID  string
	Dir string
	// Manifest is the member's jk.toml; nil for a member known only by its native files.
	Manifest *Manifest
	// Name is the manifest's name; "" when it has none (a pack names it in member/read).
	Name string
	// Version is the manifest's version, else the workspace root's.
	Version string
	// Primary is the pack that plans the member; "" when no pack claims it.
	Primary string
	// Packs is every pack with a part in the member, Primary first, then by id.
	Packs []string
	// Native is the native files the packs recognise in its directory.
	Native []NativeMatch
	// Toolchains is what the member asks for, its own keys first, then the root's keys of the
	// member's packs that it does not write itself.
	Toolchains []MemberToolchain
	// Uses is the members whose outputs it consumes, resolved to ids.
	Uses []MemberUse
	// From is where an included member came from (Workspace.Include); nil for the workspace's
	// own members.
	From *Included
}

// NativeMatch is a native file found in a member directory.
type NativeMatch struct {
	Pack string
	File string
	Role string
	// Digest is the file's content digest (sha256:<hex>) for truth and lock files, which define
	// the member and its lock, a text's over LF line ends (lineEndings); "" for the other roles.
	Digest string
}

// MemberToolchain is a toolchain request in force for a member.
type MemberToolchain struct {
	ToolchainReq
	// Inherited is true when the request is the workspace root's.
	Inherited bool
}

// MemberUse is a resolved [uses] entry.
type MemberUse struct {
	Member string
	Output string
	Pos    Pos
}

// Label is the member's name, else its directory's name, else its id.
func (m *Member) Label() string {
	if m.Name != "" {
		return m.Name
	}
	if m.ID == "." {
		return filepath.Base(m.Dir)
	}
	return path.Base(m.ID)
}

// Workspace is a loaded workspace: the root, its members and their dependency graph. It is
// immutable and safe for concurrent use.
type Workspace struct {
	Root string
	// Manifest is the root's jk.toml; nil when the root is a member known only by native files.
	Manifest *Manifest
	Claims   *Claims
	// Foreign is what Open left aside above it (Location.Foreign).
	Foreign []ForeignFile
	members []*Member
	byID    map[string]*Member
	graph   *Graph
	print   *Fingerprint
	// rootNative is the native files of a root that is no member: a pack's lock may hold what one
	// of them asks for all the same.
	rootNative []NativeMatch
}

// LoadOptions tune Load.
type LoadOptions struct {
	Claims *Claims
	// Prune is the directory names wildcards skip; nil is DefaultPrune.
	Prune []string
	// NativeMembers lists the members a native workspace file names (a pack's workspace/members:
	// go.work's use directives), as directories relative to dir, "/"-separated. A root with no
	// jk.toml and a native workspace file is then a workspace of those members. nil: a native
	// workspace file makes no workspace.
	NativeMembers func(pack, dir, file string) ([]string, error)
}

// nativeWorkspace is the native workspace file of dir that names its members: the first of the
// packs' files of role workspace present (holding its Contains text, which read reads the file
// for), or the zero value when there is none or nothing to ask. A jk.toml beside it (manifest reads
// it; a nil one could not be read) must leave the members to such a file, and pack = "…" chooses
// among them.
func nativeWorkspace(c *Claims, dir string, names []string, ask bool, manifest func() *Manifest, read func(string) ([]byte, error)) nativeMatch {
	if !ask {
		return nativeMatch{}
	}
	var found []nativeMatch
	var packs []string
	for _, m := range c.matchNative(names) {
		if m.Role != RoleWorkspace {
			continue
		}
		if m.Contains != "" {
			b, err := read(filepath.Join(dir, m.File))
			if err != nil || !bytes.Contains(b, []byte(m.Contains)) {
				continue
			}
		}
		found, packs = append(found, m), append(packs, m.Pack)
	}
	if len(found) == 0 {
		return nativeMatch{}
	}
	if slices.Contains(names, ManifestName) {
		man := manifest()
		if man == nil || !man.leavesMembers(packs) {
			return nativeMatch{}
		}
		if man.Pack != "" {
			return found[slices.Index(packs, man.Pack)]
		}
	}
	return found[0]
}

// Members is every member in declared order (a glob's matches sorted, a member named twice
// counted at its first mention).
func (w *Workspace) Members() []*Member { return slices.Clone(w.members) }

// Member is the member with this id, or nil.
func (w *Workspace) Member(id string) *Member { return w.byID[id] }

// IDs is every id of the workspace's own members in declared order: what a verb selects with
// no -m. Included members (IncludedIDs) are not among them.
func (w *Workspace) IDs() []string {
	out := make([]string, 0, len(w.members))
	for _, m := range w.members {
		if m.From == nil {
			out = append(out, m.ID)
		}
	}
	return out
}

// allIDs is every member's id, included ones last.
func (w *Workspace) allIDs() []string {
	out := make([]string, len(w.members))
	for i, m := range w.members {
		out[i] = m.ID
	}
	return out
}

// Graph is the members' dependency graph from [uses].
func (w *Workspace) Graph() *Graph { return w.graph }

// GraphWith is the graph from [uses] plus extra edges (member → prerequisites), as packs report
// them in member/read's dependsOn. A cycle is a *CycleError.
func (w *Workspace) GraphWith(extra map[string][]string) (*Graph, error) {
	edges := map[string][]string{}
	for _, m := range w.members {
		for _, u := range m.Uses {
			edges[m.ID] = append(edges[m.ID], u.Member)
		}
		edges[m.ID] = append(edges[m.ID], extra[m.ID]...)
	}
	return NewGraph(w.allIDs(), edges)
}

// Fingerprint is the stamp of everything that defined this workspace's shape when it loaded.
func (w *Workspace) Fingerprint() *Fingerprint { return w.print }

// Load reads the workspace rooted at root. The root is a project: a jk.toml (with or without a
// [workspace] table) or a directory a pack recognises by its native files. A group root is
// refused; LoadGroup reads it.
func Load(root string, opts LoadOptions) (*Workspace, error) {
	if opts.Claims == nil {
		var err error
		if opts.Claims, err = NewClaims(nil); err != nil {
			return nil, err
		}
	}
	if opts.Prune == nil {
		opts.Prune = DefaultPrune
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	l := &loader{claims: opts.Claims, prune: opts.Prune, lister: newDirLister(), root: abs, files: map[string]fpEntry{}, start: time.Now(),
		nativeMembers: opts.NativeMembers}
	return l.load()
}

type loader struct {
	nativeMembers func(pack, dir, file string) ([]string, error)
	claims        *Claims
	prune         []string
	lister        *dirLister
	root          string
	start         time.Time
	mu            sync.Mutex
	files         map[string]fpEntry // files read or looked for, for the fingerprint
}

func (l *loader) readFile(file string) ([]byte, error) {
	data, e, err := readStamped(file)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	l.files[file] = e
	l.mu.Unlock()
	return data, nil
}

// isProject reports whether dir holds a jk.toml or a file that makes it a pack's member.
func (l *loader) isProject(dir string) bool {
	names := l.lister.names(dir)
	return slices.Contains(names, ManifestName) || hasMarker(l.claims, names)
}

func (l *loader) manifest(dir string) (*Manifest, error) {
	file := filepath.Join(dir, ManifestName)
	if !l.lister.has(dir, ManifestName) {
		l.mu.Lock()
		l.files[file] = fpEntry{path: file} // its absence is part of the shape
		l.mu.Unlock()
		return nil, nil
	}
	data, err := l.readFile(file)
	if err != nil {
		return nil, err
	}
	return ParseManifest(file, data, l.claims)
}

func (l *loader) load() (*Workspace, error) {
	rootMan, err := l.manifest(l.root)
	if err != nil {
		return nil, err
	}
	if rootMan != nil && rootMan.IsGroup() {
		return nil, groupNotProject(rootMan)
	}
	var ids []string
	if nw := nativeWorkspace(l.claims, l.root, l.lister.names(l.root), l.nativeMembers != nil, func() *Manifest { return rootMan }, l.readFile); nw.File != "" {
		if ids, err = l.nativeIDs(nw); err != nil {
			return nil, err
		}
	} else {
		if rootMan == nil && !l.isProject(l.root) {
			return nil, fmt.Errorf("%s: no %s and no file a pack recognises%s", l.root, ManifestName, l.claims.NotLoaded())
		}
		if ids, err = l.memberIDs(rootMan); err != nil {
			return nil, err
		}
	}
	rootPrimary := ""
	if rootMan != nil {
		rootPrimary, _, _ = l.decide(rootMan, l.native(l.root), "", l.root)
	}
	members := make([]*Member, len(ids))
	errs := make([]error, len(ids))
	var wg sync.WaitGroup
	sem := make(chan struct{}, max(4, runtime.GOMAXPROCS(0)))
	for i, id := range ids {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			members[i], errs[i] = l.member(id, rootMan, rootPrimary)
		}()
	}
	wg.Wait()
	for _, e := range errs {
		if e != nil {
			return nil, e
		}
	}
	w := &Workspace{Root: l.root, Manifest: rootMan, Claims: l.claims, members: members, byID: map[string]*Member{}}
	for _, m := range members {
		w.byID[m.ID] = m
	}
	if w.byID["."] == nil {
		w.rootNative = l.nativeFiles(l.root, l.native(l.root))
	}
	if err := w.resolveUses(); err != nil {
		return nil, err
	}
	if w.graph, err = w.GraphWith(nil); err != nil {
		var ce *CycleError
		if errors.As(err, &ce) {
			// Place the cycle at the first member's [uses] entry for the next one.
			if m := w.byID[ce.Path[0]]; m != nil {
				for _, u := range m.Uses {
					if len(ce.Path) > 1 && u.Member == ce.Path[1] {
						return nil, &Error{Pos: u.Pos, Msg: ce.Error()}
					}
				}
			}
		}
		return nil, err
	}
	known := l.lister.listed()
	for _, e := range l.files {
		known = append(known, e)
	}
	w.print, err = stamp(l.start, known, []string{filepath.Join(l.root, LockName)}, nil)
	if err != nil {
		return nil, err
	}
	return w, nil
}

// nativeIDs is the member list a native workspace file names, through its pack. The file is
// stamped, so an edit to it loads the workspace again; every member must be a project.
func (l *loader) nativeIDs(nw nativeMatch) ([]string, error) {
	file := filepath.Join(l.root, nw.File)
	if _, err := l.readFile(file); err != nil {
		return nil, err
	}
	got, err := l.nativeMembers(nw.Pack, l.root, nw.File)
	if err != nil {
		return nil, &Error{Pos: Pos{File: file}, Msg: fmt.Sprintf("%s: the %s pack could not list its members: %v", file, nw.Pack, err)}
	}
	var ids []string
	for _, g := range got {
		id := path.Clean(filepath.ToSlash(g))
		if id == ".." || strings.HasPrefix(id, "../") || path.IsAbs(id) || slices.Contains(ids, id) {
			continue
		}
		if !l.isProject(filepath.Join(l.root, filepath.FromSlash(id))) {
			return nil, &Error{Pos: Pos{File: file}, Msg: fmt.Sprintf("%s names %s, which holds no %s and no file a pack recognises%s", file, id, ManifestName, l.claims.NotLoaded())}
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, &Error{Pos: Pos{File: file}, Msg: fmt.Sprintf("%s names no member inside %s", file, l.root)}
	}
	return ids, nil
}

// memberIDs is the member list: the root alone without [workspace], else the expanded entries.
func (l *loader) memberIDs(rootMan *Manifest) ([]string, error) {
	if rootMan == nil || rootMan.Workspace == nil {
		return []string{"."}, nil
	}
	ws := rootMan.Workspace
	rules, err := parseIgnore(entryValues(ws.Exclude))
	if err != nil {
		bad := ws.Pos
		if len(ws.Exclude) > 0 {
			bad = ws.Exclude[0].Pos
		}
		return nil, errorf(bad, "[workspace] exclude: %v", err)
	}
	x := &expander{root: l.root, lister: l.lister, prune: l.prune, project: l.isProject}
	var ids []string
	seen := map[string]bool{}
	for _, e := range ws.Members {
		got, err := x.expand(e.Value)
		if err != nil {
			return nil, errorf(e.Pos, "[workspace] members entry `%s`: %v", e.Value, err)
		}
		if isGlob(e.Value) {
			kept := got[:0]
			for _, g := range got {
				if !ignored(rules, g) {
					kept = append(kept, g)
				}
			}
			if len(kept) == 0 {
				return nil, errorf(e.Pos, "[workspace] members entry `%s` matches no directory with a %s or a file a pack recognises%s", e.Value, ManifestName, l.claims.NotLoaded())
			}
			got = kept
		} else {
			dir := filepath.Join(l.root, filepath.FromSlash(got[0]))
			if !l.isProject(dir) {
				return nil, errorf(e.Pos, "[workspace] members entry `%s`: %s holds no %s and no file a pack recognises%s", e.Value, got[0], ManifestName, l.claims.NotLoaded())
			}
		}
		for _, id := range got {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	return ids, nil
}

func entryValues(es []Entry) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.Value
	}
	return out
}

// nativeFiles is matches with the digest of each truth and lock file.
func (l *loader) nativeFiles(dir string, matches []nativeMatch) []NativeMatch {
	var out []NativeMatch
	for _, n := range matches {
		nm := NativeMatch{Pack: n.Pack, File: n.File, Role: n.Role}
		if n.Role == RoleTruth || n.Role == RoleLock {
			if data, err := l.readFile(filepath.Join(dir, n.File)); err == nil {
				nm.Digest = "sha256:" + cas.Sum(lineEndings(data)).String()
			}
		}
		out = append(out, nm)
	}
	return out
}

func (l *loader) native(dir string) []nativeMatch { return l.claims.matchNative(l.lister.names(dir)) }

func (l *loader) member(id string, rootMan *Manifest, rootPrimary string) (*Member, error) {
	dir := l.root
	if id != "." {
		dir = filepath.Join(l.root, filepath.FromSlash(id))
	}
	var man *Manifest
	var err error
	if id == "." {
		man = rootMan
	} else if man, err = l.manifest(dir); err != nil {
		return nil, err
	}
	m := &Member{ID: id, Dir: dir, Manifest: man}
	if man != nil && id != "." {
		if man.IsGroup() {
			return nil, errorf(man.At("workspaces"), "member %s is a group root; a group lists workspaces and is never a member", id)
		}
		if man.Workspace != nil {
			return nil, errorf(man.Workspace.Pos, "member %s declares [workspace]; a workspace's member cannot be a workspace itself", id)
		}
	}
	native := l.native(dir)
	m.Native = l.nativeFiles(dir, native)
	inherit := ""
	if id != "." {
		inherit = rootPrimary
	}
	if m.Primary, m.Packs, err = l.decide(man, native, inherit, dir); err != nil {
		return nil, err
	}
	if man != nil {
		m.Name, m.Version = man.Name, man.Version
		hasNative := false
		for _, n := range native {
			// A build file names the member too where the jk.toml chose its pack (pack = "…").
			if n.Role == RoleTruth || n.Role == RoleMarker || (n.Role == RoleBuild && man.Pack == n.Pack) {
				hasNative = true
			}
		}
		if m.Name == "" && !hasNative && (id != "." || rootMan.Workspace == nil) {
			return nil, errorf(Pos{File: man.File}, "%s is missing required key `name`", ManifestName)
		}
		for _, t := range man.Toolchains {
			m.Toolchains = append(m.Toolchains, MemberToolchain{ToolchainReq: t})
		}
	}
	if id != "." && rootMan != nil {
		if m.Version == "" {
			m.Version = rootMan.Version
		}
		for _, t := range rootMan.Toolchains {
			if !slices.Contains(m.Packs, t.Pack) {
				continue
			}
			if slices.ContainsFunc(m.Toolchains, func(o MemberToolchain) bool { return o.Key == t.Key }) {
				continue
			}
			m.Toolchains = append(m.Toolchains, MemberToolchain{ToolchainReq: t, Inherited: true})
		}
	}
	return m, nil
}

// decide applies the multi-pack rule (see the package documentation): the pack a manifest names
// with pack = "…"; else the one pack whose table it writes; else the one pack whose truth file is
// in the directory; else the one whose marker file is; else, for a member with a manifest, the
// workspace root's primary. Two candidates at the deciding level are an error that asks for
// pack = "…". Every other pack with a table, truth or marker file is secondary.
func (l *loader) decide(man *Manifest, native []nativeMatch, inherit, dir string) (string, []string, error) {
	var claimed, truth, marker []string
	if man != nil {
		claimed = man.Claimed()
	}
	for _, n := range native {
		switch n.Role {
		case RoleTruth:
			if !slices.Contains(truth, n.Pack) {
				truth = append(truth, n.Pack)
			}
		case RoleMarker, RoleBuild:
			if n.Role == RoleBuild && man != nil {
				continue // beside a jk.toml a build file makes nothing (RoleBuild)
			}
			if !slices.Contains(marker, n.Pack) {
				marker = append(marker, n.Pack)
			}
		}
	}
	all := map[string]bool{}
	for _, s := range [][]string{claimed, truth, marker} {
		for _, p := range s {
			all[p] = true
		}
	}
	var primary string
	switch {
	case man != nil && man.Pack != "":
		known := false
		var ids []string
		for _, p := range l.claims.packs {
			ids = append(ids, p.Pack)
			known = known || p.Pack == man.Pack
		}
		if !known {
			msg := fmt.Sprintf("pack = %q: no such pack", man.Pack)
			if best, ok := args.Closest(man.Pack, ids); ok {
				msg += fmt.Sprintf("; did you mean %q?", best)
			} else if len(ids) > 0 {
				msg += " (packs: " + strings.Join(ids, ", ") + ")"
			}
			return "", nil, errorf(man.At("pack"), "%s", msg)
		}
		primary = man.Pack
	case len(claimed) > 0:
		if len(claimed) > 1 {
			return "", nil, errorf(Pos{File: man.File}, "%s is claimed by several packs (%s); write pack = %q (or another) to choose the one that builds it", ManifestName, strings.Join(claimed, ", "), claimed[0])
		}
		primary = claimed[0]
	case len(truth) > 0 || len(marker) > 0:
		level, role := truth, RoleTruth
		if len(level) == 0 {
			level, role = marker, RoleMarker
		}
		if len(level) > 1 && role == RoleMarker && buildFilesOnly(native) {
			// Build files of several tools: the one whose wrapper is there takes the directory.
			// The others' build files are not the member's: the project builds with that tool.
			p, err := byWrapper(native, level, dir)
			if err != nil {
				return "", nil, err
			}
			for _, o := range level {
				if o != p {
					delete(all, o)
				}
			}
			level = []string{p}
		}
		if len(level) > 1 {
			var files []string
			for _, n := range native {
				if n.Role == role || (role == RoleMarker && n.Role == RoleBuild) {
					files = append(files, n.File+" ("+n.Pack+")")
				}
			}
			found := "files of several packs: " + strings.Join(files, ", ")
			return "", nil, &ToolChoiceError{Packs: level, Found: found, Err: &Error{Pos: Pos{File: dir},
				Msg: fmt.Sprintf("%s; add a %s with pack = %q (or another) to choose the one that builds it", found, ManifestName, level[0])}}
		}
		primary = level[0]
	case man != nil && inherit != "":
		primary = inherit
	}
	if primary == "" {
		return "", nil, nil
	}
	delete(all, primary)
	rest := make([]string, 0, len(all))
	for p := range all {
		rest = append(rest, p)
	}
	sort.Strings(rest)
	return primary, append([]string{primary}, rest...), nil
}

// buildFilesOnly reports whether the member-making files among native are all build files (no
// marker): the case the wrapper rule decides.
func buildFilesOnly(native []nativeMatch) bool {
	for _, n := range native {
		if n.Role == RoleMarker {
			return false
		}
	}
	return true
}

// ToolChoiceError is a directory without a jk.toml that several packs would build: it holds the
// marker files of more than one (a build.gradle beside a package.json), or build files (RoleBuild) of
// several that the wrapper rule does not decide: each pack's wrapper is there, or none is. Its
// message says how a build chooses (a jk.toml naming the pack); Found alone says what is there, for
// a verb that chooses otherwise (jk import, by the file it is given).
type ToolChoiceError struct {
	Err   *Error              // the build's error: what is there and how a jk.toml chooses
	Found string              // what is in the directory: the build files and wrappers
	Packs []string            // the packs with files there
	Files map[string][]string // each pack's build files there, where the wrapper rule was asked
}

func (e *ToolChoiceError) Error() string { return e.Err.Error() }

func (e *ToolChoiceError) Unwrap() error { return e.Err }

// byWrapper is the one pack of cands (packs whose build files share dir) whose wrapper is in the
// directory. Both tools' wrappers, or neither's, is a *ToolChoiceError that names the build files,
// the wrappers and how to choose.
func byWrapper(native []nativeMatch, cands []string, dir string) (string, error) {
	var with, files, wrappers []string
	byPack := map[string][]string{}
	for _, n := range native {
		switch {
		case n.Role == RoleBuild && slices.Contains(cands, n.Pack):
			files = append(files, n.File+" ("+n.Pack+")")
			byPack[n.Pack] = append(byPack[n.Pack], n.File)
		case n.Role == RoleWrapper && slices.Contains(cands, n.Pack):
			if !slices.Contains(with, n.Pack) {
				with = append(with, n.Pack)
			}
			wrappers = append(wrappers, n.File)
		}
	}
	if len(with) == 1 {
		return with[0], nil
	}
	choose := fmt.Sprintf("add a %s with pack = %q (or %s) to choose the one that builds it", ManifestName, cands[0], quoteAll(cands[1:]))
	e := &ToolChoiceError{Packs: cands, Files: byPack}
	if len(with) == 0 {
		e.Found = "build files of several tools and no wrapper of any: " + strings.Join(files, ", ")
		e.Err = &Error{Pos: Pos{File: dir}, Msg: fmt.Sprintf("%s; %s, or add that tool's wrapper", e.Found, choose)}
		return "", e
	}
	e.Found = fmt.Sprintf("build files of several tools, each with its wrapper: %s, wrappers %s", strings.Join(files, ", "), strings.Join(wrappers, ", "))
	e.Err = &Error{Pos: Pos{File: dir}, Msg: e.Found + "; " + choose}
	return "", e
}

// dirFiles is the names in dir but its directories'.
func dirFiles(dir string) ([]string, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	return names, nil
}

// BuildTool is the pack that builds dir as it is by its build files (RoleBuild) alone, as a
// directory without a jk.toml is decided: the one pack with build files there; of several, the
// one whose wrapper is there (a *ToolChoiceError when each one's is, or none is); "" when no build
// file is there. files are that pack's build files in dir.
func (c *Claims) BuildTool(dir string) (pack string, files []string, err error) {
	names, err := dirFiles(dir)
	if err != nil {
		return "", nil, err
	}
	native := c.matchNative(names)
	var packs []string
	for _, n := range native {
		if n.Role == RoleBuild && !slices.Contains(packs, n.Pack) {
			packs = append(packs, n.Pack)
		}
	}
	switch len(packs) {
	case 0:
		return "", nil, nil
	case 1:
		pack = packs[0]
	default:
		if pack, err = byWrapper(native, packs, dir); err != nil {
			return "", nil, err
		}
	}
	for _, n := range native {
		if n.Role == RoleBuild && n.Pack == pack {
			files = append(files, n.File)
		}
	}
	return pack, files, nil
}

func quoteAll(xs []string) string {
	q := make([]string, len(xs))
	for i, x := range xs {
		q[i] = fmt.Sprintf("%q", x)
	}
	return strings.Join(q, ", ")
}

// resolveUses turns each [uses] target (a path or a name) into a member id.
func (w *Workspace) resolveUses() error {
	for _, m := range w.members {
		if m.Manifest == nil {
			continue
		}
		for _, u := range m.Manifest.Uses {
			id, err := w.resolveTarget(u.Target)
			if err != nil {
				return &Error{Pos: u.Pos, Msg: "[uses] " + err.Error()}
			}
			if id == m.ID {
				return errorf(u.Pos, "[uses] %s: a member cannot use its own output", u.Target)
			}
			m.Uses = append(m.Uses, MemberUse{Member: id, Output: u.Output, Pos: u.Pos})
		}
	}
	return nil
}

func (w *Workspace) resolveTarget(t string) (string, error) {
	p := path.Clean(strings.ReplaceAll(t, `\`, "/"))
	if m := w.byID[p]; m != nil {
		return m.ID, nil
	}
	var hits []string
	for _, m := range w.members {
		if m.Name == t {
			hits = append(hits, m.ID)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return "", fmt.Errorf("%s: no member has this path or name", t)
	default:
		return "", fmt.Errorf("%s: the name is carried by %s; use the path", t, strings.Join(hits, " and "))
	}
}

// MemberRead is the member/read request for one of a member's packs: the manifest subtrees the
// pack claims, the same subtrees of the workspace root's manifest (for a member that is not the
// root, so the pack can inherit), and the pack's native files.
func (w *Workspace) MemberRead(id, pack string) (protocol.MemberReadParams, error) {
	m := w.byID[id]
	if m == nil {
		return protocol.MemberReadParams{}, fmt.Errorf("no member %s", id)
	}
	p := protocol.MemberReadParams{Member: id, Dir: m.Dir, Name: m.Name, Version: m.Version}
	if m.Manifest != nil {
		p.Description = m.Manifest.Description
		if t := m.Manifest.PackTables(pack); t != nil {
			b, err := json.Marshal(t)
			if err != nil {
				return p, err
			}
			p.Tables = b
		}
	}
	root := w.Manifest
	if m.From != nil {
		// An included member inherits from its own root, never from this workspace's.
		root = m.From.Manifest
	}
	if root != nil && root != m.Manifest && (m.From != nil || id != ".") {
		if t := root.PackTables(pack); t != nil {
			b, err := json.Marshal(t)
			if err != nil {
				return p, err
			}
			p.RootTables = b
		}
	}
	for _, n := range m.Native {
		if n.Pack == pack {
			p.NativeFiles = append(p.NativeFiles, n.File)
		}
	}
	for _, o := range w.members {
		p.Workspace = append(p.Workspace, protocol.WorkspaceMember{Member: o.ID, Name: o.Name, Dir: o.Dir, Packs: slices.Clone(o.Packs), Included: o.From != nil})
	}
	return p, nil
}

// MemberInfos is the neutral part of project/info's member list.
func (w *Workspace) MemberInfos() []protocol.MemberInfo {
	out := make([]protocol.MemberInfo, len(w.members))
	for i, m := range w.members {
		out[i] = protocol.MemberInfo{Member: m.ID, Name: m.Label(), Version: m.Version, Packs: slices.Clone(m.Packs), DependsOn: w.graph.Deps(m.ID)}
	}
	return out
}

// groupNotProject is the refusal for a group root read as a project.
func groupNotProject(m *Manifest) error {
	var named []string
	for _, e := range m.Group.Members {
		if len(named) < 3 {
			named = append(named, e.Value)
		}
	}
	example := "<member>"
	list := ""
	if len(named) > 0 {
		example = named[0]
		list = " (" + strings.Join(named, ", ") + ")"
	}
	return errorf(m.At("workspaces"), "this %s groups workspaces%s and is not a project: run this command in a member (jk -C %s …)", ManifestName, list, example)
}
