package refactor

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// A move takes a member that belongs to its type (a static method, every overload, or a static
// field) to another type of the workspace, from the exact facts: every use the compiler bound to
// it is requalified (a qualifier naming the old type names the new one, an unqualified use is
// qualified, a member import names the new type), the moved text is requalified where it lands
// (an unqualified use of the old type's other members names the old type) and gets the imports it
// needs, and an import the old file used only for the moved text goes. What would break or change
// behaviour without a compile error (an instance member, an override, a member one side cannot
// see, a use qualified by something else) writes nothing and is listed. The language's spelling
// is pack data (protocol.RefactorMoves); the edit is proven by a rebuild that finds the members
// under their new owner with the uses they had, or undone.

// movePlan is a move computed from exact facts, before anything is written.
type movePlan struct {
	Address, To string
	src, dest   graph.Node
	moved       []graph.Node
	newIDs      map[string]string // old id → new id
	uses        map[string]int    // old id → its exact sites before
	contents    map[string][]byte // the new text of every touched file
	was         map[string][]byte // the text of each the plan was made from
	edited      map[string]int    // path → uses edited there
	imports     map[string][]string
	removed     map[string][]string
	block       [2]int // the source lines the move cut (with documentation)
}

var identTail = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`[\p{L}\p{N}_$]+(?:\.[\p{L}\p{N}_$]+)*$`) })

