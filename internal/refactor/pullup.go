package refactor

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// A pull up takes an instance member (a method's every overload, or a field) of a type to the type
// it extends, from the exact facts. Its uses bind there as written, so none is edited: the
// declaration moves, the types it names are imported where it lands, and an import the old file
// kept only for it goes. What would not compile or would change what runs (a use of the old type's
// own members, a static member, a private member the old type still uses, the type above already
// declaring it, another type below it declaring the same method) writes nothing and is listed.
// Proven by a rebuild that finds each member under the type above with the uses it had, or undone.

// planPullUp computes the pull up of address to its type's supertype (to, when given, names it).
func planPullUp(g *graph.Graph, root string, rules map[string]*protocol.RefactorRules, address, to string, built func(p string) bool) (*movePlan, error) {
	address = normAddress(address)
	nodes, closest := query.Resolve(g, address)
	nodes = slices.DeleteFunc(nodes, func(n graph.Node) bool {
		return !n.Declared() || n.Type != graph.SymbolNode || (n.Kind != graph.KindMethod && n.Kind != graph.KindField)
	})
	if len(nodes) == 0 {
		msg := "Nothing was pulled up: no method or field in this workspace is " + address + "."
		if len(closest) > 0 {
			msg += " Close: " + labels(closest) + "."
		}
		return nil, refuse("%s", msg)
	}
	for _, n := range nodes[1:] {
		if n.Parent != nodes[0].Parent || n.Kind != nodes[0].Kind {
			return nil, refuse("Nothing was pulled up: %s names members of different kinds or owners: %s; qualify it.", address, labels(nodes))
		}
	}
	src, ok := g.Node(nodes[0].Parent)
	if !ok || !isTypeKind(src.Kind) {
		return nil, refuse("Nothing was pulled up: %s is not declared in a type.", address)
	}
	var supers []graph.Node
	for _, e := range g.Supertypes(src.ID) {
		if e.Rel != graph.RelInherits {
			continue
		}
		if n, ok := g.Node(e.To); ok && n.Declared() {
			supers = append(supers, n)
		}
	}
	if to = normAddress(to); to != "" {
		supers = slices.DeleteFunc(supers, func(n graph.Node) bool { return n.Name != to && qualified(n.ID) != to })
	}
	if len(supers) != 1 {
		why := "it extends no type declared in this workspace"
		if to != "" {
			why = "it does not extend " + to + " (a type declared in this workspace)"
		}
		return nil, refuse("Nothing was pulled up: %s cannot go up from %s: %s.", address, src.Label(), why)
	}
	dest := supers[0]
	r := rulesFor(rules, nodes[0].ID)
	if r == nil || r.Moves == nil {
		return nil, refuse("Nothing was pulled up: the pack of %s says nothing of how its language moves members (RefactorRules.moves).", address)
	}
	mv := r.Moves
	fs := newFiles(root)
	static := regexp.MustCompile(`(^|[^\p{L}\p{N}_$])` + regexp.QuoteMeta(mv.Static) + `([^\p{L}\p{N}_$]|$)`)
	var first, last int
	for _, n := range nodes {
		head, ok := header(fs, n)
		if !ok {
			return nil, refuse("Nothing was pulled up: the facts give no extent for %s.", n.Label())
		}
		if static.MatchString(head) {
			return nil, refuse("Nothing was pulled up: %s is %s; move it instead.", n.Label(), mv.Static)
		}
		f, l, err := extentLines(fs, n, r)
		if err != nil {
			return nil, refuse("Nothing was pulled up: %s", strings.TrimPrefix(err.Error(), "Nothing was deleted: "))
		}
		if first == 0 || f < first {
			first = f
		}
		last = max(last, l)
	}
	for _, d := range g.FileDecls(src.File) {
		if d.Parent == src.ID && !slices.ContainsFunc(nodes, func(n graph.Node) bool { return n.ID == d.ID }) &&
			d.Span.Start.Line >= first && d.Span.Start.Line <= last {
			return nil, refuse("Nothing was pulled up: %s's declarations are not together (%s stands between them); move them next to each other first.", address, d.Label())
		}
	}
	var blind, hazards []string
	for _, p := range []string{src.File, dest.File} {
		if !exactFile(g, p) {
			blind = append(blind, p)
		}
	}
	pulled := map[string]bool{}
	for _, n := range nodes {
		pulled[n.ID] = true
	}
	inBlock := func(e graph.Edge) bool {
		return e.File == src.File && e.Span.Start.Line >= first && e.Span.Start.Line <= last
	}
	p := &movePlan{Address: address, To: dest.Name, src: src, dest: dest, moved: nodes, newIDs: map[string]string{}, uses: map[string]int{},
		contents: map[string][]byte{}, edited: map[string]int{}, imports: map[string][]string{}, removed: map[string][]string{}, block: [2]int{first, last}}
	for _, n := range nodes {
		p.newIDs[n.ID] = dest.ID + strings.TrimPrefix(n.ID, src.ID)
		if _, ok := g.Node(p.newIDs[n.ID]); ok {
			hazards = append(hazards, fmt.Sprintf("%s already declares %s", dest.Label(), label(p.newIDs[n.ID])))
		}
		if m := slices.IndexFunc(g.Members(dest.ID), func(m graph.Node) bool { return m.Name == n.Name && m.Kind == n.Kind }); m >= 0 && n.Kind == graph.KindField {
			hazards = append(hazards, fmt.Sprintf("%s already has a field %s", dest.Label(), n.Name))
		}
		p.uses[n.ID] = len(exactSites(g, n.ID))
		for _, e := range g.Occurrences(n.ID) {
			if e.File == "" || inBlock(e) || e.Rel == graph.RelOverrides {
				continue
			}
			if e.Grade != graph.Bound && !exactFile(g, e.File) && built(e.File) {
				blind = append(blind, e.File)
				continue
			}
			if n.Visibility == graph.VisPrivate {
				hazards = append(hazards, fmt.Sprintf("%s is private and %s uses it (%s:%d)", n.Label(), src.Name, e.File, e.Span.Start.Line))
			}
		}
		// Another type below the one above that declares the same method would now override it.
		for _, sub := range g.Incoming(dest.ID, graph.RelInherits) {
			if sub.From == src.ID {
				continue
			}
			sib := sub.From + strings.TrimPrefix(n.ID, src.ID)
			if m, ok := g.Node(sib); ok && m.Declared() {
				hazards = append(hazards, fmt.Sprintf("%s declares it too, and would override it (%s:%d)", labelOf(g, sub.From), m.File, m.Span.Start.Line))
			}
		}
	}
	for _, e := range g.FileEdges(src.File) {
		if !inBlock(e) || e.Grade != graph.Bound || e.To == "" || pulled[e.To] || e.Rel == graph.RelContains {
			continue
		}
		if t, ok := g.Node(e.To); ok && t.Parent == src.ID && !isTypeKind(t.Kind) {
			hazards = append(hazards, fmt.Sprintf("it uses %s, which %s does not have (%s:%d)", t.Label(), dest.Name, e.File, e.Span.Start.Line))
			continue
		}
		if e.To == src.ID {
			hazards = append(hazards, fmt.Sprintf("it names %s, the type below %s (%s:%d)", src.Name, dest.Name, e.File, e.Span.Start.Line))
			continue
		}
		line, lok := fs.line(e.File, e.Span.Start.Line)
		if !lok || e.Span.Start.Col < 1 || e.Span.Start.Col-1 > len(line) || !isTypeSymbol(e.To) {
			continue
		}
		if strings.HasSuffix(strings.TrimRight(line[:e.Span.Start.Col-1], " \t"), mv.Separator) {
			continue
		}
		q, ns := qualified(e.To), namespace(e.To)
		if ns == namespace(dest.ID) || slices.Contains(mv.Implicit, ns) || hasImport(fs, dest.File, mv, q) {
			continue
		}
		imp := strings.ReplaceAll(mv.Import, "{name}", q)
		if !slices.Contains(p.imports[dest.File], imp) {
			p.imports[dest.File] = append(p.imports[dest.File], imp)
		}
	}
	if len(blind) > 0 {
		slices.Sort(blind)
		blind = slices.Compact(blind)
		return nil, refuse("Nothing was pulled up: %d file%s that may use %s %s no exact facts (%s): it did not compile, or changed since the build.",
			len(blind), plural(len(blind)), address, map[bool]string{true: "has", false: "have"}[len(blind) == 1], strings.Join(firstN(blind, 5), ", "))
	}
	if len(hazards) > 0 {
		slices.Sort(hazards)
		hazards = slices.Compact(hazards)
		return nil, refuse("Nothing was pulled up: %s to %s would not compile or would change what runs:\n  %s", address, dest.Label(), strings.Join(firstN(hazards, 40), "\n  "))
	}
	for _, e := range g.FileEdges(src.File) {
		if e.Rel != graph.RelImport || inBlock(e) || pulled[e.To] {
			continue
		}
		other := slices.ContainsFunc(g.FileEdges(src.File), func(x graph.Edge) bool { return x.To == e.To && x.Rel != graph.RelImport && !inBlock(x) })
		used := slices.ContainsFunc(g.FileEdges(src.File), func(x graph.Edge) bool { return x.To == e.To && x.Rel != graph.RelImport && inBlock(x) })
		if !other && used {
			p.removed[src.File] = append(p.removed[src.File], strings.ReplaceAll(mv.Import, "{name}", qualified(e.To)))
		}
	}
	return p, p.render(fs, root, mv, nil)
}

