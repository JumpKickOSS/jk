package refactor

import (
	"bytes"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graph/extract/templates"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/protocol"
)

// A rename's uses by name that no compiler checks, beside the unbound uses in code:
//
//   - a template's expression reading the member (${account.owner}, {{.Total}}): a candidate the
//     trial may take when the proof or the tests need it; one read off a value named for the
//     member's type (account for Account) is taken with the planned edits, as a person reading
//     the page would;
//   - the name in a comment or a document, written as a use (Ledger.post, Account#getOwner,
//     [Statement.Total]; a type's name as a word), never a segment of a longer token
//     (inventory.reserve.max, reserve-timeout): listed apart, "in comments", and never taken on a
//     test's evidence, which says nothing of prose;
//   - a declaration's own doc comment that opens with its name (a convention some languages keep: "Total is …"):
//     edited with the declaration, since the old name there is simply wrong after the rename.

// templateUse reports whether an edge's context is a template's, and the value it is read off
// ("" when the template does not say).
func templateUse(ctx string) (string, bool) {
	if ctx == templates.Context {
		return "", true
	}
	q, ok := strings.CutPrefix(ctx, templates.Context+" ")
	return q, ok
}

// propertyForm is a template's spelling text of an accessor old renamed to to, by the rules'
// companions (owner for getOwner under get{Name}): the old and new spellings, false when text is
// not old's property or to is no accessor of the same form.
func propertyForm(r *protocol.RefactorRules, text, old, to string) (string, string, bool) {
	if r == nil {
		return "", "", false
	}
	for _, c := range r.Companions {
		pre, ok := strings.CutSuffix(c.Name, "{Name}")
		if !ok || pre == "" || strings.Contains(pre, "{") {
			continue
		}
		o, ok1 := strings.CutPrefix(old, pre)
		n, ok2 := strings.CutPrefix(to, pre)
		if ok1 && ok2 && lowerFirst(o) == text && startsUpper(o) && startsUpper(n) {
			return text, lowerFirst(n), true
		}
	}
	return "", "", false
}

func lowerFirst(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToLower(r)) + s[n:]
}

func startsUpper(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsUpper(r)
}

// ownerName is the simple name of the type declaring n, "" when its parent is no type.
func ownerName(g *graph.Graph, n graph.Node) string {
	if p, ok := g.Node(n.Parent); ok && isTypeKind(p.Kind) {
		return p.Name
	}
	return ""
}

// codeFile reports whether the graph reads p as code (not only by an outline-tier extractor: a
// template, a manifest, a document).
func codeFile(g *graph.Graph, p string) bool {
	n, ok := g.Node(graph.FileID(p))
	return ok && n.Tier != graph.Outline
}

// docFile reports whether p is a document whose every line is prose.
func docFile(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".md", ".markdown", ".adoc", ".rst", ".txt":
		return true
	}
	return false
}

// maxMentions bounds each kind of a rename's mentions (in comments, in strings): past it, a name is
// too common to be read in prose or text, and the answer says more were not listed.
const maxMentions = 40

// mentionWant is one renamed declaration a rename looks for in comments and strings.
type mentionWant struct {
	rn    Rename
	owner string // the declaring type's name, "" for a type (its name alone is the use) or a function
	// qual is what qualifies a use in a string: the declaring type's name, a function's package's.
	qual string
	decl string // its declaring file
	// called says a use is also its call, unqualified (name(…)): a function's, whose name alone is
	// too often something else.
	called bool
}