// planMove computes the move of address (a static method's every overload, or a static field) to
// the type to, or refuses with the reason.
func planMove(g *graph.Graph, root string, rules map[string]*protocol.RefactorRules, address, to string, built func(p string) bool) (*movePlan, error) {
	address, to = normAddress(address), normAddress(to)
	nodes, closest := query.Resolve(g, address)
	nodes = slices.DeleteFunc(nodes, func(n graph.Node) bool {
		if !n.Declared() || n.Type != graph.SymbolNode {
			return true
		}
		switch n.Kind {
		case graph.KindMethod, graph.KindFunction, graph.KindField, graph.KindConstant:
			return false
		}
		return true
	})
	if len(nodes) == 0 {
		msg := "Nothing was moved: no method or field in this workspace is " + address + "."
		if len(closest) > 0 {
			msg += " Close: " + labels(closest) + "."
		}
		return nil, refuse("%s", msg)
	}
	for _, n := range nodes[1:] {
		if n.Parent != nodes[0].Parent || (n.Kind == graph.KindField) != (nodes[0].Kind == graph.KindField) {
			return nil, refuse("Nothing was moved: %s names members of different kinds or owners: %s; qualify it.", address, labels(nodes))
		}
	}
	src, ok := g.Node(nodes[0].Parent)
	if !ok || !isTypeKind(src.Kind) {
		return nil, refuse("Nothing was moved: %s is not declared in a type.", address)
	}
	dests, _ := query.Resolve(g, to)
	dests = slices.DeleteFunc(dests, func(n graph.Node) bool { return !n.Declared() || !isTypeKind(n.Kind) })
	switch {
	case len(dests) == 0:
		return nil, refuse("Nothing was moved: no type in this workspace is %s.", to)
	case len(dests) > 1:
		return nil, refuse("Nothing was moved: %s names %d types; qualify it: %s.", to, len(dests), labels(dests))
	}
	dest := dests[0]
	if dest.ID == src.ID {
		return nil, refuse("Nothing was moved: %s is already declared in %s.", address, dest.Label())
	}
	if dest.Kind == graph.KindInterface {
		return nil, refuse("Nothing was moved: %s is an interface; jkd moves members to classes, enums and records.", dest.Label())
	}
	r := rulesFor(rules, nodes[0].ID)
	if r == nil || r.Moves == nil {
		return nil, refuse("Nothing was moved: the pack of %s says nothing of how its language moves members (RefactorRules.moves).", address)
	}
	mv := r.Moves
	fs := newFiles(root)
	var blind []string
	for _, p := range []string{src.File, dest.File} {
		if !exactFile(g, p) {
			blind = append(blind, p)
		}
	}
	// The members move as written: a member of its type only (an instance member goes through a
	// field or parameter, which this jkd does not plan).
	word := func(w string) *regexp.Regexp {
		return regexp.MustCompile(`(?:^|[^\p{L}\p{N}_$])(` + regexp.QuoteMeta(w) + `)(?:[^\p{L}\p{N}_$]|$)`)
	}
	static := word(mv.Static)
	var first, last int
	for _, n := range nodes {
		head, ok := header(fs, n)
		if !ok {
			return nil, refuse("Nothing was moved: the facts give no extent for %s.", n.Label())
		}
		if !static.MatchString(head) {
			return nil, refuse("Nothing was moved: %s is an instance member (not %s); moving it needs a field or parameter of %s to call it through, which this jkd does not plan yet.", n.Label(), mv.Static, dest.Name)
		}
		f, l, err := extentLines(fs, n, r)
		if err != nil {
			return nil, refuse("Nothing was moved: %s", strings.TrimPrefix(err.Error(), "Nothing was deleted: "))
		}
		if first == 0 || f < first {
			first = f
		}
		last = max(last, l)
	}
	// One block: the overloads must stand together (nothing else between them).
	for _, d := range g.FileDecls(src.File) {
		if d.Parent == src.ID && !slices.ContainsFunc(nodes, func(n graph.Node) bool { return n.ID == d.ID }) &&
			d.Span.Start.Line >= first && d.Span.Start.Line <= last {
			return nil, refuse("Nothing was moved: %s's declarations are not together (%s stands between them); move them next to each other first.", address, d.Label())
		}
	}
	moved := map[string]bool{}
	for _, n := range nodes {
		moved[n.ID] = true
	}
	inBlock := func(e graph.Edge) bool {
		return e.File == src.File && e.Span.Start.Line >= first && e.Span.Start.Line <= last
	}
	for _, m := range g.Members(dest.ID) {
		if m.Name == nodes[0].Name {
			return nil, refuse("Nothing was moved: %s already declares %s.", dest.Label(), m.Label())
		}
	}
	srcQ, destQ := qualified(src.ID), qualified(dest.ID)
	srcPkg, destPkg := namespace(src.ID), namespace(dest.ID)
	p := &movePlan{Address: address, To: to, src: src, dest: dest, moved: nodes, newIDs: map[string]string{}, uses: map[string]int{},
		contents: map[string][]byte{}, edited: map[string]int{}, imports: map[string][]string{}, removed: map[string][]string{}, block: [2]int{first, last}}
	edits := map[string][]Edit{}
	addImport := func(file, line string) {
		if !slices.Contains(p.imports[file], line) {
			p.imports[file] = append(p.imports[file], line)
		}
	}
	// ref is how file names type t (qualified q, namespace ns, simple name): by its simple name,
	// imported when the file does not see it; by its qualified name when another type of that
	// name is in the way.
	ref := func(file string, t graph.Node, q, ns string) string {
		if fileNamespace(fs, file, mv) == ns || hasImport(fs, file, mv, q) {
			return t.Name
		}
		if importsOther(fs, file, mv, t.Name, q) || declaresType(g, file, t.Name) {
			return q
		}
		addImport(file, strings.ReplaceAll(mv.Import, "{name}", q))
		return t.Name
	}
	var hazards []string
	requalified := map[string]int{} // file → qualifiers naming the old type that now name the new
	for _, n := range nodes {
		// Public because its old type says so of every member: said of it where the new one does not.
		if head, _ := header(fs, n); mv.Public != "" && n.Visibility == graph.VisPublic && !word(mv.Public).MatchString(head) {
			at := static.FindStringSubmatchIndex(head)[2]
			line, col := n.Extent.Start.Line+strings.Count(head[:at], "\n"), at-strings.LastIndex(head[:at], "\n")-1
			if line == n.Extent.Start.Line {
				col += max(0, n.Extent.Start.Col-1)
			}
			edits[src.File] = appendEdit(edits[src.File], Edit{Path: src.File, Span: lineSpan(line, col, col), New: mv.Public + " "})
		}
		p.newIDs[n.ID] = dest.ID + strings.TrimPrefix(n.ID, src.ID)
		if !strings.HasPrefix(n.ID, src.ID) {
			return nil, refuse("Nothing was moved: %s's id does not extend its type's.", n.Label())
		}
		for _, e := range g.Outgoing(n.ID, graph.RelOverrides) {
			hazards = append(hazards, fmt.Sprintf("%s overrides %s", n.Label(), labelOf(g, e.To)))
		}
		for _, e := range g.Incoming(n.ID, graph.RelOverrides) {
			hazards = append(hazards, fmt.Sprintf("%s overrides it (%s:%d)", labelOf(g, e.From), e.File, e.Span.Start.Line))
		}
		p.uses[n.ID] = len(exactSites(g, n.ID))
		for _, e := range g.Occurrences(n.ID) {
			if e.File == "" || e.Rel == graph.RelOverrides || inBlock(e) {
				continue
			}
			if e.Grade != graph.Bound {
				if !exactFile(g, e.File) && built(e.File) {
					blind = append(blind, e.File)
				} else {
					hazards = append(hazards, fmt.Sprintf("a use the compiler did not confirm at %s:%d", e.File, e.Span.Start.Line))
				}
				continue
			}
			if n.Visibility == graph.VisPrivate {
				hazards = append(hazards, fmt.Sprintf("%s is private and %s uses it (%s:%d)", n.Label(), src.Name, e.File, e.Span.Start.Line))
				continue
			}
			if n.Visibility == graph.VisPackage && srcPkg != destPkg && fileNamespace(fs, e.File, mv) != destPkg {
				hazards = append(hazards, fmt.Sprintf("%s is visible in its package only, and %s:%d is outside %s's", n.Label(), e.File, e.Span.Start.Line, dest.Name))
				continue
			}
			line, ok := fs.line(e.File, e.Span.Start.Line)
			if !ok || e.Span.Start.Col < 1 || e.Span.Start.Col-1 > len(line) {
				hazards = append(hazards, fmt.Sprintf("no text at %s:%d", e.File, e.Span.Start.Line))
				continue
			}
			if e.Rel != graph.RelImport {
				if h := punHazard(fs, e); h != "" {
					hazards = append(hazards, h)
					continue
				}
			}
			before := line[:e.Span.Start.Col-1]
			switch {
			case e.Rel == graph.RelImport:
				old := srcQ + mv.Separator + n.Name
				i := strings.LastIndex(before+n.Name, old)
				if i < 0 {
					hazards = append(hazards, fmt.Sprintf("the import at %s:%d does not read %s", e.File, e.Span.Start.Line, old))
					continue
				}
				edits[e.File] = appendEdit(edits[e.File], Edit{Path: e.File, Span: lineSpan(e.Span.Start.Line, i, i+len(srcQ)), Old: srcQ, New: destQ})
			case strings.HasSuffix(strings.TrimRight(before, " \t"), mv.Separator) || (mv.DocSeparator != "" && strings.HasSuffix(before, mv.DocSeparator)):
				sep := mv.Separator
				if mv.DocSeparator != "" && strings.HasSuffix(before, mv.DocSeparator) {
					sep = mv.DocSeparator
				}
				q := strings.TrimRight(strings.TrimSuffix(strings.TrimRight(before, " \t"), sep), " \t")
				qual := identTail().FindString(q)
				if qual != src.Name && qual != srcQ {
					hazards = append(hazards, fmt.Sprintf("a use qualified by %s, not %s (%s:%d)", qual, src.Name, e.File, e.Span.Start.Line))
					continue
				}
				start := len(q) - len(qual)
				edits[e.File] = appendEdit(edits[e.File], Edit{Path: e.File, Span: lineSpan(e.Span.Start.Line, start, start+len(qual)), Old: qual,
					New: ref(e.File, dest, destQ, destPkg)})
				requalified[e.File]++
			case e.File != src.File && hasStaticImport(fs, e.File, mv, srcQ+mv.Separator+n.Name):
				// Named through its member import, which is edited with the import's own occurrence.
			default:
				at := e.Span.Start.Col - 1
				edits[e.File] = appendEdit(edits[e.File], Edit{Path: e.File, Span: lineSpan(e.Span.Start.Line, at, at), New: ref(e.File, dest, destQ, destPkg) + mv.Separator})
			}
			p.edited[e.File]++
		}
	}
	// The moved text where it lands: the old type's other members qualified, the types it names
	// imported.
	for _, e := range g.FileEdges(src.File) {
		if !inBlock(e) || e.Grade != graph.Bound || e.To == "" || moved[e.To] || e.Rel == graph.RelContains {
			continue
		}
		t, ok := g.Node(e.To)
		line, lok := fs.line(e.File, e.Span.Start.Line)
		if !lok || e.Span.Start.Col < 1 || e.Span.Start.Col-1 > len(line) {
			continue
		}
		before := strings.TrimRight(line[:e.Span.Start.Col-1], " \t")
		qualifiedUse := strings.HasSuffix(before, mv.Separator)
		if ok && t.Parent == src.ID && !isTypeKind(t.Kind) {
			if h := punHazard(fs, e); h != "" && !qualifiedUse {
				hazards = append(hazards, "it has "+h)
				continue
			}
			if t.Visibility == graph.VisPrivate {
				hazards = append(hazards, fmt.Sprintf("it uses %s, which is private (%s:%d)", t.Label(), e.File, e.Span.Start.Line))
				continue
			}
			if t.Visibility == graph.VisPackage && srcPkg != destPkg {
				hazards = append(hazards, fmt.Sprintf("it uses %s, which is visible in its package only (%s:%d)", t.Label(), e.File, e.Span.Start.Line))
				continue
			}
			if !qualifiedUse {
				at := e.Span.Start.Col - 1
				edits[src.File] = appendEdit(edits[src.File], Edit{Path: src.File, Span: lineSpan(e.Span.Start.Line, at, at), New: ref(dest.File, src, srcQ, srcPkg) + mv.Separator})
			}
			continue
		}
		if qualifiedUse || !isTypeSymbol(e.To) {
			continue
		}
		q, ns := qualified(e.To), namespace(e.To)
		if ns == destPkg || slices.Contains(mv.Implicit, ns) || hasImport(fs, dest.File, mv, q) {
			continue
		}
		tn := graph.Node{Name: q[strings.LastIndexByte(q, '.')+1:]}
		_ = ref(dest.File, tn, q, ns)
	}
	if len(blind) > 0 {
		slices.Sort(blind)
		blind = slices.Compact(blind)
		return nil, refuse("Nothing was moved: %d file%s that may use %s %s no exact facts for %s content (%s): it did not compile, or changed since the build.",
			len(blind), plural(len(blind)), address, map[bool]string{true: "has", false: "have"}[len(blind) == 1], map[bool]string{true: "its", false: "their"}[len(blind) == 1], strings.Join(firstN(blind, 5), ", "))
	}
	if len(hazards) > 0 {
		slices.Sort(hazards)
		hazards = slices.Compact(hazards)
		return nil, refuse("Nothing was moved: %s to %s would not compile or would change what runs:\n  %s", address, dest.Label(), strings.Join(firstN(hazards, 40), "\n  "))
	}
	// A file that named the old type only to reach the moved members no longer imports it.
	for f, n := range requalified {
		if f == src.File {
			continue
		}
		refs := 0
		for _, e := range g.FileEdges(f) {
			if e.To == src.ID && e.Rel != graph.RelImport {
				refs++
			}
		}
		if refs <= n && hasImport(fs, f, mv, srcQ) {
			p.removed[f] = append(p.removed[f], strings.ReplaceAll(mv.Import, "{name}", srcQ))
		}
	}
	// Imports the old file kept only for the moved text go.
	for _, e := range g.FileEdges(src.File) {
		if e.Rel != graph.RelImport || inBlock(e) || moved[e.To] {
			continue
		}
		other := slices.ContainsFunc(g.FileEdges(src.File), func(x graph.Edge) bool { return x.To == e.To && x.Rel != graph.RelImport && !inBlock(x) })
		used := slices.ContainsFunc(g.FileEdges(src.File), func(x graph.Edge) bool { return x.To == e.To && x.Rel != graph.RelImport && inBlock(x) })
		if !other && used {
			p.removed[src.File] = append(p.removed[src.File], strings.ReplaceAll(mv.Import, "{name}", qualified(e.To)))
		}
	}
	return p, p.render(fs, mv, edits)
}

