package gomove

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ast/astutil"

	"jumpkick.build/jk/protocol"
)

// write turns the planned edits into the change: each touched file's new text (spliced, its
// imports added and dropped, formatted), the moved declarations in their new file, refused if
// the imports after it would cycle; then the change as edits by line.
func (j *job) write() (*Change, error) {
	m := j.m
	ch := &Change{Notes: j.notes}
	if j.whole != "" {
		if err := j.packageDoc(); err != nil {
			return nil, err
		}
	}
	j.docLinks()
	finals := map[string][]byte{}
	deleted := map[string]bool{}
	destAdds := maps.Clone(j.destImports)
	if j.needP {
		destAdds[j.pPath] = j.pQual
	}
	newPkg := j.qName
	if j.external {
		newPkg += "_test"
	}
	var destText []byte
	if j.whole != "" {
		src, err := m.read(j.whole)
		if err != nil {
			return nil, err
		}
		text, err := splice(src, j.edits[j.whole])
		if err != nil {
			return nil, err
		}
		if destText, err = j.finish(text, newPkg, destAdds, importPaths(m.primary[j.whole].files[j.whole])); err != nil {
			return nil, err
		}
	} else {
		var blocks [][]byte
		for _, fn := range slices.Sorted(maps.Keys(j.extents)) {
			src, err := m.read(fn)
			if err != nil {
				return nil, err
			}
			var outside []tedit
			for _, e := range j.edits[fn] {
				if !j.inMoved(fn, e.s) {
					outside = append(outside, e)
				}
			}
			for _, x := range j.extents[fn] {
				var in []tedit
				for _, e := range j.edits[fn] {
					if e.s >= x.s && e.s < x.e {
						in = append(in, tedit{e.s - x.s, e.e - x.s, e.text})
					}
				}
				b, err := splice(src[x.s:x.e], in)
				if err != nil {
					return nil, err
				}
				blocks = append(blocks, bytes.TrimRight(b, "\n"))
				outside = append(outside, tedit{x.s, x.e, ""})
			}
			rest, err := splice(src, outside)
			if err != nil {
				return nil, err
			}
			f := m.primary[fn].files[fn]
			if !declaresAnything(rest) {
				deleted[fn] = true
				continue
			}
			if finals[fn], err = j.finish(rest, "", j.adds[fn], append(importPaths(f), keys(j.drops[fn])...)); err != nil {
				return nil, err
			}
		}
		body := bytes.Join(blocks, []byte("\n\n"))
		var base []byte
		drops := []string{}
		if exists(j.dest) {
			src, err := m.read(j.dest)
			if err != nil {
				return nil, err
			}
			if base, err = splice(src, j.edits[j.dest]); err != nil {
				return nil, err
			}
			base = append(bytes.TrimRight(base, "\n"), "\n\n"...)
			drops = keys(j.drops[j.dest])
			for p, q := range j.adds[j.dest] {
				destAdds[p] = q
			}
		} else {
			base = []byte("package " + j.qName + "\n\n")
		}
		var err error
		if destText, err = j.finish(append(base, append(body, '\n')...), "", destAdds, drops); err != nil {
			return nil, err
		}
	}
	for _, fn := range slices.Sorted(maps.Keys(j.edits)) {
		if _, done := finals[fn]; done || deleted[fn] || fn == j.whole || fn == j.dest || len(j.extents[fn]) > 0 {
			continue
		}
		src, err := m.read(fn)
		if err != nil {
			return nil, err
		}
		text, err := splice(src, j.edits[fn])
		if err != nil {
			return nil, err
		}
		if finals[fn], err = j.finish(text, "", j.adds[fn], keys(j.drops[fn])); err != nil {
			return nil, err
		}
	}
	if err := j.cycles(finals, deleted, destText); err != nil {
		return nil, err
	}
	// The change: edits by line, the moved file, the new file and the deleted ones.
	for _, fn := range slices.Sorted(maps.Keys(finals)) {
		src, _ := m.read(fn)
		ch.Edits = append(ch.Edits, lineEdits(m.rel(fn), src, finals[fn])...)
	}
	switch {
	case j.whole != "":
		src, _ := m.read(j.whole)
		ch.Edits = append(ch.Edits, lineEdits(m.rel(j.whole), src, destText)...)
		ch.Moves = append(ch.Moves, protocol.PathMove{From: m.rel(j.whole), To: j.wholeTo})
	case exists(j.dest):
		src, _ := m.read(j.dest)
		ch.Edits = append(ch.Edits, lineEdits(m.rel(j.dest), src, destText)...)
	default:
		ch.Creates = append(ch.Creates, protocol.NewFile{Path: m.rel(j.dest), Text: string(destText)})
	}
	for _, fn := range slices.Sorted(maps.Keys(deleted)) {
		ch.Deletes = append(ch.Deletes, m.rel(fn))
	}
	slices.SortStableFunc(ch.Edits, func(a, b protocol.SpanEdit) int { return strings.Compare(a.Path, b.Path) })
	return ch, nil
}

