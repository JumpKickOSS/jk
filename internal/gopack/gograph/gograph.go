// Package gograph is the Go pack's exact-tier graph extractor: go/types over the module's own
// packages, loaded through golang.org/x/tools/go/packages, emitting one internal/graph Fragment
// per package (unit = import path; an external test package is its own unit, "p_test").
//
// go/packages runs go list (with -export, -deps and -test) in the module directory, parses and
// type-checks the matched packages from source, and imports every dependency from the export
// data go list wrote, read by x/tools' own export-data reader. So the export format jkd can read
// follows the x/tools version in go.mod, not the Go release jkd was built with: a newer Go
// toolchain needs an x/tools update, not a jkd built by that toolchain. A dependency without
// export data (it does not compile) is type-checked from source instead.
//
// go/packages starts the go command by name. When Member.GoBin is not the go found on this
// process's PATH, its directory is put first on PATH for the duration of the load ([golist.OnPath]).
// GoBin's file must be named go (go.exe on Windows).
//
// Files of a package that use cgo are not emitted: go/packages type-checks the files cgo
// generates instead of them. The syntactic tier still covers them.
//
// [Member] is the extractor the pack's graph/extract runs: one per workspace member, kept for the
// pack's life, it covers every platform and build tag that has files, checks nested modules in
// their own module, re-checks only packages whose files or imported export data changed, and
// type-checks the files only other platforms build from source (no export data compiled for
// those platforms).
//
// # Symbols (scheme "go")
//
//	go gomod <module> <version> `<import path>`/                package
//	… `<import path>`/Name#                                      type (struct, interface, alias)
//	… `<import path>`/Name().                                    function
//	… `<import path>`/Type#Method().                             method, also an interface's
//	… `<import path>`/Type#Field.                                struct field
//	… `<import path>`/Name.                                      package-level var or const
//
// The module is the package's module path ("std" for the standard library; for a replaced one, the
// path the source that replaces it declares: replace.go), the version its
// module version ("." for a workspace module or one replaced by a directory, whose version is
// its source). The universe type error is "go gomod std . builtin/error#". Go has no
// overloading, so methods carry no disambiguator. Local variables, parameters and labels are not symbols.
//
// # Facts
//
// Declarations: the package (once per package, at the package clause of the file carrying its doc
// comment, else the first file), types, functions, methods, struct fields, interface methods and
// package-level vars and consts, with name span, extent, parent (a method's or field's type),
// signature, the first sentence of the doc comment, visibility (exported: public, else package)
// and tags (generic, test, benchmark, fuzz, example).
//
// References (bound): every use go/types resolved to a symbol above, at the identifier's span,
// from the innermost enclosing declaration: call (the callee of a call), type (a name used as a
// type), write (assigned or incremented), read (other uses of vars and consts), reference (other
// uses of functions), import (an import spec, from the file).
//
// Relations: implements (a named type, or its pointer, to every interface asking for methods that
// it may satisfy: of the workspace's packages, whatever the types' package imports, generic ones
// and those written in a function or a signature included; of the packages the run depends on, the
// standard library included, which a library may check only at run time; and error; satisfy.go),
// overrides (the method that satisfies an interface method, to that method), embeds (a struct or
// interface to a type it embeds) and promotes (a type to a method its method set gains through
// embedding).
//
// A use that does not write the name (a field set by its place, a promoted member's embedded field,
// a constant counted from another) and what may use a declaration unseen: implicit.go.
//
// An interface written where a type is (x.(interface{ Copy() T }), a parameter's, a constraint's),
// or declared in a function, is a symbol below the declaration it is in, named "interface" (the
// second "interface2") or by its own name:
//
//	… `<import path>`/Name().interface#Method().
package gograph

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/tools/go/packages"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
)

// Name and Version identify the extractor in fragments.
const (
	Name    = "go/types"
	Version = "3"
)

// Result is what one extraction produced.
type Result struct {
	Fragments   []*graph.Fragment
	Diagnostics []protocol.Diagnostic
	// Partial: files were left for passes this call did not run ([Member.ExtractHost]).
	Partial bool
}