// render writes every touched file's new text into p.contents.
func (p *movePlan) render(fs *files, mv *protocol.RefactorMoves, edits map[string][]Edit) error {
	p.was = map[string][]byte{}
	paths := []string{p.src.File, p.dest.File}
	for f := range edits {
		paths = append(paths, f)
	}
	for f := range p.imports {
		paths = append(paths, f)
	}
	for f := range p.removed {
		paths = append(paths, f)
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)
	text := map[string][]string{}
	var spliceSrc []byte       // the old file, its edits made
	eol := map[string]string{} // how each file ends its lines: the lines written end so too
	for _, f := range paths {
		b, err := fs.bytes(f)
		if err != nil {
			return refuse("Nothing was moved: %s cannot be read (%s).", f, why(err))
		}
		p.was[f] = b
		eol[f] = "\n"
		if allCRLF(b) {
			eol[f] = "\r\n"
		}
		b, err = spliced(b, edits[f])
		if err != nil {
			return refuse("Nothing was moved: %s changed since its facts were read (%v); build and ask again.", f, err)
		}
		text[f] = strings.SplitAfter(string(b), "\n")
		if f == p.src.File {
			spliceSrc = b
		}
	}
	// Cut the block from the old file (its lines are edited in place, so their numbers hold).
	srcLines := text[p.src.File]
	if p.block[1] > len(srcLines) {
		return refuse("Nothing was moved: %s is shorter than its facts say.", p.src.File)
	}
	first, last := p.block[0], p.block[1] // the block without the blank lines around it
	for last >= first && strings.TrimSpace(srcLines[last-1]) == "" {
		last--
	}
	for first <= last && strings.TrimSpace(srcLines[first-1]) == "" {
		first++
	}
	block := srcLines[first-1 : last]
	inside, err := stringLines(p.src.File, spliceSrc, first, last)
	if err != nil {
		return err
	}
	text[p.src.File] = slices.Delete(slices.Clone(srcLines), p.block[0]-1, p.block[1])
	// Land it before the new type's closing line, indented as its members are.
	destLines := text[p.dest.File]
	closing := p.dest.Extent.End.Line
	if closing < 1 || closing > len(destLines) || !strings.HasPrefix(strings.TrimSpace(destLines[closing-1]), "}") {
		return refuse("Nothing was moved: %s's last line is not its own (%s:%d); move it by hand.", p.dest.Label(), p.dest.File, closing)
	}
	from := indentOf(block)
	to := memberIndent(destLines, p.dest, closing, from, indentOf(srcLines[max(0, p.src.Span.Start.Line-1):p.src.Span.Start.Line]))
	var landed []string
	if prev := strings.TrimSpace(destLines[closing-2]); closing >= 2 && prev != "" && !strings.HasSuffix(prev, "{") {
		landed = append(landed, eol[p.dest.File])
	}
	for i, l := range block {
		switch {
		case inside[first+i]:
			landed = append(landed, l) // a string's text, which the shift would change
		case strings.TrimSpace(l) == "":
			landed = append(landed, eol[p.dest.File])
		default:
			landed = append(landed, to+strings.TrimRight(strings.TrimPrefix(l, from), "\r\n")+eol[p.dest.File])
		}
	}
	text[p.dest.File] = slices.Insert(slices.Clone(destLines), closing-1, landed...)
	for _, f := range paths {
		ls := text[f]
		for _, imp := range p.removed[f] {
			ls = slices.DeleteFunc(ls, func(l string) bool { return strings.TrimSpace(l) == imp })
		}
		ls = withImports(ls, p.imports[f], mv, eol[f])
		p.contents[f] = []byte(strings.Join(ls, ""))
	}
	return nil
}