func keys(s map[string]bool) []string { return slices.Sorted(maps.Keys(s)) }

// importPaths are f's imports, but blank and dot ones.
func importPaths(f *ast.File) []string {
	var out []string
	for _, s := range f.Imports {
		if s.Name != nil && (s.Name.Name == "_" || s.Name.Name == ".") {
			continue
		}
		if p, err := strconv.Unquote(s.Path.Value); err == nil && p != "C" {
			out = append(out, p)
		}
	}
	return out
}

// declaresAnything reports whether Go source b declares anything (beyond its imports).
func declaresAnything(b []byte) bool {
	f, err := parser.ParseFile(token.NewFileSet(), "", b, parser.SkipObjectResolution)
	if err != nil {
		return true
	}
	for _, d := range f.Decls {
		if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.IMPORT {
			continue
		}
		return true
	}
	return false
}

// splice applies edits (by byte offset into b) to b.
func splice(b []byte, edits []tedit) ([]byte, error) {
	es := slices.Clone(edits)
	slices.SortStableFunc(es, func(x, y tedit) int {
		if x.s != y.s {
			return x.s - y.s
		}
		return x.e - y.e
	})
	var out bytes.Buffer
	at := 0
	for i, e := range es {
		if e.s < at || e.e < e.s || e.e > len(b) {
			if i > 0 && e == es[i-1] {
				continue
			}
			return nil, fmt.Errorf("gomove: overlapping edits at byte %d", e.s)
		}
		out.Write(b[at:e.s])
		out.WriteString(e.text)
		at = e.e
	}
	out.Write(b[at:])
	return out.Bytes(), nil
}

// finish is Go source text with its package clause named pkg (when set), adds imported (path to
// the name it is used by), each of drops dropped where nothing uses it, formatted.
func (j *job) finish(text []byte, pkg string, adds map[string]string, drops []string) ([]byte, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "", text, parser.ParseComments)
	if err != nil {
		return nil, fmt.Errorf("gomove: the moved text does not parse (%v):\n%s", err, text)
	}
	if pkg != "" {
		f.Name.Name = pkg
	}
	for _, p := range slices.Sorted(maps.Keys(adds)) {
		name := adds[p]
		if name == j.pkgName(p) && name == path.Base(p) {
			name = ""
		}
		astutil.AddNamedImport(fset, f, name, p)
	}
	for _, p := range drops {
		var spec *ast.ImportSpec
		for _, s := range f.Imports {
			if q, _ := strconv.Unquote(s.Path.Value); q == p {
				spec = s
			}
		}
		if spec == nil {
			continue
		}
		name := j.pkgName(p)
		specName := ""
		if spec.Name != nil {
			name, specName = spec.Name.Name, spec.Name.Name
		}
		if name == "_" || name == "." || usesName(f, name) {
			continue
		}
		astutil.DeleteNamedImport(fset, f, specName, p)
	}
	var b bytes.Buffer
	if err := format.Node(&b, fset, f); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// pkgName is the declared name of the package at import path p, as the load read it.
func (j *job) pkgName(p string) string {
	switch j.canon(p) {
	case j.pPath:
		return j.pName
	case j.qPath:
		return j.qName
	}
	for _, u := range j.m.units {
		for _, ip := range u.pkg.Imports {
			if ip.PkgPath == p && ip.Name != "" {
				return ip.Name
			}
		}
		if u.pkg.PkgPath == p {
			return u.pkg.Name
		}
	}
	base := path.Base(p)
	if i := strings.LastIndexByte(base, '.'); i > 0 && strings.HasPrefix(base[i:], ".v") {
		base = base[:i]
	}
	return base
}

// usesName reports whether f has a selector on the top-level name n (an import's use), and not on a
// local of that name, which the parser resolved (k6, err := k6.Run()).
func usesName(f *ast.File, n string) bool {
	used := false
	ast.Inspect(f, func(x ast.Node) bool {
		if s, ok := x.(*ast.SelectorExpr); ok {
			if id, ok := s.X.(*ast.Ident); ok && id.Name == n && id.Obj == nil {
				used = true
			}
		}
		return !used
	})
	return used
}

