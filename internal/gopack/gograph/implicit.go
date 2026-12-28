package gograph

import (
	"go/ast"
	"go/token"
	"go/types"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"

	"jumpkick.build/jk/internal/graph"
)

// The uses of a declaration that do not write its name.
//
// One the checker shows is a reference like any other, of no width at the place that makes it, its
// context saying how (graph.UsePositional and its like): a field set by its place in a literal, or
// tied to another type's by a conversion; the embedded field a promoted member is reached through;
// a constant whose place or expression gives a later one its value.
//
// One the checker cannot show is told as graph.RelMayUse, which no answer counts as a use: a value
// given as any, whose fields reflection may read; a struct tag; a function the linker, the runtime
// or a test runner calls. What an embedded field makes its struct satisfy is graph.RelSatisfies
// (relate).

// at is the span of no width at pos: a use there spells no name a rename could edit.
func (e *emitter) at(pos token.Pos) graph.Span { return e.span(pos, pos) }

// implicit records one use of obj, a symbol or none, that does not write its name.
func (e *emitter) implicit(file int, from string, obj types.Object, pos token.Pos, rel, how string) {
	if s, ok := e.rs.symbolOf(obj); ok {
		e.frag.Refs = append(e.frag.Refs, graph.Ref{From: from, To: s.String(), Rel: rel, File: file, Span: e.at(pos), Context: how})
	}
}

// through are the embedded fields a selection of index path index on recv passes, outermost first.
func through(recv types.Type, index []int) []*types.Var {
	var out []*types.Var
	for _, i := range index[:max(0, len(index)-1)] {
		st := structOf(recv)
		if st == nil || i >= st.NumFields() {
			break
		}
		out = append(out, st.Field(i))
		recv = st.Field(i).Type()
	}
	return out
}

// structOf is the struct type t or *t is, nil for none.
func structOf(t types.Type) *types.Struct {
	if t == nil {
		return nil
	}
	if p, ok := t.Underlying().(*types.Pointer); ok {
		t = p.Elem()
	}
	st, _ := t.Underlying().(*types.Struct)
	return st
}

// embeddedName is the type name an embedded field of type t is named after.
func embeddedName(t types.Type) *types.TypeName {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	switch t := t.(type) {
	case *types.Alias:
		return t.Origin().Obj()
	case *types.Named:
		return t.Origin().Obj()
	}
	return nil
}

// implicitUses walks one declaration's code (n, its references from the symbol from).
type implicitUses struct {
	e    *emitter
	file int
	from string
	// nodes are the nodes around the one visited, and sigs the functions': what a return gives.
	nodes []ast.Node
	sigs  []*types.Signature
}

func (u *implicitUses) visit(n ast.Node) {
	info := u.e.cp.info
	if n == nil {
		last := u.nodes[len(u.nodes)-1]
		u.nodes = u.nodes[:len(u.nodes)-1]
		switch last.(type) {
		case *ast.FuncDecl, *ast.FuncLit:
			u.sigs = u.sigs[:len(u.sigs)-1]
		}
		return
	}
	u.nodes = append(u.nodes, n)
	switch t := n.(type) {
	case *ast.FuncDecl:
		var sig *types.Signature
		if f, ok := info.Defs[t.Name].(*types.Func); ok {
			sig = f.Signature()
		}
		u.sigs = append(u.sigs, sig)
	case *ast.FuncLit:
		sig, _ := info.TypeOf(t).(*types.Signature)
		u.sigs = append(u.sigs, sig)
	case *ast.SelectorExpr:
		if s := info.Selections[t]; s != nil && len(s.Index()) > 1 {
			for _, f := range through(s.Recv(), s.Index()) {
				u.e.implicit(u.file, u.from, f, t.Sel.Pos(), graph.RelRead, graph.UsePromoted)
			}
		}
	case *ast.Ident:
		if inst, ok := info.Instances[t]; ok {
			if _, fn := info.Uses[t].(*types.Func); fn {
				for a := range inst.TypeArgs.Types() {
					u.told(a, t.Pos(), graph.MayReflect)
				}
			}
		}
	case *ast.CompositeLit:
		u.literal(t)
	case *ast.CallExpr:
		u.call(t)
	case *ast.AssignStmt:
		if t.Tok == token.ASSIGN && len(t.Lhs) == len(t.Rhs) {
			for i, r := range t.Rhs {
				u.gives(info.TypeOf(t.Lhs[i]), r)
			}
		}
	case *ast.ValueSpec:
		if t.Type != nil {
			for _, v := range t.Values {
				u.gives(info.TypeOf(t.Type), v)
			}
		}
	case *ast.SendStmt:
		if ch := info.TypeOf(t.Chan); ch != nil {
			if c, ok := ch.Underlying().(*types.Chan); ok {
				u.gives(c.Elem(), t.Value)
			}
		}
	case *ast.ReturnStmt:
		if len(u.sigs) > 0 && u.sigs[len(u.sigs)-1] != nil {
			if out := u.sigs[len(u.sigs)-1].Results(); out.Len() == len(t.Results) {
				for i, r := range t.Results {
					u.gives(out.At(i).Type(), r)
				}
			}
		}
	}
}

