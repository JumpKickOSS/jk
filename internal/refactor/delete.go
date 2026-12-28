package refactor

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// deletion is a safe delete's plan: the line ranges each file loses, or the files it removes.
type deletion struct {
	Address string
	Symbols []graph.Node
	cuts    map[string][][2]int // path → [first, last] lines, 1-based inclusive
	remove  []string            // files removed whole
	imports map[string][]string // path → the packages whose import goes with it, only it using them there
	changes []fileChange        // the files as planned from, and as they will read
}

// planDelete computes the safe delete of address (every overload of a method; kind narrows the
// address to methods, fields or types) from g's exact facts, or refuses with every use.
func planDelete(g *graph.Graph, root string, rules map[string]*protocol.RefactorRules, address, kind string, built func(p string) bool) (*deletion, error) {
	address = normAddress(address)
	nodes, closest := query.Resolve(g, address)
	nodes = slices.DeleteFunc(nodes, func(n graph.Node) bool {
		if !n.Declared() || n.Type != graph.SymbolNode {
			return true
		}
		switch kind {
		case "method":
			return n.Kind != graph.KindMethod && n.Kind != graph.KindFunction
		case "field":
			return n.Kind != graph.KindField && n.Kind != graph.KindConstant
		case "type":
			return !isTypeKind(n.Kind)
		}
		return false
	})
	if len(nodes) == 0 {
		msg := "Nothing was deleted: no declaration in this workspace is " + address + "."
		if len(closest) > 0 {
			msg += " Close: " + labels(closest) + "."
		}
		return nil, refuse("%s", msg)
	}
	if i := slices.IndexFunc(nodes, func(n graph.Node) bool { return isTypeKind(n.Kind) }); i >= 0 {
		types := slices.DeleteFunc(slices.Clone(nodes), func(n graph.Node) bool { return !isTypeKind(n.Kind) })
		if len(types) > 1 {
			return nil, refuse("Nothing was deleted: %s names %d types; give the qualified name: %s.", address, len(types), labels(types))
		}
		nodes = types
	}
	for _, n := range nodes[1:] {
		if n.Kind != nodes[0].Kind || n.Parent != nodes[0].Parent {
			return nil, refuse("Nothing was deleted: %s names declarations of different kinds or owners: %s; give kind or the owner.", address, labels(nodes))
		}
	}
	if nodes[0].Kind == graph.KindModule || nodes[0].Kind == graph.KindConstructor {
		return nil, refuse("Nothing was deleted: jkd deletes methods, fields and types, not a %s.", nodes[0].Kind)
	}
	d := &deletion{Address: address, Symbols: nodes, cuts: map[string][][2]int{}, imports: map[string][]string{}}
	r := rulesFor(rules, nodes[0].ID)
	fs := newFiles(root)

	// What is deleted: the declarations and everything inside them (a type's members).
	inside := map[string]bool{}
	var walk func(id string)
	walk = func(id string) {
		inside[id] = true
		for _, m := range g.Members(id) {
			walk(m.ID)
		}
	}
	for _, n := range nodes {
		walk(n.ID)
	}
	within := func(e graph.Edge) bool {
		for _, n := range nodes {
			if e.File == n.File && n.Extent.Start.Known() && !e.Span.Start.Less(n.Extent.Start) && e.Span.Start.Less(n.Extent.End) {
				return true
			}
		}
		return false
	}
	var uses, hazards []string
	var blind []string
	counted := map[string]bool{} // the constants whose values the deleted one's place gives
	for _, n := range nodes {
		if cs := query.Counted(g, n); len(cs) > 0 {
			var names []string
			for _, c := range cs {
				counted[c.ID] = true
				names = append(names, c.Name)
			}
			hazards = append(hazards, fmt.Sprintf("the value%s of %s would change: %s from its place or its expression (%s:%d)",
				plural(len(names)), andList(firstN(names, 8)), map[bool]string{true: "it comes", false: "they come"}[len(names) == 1], cs[0].File, cs[0].Span.Start.Line))
		}
	}
	for id := range inside {
		for _, e := range g.Occurrences(id) {
			if e.File == "" || within(e) || inside[e.From] || atUser(g, e) {
				continue
			}
			if counted[e.From] && (e.Context == graph.UseCounted || e.Context == graph.UseRepeated) {
				continue
			}
			if e.Rel == graph.RelOverrides {
				hazards = append(hazards, fmt.Sprintf("%s overrides it (%s:%d)", labelOf(g, e.From), e.File, e.Span.Start.Line))
				continue
			}
			if e.Grade != graph.Bound && !exactFile(g, e.File) && built(e.File) {
				blind = append(blind, e.File)
				continue
			}
			line, _ := fs.line(e.File, e.Span.Start.Line)
			uses = append(uses, fmt.Sprintf("  %s:%d %s%s  %s", e.File, e.Span.Start.Line, e.Rel, gradeMark(e.Grade), strings.TrimSpace(clip(line, 100))))
		}
	}
	for _, n := range nodes {
		if !exactFile(g, n.File) {
			blind = append(blind, n.File)
		}
		var over []string
		for _, e := range g.Outgoing(n.ID, graph.RelOverrides) {
			over = append(over, e.To)
		}
		if len(over) > 0 {
			hazards = append(hazards, fmt.Sprintf("it overrides %s: deleting it changes what a call through %s runs", query.DeclaredLabels(g, over), map[bool]string{true: "that", false: "those"}[len(over) == 1]))
		}
		for _, s := range query.Unjudged(g, n) {
			hazards = append(hazards, fmt.Sprintf("a value of its type has every member %s's type asks for and may be used as one (%s:%d)", s.Label(), s.File, s.Span.Start.Line))
		}
		if entry(r, n) {
			hazards = append(hazards, fmt.Sprintf("%s is a name a runtime or tool calls", n.Name))
		}
		if es := g.Unlisted(n); len(es) > 0 {
			hazards = append(hazards, fmt.Sprintf("%d use%s by name, on a value whose type is not known or of a name made at run time, may be of it (%s:%d)",
				len(es), plural(len(es)), es[0].File, es[0].Span.Start.Line))
		}
		if len(uses) == 0 && !entry(r, n) {
			hazards = append(hazards, query.Unseen(g, n)...)
		}
		if n.Partial {
			hazards = append(hazards, "it may have uses its compiler left no trace of: search the sources for it, then delete it by hand")
		}
		for _, a := range frameworkAnnotations(g, n, r) {
			hazards = append(hazards, fmt.Sprintf("it is annotated @%s, which may make a framework call it", a))
		}
	}
	if len(blind) > 0 {
		slices.Sort(blind)
		blind = slices.Compact(blind)
		return nil, refuse("Nothing was deleted: %d file%s that may use %s %s no exact facts for %s content (%s): it did not compile, or changed since the build.",
			len(blind), plural(len(blind)), address, map[bool]string{true: "has", false: "have"}[len(blind) == 1], map[bool]string{true: "its", false: "their"}[len(blind) == 1], strings.Join(firstN(blind, 5), ", "))
	}
	if len(hazards) > 0 || len(uses) > 0 {
		slices.Sort(uses)
		uses = slices.Compact(uses)
		var b strings.Builder
		fmt.Fprintf(&b, "Nothing was deleted: %s", address)
		if len(uses) > 0 {
			fmt.Fprintf(&b, " has %d use%s", len(uses), plural(len(uses)))
		}
		if len(hazards) > 0 {
			if len(uses) > 0 {
				b.WriteString(", and")
			} else {
				b.WriteString(":")
			}
			b.WriteString(" " + strings.Join(hazards, "; "))
		}
		b.WriteString(".")
		if len(uses) > 0 {
			b.WriteString(" Remove these first:\n" + strings.Join(firstN(uses, 40), "\n"))
		}
		return nil, refuse("%s", b.String())
	}
	for _, n := range nodes {
		// A, B int: the lines hold both.
		for _, o := range g.FileDecls(n.File) {
			if o.Extent == n.Extent && !inside[o.ID] && n.Extent.Known() {
				return nil, refuse("Nothing was deleted: %s shares its declaration with %s (%s:%d); delete it by hand.", n.Label(), o.Name, n.File, n.Extent.Start.Line)
			}
		}
	}
	// The lines to cut: each declaration's extent with the comment lines above it that document it.
	for _, n := range nodes {
		if r != nil && isTypeKind(n.Kind) && slices.Contains(r.FileNamedAfter, string(graph.KindType)) {
			if parent, ok := g.Node(n.Parent); !ok || !isTypeKind(parent.Kind) {
				base := path.Base(n.File)
				if strings.TrimSuffix(base, path.Ext(base)) == n.Name && onlyOutermost(g, n) {
					d.remove = append(d.remove, n.File)
					continue
				}
			}
		}
		first, last, err := extentLines(fs, n, r)
		if err != nil {
			return nil, err
		}
		d.cuts[n.File] = append(d.cuts[n.File], [2]int{first, last})
	}
	return d, d.render(fs)
}

