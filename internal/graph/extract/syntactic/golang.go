package syntactic

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/envconfig"
	"jumpkick.build/jk/internal/graph/extract/ids"
)

// goPredeclared are Go's predeclared identifiers: a use of one that no
// declaration shadows produces nothing.
var goPredeclared = map[string]bool{
	"bool": true, "byte": true, "complex64": true, "complex128": true, "error": true, "float32": true,
	"float64": true, "int": true, "int8": true, "int16": true, "int32": true, "int64": true, "rune": true,
	"string": true, "uint": true, "uint8": true, "uint16": true, "uint32": true, "uint64": true,
	"uintptr": true, "any": true, "comparable": true, "true": true, "false": true, "iota": true, "nil": true,
	"append": true, "cap": true, "clear": true, "close": true, "complex": true, "copy": true, "delete": true,
	"imag": true, "len": true, "make": true, "max": true, "min": true, "new": true, "panic": true,
	"print": true, "println": true, "real": true, "recover": true,
}

// goLiteralNames are the predeclared constants: a use produces nothing,
// even where a declaration shadows one.
var goLiteralNames = map[string]bool{"true": true, "false": true, "nil": true, "iota": true}

const goParseMode = parser.ParseComments | parser.SkipObjectResolution | parser.AllErrors

// parseGo reads a Go file with go/parser and walks its syntax tree. A file
// with syntax errors is read again a declaration at a time (chunks), keeps
// what the trees hold and is marked partial: the parser drops what it cannot
// read, so the facts may be missing some.
func (x *extractor) parseGo(b *graph.Builder, p string, src []byte) (partial bool) {
	w := &base{b: b, src: src}
	g := newGoWalker(w, x.opts, p)
	defer func() {
		// A walker panic must not take the daemon down: the file keeps the
		// facts found so far, marked partial.
		if r := recover(); r != nil {
			partial = true
		}
	}()
	f, err := parser.ParseFile(g.fset, p, src, goParseMode)
	if err == nil {
		g.addFile(f, 0, 0)
		g.items = make([]goItem, len(f.Decls))
		for i, d := range f.Decls {
			g.items[i] = goItem{decl: d}
		}
		g.run(f)
		return false
	}
	g.broken = true
	g.run(g.chunks())
	return true
}

// goItem is one package-level declaration and, in a broken file, the
// statements an error left after a function that belong to its body.
type goItem struct {
	decl    ast.Decl
	orphans []ast.Stmt
}

// goShift maps a parsed file's positions to the source's: a chunk of a
// broken file is parsed behind a stand-in package clause.
type goShift struct{ lines, offset int }

type goWalker struct {
	*base
	mod, ip string
	path    string
	fset    *token.FileSet
	shifts  map[*token.File]goShift
	items   []goItem
	broken  bool
	imports map[string]string            // local package name -> import path
	dots    []string                     // dot-imported paths
	structs map[string]map[string]string // struct type -> field -> qualified type
	from    string                       // the enclosing global declaration
	parent  string                       // the enclosing declaration of a local
	// orphans are statements that belong to the function being walked (a
	// parse error cut its body off).
	orphans  []ast.Stmt
	declared map[graph.Pos]bool // name positions of global declarations
	types    map[*binding]bool  // the local bindings that name types
	// declLines are the lines of a broken file where a package-level
	// declaration keyword starts in column 1 (outside strings and comments).
	declLines map[int]bool
	// The routers the file imports (nil until asked), the route prefixes variables carry, and
	// the gorilla calls whose methods a .Methods(…) around them named (goroutes.go).
	routerSet   *goRouter
	routePrefix map[string]string
	methodsDone []*ast.CallExpr
	// The router keys of the function being walked, its key prefix and the names it returns
	// (gomounts.go).
	routeScope map[string]string
	scopeBase  string
	returned   map[string]bool
	// The route bindings nested scopes shadowed, by scope (goroutes.go: push, pop), and the
	// closure a chi Route call gives its router.
	routeUndo   []routeBind
	routeFrames []int
	routeLit    *ast.FuncLit

	// The functions that register a route they are given (goroutehelper.go), by a local
	// variable's binding and by a declared function's key, and where the call being read
	// through one writes the pattern (nil: where the router's own call does).
	routeLocals map[*binding]*routeHelper
	routeDecls  map[string]*routeHelper
	routeAt     *graph.Span
	// The clients the file imports (nil until asked), the base URLs client variables carry and
	// the file's string constants (nil until asked; goclients.go).
	clientSet   *goClient
	clientBases map[string]string
	consts      map[string]*string
	// envAt are the string literals a read or a definition of a variable was anchored at.
	envAt map[token.Pos]bool
	// The client wrappers (goclientwrap.go): the workspace's module paths, the key of the
	// function being walked, its string parameters' places and the URL texts its variables hold,
	// and the file's wrappers and calls of wrappers.
	goMods    []string
	wrapKey   string
	urlParams map[*binding]int
	urlVals   map[*binding]string
	wraps     wrappers
}

func newGoWalker(b *base, o Options, p string) *goWalker {
	b.scheme = ids.SchemeGo
	mod, ip := o.goPackage(p)
	g := &goWalker{base: b, mod: mod, ip: ip, path: p, fset: token.NewFileSet(), shifts: map[*token.File]goShift{},
		imports: map[string]string{}, structs: map[string]map[string]string{}, declared: map[graph.Pos]bool{},
		types: map[*binding]bool{}}
	for _, m := range o.GoModules {
		g.goMods = append(g.goMods, m.Path)
	}
	return g
}

func (g *goWalker) addFile(f *ast.File, lines, offset int) {
	if tf := g.fset.File(f.FileStart); tf != nil {
		g.shifts[tf] = goShift{lines, offset}
	}
}

func goVisibility(name string) string {
	r, _ := utf8.DecodeRuneInString(name)
	if unicode.IsUpper(r) {
		return graph.VisPublic
	}
	return graph.VisPackage
}

// pos is p in the source: 1-based line and byte column, //line directives
// ignored.
func (g *goWalker) pos(p token.Pos) graph.Pos {
	tf := g.fset.File(p)
	if tf == nil {
		// The end of a node an error left open at the end of the file
		// ("}" missing) lies one past it.
		if tf = g.fset.File(p - 1); tf == nil || !p.IsValid() {
			return graph.Pos{}
		}
		ps := tf.PositionFor(p-1, false)
		return graph.Pos{Line: ps.Line + g.shifts[tf].lines, Col: ps.Column + 1}
	}
	ps := tf.PositionFor(p, false)
	return graph.Pos{Line: ps.Line + g.shifts[tf].lines, Col: ps.Column}
}

// off is p's byte offset in the source, -1 when unknown.
func (g *goWalker) off(p token.Pos) int {
	tf := g.fset.File(p)
	if tf == nil || !p.IsValid() {
		return -1
	}
	o := tf.Offset(p) + g.shifts[tf].offset
	if o < 0 || o > len(g.src) {
		return -1
	}
	return o
}

// span is from to to; a broken tree's end that is unknown or before the
// start is the start.
func (g *goWalker) span(from, to token.Pos) graph.Span {
	sp := graph.Span{Start: g.pos(from), End: g.pos(to)}
	if !sp.End.Known() || sp.End.Less(sp.Start) {
		sp.End = sp.Start
	}
	return sp
}

func (g *goWalker) nodeSpan(n ast.Node) graph.Span { return g.span(n.Pos(), n.End()) }

// real reports whether id was read from the source: on a syntax error the
// parser makes up an identifier "_", which no symbol may carry.
func (g *goWalker) real(id *ast.Ident) bool {
	if id == nil || id.Name == "" || !id.Pos().IsValid() {
		return false
	}
	o := g.off(id.Pos())
	return o >= 0 && o+len(id.Name) <= len(g.src) && string(g.src[o:o+len(id.Name)]) == id.Name
}