// target is one package to check.
type target struct {
	pkg  *packages.Package
	unit string
}

// isTestMain reports whether p is the generated test main ("p.test").
func isTestMain(p *packages.Package) bool {
	return p.Name == "main" && strings.HasSuffix(p.PkgPath, ".test") && p.ForTest == ""
}

// runState is one type-check's state for emitting facts.
type runState struct {
	root       string                       // the workspace root: fact paths are relative to it
	byPath     map[string]*packages.Package // by import path, test variants included
	fset       *token.FileSet
	fieldOwner map[*types.Var]*types.TypeName
	fieldAt    map[string]*types.TypeName // fieldKey -> owner
	scanned    map[*types.Package]bool
	rd         *reads
	// lits are the symbols of the checked package's interfaces declared below its scope, and of
	// their methods.
	lits map[types.Object]graph.Symbol
	own  *types.Package // the checked one, whose objects tell the type that declares them
	// derived tells of other packages' types whether they are defined from another (defined).
	derived map[*types.TypeName]bool
}

type checkedPkg struct {
	t     target
	types *types.Package
	info  *types.Info
	files []*ast.File
	srcs  [][]byte
	paths []string // workspace-relative
	// cgo are the files of the check that cgo generated beside the sources it rewrote (by name):
	// their declarations are the C names' Go side, not facts.
	cgo map[string]bool
	// asm are the words of the package's assembly files, for whatever machine.
	asm map[string]bool
}

// location parses a go/packages error position ("file:line:col", "file:line", "file" or "").
func (rs *runState) location(pos string) *protocol.Location {
	if pos == "" || pos == "-" {
		return nil
	}
	file, line, col := pos, 0, 0
	// Cut numbers from the right: a Windows path carries a drive colon.
	for i := 0; i < 2; i++ {
		j := strings.LastIndexByte(file, ':')
		if j < 0 {
			break
		}
		n, err := strconv.Atoi(file[j+1:])
		if err != nil {
			break
		}
		file, line, col = file[:j], n, line
	}
	return &protocol.Location{File: rs.rel(file), Line: line, Col: col}
}

func warn(msg string, loc *protocol.Location) protocol.Diagnostic {
	return protocol.Diagnostic{Severity: protocol.SeverityWarning, Message: msg, Location: loc}
}

func (rs *runState) rel(fn string) string {
	if rs.root != "" {
		if r, err := filepath.Rel(rs.root, fn); err == nil {
			return filepath.ToSlash(r)
		}
	}
	return filepath.ToSlash(fn)
}

// ---- symbols ----

func (rs *runState) modulePrefix(pkg *types.Package) graph.Symbol {
	path := pkg.Path()
	if path == "" {
		return graph.Symbol{}
	}
	mod, ver := "std", "."
	if p := rs.byPath[path]; p != nil && p.Module != nil {
		mod = p.Module.Path
		if p.Module.Version != "" && !p.Module.Main {
			ver = p.Module.Version
		}
		if r := p.Module.Replace; r != nil {
			// A module replaced by a directory is its source there, as a workspace module is
			// (a nested module's own extraction names its declarations so).
			ver = r.Version
			if ver == "" {
				ver = "."
			}
		}
	} else if p == nil && !isStd(path) {
		mod = path // not listed: name it by its path
	}
	return graph.Symbol{Scheme: "go", Manager: "gomod", Package: mod, Version: ver,
		Descriptors: []graph.Descriptor{{Kind: graph.Namespace, Name: path}}}
}

func isStd(path string) bool {
	first, _, _ := strings.Cut(path, "/")
	return !strings.Contains(first, ".")
}

var errorSymbol = graph.Symbol{Scheme: "go", Manager: "gomod", Package: "std", Version: ".",
	Descriptors: []graph.Descriptor{{Kind: graph.Namespace, Name: "builtin"}, {Kind: graph.Type, Name: "error"}}}

