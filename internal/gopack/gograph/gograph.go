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
// go/packages starts the go command by name. When Extractor.GoBin is not the go found on this
// process's PATH, its directory is put first on PATH for the duration of the load (os/exec
// resolves a bare name against the process's PATH, not the child's environment), under a lock
// that serializes such loads. GoBin's file must be named go (go.exe on Windows).
//
// Files of a package that use cgo are not emitted: go/packages type-checks the files cgo
// generates instead of them. The syntactic tier still covers them.
//
// [Member] is what the pack's graph/extract should run: one per workspace member, kept for the
// pack's life, it covers every platform and build tag that has files, checks nested modules in
// their own module, re-checks only packages whose files or imported export data changed, and
// type-checks the files only other platforms build from source (no export data compiled for
// those platforms). [Extractor] is the one-shot form for one go/packages load.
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
// The module is the package's module path ("std" for the standard library), the version its
// module version ("." for a workspace module, whose version is its source). The universe type
// error is "go gomod std . builtin/error#". Go has no overloading, so methods carry no
// disambiguator. Local variables, parameters and labels are not symbols.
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
// Relations: implements (a named type, or its pointer, to every non-empty interface declared in
// the package, its direct imports, the other packages of the run and error, that it satisfies;
// Member decides the other packages of the run by exported method signatures, which also finds
// pairs go/packages' types.Implements misses when two packages see different instances of a
// shared dependency),
// overrides (the method that satisfies an interface method, to that method), embeds (a struct or
// interface to a type it embeds) and promotes (a type to a method its method set gains through
// embedding).
package gograph

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/tools/go/packages"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
)

// Name and Version identify the extractor in fragments.
const (
	Name    = "go/types"
	Version = "1"
)

// Extractor extracts exact facts for packages of one module.
type Extractor struct {
	GoBin string   // "": "go" on PATH; otherwise a file named go (go.exe)
	Env   []string // added to the go command's environment
	// BuildFlags are passed to the go command (-tags=…).
	BuildFlags []string
	// Root is the workspace root; fragment file paths are relative to it, slash-separated.
	Root string
}

// Result is what one extraction produced.
type Result struct {
	Fragments   []*graph.Fragment
	Diagnostics []protocol.Diagnostic
	// Partial: files were left for passes this call did not run ([Member.ExtractHost]).
	Partial bool
}

// loadMode is what go/packages computes: matched packages parsed and type-checked from source,
// the metadata (module) of every dependency, dependencies' types from export data.
const loadMode = packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles |
	packages.NeedImports | packages.NeedTypes | packages.NeedSyntax | packages.NeedTypesInfo |
	packages.NeedModule | packages.NeedForTest

// Extract loads patterns in dir (a module directory), type-checks every matched package (its
// test variant when it has tests, and its external test package) and returns one fragment per
// package. Package errors (list, parse, type) become warnings; the fragment then holds what was
// checked.
func (x *Extractor) Extract(ctx context.Context, dir string, patterns ...string) (*Result, error) {
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	fset := token.NewFileSet()
	cfg := &packages.Config{
		Context:    ctx,
		Mode:       loadMode,
		Dir:        dir,
		Env:        x.env(),
		BuildFlags: x.BuildFlags,
		Tests:      true,
		Fset:       fset,
		ParseFile: func(fset *token.FileSet, filename string, src []byte) (*ast.File, error) {
			return parser.ParseFile(fset, filename, src, parser.ParseComments|parser.SkipObjectResolution)
		},
	}
	var roots []*packages.Package
	err := onPath(x.GoBin, func() error {
		var err error
		roots, err = packages.Load(cfg, patterns...)
		return err
	})
	if err != nil {
		return nil, err
	}
	return x.extract(ctx, fset, roots)
}