func (u *implicitUses) literal(t *ast.CompositeLit) {
	typ := u.e.cp.info.TypeOf(t)
	if typ == nil || len(t.Elts) == 0 {
		return
	}
	value := func(x ast.Expr) ast.Expr {
		if kv, ok := x.(*ast.KeyValueExpr); ok {
			return kv.Value
		}
		return x
	}
	if st := structOf(typ); st != nil {
		_, keyed := t.Elts[0].(*ast.KeyValueExpr)
		_, unnamed := types.Unalias(typ).(*types.Struct)
		for i, x := range t.Elts {
			if keyed {
				kv, ok := x.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if f, ok := kv.Key.(*ast.Ident); ok {
					if v, ok := u.e.cp.info.Uses[f].(*types.Var); ok {
						u.gives(v.Type(), kv.Value)
					}
				}
				continue
			}
			if i >= st.NumFields() {
				break
			}
			if !unnamed {
				u.e.implicit(u.file, u.from, st.Field(i), x.Pos(), graph.RelWrite, graph.UsePositional)
			}
			u.gives(st.Field(i).Type(), x)
		}
		return
	}
	var elem types.Type
	switch c := typ.Underlying().(type) {
	case *types.Slice:
		elem = c.Elem()
	case *types.Array:
		elem = c.Elem()
	case *types.Map:
		elem = c.Elem()
		if takes(c.Key()) {
			for _, x := range t.Elts {
				if kv, ok := x.(*ast.KeyValueExpr); ok {
					u.gives(c.Key(), kv.Key)
				}
			}
		}
	}
	if takes(elem) {
		for _, x := range t.Elts {
			u.gives(elem, value(x))
		}
	}
}

func (u *implicitUses) call(t *ast.CallExpr) {
	info := u.e.cp.info
	fun, ok := info.Types[t.Fun]
	if !ok || fun.Type == nil {
		return
	}
	if fun.IsBuiltin() || fun.IsType() && types.Identical(fun.Type, types.Typ[types.UnsafePointer]) {
		if fun.IsBuiltin() {
			sel, ok := ast.Unparen(t.Fun).(*ast.SelectorExpr) // unsafe.Sizeof, Offsetof: the others' are plain names
			if !ok || sel.Sel == nil {
				return
			}
		}
		for _, a := range t.Args {
			if sel, ok := ast.Unparen(a).(*ast.SelectorExpr); ok {
				u.told(info.TypeOf(sel.X), t.Pos(), graph.MayLayout) // Offsetof(x.f)
			}
			u.told(info.TypeOf(a), t.Pos(), graph.MayLayout)
		}
		return
	}
	if fun.IsType() {
		if len(t.Args) == 1 {
			u.converts(fun.Type, info.TypeOf(t.Args[0]), t.Pos())
			u.gives(fun.Type, t.Args[0])
		}
		return
	}
	sig, ok := fun.Type.Underlying().(*types.Signature) // a builtin's is the call's own
	if !ok {
		return
	}
	n := sig.Params().Len()
	for i, a := range t.Args {
		var p types.Type
		switch {
		case sig.Variadic() && i >= n-1:
			p = sig.Params().At(n - 1).Type()
			if s, ok := p.Underlying().(*types.Slice); ok && !t.Ellipsis.IsValid() {
				p = s.Elem()
			}
		case i < n:
			p = sig.Params().At(i).Type()
		}
		u.gives(p, a)
	}
}