// symbolOf is obj's symbol, or false for an object that is not one (locals, labels, builtins
// other than error, fields of unnamed structs).
func (rs *runState) symbolOf(obj types.Object) (graph.Symbol, bool) {
	if obj == nil {
		return graph.Symbol{}, false
	}
	if obj.Pkg() == nil {
		switch {
		case obj == types.Universe.Lookup("error"):
			return errorSymbol, true
		case obj.Name() == "Error":
			if _, ok := obj.(*types.Func); ok {
				return errorSymbol.Child(graph.Descriptor{Kind: graph.Method, Name: "Error"}), true
			}
		}
		return graph.Symbol{}, false
	}
	base := rs.modulePrefix(obj.Pkg())
	pkgLevel := obj.Parent() == obj.Pkg().Scope()
	switch o := obj.(type) {
	case *types.PkgName:
		return rs.modulePrefix(o.Imported()), true
	case *types.TypeName:
		if !pkgLevel {
			return rs.litSymbol(o)
		}
		return base.Child(graph.Descriptor{Kind: graph.Type, Name: o.Name()}), true
	case *types.Func:
		o = o.Origin()
		sig, _ := o.Type().(*types.Signature)
		if sig != nil && sig.Recv() != nil {
			owner := recvTypeName(sig.Recv().Type())
			if owner == nil {
				return rs.litSymbol(o)
			}
			if types.IsInterface(owner.Type()) && owner.Pkg() != rs.own {
				// Export data says an interface's method is of each type defined from the
				// interface: it is of the one that writes it.
				if s, ok := rs.declaring(o, owner); ok {
					return s, true
				}
			}
			ts, ok := rs.symbolOf(owner)
			if !ok {
				return graph.Symbol{}, false
			}
			return ts.Child(graph.Descriptor{Kind: graph.Method, Name: o.Name()}), true
		}
		if !pkgLevel {
			return rs.litSymbol(o) // export data gives a literal's method no receiver
		}
		return base.Child(graph.Descriptor{Kind: graph.Method, Name: o.Name()}), true
	case *types.Var:
		o = o.Origin()
		if o.IsField() {
			owner := rs.ownerOf(o)
			if owner == nil || owner.Pkg() != rs.own && rs.defined(owner) {
				// Of a type its package does not export, that one it exports is defined from.
				if s, ok := rs.written(o); ok || owner == nil {
					return s, ok
				}
			}
			ts, ok := rs.symbolOf(owner)
			if !ok {
				return graph.Symbol{}, false
			}
			return ts.Child(graph.Descriptor{Kind: graph.Term, Name: o.Name()}), true
		}
		if !pkgLevel {
			return graph.Symbol{}, false
		}
		return base.Child(graph.Descriptor{Kind: graph.Term, Name: o.Name()}), true
	case *types.Const:
		if !pkgLevel {
			return graph.Symbol{}, false
		}
		return base.Child(graph.Descriptor{Kind: graph.Term, Name: o.Name()}), true
	}
	return graph.Symbol{}, false
}

// declaring is the symbol of interface method o, which export data gives owner, a type of another
// package than the checked one, where owner is defined from the interface that declares it. False
// where owner declares it itself, or nothing tells.
func (rs *runState) declaring(o *types.Func, owner *types.TypeName) (graph.Symbol, bool) {
	if owner.Pkg() == o.Pkg() && !rs.defined(owner) {
		return graph.Symbol{}, false
	}
	if s, ok := rs.written(o); ok {
		return s, true
	}
	// Not the workspace's source: the closest interface above it in its file that has it.
	if rs.fset == nil || o.Pkg() == nil || !o.Pos().IsValid() {
		return graph.Symbol{}, false
	}
	at := rs.fset.Position(o.Pos())
	var best *types.TypeName
	line := 0
	scope := o.Pkg().Scope()
	for _, name := range scope.Names() {
		tn, ok := scope.Lookup(name).(*types.TypeName)
		if !ok || tn.IsAlias() || !types.IsInterface(tn.Type()) {
			continue
		}
		if p := rs.fset.Position(tn.Pos()); p.Filename == at.Filename && p.Line <= at.Line && p.Line > line {
			best, line = tn, p.Line
		}
	}
	if best == nil || best == owner {
		return graph.Symbol{}, false
	}
	s, ok := rs.symbolOf(best)
	return s.Child(graph.Descriptor{Kind: graph.Method, Name: o.Name()}), ok
}