// sig is the source from p to e on one line (see base.signature).
func (g *goWalker) sig(p, e token.Pos) string {
	s, t := g.off(p), g.off(e)
	if s < 0 || t < 0 {
		return ""
	}
	return g.signature(uint32(s), uint32(t))
}

func goDoc(cg *ast.CommentGroup) string {
	if cg == nil {
		return ""
	}
	parts := make([]string, 0, len(cg.List))
	for i := len(cg.List) - 1; i >= 0; i-- {
		parts = append(parts, cg.List[i].Text)
	}
	return docText(parts)
}

func (g *goWalker) run(f *ast.File) {
	// The package clause decides the import path of an external test package.
	pkg := f.Name
	if !g.real(pkg) || !f.Package.IsValid() {
		pkg = nil
	}
	if pkg != nil && strings.HasSuffix(pkg.Name, "_test") && strings.HasSuffix(g.path, "_test.go") {
		g.ip += "_test"
	}
	g.push(false)
	for _, imp := range f.Imports {
		g.collectImport(imp)
	}
	// First pass: the file's package-level names, so a use anywhere in the
	// file finds a declaration below it.
	for _, it := range g.items {
		switch d := it.decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil && g.real(d.Name) {
				g.bind(&binding{name: d.Name.Name, sym: ids.Go(g.mod, g.ip, ids.Method(d.Name.Name, "")).String()})
			}
		case *ast.GenDecl:
			switch d.Tok {
			case token.TYPE:
				for _, s := range d.Specs {
					ts, ok := s.(*ast.TypeSpec)
					if !ok || !g.real(ts.Name) {
						continue
					}
					name := ts.Name.Name
					g.bind(&binding{name: name, sym: ids.Go(g.mod, g.ip, ids.Type(name)).String(), typeOwner: g.ip + "." + name})
					if st, ok := ts.Type.(*ast.StructType); ok {
						g.collectFields(name, st)
					}
				}
			case token.CONST, token.VAR:
				for _, s := range d.Specs {
					vs, ok := s.(*ast.ValueSpec)
					if !ok {
						continue
					}
					typ := g.typeDesc(vs.Type)
					for i, id := range vs.Names {
						t := typ
						if t == "" && len(vs.Values) == len(vs.Names) {
							t = g.literalType(vs.Values[i])
						}
						g.bind(&binding{name: id.Name, sym: ids.Go(g.mod, g.ip, ids.Term(id.Name)).String(), typ: t})
					}
				}
			}
		}
	}
	g.defineFuncs()
	if pkg != nil {
		g.b.Decl(graph.Decl{Symbol: ids.Go(g.mod, g.ip).String(), Kind: graph.KindModule, Subkind: "package",
			Name: pkg.Name, Span: g.nodeSpan(pkg), Extent: g.span(f.Package, pkg.End()), Doc: goDoc(f.Doc)})
	}
	for _, imp := range f.Imports {
		if p, sp, ok := g.importPath(imp); ok {
			g.qualifiedAt("", p, graph.RelImport, sp)
		}
	}
	for _, it := range g.items {
		g.from, g.parent = "", ""
		g.orphans = it.orphans
		switch d := it.decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				g.funcDecl(d)
			} else {
				g.methodDecl(d)
			}
		case *ast.GenDecl:
			switch d.Tok {
			case token.TYPE:
				g.typeDecl(d, false)
			case token.CONST, token.VAR:
				g.valueDecl(d)
			}
		}
		g.orphans = nil
	}
	if g.broken {
		g.recoverLines()
	}
	g.wraps.emit(g.b)
	g.pop()
}

// chunks reads a broken file again a declaration at a time. gofmt starts
// every package-level declaration in column 1, so the source is cut before
// each func, type, const or var token there (the scanner skips strings and
// comments), with the comment lines directly above it, and each piece is
// parsed alone: an error stays inside its declaration. The header (package
// clause and imports) is parsed as it is. A function whose body an error cut
// short (a lost brace) leaves statements behind it in its piece: they are
// parsed again as its body. The header's file is returned.
func (g *goWalker) chunks() *ast.File {
	type tok struct {
		pos, line, col, endLine int // pos: offset
		tok                     token.Token
	}
	var toks []tok
	g.declLines = map[int]bool{}
	tf := token.NewFileSet().AddFile(g.path, -1, len(g.src))
	var sc scanner.Scanner
	sc.Init(tf, g.src, func(token.Position, string) {}, scanner.ScanComments)
	for {
		p, t, lit := sc.Scan()
		if t == token.EOF {
			break
		}
		if t == token.SEMICOLON && lit == "\n" {
			continue
		}
		ps := tf.Position(p)
		end := ps.Line
		if t == token.COMMENT {
			end += strings.Count(lit, "\n")
		}
		toks = append(toks, tok{pos: ps.Offset, line: ps.Line, col: ps.Column, endLine: end, tok: t})
		if ps.Column == 1 && (t == token.FUNC || t == token.TYPE || t == token.CONST || t == token.VAR) {
			g.declLines[ps.Line] = true
		}
	}
	// Cut points: line starts, each before a declaration and its doc comment.
	type cut struct{ off, line int }
	var cuts []cut
	for i, t := range toks {
		if t.col != 1 || t.tok == token.COMMENT || !g.declLines[t.line] {
			continue
		}
		start, line := t.pos, t.line
		for j := i - 1; j >= 0 && toks[j].tok == token.COMMENT && toks[j].col == 1 && toks[j].endLine == line-1; j-- {
			start, line = toks[j].pos, toks[j].line
		}
		if len(cuts) == 0 || start > cuts[len(cuts)-1].off {
			cuts = append(cuts, cut{start, line})
		}
	}
	cuts = append(cuts, cut{len(g.src), 0})
	header, _ := parser.ParseFile(g.fset, g.path, g.src[:cuts[0].off], goParseMode)
	if header == nil {
		header = &ast.File{}
	} else {
		g.addFile(header, 0, 0)
	}
	for i := 0; i+1 < len(cuts); i++ {
		g.chunk(cuts[i].off, cuts[i].line, cuts[i+1].off)
	}
	return header
}

// lineStart is the offset of the start of the line holding offset o.
func lineStart(src []byte, o int) int {
	return bytes.LastIndexByte(src[:o], '\n') + 1
}

// reparse parses src[start:end] behind prefix and returns the file, its
// positions mapped to the source. start is the start of line; the bytes
// from start to blank are read as spaces.
func (g *goWalker) reparse(prefix string, start, line, end int, blank int) *ast.File {
	buf := make([]byte, 0, len(prefix)+end-start)
	buf = append(buf, prefix...)
	buf = append(buf, g.src[start:end]...)
	for i := len(prefix); i < len(prefix)+blank-start; i++ {
		if buf[i] != '\n' {
			buf[i] = ' '
		}
	}
	f, _ := parser.ParseFile(g.fset, g.path, buf, goParseMode)
	if f == nil {
		return nil
	}
	g.addFile(f, line-1-strings.Count(prefix, "\n"), start-len(prefix))
	return f
}

// chunk parses the declaration in src[start:end], start the start of line.
func (g *goWalker) chunk(start, line, end int) {
	f := g.reparse("package p\n", start, line, end, start)
	if f == nil || len(f.Decls) == 0 {
		return
	}
	it := goItem{decl: f.Decls[0]}
	if fd, ok := it.decl.(*ast.FuncDecl); ok && len(f.Decls) > 1 {
		// What follows the function in its piece came out of its body.
		after := fd.Type.End()
		if fd.Body != nil {
			after = fd.Body.End()
		}
		if o := g.off(after); o > start && o < end {
			ls := lineStart(g.src, o)
			if body := g.reparse("package p;func _(){\n", ls, g.pos(after).Line, end, o); body != nil && len(body.Decls) > 0 {
				if b, ok := body.Decls[0].(*ast.FuncDecl); ok && b.Body != nil {
					it.orphans = b.Body.List
				}
			}
		}
	}
	if _, bad := it.decl.(*ast.BadDecl); !bad {
		g.items = append(g.items, it)
	}
}