// stringLines are the lines of first to last of file p (holding src) that begin inside a string: a
// text block's, a raw string's, a template's. Where jk does not parse p for its strings a block that
// holds a delimiter one may span lines with is refused.
func stringLines(p string, src []byte, first, last int) (map[int]bool, error) {
	starts := lineStarts(src)
	end := len(src)
	if last < len(starts) {
		end = starts[last]
	}
	rs, known, err := syntactic.StringRanges(p, src)
	if err != nil || !known {
		block := string(src[starts[first-1]:end])
		for _, d := range []string{`"""`, "'''", "`"} {
			if strings.Contains(block, d) {
				return nil, refuse("Nothing was moved: the text moved may hold a string over several lines (%s, %s:%d-%d), which the new indentation would change, and jk cannot read this file's strings; move it by hand.", d, p, first, last)
			}
		}
		return nil, nil
	}
	in := map[int]bool{}
	for _, r := range rs {
		for l := first; l <= last; l++ {
			if at := starts[l-1]; r.Start < at && at < r.End {
				in[l] = true
			}
		}
	}
	return in, nil
}

// withImports is lines with each import line added in order among the file's imports (after the
// namespace line when it has none), each line it writes ended by eol.
func withImports(lines, add []string, mv *protocol.RefactorMoves, eol string) []string {
	prefix, _, _ := strings.Cut(mv.Import, "{name}")
	for _, imp := range add {
		at, lastImport, pkg := -1, -1, -1
		for i, l := range lines {
			t := strings.TrimSpace(l)
			if mv.Package != "" && pkg < 0 && strings.HasPrefix(t, strings.TrimSpace(mv.Package)) {
				pkg = i
			}
			if strings.HasPrefix(t, strings.TrimSpace(prefix)) {
				lastImport = i
				if at < 0 && t > imp && strings.HasPrefix(t, staticPrefix(mv)) == strings.HasPrefix(imp, staticPrefix(mv)) {
					at = i
				}
			}
		}
		switch {
		case at >= 0:
		case lastImport >= 0:
			at = lastImport + 1
		case pkg >= 0:
			// The file's first import: a blank line on either side.
			if pkg+1 < len(lines) && strings.TrimSpace(lines[pkg+1]) == "" {
				lines = slices.Insert(lines, pkg+2, imp+eol, eol)
			} else {
				lines = slices.Insert(lines, pkg+1, eol, imp+eol, eol)
			}
			continue
		default:
			at = 0
		}
		lines = slices.Insert(lines, at, imp+eol)
	}
	return lines
}