// recvTypeName is the named type a method's receiver (or an interface method's interface) names.
func recvTypeName(t types.Type) *types.TypeName {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	switch n := types.Unalias(t).(type) {
	case *types.Named:
		return n.Origin().Obj()
	}
	return nil
}

// ownerOf finds the package-level named struct type declaring field v, scanning v's package once.
func (rs *runState) ownerOf(v *types.Var) *types.TypeName {
	if o, ok := rs.fieldOwner[v]; ok {
		return o
	}
	if rs.fieldAt == nil {
		rs.fieldAt = map[string]*types.TypeName{}
	}
	if rs.scanned == nil {
		rs.scanned, rs.fieldOwner = map[*types.Package]bool{}, map[*types.Var]*types.TypeName{}
	}
	pkg := v.Pkg()
	if pkg != nil && !rs.scanned[pkg] {
		rs.scanned[pkg] = true
		scope := pkg.Scope()
		for _, name := range scope.Names() {
			tn, ok := scope.Lookup(name).(*types.TypeName)
			if !ok || tn.IsAlias() {
				continue
			}
			st, ok := tn.Type().Underlying().(*types.Struct)
			if !ok {
				continue
			}
			for i := 0; i < st.NumFields(); i++ {
				f := st.Field(i)
				// The owner is the type whose declaration holds the struct literal: the closest
				// type name before the field. A type defined from another (type B A) shares
				// A's fields and is not their owner.
				if f.Pkg() != tn.Pkg() || tn.Pos() > f.Pos() {
					continue
				}
				if prev := rs.fieldOwner[f]; prev == nil || tn.Pos() > prev.Pos() {
					rs.fieldOwner[f] = tn
					if k := rs.fieldKey(f); k != "" {
						rs.fieldAt[k] = tn
					}
				}
			}
		}
	}
	if o := rs.fieldOwner[v]; o != nil {
		return o
	}
	// The same field read again from another package's export data (type B a.A, imported) is
	// another object at the same place.
	if k := rs.fieldKey(v); k != "" {
		return rs.fieldAt[k]
	}
	return nil
}

// fieldKey names a field by package, name and source position; "" without a position.
func (rs *runState) fieldKey(f *types.Var) string {
	if rs.fset == nil || !f.Pos().IsValid() || f.Pkg() == nil {
		return ""
	}
	p := rs.fset.Position(f.Pos())
	return fmt.Sprintf("%s\x00%s\x00%s:%d:%d", f.Pkg().Path(), f.Name(), p.Filename, p.Line, p.Column)
}

// ---- emission ----

type emitter struct {
	rs     *runState
	lits   []litType // the interfaces the package declares below its scope
	cp     *checkedPkg
	frag   *graph.Fragment
	fileOf map[*token.File]int
	declAt map[types.Object]graph.Span // declared objects -> name span
	fileAt map[types.Object]int
	told   map[toldType]bool // what is told of types once (implicit.go)
}

// emit is the fragment of a checked package and the summary of its types and interfaces (relate);
// with imports, the summary has the interfaces it imports from outside the workspace.
func (rs *runState) emit(cp *checkedPkg, imports bool) (*graph.Fragment, *summary, error) {
	e := &emitter{rs: rs, cp: cp, fileOf: map[*token.File]int{}, declAt: map[types.Object]graph.Span{}, fileAt: map[types.Object]int{}, told: map[toldType]bool{}}
	rs.own = cp.types
	e.frag = &graph.Fragment{Unit: cp.t.unit, Tier: graph.Exact, Extractor: Name, Version: Version}
	for i, f := range cp.files {
		e.frag.Files = append(e.frag.Files, graph.File{Path: cp.paths[i], Digest: graph.Digest(cp.srcs[i]), Kind: "code"})
		e.fileOf[rs.fset.File(f.Pos())] = i
	}
	e.packageDecl()
	for i, f := range cp.files {
		e.literals(i, f)
		e.decls(i, f)
	}
	for i, f := range cp.files {
		e.refs(i, f)
		e.linknames(i, f)
	}
	e.relations()
	if err := e.frag.Validate(); err != nil {
		return nil, nil, fmt.Errorf("fragment %s: %w", cp.t.unit, err)
	}
	e.frag.Canonicalize()
	return e.frag, e.summarize(imports), nil
}

