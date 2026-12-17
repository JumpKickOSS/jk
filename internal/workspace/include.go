package workspace

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/protocol"
)

// IncludedPrefix starts the id of every included member: a project outside the workspace that
// a member builds from source (a pack's member/read names it in Includes). No member of the
// workspace's own can carry it: their ids are directories below the root, and the core refuses
// none of those names, so the prefix is what keeps the two apart in ids, output directories
// (<output>/@lib) and lock sections.
const IncludedPrefix = "@"

// Included is where an included member came from.
type Included struct {
	// Name is the name it is included under: its members' ids start with "@<name>".
	Name string
	// Root is the included project's own root: the directory a member's pack named, a project or
	// a workspace.
	Root string
	// Manifest is that root's jk.toml (nil when it is a member known by native files only): an
	// included workspace's members inherit from it as they do in their own workspace.
	Manifest *Manifest
}

// IsIncluded reports whether id is an included member's.
func IsIncluded(id string) bool { return strings.HasPrefix(id, IncludedPrefix) }

// Include is w with the projects incs name included: each directory (absolute, holding a
// jk.toml) is loaded as a workspace of its own, and its members join w as included members
// (Member.From set), with ids "@<name>" for its root and "@<name>/<id>" for its other members. A
// directory already included, or that is w's own member, adds nothing; two names for one
// directory keep the first, and one name for two directories is an error. The result is a new
// workspace; w is unchanged. Its fingerprint also stamps what the included loads read, so an
// edit to an included manifest loads the workspace again (and the plan includes it anew).
func (w *Workspace) Include(incs []protocol.Include, opts LoadOptions) (*Workspace, error) {
	known := map[string]string{} // directory → the name it is included under ("" for w's own)
	for _, m := range w.members {
		if m.From != nil {
			known[m.From.Root] = m.From.Name
		} else {
			known[filepath.Clean(m.Dir)] = ""
		}
	}
	var fresh []protocol.Include
	for _, in := range incs {
		d := filepath.Clean(in.Dir)
		if !filepath.IsAbs(d) {
			return nil, fmt.Errorf("an included project is named by its absolute directory, not %s", in.Dir)
		}
		if !validIncludeName(in.Name) {
			return nil, fmt.Errorf("included project %s: %q is no name for it (letters, digits, '.', '_' and '-')", d, in.Name)
		}
		if _, ok := known[d]; ok {
			continue
		}
		for dir, name := range known {
			if name == in.Name {
				return nil, fmt.Errorf("two projects are included as %s: %s and %s; give one of them another name", in.Name, dir, d)
			}
		}
		known[d] = in.Name
		fresh = append(fresh, protocol.Include{Name: in.Name, Dir: d})
	}
	if len(fresh) == 0 {
		return w, nil
	}
	if opts.Claims == nil {
		opts.Claims = w.Claims
	}
	out := &Workspace{Root: w.Root, Manifest: w.Manifest, Claims: w.Claims, members: slices.Clone(w.members), byID: maps.Clone(w.byID), print: w.print}
	for _, in := range fresh {
		inc, err := Load(in.Dir, opts)
		if err != nil {
			return nil, fmt.Errorf("included project %s: %w", in.Dir, err)
		}
		prefix := IncludedPrefix + in.Name
		id := func(own string) string {
			if own == "." {
				return prefix
			}
			return prefix + "/" + own
		}
		from := &Included{Name: in.Name, Root: in.Dir, Manifest: inc.Manifest}
		for _, m := range inc.members {
			c := *m
			c.ID, c.From = id(m.ID), from
			c.Uses = slices.Clone(m.Uses)
			for i := range c.Uses {
				c.Uses[i].Member = id(c.Uses[i].Member)
			}
			out.members = append(out.members, &c)
			out.byID[c.ID] = &c
		}
		if out.print, err = mergePrints(out.print, inc.print); err != nil {
			return nil, err
		}
	}
	var err error
	if out.graph, err = out.GraphWith(nil); err != nil {
		return nil, err
	}
	return out, nil
}

func validIncludeName(s string) bool {
	if s == "" || s[0] == '.' || s[0] == '-' || s[0] == '_' {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// IncludedIDs is every included member's id, in the order they were included.
func (w *Workspace) IncludedIDs() []string {
	var out []string
	for _, m := range w.members {
		if m.From != nil {
			out = append(out, m.ID)
		}
	}
	return out
}
