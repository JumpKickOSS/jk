package graphsvc

import (
	"maps"
	"slices"

	"jumpkick.build/jk/internal/graph"
)

// A route prefix applied in another file (graph.Mounts): each file's syntactic fragments carry the
// mounts it makes and the router keys its routes are declared on (and the client wrappers it
// defines, and the wrapper keys its requests are passed to); the workspace's table of those
// mounts is applied to every fragment put in the linker (and every one it reads back), and when a
// file's mounts change, the files with routes on the keys that moved are put again from their
// cached fragments. Nothing is parsed again. The table is rebuilt from the file records, so a
// linker thawed from disk and the table agree.

// mountTable is the workspace's mount table, built from the file records when first asked with
// the files that declare routes on each key. Caller holds st.mu.
func (st *wsState) mountTable() *graph.Mounts {
	if st.mounts == nil {
		st.mounts, st.scoped = graph.NewMounts(), map[string]map[string]bool{}
		for p, rec := range st.files {
			if len(rec.Mounts) > 0 {
				st.mounts.Put(p, rec.Mounts)
			}
			st.scopeFiles(p, nil, rec.Scopes)
		}
	}
	return st.mounts
}

// scopeFiles moves file p from the keys it declared routes on (old) to those it does (now).
func (st *wsState) scopeFiles(p string, old, now []string) {
	for _, k := range old {
		if fs := st.scoped[k]; fs != nil {
			delete(fs, p)
			if len(fs) == 0 {
				delete(st.scoped, k)
			}
		}
	}
	for _, k := range now {
		if st.scoped[k] == nil {
			st.scoped[k] = map[string]bool{}
		}
		st.scoped[k][p] = true
	}
}

// forgetMounts drops a removed file's mounts and keys and links again the files whose routes they
// moved. Caller holds st.mu.
func (st *wsState) forgetMounts(p string, rec *fileRec) {
	if len(rec.Mounts) == 0 && len(rec.Scopes) == 0 {
		return
	}
	moved := st.mountTable().Remove(p)
	st.scopeFiles(p, rec.Scopes, nil)
	st.relink(moved, p)
}

// mounted is f with the mount table applied (f itself when it has no route on a mounted key).
// Caller holds st.mu.
func (st *wsState) mounted(f *graph.Fragment) *graph.Fragment { return st.mountTable().Apply(f) }

// noteMounts records what a file's new syntactic fragments say of mounts (the ones it makes, the
// keys its routes are declared on) and returns the keys whose prefixes that changed. Caller
// holds st.mu.
func (st *wsState) noteMounts(rec *fileRec, frags []*graph.Fragment) []string {
	var ms []graph.MountFact
	scopes := map[string]bool{}
	for _, f := range frags {
		if f == nil {
			continue
		}
		for _, m := range f.Mounts {
			m.File, m.Span = 0, graph.Span{}
			ms = append(ms, m)
		}
		for _, a := range f.Anchors {
			if a.Scope != "" {
				scopes[a.Scope] = true
			}
		}
		for _, r := range f.Requests {
			scopes[r.Scope] = true
		}
	}
	now := slices.Sorted(maps.Keys(scopes))
	t := st.mountTable()
	st.scopeFiles(rec.Path, rec.Scopes, now)
	rec.Scopes, rec.Mounts = now, ms
	return t.Put(rec.Path, ms)
}

// relink puts again, with the mount table applied, the syntactic fragments of every file but skip
// with a route on one of keys. Caller holds st.mu.
func (st *wsState) relink(keys []string, skip string) {
	if len(keys) == 0 || st.linker == nil {
		return
	}
	paths := map[string]bool{}
	for _, k := range keys {
		for p := range st.scoped[k] {
			paths[p] = p != skip
		}
	}
	for _, p := range slices.Sorted(maps.Keys(paths)) {
		rec := st.files[p]
		if !paths[p] || rec == nil {
			continue
		}
		for _, ref := range rec.Syn {
			if ref.Blob == "" {
				continue
			}
			f, err := st.loadUnit(ref.Unit, unitTier(ref.Unit))
			if err == nil {
				err = st.linker.Put(f)
			}
			if err != nil {
				st.svc.log.Warn("graph: linking a fragment again for a mount", "unit", ref.Unit, "err", err)
			}
		}
		st.ahead = true
	}
}