func staticPrefix(mv *protocol.RefactorMoves) string {
	p, _, _ := strings.Cut(mv.StaticImport, "{name}")
	if strings.TrimSpace(p) == "" {
		return "\x00"
	}
	return strings.TrimSpace(p)
}

// memberIndent is how the new type's members are indented: as its first member is, else its own
// line's indentation plus the old type's step (from its line to the moved text).
func memberIndent(lines []string, dest graph.Node, closing int, moved, srcType string) string {
	for i := dest.Span.Start.Line; i < closing-1 && i < len(lines); i++ {
		if t := strings.TrimSpace(lines[i]); t != "" && t != "{" && !strings.HasPrefix(t, "}") {
			return lines[i][:len(lines[i])-len(strings.TrimLeft(lines[i], " \t"))]
		}
	}
	base := lines[closing-1][:len(lines[closing-1])-len(strings.TrimLeft(lines[closing-1], " \t"))]
	return base + strings.TrimPrefix(moved, srcType)
}

func indentOf(lines []string) string {
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			return l[:len(l)-len(strings.TrimLeft(l, " \t"))]
		}
	}
	return ""
}

func lineSpan(line, from, to int) graph.Span {
	return graph.Span{Start: graph.Pos{Line: line, Col: from + 1}, End: graph.Pos{Line: line, Col: to + 1}}
}

