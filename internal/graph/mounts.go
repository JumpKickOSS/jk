package graph

import (
	"slices"
	"strings"
)

// Mounts is the mount table of a workspace's fragments ([MountFact]): the prefixes each router key
// is served under, through the chain of routers it is mounted on, and what that makes of the
// route anchors declared on a key ([Mounts.Apply]). It is the pass that puts a prefix applied in
// one file on the routes another file declares, over facts each file's extractor read alone: no
// file is parsed again. Whoever puts fragments in a [Linker] applies it to each, and puts again
// the fragments of the keys [Mounts.Put] and [Mounts.Remove] name. Not safe for concurrent use.
type Mounts struct {
	byUnit  map[string][]MountFact
	byScope map[string][]MountFact
}

// mountDepth bounds a chain of mounts (a cycle is cut there, its prefixes unknown).
const mountDepth = 16

// NewMounts is an empty table.
func NewMounts() *Mounts {
	return &Mounts{byUnit: map[string][]MountFact{}, byScope: map[string][]MountFact{}}
}

// Put records unit's mounts in place of those it had, and returns the keys whose prefixes may
// have changed: every key named by the mounts it had or has, and every key mounted on one of
// them, transitively.
func (m *Mounts) Put(unit string, ms []MountFact) []string {
	old := m.byUnit[unit]
	keep := make([]MountFact, 0, len(ms))
	for _, f := range ms {
		f.File, f.Span = 0, Span{}
		keep = append(keep, f)
	}
	slices.SortFunc(keep, cmpMount)
	if slices.Equal(old, keep) {
		return nil
	}
	m.drop(old)
	if len(keep) == 0 {
		delete(m.byUnit, unit)
	} else {
		m.byUnit[unit] = keep
		for _, f := range keep {
			m.byScope[f.Scope] = append(m.byScope[f.Scope], f)
		}
	}
	return m.affected(append(slices.Clone(old), keep...))
}

// Remove drops unit's mounts and returns the keys whose prefixes may have changed, as Put does.
func (m *Mounts) Remove(unit string) []string { return m.Put(unit, nil) }

func (m *Mounts) drop(ms []MountFact) {
	for _, f := range ms {
		list := m.byScope[f.Scope]
		if i := slices.Index(list, f); i >= 0 {
			list = slices.Delete(list, i, i+1)
		}
		if len(list) == 0 {
			delete(m.byScope, f.Scope)
		} else {
			m.byScope[f.Scope] = list
		}
	}
}

// affected is the keys ms name and every key mounted under one of them, sorted.
func (m *Mounts) affected(ms []MountFact) []string {
	set := map[string]bool{}
	var walk func(k string)
	walk = func(k string) {
		if set[k] {
			return
		}
		set[k] = true
		for s, list := range m.byScope {
			for _, f := range list {
				if f.Under == k {
					walk(s)
					break
				}
			}
		}
	}
	for _, f := range ms {
		walk(f.Scope)
	}
	return slices.Sorted(func(yield func(string) bool) {
		for k := range set {
			if !yield(k) {
				return
			}
		}
	})
}

// served is one prefix a key is served under; known is false when a mount on its chain has a
// computed prefix (or the chain is cut).
type served struct {
	prefix string
	known  bool
}

// prefixes is every prefix key is served under, nil when no mount names it (it is served as it
// is). A key's fallback mounts count only when it has no other.
func (m *Mounts) prefixes(key string, depth int) []served {
	list := m.byScope[key]
	if len(list) == 0 {
		return nil
	}
	if depth >= mountDepth {
		return []served{{}}
	}
	use := list[:0:0]
	for _, f := range list {
		if !f.Fallback {
			use = append(use, f)
		}
	}
	if len(use) == 0 {
		use = list
	}
	var out []served
	for _, f := range use {
		if f.Unknown {
			out = append(out, served{})
			continue
		}
		up := []served{{known: true}}
		if f.Under != "" {
			if u := m.prefixes(f.Under, depth+1); u != nil {
				up = u
			}
		}
		for _, u := range up {
			if !u.known {
				out = append(out, served{})
				continue
			}
			out = append(out, served{prefix: joinPath(u.prefix, f.Prefix), known: true})
		}
	}
	slices.SortFunc(out, func(a, b served) int {
		if c := strings.Compare(a.prefix, b.prefix); c != 0 {
			return c
		}
		return cmpBool(a.known, b.known)
	})
	return slices.Compact(out)
}

// joinPath is a path prefix joined to a path: "" and "/" add nothing.
func joinPath(prefix, path string) string {
	p := strings.Trim(prefix, "/")
	rest := strings.Trim(path, "/")
	switch {
	case p == "":
		return "/" + rest
	case rest == "":
		return "/" + p
	}
	return "/" + p + "/" + rest
}

// Apply is f with each route anchor declared on a mounted key ([AnchorFact.Scope]) at the paths
// its mounts serve it at: one anchor per known prefix, of the route's grade; the route's own path,
// inferred, for a mount whose prefix is computed. A route on a key no mount names is left as it
// is. f itself when nothing changes, a copy otherwise.
func (m *Mounts) Apply(f *Fragment) *Fragment {
	if f == nil || len(m.byScope) == 0 {
		return f
	}
	var out []AnchorFact
	changed := false
	for i, a := range f.Anchors {
		var ss []served
		if a.Scope != "" && a.Kind == AnchorRoute {
			ss = m.prefixes(a.Scope, 0)
		}
		if ss == nil {
			if changed {
				out = append(out, a)
			}
			continue
		}
		if !changed {
			changed = true
			out = append(make([]AnchorFact, 0, len(f.Anchors)+len(ss)), f.Anchors[:i]...)
		}
		method, path, _ := strings.Cut(strings.TrimSpace(a.Name), " ")
		for _, s := range ss {
			b := a
			if s.known {
				b.Name = method + " " + joinPath(s.prefix, path)
			} else {
				b.Grade = Inferred
			}
			out = append(out, b)
		}
	}
	if !changed {
		return f
	}
	c := *f
	c.Anchors = out
	return &c
}