var (
	goFuncLine = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^func[ \t]+(?:\([ \t]*(?:[A-Za-z_]\w*[ \t]+)?\*?[ \t]*([A-Za-z_]\w*)(?:\[[^\]]*\])?[ \t]*\)[ \t]*)?([A-Za-z_]\w*)`)
	})
	goTypeLine = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^type[ \t]+([A-Za-z_]\w*)`) })
	// const X = …, var A, B T, or the start of a group: const (
	goValueLine = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(const|var)[ \t]+(?:(\()|([A-Za-z_]\w*(?:[ \t]*,[ \t]*[A-Za-z_]\w*)*))`)
	})
	goGroupLine = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\t([A-Za-z_]\w*(?:[ \t]*,[ \t]*[A-Za-z_]\w*)*)`) })
	goIdent     = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`[A-Za-z_]\w*`) })
)

// recoverValue declares a package-level const or var the trees lost.
func (g *goWalker) recoverValue(line int, text []byte, ns, ne int, kw string) {
	at := graph.Pos{Line: line, Col: ns + 1}
	name := string(text[ns:ne])
	if g.declared[at] || name == "_" {
		return
	}
	kind := graph.KindVariable
	if kw == "const" {
		kind = graph.KindConstant
	}
	g.declared[at] = true
	g.b.Decl(graph.Decl{Symbol: ids.Go(g.mod, g.ip, ids.Term(name)).String(), Kind: kind, Name: name,
		Visibility: goVisibility(name), Span: graph.SpanOn(line, ns+1, ne+1), Extent: graph.SpanOn(line, 1, len(text)+1),
		Signature: oneLine(append([]byte(kw+" "), bytes.TrimSpace(text)...), 200), Tags: []string{"recovered"}})
}

// recoverLines declares the functions, methods, types, constants and
// variables of a broken file that the trees lost, from the lines where a
// declaration keyword starts in column 1, and the lines of a const or var
// group.
func (g *goWalker) recoverLines() {
	off, group := 0, ""
	for line := 1; off < len(g.src); line++ {
		end := bytes.IndexByte(g.src[off:], '\n')
		if end < 0 {
			end = len(g.src) - off
		}
		text := g.src[off : off+end]
		switch {
		case group != "" && len(text) > 0 && text[0] == ')':
			group = ""
		case group != "" && !g.declLines[line]:
			// A line of a const or var group: "\tA, B = …" (one tab deep).
			if m := goGroupLine().FindSubmatchIndex(text); m != nil {
				for _, nm := range goIdent().FindAllIndex(text[m[2]:m[3]], -1) {
					g.recoverValue(line, text, m[2]+nm[0], m[2]+nm[1], group)
				}
			}
		case g.declLines[line]:
			group = ""
			if m := goFuncLine().FindSubmatchIndex(text); m != nil {
				g.recoverDecl(line, text, m[4], m[5], m[2], m[3], true)
			} else if m := goTypeLine().FindSubmatchIndex(text); m != nil {
				g.recoverDecl(line, text, m[2], m[3], -1, -1, false)
			} else if m := goValueLine().FindSubmatchIndex(text); m != nil {
				kw := string(text[m[2]:m[3]])
				if m[4] >= 0 {
					group = kw
				} else {
					for _, nm := range goIdent().FindAllIndex(text[m[6]:m[7]], -1) {
						g.recoverValue(line, text, m[6]+nm[0], m[6]+nm[1], kw)
					}
				}
			}
		}
		off += end + 1
	}
}

func (g *goWalker) recoverDecl(line int, text []byte, ns, ne, rs, re int, fn bool) {
	at := graph.Pos{Line: line, Col: ns + 1}
	if g.declared[at] {
		return
	}
	name := string(text[ns:ne])
	sig := strings.TrimSpace(string(text))
	if i := strings.LastIndexByte(sig, '{'); i > 0 {
		sig = strings.TrimSpace(sig[:i])
	}
	d := graph.Decl{Name: name, Visibility: goVisibility(name), Span: graph.SpanOn(line, ns+1, ne+1),
		Extent: graph.SpanOn(line, 1, len(text)+1), Signature: oneLine([]byte(sig), 200), Tags: []string{"recovered"}}
	switch {
	case !fn:
		d.Symbol, d.Kind = ids.Go(g.mod, g.ip, ids.Type(name)).String(), graph.KindType
	case rs >= 0:
		owner := ids.Go(g.mod, g.ip, ids.Type(string(text[rs:re])))
		d.Symbol, d.Kind, d.Parent = owner.Child(ids.Method(name, "")).String(), graph.KindMethod, owner.String()
	default:
		d.Symbol, d.Kind = ids.Go(g.mod, g.ip, ids.Method(name, "")).String(), graph.KindFunction
	}
	g.declared[at] = true
	g.b.Decl(d)
}

// importPath is an import's path as written (between the quotes) and its
// span.
func (g *goWalker) importPath(imp *ast.ImportSpec) (string, graph.Span, bool) {
	lit := imp.Path
	if lit == nil || lit.Kind != token.STRING || len(lit.Value) < 2 {
		return "", graph.Span{}, false
	}
	p := lit.Value[1 : len(lit.Value)-1]
	if p == "" {
		return "", graph.Span{}, false
	}
	return p, g.span(lit.Pos()+1, lit.End()-1), true
}

func (g *goWalker) collectImport(imp *ast.ImportSpec) {
	p, _, ok := g.importPath(imp)
	if !ok {
		return
	}
	switch {
	case imp.Name == nil:
		g.imports[defaultPackageName(p)] = p
	case imp.Name.Name == ".":
		g.dots = append(g.dots, p)
	case imp.Name.Name == "_":
	default:
		g.imports[imp.Name.Name] = p
	}
}

// defaultPackageName guesses the name a package is used by when its import
// has none: the last element, without a major-version element or suffix
// (".v3", "/v2") or a "go-" prefix.
func defaultPackageName(p string) string {
	elems := strings.Split(p, "/")
	last := elems[len(elems)-1]
	if len(elems) > 1 && len(last) > 1 && last[0] == 'v' && strings.Trim(last[1:], "0123456789") == "" {
		last = elems[len(elems)-2]
	}
	if i := strings.Index(last, ".v"); i > 0 {
		last = last[:i]
	}
	last = strings.TrimPrefix(last, "go-")
	return strings.ReplaceAll(last, "-", "_")
}

func (g *goWalker) collectFields(typeName string, st *ast.StructType) {
	m := map[string]string{}
	g.structs[typeName] = m
	if st.Fields == nil {
		return
	}
	for _, fd := range st.Fields.List {
		if len(fd.Names) == 0 {
			if base := embeddedName(fd.Type); base != nil {
				m[base.Name] = g.typeQual(fd.Type)
			}
			continue
		}
		q := g.typeDesc(fd.Type)
		for _, id := range fd.Names {
			m[id.Name] = q
		}
	}
}

// embeddedName is the name of an embedded field's type.
func embeddedName(t ast.Expr) *ast.Ident {
	switch t := t.(type) {
	case *ast.Ident:
		return t
	case *ast.SelectorExpr:
		return t.Sel
	case *ast.IndexExpr:
		return embeddedName(t.X)
	case *ast.IndexListExpr:
		return embeddedName(t.X)
	case *ast.StarExpr:
		return embeddedName(t.X)
	}
	return nil
}

// typeQual is the qualified name of the named type a type expression
// denotes, pointers and type arguments stripped; "" when it is not one.
func (g *goWalker) typeQual(t ast.Expr) string {
	switch t := t.(type) {
	case *ast.Ident:
		if bd := g.lookup(t.Name); bd != nil {
			return bd.typeOwner
		}
		if t.Name == "error" {
			return extOwner
		}
		if goPredeclared[t.Name] {
			return ""
		}
		return g.ip + "." + t.Name
	case *ast.SelectorExpr:
		if x, ok := t.X.(*ast.Ident); ok {
			if p, ok := g.imports[x.Name]; ok {
				return p + "." + t.Sel.Name
			}
		}
	case *ast.IndexExpr:
		return g.typeQual(t.X)
	case *ast.IndexListExpr:
		return g.typeQual(t.X)
	case *ast.StarExpr:
		return g.typeQual(t.X)
	case *ast.ParenExpr:
		return g.typeQual(t.X)
	}
	return ""
}

