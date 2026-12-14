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
//
// It holds the client wrappers too (MountFact.Client): a request whose path is passed to a
// wrapper another file defines ([RequestFact]) is put under the wrapper's prefix, through the
// chain of wrappers it is handed on to, with the method the wrapper fixes.
type Mounts struct {
	byUnit  map[string][]MountFact
	byScope map[string][]MountFact
	clients map[string][]MountFact
}

// mountDepth bounds a chain of mounts (a cycle is cut there, its prefixes unknown).
const mountDepth = 16

// NewMounts is an empty table.
func NewMounts() *Mounts {
	return &Mounts{byUnit: map[string][]MountFact{}, byScope: map[string][]MountFact{}, clients: map[string][]MountFact{}}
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
			t := m.table(f)
			t[f.Scope] = append(t[f.Scope], f)
		}
	}
	return m.affected(append(slices.Clone(old), keep...))
}

// Remove drops unit's mounts and returns the keys whose prefixes may have changed, as Put does.
func (m *Mounts) Remove(unit string) []string { return m.Put(unit, nil) }

// table is the map f belongs in: the client wrappers' or the routers'.
func (m *Mounts) table(f MountFact) map[string][]MountFact {
	if f.Client {
		return m.clients
	}
	return m.byScope
}

func (m *Mounts) drop(ms []MountFact) {
	for _, f := range ms {
		t := m.table(f)
		list := t[f.Scope]
		if i := slices.Index(list, f); i >= 0 {
			list = slices.Delete(list, i, i+1)
		}
		if len(list) == 0 {
			delete(t, f.Scope)
		} else {
			t[f.Scope] = list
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
		for _, t := range []map[string][]MountFact{m.byScope, m.clients} {
			for s, list := range t {
				for _, f := range list {
					if f.Under == k {
						walk(s)
						break
					}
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
	if f == nil {
		return f
	}
	f = m.applyClients(f)
	if len(m.byScope) == 0 {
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

// requested is one way a client wrapper's key is reached: the path prefix its requests get (a
// path as a route's is written, "" for none) and the method it fixes ("" for the caller's).
type requested struct {
	prefix, method string
}

// requests is every way the wrapper keyed key puts a request, nil when no client wrapper
// resolves it: a computed prefix (Unknown) or a chain cut is no way.
func (m *Mounts) requests(key string, depth int) []requested {
	list := m.clients[key]
	if len(list) == 0 || depth >= mountDepth {
		return nil
	}
	var out []requested
	for _, f := range list {
		if f.Unknown {
			continue
		}
		if f.Under == "" {
			out = append(out, requested{prefix: f.Prefix, method: f.Method})
			continue
		}
		for _, u := range m.requests(f.Under, depth+1) {
			r := requested{prefix: joinPath(u.prefix, f.Prefix), method: f.Method}
			if r.method == "" {
				r.method = u.method
			}
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b requested) int {
		if c := strings.Compare(a.prefix, b.prefix); c != 0 {
			return c
		}
		return strings.Compare(a.method, b.method)
	})
	return slices.Compact(out)
}

// applyClients is f with each request through a client wrapper ([RequestFact]) a route mention
// under the wrapper's prefix, with its method, once per way the wrapper requests; a request no
// wrapper resolves is dropped (its path is the wrapper's to complete, and alone it would be a
// false lead). f itself when it has none.
func (m *Mounts) applyClients(f *Fragment) *Fragment {
	if len(f.Requests) == 0 {
		return f
	}
	out := slices.Clone(f.Mentions)
	for _, r := range f.Requests {
		method, path, _ := strings.Cut(strings.TrimSpace(r.Text), " ")
		for _, w := range m.requests(r.Scope, 0) {
			mt := method
			if w.method != "" {
				mt = w.method
			}
			out = append(out, Mention{From: r.From, Kind: MentionAnchor, AnchorKind: AnchorRoute, Text: mt + " " + joinPath(w.prefix, path),
				Rel: RelUses, File: r.File, Span: r.Span})
		}
	}
	c := *f
	c.Mentions, c.Requests = out, nil
	return &c
}