// packageDoc edits a moved file's package doc comment: it names the new package, or goes when
// the new package has one already.
func (j *job) packageDoc() error {
	m := j.m
	f := m.primary[j.whole].files[j.whole]
	if f.Doc == nil || j.external {
		return nil
	}
	tf := m.tf(f)
	prefix := "// Package " + j.pName
	first := f.Doc.List[0]
	if !strings.HasPrefix(first.Text, prefix) {
		return nil
	}
	if j.qExists {
		for _, u := range m.unitsOf(j.qPath) {
			for fn, of := range u.files {
				if of.Doc != nil && fn != j.whole && !strings.HasSuffix(fn, "_test.go") {
					src, _ := m.read(j.whole)
					s := tf.Offset(f.Doc.Pos())
					e := tf.Offset(f.Doc.End())
					for e < len(src) && src[e] != '\n' {
						e++
					}
					if e < len(src) {
						e++
					}
					j.edit(j.whole, s, e, "")
					j.notes = append(j.notes, fmt.Sprintf("Its package doc comment went: package %s has one (%s).", j.qName, m.rel(fn)))
					return nil
				}
			}
		}
	}
	s := tf.Offset(first.Pos()) + len("// Package ")
	j.edit(j.whole, s, s+len(j.pName), j.qName)
	return nil
}

// docLink is a doc link: [Name], [Name.Member], [pkg.Name], [pkg.Name.Member], each maybe [*…];
// pkg a package's name or import path.
var docLink = regexp.MustCompile(`\[\*?([A-Za-z_][\w./-]*)\]`)

// link is a doc link read: its qualifier (the package, "" for none) and the name it links,
// with their offsets in the link's text.
type link struct {
	qual, name string
	qs, ns     int
}

// parseLink reads a doc link's text (between the brackets, past a *); isType says whether an
// unqualified first part names a type of the file's package ([Type.Member]).
func parseLink(text string, at int, isType func(string) bool) link {
	head, tail := "", text
	if i := strings.LastIndexByte(text, '/'); i >= 0 {
		head, tail = text[:i+1], text[i+1:]
	}
	parts := strings.Split(tail, ".")
	switch {
	case len(parts) == 1 && head == "":
		return link{name: parts[0], qs: at, ns: at}
	case len(parts) == 2 && head == "" && isType(parts[0]):
		return link{name: parts[0], qs: at, ns: at}
	case len(parts) == 2 || len(parts) == 3:
		q := head + parts[0]
		return link{qual: q, name: parts[1], qs: at, ns: at + len(q) + 1}
	}
	return link{}
}

// docLinks edits the doc links naming what moves (in the old package, unqualified; elsewhere,
// qualified by the old package) and, in what moves, those naming the old package's other names.
func (j *job) docLinks() {
	m := j.m
	pu := m.plainUnit(j.pPath)
	pLevel := func(n string) types.Object {
		if pu == nil {
			return nil
		}
		return pu.pkg.Types.Scope().Lookup(n)
	}
	for _, fn := range m.sortedFiles() {
		u := m.primary[fn]
		f := u.files[fn]
		tf := m.tf(f)
		pIn, to := "", j.qPath
		for _, s := range f.Imports {
			if p, _ := strconv.Unquote(s.Path.Value); j.isP(u, p) {
				pIn, to = j.pName, j.newPath(p)
				if s.Name != nil {
					pIn = s.Name.Name
				}
			}
		}
		inP := j.inP(u, f)
		isType := func(n string) bool {
			if !inP && !j.inMoved(fn, 0) {
				_, ok := u.pkg.Types.Scope().Lookup(n).(*types.TypeName)
				return ok
			}
			_, ok := pLevel(n).(*types.TypeName)
			return ok
		}
		for _, g := range f.Comments {
			for _, c := range g.List {
				base := tf.Offset(c.Pos())
				for _, sm := range docLink.FindAllStringSubmatchIndex(c.Text, -1) {
					l := parseLink(c.Text[sm[2]:sm[3]], base+sm[2], isType)
					if l.name == "" || j.external {
						continue
					}
					moved := j.inMoved(fn, l.qs)
					var s, e int
					var text string
					switch {
					case moved && l.qual == "" && !j.names[l.name] && pLevel(l.name) != nil && pLevel(l.name).Exported():
						s, e, text = l.qs, l.qs, j.linkQual(j.needP, j.pQual, j.pPath)+"."
					case moved:
						continue
					case l.qual == "" && inP && j.names[l.name]:
						q, ok := j.adds[fn][j.qPath]
						s, e, text = l.qs, l.qs, j.linkQual(ok, q, j.qPath)+"."
					case l.qual != "" && (l.qual == pIn || j.isP(u, l.qual)) && j.names[l.name] && !inP:
						if j.inQ(u, f) {
							s, e, text = l.qs, l.ns, ""
							break
						}
						q, ok := j.adds[fn][to]
						if qq, has := j.qquals[occImport{fn, to}]; has && !ok {
							q, ok = qq, true
						}
						s, e, text = l.qs, l.qs+len(l.qual), j.linkQual(ok, q, to)
					default:
						continue
					}
					if !slices.ContainsFunc(j.edits[fn], func(x tedit) bool { return s < x.e && x.s < e || s == x.s }) {
						j.edit(fn, s, e, text)
					}
				}
			}
		}
	}
}

