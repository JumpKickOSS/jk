package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/osfile"
)

// CeilingEnv is the variable that stops every upward search, as Git's GIT_CEILING_DIRECTORIES:
// absolute paths separated by the platform's list separator (":", ";" on Windows).
const CeilingEnv = "JK_CEILING_DIRECTORIES"

// Ceilings parses a JK_CEILING_DIRECTORIES value. Relative and empty entries are ignored; each
// entry also counts by its real path, so a ceiling spelled through a symbolic link stops a search
// that climbs through the target's spelling.
func Ceilings(value string) []string {
	var out []string
	for _, e := range filepath.SplitList(value) {
		e = strings.TrimSpace(e)
		if e == "" || !filepath.IsAbs(e) {
			continue
		}
		c := filepath.Clean(e)
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
		if real, err := osfile.EvalLinks(c); err == nil && !slices.Contains(out, real) {
			out = append(out, real)
		}
	}
	return out
}

// above is the directory an upward search examines after dir: its parent, or "" at the
// filesystem root or when the parent is a ceiling.
func above(dir string, ceilings []string) string {
	parent := filepath.Dir(dir)
	if parent == dir || slices.Contains(ceilings, parent) {
		return ""
	}
	return parent
}

// homeAbove is the ancestor of dir that is the user's home, "" when none is (dir is the home, or
// outside it, or the environment names none).
func homeAbove(dir, home string) string {
	if !filepath.IsAbs(home) {
		return ""
	}
	spellings := []string{filepath.Clean(home)}
	if real, err := osfile.EvalLinks(home); err == nil {
		spellings = append(spellings, real)
	}
	isHome := func(d string) bool {
		return slices.ContainsFunc(spellings, func(h string) bool { rel, err := filepath.Rel(h, d); return err == nil && rel == "." })
	}
	if isHome(dir) {
		return ""
	}
	for {
		up := filepath.Dir(dir)
		if up == dir {
			return ""
		}
		if dir = up; isHome(dir) {
			return dir
		}
	}
}

// Location is where a directory sits: in a member of a workspace, in a workspace root outside
// every member, in a group root, or nowhere.
type Location struct {
	// Start is the directory searched from, absolute and clean.
	Start string
	// Root is the workspace root (or standalone project) that holds Start; "" when none does.
	Root string
	// Member is the id of the member that holds Start; "" when Start is in Root but in no
	// member, or when there is no Root.
	Member string
	// Group is the group root that lists Root, or that holds Start when Root is ""; "" when none.
	Group string
	// Home is the user's home where the search ended in it with a native file there and found no Root:
	// a jk.toml beside that file would make the home Start's project. "" otherwise.
	Home string
	// Foreign is the files above Start that would have placed it and were left aside because they
	// belong to another user (osfile.ForeignOwner): a workspace's or a group's, and, where no Root was
	// found, any project's.
	Foreign []ForeignFile
}

// ForeignFile is a file the climb found above where it started, and who owns it.
type ForeignFile struct{ File, Owner string }

// String says whose the file is and how to have it otherwise.
func (f ForeignFile) String() string {
	return fmt.Sprintf("%s belongs to another user (%s), so jk does not take it for what is below it; jk uses it once it is yours, and %s=%s stops the search below it",
		f.File, f.Owner, CeilingEnv, filepath.Dir(f.File))
}

// foreignOwner is osfile.ForeignOwner; a variable for the tests, which own every file they make.
var foreignOwner = osfile.ForeignOwner

// LocateOptions tune Locate and Open.
type LocateOptions struct {
	Load LoadOptions
	// Ceilings stop the upward search (Ceilings(os.Getenv(CeilingEnv))).
	Ceilings []string
	// Home is the user's home as the environment names it, "" for none: a search that starts below
	// it ends in it, and takes it for the root only by its own jk.toml, or by a native workspace
	// file that lists the member Start is in. A stray native file there makes no project of what is
	// below.
	Home string
}

