package refactor

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/graphsvc"
)

// buildScope is the members a refactoring compiles to see every use and to check its edits.
type buildScope struct {
	members []string // nil: every member
	names   []string // the names whose spelling chose them
	through bool     // with those that use what a renamed type holds without spelling it
}

// describe is how an answer names the scope after "build #n".
func (s buildScope) describe() string {
	if s.members == nil {
		return ""
	}
	return " (of the " + count(len(s.members), "member") + " whose files spell " + strings.Join(quoteAll(s.names), " or ") + map[bool]string{true: " or use what it holds"}[s.through] + ")"
}

// with is s and the members dirs, of a workspace of all members.
func (s buildScope) with(dirs []string, all int) buildScope {
	if s.members == nil {
		return s
	}
	ms := slices.Clone(s.members)
	for _, d := range dirs {
		if !slices.Contains(ms, d) {
			ms = append(ms, d)
			s.through = true
		}
	}
	if len(ms) >= all {
		return buildScope{}
	}
	slices.Sort(ms)
	s.members = ms
	return s
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

func quoteAll(s []string) []string {
	out := make([]string, len(s))
	for i, x := range s {
		out[i] = "`" + x + "`"
	}
	return out
}

// scopeFor is the members a refactoring of address must compile, from graph v before any build:
// when every declaration address names is in a language whose uses spell the name
// (protocol.RefactorRules.UsesSpellName), the members holding a file whose text contains one of
// the names involved (the declaration's, its companions', and to with its companions'; matched
// ignoring case, as a substring: a superset), plus the declarations' own members. Every other
// member's files cannot use the declaration, nor be changed in meaning by the new name. Else,
// or when that is every member, every member. Only a rename is scoped: a delete can break a
// value that uses the declaration without naming it or its owner (a lambda passed to a method
// implements an interface its file never spells), so it builds every member.
func scopeFor(v graphsvc.View, address, to string) buildScope {
	if v.Graph == nil {
		return buildScope{}
	}
	nodes, _ := query.Resolve(v.Graph, normAddress(address))
	nodes = slices.DeleteFunc(nodes, func(n graph.Node) bool { return !n.Declared() || n.Type != graph.SymbolNode })
	if len(nodes) == 0 {
		return buildScope{}
	}
	var names []string
	add := func(s string) {
		if s != "" && !slices.Contains(names, s) {
			names = append(names, s)
		}
	}
	if i := strings.LastIndexByte(to, '.'); i >= 0 {
		to = to[i+1:]
	}
	var decl []string
	for _, n := range nodes {
		r := rulesFor(v.Refactor, n.ID)
		if r == nil || !r.UsesSpellName {
			return buildScope{}
		}
		for _, name := range []string{n.Name, strings.TrimSpace(to)} {
			add(name)
			if r.Hyphenated {
				add(hyphenated(name))
			}
			for _, c := range r.Companions {
				if c.Of == string(n.Kind) && name != "" {
					add(companionName(c.Name, name))
				}
			}
		}
		decl = append(decl, n.File)
	}
	var paths []string
	v.Graph.Nodes(func(n graph.Node) bool {
		if n.Type == graph.FileNode && n.File != "" {
			paths = append(paths, n.File)
		}
		return true
	})
	for _, ps := range v.Uncompiled {
		paths = append(paths, ps...)
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)
	hits := append(spelling(v.Root, paths, names), decl...)
	ms := members(v.Members, hits)
	if len(ms) == 0 || len(ms) >= len(v.Members) {
		return buildScope{}
	}
	return buildScope{members: ms, names: names}
}

// spelling is the paths (under root) whose text contains one of names, ignoring case; a file
// that cannot be read counts as containing them.
func spelling(root string, paths, names []string) []string {
	lower := make([][]byte, len(names))
	for i, n := range names {
		lower[i] = bytes.ToLower([]byte(n))
	}
	hit := make([]bool, len(paths))
	var wg sync.WaitGroup
	next := make(chan int)
	for range runtime.GOMAXPROCS(0) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(paths[i])))
				if err != nil {
					hit[i] = true
					continue
				}
				b = bytes.ToLower(b)
				hit[i] = slices.ContainsFunc(lower, func(n []byte) bool { return bytes.Contains(b, n) })
			}
		}()
	}
	for i := range paths {
		next <- i
	}
	close(next)
	wg.Wait()
	var out []string
	for i, p := range paths {
		if hit[i] {
			out = append(out, p)
		}
	}
	return out
}
