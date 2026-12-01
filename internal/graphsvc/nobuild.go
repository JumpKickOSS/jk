package graphsvc

import (
	"path"
	"slices"
	"strings"
)

// Files no build compiles. A pack may name each member's source roots (member/read's
// sourceRoots): the directories whose files its builds compile. A code file of such a member
// under none of them (a resource that is source text, as a test fixture under a resources
// folder) is one no build compiles: its syntactic facts are all it will ever have, so it is not
// stale, not awaiting a compile, and not against an answer's completeness (graph.Coverage's
// NoBuild). A member whose pack named no roots keeps the old rule: every code file may be
// compiled. The roots are kept in the table, so a daemon that has not planned the workspace yet
// still knows them.
//
// Once some pack named roots (the workspace was planned), a code file outside every member is
// one no build compiles too: no build of this workspace reaches it (a module an import left
// out, say one a Maven profile adds only on another JDK). Answers name such files; a use found
// there is shown and does not keep them from being complete.

// noteRoots records the source roots w's members name, workspace-relative; a member that names
// none keeps what was recorded. Caller holds st.mu.
func (st *wsState) noteRoots(w Workspace) {
	for _, m := range w.Members {
		if m.SourceRoots == nil {
			continue
		}
		d := cleanDir(m.Dir)
		roots := make([]string, 0, len(m.SourceRoots))
		for _, r := range m.SourceRoots {
			if rel, ok := rootUnder(d, r); ok {
				roots = append(roots, rel)
			}
		}
		slices.Sort(roots)
		roots = slices.Compact(roots)
		if old, ok := st.roots[d]; ok && slices.Equal(old, roots) {
			continue
		}
		if st.roots == nil {
			st.roots = map[string][]string{}
		}
		st.roots[d] = roots
	}
}

// rootUnder is root r of member dir d as a workspace-relative path; false when it climbs out of
// the workspace (no file the graph walks is under it) or is not a relative path.
func rootUnder(d, r string) (string, bool) {
	r = strings.ReplaceAll(r, "\\", "/")
	if r == "" || path.IsAbs(r) || strings.Contains(r, ":") {
		return "", false
	}
	p := path.Clean(path.Join(d, r))
	if p == ".." || strings.HasPrefix(p, "../") {
		return "", false
	}
	return p, true
}

// noBuild reports whether file p is one no build compiles: it is outside every member of a
// workspace some pack named roots for, or its member named source roots and p is under none of them, nor under a root another member compiles from outside itself (an
// extra source folder in a sibling). Caller holds st.mu.
func (st *wsState) noBuild(p string) bool {
	if rec := st.files[p]; rec != nil && slices.ContainsFunc(rec.Exact, func(r fragRef) bool { return r.NoFacts && r.Digest == rec.Digest }) {
		return true // its pack says no build compiles it
	}
	if len(st.roots) == 0 {
		return false
	}
	d := memberOf(st.ws.Members, p)
	if d == "" && len(st.ws.Members) > 0 {
		return true // outside every member of a planned workspace
	}
	if _, ok := st.roots[d]; !ok {
		return false
	}
	for _, roots := range st.roots {
		for _, r := range roots {
			if r == "." || p == r || strings.HasPrefix(p, r+"/") {
				return false
			}
		}
	}
	return true
}

// noBuildSet is every file of the graph no build compiles, computed once between refreshes
// (refresh drops it). Caller holds st.mu.
func (st *wsState) noBuildSet() map[string]bool {
	if st.noBuildFiles != nil {
		return st.noBuildFiles
	}
	set := map[string]bool{}
	for p := range st.files {
		if st.noBuild(p) {
			set[p] = true
		}
	}
	st.noBuildFiles = set
	return set
}