// Open finds the workspace that holds start and loads it. The Workspace is nil when Start is in
// no workspace or project (Location.Group may still be set).
func Open(start string, opts LocateOptions) (*Workspace, Location, error) {
	loc := Location{}
	abs, err := filepath.Abs(start)
	if err != nil {
		return nil, loc, err
	}
	loc.Start = abs
	claims := opts.Load.Claims
	if claims == nil {
		if claims, err = NewClaims(nil); err != nil {
			return nil, loc, err
		}
		opts.Load.Claims = claims
	}
	// One climb records the nearest project, the nearest workspace root, the nearest native
	// workspace root (a directory with no jk.toml whose native workspace file names members,
	// go.work) and every group root.
	var project, wsRoot, nativeRoot string
	strayHome := ""
	var foreign []foreignName
	var groups []string
	probe := newClimbProbe(ClimbNames(claims))
	ask := opts.Load.NativeMembers != nil
	home := homeAbove(abs, opts.Home)
climb:
	for dir := abs; dir != ""; dir = above(dir, opts.Ceilings) {
		if home != "" && !within(dir, home) {
			break climb
		}
		names := probe.names(dir)
		if dir != abs {
			var theirs []foreignName
			names, theirs = ownNames(claims, dir, names, abs)
			foreign = append(foreign, theirs...)
		}
		hasManifest := slices.Contains(names, ManifestName)
		kind := ""
		if hasManifest {
			kind = manifestKind(filepath.Join(dir, ManifestName))
		}
		switch kind {
		case "group":
			groups = append(groups, dir)
			if project == "" && wsRoot == "" && nativeRoot == "" {
				// Start is the group's own: a project above it (of a stray
				// native file) is not Start's.
				break climb
			}
			continue
		case "workspace":
			if wsRoot == "" {
				wsRoot = dir
			}
		}
		if project == "" && wsRoot == "" && nativeRoot == "" && (hasManifest || dir != home && hasMarker(claims, names)) {
			project = dir
		}
		if dir == home && !hasManifest && len(claims.matchNative(names)) > 0 {
			strayHome = home
		}
		settingsOnly := func() bool {
			m, err := os.ReadFile(filepath.Join(dir, ManifestName))
			if err != nil {
				return false
			}
			man, err := ParseManifest(filepath.Join(dir, ManifestName), m, claims)
			return err == nil && man.SettingsOnly()
		}
		if nativeRoot == "" && wsRoot == "" && nativeWorkspace(claims, dir, names, ask, settingsOnly, os.ReadFile).File != "" {
			nativeRoot = dir
		}
	}
	// The root that holds Start in one of its members wins: a jk.toml workspace, else a native
	// one, else the nearest project standing alone (a project below a root that does not list
	// it), else the root itself (Start in it, in no member).
	var ws *Workspace
	var outside []*Workspace // roots that hold Start in no member, nearest kind first
	for _, root := range []string{wsRoot, nativeRoot} {
		if root == "" {
			continue
		}
		w, err := Load(root, opts.Load)
		if err != nil {
			return nil, loc, err
		}
		if id := w.memberAt(abs); id != "" {
			ws, loc.Root, loc.Member = w, root, id
			break
		}
		if root == home && root != wsRoot && project != home {
			continue // a native file in the home holds the members it lists, and nothing else
		}
		outside = append(outside, w)
	}
	switch {
	case ws != nil:
	case project != "" && project != nativeRoot:
		w, err := Load(project, opts.Load)
		if err != nil {
			return nil, loc, err
		}
		ws, loc.Root, loc.Member = w, project, "."
	case len(outside) > 0:
		ws, loc.Root = outside[0], outside[0].Root
	}
	if loc.Root == "" {
		loc.Home = strayHome
	}
	for _, f := range foreign {
		if f.places || loc.Root == "" {
			loc.Foreign = append(loc.Foreign, f.ForeignFile)
		}
	}
	if ws != nil {
		ws.Foreign = loc.Foreign
	}
	// The group: the nearest group root above Root (or above Start) decides; a root it does not
	// list is standalone.
	for _, g := range groups {
		if loc.Root == "" {
			loc.Group = g
			break
		}
		if !within(loc.Root, g) || g == loc.Root {
			continue
		}
		grp, err := LoadGroup(g, opts.Load)
		if err != nil {
			return nil, loc, err
		}
		if grp.Lists(loc.Root) {
			loc.Group = g
		}
		break
	}
	return ws, loc, nil
}

// foreignName is a foreign file of the climb; places says it declares a workspace or a group, which
// would have changed what a project below it is.
type foreignName struct {
	ForeignFile
	places bool
}