// appendEdit adds e unless an edit at the same place is there already.
func appendEdit(es []Edit, e Edit) []Edit {
	if slices.ContainsFunc(es, func(x Edit) bool { return x.Span == e.Span }) {
		return es
	}
	return append(es, e)
}

// header is the declaration's text from its start up to its name (its modifiers).
func header(fs *files, n graph.Node) (string, bool) {
	if !n.Extent.Start.Known() || !n.Span.Start.Known() {
		return "", false
	}
	var b strings.Builder
	for l := n.Extent.Start.Line; l <= n.Span.Start.Line; l++ {
		line, ok := fs.line(n.File, l)
		if !ok {
			return "", false
		}
		if l == n.Span.Start.Line {
			line = line[:min(len(line), max(0, n.Span.Start.Col-1))]
		}
		if l == n.Extent.Start.Line {
			line = line[min(len(line), max(0, n.Extent.Start.Col-1)):]
		}
		b.WriteString(line + "\n")
	}
	return b.String(), true
}

// qualified is a symbol's qualified name (namespace and types, without members).
func qualified(id string) string {
	s, err := graph.ParseSymbol(id)
	if err != nil {
		return id
	}
	var parts []string
	for _, d := range s.Descriptors {
		if d.Kind != graph.Namespace && d.Kind != graph.Type {
			break
		}
		parts = append(parts, d.Name)
	}
	return strings.Join(parts, ".")
}