// takes reports whether a value given as t may be one of another type whose fields matter: an
// interface that asks for nothing, or a struct type with no name.
func takes(t types.Type) bool {
	switch t := types.Unalias(t).(type) {
	case nil, *types.TypeParam:
		return false
	case *types.Struct:
		return true
	default:
		it, ok := t.Underlying().(*types.Interface)
		return ok && it.Empty()
	}
}

// gives records what giving x where a value of type to is asked for says of x's type.
func (u *implicitUses) gives(to types.Type, x ast.Expr) {
	from := u.e.cp.info.TypeOf(x)
	if from == nil || to == nil {
		return
	}
	if !takes(to) {
		// A value of an unnamed struct type given to a named one.
		if _, ok := types.Unalias(from).(*types.Struct); ok && structOf(to) != nil {
			u.converts(to, from, x.Pos())
		}
		return
	}
	if _, ok := to.Underlying().(*types.Interface); ok {
		u.told(from, x.Pos(), graph.MayReflect)
		return
	}
	u.converts(to, from, x.Pos())
}

// converts ties the fields of two struct types a value of one is taken as the other of: they have
// the same names, types and order, and the change of one alone does not compile.
func (u *implicitUses) converts(to, from types.Type, pos token.Pos) {
	a, b := structOf(to), structOf(from)
	if a == nil || b == nil || a == b || types.Identical(to, from) || a.NumFields() != b.NumFields() {
		return
	}
	for i := range a.NumFields() {
		u.e.implicit(u.file, u.from, a.Field(i), pos, graph.RelReference, graph.UseConverted)
		if a.Field(i).Origin() != b.Field(i).Origin() {
			u.e.implicit(u.file, u.from, b.Field(i), pos, graph.RelReference, graph.UseConverted)
		}
	}
}

// told records, once a package, that how may be a use of the fields of t, or of the type of what t
// holds: a value given where any is taken, or whose memory is read as such.
func (u *implicitUses) told(t types.Type, pos token.Pos, how string) {
	for depth := 0; t != nil && depth < 8; depth++ {
		switch c := types.Unalias(t).(type) {
		case *types.Pointer:
			t = c.Elem()
			continue
		case *types.Slice:
			t = c.Elem()
			continue
		case *types.Array:
			t = c.Elem()
			continue
		case *types.Chan:
			t = c.Elem()
			continue
		case *types.Map:
			u.told(c.Key(), pos, how)
			t = c.Elem()
			continue
		case *types.Named:
			tn := c.Origin().Obj()
			if tn.Pkg() == nil || u.e.told[toldType{tn, how}] || !u.e.rs.workspace(tn.Pkg().Path()) {
				return
			}
			u.e.told[toldType{tn, how}] = true
			switch in := c.Underlying().(type) {
			case *types.Struct:
				u.e.implicit(u.file, u.from, tn, pos, graph.RelMayUse, how)
			case *types.Slice, *types.Map, *types.Array, *types.Pointer:
				t = in
				continue
			}
		}
		return
	}
}

// toldType is a type and how its fields may be used (graph.MayReflect, graph.MayLayout).
type toldType struct {
	name *types.TypeName
	how  string
}

// ---- declarations ----