// ownNames is names (dir's entries the climb asks about) without the files that belong to another
// user than whoever owns start, and those files.
func ownNames(claims *Claims, dir string, names []string, start string) ([]string, []foreignName) {
	var theirs []foreignName
	drop := func(name string, places func(file string) bool) {
		file := filepath.Join(dir, name)
		if slices.ContainsFunc(theirs, func(f foreignName) bool { return f.File == file }) {
			return
		}
		if owner := foreignOwner(file, start); owner != "" {
			theirs = append(theirs, foreignName{ForeignFile{file, owner}, places(file)})
		}
	}
	if slices.Contains(names, ManifestName) {
		drop(ManifestName, func(f string) bool { return manifestKind(f) != "project" })
	}
	for _, m := range claims.matchNative(names) {
		switch m.Role {
		case RoleMarker, RoleTruth, RoleBuild, RoleWorkspace:
			drop(m.File, func(string) bool {
				return nativeWorkspace(claims, dir, []string{m.File}, true, nil, os.ReadFile).File != ""
			})
		}
	}
	if len(theirs) == 0 {
		return names, nil
	}
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool {
		return slices.ContainsFunc(theirs, func(f foreignName) bool { return filepath.Base(f.File) == n })
	}), theirs
}

// Locate is Open without keeping the workspace.
func Locate(start string, opts LocateOptions) (Location, error) {
	_, loc, err := Open(start, opts)
	return loc, err
}

// MemberAt is the id of the deepest member whose directory holds dir (absolute), or "".
func (w *Workspace) MemberAt(dir string) string { return w.memberAt(dir) }

// memberAt is the id of the deepest member whose directory holds dir, or "".
func (w *Workspace) memberAt(dir string) string {
	best, bestLen := "", -1
	for _, m := range w.members {
		if within(dir, m.Dir) && len(m.Dir) > bestLen {
			best, bestLen = m.ID, len(m.Dir)
		}
	}
	return best
}