// namespace is a symbol's namespace, its leading namespace descriptors joined with '.'.
func namespace(id string) string {
	s, err := graph.ParseSymbol(id)
	if err != nil {
		return ""
	}
	var parts []string
	for _, d := range s.Descriptors {
		if d.Kind != graph.Namespace {
			break
		}
		parts = append(parts, d.Name)
	}
	return strings.Join(parts, ".")
}

func isTypeSymbol(id string) bool {
	s, err := graph.ParseSymbol(id)
	return err == nil && len(s.Descriptors) > 0 && s.Descriptors[len(s.Descriptors)-1].Kind == graph.Type
}

// fileNamespace is the namespace file declares (its namespace line), "" for none.
func fileNamespace(fs *files, file string, mv *protocol.RefactorMoves) string {
	if mv.Package == "" {
		return ""
	}
	for i := 1; ; i++ {
		l, ok := fs.line(file, i)
		if !ok {
			return ""
		}
		if t := strings.TrimSpace(l); strings.HasPrefix(t, mv.Package) {
			return strings.TrimRight(strings.TrimSpace(strings.TrimPrefix(t, mv.Package)), ";")
		}
	}
}

func fileImports(fs *files, file string) []string {
	var out []string
	for i := 1; ; i++ {
		l, ok := fs.line(file, i)
		if !ok {
			return out
		}
		out = append(out, strings.TrimSpace(l))
	}
}

func hasImport(fs *files, file string, mv *protocol.RefactorMoves, q string) bool {
	return slices.Contains(fileImports(fs, file), strings.ReplaceAll(mv.Import, "{name}", q))
}

func hasStaticImport(fs *files, file string, mv *protocol.RefactorMoves, q string) bool {
	return mv.StaticImport != "" && slices.Contains(fileImports(fs, file), strings.ReplaceAll(mv.StaticImport, "{name}", q))
}

// importsOther reports whether file imports another type named name than q.
func importsOther(fs *files, file string, mv *protocol.RefactorMoves, name, q string) bool {
	pre, post, _ := strings.Cut(mv.Import, "{name}")
	for _, l := range fileImports(fs, file) {
		if strings.HasPrefix(l, pre) && strings.HasSuffix(l, post) {
			got := strings.TrimSuffix(strings.TrimPrefix(l, pre), post)
			if got != q && strings.HasSuffix(got, "."+name) {
				return true
			}
		}
	}
	return false
}

func declaresType(g *graph.Graph, file, name string) bool {
	return slices.ContainsFunc(g.FileDecls(file), func(n graph.Node) bool { return isTypeKind(n.Kind) && n.Name == name })
}

// changes is the plan as a write takes it.
func (p *movePlan) changes() []fileChange {
	var out []fileChange
	for f, text := range p.contents {
		out = append(out, fileChange{path: f, to: f, old: p.was[f], text: text})
	}
	return out
}

// prove checks the settled graph after the move: each member is declared under its new owner and
// no longer under the old, with as many exact uses as it had.
func (p *movePlan) prove(g *graph.Graph) (bool, string) {
	for _, n := range p.moved {
		now := p.newIDs[n.ID]
		if m, ok := g.Node(n.ID); ok && m.Declared() {
			return false, label(n.ID) + " is still declared"
		}
		if m, ok := g.Node(now); !ok || !m.Declared() {
			return false, label(now) + " is not declared"
		}
		if got := len(exactSites(g, now)); got != p.uses[n.ID] {
			return false, fmt.Sprintf("%s had %d exact uses and has %d", label(now), p.uses[n.ID], got)
		}
	}
	return true, ""
}

// planned is prove with its reason as an answer says it.
func (p *movePlan) planned(g *graph.Graph) (bool, string) {
	ok, why := p.prove(g)
	return ok, "the compiler's references are not the planned ones (" + why + ")"
}