// unimported is text, the file p's without the lines d cuts, without the imports that only those
// lines of old used (unusedImports).
func (d *deletion) unimported(p string, old, text []byte) []byte {
	d.imports[p] = unusedImports(p, old, text)
	es := syntactic.ImportEdits(p, text, nil, d.imports[p])
	for i := len(es) - 1; i >= 0; i-- {
		text = slices.Concat(text[:es[i].Start], []byte(es[i].New), text[es[i].End:])
	}
	return text
}

// render is the deletion as the changes a write takes, from the content its lines were read in.
func (d *deletion) render(fs *files) error {
	add := func(c fileChange) error {
		old, err := fs.bytes(c.path)
		if err != nil {
			return refuse("Nothing was deleted: %s cannot be read (%s).", c.path, why(err))
		}
		c.old = old
		if c.to != "" {
			var b strings.Builder
			for i, l := range strings.SplitAfter(string(old), "\n") {
				if !slices.ContainsFunc(d.cuts[c.path], func(x [2]int) bool { return x[0] <= i+1 && i+1 <= x[1] }) {
					b.WriteString(l)
				}
			}
			c.text = d.unimported(c.path, old, []byte(b.String()))
		}
		d.changes = append(d.changes, c)
		return nil
	}
	for p := range d.cuts {
		if err := add(fileChange{path: p, to: p}); err != nil {
			return err
		}
	}
	for _, p := range d.remove {
		if err := add(fileChange{path: p}); err != nil {
			return err
		}
	}
	return nil
}