// mentions adds a declaration's own doc comment's leading name to the edits, and to the candidates
// every other place a comment or a document writes a renamed name as a use (in comments) and every
// place a string literal of a file jk parses does (in strings, stringUses).
func (p *Plan) mentions(g *graph.Graph, fs *files, root string, rules map[string]*protocol.RefactorRules) {
	type key struct {
		path      string
		line, col int
	}
	taken := map[key]bool{}
	for path, es := range p.Edits {
		for _, e := range es {
			taken[key{path, e.Span.Start.Line, e.Span.Start.Col}] = true
		}
	}
	for _, c := range p.Candidates {
		taken[key{c.Path, c.Span.Start.Line, c.Span.Start.Col}] = true
	}
	var opens []string // comment openers of every language the rules name
	for _, r := range rules {
		if r != nil {
			for _, c := range r.Comments {
				if !slices.Contains(opens, c) {
					opens = append(opens, c)
				}
			}
		}
	}
	renamed := map[string]bool{}
	for _, rn := range p.Renames {
		renamed[rn.Old] = true
	}
	var ws []mentionWant
	for _, rn := range p.Renames {
		if rn.Kind == graph.KindConstructor || rn.Name == rn.To {
			continue
		}
		n, _ := g.Node(rn.Old)
		w := mentionWant{rn: rn, decl: n.File}
		switch {
		case isTypeKind(rn.Kind):
		case ownerName(g, n) != "":
			w.owner = ownerName(g, n)
			w.qual = w.owner
		case rn.Kind == graph.KindFunction || rn.Kind == graph.KindMethod:
			// A function: its name alone is too often something else, but text writes it as a call
			// (name(…)), or qualified by its package.
			if parent, ok := g.Node(n.Parent); ok && parent.Kind == graph.KindModule {
				w.qual = parent.Name
			}
			w.called = true
		default:
			continue // a local, a parameter, a variable: its name in text is no use of it
		}
		ws = append(ws, w)
		p.prose = true
		// Its own doc comment.
		for _, d := range declSpans(g, n) {
			p.docLead(g, fs, n, d, rn, rulesFor(rules, rn.Old), func(s graph.Span) bool {
				k := key{d.File, s.Start.Line, s.Start.Col}
				if taken[k] {
					return false
				}
				taken[k] = true
				return true
			})
		}
	}
	if len(ws) == 0 {
		return
	}
	p.strs = true
	others := nameScopes(g, ws, renamed)
	var paths []string
	g.Nodes(func(n graph.Node) bool {
		if n.Type == graph.FileNode && n.File != "" && (docFile(n.File) || n.Tier != graph.Outline) {
			paths = append(paths, n.File)
		}
		return true
	})
	slices.Sort(paths)
	// Spellings in strings, found on the text first; a file holding one is parsed (below) for
	// where its strings are.
	type hit struct {
		w    mentionWant
		at   int
		span graph.Span
		bare bool
	}
	type parse struct {
		path string
		b    []byte
		hits []hit
	}
	var moved []string // the files the rename moves: a path to one is a mention
	for _, m := range p.Moves {
		moved = append(moved, m.From)
	}
	var prose []Candidate
	var parses []parse
	for _, f := range paths {
		b := scanText(root, f)
		if b == nil {
			continue
		}
		for _, w := range ws {
			owner, called := w.owner, false
			if w.called {
				// A function: qualified by its package, or called where no other declaration of
				// the name is.
				owner, called = w.qual, others[w.rn.Name][f] == nil
				if owner == "" && !called {
					continue
				}
			}
			for _, s := range proseUses(b, w.rn.Name, owner, f == w.decl, docFile(f), called, opens, moved) {
				k := key{f, s.Start.Line, s.Start.Col}
				if taken[k] {
					continue
				}
				if len(prose) == maxMentions {
					p.moreProse = true
					break
				}
				taken[k] = true
				line, _ := fs.line(f, s.Start.Line)
				prose = append(prose, Candidate{Path: f, Span: s, Grade: graph.Inferred, Symbol: w.rn.Old, Line: line, Old: w.rn.Name, New: w.rn.To, Where: inComment})
			}
		}
		if !codeFile(g, f) {
			continue
		}
		var starts []int
		var hits []hit
		for _, w := range ws {
			sc := others[w.rn.Name][f]
			for _, u := range stringUses(b, w.rn.Name, w.qual, isTypeKind(w.rn.Kind), f == w.decl, moved) {
				if starts == nil {
					starts = lineStarts(b)
				}
				s := graph.Span{Start: posOf(starts, u.at), End: posOf(starts, u.at+len(w.rn.Name))}
				if !taken[key{f, s.Start.Line, s.Start.Col}] && (u.qualified || sc.mine(s.Start)) {
					hits = append(hits, hit{w, u.at, s, u.bare})
				}
			}
		}
		if len(hits) > 0 {
			parses = append(parses, parse{f, b, hits})
		}
	}
	// Where each such file's strings are, by its language's reader, the files read at once.
	ranges := make([][]syntactic.Range, len(parses))
	known := make([]bool, len(parses))
	var wg sync.WaitGroup
	next := make(chan int)
	for range min(runtime.GOMAXPROCS(0), len(parses)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				rs, ok, err := syntactic.StringRanges(parses[i].path, parses[i].b)
				ranges[i], known[i] = rs, ok && err == nil
			}
		}()
	}
	for i := range parses {
		next <- i
	}
	close(next)
	wg.Wait()
	var strs []Candidate
	for i, ps := range parses {
		if !known[i] {
			p.unread = append(p.unread, ps.path)
			continue
		}
		for _, h := range ps.hits {
			if !inRanges(ranges[i], h.at, h.at+len(h.w.rn.Name)) {
				continue
			}
			k := key{ps.path, h.span.Start.Line, h.span.Start.Col}
			if taken[k] {
				continue
			}
			if len(strs) == maxMentions {
				p.moreStrs = true
				break
			}
			taken[k] = true
			line, _ := fs.line(ps.path, h.span.Start.Line)
			strs = append(strs, Candidate{Path: ps.path, Span: h.span, Grade: graph.Inferred, Symbol: h.w.rn.Old, Line: line, Old: h.w.rn.Name, New: h.w.rn.To, Where: inString, Bare: h.bare})
		}
	}
	if len(prose)+len(strs) > 0 {
		p.Candidates = append(append(p.Candidates, strs...), prose...)
		numberCandidates(p.Candidates)
	}
}