// within reports whether dir is base or below it.
func within(dir, base string) bool {
	rel, err := filepath.Rel(base, dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// climbProbe finds the names in a directory that Open's climb asks about (ClimbNames). When every
// one is a plain name it stats them, so an ancestor with thousands of entries costs a few stats,
// not a listing; a glob among them makes it list the directory.
type climbProbe struct {
	literal []string
	globs   []string
}

func newClimbProbe(names []string) climbProbe {
	var p climbProbe
	for _, n := range names {
		if strings.ContainsAny(n, `*?[\`) {
			p.globs = append(p.globs, n)
		} else {
			p.literal = append(p.literal, n)
		}
	}
	return p
}

// ClimbNames is what Open's climb looks for in each directory: the manifest's name and the
// patterns (some may be globs) of the native files whose roles place a project or a native
// workspace root. A file of one of them appearing in a directory can move the directories below
// it into another workspace.
func ClimbNames(c *Claims) []string {
	out := []string{ManifestName}
	if c == nil {
		return out
	}
	for _, pk := range c.packs {
		for _, nf := range pk.NativeFiles {
			switch nf.Role {
			case RoleMarker, RoleTruth, RoleBuild, RoleWorkspace:
				if !slices.Contains(out, nf.Pattern) {
					out = append(out, nf.Pattern)
				}
			}
		}
	}
	return out
}

// ClimbFiles is the paths of dir's entries that names (ClimbNames) match.
func ClimbFiles(dir string, names []string) []string {
	p := newClimbProbe(names)
	var out []string
	for _, n := range p.names(dir) {
		if slices.Contains(p.literal, n) || slices.ContainsFunc(p.globs, func(g string) bool { ok, _ := filepath.Match(g, n); return ok }) {
			out = append(out, filepath.Join(dir, n))
		}
	}
	return out
}

// names is those of dir's entries the climb asks about (all of them when it lists).
func (p climbProbe) names(dir string) []string {
	if len(p.globs) > 0 {
		es, _ := os.ReadDir(dir)
		out := make([]string, len(es))
		for i, e := range es {
			out[i] = e.Name()
		}
		return out
	}
	var out []string
	for _, n := range p.literal {
		if _, err := os.Lstat(filepath.Join(dir, n)); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// hasMarker reports whether names (one directory's entries) hold a file that makes the directory
// a pack's member: a truth or marker file, or a build file where no jk.toml is.
func hasMarker(c *Claims, names []string) bool {
	manifest := slices.Contains(names, ManifestName)
	for _, m := range c.matchNative(names) {
		if m.Role == RoleMarker || m.Role == RoleTruth || (m.Role == RoleBuild && !manifest) {
			return true
		}
	}
	return false
}

// DeclaresGroup reports whether dir's jk.toml declares [workspaces]: dir is a group root, where a
// verb runs over the members (LoadGroup reads it).
func DeclaresGroup(dir string) bool {
	file := filepath.Join(dir, ManifestName)
	if _, err := os.Stat(file); err != nil {
		return false
	}
	return manifestKind(file) == "group"
}

// manifestKind is "group", "workspace" or "project" for a manifest, by its top-level tables
// alone; a file that does not parse is a "project", and its error surfaces when it loads.
func manifestKind(file string) string {
	data, err := os.ReadFile(file)
	if err != nil {
		return "project"
	}
	doc, err := parseDocument(file, data)
	if err != nil {
		return "project"
	}
	if _, ok := doc.root["workspaces"]; ok {
		return "group"
	}
	if _, ok := doc.root["workspace"].(map[string]any); ok {
		return "workspace"
	}
	return "project"
}

// OutputDirName is the output tree's name below a root that has a jk.toml.
const OutputDirName = "target"

// OutputDir is where a workspace's outputs go: <root>/target when the root has a jk.toml (the
// project chose jk), else a directory of its own under home (<home>/out/<name>-<hash of the
// root's path>), so a repository known only by its native files (a go.mod, a go.work) gets
// nothing written into it. An empty home keeps <root>/target.
func OutputDir(home, root string) string {
	if _, err := os.Stat(filepath.Join(root, ManifestName)); err == nil || home == "" {
		return filepath.Join(root, OutputDirName)
	}
	key := outputKey(root)
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(home, "out", filepath.Base(key)+"-"+hex.EncodeToString(sum[:6]))
}

// outputKey is the root as OutputDir hashes it: links resolved, so a root reached through a link
// (macOS's /var is one) and by its own path share one output tree, and on Windows, whose paths
// ignore case, folded to lower case.
func outputKey(root string) string {
	key := filepath.Clean(root)
	if r, err := osfile.EvalLinks(key); err == nil {
		key = r
	}
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	return key
}

// OutputRootFile, in an output tree under the home, names the root it belongs to, so the cache's
// retention can tell a tree whose repository is gone (OrphanOutputDirs).
const OutputRootFile = ".root"

// OutputIgnoreFile, in an output tree inside the project (<root>/target), holds "*": git,
// ripgrep and the tools built on them (an agent's Grep and Glob) skip what jk wrote there, as
// they skip another build tool's output, with no line in the project's own .gitignore.
const OutputIgnoreFile = ".gitignore"

// NoteOutputDir marks root's output tree, once: inside the project, an OutputIgnoreFile that
// ignores the tree; under home (a root with no jk.toml), OutputRootFile.
func NoteOutputDir(home, root string) error {
	out := OutputDir(home, root)
	if out == filepath.Join(root, OutputDirName) {
		return ignoreOutputDir(out)
	}
	if home == "" || filepath.Dir(out) != filepath.Join(home, "out") {
		return nil
	}
	f := filepath.Join(out, OutputRootFile)
	if _, err := os.Stat(f); err == nil {
		return nil
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	return os.WriteFile(f, []byte(filepath.Clean(root)+"\n"), 0o644)
}

// ignoreOutputDir writes OutputIgnoreFile into out, creating out, unless the file is there (a
// project's own, which it keeps) or out is anything but a directory: a link (or a junction) out
// of the workspace is never written through, and the build refuses it with its own error.
func ignoreOutputDir(out string) error {
	if fi, err := os.Lstat(out); err == nil {
		if !fi.IsDir() {
			return nil
		}
		if _, _, link, _ := osfile.ReadTreeLink(out, fi.Mode()); link {
			return nil
		}
	} else if err := os.Mkdir(out, 0o755); err != nil {
		return err
	}
	f := filepath.Join(out, OutputIgnoreFile)
	if _, err := os.Lstat(f); err == nil {
		return nil
	}
	return os.WriteFile(f, []byte("# Written by jk: everything here is build output.\n*\n"), 0o644)
}

// OrphanOutputDirs is every output tree under <home>/out whose OutputRootFile names a root that
// no longer exists, or that has a jk.toml now (its outputs went to <root>/target). A tree without
// the file is kept: nothing says whose it is.
func OrphanOutputDirs(home string) []string {
	ents, err := os.ReadDir(filepath.Join(home, "out"))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(home, "out", e.Name())
		b, err := os.ReadFile(filepath.Join(dir, OutputRootFile))
		if err != nil {
			continue
		}
		root := strings.TrimSpace(string(b))
		if root == "" || !filepath.IsAbs(root) {
			continue
		}
		fi, err := os.Stat(root)
		gone := err != nil && os.IsNotExist(err)
		if err == nil && !fi.IsDir() {
			gone = true
		}
		if !gone && err == nil {
			if _, merr := os.Stat(filepath.Join(root, ManifestName)); merr == nil {
				gone = true
			} else if OutputDir(home, root) != dir {
				gone = true // the root's tree is another one now (moved, or the key changed)
			}
		}
		if gone {
			out = append(out, dir)
		}
	}
	return out
}
