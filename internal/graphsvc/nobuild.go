package graphsvc

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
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

// noBuild reports whether file p is one no build compiles: a compile that read its directory
// left it out (leftOut), it is outside every member of a workspace some pack named roots for, or its member named source roots and p is under none of them, nor under a root another member compiles from outside itself (an
// extra source folder in a sibling). Caller holds st.mu.
func (st *wsState) noBuild(p string) bool {
	if rec := st.files[p]; rec != nil && slices.ContainsFunc(rec.Exact, func(r fragRef) bool { return r.NoFacts && r.Digest == rec.Digest }) {
		return true // its pack says no build compiles it
	}
	if st.leftOut(p) {
		return true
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

// leftOutMargin is how much older than a report a file must be for the compile that wrote it to
// have read it (the racy window: an edit landing as the compile ran).
const leftOutMargin = 2 * time.Second

// leftOut reports whether code file p is one a passing compile read the tree of and left out: no
// build report ever covered it, and a report of its member covers files in its directory or below
// it, or files under the same source root its pack named, written after p last changed. That
// compile saw the file and did not compile it (an exclude in the build, as guava's POM keeps
// module-info.java out of its default compile, or a manifest's exclude glob that leaves a whole
// package out; a descriptor another compile takes): no build gives it facts. A file under a tree
// no report covers (tests a build without them skipped, under their own root) is not left out: a
// build that compiles them gives them facts. Caller holds st.mu.
func (st *wsState) leftOut(p string) bool {
	rec := st.files[p]
	if rec == nil || len(rec.Exact) > 0 || rec.Reported || st.reg == nil || len(st.reports) == 0 {
		return false
	}
	xs := st.reg.For(p)
	if !slices.ContainsFunc(xs, skipForExact) && !slices.ContainsFunc(xs, isCompiledOnly) {
		return false
	}
	d := memberOf(st.ws.Members, p)
	if d == "" {
		return false
	}
	idx := st.leftOutIndex()
	written, ok := idx[d+"\x00"+path.Dir(p)]
	if !ok {
		if r := st.rootOf(d, p); r != "" {
			written, ok = idx[d+"\x01"+r]
		}
	}
	if !ok || st.fromAnyReport(p) {
		return false
	}
	fi, err := os.Stat(filepath.Join(st.root, filepath.FromSlash(p)))
	return err == nil && fi.ModTime().Add(leftOutMargin).Before(written)
}

// leftOutIndex maps member and directory ("<member>\x00<dir>") to the newest written report of
// that member covering a file in the directory or below it (up to the member's own directory),
// and member and source root ("<member>\x01<root>") to the newest covering a file under that
// root. Built once per refresh. Caller holds st.mu.
func (st *wsState) leftOutIndex() map[string]time.Time {
	if st.leftDirs != nil {
		return st.leftDirs
	}
	idx := map[string]time.Time{}
	for _, r := range st.reports {
		if len(r.Lines) == 0 || r.Stamp == 0 {
			continue
		}
		fi, err := os.Stat(r.Path)
		if err != nil {
			continue
		}
		for q := range r.Lines {
			d := memberOf(st.ws.Members, q)
			if d == "" {
				continue
			}
			if root := st.rootOf(d, q); root != "" {
				if k := d + "\x01" + root; idx[k].Before(fi.ModTime()) {
					idx[k] = fi.ModTime()
				}
			}
			for dir := path.Dir(q); ; dir = path.Dir(dir) {
				k := d + "\x00" + dir
				if t, ok := idx[k]; ok && !t.Before(fi.ModTime()) {
					break // this directory and those above it are done
				}
				idx[k] = fi.ModTime()
				if dir == d || dir == "." || dir == "/" {
					break
				}
			}
		}
	}
	st.leftDirs = idx
	return idx
}

// rootOf is the longest source root member d's pack named that holds p, "" when none does (or
// none was named). A root "." (the whole workspace) is not one: it would join a member's main
// and test trees. Caller holds st.mu.
func (st *wsState) rootOf(d, p string) string {
	best := ""
	for _, r := range st.roots[d] {
		if r != "." && strings.HasPrefix(p, r+"/") && len(r) > len(best) {
			best = r
		}
	}
	return best
}
