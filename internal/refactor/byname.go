package refactor

import (
	"bytes"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/templates"
	"jumpkick.build/jk/protocol"
)

// A rename's uses by name that no compiler checks, beside the unbound uses in code:
//
//   - a template's expression reading the member (${account.owner}, {{.Total}}): a candidate the
//     trial may take when the proof or the tests need it; one read off a value named for the
//     member's type (account for Account) is taken with the planned edits, as a person reading
//     the page would;
//   - the name in a comment or a document, written as a use (Ledger.post, Account#getOwner,
//     [Statement.Total]; a type's name as a word): listed apart, "in comments", and never taken
//     on a test's evidence, which says nothing of prose;
//   - a declaration's own doc comment that opens with its name (Go's convention: "Total is …"):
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

// maxInComments bounds the comment candidates of one rename: past it, a name is too common to be
// read in prose.
const maxInComments = 40

// inComments adds a declaration's own doc comment's leading name to the edits, and every other
// place a comment or a document writes a renamed name as a use to the candidates (in comments).
func (p *Plan) inComments(g *graph.Graph, fs *files, root string, rules map[string]*protocol.RefactorRules) {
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
	type want struct {
		rn    Rename
		owner string // the declaring type's name, "" for a type: its name alone is the use
		decl  string // its declaring file
	}
	var ws []want
	for _, rn := range p.Renames {
		if rn.Kind == graph.KindConstructor || rn.Name == rn.To {
			continue
		}
		n, _ := g.Node(rn.Old)
		w := want{rn: rn, decl: n.File}
		if !isTypeKind(rn.Kind) {
			if w.owner = ownerName(g, n); w.owner == "" {
				continue // a function: its name alone in prose is too often something else
			}
		}
		ws = append(ws, w)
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
	var paths []string
	g.Nodes(func(n graph.Node) bool {
		if n.Type == graph.FileNode && n.File != "" && (docFile(n.File) || n.Tier != graph.Outline) {
			paths = append(paths, n.File)
		}
		return true
	})
	slices.Sort(paths)
	var found []Candidate
	for _, f := range paths {
		if len(found) >= maxInComments {
			break
		}
		b := scanText(root, f)
		if b == nil {
			continue
		}
		for _, w := range ws {
			for _, s := range proseUses(b, w.rn.Name, w.owner, f == w.decl, docFile(f), opens) {
				k := key{f, s.Start.Line, s.Start.Col}
				if taken[k] {
					continue
				}
				taken[k] = true
				line, _ := fs.line(f, s.Start.Line)
				found = append(found, Candidate{Path: f, Span: s, Grade: graph.Inferred, Symbol: w.rn.Old, Line: line, Old: w.rn.Name, New: w.rn.To, Where: inComment})
			}
		}
	}
	if len(found) > 0 {
		p.Candidates = append(p.Candidates, found...)
		numberCandidates(p.Candidates)
	}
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
// (doc): Owner.name, Owner#name (owner's first letter in either case: ledger.post), #name in the
// declaring file (own), [Owner.name]; for a type (owner ""), the name as a word. A comment is the
// inside of a /* */ block, what follows // on its line (outside a string), or a line that starts
// with another opener the rules name (#).
func proseUses(b []byte, name, owner string, own, doc bool, opens []string) []graph.Span {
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
			if !whole && !in[s] || owner != "" && !qualifiedBy(l[:s], owner, own) {
				continue
			}
			out = append(out, graph.SpanOn(i+1, s+1, e+1))
		}
	}
	return out
}

// qualifiedBy reports whether before (the line up to a use) ends with owner and "." or "#" (owner's
// first letter in either case), or, in the declaring file (own), with a "#" after no name.
func qualifiedBy(before []byte, owner string, own bool) bool {
	if len(before) == 0 || before[len(before)-1] != '.' && before[len(before)-1] != '#' {
		return false
	}
	q := before[:len(before)-1]
	k := len(q)
	for k > 0 && nameByte(q[k-1]) {
		k--
	}
	w := string(q[k:])
	if w == "" {
		return own && before[len(before)-1] == '#'
	}
	return w == owner || w == lowerFirst(owner)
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