// typeDesc describes a type expression for typeOf: a named type's
// qualified name, "[]"+elem for a slice or array, "map]"+value for a map,
// "" otherwise. Only a named type is a member owner.
func (g *goWalker) typeDesc(t ast.Expr) string {
	switch t := t.(type) {
	case nil:
		return ""
	case *ast.ArrayType:
		if e := g.typeDesc(t.Elt); e != "" {
			return "[]" + e
		}
		return ""
	case *ast.MapType:
		if v := g.typeDesc(t.Value); v != "" {
			return "map]" + v
		}
		return ""
	case *ast.StarExpr:
		return g.typeDesc(t.X)
	case *ast.ParenExpr:
		return g.typeDesc(t.X)
	}
	return g.typeQual(t)
}

// elemDesc is the element of a slice or map descriptor.
func elemDesc(d string) string {
	if e, ok := strings.CutPrefix(d, "[]"); ok {
		return e
	}
	if e, ok := strings.CutPrefix(d, "map]"); ok {
		return e
	}
	return ""
}

// isNamedDesc reports whether a descriptor names a type (a member owner).
func isNamedDesc(d string) bool {
	return d != "" && !strings.HasPrefix(d, "[]") && !strings.HasPrefix(d, "map]")
}

// literalType is the type of a value expression when its syntax says:
// T{…}, &T{…}, new(T), a conversion to a type of this file.
func (g *goWalker) literalType(v ast.Expr) string {
	switch v := v.(type) {
	case *ast.CompositeLit:
		return g.typeDesc(v.Type)
	case *ast.UnaryExpr:
		return g.literalType(v.X)
	case *ast.StarExpr:
		return g.literalType(v.X)
	case *ast.ParenExpr:
		return g.literalType(v.X)
	case *ast.CallExpr:
		fn, ok := v.Fun.(*ast.Ident)
		if !ok {
			return ""
		}
		bd := g.lookup(fn.Name)
		if fn.Name == "new" && bd == nil && len(v.Args) == 1 {
			return g.typeQual(v.Args[0])
		}
		if bd != nil && bd.typeOwner != "" {
			return bd.typeOwner
		}
	}
	return ""
}

// typeOf is the type of an expression when syntax and this file say.
func (g *goWalker) typeOf(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		if bd := g.lookup(e.Name); bd != nil {
			return bd.typ
		}
	case *ast.SelectorExpr:
		owner := g.typeOf(e.X)
		if name, ok := strings.CutPrefix(owner, g.ip+"."); ok && isNamedDesc(owner) {
			return g.structs[name][e.Sel.Name]
		}
	case *ast.IndexExpr:
		return elemDesc(g.typeOf(e.X))
	case *ast.ParenExpr:
		return g.typeOf(e.X)
	case *ast.UnaryExpr:
		if t := g.literalType(e); t != "" {
			return t
		}
		return g.typeOf(e.X)
	case *ast.StarExpr:
		if t := g.literalType(e); t != "" {
			return t
		}
		return g.typeOf(e.X)
	default:
		return g.literalType(e)
	}
	return ""
}

func (g *goWalker) decl(sym graph.Symbol, kind graph.DeclKind, sub string, name *ast.Ident, extent ast.Node, parent, sig, doc string) string {
	s := sym.String()
	sp := g.nodeSpan(name)
	g.declared[sp.Start] = true
	g.b.Decl(graph.Decl{Symbol: s, Kind: kind, Subkind: sub, Name: name.Name, Visibility: goVisibility(name.Name),
		Span: sp, Extent: g.nodeSpan(extent), Parent: parent, Signature: sig, Doc: doc})
	return s
}

func (g *goWalker) funcDecl(n *ast.FuncDecl) {
	if !g.real(n.Name) {
		g.anyFunc(n)
		return
	}
	sym := g.decl(ids.Go(g.mod, g.ip, ids.Method(n.Name.Name, "")), graph.KindFunction, "", n.Name, n, "",
		g.headerSig(n), goDoc(n.Doc))
	g.function(n, sym)
}

func (g *goWalker) headerSig(n *ast.FuncDecl) string {
	end := n.End()
	if n.Body != nil {
		end = n.Body.Lbrace
	}
	return g.sig(n.Pos(), end)
}

// receiverType is the receiver's base type name and its generic type
// arguments.
func receiverType(recv *ast.FieldList) (*ast.Ident, []ast.Expr) {
	if recv == nil || len(recv.List) == 0 {
		return nil, nil
	}
	t := recv.List[0].Type
	for {
		switch x := t.(type) {
		case *ast.StarExpr:
			t = x.X
			continue
		case *ast.ParenExpr:
			t = x.X
			continue
		}
		break
	}
	switch t := t.(type) {
	case *ast.Ident:
		return t, nil
	case *ast.IndexExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return id, []ast.Expr{t.Index}
		}
	case *ast.IndexListExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return id, t.Indices
		}
	}
	return nil, nil
}

func (g *goWalker) methodDecl(n *ast.FuncDecl) {
	tname, _ := receiverType(n.Recv)
	if !g.real(n.Name) || !g.real(tname) {
		g.anyFunc(n)
		return
	}
	owner := ids.Go(g.mod, g.ip, ids.Type(tname.Name))
	sym := g.decl(owner.Child(ids.Method(n.Name.Name, "")), graph.KindMethod, "", n.Name, n, owner.String(),
		g.headerSig(n), goDoc(n.Doc))
	g.function(n, sym)
}

// anyFunc walks a function the syntax gives no symbol (a receiver of an
// odd shape): its types and body, no locals declared.
func (g *goWalker) anyFunc(n *ast.FuncDecl) {
	g.fieldTypes(n.Recv)
	g.funcType(n.Type)
	if n.Body != nil {
		g.stmt(n.Body)
	}
	for _, o := range g.orphans {
		g.stmt(o)
	}
}

// function walks a function or method: type parameters, receiver,
// parameters and named results as locals, then the body.
func (g *goWalker) function(n *ast.FuncDecl, sym string) {
	g.from, g.parent = sym, sym
	g.funcScopes(n)
	g.push(true)
	g.typeParams(n.Type.TypeParams)
	if n.Recv != nil {
		tname, targs := receiverType(n.Recv)
		for _, a := range targs {
			if id := firstIdent(a); id != nil {
				g.typeLocal(g.localAt(id.Name, g.nodeSpan(id), g.nodeSpan(a), graph.KindParameter, "type-parameter", sym, ""))
			}
		}
		if tname != nil {
			g.refAt(sym, ids.Go(g.mod, g.ip, ids.Type(tname.Name)).String(), graph.RelTypeRef, g.nodeSpan(tname))
		}
		for _, p := range n.Recv.List {
			for _, id := range p.Names {
				g.localAt(id.Name, g.nodeSpan(id), g.nodeSpan(p), graph.KindParameter, "receiver", sym, g.ip+"."+tname.Name)
			}
		}
	}
	g.params(n.Type.Params)
	g.params(n.Type.Results)
	g.wrapFunc(n)
	if n.Body != nil {
		g.stmts(n.Body.List)
	}
	g.stmts(g.orphans)
	g.wrapKey, g.urlParams, g.urlVals = "", nil, nil
	g.pop()
}

// typeLocal records that a local binding names a type.
func (g *goWalker) typeLocal(bd *binding) {
	if bd != nil {
		g.types[bd] = true
	}
}

func firstIdent(e ast.Expr) *ast.Ident {
	var out *ast.Ident
	ast.Inspect(e, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && out == nil {
			out = id
		}
		return out == nil
	})
	return out
}