// scopes are, in one file that declares or uses another declaration of a renamed name, the
// extents of the declarations there that declare or use a renamed one (ours) and another (theirs).
type scopes struct{ ours, theirs []graph.Span }

// mine reports whether text at pos may mean the renamed declaration when it writes its name
// unqualified: in a file where no other declaration of the name is declared or used (s nil), or
// inside a declaration that declares or uses the renamed one and inside none that declares or uses
// another (a test calling Inventory.Reserve, not one calling DockSchedule.Reserve).
func (s *scopes) mine(pos graph.Pos) bool {
	if s == nil {
		return true
	}
	in := func(spans []graph.Span) bool {
		return slices.ContainsFunc(spans, func(x graph.Span) bool { return x.Contains(pos) })
	}
	return in(s.ours) && !in(s.theirs)
}

// nameScopes is, by renamed name, the files that declare or use another declaration of that name
// (one the rename does not rename: another type's method, a function of another package), with
// where in each the renamed one and the other are declared or used: the extents of the
// declarations holding each, by the compiler's references.
func nameScopes(g *graph.Graph, ws []mentionWant, renamed map[string]bool) map[string]map[string]*scopes {
	extent := func(id, file string) (graph.Span, bool) {
		n, ok := g.Node(id)
		if !ok || n.File != file || !n.Extent.Known() {
			return graph.Span{}, false
		}
		return n.Extent, true
	}
	out := map[string]map[string]*scopes{}
	for _, w := range ws {
		name := w.rn.Name
		if out[name] != nil {
			continue
		}
		byFile := map[string]*scopes{}
		out[name] = byFile
		at := func(file string) *scopes {
			if byFile[file] == nil {
				byFile[file] = &scopes{}
			}
			return byFile[file]
		}
		nodes, _ := g.Find(name, 0)
		for _, nd := range nodes {
			if nd.Name != name || nd.Kind == "" || nd.File == "" || renamed[nd.ID] || nd.Kind == graph.KindParameter || query.IsLocal(nd.ID) {
				continue
			}
			if x, ok := extent(nd.ID, nd.File); ok {
				at(nd.File).theirs = append(at(nd.File).theirs, x)
			} else {
				at(nd.File)
			}
			for _, e := range g.Occurrences(nd.ID) {
				if e.File == "" || e.Grade != graph.Bound {
					continue
				}
				sc := at(e.File)
				if x, ok := extent(e.From, e.File); ok {
					sc.theirs = append(sc.theirs, x)
				}
			}
		}
		for _, w2 := range ws {
			if w2.rn.Name != name {
				continue
			}
			if n, ok := g.Node(w2.rn.Old); ok {
				if sc := byFile[n.File]; sc != nil {
					if x, ok := extent(n.ID, n.File); ok {
						sc.ours = append(sc.ours, x)
					}
				}
			}
			for _, e := range g.Occurrences(w2.rn.Old) {
				if sc := byFile[e.File]; sc != nil && e.Grade == graph.Bound {
					if x, ok := extent(e.From, e.File); ok {
						sc.ours = append(sc.ours, x)
					}
				}
			}
		}
	}
	return out
}