// move is the move tool: build, plan from exact facts or refuse, write with an undo record,
// build again, prove, or undo.
func (e *call) move(ctx context.Context, r tools.RefactorRequest) (string, error) {
	start := time.Now()
	if isFileAddress(r.Address) || strings.ContainsAny(r.Address, `/\`) && !strings.ContainsAny(r.Address, " #") {
		// A file moves by rename, which fixes its imports: the call to make instead.
		return "", refuse("Nothing was moved: move moves a member to another type; a file moves, its imports fixed, by rename: %s", callform.Of(ctx).MoveFile(r.Address, r.To))
	}
	v, _, err := e.exactView(ctx, r, "")
	if err != nil {
		return "", err
	}
	p, err := planMove(v.Graph, v.Root, v.Refactor, r.Address, r.To, builtMembers(v))
	if err != nil {
		if call, ok := typeMoveCall(v.Graph, v.Refactor, r.Address, r.To, callform.Of(ctx)); ok {
			return "", refuse("Nothing was moved: move moves a member to another type; a type moves to another package by rename to its qualified name: %s", call)
		}
		return "", err
	}
	run, apart, err := e.proven(ctx, r, v, p.changes(), "the move", false, []string{p.src.Name, bareNames(p.Address, "")[0]}, p.planned)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	uses := 0
	for _, n := range p.edited {
		uses += n
	}
	fmt.Fprintf(&b, "Moved %s to %s (%d declaration%s, %d use%s edited):", p.Address, p.dest.Label(), len(p.moved), plural(len(p.moved)), uses, plural(uses))
	fmt.Fprintf(&b, "\n  %s: lines %d-%d removed", p.src.File, p.block[0], p.block[1])
	fmt.Fprintf(&b, "\n  %s: the declaration%s added", p.dest.File, plural(len(p.moved)))
	for _, u := range requalified(e.rec, p.edited) {
		b.WriteString("\n  " + u)
	}
	for _, f := range slices.Sorted(mapKeys(p.imports)) {
		fmt.Fprintf(&b, "\n  %s: %s", f, strings.Join(p.imports[f], " "))
	}
	for _, f := range slices.Sorted(mapKeys(p.removed)) {
		fmt.Fprintf(&b, "\n  %s: removed %s", f, strings.Join(p.removed[f], " "))
	}
	fmt.Fprintf(&b, "\nChecked by JumpKick: %s; the compiler finds each moved member under %s with the uses it had, and nothing under %s (%s)%s.%s Strings that name it (reflection, configuration) were not searched.",
		e.buildPassed(ctx, r, run, ""), p.dest.Name, p.src.Name, since(start), apart, testsNotRun(r.Op, true, callform.Of(ctx)))
	return b.String(), nil
}

func mapKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// typeMoveCall is the rename that moves the type address names to the package to names, when
// its pack moves types: the call a move of a type is answered with.
func typeMoveCall(g *graph.Graph, rules map[string]*protocol.RefactorRules, address, to string, form callform.Form) (string, bool) {
	nodes, _ := query.Resolve(g, normAddress(address))
	nodes = slices.DeleteFunc(nodes, func(n graph.Node) bool { return !n.Declared() || !isTypeKind(n.Kind) })
	if len(nodes) != 1 {
		return "", false
	}
	if r := rulesFor(rules, nodes[0].ID); r == nil || !r.TypeMoves {
		return "", false
	}
	to = strings.TrimSpace(to)
	if !strings.HasSuffix(to, "."+nodes[0].Name) {
		to += "." + nodes[0].Name
	}
	return form.Rename(address, to), true
}

// requalified is a member move's lines for the files whose uses it requalified (edited: the uses
// per file), each with its count; past a screenful, counted by directory, the record keeping every
// file's line (editedLines).
func requalified(rec *record, edited map[string]int) []string {
	var out []string
	var counted []countedFile
	for _, f := range slices.Sorted(maps.Keys(edited)) {
		out = append(out, fmt.Sprintf("%s: %d use%s requalified", f, edited[f], plural(edited[f])))
		counted = append(counted, countedFile{f, edited[f]})
	}
	if len(strings.Join(out, "\n  ")) <= shownBudget {
		return out
	}
	rec.add("Requalified, each file with its uses:", out)
	out = countedLines(counted)
	for i := range out {
		out[i] = strings.TrimPrefix(strings.Replace(out[i], " line", " use", 1), "  ")
	}
	return out
}