func (g *goWalker) typeParams(list *ast.FieldList) {
	if list == nil {
		return
	}
	for _, d := range list.List {
		for _, id := range d.Names {
			g.typeLocal(g.localAt(id.Name, g.nodeSpan(id), g.nodeSpan(d), graph.KindParameter, "type-parameter", g.parent, ""))
		}
	}
	for _, d := range list.List {
		g.typeExpr(d.Type)
	}
}

func (g *goWalker) params(list *ast.FieldList) {
	if list == nil {
		return
	}
	for _, p := range list.List {
		t := p.Type
		variadic := false
		if e, ok := t.(*ast.Ellipsis); ok {
			t, variadic = e.Elt, true
		}
		g.typeExpr(t)
		typ := g.typeDesc(t)
		if variadic && typ != "" {
			typ = "[]" + typ
		}
		for _, id := range p.Names {
			g.localAt(id.Name, g.nodeSpan(id), g.nodeSpan(p), graph.KindParameter, "", g.parent, typ)
		}
	}
}

// fieldTypes walks the types of a field list.
func (g *goWalker) fieldTypes(list *ast.FieldList) {
	if list == nil {
		return
	}
	for _, f := range list.List {
		g.typeExpr(f.Type)
	}
}

func (g *goWalker) funcType(ft *ast.FuncType) {
	if ft == nil {
		return
	}
	g.fieldTypes(ft.TypeParams)
	g.fieldTypes(ft.Params)
	g.fieldTypes(ft.Results)
}

func typeKind(spec *ast.TypeSpec) (graph.DeclKind, string) {
	switch {
	case spec.Assign.IsValid():
		return graph.KindType, "alias"
	}
	switch spec.Type.(type) {
	case *ast.StructType:
		return graph.KindType, "struct"
	case *ast.InterfaceType:
		return graph.KindInterface, "interface"
	}
	return graph.KindType, "defined"
}

// typeDecl declares each type of a type declaration; local is set for one
// inside a function, whose types are local symbols.
func (g *goWalker) typeDecl(n *ast.GenDecl, local bool) {
	for _, s := range n.Specs {
		spec, ok := s.(*ast.TypeSpec)
		if !ok {
			continue
		}
		if !g.real(spec.Name) {
			g.typeExpr(spec.Type)
			continue
		}
		kind, sub := typeKind(spec)
		if local {
			g.typeLocal(g.localAt(spec.Name.Name, g.nodeSpan(spec.Name), g.nodeSpan(spec), kind, sub, g.parent, ""))
			g.push(false)
			g.typeParams(spec.TypeParams)
			g.typeExpr(spec.Type)
			g.pop()
			continue
		}
		bodyStart := spec.End()
		switch t := spec.Type.(type) {
		case *ast.StructType:
			if sub == "struct" && t.Fields != nil && t.Fields.Opening.IsValid() {
				bodyStart = t.Fields.Opening
			}
		case *ast.InterfaceType:
			if sub == "interface" && t.Methods != nil && t.Methods.Opening.IsValid() {
				bodyStart = t.Methods.Opening
			}
		}
		var extent ast.Node = spec
		doc := goDoc(spec.Doc)
		if len(n.Specs) == 1 {
			extent = n
			if doc == "" {
				doc = goDoc(n.Doc)
			}
		}
		owner := ids.Go(g.mod, g.ip, ids.Type(spec.Name.Name))
		sym := g.decl(owner, kind, sub, spec.Name, extent, "", "type "+g.sig(spec.Pos(), bodyStart), doc)
		g.from, g.parent = sym, sym
		g.push(false)
		g.typeParams(spec.TypeParams)
		switch t := spec.Type.(type) {
		case *ast.StructType:
			if sub == "struct" {
				g.structFields(owner, spec.Name.Name, t)
			} else {
				g.typeExpr(t)
			}
		case *ast.InterfaceType:
			if sub == "interface" {
				g.interfaceElems(owner, t)
			} else {
				g.typeExpr(t)
			}
		default:
			g.typeExpr(t)
		}
		g.pop()
		g.from, g.parent = "", ""
	}
}

// embeds emits the supertype fact of an embedded type t named base: a Ref
// to a type of this file, else a mention of its qualified name.
func (g *goWalker) embeds(os string, t ast.Expr, base *ast.Ident) bool {
	if _, bare := t.(*ast.Ident); bare || isBareGeneric(t) {
		if bd := g.lookup(base.Name); bd != nil && bd.sym != "" {
			g.refAt(os, bd.sym, graph.RelInherits, g.nodeSpan(base))
			return true
		}
	}
	if q := g.typeQual(t); q != "" && q != extOwner {
		g.qualifiedAt(os, q, graph.RelInherits, g.nodeSpan(base))
		return true
	}
	return false
}

// isBareGeneric reports whether t is T[…] or *T[…] or *T for a bare name T.
func isBareGeneric(t ast.Expr) bool {
	switch x := t.(type) {
	case *ast.StarExpr:
		return isBareGeneric(x.X) || isIdent(x.X)
	case *ast.IndexExpr:
		return isIdent(x.X)
	case *ast.IndexListExpr:
		return isIdent(x.X)
	}
	return false
}

func isIdent(e ast.Expr) bool { _, ok := e.(*ast.Ident); return ok }

func (g *goWalker) structFields(owner graph.Symbol, typeName string, st *ast.StructType) {
	if st.Fields == nil {
		return
	}
	os := owner.String()
	for _, fd := range st.Fields.List {
		ft := fd.Type
		doc := goDoc(fd.Doc)
		sig := g.sig(fd.Pos(), fd.End())
		if len(fd.Names) == 0 {
			base := embeddedName(ft)
			if !g.real(base) {
				g.typeExpr(ft)
				continue
			}
			fsym := g.decl(owner.Child(ids.Term(base.Name)), graph.KindField, "embedded", base, fd, os, sig, doc)
			g.from = fsym
			// The embedded type is a supertype for member lookup.
			g.embeds(os, ft, base)
			// Type arguments of a generic embedded type.
			switch x := ft.(type) {
			case *ast.IndexExpr:
				g.typeExpr(x.Index)
			case *ast.IndexListExpr:
				for _, a := range x.Indices {
					g.typeExpr(a)
				}
			}
			continue
		}
		first := ""
		for _, id := range fd.Names {
			if !g.real(id) {
				continue
			}
			s := g.decl(owner.Child(ids.Term(id.Name)), graph.KindField, "", id, fd, os, sig, doc)
			if first == "" {
				first = s
			}
			if len(fd.Names) == 1 {
				g.fieldTag(s, typeName, fd.Tag)
			}
		}
		g.from = first
		g.typeExpr(ft)
	}
	g.from = os
}

// fieldTag records what a field's tag names outside the code: its JSON property (json:"name") as
// the definition of the anchor json:<Type>.<name>, the name another language's type gives the same
// property on the wire; and the environment variable it is read from (env:"NAME", as the env and
// kong packages read it) as a declared use of that variable.
func (g *goWalker) fieldTag(field, typeName string, tag *ast.BasicLit) {
	if tag == nil || tag.Kind != token.STRING {
		return
	}
	raw, err := strconv.Unquote(tag.Value)
	if err != nil {
		return
	}
	for _, key := range []string{"json", "env"} {
		v, ok := reflect.StructTag(raw).Lookup(key)
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(v, ",")
		if name == "" || name == "-" {
			continue
		}
		// The name's place in the tag: after key:" in the literal (a raw string has no escapes).
		at := strings.Index(tag.Value, key+`:"`+name)
		if at < 0 {
			continue
		}
		start := tag.Pos() + token.Pos(at+len(key)+2)
		sp := g.span(start, start+token.Pos(len(name)))
		if key == "json" {
			g.b.Anchor(field, graph.AnchorJSON, typeName+"."+name, graph.RelDefines, graph.Declared, sp)
		} else {
			g.b.Anchor(field, graph.AnchorEnv, name, graph.RelUses, graph.Declared, sp)
		}
	}
}

