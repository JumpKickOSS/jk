package refactor

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/graph"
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
	d := &deletion{Address: address, Symbols: nodes, cuts: map[string][][2]int{}}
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
	for id := range inside {
		for _, e := range g.Occurrences(id) {
			if e.File == "" || within(e) || inside[e.From] {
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
		for _, e := range g.Outgoing(n.ID, graph.RelOverrides) {
			hazards = append(hazards, fmt.Sprintf("it overrides %s: deleting it changes what a call through that runs", labelOf(g, e.To)))
		}
		if r != nil && (n.Kind == graph.KindMethod || n.Kind == graph.KindFunction) {
			for _, pat := range r.Entry {
				if globMatch(pat, n.Name) {
					hazards = append(hazards, fmt.Sprintf("%s is a name a runtime or tool calls (%s)", n.Name, pat))
				}
			}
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
			}
			b.WriteString(" " + strings.Join(hazards, "; "))
		}
		b.WriteString(".")
		if len(uses) > 0 {
			b.WriteString(" Remove these first:\n" + strings.Join(firstN(uses, 40), "\n"))
		}
		return nil, refuse("%s", b.String())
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
	return d, nil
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

func globMatch(pat, s string) bool {
	if !strings.Contains(pat, "*") {
		return pat == s
	}
	ok, _ := path.Match(pat, s)
	return ok
}

// write applies the deletion under root with an undo record under state.
func (d *deletion) write(root, state string) (*undoRec, error) {
	u := &undoRec{root: root, dir: filepath.Join(state, fmt.Sprintf("undo-%d", time.Now().UnixNano()))}
	if err := os.MkdirAll(u.dir, 0o700); err != nil {
		return nil, err
	}
	next := map[string][]byte{}
	var paths []string
	for p := range d.cuts {
		paths = append(paths, p)
	}
	paths = append(paths, d.remove...)
	slices.Sort(paths)
	for i, p := range paths {
		fn := filepath.Join(root, filepath.FromSlash(p))
		old, err := os.ReadFile(fn)
		if err != nil {
			os.RemoveAll(u.dir)
			return nil, err
		}
		info, _ := os.Stat(fn)
		blob := fmt.Sprintf("f%d", i)
		if err := os.WriteFile(filepath.Join(u.dir, blob), old, 0o600); err != nil {
			os.RemoveAll(u.dir)
			return nil, err
		}
		u.Files = append(u.Files, undoFile{Path: p, Blob: blob, Mode: info.Mode().Perm()})
		if cuts, ok := d.cuts[p]; ok {
			lines := strings.SplitAfter(string(old), "\n")
			keep := make([]bool, len(lines))
			for i := range keep {
				keep[i] = true
			}
			for _, c := range cuts {
				for l := c[0]; l <= c[1] && l <= len(lines); l++ {
					keep[l-1] = false
				}
			}
			var b strings.Builder
			for i, l := range lines {
				if keep[i] {
					b.WriteString(l)
				}
			}
			next[p] = []byte(b.String())
		}
	}
	if err := u.save(); err != nil {
		os.RemoveAll(u.dir)
		return nil, err
	}
	for _, f := range u.Files {
		fn := filepath.Join(root, filepath.FromSlash(f.Path))
		var err error
		if b, ok := next[f.Path]; ok {
			err = writeAtomic(fn, b, f.Mode)
		} else {
			err = os.Remove(fn)
		}
		if err != nil {
			u.undo()
			return nil, err
		}
	}
	return u, nil
}

// safeDelete is the delete tool: build, refuse with every use or hazard, else cut the
// declaration (and its documentation), build again, check the symbol is gone, or undo.
func (e *Engine) safeDelete(ctx context.Context, r tools.RefactorRequest) (string, error) {
	start := time.Now()
	v, _, err := e.exactView(ctx, r, "")
	if err != nil {
		return "", err
	}
	d, err := planDelete(v.Graph, v.Root, v.Refactor, r.Address, r.Kind, builtMembers(v))
	if err != nil {
		return "", err
	}
	u, err := d.write(v.Root, e.stateDir(v.Root))
	if err != nil {
		return "", err
	}
	e.keep(u)
	run, err := e.build(ctx, r, nil)
	if err != nil {
		u.undo()
		return "", err
	}
	if !run.Success() {
		if uerr := u.undo(); uerr != nil {
			return "", fmt.Errorf("refactor: the delete did not compile, and undoing it failed: %w", uerr)
		}
		return "", e.notKept(ctx, run, "the delete")
	}
	after, err := e.cfg.Graphs.Settled(ctx, r.Dir)
	if err == nil {
		for _, n := range d.Symbols {
			if m, ok := after.Graph.Node(n.ID); ok && m.Declared() {
				u.undo()
				return "", refuse("Nothing was kept: %s is still declared after the delete, so every file was restored.", n.Label())
			}
		}
	}
	u.forget()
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
	}
	for _, p := range d.remove {
		fmt.Fprintf(&b, "\n  %s removed", p)
	}
	fmt.Fprintf(&b, "\nChecked by JumpKick: nothing in the workspace used it, and %s without it (%s). Strings that name it (reflection, configuration) were not searched.", e.buildPassed(ctx, r, run, ""), since(start))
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