// generated reports whether obj is declared in a file of this package that is not one of its
// sources: cgo's output (_cgo_gotypes.go), which declares the Go side of the C names.
func (e *emitter) generated(obj types.Object) bool {
	if obj.Pkg() != e.cp.types || !obj.Pos().IsValid() {
		return false
	}
	tf := e.rs.fset.File(obj.Pos())
	if tf == nil {
		return false
	}
	_, own := e.fileOf[tf]
	return !own && len(e.cp.cgo) > 0 && e.cp.cgo[tf.Name()]
}

// span is from..to within from's file. A node of a file that does not parse may have no end (a
// parameter list never closed), or one past the file's, where the next file begins.
func (e *emitter) span(from, to token.Pos) graph.Span {
	if tf := e.rs.fset.File(from); tf != nil {
		to = min(max(from, to), token.Pos(tf.Base()+tf.Size()))
	}
	a, b := e.rs.fset.Position(from), e.rs.fset.Position(to)
	return graph.Span{Start: graph.Pos{Line: a.Line, Col: a.Column}, End: graph.Pos{Line: b.Line, Col: b.Column}}
}

func (e *emitter) identSpan(id *ast.Ident) graph.Span {
	return e.span(id.Pos(), id.End())
}

func (e *emitter) pkgSymbol() string {
	if e.cp.types == nil {
		return ""
	}
	return e.rs.modulePrefix(e.cp.types).String()
}

func (e *emitter) packageDecl() {
	idx := 0
	for i, f := range e.cp.files {
		if f.Doc != nil {
			idx = i
			break
		}
	}
	f := e.cp.files[idx]
	sym := e.pkgSymbol()
	if sym == "" {
		return
	}
	d := graph.Decl{
		Symbol: sym, Kind: graph.KindModule, Subkind: "package", Name: f.Name.Name,
		Visibility: graph.VisPublic, File: idx, Span: e.identSpan(f.Name), Extent: e.span(f.Package, f.End()),
		Signature: "package " + f.Name.Name,
	}
	if f.Doc != nil {
		d.Doc = firstSentence(f.Doc.Text())
	}
	e.frag.Decls = append(e.frag.Decls, d)
}

func visibility(name string) string {
	r, _ := utf8.DecodeRuneInString(name)
	if unicode.IsUpper(r) {
		return graph.VisPublic
	}
	return graph.VisPackage
}

func (e *emitter) qualifier() types.Qualifier { return types.RelativeTo(e.cp.types) }

func (e *emitter) addDecl(file int, id *ast.Ident, node ast.Node, kind graph.DeclKind, subkind, parent string, doc *ast.CommentGroup, tags ...string) string {
	obj := e.cp.info.Defs[id]
	if obj == nil {
		return ""
	}
	sym, ok := e.rs.symbolOf(obj)
	if !ok {
		return ""
	}
	sp := e.identSpan(id)
	e.declAt[obj] = sp
	e.fileAt[obj] = file
	d := graph.Decl{
		Symbol: sym.String(), Kind: kind, Subkind: subkind, Name: id.Name, Visibility: visibility(id.Name),
		File: file, Span: sp, Extent: e.span(node.Pos(), max(node.End(), id.End())), Parent: parent,
		Signature: signature(obj, e.qualifier()),
	}
	if doc != nil {
		d.Doc = firstSentence(doc.Text())
	}
	slices.Sort(tags)
	d.Tags = slices.Compact(tags)
	e.frag.Decls = append(e.frag.Decls, d)
	if e.inAssembly(obj, parent) {
		e.implicit(file, "", obj, id.Pos(), graph.RelMayUse, graph.MayAsm)
	}
	return d.Symbol
}