func (g *goWalker) interfaceElems(owner graph.Symbol, it *ast.InterfaceType) {
	if it.Methods == nil {
		return
	}
	os := owner.String()
	for _, e := range it.Methods.List {
		if len(e.Names) > 0 {
			name := e.Names[0]
			if !g.real(name) {
				continue
			}
			ms := g.decl(owner.Child(ids.Method(name.Name, "")), graph.KindMethod, "", name, e, os,
				g.sig(e.Pos(), e.End()), goDoc(e.Doc))
			g.from = ms
			if ft, ok := e.Type.(*ast.FuncType); ok {
				g.funcType(ft)
			}
			g.from = os
			continue
		}
		switch e.Type.(type) {
		case *ast.Ident, *ast.SelectorExpr, *ast.IndexExpr, *ast.IndexListExpr:
			if base := embeddedName(e.Type); base != nil && g.embeds(os, e.Type, base) {
				continue
			}
		}
		g.typeExpr(e.Type)
	}
}

func (g *goWalker) valueDecl(n *ast.GenDecl) {
	kind, kw := graph.KindVariable, "var "
	if n.Tok == token.CONST {
		kind, kw = graph.KindConstant, "const "
	}
	for _, s := range n.Specs {
		spec, ok := s.(*ast.ValueSpec)
		if !ok {
			continue
		}
		var extent ast.Node = spec
		doc := goDoc(spec.Doc)
		if len(n.Specs) == 1 {
			extent = n
			if doc == "" {
				doc = goDoc(n.Doc)
			}
		}
		sig := kw + g.sig(spec.Pos(), spec.End())
		first := ""
		for _, id := range spec.Names {
			if id.Name == "_" || !g.real(id) {
				continue
			}
			s := g.decl(ids.Go(g.mod, g.ip, ids.Term(id.Name)), kind, "", id, extent, "", sig, doc)
			if first == "" {
				first = s
			}
		}
		g.from, g.parent = first, first
		g.typeExpr(spec.Type)
		g.exprs(spec.Values)
		g.from, g.parent = "", ""
	}
}

func (g *goWalker) stmts(list []ast.Stmt) {
	for _, s := range list {
		g.stmt(s)
	}
}

func (g *goWalker) exprs(list []ast.Expr) {
	for _, e := range list {
		g.expr(e, graph.RelRead)
	}
}

// stmt walks a statement, emitting a fact for each name it uses.
func (g *goWalker) stmt(s ast.Stmt) {
	switch s := s.(type) {
	case nil:
	case *ast.BlockStmt:
		g.push(false)
		g.stmts(s.List)
		g.pop()
	case *ast.ExprStmt:
		g.expr(s.X, graph.RelRead)
	case *ast.DeclStmt:
		if d, ok := s.Decl.(*ast.GenDecl); ok {
			switch d.Tok {
			case token.TYPE:
				g.typeDecl(d, true)
			case token.CONST, token.VAR:
				g.localValues(d)
			}
		}
	case *ast.AssignStmt:
		if s.Tok == token.DEFINE {
			g.shortVar(s)
			return
		}
		g.routeGroup(s.Lhs, s.Rhs)
		g.routeVar(s.Lhs, s.Rhs)
		g.clientVar(s.Lhs, s.Rhs)
		g.setURLs(s.Lhs, g.urlTexts(s.Lhs, s.Rhs), false)
		for _, l := range s.Lhs {
			g.expr(l, graph.RelWrite)
		}
		g.exprs(s.Rhs)
	case *ast.IncDecStmt:
		g.expr(s.X, graph.RelWrite)
	case *ast.SendStmt:
		g.expr(s.Chan, graph.RelRead)
		g.expr(s.Value, graph.RelRead)
	case *ast.GoStmt:
		g.expr(s.Call, graph.RelRead)
	case *ast.DeferStmt:
		g.expr(s.Call, graph.RelRead)
	case *ast.ReturnStmt:
		g.exprs(s.Results)
	case *ast.LabeledStmt:
		g.stmt(s.Stmt)
	case *ast.IfStmt:
		g.push(false)
		g.stmt(s.Init)
		g.expr(s.Cond, graph.RelRead)
		g.stmt(s.Body)
		g.stmt(s.Else)
		g.pop()
	case *ast.ForStmt:
		g.push(false)
		g.stmt(s.Init)
		g.expr(s.Cond, graph.RelRead)
		g.stmt(s.Post)
		g.stmt(s.Body)
		g.pop()
	case *ast.RangeStmt:
		g.push(false)
		g.rangeClause(s)
		g.stmt(s.Body)
		g.pop()
	case *ast.SwitchStmt:
		g.push(false)
		g.stmt(s.Init)
		g.expr(s.Tag, graph.RelRead)
		if s.Body != nil {
			for _, c := range s.Body.List {
				if cc, ok := c.(*ast.CaseClause); ok {
					g.push(false)
					g.exprs(cc.List)
					g.stmts(cc.Body)
					g.pop()
				}
			}
		}
		g.pop()
	case *ast.TypeSwitchStmt:
		g.push(false)
		g.stmt(s.Init)
		var alias *ast.Ident
		switch a := s.Assign.(type) {
		case *ast.AssignStmt:
			if len(a.Rhs) == 1 {
				if ta, ok := a.Rhs[0].(*ast.TypeAssertExpr); ok {
					g.expr(ta.X, graph.RelRead)
				}
			}
			if len(a.Lhs) == 1 {
				alias, _ = a.Lhs[0].(*ast.Ident)
			}
		case *ast.ExprStmt:
			if ta, ok := a.X.(*ast.TypeAssertExpr); ok {
				g.expr(ta.X, graph.RelRead)
			}
		}
		if alias != nil {
			g.localAt(alias.Name, g.nodeSpan(alias), g.nodeSpan(s), graph.KindVariable, "", g.parent, "")
		}
		if s.Body != nil {
			for _, c := range s.Body.List {
				if cc, ok := c.(*ast.CaseClause); ok {
					g.push(false)
					for _, t := range cc.List {
						g.typeExpr(t)
					}
					g.stmts(cc.Body)
					g.pop()
				}
			}
		}
		g.pop()
	case *ast.SelectStmt:
		g.push(false)
		if s.Body != nil {
			for _, c := range s.Body.List {
				if cc, ok := c.(*ast.CommClause); ok {
					g.push(false)
					g.stmt(cc.Comm)
					g.stmts(cc.Body)
					g.pop()
				}
			}
		}
		g.pop()
	case *ast.CaseClause:
		g.push(false)
		g.exprs(s.List)
		g.stmts(s.Body)
		g.pop()
	case *ast.CommClause:
		g.push(false)
		g.stmt(s.Comm)
		g.stmts(s.Body)
		g.pop()
	}
}

func (g *goWalker) rangeClause(s *ast.RangeStmt) {
	g.expr(s.X, graph.RelRead)
	if s.Tok != token.DEFINE {
		g.expr(s.Key, graph.RelWrite)
		g.expr(s.Value, graph.RelWrite)
		return
	}
	extent := g.span(s.Key.Pos(), s.X.End())
	elem := elemDesc(g.typeOf(s.X))
	for i, e := range []ast.Expr{s.Key, s.Value} {
		if id, ok := e.(*ast.Ident); ok {
			typ := ""
			if i == 1 {
				typ = elem
			}
			g.localAt(id.Name, g.nodeSpan(id), extent, graph.KindVariable, "", g.parent, typ)
		}
	}
}

