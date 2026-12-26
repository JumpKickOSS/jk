package graphsvc

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/srctree"
	"jumpkick.build/jk/protocol"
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
		var filters []protocol.SourceFilter
		for _, f := range m.SourceFilters {
			if rel, ok := rootUnder(d, f.Root); ok {
				f.Root = rel
				filters = append(filters, f)
			}
		}
		if old, ok := st.roots[d]; ok && slices.Equal(old, roots) && slices.EqualFunc(st.filters[d], filters, sameFilter) {
			continue
		}
		if st.roots == nil {
			st.roots = map[string][]string{}
		}
		st.roots[d] = roots
		if len(filters) == 0 {
			delete(st.filters, d)
		} else {
			if st.filters == nil {
				st.filters = map[string][]protocol.SourceFilter{}
			}
			st.filters[d] = filters
		}
		st.noBuildFiles, st.rootIdx = nil, nil
	}
}

func sameFilter(a, b protocol.SourceFilter) bool {
	return a.Root == b.Root && slices.Equal(a.Ext, b.Ext) && slices.Equal(a.Include, b.Include) && slices.Equal(a.Exclude, b.Exclude)
}

// sourceRoot is a source root a member named, with the filters of that member over it, compiled.
type sourceRoot struct {
	member string
	rules  []sourceRule
}

type sourceRule struct {
	ext              []string
	include, exclude []srctree.Glob
}

// sourceRoots is every source root the members named, by its path: what holds a file is found by
// the file's own directories, whatever the number of members. Caller holds st.mu.
func (st *wsState) sourceRoots() map[string][]sourceRoot {
	if st.rootIdx != nil {
		return st.rootIdx
	}
	globs := func(gs []string) (out []srctree.Glob) {
		for _, g := range gs {
			out = append(out, srctree.CompileGlob(g))
		}
		return out
	}
	st.rootIdx = map[string][]sourceRoot{}
	for d, roots := range st.roots {
		for _, r := range roots {
			sr := sourceRoot{member: d}
			for _, f := range st.filters[d] {
				if f.Root == r {
					sr.rules = append(sr.rules, sourceRule{ext: f.Ext, include: globs(f.Include), exclude: globs(f.Exclude)})
				}
			}
			st.rootIdx[r] = append(st.rootIdx[r], sr)
		}
	}
	return st.rootIdx
}

// takes reports whether the root, at path r, takes file p under it: no filter over it governs p's
// extension, or one of them takes it (an include it matches, when there is any, and no exclude).
func (sr sourceRoot) takes(r, p string) bool {
	if len(sr.rules) == 0 {
		return true
	}
	rel := p
	if r != "." {
		rel = strings.TrimPrefix(p, r+"/")
	}
	segs := strings.Split(rel, "/")
	hit := func(g srctree.Glob) bool { return g.Match(segs) }
	governed := false
	for _, f := range sr.rules {
		if len(f.ext) > 0 && !slices.ContainsFunc(f.ext, func(x string) bool { return strings.HasSuffix(p, x) }) {
			continue
		}
		governed = true
		if (len(f.include) == 0 || slices.ContainsFunc(f.include, hit)) && !slices.ContainsFunc(f.exclude, hit) {
			return true
		}
	}
	return !governed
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
// left it out (leftOut), it is outside every member of a workspace some pack named roots for, or
// its member named source roots and p is under none of them that takes it (a root whose filters
// leave it out does not: a build's declared source excludes), nor under a root another member
// compiles from outside itself (an extra source folder in a sibling). It holds whoever built the
// member and whenever: no report is needed. Caller holds st.mu.
func (st *wsState) noBuild(p string) bool {
	if rec := st.files[p]; rec != nil && slices.ContainsFunc(rec.Exact, func(r fragRef) bool { return r.NoFacts && r.Digest == rec.Digest }) {
		return true // its pack says no build compiles it
	}
	if st.leftOut(p) || st.ws.untaken(p) {
		return true
	}
	if len(st.roots) == 0 {
		return false
	}
	d := st.ws.memberOf(p)
	if d == "" && len(st.ws.Members) > 0 {
		return true // outside every member of a planned workspace
	}
	if _, ok := st.roots[d]; !ok {
		return false
	}
	idx := st.sourceRoots()
	for r := range dirsUp(p) {
		if slices.ContainsFunc(idx[r], func(sr sourceRoot) bool { return sr.takes(r, p) }) {
			return false
		}
	}
	return true // under no root, or left out by every root's filters it is under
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
// it, or files under the same source root its pack named, written after p last changed and came to
// its path (fileRec.Since: a move keeps the old modification time). That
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
	if !slices.ContainsFunc(xs, readsCode) && !slices.ContainsFunc(xs, isCompiledOnly) {
		return false
	}
	d := st.ws.memberOf(p)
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
	if !ok || time.Unix(0, rec.Since).After(written) || len(st.coveredBy(p)) > 0 {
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
		if len(r.Lines) == 0 || !r.read() || r.Written.IsZero() {
			continue
		}
		written := r.Written
		for q := range r.Lines {
			d := st.ws.memberOf(q)
			if d == "" {
				continue
			}
			if root := st.rootOf(d, q); root != "" {
				if k := d + "\x01" + root; idx[k].Before(written) {
					idx[k] = written
				}
			}
			for dir := path.Dir(q); ; dir = path.Dir(dir) {
				k := d + "\x00" + dir
				if t, ok := idx[k]; ok && !t.Before(written) {
					break // this directory and those above it are done
				}
				idx[k] = written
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
	idx := st.sourceRoots()
	for r := range dirsUp(path.Dir(p)) {
		if r != "." && slices.ContainsFunc(idx[r], func(sr sourceRoot) bool { return sr.member == d }) {
			return r
		}
	}
	return ""
}