// counted records what a constant's place in its group gives the ones after it: its expression, to
// each that has none and repeats it, and a value that counts from the place (iota), to the next one
// that does, whose own uses say the rest.
func (e *emitter) counted(file int, d *ast.GenDecl) {
	type place struct {
		name  *ast.Ident // the first a use can be told of, nil for a blank one
		iota  bool       // its value counts from its place
		given int        // the spec whose expression it has
	}
	places := make([]place, len(d.Specs))
	given, counts := 0, false
	for i, spec := range d.Specs {
		s, ok := spec.(*ast.ValueSpec)
		if !ok {
			return
		}
		if len(s.Values) > 0 {
			given, counts = i, false
			for _, v := range s.Values {
				ast.Inspect(v, func(n ast.Node) bool {
					if id, ok := n.(*ast.Ident); ok && e.cp.info.Uses[id] == universeIota {
						counts = true
					}
					return !counts
				})
			}
		}
		places[i] = place{iota: counts, given: given}
		for _, n := range s.Names {
			if n.Name != "_" {
				places[i].name = n
				break
			}
		}
	}
	use := func(i, by int, how string) {
		from := e.defSymbol(places[by].name)
		for _, n := range d.Specs[i].(*ast.ValueSpec).Names {
			if n.Name != "_" {
				e.implicit(file, from, e.cp.info.Defs[n], places[by].name.Pos(), graph.RelRead, how)
			}
		}
	}
	next := -1 // the nearest named one after i whose value counts from its place
	for i := len(places) - 1; i >= 0; i-- {
		if next >= 0 {
			use(i, next, graph.UseCounted)
		}
		if places[i].name == nil {
			continue
		}
		if places[i].iota {
			next = i
		} else if places[i].given != i {
			use(places[i].given, i, graph.UseRepeated)
		}
	}
}

var universeIota = types.Universe.Lookup("iota")

// tagged records a field's struct tag: what reads types at run time goes by it.
func (e *emitter) tagged(file int, id *ast.Ident, f *ast.Field) {
	if f.Tag != nil {
		e.implicit(file, "", e.cp.info.Defs[id], f.Tag.Pos(), graph.RelMayUse, graph.MayTag)
	}
}

// example records what an example function is of, which its name says: ExampleLogger_Check is
// Logger.Check's. go vet, which go test runs, refuses one of nothing, so it is a use like any other,
// at its part of the name.
func (e *emitter) example(file int, d *ast.FuncDecl) {
	name, ok := strings.CutPrefix(d.Name.Name, "Example")
	if !ok || d.Recv != nil || name == "" {
		return
	}
	pkg := e.cp.types
	if of, ok := strings.CutSuffix(pkg.Path(), "_test"); ok {
		for _, p := range pkg.Imports() {
			if p.Path() == of {
				pkg = p
			}
		}
	}
	first, rest, _ := strings.Cut(name, "_")
	obj := pkg.Scope().Lookup(first)
	if obj == nil || !obj.Exported() {
		return
	}
	from, at := e.defSymbol(d.Name), d.Name.Pos()+token.Pos(len("Example"))
	use := func(o types.Object, name string) {
		if s, ok := e.rs.symbolOf(o); ok {
			e.frag.Refs = append(e.frag.Refs, graph.Ref{From: from, To: s.String(), Rel: graph.RelReference, File: file, Span: e.span(at, at+token.Pos(len(name)))})
		}
	}
	use(obj, first)
	member, _, _ := strings.Cut(rest, "_")
	if m, _, _ := types.LookupFieldOrMethod(obj.Type(), true, pkg, member); m != nil && m.Exported() {
		at += token.Pos(len(first) + 1)
		use(m, member)
	}
}

// inAssembly reports whether an assembly file of the package names obj, a declaration of a type's
// (parent) or the package's: ·F, or as go_asm.h spells a constant, a type's size and a field.
func (e *emitter) inAssembly(obj types.Object, parent string) bool {
	if len(e.cp.asm) == 0 {
		return false
	}
	switch o := obj.(type) {
	case *types.Const:
		return e.cp.asm["const_"+o.Name()]
	case *types.TypeName:
		return e.cp.asm[o.Name()+"__size"]
	case *types.Var:
		if o.IsField() {
			_, of, _ := strings.Cut(strings.TrimSuffix(parent, "#"), "`/")
			return e.cp.asm[of+"_"+o.Name()]
		}
	}
	return parent == "" && e.cp.asm[obj.Name()]
}