// typeExpr walks a type, emitting a type reference for each name in it.
func (g *goWalker) typeExpr(t ast.Expr) {
	switch t := t.(type) {
	case nil:
	case *ast.Ident:
		g.ident(t, graph.RelTypeRef)
	case *ast.SelectorExpr:
		if x, ok := t.X.(*ast.Ident); ok {
			if p, ok := g.imports[x.Name]; ok {
				g.qualifiedAt(g.from, p+"."+t.Sel.Name, graph.RelTypeRef, g.nodeSpan(t.Sel))
			}
		}
	case *ast.StarExpr:
		g.typeExpr(t.X)
	case *ast.ParenExpr:
		g.typeExpr(t.X)
	case *ast.ArrayType:
		g.expr(t.Len, graph.RelRead)
		g.typeExpr(t.Elt)
	case *ast.MapType:
		g.typeExpr(t.Key)
		g.typeExpr(t.Value)
	case *ast.ChanType:
		g.typeExpr(t.Value)
	case *ast.FuncType:
		g.funcType(t)
	case *ast.StructType:
		g.fieldTypes(t.Fields)
	case *ast.InterfaceType:
		if t.Methods == nil {
			return
		}
		for _, f := range t.Methods.List {
			if ft, ok := f.Type.(*ast.FuncType); ok && len(f.Names) > 0 {
				g.funcType(ft)
			} else {
				g.typeExpr(f.Type)
			}
		}
	case *ast.Ellipsis:
		g.typeExpr(t.Elt)
	case *ast.IndexExpr:
		g.typeExpr(t.X)
		g.typeExpr(t.Index)
	case *ast.IndexListExpr:
		g.typeExpr(t.X)
		for _, a := range t.Indices {
			g.typeExpr(a)
		}
	case *ast.BinaryExpr:
		g.typeExpr(t.X)
		g.typeExpr(t.Y)
	case *ast.UnaryExpr:
		g.typeExpr(t.X)
	default:
		g.expr(t, graph.RelRead)
	}
}

// isType reports whether e is a type by its syntax alone.
func isType(e ast.Expr) bool {
	switch e.(type) {
	case *ast.ArrayType, *ast.MapType, *ast.ChanType, *ast.FuncType, *ast.StructType, *ast.InterfaceType:
		return true
	}
	return false
}

// expr walks an expression, emitting a fact for each name it uses.
func (g *goWalker) expr(e ast.Expr, rel string) {
	switch e := e.(type) {
	case nil, *ast.BadExpr:
	case *ast.BasicLit:
		g.envWords(e)
		g.pageGlobals(e)
		g.routeString(e)
	case *ast.Ident:
		g.ident(e, rel)
	case *ast.SelectorExpr:
		g.selector(e, rel)
	case *ast.CallExpr:
		g.clientCall(e)
		g.wrapperCall(e)
		g.passCall(e)
		g.helperCall(e)
		undo := g.routeCall(e)
		switch fn := e.Fun.(type) {
		case *ast.IndexExpr:
			// f[T](…) instantiates a generic function; m[k](…) calls an
			// element.
			g.expr(fn.X, graph.RelCall)
			if g.typeArg(fn.Index) {
				g.typeExpr(fn.Index)
			} else {
				g.expr(fn.Index, graph.RelRead)
			}
		case *ast.Ident, *ast.SelectorExpr, *ast.ParenExpr, *ast.IndexListExpr:
			g.expr(e.Fun, graph.RelCall)
		default:
			g.expr(e.Fun, graph.RelRead)
		}
		g.envCall(e)
		args := e.Args
		// new(T) and make(T, …) take a type first.
		if fn, ok := e.Fun.(*ast.Ident); ok && (fn.Name == "new" || fn.Name == "make") && len(args) > 0 && typeShaped(args[0]) {
			g.typeExpr(args[0])
			args = args[1:]
		}
		g.exprs(args)
		if undo != nil {
			undo()
		}
	case *ast.ParenExpr:
		g.expr(e.X, rel)
	case *ast.IndexExpr:
		g.expr(e.X, rel)
		g.expr(e.Index, graph.RelRead)
	case *ast.IndexListExpr:
		g.expr(e.X, rel)
		for _, a := range e.Indices {
			g.typeExpr(a)
		}
	case *ast.SliceExpr:
		g.expr(e.X, graph.RelRead)
		g.expr(e.Low, graph.RelRead)
		g.expr(e.High, graph.RelRead)
		g.expr(e.Max, graph.RelRead)
	case *ast.TypeAssertExpr:
		g.expr(e.X, graph.RelRead)
		g.typeExpr(e.Type)
	case *ast.StarExpr:
		g.expr(e.X, graph.RelRead)
	case *ast.UnaryExpr:
		g.expr(e.X, graph.RelRead)
	case *ast.BinaryExpr:
		g.expr(e.X, graph.RelRead)
		g.expr(e.Y, graph.RelRead)
	case *ast.KeyValueExpr:
		g.literalPart(e, "")
	case *ast.CompositeLit:
		g.typeExpr(e.Type)
		owner := ""
		switch e.Type.(type) {
		case *ast.Ident, *ast.SelectorExpr, *ast.IndexExpr, *ast.IndexListExpr:
			owner = g.typeQual(e.Type)
		}
		g.literal(e.Elts, owner)
	case *ast.FuncLit:
		g.push(true)
		if e != g.routeLit && e.Type.Params != nil {
			for _, f := range e.Type.Params.List {
				for _, id := range f.Names {
					g.shadowRoute(id.Name)
				}
			}
		}
		g.params(e.Type.Params)
		g.params(e.Type.Results)
		if e.Body != nil {
			g.stmts(e.Body.List)
		}
		g.pop()
	default:
		if isType(e) {
			g.typeExpr(e)
		} else if el, ok := e.(*ast.Ellipsis); ok {
			g.typeExpr(el.Elt)
		}
	}
}

// envCalls are the standard library's calls naming an environment variable first, by whether
// they set it.
var envCalls = map[string]bool{"Getenv": false, "LookupEnv": false, "Setenv": true, "Unsetenv": false}

// envCall records os.Getenv("NAME") and its kin as a declared use (or, for Setenv, a definition)
// of the environment anchor NAME: the variable a manifest, a compose file or a workflow sets. In a
// file that imports testing, x.Setenv("NAME", v) (testing's T, B and F) sets it too. A flag of
// urfave/cli that takes its value from variables, cli.EnvVars("NAME", "OLD_NAME"), uses each.
func (g *goWalker) envCall(e *ast.CallExpr) {
	sel, ok := e.Fun.(*ast.SelectorExpr)
	if !ok || len(e.Args) == 0 {
		return
	}
	x, ok := sel.X.(*ast.Ident)
	if !ok {
		return
	}
	if sel.Sel.Name == "EnvVars" && strings.HasPrefix(g.imports[x.Name], "github.com/urfave/cli") {
		for _, a := range e.Args {
			g.envLit(a, false)
		}
		return
	}
	sets, ok := envCalls[sel.Sel.Name]
	if !ok {
		return
	}
	if g.imports[x.Name] != "os" && (sel.Sel.Name != "Setenv" || len(e.Args) != 2 || !g.importsPath("testing") || g.lookup(x.Name) == nil) {
		return
	}
	g.envLit(e.Args[0], sets)
}

// envLit records the string literal a as a declared use (or, sets, a definition) of the
// environment anchor it names; anything but a string literal names none.
func (g *goWalker) envLit(a ast.Expr, sets bool) {
	lit, isLit := a.(*ast.BasicLit)
	if !isLit || lit.Kind != token.STRING {
		return
	}
	name, err := strconv.Unquote(lit.Value)
	if err != nil || name == "" {
		return
	}
	rel := graph.RelUses
	if sets {
		rel = graph.RelDefines
	}
	g.b.Anchor(g.from, graph.AnchorEnv, name, rel, graph.Declared, g.span(lit.Pos()+1, lit.End()-1))
	if g.envAt == nil {
		g.envAt = map[token.Pos]bool{}
	}
	g.envAt[lit.Pos()] = true
}

// importsPath reports whether the file imports the package at path.
func (g *goWalker) importsPath(path string) bool {
	for _, p := range g.imports {
		if p == path {
			return true
		}
	}
	return false
}