// inRanges reports whether [s, e) lies inside one of rs (sorted by start, not overlapping).
func inRanges(rs []syntactic.Range, s, e int) bool {
	i, _ := slices.BinarySearchFunc(rs, s, func(r syntactic.Range, at int) int {
		if r.End <= at {
			return -1
		}
		if r.Start > at {
			return 1
		}
		return 0
	})
	return i < len(rs) && rs[i].Start <= s && e <= rs[i].End
}

// stringUse is a place text writes a renamed name as a use: its byte offset, whether it is
// qualified by its own type or package (qualifiedBy), and whether it is a type's name as a word
// alone (listed after the others).
type stringUse struct {
	at              int
	qualified, bare bool
}

// stringUses is every place in b, read as text, where name is written as a use the way a string
// would write it: qualified as comments write it (Owner.name, owner.name, Owner#name, Owner::name;
// #name in the declaring file, own; qualifiedBy), or as a call (name(…)); for a type, its name as a
// word. Never within a longer name or as a segment of a longer token (segment) unless that token is
// a path to a file the rename moves (moved, movedPath), and never qualified
// by another name (Journal.post when Ledger.post is renamed). qual is what qualifies it (its type, a
// function's package; "" for none). Which of these are inside a string literal, and which
// unqualified ones may mean another declaration of the name (nameScopes), is the caller's to say:
// this reads no syntax.
func stringUses(b []byte, name, qual string, isType, own bool, moved []string) []stringUse {
	if !bytes.Contains(b, []byte(name)) {
		return nil
	}
	var out []stringUse
	for off := 0; ; {
		j := bytes.Index(b[off:], []byte(name))
		if j < 0 {
			break
		}
		s, e := off+j, off+j+len(name)
		off = e
		if s > 0 && (nameByte(b[s-1]) || b[s-1] >= 0x80) || e < len(b) && (nameByte(b[e]) || b[e] >= 0x80) {
			continue
		}
		if segment(b, s, e, qual, !isType) && !movedPath(b, s, e, moved) {
			continue
		}
		dotted := s > 0 && (b[s-1] == '.' || b[s-1] == '#' || s > 1 && b[s-1] == ':' && b[s-2] == ':')
		call := e < len(b) && b[e] == '('
		switch {
		case qualifiedBy(b[:s], qual, own):
			out = append(out, stringUse{at: s, qualified: true})
		case isType:
			// A type's name as a word, or qualified by its package (shop.Inventory).
			out = append(out, stringUse{at: s, bare: !dotted && !call})
		case dotted:
			// Another name's member: Journal.post, inv.post.
		case call:
			out = append(out, stringUse{at: s})
		}
	}
	return out
}

// docLead edits the doc comment above declaration d of n when it opens with rn's old name (the
// comment lines the rules say document a declaration, directly above it); fresh reports whether a
// span is not yet edited or listed.
func (p *Plan) docLead(g *graph.Graph, fs *files, n graph.Node, d graph.Edge, rn Rename, r *protocol.RefactorRules, fresh func(graph.Span) bool) {
	if r == nil || len(r.Comments) == 0 || !d.Span.Start.Known() {
		return
	}
	start := d.Span.Start.Line
	if n.File == d.File && n.Span == d.Span && n.Extent.Start.Known() && n.Extent.Start.Line < start {
		start = n.Extent.Start.Line
	}
	top := 0
	for l := start - 1; l >= 1; l-- {
		text, ok := fs.line(d.File, l)
		t := strings.TrimSpace(text)
		if !ok || t == "" || !slices.ContainsFunc(r.Comments, func(c string) bool { return strings.HasPrefix(t, c) }) {
			break
		}
		top = l
	}
	if top == 0 {
		return
	}
	text, _ := fs.line(d.File, top)
	i := 0
	for i < len(text) && (text[i] == ' ' || text[i] == '\t' || text[i] == '/' || text[i] == '*' || text[i] == '#' || text[i] == '!') {
		i++
	}
	j := i
	for j < len(text) && nameByte(text[j]) {
		j++
	}
	if text[i:j] != rn.Name || i == 0 {
		return
	}
	s := graph.SpanOn(top, i+1, j+1)
	if !fresh(s) {
		return
	}
	p.Edits[d.File] = append(p.Edits[d.File], Edit{Path: d.File, Span: s, Old: rn.Name, New: rn.To})
	sortEdits(p.Edits[d.File])
	p.docs++
}