func (j *job) linkQual(imported bool, q, p string) string {
	if imported && q != "" {
		return q
	}
	return p
}

// cycles refuses a change whose imports would make a cycle among the workspace's packages
// (their tests in the package included: a test cannot import what imports its package).
func (j *job) cycles(finals map[string][]byte, deleted map[string]bool, dest []byte) error {
	m := j.m
	local := map[string]bool{j.qPath: true}
	for _, u := range m.units {
		if !u.apart {
			local[u.pkg.PkgPath] = true
		}
	}
	edges := map[string]map[string]bool{}
	addAll := func(pkg string, imps []string) {
		if edges[pkg] == nil {
			edges[pkg] = map[string]bool{}
		}
		for _, p := range imps {
			if local[p] && p != pkg {
				edges[pkg][p] = true
			}
		}
	}
	parse := func(b []byte) []string {
		f, err := parser.ParseFile(token.NewFileSet(), "", b, parser.ImportsOnly)
		if err != nil {
			return nil
		}
		return importPaths(f)
	}
	for _, fn := range m.sortedFiles() {
		u := m.primary[fn]
		f := u.files[fn]
		if u.apart || deleted[fn] || strings.HasSuffix(f.Name.Name, "_test") || fn == j.whole || fn == j.dest {
			continue
		}
		if b, ok := finals[fn]; ok {
			addAll(u.pkg.PkgPath, parse(b))
		} else {
			addAll(u.pkg.PkgPath, importPaths(f))
		}
	}
	if !j.external {
		addAll(j.qPath, parse(dest))
	}
	// A path from the new package back to itself.
	var stack []string
	onStack := map[string]bool{}
	done := map[string]bool{}
	var found []string
	var visit func(p string) bool
	visit = func(p string) bool {
		if onStack[p] {
			i := slices.Index(stack, p)
			found = append(slices.Clone(stack[i:]), p)
			return true
		}
		if done[p] {
			return false
		}
		onStack[p] = true
		stack = append(stack, p)
		for _, n := range slices.Sorted(maps.Keys(edges[p])) {
			if visit(n) {
				return true
			}
		}
		stack = stack[:len(stack)-1]
		onStack[p] = false
		done[p] = true
		return false
	}
	if !visit(j.qPath) {
		return nil
	}
	why := ""
	if j.needP && slices.Contains(found, j.pPath) {
		why = fmt.Sprintf(" (%s still uses %s of package %s)", j.what, strings.Join(j.usesOfP, ", "), j.pName)
	}
	return refuse("the move would make an import cycle: %s%s.\nTry: move what it uses along with it, or move it to a package that none of these imports.", strings.Join(found, " → "), why)
}

// lineEdits are the edits turning old into new, one per run of changed lines: workspace path p.
func lineEdits(p string, old, new []byte) []protocol.SpanEdit {
	a, b := splitLines(old), splitLines(new)
	var out []protocol.SpanEdit
	for _, h := range diffLines(a, b) {
		e := protocol.SpanEdit{Path: p, Line: h.a0 + 1, Col: 1, EndLine: h.a1 + 1, EndCol: 1,
			Old: strings.Join(a[h.a0:h.a1], ""), New: strings.Join(b[h.b0:h.b1], "")}
		if h.a1 == len(a) && len(a) > 0 && !strings.HasSuffix(a[len(a)-1], "\n") {
			e.EndLine, e.EndCol = len(a), len(a[len(a)-1])+1
		}
		if h.a0 == len(a) && len(a) > 0 && !strings.HasSuffix(a[len(a)-1], "\n") {
			e.Line, e.Col = len(a), len(a[len(a)-1])+1
		}
		out = append(out, e)
	}
	return out
}

// splitLines is b's lines, each with its newline.
func splitLines(b []byte) []string {
	var out []string
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			out = append(out, string(b))
			break
		}
		out = append(out, string(b[:i+1]))
		b = b[i+1:]
	}
	return out
}
