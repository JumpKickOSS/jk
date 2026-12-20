package refactor

import (
	"regexp"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
)

// assigned takes with field f (declared in parent) the parameters and locals the rules' Assigned
// companions name for it whose whole value is assigned to it within parent: a constructor's or a
// setter's this.owner = owner), and those declared by the field's own name. take is called for
// each, with its new name, the declaration it is in, and how it goes with the field. The others of those names within parent are left as they are (p.Left): one not so
// assigned, or one whose new name its scope declares already.
func (p *Plan) assigned(g *graph.Graph, fs *files, f, parent graph.Node, rules *protocol.RefactorRules, to string, take func(n graph.Node, now, in, how string)) {
	type rule struct {
		want, now string
		between   *regexp.Regexp
	}
	rs := map[graph.DeclKind]rule{}
	for _, c := range rules.Companions {
		if c.Of != string(f.Kind) || c.Assigned == "" || c.ParentSubkind != "" && c.ParentSubkind != parent.Subkind {
			continue
		}
		re, err := regexp.Compile(`^(?:` + c.Assigned + `)$`)
		if err != nil {
			continue
		}
		rs[graph.DeclKind(c.Kind)] = rule{companionName(c.Name, f.Name), companionName(c.Name, to), re}
	}
	if len(rs) == 0 || parent.File == "" || !parent.Extent.Known() {
		return
	}
	inParent := func(s graph.Span) bool { return spanWithin(parent.Extent, s) }
	edges := g.FileEdges(parent.File)
	isAssigned := map[string]bool{}
	for _, w := range g.Occurrences(f.ID) {
		if w.Rel != graph.RelWrite || w.Grade != graph.Bound || w.File != parent.File || !inParent(w.Span) {
			continue
		}
		line, ok := fs.line(w.File, w.Span.Start.Line)
		if !ok || w.Span.End.Line != w.Span.Start.Line {
			continue
		}
		for _, x := range edges {
			s := x.Span
			if x.Rel != graph.RelRead || x.Grade != graph.Bound || s.Start.Line != w.Span.Start.Line || s.End.Line != s.Start.Line ||
				s.Start.Col < w.Span.End.Col || s.End.Col-1 > len(line) {
				continue
			}
			n, ok := g.Node(x.To)
			r, known := rs[n.Kind]
			if !ok || !known || n.Name != r.want {
				continue
			}
			if r.between.MatchString(line[w.Span.End.Col-1:s.Start.Col-1]) && endsExpression(line[s.End.Col-1:]) {
				isAssigned[n.ID] = true
			}
		}
	}
	decls := g.FileDecls(parent.File)
	for _, n := range decls {
		r, known := rs[n.Kind]
		if !known || n.Name != r.want || !inParent(n.Span) {
			continue
		}
		scope := enclosing(g, decls, n)
		if pn, ok := g.Node(n.Parent); ok && scope.ID == "" {
			scope = pn // declared outside its parent's extent: a compact constructor's parameter
		}
		in := scope.Label()
		if d := descriptors(scope.ID); scope.Kind == graph.KindConstructor && len(d) > 0 {
			in = strings.Replace(in, "."+d[len(d)-1].Name, "", 1) // Acct(String): written as its type's name
		}
		switch {
		case n.File == f.File && n.Span == f.Span:
			// Declared by the field's own name (a record's compact constructor's implicit
			// parameter is its component): the edit of that name renames it, so its uses follow.
			take(n, r.now, in, "declared by it")
		case !isAssigned[n.ID]:
			p.Left = append(p.Left, LeftLocal{Name: n.Name, In: in, Why: "not assigned to the field"})
		case declaresIn(decls, scope, r.now):
			p.Left = append(p.Left, LeftLocal{Name: n.Name, In: in, Why: r.now + " is declared there already"})
		default:
			take(n, r.now, in, "assigned to it")
		}
	}
}

// namesakesElsewhere names, as left as they are (p.Left), the parameters and locals outside parent
// named as field f is, of the kinds the rules' Assigned companions take, declared on a line the
// rename edits: String owner = account.getHolder(). The rename takes none of them (their names are
// their scopes' own), and an answer that did not say so left agents grepping for the old name
// after every field rename on the agent bench (smoke-rename-field, r75b).
func (p *Plan) namesakesElsewhere(g *graph.Graph, f, parent graph.Node, rules *protocol.RefactorRules) {
	kinds := map[graph.DeclKind]string{}
	for _, c := range rules.Companions {
		if c.Of == string(f.Kind) && c.Assigned != "" && (c.ParentSubkind == "" || c.ParentSubkind == parent.Subkind) {
			kinds[graph.DeclKind(c.Kind)] = companionName(c.Name, f.Name)
		}
	}
	if len(kinds) == 0 {
		return
	}
	var files []string
	for file := range p.Edits {
		if file != parent.File {
			files = append(files, file)
		}
	}
	slices.Sort(files)
	for _, file := range files {
		lines := map[int]bool{}
		for _, e := range p.Edits[file] {
			lines[e.Span.Start.Line] = true
		}
		decls := g.FileDecls(file)
		for _, n := range decls {
			if want, ok := kinds[n.Kind]; !ok || n.Name != want || !lines[n.Span.Start.Line] {
				continue
			}
			p.Left = append(p.Left, LeftLocal{Name: n.Name, In: enclosing(g, decls, n).Label(), Why: "named like it, outside " + parent.Label()})
		}
	}
}

// endsExpression reports whether rest, what follows a read on its line, leaves the read the whole
// value: nothing, or a statement's or a list's end.
func endsExpression(rest string) bool {
	rest = strings.TrimSpace(rest)
	return rest == "" || strings.ContainsRune(";,)}", rune(rest[0]))
}

// spanWithin reports whether s lies in extent.
func spanWithin(extent, s graph.Span) bool {
	return extent.Known() && s.Known() && !s.Start.Less(extent.Start) && !extent.End.Less(s.End)
}

// enclosing is the declaration n is in: its parent when the facts give one whose extent holds it,
// else the innermost function, method or constructor of decls (its file's) that does.
func enclosing(g *graph.Graph, decls []graph.Node, n graph.Node) graph.Node {
	if p, ok := g.Node(n.Parent); ok && spanWithin(p.Extent, n.Span) {
		return p
	}
	var best graph.Node
	for _, d := range decls {
		switch d.Kind {
		case graph.KindFunction, graph.KindMethod, graph.KindConstructor:
		default:
			continue
		}
		if spanWithin(d.Extent, n.Span) && (best.ID == "" || spanWithin(best.Extent, d.Extent)) {
			best = d
		}
	}
	return best
}

// declaresIn reports whether a declaration named name lies within scope (all of decls when scope
// is unknown: a name taken anywhere in the file then counts).
func declaresIn(decls []graph.Node, scope graph.Node, name string) bool {
	for _, d := range decls {
		if d.Name == name && d.ID != scope.ID && (scope.ID == "" || spanWithin(scope.Extent, d.Span)) {
			return true
		}
	}
	return false
}