// scanText is workspace file p's text (under root) when a rename reads it for prose: a regular
// file of at most maxScan bytes, not binary; nil otherwise.
func scanText(root, p string) []byte {
	fn := filepath.Join(root, filepath.FromSlash(p))
	if st, err := os.Stat(fn); err != nil || !st.Mode().IsRegular() || st.Size() > maxScan {
		return nil
	}
	b, err := os.ReadFile(fn)
	if err != nil || bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 {
		return nil
	}
	return b
}

// proseUses is every place text b writes name as a use in a comment, or anywhere in a document
// (doc): Owner.name, Owner#name, Owner::name (owner's first letter in either case: ledger.post),
// #name in the declaring file (own), [Owner.name]; with called (a function's), also its call
// unqualified (name(…)); for a type (owner "", not called), the name as a word; never a segment of
// a longer token (segment: inventory.reserve.max) unless that token is a path to a file the rename
// moves (moved: src/shop/Inventory.java, its name the file's base name; movedPath). A comment is the inside of a
// /* */ block, what follows // on its line (outside a string), or a line that starts with another
// opener the rules name (#).
func proseUses(b []byte, name, owner string, own, doc, called bool, opens []string, moved []string) []graph.Span {
	if !bytes.Contains(b, []byte(name)) {
		return nil
	}
	var out []graph.Span
	block := false
	for i, l := range bytes.Split(b, []byte("\n")) {
		var in []bool // the bytes of l in a comment
		whole := doc || !block && lineComment(l, opens)
		if !whole {
			if in, block = commentBytes(l, block); in == nil {
				continue
			}
		}
		for off := 0; ; {
			j := bytes.Index(l[off:], []byte(name))
			if j < 0 {
				break
			}
			s, e := off+j, off+j+len(name)
			off = e
			if s > 0 && nameByte(l[s-1]) || e < len(l) && nameByte(l[e]) {
				continue
			}
			if !whole && !in[s] || (owner != "" || called) && !qualifiedBy(l[:s], owner, own) && !(called && isCall(l, s, e)) {
				continue
			}
			if segment(l, s, e, owner, owner != "" || called) && !movedPath(l, s, e, moved) {
				continue
			}
			out = append(out, graph.SpanOn(i+1, s+1, e+1))
		}
	}
	return out
}

// isCall reports whether the name at [s, e) of l is called unqualified: "(" right after it, no "."
// or "#" before it.
func isCall(l []byte, s, e int) bool {
	return e < len(l) && l[e] == '(' && (s == 0 || l[s-1] != '.' && l[s-1] != '#')
}

// qualifiedBy reports whether before (the line up to a use) ends with owner and ".", "#" or "::"
// (owner's first letter in either case), or, in the declaring file (own), with a "#" after no name.
func qualifiedBy(before []byte, owner string, own bool) bool {
	w, ok := qualifier(before)
	if !ok {
		return false
	}
	if w == "" {
		return own && before[len(before)-1] == '#'
	}
	return w == owner || w == lowerFirst(owner)
}

// qualifier is the name before (the line up to a use) ends with ahead of its ".", "#" or "::" ("" for
// none: "#name"); false when before ends with none of them.
func qualifier(before []byte) (string, bool) {
	n := len(before)
	switch {
	case n >= 2 && before[n-1] == ':' && before[n-2] == ':':
		n -= 2
	case n >= 1 && (before[n-1] == '.' || before[n-1] == '#'):
		n--
	default:
		return "", false
	}
	k := n
	for k > 0 && nameByte(before[k-1]) {
		k--
	}
	return string(before[k:n]), true
}