func signature(obj types.Object, q types.Qualifier) string {
	return clip(types.ObjectString(obj, q))
}

// clip is a type's or object's text on one line, cut to a length an answer can show.
func clip(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " …"
	}
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

func firstSentence(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	for i := 0; i < len(text); i++ {
		if text[i] == '.' && (i+1 == len(text) || text[i+1] == ' ') {
			return text[:i+1]
		}
	}
	return text
}

func (e *emitter) decls(file int, f *ast.File) {
	isTestFile := strings.HasSuffix(e.cp.paths[file], "_test.go")
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			kind, parent := graph.KindFunction, ""
			var tags []string
			if d.Recv != nil && len(d.Recv.List) > 0 {
				kind = graph.KindMethod
				if obj, ok := e.cp.info.Defs[d.Name].(*types.Func); ok {
					if tn := recvTypeName(obj.Type().(*types.Signature).Recv().Type()); tn != nil {
						if s, ok := e.rs.symbolOf(tn); ok {
							parent = s.String()
						}
					}
				}
			}
			if d.Type.TypeParams != nil && d.Type.TypeParams.NumFields() > 0 {
				tags = append(tags, "generic")
			}
			if isTestFile && d.Recv == nil {
				for prefix, tag := range map[string]string{"Test": "test", "Benchmark": "benchmark", "Fuzz": "fuzz", "Example": "example"} {
					if strings.HasPrefix(d.Name.Name, prefix) {
						tags = append(tags, tag)
					}
				}
			}
			e.addDecl(file, d.Name, d, kind, "", parent, d.Doc, tags...)
			e.entered(file, d, isTestFile && len(tags) > 0 && !slices.Contains(tags, "generic"))
			if isTestFile {
				e.example(file, d)
			}
		case *ast.GenDecl:
			if d.Tok == token.CONST {
				e.counted(file, d)
			}
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					doc := s.Doc
					if doc == nil && len(d.Specs) == 1 {
						doc = d.Doc
					}
					var node ast.Node = s
					if len(d.Specs) == 1 {
						node = d
					}
					kind, sub := graph.KindType, ""
					var tags []string
					switch s.Type.(type) {
					case *ast.StructType:
						sub = "struct"
					case *ast.InterfaceType:
						kind, sub = graph.KindInterface, "interface"
					}
					if s.Assign.IsValid() {
						sub = "alias"
					} else if sub == "" {
						sub = "defined"
					}
					if s.TypeParams != nil && s.TypeParams.NumFields() > 0 {
						tags = append(tags, "generic")
					}
					tsym := e.addDecl(file, s.Name, node, kind, sub, "", doc, tags...)
					if tsym == "" {
						continue
					}
					switch t := s.Type.(type) {
					case *ast.StructType:
						for _, fld := range t.Fields.List {
							if len(fld.Names) == 0 {
								if id := embeddedIdent(fld.Type); id != nil {
									e.addDecl(file, id, fld, graph.KindField, "embedded", tsym, fld.Doc)
									e.tagged(file, id, fld)
								}
								continue
							}
							for _, n := range fld.Names {
								e.addDecl(file, n, fld, graph.KindField, "", tsym, fld.Doc)
								e.tagged(file, n, fld)
							}
						}
					case *ast.InterfaceType:
						for _, m := range t.Methods.List {
							for _, n := range m.Names {
								e.addDecl(file, n, m, graph.KindMethod, "interface-method", tsym, m.Doc)
							}
						}
					}
				case *ast.ValueSpec:
					kind := graph.KindVariable
					if d.Tok == token.CONST {
						kind = graph.KindConstant
					}
					doc := s.Doc
					if doc == nil && len(d.Specs) == 1 {
						doc = d.Doc
					}
					for _, n := range s.Names {
						if n.Name == "_" {
							continue
						}
						e.addDecl(file, n, s, kind, "", "", doc)
					}
				}
			}
		}
	}
}