// pullUp is the pull_up tool: build, plan from exact facts or refuse, write with an undo record,
// build again, prove, or undo.
func (e *Engine) pullUp(ctx context.Context, r tools.RefactorRequest) (string, error) {
	start := time.Now()
	v, _, err := e.exactView(ctx, r, "")
	if err != nil {
		return "", err
	}
	p, err := planPullUp(v.Graph, v.Root, v.Refactor, r.Address, r.To, builtMembers(v))
	if err != nil {
		return "", err
	}
	u, err := p.write(v.Root, e.stateDir(v.Root))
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
			return "", fmt.Errorf("refactor: the pull up did not compile, and undoing it failed: %w", uerr)
		}
		return "", refuse("Nothing was kept: after the pull up the build failed, so every file was restored.\n%s", e.failText(ctx, run))
	}
	after, err := e.cfg.Graphs.Settled(ctx, r.Dir)
	if err != nil {
		u.undo()
		return "", err
	}
	if ok, why := p.prove(after.Graph); !ok {
		if uerr := u.undo(); uerr != nil {
			return "", fmt.Errorf("refactor: the proof failed (%s), and undoing it failed: %w", why, uerr)
		}
		return "", refuse("Nothing was kept: the build passed, but the compiler's references are not the planned ones (%s), so every file was restored.", why)
	}
	u.forget()
	var b strings.Builder
	fmt.Fprintf(&b, "Pulled %s up to %s (%d declaration%s):", p.Address, p.dest.Label(), len(p.moved), plural(len(p.moved)))
	fmt.Fprintf(&b, "\n  %s: lines %d-%d removed", p.src.File, p.block[0], p.block[1])
	fmt.Fprintf(&b, "\n  %s: the declaration%s added", p.dest.File, plural(len(p.moved)))
	for _, f := range slices.Sorted(mapKeys(p.imports)) {
		fmt.Fprintf(&b, "\n  %s: %s", f, strings.Join(p.imports[f], " "))
	}
	for _, f := range slices.Sorted(mapKeys(p.removed)) {
		fmt.Fprintf(&b, "\n  %s: removed %s", f, strings.Join(p.removed[f], " "))
	}
	fmt.Fprintf(&b, "\nChecked by JumpKick: build #%d passed; every use now binds to %s's member, as many as bound to %s's (%s).", run.BuildNumber, p.dest.Name, p.src.Name, since(start))
	return b.String(), nil
}
