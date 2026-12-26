package graphsvc

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// reasonIgnoredCompiled is why a file the project's ignore files name is unread when a build
// compiles it.
const reasonIgnoredCompiled = "ignored by .gitignore, but a build compiles it"

// compiledIgnored are the files the project's ignore files name (not sources: the walk does not
// read them, and answers do not count them) that a pack's word says a build compiles: a fact
// report's line or an exact answer's fragment covers them. Such a file can hold a use no answer
// saw, so answers count it as unread (a gitignored generated file of a package, say). A file a
// pack names that the walk left out for another reason (a hidden or pack-skipped directory) is
// not counted, as before. Sorted by path. Caller holds st.mu.
func (st *wsState) compiledIgnored() []graph.UnreadFile {
	if len(st.ign) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []graph.UnreadFile
	add := func(p string) {
		if seen[p] || st.files[p] != nil {
			return
		}
		seen[p] = true
		if !st.ign.Ignored(p) {
			return
		}
		if fi, err := os.Stat(filepath.Join(st.root, filepath.FromSlash(p))); err != nil || !fi.Mode().IsRegular() {
			return
		}
		out = append(out, graph.UnreadFile{Path: p, Reason: reasonIgnoredCompiled})
	}
	for _, r := range st.reports {
		for _, p := range r.Unasked {
			add(p)
		}
	}
	for _, ps := range st.unasked {
		for _, p := range ps {
			add(p)
		}
	}
	slices.SortFunc(out, func(a, b graph.UnreadFile) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// noteUnasked keeps the untracked files a member's exact answer from pack covered (parts by
// path) and brings the unread list up to date with them. Caller holds st.mu.
func (st *wsState) noteUnasked(dir, pack string, parts map[string]*graph.Fragment) {
	var ps []string
	for p := range parts {
		if st.files[p] == nil {
			ps = append(ps, p)
		}
	}
	slices.Sort(ps)
	key := dir + "\x00" + pack
	if slices.Equal(ps, st.unasked[key]) {
		return
	}
	if st.unasked == nil {
		st.unasked = map[string][]string{}
	}
	if len(ps) == 0 {
		delete(st.unasked, key)
	} else {
		st.unasked[key] = ps
	}
	// A new list: the published graph may hold the old one.
	unread := make([]graph.UnreadFile, 0, len(st.unread))
	for _, u := range st.unread {
		if u.Reason != reasonIgnoredCompiled {
			unread = append(unread, u)
		}
	}
	unread = append(unread, st.compiledIgnored()...)
	slices.SortFunc(unread, func(a, b graph.UnreadFile) int { return strings.Compare(a.Path, b.Path) })
	st.unread = unread
}