// embeddedIdent is the identifier naming an embedded field's type (T, *T, pkg.T, T[X]).
func embeddedIdent(x ast.Expr) *ast.Ident {
	for {
		switch t := x.(type) {
		case *ast.StarExpr:
			x = t.X
		case *ast.IndexExpr:
			x = t.X
		case *ast.IndexListExpr:
			x = t.X
		case *ast.SelectorExpr:
			return t.Sel
		case *ast.Ident:
			return t
		default:
			return nil
		}
	}
}

// refs walks one file, emitting a reference for every resolved use.
func (e *emitter) refs(file int, f *ast.File) {
	info := e.cp.info
	calls := map[*ast.Ident]bool{}
	writes := map[*ast.Ident]bool{}
	callee := func(x ast.Expr) {
		for {
			switch t := x.(type) {
			case *ast.ParenExpr:
				x = t.X
				continue
			case *ast.IndexExpr:
				x = t.X
				continue
			case *ast.IndexListExpr:
				x = t.X
				continue
			case *ast.SelectorExpr:
				calls[t.Sel] = true
			case *ast.Ident:
				calls[t] = true
			}
			return
		}
	}
	target := func(x ast.Expr) {
		switch t := x.(type) {
		case *ast.Ident:
			writes[t] = true
		case *ast.SelectorExpr:
			writes[t.Sel] = true
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch t := n.(type) {
		case *ast.CallExpr:
			callee(t.Fun)
		case *ast.AssignStmt:
			for _, l := range t.Lhs {
				target(l)
			}
		case *ast.IncDecStmt:
			target(t.X)
		}
		return true
	})

	for _, imp := range f.Imports {
		var obj types.Object
		if imp.Name != nil {
			obj = info.Defs[imp.Name]
		} else {
			obj = info.Implicits[imp]
		}
		path := strings.Trim(imp.Path.Value, "\"`")
		var to string
		if pn, ok := obj.(*types.PkgName); ok {
			if s, ok := e.rs.symbolOf(pn); ok {
				to = s.String()
				if ip := e.cp.t.pkg.Imports[path]; ip != nil && ip.PkgPath != listedPath(ip) {
					e.frag.Refs = append(e.frag.Refs, graph.Ref{To: aliasSymbol(path), Rel: graph.RelAlias, File: file, Span: e.span(imp.Path.Pos(), imp.Path.End()), Context: to})
				}
			}
		}
		if to == "" {
			to = aliasSymbol(path) // unresolved (a type error): still name the package by its path
		}
		e.frag.Refs = append(e.frag.Refs, graph.Ref{To: to, Rel: graph.RelImport, File: file, Span: e.span(imp.Path.Pos(), imp.Path.End())})
	}
	// Walk each top-level declaration with its symbol as the source of its references.
	walk := func(n ast.Node, from string) {
		implicit := &implicitUses{e: e, file: file, from: from}
		ast.Inspect(n, func(n ast.Node) bool {
			implicit.visit(n)
			switch t := n.(type) {
			case *ast.Ident:
				obj := info.Uses[t]
				if obj == nil {
					return true
				}
				if _, isPkg := obj.(*types.PkgName); isPkg {
					return true // the import spec carries the import edge
				}
				if e.generated(obj) {
					return true // cgo's _Cfunc_…, _Ctype_…: C names, no Go symbol
				}
				sym, ok := e.rs.symbolOf(obj)
				if v, isVar := obj.(*types.Var); !ok && isVar && v.Embedded() {
					// An embedded field of a type with no symbol: its name here is its type's.
					if tn := embeddedName(v.Type()); tn != nil {
						obj = tn
						sym, ok = e.rs.symbolOf(tn)
					}
				}
				if !ok {
					return true
				}
				rel := graph.RelReference
				switch obj.(type) {
				case *types.TypeName:
					rel = graph.RelTypeRef
				case *types.Func:
					if calls[t] {
						rel = graph.RelCall
					}
				case *types.Var, *types.Const:
					rel = graph.RelRead
					if writes[t] {
						rel = graph.RelWrite
					}
				}
				e.frag.Refs = append(e.frag.Refs, graph.Ref{From: from, To: sym.String(), Rel: rel, File: file, Span: e.identSpan(t)})
			}
			return true
		})
	}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			from := ""
			if obj := info.Defs[d.Name]; obj != nil {
				if s, ok := e.rs.symbolOf(obj); ok {
					from = s.String()
				}
			}
			walk(d, from)
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					from := e.defSymbol(s.Name)
					// Fields of a struct type: references in a field's type are from the field.
					if st, ok := s.Type.(*ast.StructType); ok {
						if s.TypeParams != nil {
							walk(s.TypeParams, from)
						}
						for _, fld := range st.Fields.List {
							ff := from
							if len(fld.Names) > 0 {
								if fs := e.defSymbol(fld.Names[0]); fs != "" {
									ff = fs
								}
							}
							walk(fld.Type, ff)
						}
						continue
					}
					if s.TypeParams != nil {
						walk(s.TypeParams, from)
					}
					walk(s.Type, from)
				case *ast.ValueSpec:
					from := ""
					for _, n := range s.Names {
						if from = e.defSymbol(n); from != "" {
							break
						}
					}
					if s.Type != nil {
						walk(s.Type, from)
					}
					for _, v := range s.Values {
						walk(v, from)
					}
				}
			}
		}
	}
}

