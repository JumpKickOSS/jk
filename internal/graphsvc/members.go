package graphsvc

import (
	"slices"
	"strings"
)

// memberIndex finds the member holding a path by the path's own directories, whatever the number
// of members: a refresh asks it of every file and every report line.
type memberIndex struct {
	at map[string][]Member // by clean directory, in the workspace's order
}

func indexMembers(ms []Member) *memberIndex {
	x := &memberIndex{at: make(map[string][]Member, len(ms))}
	for _, m := range ms {
		d := cleanDir(m.Dir)
		x.at[d] = append(x.at[d], m)
	}
	return x
}

// find is the nearest member holding the slash path p that ok takes, and its clean directory.
func (x *memberIndex) find(p string, ok func(Member) bool) (Member, string, bool) {
	for d := range dirsUp(p) {
		for _, m := range x.at[d] {
			if ok == nil || ok(m) {
				return m, d, true
			}
		}
	}
	return Member{}, "", false
}

// dirsUp yields p itself, each directory above it, nearest first, then "." (the workspace root).
func dirsUp(p string) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		for d := p; d != "."; {
			if !yield(d) {
				return
			}
			i := strings.LastIndexByte(d, '/')
			if i <= 0 {
				break
			}
			d = d[:i]
		}
		yield(".")
	}
}

// members is w's member index: the one resolve made, or one made now (a Workspace a test built).
func (w Workspace) members() *memberIndex {
	if w.index != nil {
		return w.index
	}
	return indexMembers(w.Members)
}

// memberOf is the member (by Dir) holding the slash path p: the longest Dir that is "." or a
// prefix directory of p; "" when none.
func (w Workspace) memberOf(p string) string {
	_, d, _ := w.members().find(p, nil)
	return d
}

// memberAt is the member holding the slash path p (the longest Dir); ok false when none does.
func (w Workspace) memberAt(p string) (Member, bool) {
	m, _, ok := w.members().find(p, nil)
	return m, ok
}

// exactMemberOf is the member (by Dir) whose exact pass reads the slash path p: the nearest
// member holding p that takes it ([Workspace.takes]), else the one holding it (memberOf).
func (w Workspace) exactMemberOf(p string) string {
	if len(w.Suffixes) > 0 {
		if d, ok := w.takerOf(p); ok {
			return d
		}
	}
	return w.memberOf(p)
}

// takerOf is the nearest member holding p that takes it; ok false when none does.
func (w Workspace) takerOf(p string) (dir string, ok bool) {
	_, dir, ok = w.members().find(p, func(m Member) bool { return w.takes(m, p) })
	return dir, ok
}

// takes reports whether a pack of m builds file p: a pack that says nothing of its sources'
// names takes every file, one that does takes the names ending so.
func (w Workspace) takes(m Member, p string) bool {
	for _, pk := range m.Packs {
		sfx, ok := w.Suffixes[pk]
		if !ok || slices.ContainsFunc(sfx, func(s string) bool { return strings.HasSuffix(p, s) }) {
			return true
		}
	}
	return false
}

// untaken reports whether no member holding p builds it, at least one holding it and each of
// their packs saying what it takes: a file of a language none of them builds (a documentation
// site's scripts in a workspace that builds only its server).
func (w Workspace) untaken(p string) bool {
	if len(w.Suffixes) == 0 || w.memberOf(p) == "" {
		return false
	}
	_, ok := w.takerOf(p)
	return !ok
}