// segment reports whether the name at [s, e) of l is one segment of a longer token rather than a
// name of its own, so no mention of the declaration: joined by "-" or "/" to a name on either side
// (reserve-timeout, path/reserve/x); for a member (a type's or a package's), also followed by ".",
// "#" or "::" and a name (inventory.reserve.max), or qualified by owner's lower-cased spelling that
// a longer token's segments lead to (app.inventory.reserve). A qualifier spelled as declared may
// follow its own package's path (com.shop.Inventory#reserve, example.com/shop.Reserve), and a
// type's name may stand in a dotted path either side (com.shop.Inventory, Inventory.reserve):
// that is its qualified name.
func segment(l []byte, s, e int, owner string, member bool) bool {
	joined := func(at int, seps string) bool { // l[at] is one of seps between two names
		return at > 0 && at+1 < len(l) && strings.IndexByte(seps, l[at]) >= 0 && nameByte(l[at-1]) && nameByte(l[at+1])
	}
	if joined(s-1, "-/") || joined(e, "-/") {
		return true
	}
	if !member {
		return false
	}
	if joined(e, ".#") || e+2 < len(l) && l[e] == ':' && l[e+1] == ':' && nameByte(l[e+2]) {
		return true
	}
	w, ok := qualifier(l[:s])
	if !ok || w == "" || w == owner {
		return false
	}
	k := s - 1 - len(w)
	if l[s-1] == ':' {
		k--
	}
	return k > 0 && strings.IndexByte(".#:-/", l[k-1]) >= 0 && k > 1 && nameByte(l[k-2])
}

// movedPath reports whether the name at [s, e) of l is the base name of a path to a file the
// rename moves (one of moved, workspace-relative): the path token around it (names joined by ".",
// "-" or "/", a leading "./" and a closing "." aside) is that file's path or a tail of it holding
// its whole base name, with or without its extension, and the name is the base name's start. Such
// a path is the file's, and renaming the name in it writes the file's new path.
func movedPath(l []byte, s, e int, moved []string) bool {
	if len(moved) == 0 {
		return false
	}
	inPath := func(c byte) bool { return nameByte(c) || c == '.' || c == '-' || c == '/' }
	a, z := s, e
	for a > 0 && inPath(l[a-1]) {
		a--
	}
	for z < len(l) && inPath(l[z]) {
		z++
	}
	for z > e && l[z-1] == '.' {
		z--
	}
	tok := string(l[a:z])
	for strings.HasPrefix(tok, "./") {
		tok, a = tok[2:], a+2
	}
	for _, m := range moved {
		base := path.Base(m)
		ext := path.Ext(base)
		for _, f := range [][2]string{{m, base}, {strings.TrimSuffix(m, ext), strings.TrimSuffix(base, ext)}} {
			full, b := f[0], f[1]
			if (tok == full || strings.HasSuffix(full, "/"+tok)) && len(tok) >= len(b) && s-a == len(tok)-len(b) {
				return true
			}
		}
	}
	return false
}

// lineComment reports whether l is a comment line by an opener other than // and /* (which
// commentBytes reads): a # line, a block's "* " line where the block began out of sight.
func lineComment(l []byte, opens []string) bool {
	t := bytes.TrimSpace(l)
	for _, o := range opens {
		switch {
		case o == "//" || strings.HasPrefix(o, "/*"):
		case o == "*":
			// A block's line ("* text"), never a dereference (*p).
			if len(t) == 1 && t[0] == '*' || bytes.HasPrefix(t, []byte("* ")) {
				return true
			}
		case bytes.HasPrefix(t, []byte(o)):
			return true
		}
	}
	return false
}

// commentBytes marks the bytes of l inside a comment, block saying whether l starts inside a
// /* */ block; it returns the marks (nil when none) and whether the next line does.
func commentBytes(l []byte, block bool) ([]bool, bool) {
	var in []bool
	mark := func(from, to int) {
		if in == nil {
			in = make([]bool, len(l)+1)
		}
		for k := from; k < to; k++ {
			in[k] = true
		}
	}
	var quote byte
	start := 0
	for k := 0; k < len(l); k++ {
		c := l[k]
		switch {
		case block:
			if c == '*' && k+1 < len(l) && l[k+1] == '/' {
				mark(start, k)
				block = false
				k++
			}
		case quote != 0:
			if c == '\\' {
				k++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '`':
			quote = c
		case c == '/' && k+1 < len(l) && l[k+1] == '/':
			mark(k, len(l))
			return in, false
		case c == '/' && k+1 < len(l) && l[k+1] == '*':
			block, start = true, k
			k++
		}
	}
	if block {
		mark(start, len(l))
	}
	return in, block
}