func (e *emitter) defSymbol(id *ast.Ident) string {
	if obj := e.cp.info.Defs[id]; obj != nil {
		if s, ok := e.rs.symbolOf(obj); ok {
			return s.String()
		}
	}
	return ""
}

// relations emits embeds and promotes for the package's named types; what they implement and
// override is told from every package's summary together (relate).
func (e *emitter) relations() {
	pkg := e.cp.types
	if pkg == nil {
		return
	}
	scope := pkg.Scope()
	for _, name := range scope.Names() {
		tn, ok := scope.Lookup(name).(*types.TypeName)
		if !ok || tn.IsAlias() {
			continue
		}
		sp, declared := e.declAt[tn]
		if !declared {
			continue
		}
		file := e.fileAt[tn]
		tsym, _ := e.rs.symbolOf(tn)
		named, _ := tn.Type().(*types.Named)
		if named == nil {
			continue
		}
		// embeds
		switch u := named.Underlying().(type) {
		case *types.Struct:
			for i := 0; i < u.NumFields(); i++ {
				f := u.Field(i)
				if !f.Embedded() {
					continue
				}
				if et := recvTypeName(f.Type()); et != nil {
					if es, ok := e.rs.symbolOf(et); ok {
						e.frag.Refs = append(e.frag.Refs, graph.Ref{From: tsym.String(), To: es.String(), Rel: "embeds", File: file, Span: e.objSpan(f, sp)})
					}
				}
			}
		case *types.Interface:
			for i := 0; i < u.NumEmbeddeds(); i++ {
				if et := recvTypeName(u.EmbeddedType(i)); et != nil {
					if es, ok := e.rs.symbolOf(et); ok {
						e.frag.Refs = append(e.frag.Refs, graph.Ref{From: tsym.String(), To: es.String(), Rel: "embeds", File: file, Span: sp})
					}
				}
			}
			continue // interfaces implement nothing here
		}
		// promotes: methods the type's method set gains through embedding.
		ms := types.NewMethodSet(types.NewPointer(instance(named)))
		for i := 0; i < ms.Len(); i++ {
			sel := ms.At(i)
			if len(sel.Index()) < 2 {
				continue
			}
			if s, ok := e.rs.symbolOf(sel.Obj()); ok {
				e.frag.Refs = append(e.frag.Refs, graph.Ref{From: tsym.String(), To: s.String(), Rel: "promotes", File: file, Span: sp})
			}
		}
	}
}

// objSpan is the span of obj's name when it is declared in this package's files, else fallback.
func (e *emitter) objSpan(obj types.Object, fallback graph.Span) graph.Span {
	if sp, ok := e.declAt[obj]; ok {
		return sp
	}
	return fallback
}