// env is the go command's whole environment (go/packages takes a complete one): this process's,
// the bound toolchain only, the caller's additions, and GoBin's directory first on PATH.
func (x *Extractor) env() []string {
	env := append(os.Environ(), "GOTOOLCHAIN=local")
	env = append(env, x.Env...)
	if dir := goBinDir(x.GoBin); dir != "" {
		env = append(env, "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	return env
}

// goBinDir is the directory of an explicit go binary, "" for none or a bare name.
func goBinDir(goBin string) string {
	if goBin == "" || filepath.Base(goBin) == goBin {
		return ""
	}
	return filepath.Dir(goBin)
}

// pathMu serializes loads that change this process's PATH.
var pathMu sync.Mutex

// onPath runs load with go on this process's PATH resolving to goBin. go/packages starts "go"
// by name and os/exec looks a bare name up in the process's own PATH, so when that finds another
// go, goBin's directory goes first on PATH until load returns. Only prepending: every other name
// still resolves as before.
func onPath(goBin string, load func() error) error {
	dir := goBinDir(goBin)
	if dir == "" {
		return load()
	}
	if found, err := exec.LookPath("go"); err == nil && sameFile(found, goBin) {
		return load()
	}
	pathMu.Lock()
	defer pathMu.Unlock()
	old, had := os.LookupEnv("PATH")
	os.Setenv("PATH", dir+string(os.PathListSeparator)+old)
	defer func() {
		if had {
			os.Setenv("PATH", old)
		} else {
			os.Unsetenv("PATH")
		}
	}()
	return load()
}

func sameFile(a, b string) bool {
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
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

func (x *Extractor) extract(ctx context.Context, fset *token.FileSet, roots []*packages.Package) (*Result, error) {
	// Module metadata of every package of the load, by import path, preferring the plain package
	// over test variants.
	byPath := map[string]*packages.Package{}
	packages.Visit(roots, nil, func(p *packages.Package) {
		if prev := byPath[p.PkgPath]; prev == nil || !strings.Contains(p.ID, " ") {
			byPath[p.PkgPath] = p
		}
	})
	ids := map[string]bool{}
	for _, p := range roots {
		ids[p.ID] = true
	}
	// Targets: matched packages, preferring the test variant (a superset of the files), plus
	// external test packages of matched packages.
	var targets []target
	for _, p := range roots {
		if isTestMain(p) || p.Module == nil && isStd(p.PkgPath) {
			continue
		}
		switch {
		case p.ForTest == "" && p.ID == p.PkgPath:
			if ids[p.PkgPath+" ["+p.PkgPath+".test]"] {
				continue
			}
		case p.ForTest != "" && (p.PkgPath == p.ForTest || p.PkgPath == p.ForTest+"_test"):
		default:
			continue // a dependency recompiled for some test
		}
		targets = append(targets, target{pkg: p, unit: p.PkgPath})
	}
	slices.SortFunc(targets, func(a, b target) int { return strings.Compare(a.unit, b.unit) })

	res := &Result{}
	run := &runState{x: x, byPath: byPath, fset: fset, fieldOwner: map[*types.Var]*types.TypeName{}, scanned: map[*types.Package]bool{}}
	var checked []*checkedPkg
	for _, t := range targets {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cp, diags := run.check(t)
		res.Diagnostics = append(res.Diagnostics, diags...)
		if cp != nil {
			checked = append(checked, cp)
		}
	}
	// Interfaces of every package of the run are candidates for implements.
	var runIfaces []*types.TypeName
	for _, cp := range checked {
		runIfaces = append(runIfaces, interfacesOf(cp.types)...)
	}
	for _, cp := range checked {
		f, err := run.emit(cp, runIfaces)
		if err != nil {
			return nil, err
		}
		res.Fragments = append(res.Fragments, f)
	}
	return res, nil
}

type runState struct {
	x          *Extractor
	byPath     map[string]*packages.Package // by import path, test variants included
	fset       *token.FileSet
	fieldOwner map[*types.Var]*types.TypeName
	fieldAt    map[string]*types.TypeName // fieldKey -> owner
	scanned    map[*types.Package]bool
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
}

// check collects what go/packages parsed and type-checked for one target: the files that are
// the package's own sources (not cgo output), their bytes, and its errors as warnings.
func (rs *runState) check(t target) (*checkedPkg, []protocol.Diagnostic) {
	var diags []protocol.Diagnostic
	p := t.pkg
	for _, e := range p.Errors {
		diags = append(diags, warn(e.Msg, rs.location(e.Pos)))
	}
	for i := range diags {
		diags[i].Key = "go:types:" + p.PkgPath
	}
	own := map[string]bool{}
	for _, f := range p.GoFiles {
		own[f] = true
	}
	cp := &checkedPkg{t: t, types: p.Types, info: p.TypesInfo}
	for _, f := range p.Syntax {
		tf := rs.fset.File(f.Pos())
		if tf == nil || !own[tf.Name()] {
			continue
		}
		src, err := os.ReadFile(tf.Name())
		if err != nil {
			diags = append(diags, warn(fmt.Sprintf("read %s: %v", tf.Name(), err), nil))
			continue
		}
		cp.files = append(cp.files, f)
		cp.srcs = append(cp.srcs, src)
		cp.paths = append(cp.paths, rs.rel(tf.Name()))
	}
	if len(cp.files) == 0 || cp.types == nil || cp.info == nil {
		return nil, diags
	}
	return cp, diags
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
	if rs.x.Root != "" {
		if r, err := filepath.Rel(rs.x.Root, fn); err == nil {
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
		if p.Module.Replace != nil && p.Module.Replace.Version != "" {
			ver = p.Module.Replace.Version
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
		if tn, ok := obj.(*types.TypeName); ok && tn.Name() == "error" {
			return errorSymbol, true
		}
		return graph.Symbol{}, false
	}
	base := rs.modulePrefix(obj.Pkg())
	pkgLevel := obj.Parent() == obj.Pkg().Scope()
	switch o := obj.(type) {
	case *types.PkgName:
		return rs.modulePrefix(o.Imported()), true
	case *types.TypeName:
		if !pkgLevel || o.IsAlias() && o.Pkg() == nil {
			return graph.Symbol{}, false
		}
		return base.Child(graph.Descriptor{Kind: graph.Type, Name: o.Name()}), true
	case *types.Func:
		o = o.Origin()
		sig, _ := o.Type().(*types.Signature)
		if sig != nil && sig.Recv() != nil {
			owner := recvTypeName(sig.Recv().Type())
			if owner == nil {
				return graph.Symbol{}, false
			}
			ts, ok := rs.symbolOf(owner)
			if !ok {
				return graph.Symbol{}, false
			}
			return ts.Child(graph.Descriptor{Kind: graph.Method, Name: o.Name()}), true
		}
		if !pkgLevel {
			return graph.Symbol{}, false
		}
		return base.Child(graph.Descriptor{Kind: graph.Method, Name: o.Name()}), true
	case *types.Var:
		o = o.Origin()
		if o.IsField() {
			owner := rs.ownerOf(o)
			if owner == nil {
				return graph.Symbol{}, false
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

func interfacesOf(pkg *types.Package) []*types.TypeName {
	if pkg == nil {
		return nil
	}
	var out []*types.TypeName
	scope := pkg.Scope()
	for _, name := range scope.Names() {
		tn, ok := scope.Lookup(name).(*types.TypeName)
		if !ok || tn.IsAlias() {
			continue
		}
		if it, ok := tn.Type().Underlying().(*types.Interface); ok && it.NumMethods() > 0 && !it.IsComparable() && it.IsMethodSet() {
			out = append(out, tn)
		}
	}
	return out
}

// ---- emission ----

type emitter struct {
	rs     *runState
	cp     *checkedPkg
	frag   *graph.Fragment
	fileOf map[*token.File]int
	declAt map[types.Object]graph.Span // declared objects -> name span
	fileAt map[types.Object]int
}

func (rs *runState) emit(cp *checkedPkg, runIfaces []*types.TypeName) (*graph.Fragment, error) {
	f, _, err := rs.emitWith(cp, runIfaces, false)
	return f, err
}

// emitWith is emit, and with summarize the package's method-set summary (cross-package
// implements, see member.go).
func (rs *runState) emitWith(cp *checkedPkg, runIfaces []*types.TypeName, summarize bool) (*graph.Fragment, *summary, error) {
	e := &emitter{rs: rs, cp: cp, fileOf: map[*token.File]int{}, declAt: map[types.Object]graph.Span{}, fileAt: map[types.Object]int{}}
	e.frag = &graph.Fragment{Unit: cp.t.unit, Tier: graph.Exact, Extractor: Name, Version: Version}
	for i, f := range cp.files {
		e.frag.Files = append(e.frag.Files, graph.File{Path: cp.paths[i], Digest: graph.Digest(cp.srcs[i]), Kind: "code"})
		e.fileOf[rs.fset.File(f.Pos())] = i
	}
	e.packageDecl()
	for i, f := range cp.files {
		e.decls(i, f)
	}
	for i, f := range cp.files {
		e.refs(i, f)
	}
	e.relations(runIfaces)
	if err := e.frag.Validate(); err != nil {
		return nil, nil, fmt.Errorf("fragment %s: %w", cp.t.unit, err)
	}
	e.frag.Canonicalize()
	var sum *summary
	if summarize {
		sum = e.summarize()
	}
	return e.frag, sum, nil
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

func (e *emitter) span(from, to token.Pos) graph.Span {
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
		File: file, Span: sp, Extent: e.span(node.Pos(), node.End()), Parent: parent,
		Signature: signature(obj, e.qualifier()),
	}
	if doc != nil {
		d.Doc = firstSentence(doc.Text())
	}
	slices.Sort(tags)
	d.Tags = slices.Compact(tags)
	e.frag.Decls = append(e.frag.Decls, d)
	return d.Symbol
}

func signature(obj types.Object, q types.Qualifier) string {
	s := types.ObjectString(obj, q)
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
		case *ast.GenDecl:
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
								}
								continue
							}
							for _, n := range fld.Names {
								e.addDecl(file, n, fld, graph.KindField, "", tsym, fld.Doc)
							}
						}
					case *ast.InterfaceType:
						for _, m := range t.Methods.List {
							for _, n := range m.Names {
								e.addDecl(file, n, m, graph.KindMethod, "abstract", tsym, m.Doc)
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
		var to string
		if pn, ok := obj.(*types.PkgName); ok {
			if s, ok := e.rs.symbolOf(pn); ok {
				to = s.String()
			}
		}
		if to == "" {
			// Unresolved (a type error): still name the package by its path.
			path := strings.Trim(imp.Path.Value, "\"`")
			to = graph.Symbol{Scheme: "go", Manager: "gomod", Package: ".", Version: ".", Descriptors: []graph.Descriptor{{Kind: graph.Namespace, Name: path}}}.String()
		}
		e.frag.Refs = append(e.frag.Refs, graph.Ref{To: to, Rel: graph.RelImport, File: file, Span: e.span(imp.Path.Pos(), imp.Path.End())})
	}
	// Walk each top-level declaration with its symbol as the source of its references.
	walk := func(n ast.Node, from string) {
		ast.Inspect(n, func(n ast.Node) bool {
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

// relations emits implements, overrides, embeds and promotes for the package's named types.
func (e *emitter) relations(runIfaces []*types.TypeName) {
	pkg := e.cp.types
	if pkg == nil {
		return
	}
	// Candidate interfaces: this package's, its direct imports', the run's, and error.
	seen := map[*types.TypeName]bool{}
	var ifaces []*types.TypeName
	add := func(list []*types.TypeName) {
		for _, tn := range list {
			if !seen[tn] {
				seen[tn] = true
				ifaces = append(ifaces, tn)
			}
		}
	}
	add(interfacesOf(pkg))
	for _, imp := range pkg.Imports() {
		add(interfacesOf(imp))
	}
	add(runIfaces)
	add([]*types.TypeName{types.Universe.Lookup("error").(*types.TypeName)})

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
		if named.TypeParams().Len() > 0 {
			continue // an uninstantiated generic type has no method set to check
		}
		ptr := types.NewPointer(named)
		for _, it := range ifaces {
			if it == tn {
				continue
			}
			iface, _ := it.Type().Underlying().(*types.Interface)
			if iface == nil || !(types.Implements(named, iface) || types.Implements(ptr, iface)) {
				continue
			}
			isym, ok := e.rs.symbolOf(it)
			if !ok {
				continue
			}
			e.frag.Refs = append(e.frag.Refs, graph.Ref{From: tsym.String(), To: isym.String(), Rel: graph.RelImplements, File: file, Span: sp})
			for i := 0; i < iface.NumMethods(); i++ {
				im := iface.Method(i)
				obj, _, _ := types.LookupFieldOrMethod(ptr, false, im.Pkg(), im.Name())
				m, ok := obj.(*types.Func)
				if !ok || m.Pkg() != pkg {
					continue
				}
				msp, ok := e.declAt[m]
				if !ok {
					continue
				}
				ms, ok1 := e.rs.symbolOf(m)
				ims, ok2 := e.rs.symbolOf(im)
				if ok1 && ok2 {
					e.frag.Refs = append(e.frag.Refs, graph.Ref{From: ms.String(), To: ims.String(), Rel: graph.RelOverrides, File: e.fileAt[m], Span: msp})
				}
			}
		}
		// promotes: methods the type's method set gains through embedding.
		ms := types.NewMethodSet(ptr)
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