func gradeMark(g graph.Grade) string {
	if g == graph.Bound {
		return ""
	}
	return " (" + g.String() + ")"
}

// onlyOutermost reports whether n is the only outermost type its file declares.
func onlyOutermost(g *graph.Graph, n graph.Node) bool {
	for _, o := range g.FileDecls(n.File) {
		if o.ID != n.ID && isTypeKind(o.Kind) {
			if parent, ok := g.Node(o.Parent); !ok || !isTypeKind(parent.Kind) {
				return false
			}
		}
	}
	return true
}

// extentLines is the whole lines n's declaration takes, with the comment lines above it that
// document it; refused when the declaration shares a line with other code.
func extentLines(fs *files, n graph.Node, r *protocol.RefactorRules) (int, int, error) {
	x := n.Extent
	if !x.Start.Known() || !x.End.Known() {
		return 0, 0, refuse("Nothing was deleted: the facts give no extent for %s.", n.Label())
	}
	first, ok := fs.line(n.File, x.Start.Line)
	last, ok2 := fs.line(n.File, x.End.Line)
	if !ok || !ok2 || strings.TrimSpace(first[:min(len(first), max(0, x.Start.Col-1))]) != "" || strings.TrimSpace(last[min(len(last), max(0, x.End.Col-1)):]) != "" {
		return 0, 0, refuse("Nothing was deleted: %s shares its lines with other code (%s:%d); delete it by hand.", n.Label(), n.File, x.Start.Line)
	}
	start := x.Start.Line
	for start > 1 && r != nil {
		l, _ := fs.line(n.File, start-1)
		t := strings.TrimSpace(l)
		if t == "" || !slices.ContainsFunc(r.Comments, func(p string) bool { return strings.HasPrefix(t, p) }) {
			break
		}
		start--
	}
	end := x.End.Line
	// One blank line goes with it when it stood between blank lines (or the block's edge).
	before, _ := fs.line(n.File, start-1)
	after, okA := fs.line(n.File, end+1)
	if okA && strings.TrimSpace(after) == "" && (start == 1 || strings.TrimSpace(before) == "" || strings.HasSuffix(strings.TrimSpace(before), "{")) {
		end++
	} else if start > 1 && strings.TrimSpace(before) == "" && (!okA || strings.HasPrefix(strings.TrimSpace(after), "}")) {
		start--
	}
	return start, end, nil
}

