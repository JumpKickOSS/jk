package graphsvc

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// reasonIgnoredCompiled is why a file the project's ignore files name is unread when a build
// compiles it.
const reasonIgnoredCompiled = "ignored by .gitignore, but a build compiles it"

// reasonOutside is why a file a pack gave facts of is unread when its member's graph cannot hold it
// (one of another member's testdata, say, or over the size bound).
const reasonOutside = "a build compiles it, but the graph does not hold it where it is"

// compiledIgnored are the files the project's ignore files name (not sources: the walk does not
// read them, and answers do not count them) that a pack's word says a build compiles: a fact
// report's line or an exact answer's fragment covers them. Such a file can hold a use no answer
// saw, so answers count it as unread. A file a pack names that the walk left out for another
// reason (a hidden or pack-skipped directory) is counted only where the pack gave facts of it. (A
// file with facts is one of the graph's where it can be: takeOutside.) Sorted by path. Caller
// holds st.mu.
func (st *wsState) compiledIgnored() []graph.UnreadFile {
	seen := map[string]bool{}
	var out []graph.UnreadFile
	add := func(p string, facts bool) {
		if seen[p] || st.files[p] != nil {
			return
		}
		seen[p] = true
		reason := reasonIgnoredCompiled
		if !st.ign.Ignored(p) {
			if !facts {
				return
			}
			reason = reasonOutside
		}
		if fi, err := os.Stat(filepath.Join(st.root, filepath.FromSlash(p))); err != nil || !fi.Mode().IsRegular() {
			return
		}
		out = append(out, graph.UnreadFile{Path: p, Reason: reason})
	}
	for _, r := range st.reports {
		for _, p := range r.Unasked {
			add(p, false)
		}
	}
	for _, ps := range st.unasked {
		for p, facts := range ps {
			add(p, facts)
		}
	}
	slices.SortFunc(out, func(a, b graph.UnreadFile) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// noteUnasked keeps the untracked files a member's exact answer from pack covered (parts by
// path; kept those it covered as the answer before did) and brings the unread list up to date with
// them. Caller holds st.mu.
func (st *wsState) noteUnasked(dir, pack string, parts map[string]*graph.Fragment, kept map[string]bool) {
	ps := map[string]bool{} // whether with facts
	for p, part := range parts {
		if st.files[p] == nil {
			ps[p] = !noFacts(part)
		}
	}
	key := dir + "\x00" + pack
	// A fragment kept covers the files its answer did, the untracked ones named beside the others'.
	again := map[string]bool{}
	if len(st.unasked[key]) > 0 {
		for p := range kept {
			if rec := st.files[p]; rec != nil {
				for _, r := range rec.Exact {
					if r.Pack == pack {
						for _, more := range r.RawMore {
							again[more] = true
						}
					}
				}
			}
		}
	}
	for p, facts := range st.unasked[key] {
		if (kept[p] || again[p]) && st.files[p] == nil {
			ps[p] = facts
		}
	}
	if maps.Equal(ps, st.unasked[key]) {
		return
	}
	if st.unasked == nil {
		st.unasked = map[string]map[string]bool{}
	}
	if len(ps) == 0 {
		delete(st.unasked, key)
	} else {
		st.unasked[key] = ps
	}
	// A new list: the published graph may hold the old one.
	unread := make([]graph.UnreadFile, 0, len(st.unread))
	for _, u := range st.unread {
		if u.Reason != reasonIgnoredCompiled && u.Reason != reasonOutside {
			unread = append(unread, u)
		}
	}
	unread = append(unread, st.compiledIgnored()...)
	slices.SortFunc(unread, func(a, b graph.UnreadFile) int { return strings.Compare(a.Path, b.Path) })
	st.unread = unread
}
