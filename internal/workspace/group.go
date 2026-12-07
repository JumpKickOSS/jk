package workspace

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Group is a group root: a jk.toml whose [workspaces] table lists self-contained workspaces. The
// root contributes nothing a member inherits; a member builds the same with or without it.
type Group struct {
	Root     string
	Manifest *Manifest
	// Members is every member in declared order, globs expanded.
	Members []GroupMember
	// Missing is the literal entries with no project in their directory.
	Missing []Entry
	// Profiles maps a root profile to the member patterns its include adds back.
	Profiles map[string][]string
	// After maps a member's path to the member paths it runs after ([workspaces.after]).
	After map[string][]string
	prune []string
}

// GroupMember is one workspace (or single project) a group lists.
type GroupMember struct {
	// Path is the member's directory relative to the group root, "/"-separated.
	Path string
	Dir  string
	// Name is the name in the member's jk.toml; "" when it has none.
	Name string
	// ExcludedBecause is the reason its exclude entry gives; "" when the root's verbs run it.
	ExcludedBecause string
}

// Excluded reports whether the root's verbs skip the member by default.
func (m GroupMember) Excluded() bool { return m.ExcludedBecause != "" }

// Label is the member's name, else its directory name.
func (m GroupMember) Label() string {
	if m.Name != "" {
		return m.Name
	}
	return path.Base(m.Path)
}