// entry reports whether n is a function a runtime or a tool calls by its name (RefactorRules.Entry).
func entry(r *protocol.RefactorRules, n graph.Node) bool {
	return r != nil && (n.Kind == graph.KindMethod || n.Kind == graph.KindFunction) &&
		slices.ContainsFunc(r.Entry, func(pat string) bool { return globMatch(pat, n.Name) })
}

func globMatch(pat, s string) bool {
	if !strings.Contains(pat, "*") {
		return pat == s
	}
	ok, _ := path.Match(pat, s)
	return ok
}

// safeDelete is the delete tool: build, refuse with every use or hazard, else cut the
// declaration (and its documentation), build again, check the symbol is gone, or undo.
func (e *call) safeDelete(ctx context.Context, r tools.RefactorRequest) (string, error) {
	start := time.Now()
	v, _, err := e.exactView(ctx, r, "")
	if err != nil {
		return "", err
	}
	d, err := planDelete(v.Graph, v.Root, v.Refactor, r.Address, r.Kind, builtMembers(v))
	if err != nil {
		return "", err
	}
	var unchecked *graphUnread
	var names []string
	for _, n := range d.Symbols {
		names = append(names, n.Name)
	}
	pr, err := e.proven(ctx, r, d.changes, true, check{v: v, what: "the delete", names: names,
		planned: func(g *graph.Graph, _ map[string][]Edit, _ []Candidate) (bool, string) {
			for _, n := range d.Symbols {
				if m, ok := g.Node(n.ID); ok && m.Declared() {
					return false, n.Label() + " is still declared after the delete"
				}
			}
			return true, ""
		}})
	if err != nil && !errors.As(err, &unchecked) {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Deleted %s (%d declaration%s):", d.Address, len(d.Symbols), plural(len(d.Symbols)))
	var paths []string
	for p := range d.cuts {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		var rs []string
		for _, c := range d.cuts[p] {
			rs = append(rs, fmt.Sprintf("%d-%d", c[0], c[1]))
		}
		fmt.Fprintf(&b, "\n  %s: lines %s removed", p, strings.Join(rs, ","))
		if is := d.imports[p]; len(is) > 0 {
			fmt.Fprintf(&b, ", and the import%s of %s, which nothing else there used", plural(len(is)), strings.Join(is, ", "))
		}
	}
	for _, p := range d.remove {
		fmt.Fprintf(&b, "\n  %s removed", p)
	}
	fmt.Fprintf(&b, "\nChecked by JumpKick: nothing in the workspace used it, and %s without it (%s)%s. Strings that name it (reflection, configuration) were not searched.", pr.build(), since(start), pr.apart)
	if unchecked != nil {
		// The build passed without the declaration, so the delete stands.
		fmt.Fprintf(&b, "\nNot checked: whether the graph still finds %s declared, as reading it after the delete failed (%s).", d.Address, why(unchecked.err))
	}
	return b.String(), nil
}

// frameworkAnnotations are the simple names of the annotations on n from outside the workspace that
// the language's rules r do not call inert: each may make a framework call n (a test runner's
// test, a handler), where no fact in the graph shows the call.
func frameworkAnnotations(g *graph.Graph, n graph.Node, r *protocol.RefactorRules) []string {
	var out []string
	for _, e := range g.Outgoing(n.ID) {
		if e.Context != "annotation" {
			continue
		}
		an, ok := g.Node(e.To)
		if ok && an.Declared() {
			continue // the workspace's own annotation: its uses are in the graph
		}
		q := e.To
		if s, err := graph.ParseSymbol(e.To); err == nil {
			q = s.Qualified()
		}
		if r == nil || !slices.Contains(r.InertAnnotations, q) {
			out = append(out, q[strings.LastIndexByte(q, '.')+1:])
		}
	}
	return out
}
