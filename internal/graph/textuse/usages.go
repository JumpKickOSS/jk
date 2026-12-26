package textuse

import (
	"bytes"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graph/query"
)

// maxStrings bounds the strings a usages answer names.
const maxStrings = 40

// Usages is query.Usages with, for types of the workspace no code uses, the strings of the code
// under root that name one (Class.forName("shop.Inventory")): such a type is not unused for that
// answer alone. The files are read only then.
func Usages(g *graph.Graph, root, address string) query.UsagesResult {
	r := query.Usages(g, address)
	if len(r.Sites) > 0 || len(r.Targets) == 0 || root == "" {
		return r
	}
	type target struct {
		id, name, qualified string
		alone               bool // no other declared type has the name, so the name alone means it
	}
	var ts []target
	for _, n := range r.Targets {
		if !n.Declared() || !isType(n.Kind) {
			return r
		}
		s, err := graph.ParseSymbol(n.ID)
		if err != nil {
			return r
		}
		named, _ := g.Find(n.Name, 0)
		ts = append(ts, target{n.ID, n.Name, s.Qualified(), !slices.ContainsFunc(named, func(o graph.Node) bool {
			return o.Name == n.Name && o.ID != n.ID && isType(o.Kind)
		})})
	}
	var files []string
	g.Nodes(func(n graph.Node) bool {
		if n.Type == graph.FileNode && n.File != "" && n.Tier != graph.Outline {
			files = append(files, n.File)
		}
		return true
	})
	slices.Sort(files)
	for _, f := range files {
		b := Read(root, f)
		if b == nil {
			continue
		}
		var ranges []syntactic.Range // read once a spelling is found
		read := false
		for _, t := range ts {
			for _, u := range InStrings(b, t.name, "", true, false, nil) {
				if !names(b, u.At, u.At+len(t.name), t.qualified, t.alone) {
					continue
				}
				if !read {
					read = true
					ranges, _, _ = syntactic.StringRanges(f, b)
				}
				if !InRanges(ranges, u.At, u.At+len(t.name)) {
					continue
				}
				if len(r.Strings) == maxStrings {
					r.MoreStrings = true
					return r
				}
				start := bytes.LastIndexByte(b[:u.At], '\n') + 1
				line, col := bytes.Count(b[:u.At], []byte("\n"))+1, u.At-start+1
				r.Strings = append(r.Strings, query.StringUse{Target: t.id, File: f, Span: graph.SpanOn(line, col, col+len(t.name))})
			}
		}
	}
	return r
}

// names reports whether the name at [s, e) of b means the type whose qualified name is qualified,
// by what is written before it: a tail of that name (shop.Inventory, Shop$Inventory), or nothing
// when the name alone means it.
func names(b []byte, s, e int, qualified string, alone bool) bool {
	k := s
	for k > 0 && (NameByte(b[k-1]) || b[k-1] == '.' || b[k-1] == '$') {
		k--
	}
	if k == s {
		return alone
	}
	written := strings.ReplaceAll(string(b[k:e]), "$", ".")
	return qualified == written || strings.HasSuffix(qualified, "."+written) || strings.HasSuffix(qualified, "/"+written)
}

func isType(k graph.DeclKind) bool {
	return k == graph.KindType || k == graph.KindInterface || k == graph.KindEnum
}