// LoadGroup reads the group root at root.
func LoadGroup(root string, opts LoadOptions) (*Group, error) {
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
	m, err := ReadManifest(filepath.Join(abs, ManifestName), opts.Claims)
	if err != nil {
		return nil, err
	}
	if !m.IsGroup() {
		return nil, errorf(Pos{File: m.File}, "%s declares no [workspaces]: it is not a group root", ManifestName)
	}
	l := &loader{claims: opts.Claims, prune: opts.Prune, lister: newDirLister(), root: abs}
	x := &expander{root: abs, lister: l.lister, prune: opts.Prune, project: l.isProject}
	g := &Group{Root: abs, Manifest: m, Profiles: map[string][]string{}, prune: opts.Prune}
	var paths []string
	for _, e := range m.Group.Members {
		if err := checkMemberPath(e, "[workspaces] members"); err != nil {
			return nil, err
		}
		if path.Clean(strings.ReplaceAll(e.Value, `\`, "/")) == "." {
			return nil, errorf(e.Pos, "[workspaces] members entry `%s`: a member is a directory below the root", e.Value)
		}
		got, err := x.expand(e.Value)
		if err != nil {
			return nil, errorf(e.Pos, "[workspaces] members entry `%s`: %v", e.Value, err)
		}
		if isGlob(e.Value) {
			if len(got) == 0 {
				return nil, errorf(e.Pos, "[workspaces] members entry `%s` matches no directory with a %s or a file a pack recognises", e.Value, ManifestName)
			}
		} else if !l.isProject(filepath.Join(abs, filepath.FromSlash(got[0]))) {
			g.Missing = append(g.Missing, Entry{Value: got[0], Pos: e.Pos})
			continue
		}
		for _, p := range got {
			if !slices.Contains(paths, p) {
				paths = append(paths, p)
			}
		}
	}
	reasons := map[string]string{}
	for _, ex := range m.Group.Exclude {
		matched := matchingPaths(ex.Path, paths, opts.Prune)
		if len(matched) == 0 {
			return nil, errorf(ex.Pos, "[workspaces] exclude `%s` names no member", ex.Path)
		}
		for _, p := range matched {
			if _, ok := reasons[p]; !ok {
				reasons[p] = ex.Reason
			}
		}
	}
	for _, p := range paths {
		dir := filepath.Join(abs, filepath.FromSlash(p))
		gm := GroupMember{Path: p, Dir: dir, ExcludedBecause: reasons[p]}
		file := filepath.Join(dir, ManifestName)
		if data, err := os.ReadFile(file); err == nil {
			if doc, err := parseDocument(file, data); err == nil {
				if _, ok := doc.root["workspaces"]; ok {
					return nil, errorf(m.At("workspaces", "members"), "[workspaces] members entry `%s` is a group root itself; list its members here instead", p)
				}
				gm.Name, _ = doc.root["name"].(string)
			}
		}
		g.Members = append(g.Members, gm)
	}
	for _, a := range m.Group.After {
		members := matchingPaths(a.Member, paths, opts.Prune)
		if len(members) == 0 {
			return nil, errorf(a.Pos, "[workspaces.after] `%s` names no member", a.Member)
		}
		var after []string
		for _, e := range a.After {
			got := matchingPaths(e.Value, paths, opts.Prune)
			if len(got) == 0 {
				return nil, errorf(e.Pos, "[workspaces.after] `%s`: `%s` names no member", a.Member, e.Value)
			}
			after = append(after, got...)
		}
		if g.After == nil {
			g.After = map[string][]string{}
		}
		for _, p := range members {
			for _, q := range after {
				if q == p {
					return nil, errorf(a.Pos, "[workspaces.after] `%s` runs after itself", p)
				}
				if !slices.Contains(g.After[p], q) {
					g.After[p] = append(g.After[p], q)
				}
			}
		}
	}
	var excluded []string
	for _, gm := range g.Members {
		if gm.Excluded() {
			excluded = append(excluded, gm.Path)
		}
	}
	for _, p := range m.Group.Profiles {
		var pats []string
		for _, inc := range p.Include {
			if len(matchingPaths(inc.Value, excluded, opts.Prune)) == 0 {
				return nil, errorf(inc.Pos, "[profiles.%s.workspaces] include `%s` names no excluded member", p.Name, inc.Value)
			}
			pats = append(pats, inc.Value)
		}
		g.Profiles[p.Name] = pats
	}
	return g, nil
}

// matchingPaths is the paths a pattern names, literally or as a glob.
func matchingPaths(pattern string, paths []string, prune []string) []string {
	p := path.Clean(strings.ReplaceAll(pattern, `\`, "/"))
	var out []string
	for _, x := range paths {
		if x == p || isGlob(p) && globMatches(p, x, prune) {
			out = append(out, x)
		}
	}
	return out
}

// Lists reports whether dir is one of the group's members, excluded or not.
func (g *Group) Lists(dir string) bool {
	for _, m := range g.Members {
		if filepath.Clean(m.Dir) == filepath.Clean(dir) {
			return true
		}
	}
	return false
}

// Named is the member a token names: its path, else its name.
func (g *Group) Named(token string) (GroupMember, error) {
	t := strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(token), `\`, "/"), "/")
	for _, m := range g.Members {
		if m.Path == t {
			return m, nil
		}
	}
	for _, m := range g.Members {
		if m.Name != "" && m.Name == t {
			return m, nil
		}
	}
	var all []string
	for _, m := range g.Members {
		all = append(all, m.Path)
	}
	return GroupMember{}, fmt.Errorf("no member named `%s`; the group's members are %s", token, strings.Join(all, ", "))
}

// IncludedBy is the first root profile whose include names the member, or "".
func (g *Group) IncludedBy(m GroupMember) string {
	for _, p := range g.Manifest.Group.Profiles {
		for _, pat := range g.Profiles[p.Name] {
			if len(matchingPaths(pat, []string{m.Path}, g.prune)) > 0 {
				return p.Name
			}
		}
	}
	return ""
}

// GroupSelection is what a root verb runs.
type GroupSelection struct {
	// Run is the members to run, in the listed order, each after the members it runs after.
	Run []GroupMember
	// Skipped is the excluded members left out, each with its reason.
	Skipped []GroupMember
}

// Select is what a root verb runs: the members names selects (paths or names; every member the
// default run includes when empty), with the members they depend on through edges (member path →
// the member paths it needs). profile is a root profile's name or ""; its include adds excluded
// members back to the default run.
func (g *Group) Select(profile string, names []string, edges map[string][]string) (GroupSelection, error) {
	var sel GroupSelection
	if _, ok := g.Profiles[profile]; profile != "" && !ok {
		return sel, fmt.Errorf("the group root declares no profile `%s`", profile)
	}
	var wanted []string
	if len(names) == 0 {
		for _, m := range g.Members {
			if !m.Excluded() {
				wanted = append(wanted, m.Path)
				continue
			}
			for _, pat := range g.Profiles[profile] {
				if len(matchingPaths(pat, []string{m.Path}, g.prune)) > 0 {
					wanted = append(wanted, m.Path)
					break
				}
			}
		}
	} else {
		for _, n := range names {
			m, err := g.Named(n)
			if err != nil {
				return sel, err
			}
			if !slices.Contains(wanted, m.Path) {
				wanted = append(wanted, m.Path)
			}
		}
	}
	var nodes []string
	byPath := map[string]GroupMember{}
	for _, m := range g.Members {
		nodes = append(nodes, m.Path)
		byPath[m.Path] = m
	}
	graph, err := NewGraph(nodes, edges)
	if err != nil {
		return sel, err
	}
	run := graph.Closure(wanted)
	for _, p := range run {
		sel.Run = append(sel.Run, byPath[p])
	}
	if len(names) == 0 {
		for _, m := range g.Members {
			if m.Excluded() && !slices.Contains(run, m.Path) {
				sel.Skipped = append(sel.Skipped, m)
			}
		}
	}
	return sel, nil
}