// envWords records each name written as an environment variable in a string literal
// (envconfig.EnvWords) as an inferred mention, as TypeScript's: an error message, a test's table.
// A literal a read was anchored at is not one; nor is a raw string over lines past its first.
// pageGlobals records each window.NAME = in a string (the script a server renders for its
// pages, a template's text) as a definition of the page global NAME, inferred: the browser code
// that reads window.NAME links to it (tsanchors.go's globalMember).
func (g *goWalker) pageGlobals(lit *ast.BasicLit) {
	if lit.Kind != token.STRING || !strings.Contains(lit.Value, "window.") {
		return
	}
	v := lit.Value
	for i := 0; ; {
		j := strings.Index(v[i:], "window.")
		if j < 0 {
			return
		}
		start := i + j + len("window.")
		end := start
		for end < len(v) && (v[end] == '_' || v[end] >= 'A' && v[end] <= 'Z' || v[end] >= '0' && v[end] <= '9') {
			end++
		}
		i = end
		k := end
		for k < len(v) && (v[k] == ' ' || v[k] == '\t') {
			k++
		}
		if k >= len(v) || v[k] != '=' || k+1 < len(v) && v[k+1] == '=' || !pageGlobal(v[start:end]) {
			continue
		}
		at := lit.Pos() + token.Pos(start)
		g.b.Anchor(g.from, graph.AnchorGlobal, v[start:end], graph.RelDefines, graph.Inferred, g.span(at, at+token.Pos(end-start)))
	}
}

func (g *goWalker) envWords(lit *ast.BasicLit) {
	if lit.Kind != token.STRING || g.envAt[lit.Pos()] || !envconfig.MayHoldEnvWord([]byte(lit.Value)) {
		return
	}
	raw := []byte(lit.Value)
	envconfig.EnvWords(raw, func(name string, start int) {
		if bytes.IndexByte(raw[:start], '\n') >= 0 {
			return
		}
		at := lit.Pos() + token.Pos(start)
		g.b.Mention(graph.Mention{From: g.from, Kind: graph.MentionAnchor, AnchorKind: graph.AnchorEnv, Text: name,
			Span: g.span(at, at+token.Pos(len(name)))})
	})
}

// typeArg reports whether the index of x[i](…) reads as a type argument: a
// type expression, a name bound to no value of this file, or pkg.Name.
func (g *goWalker) typeArg(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident:
		bd := g.lookup(x.Name)
		return bd == nil && !goLiteralNames[x.Name] || bd != nil && (bd.typeOwner != "" || g.types[bd])
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok && g.lookup(id.Name) == nil {
			_, imported := g.imports[id.Name]
			return imported && capitalized(x.Sel.Name)
		}
		return false
	case *ast.StarExpr:
		return g.typeArg(x.X)
	case *ast.IndexExpr, *ast.IndexListExpr:
		return false
	}
	return isType(e)
}

// typeShaped reports whether the first argument of new or make reads as a
// type (Go 1.26 lets new take a value).
func typeShaped(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return true
	case *ast.SelectorExpr:
		return isIdent(x.X)
	case *ast.StarExpr:
		return typeShaped(x.X)
	case *ast.IndexExpr, *ast.IndexListExpr:
		return true
	}
	return isType(e)
}

// literal walks a composite literal's elements; owner is the struct type
// its keys name fields of, "" when not known.
func (g *goWalker) literal(elts []ast.Expr, owner string) {
	g.routeRow(elts)
	for _, c := range elts {
		g.literalPart(c, owner)
	}
}

func (g *goWalker) literalPart(c ast.Expr, owner string) {
	switch c := c.(type) {
	case *ast.CompositeLit:
		if c.Type == nil {
			g.literal(c.Elts, "")
			return
		}
		g.expr(c, graph.RelRead)
	case *ast.KeyValueExpr:
		if k, ok := c.Key.(*ast.Ident); ok && owner != "" {
			g.memberAt(g.from, owner, k.Name, graph.RelWrite, g.nodeSpan(k))
		} else {
			g.literalPart(c.Key, "")
		}
		g.literalPart(c.Value, "")
	default:
		g.expr(c, graph.RelRead)
	}
}

func (g *goWalker) shortVar(n *ast.AssignStmt) {
	defer g.routeFuncs(n.Lhs, n.Rhs)
	g.routeDefine(n.Lhs, n.Rhs)
	g.clientVar(n.Lhs, n.Rhs)
	urls := g.urlTexts(n.Lhs, n.Rhs)
	defer g.setURLs(n.Lhs, urls, true)
	g.exprs(n.Rhs)
	for i, l := range n.Lhs {
		id, ok := l.(*ast.Ident)
		if !ok {
			g.expr(l, graph.RelWrite)
			continue
		}
		if bd := g.inCurrent(id.Name); bd != nil {
			g.useAt(g.from, bd, graph.RelWrite, g.nodeSpan(id))
			continue
		}
		typ := ""
		if len(n.Rhs) == len(n.Lhs) {
			typ = g.typeOf(n.Rhs[i])
		}
		g.localAt(id.Name, g.nodeSpan(id), g.nodeSpan(n), graph.KindVariable, "", g.parent, typ)
	}
}

func (g *goWalker) localValues(n *ast.GenDecl) {
	kind := graph.KindVariable
	if n.Tok == token.CONST {
		kind = graph.KindConstant
	}
	for _, s := range n.Specs {
		spec, ok := s.(*ast.ValueSpec)
		if !ok {
			continue
		}
		g.typeExpr(spec.Type)
		g.exprs(spec.Values)
		var urls []string
		if len(spec.Values) > 0 {
			names := make([]ast.Expr, len(spec.Names))
			for i, id := range spec.Names {
				names[i] = id
			}
			defer g.routeFuncs(names, spec.Values)
			urls = g.urlTexts(names, spec.Values)
			defer g.setURLs(names, urls, true)
		}
		typ := g.typeDesc(spec.Type)
		for i, id := range spec.Names {
			vt := typ
			if vt == "" && len(spec.Values) == len(spec.Names) {
				vt = g.typeOf(spec.Values[i])
			}
			g.localAt(id.Name, g.nodeSpan(id), g.nodeSpan(spec), kind, "", g.parent, vt)
		}
	}
}

func (g *goWalker) ident(n *ast.Ident, rel string) {
	name := n.Name
	if name == "" || name == "_" || goLiteralNames[name] {
		return
	}
	sp := g.nodeSpan(n)
	if bd := g.lookup(name); bd != nil {
		g.useAt(g.from, bd, rel, sp)
		return
	}
	if goPredeclared[name] {
		return
	}
	// A package-level name declared in another file of the package, or a
	// name of a dot-imported package.
	g.qualifiedAt(g.from, g.ip+"."+name, rel, sp)
	for _, d := range g.dots {
		g.qualifiedAt(g.from, d+"."+name, rel, sp)
	}
}

func (g *goWalker) selector(n *ast.SelectorExpr, rel string) {
	name := n.Sel.Name
	if name == "" || name == "_" && !g.real(n.Sel) {
		g.expr(n.X, graph.RelRead)
		return
	}
	at := g.nodeSpan(n.Sel)
	if op, ok := n.X.(*ast.Ident); ok {
		if bd := g.lookup(op.Name); bd != nil {
			g.useAt(g.from, bd, graph.RelRead, g.nodeSpan(op))
			owner := bd.typ
			if owner == "" {
				owner = bd.typeOwner
			}
			g.memberOrName(owner, name, rel, at)
			return
		}
		if p, ok := g.imports[op.Name]; ok {
			g.qualifiedAt(g.from, p+"."+name, rel, at)
			return
		}
		if !goPredeclared[op.Name] {
			g.qualifiedAt(g.from, g.ip+"."+op.Name, graph.RelRead, g.nodeSpan(op))
		}
		g.memberOrName("", name, rel, at)
		return
	}
	g.expr(n.X, graph.RelRead)
	g.memberOrName(g.typeOf(n.X), name, rel, at)
}

func (g *goWalker) memberOrName(owner, name, rel string, at graph.Span) {
	if owner == extOwner {
		return
	}
	if isNamedDesc(owner) {
		g.memberAt(g.from, owner, name, rel, at)
		return
	}
	g.uniqueNameAt(g.from, name, rel, at, graph.KindMethod, graph.KindField)
}