// asmWord is a word of an assembly file: a name after its package's middle dot, or go_asm.h's.
var asmWord = regexp.MustCompile(`[\pL_][\pL\pN_]*`)

// asmFiles are p's assembly files, those of other machines among them.
func asmFiles(p *packages.Package) []string {
	var out []string
	for _, f := range slices.Concat(p.OtherFiles, p.IgnoredFiles) {
		if strings.HasSuffix(f, ".s") {
			out = append(out, f)
		}
	}
	return out
}

// linkTarget is the other name a go:linkname line gives a function or a variable: a package's path,
// and its declaration there, a type's method perhaps.
var linkTarget = regexp.MustCompile(`^(//go:linkname\s+(\S+)\s+(\S*?[^/.]*)\.(?:\(?\*?([\pL_][\pL\pN_]*)\)?\.)?)([\pL_][\pL\pN_]*)\s*$`)

// linknames makes each go:linkname line of f that names a declaration of another package a use of
// it: no compiler checks the name, and a program that links without it is refused only then.
func (e *emitter) linknames(file int, f *ast.File) {
	if e.cp.types == nil {
		return
	}
	for _, g := range f.Comments {
		for _, c := range g.List {
			m := linkTarget.FindStringSubmatch(c.Text)
			if m == nil {
				continue
			}
			to, ok := e.rs.packageAt(m[3])
			local := e.cp.types.Scope().Lookup(m[2])
			if !ok || local == nil || m[3] == e.cp.types.Path() {
				continue
			}
			kind := graph.Method
			if _, isVar := local.(*types.Var); isVar {
				kind = graph.Term
			}
			if m[4] != "" {
				to = to.Child(graph.Descriptor{Kind: graph.Type, Name: m[4]})
			}
			from := ""
			if s, ok := e.rs.symbolOf(local); ok {
				from = s.String()
			}
			at := c.Pos() + token.Pos(len(m[1]))
			e.frag.Refs = append(e.frag.Refs, graph.Ref{From: from, To: to.Child(graph.Descriptor{Kind: kind, Name: m[5]}).String(),
				Rel: graph.RelReference, File: file, Span: e.span(at, at+token.Pos(len(m[5])))})
		}
	}
}

// packageAt is the symbol of the package at an import path, one the checked package does not import
// among them: then of the nearest listed module whose path begins it. False where none does.
func (rs *runState) packageAt(path string) (graph.Symbol, bool) {
	if rs.byPath[path] != nil || isStd(path) {
		return rs.modulePrefix(types.NewPackage(path, "")), true
	}
	best := ""
	var of graph.Symbol
	for p, pkg := range rs.byPath {
		if m := pkg.Module; m != nil && len(m.Path) > len(best) && strings.HasPrefix(path, m.Path+"/") {
			best, of = m.Path, rs.modulePrefix(types.NewPackage(p, ""))
		}
	}
	of.Descriptors = []graph.Descriptor{{Kind: graph.Namespace, Name: path}}
	return of, best != ""
}

// entered records a function something outside the program's code calls: the runtime (main, init),
// go test, or, by a directive above it, the linker or C.
func (e *emitter) entered(file int, d *ast.FuncDecl, test bool) {
	how := ""
	switch {
	case d.Recv != nil:
	case d.Name.Name == "init", d.Name.Name == "main" && e.cp.types.Name() == "main", test:
		how = graph.MayEnter
	}
	if d.Doc != nil {
		for _, c := range d.Doc.List {
			if strings.HasPrefix(c.Text, "//go:linkname ") || strings.HasPrefix(c.Text, "//export ") || strings.HasPrefix(c.Text, "//go:wasmexport ") {
				how = graph.MayLink
			}
		}
	}
	if how != "" {
		e.implicit(file, "", e.cp.info.Defs[d.Name], d.Name.Pos(), graph.RelMayUse, how)
	}
}
