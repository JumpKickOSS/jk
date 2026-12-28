package gograph

import (
	"go/types"
	"slices"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// Which types satisfy which interfaces, and so which methods a call through an interface may run.
//
// It is decided from summaries, not from go/types' objects: a type and an interface that checks
// for it at run time need not import one another, be of one module, or be built for one platform,
// and two packages may see different objects of one shared dependency. A summary holds a method's
// signature as a term (writeTerm): equal text for identical types, a type parameter a variable. A
// generic interface is satisfied when some instance of it is, whether the program names that
// instance or a generic function makes it (any(v).(Copier[T])): the terms unify. A generic type's
// parameters are variables likewise.
//
// So an edge says that a value of the type may be called through the interface, never that the
// program does it: a method with one is not proven unused.

// summary is what a package's types and interfaces offer one another: the methods of each named
// type's pointer method set, and the interfaces that ask for methods.
//
// A summary is kept from pass to pass, and a name read from export data is a piece of that file's
// whole text: each kept here is a copy, or one name would hold megabytes.
type summary struct {
	pkg    string
	types  []typeSum
	ifaces []ifaceSum
}

type typeSum struct {
	sym string
	// self and under are the type's own term and its underlying type's, for an interface that names
	// the types it takes (~int | ~string).
	self, under string
	file        string // workspace-relative path (fragment file indices move when canonicalized)
	span        graph.Span
	methods     map[string]methodSum // by methodKey
}

type methodSum struct {
	sig, sym string
	// ours: a workspace declares it, so an overrides edge starts at it; at its own name, or, for a
	// method the type gains by embedding another package's type, at the type's name, whose
	// embedding makes it satisfy the interface.
	ours bool
	file string
	span graph.Span
	// via are the embedded fields the type gains it through, outermost first.
	via []string
}

type ifaceSum struct {
	sym     string
	pkg     string
	methods []ifaceMethod
	// sets are the type sets the interface names besides its methods: a type is in every one, by
	// one of its alternatives ("~" and an underlying type's term, "=" and a type's).
	sets [][]string
	// file and span are where a package of the member declares it.
	file string
	span graph.Span
}

type ifaceMethod struct{ name, sig, sym string }

// methodKey names a method as identity does: an unexported one with its package.
func methodKey(f *types.Func) string {
	if f.Exported() || f.Pkg() == nil {
		return strings.Clone(f.Name())
	}
	return f.Pkg().Path() + "." + f.Name()
}

// ---- terms ----

// termWriter writes types as terms: an atom, or "(op term …)". Aliases are resolved and names
// qualified by package path, so identical types have equal terms; a type parameter is "$n",
// numbered as the writer meets it, so the methods written with one writer share theirs.
type termWriter struct {
	b    strings.Builder
	vars map[*types.TypeParam]int
	// seen are the interfaces being written: one that names itself in a method ends there.
	seen []*types.Interface
}

// text is what was written since the last call.
func (w *termWriter) text() string {
	s := w.b.String()
	w.b.Reset()
	return s
}

func (w *termWriter) sig(f *types.Func) string {
	sig, ok := f.Type().(*types.Signature)
	if !ok {
		return ""
	}
	w.signature(sig)
	return w.text()
}

func (w *termWriter) term(t types.Type) string {
	w.write(t)
	return w.text()
}

func (w *termWriter) signature(sig *types.Signature) {
	op := "(func"
	if sig.Variadic() {
		op = "(func..."
	}
	w.b.WriteString(op + " (in")
	for i := range sig.Params().Len() {
		w.b.WriteByte(' ')
		w.write(sig.Params().At(i).Type())
	}
	w.b.WriteString(") (out")
	for i := range sig.Results().Len() {
		w.b.WriteByte(' ')
		w.write(sig.Results().At(i).Type())
	}
	w.b.WriteString("))")
}

func (w *termWriter) op(op string, args ...types.Type) {
	w.b.WriteByte('(')
	w.b.WriteString(op)
	for _, a := range args {
		w.b.WriteByte(' ')
		w.write(a)
	}
	w.b.WriteByte(')')
}

func (w *termWriter) write(t types.Type) {
	switch t := types.Unalias(t).(type) {
	case *types.Basic:
		w.b.WriteString(basicName(t))
	case *types.Pointer:
		w.op("*", t.Elem())
	case *types.Slice:
		w.op("[]", t.Elem())
	case *types.Array:
		w.op("["+strconv.FormatInt(t.Len(), 10)+"]", t.Elem())
	case *types.Map:
		w.op("map", t.Key(), t.Elem())
	case *types.Chan:
		w.op("chan"+strconv.Itoa(int(t.Dir())), t.Elem())
	case *types.Signature:
		w.signature(t)
	case *types.Named:
		name := t.Obj().Name()
		if p := t.Obj().Pkg(); p != nil {
			name = p.Path() + "." + name
		}
		if args := t.TypeArgs(); args.Len() > 0 {
			w.op(name, slices.Collect(args.Types())...)
			return
		}
		w.b.WriteString(name)
	case *types.TypeParam:
		n, ok := w.vars[t]
		if !ok {
			if w.vars == nil {
				w.vars = map[*types.TypeParam]int{}
			}
			n = len(w.vars)
			w.vars[t] = n
		}
		w.b.WriteString("$" + strconv.Itoa(n))
	case *types.Struct:
		w.b.WriteString("(struct")
		for i := range t.NumFields() {
			f := t.Field(i)
			name := f.Name()
			if !f.Exported() && f.Pkg() != nil {
				name = f.Pkg().Path() + "." + name
			}
			if f.Embedded() {
				name = "+" + name
			}
			w.b.WriteString(" " + name + " ")
			w.write(f.Type())
			w.b.WriteString(" " + strconv.Quote(t.Tag(i)))
		}
		w.b.WriteByte(')')
	case *types.Interface:
		if slices.Contains(w.seen, t) || len(w.seen) > 8 {
			w.b.WriteString("interface…")
			return
		}
		w.seen = append(w.seen, t)
		w.b.WriteString("(interface")
		for i := range t.NumMethods() {
			m := t.Method(i)
			w.b.WriteString(" " + methodKey(m) + " ")
			w.signature(m.Type().(*types.Signature))
		}
		w.b.WriteByte(')')
		w.seen = w.seen[:len(w.seen)-1]
	default:
		w.b.WriteString(strconv.Quote(t.String()))
	}
}

// basicName is a basic type's one name: byte and rune are uint8's and int32's others.
func basicName(t *types.Basic) string {
	switch t.Kind() {
	case types.Uint8:
		return "uint8"
	case types.Int32:
		return "int32"
	case types.UnsafePointer:
		return "unsafe.Pointer"
	}
	return t.Name()
}

// term is a term read back, for unification: a variable (v >= 0), or op and its arguments.
type term struct {
	op   string
	args []*term
	v    int
}

// generic reports whether a term holds a variable.
func generic(text string) bool {
	return strings.HasPrefix(text, "$") || strings.Contains(text, " $")
}

// readTerm reads the term at the start of text, its variables numbered from base, and what follows.
func readTerm(text string, base int) (*term, string) {
	text = strings.TrimLeft(text, " ")
	if rest, ok := strings.CutPrefix(text, "("); ok {
		i := strings.IndexAny(rest, " )")
		if i < 0 {
			return &term{op: rest, v: -1}, ""
		}
		t := &term{op: rest[:i], v: -1}
		rest = rest[i:]
		for {
			rest = strings.TrimLeft(rest, " ")
			if rest == "" {
				return t, ""
			}
			if rest[0] == ')' {
				return t, rest[1:]
			}
			var a *term
			a, rest = readTerm(rest, base)
			t.args = append(t.args, a)
		}
	}
	if strings.HasPrefix(text, `"`) {
		if q, err := strconv.QuotedPrefix(text); err == nil {
			return &term{op: q, v: -1}, text[len(q):]
		}
	}
	i := strings.IndexAny(text, " )")
	if i < 0 {
		i = len(text)
	}
	if v, ok := strings.CutPrefix(text[:i], "$"); ok {
		if n, err := strconv.Atoi(v); err == nil {
			return &term{v: base + n}, text[i:]
		}
	}
	return &term{op: text[:i], v: -1}, text[max(i, min(1, len(text))):]
}

// binding is what unification has found variables to stand for.
type binding map[int]*term

func (b binding) resolve(t *term) *term {
	for t.v >= 0 && b[t.v] != nil {
		t = b[t.v]
	}
	return t
}

func (b binding) unify(x, y *term) bool {
	x, y = b.resolve(x), b.resolve(y)
	switch {
	case x.v >= 0 && x.v == y.v:
		return true
	case x.v >= 0:
		return b.bind(x.v, y)
	case y.v >= 0:
		return b.bind(y.v, x)
	case x.op != y.op || len(x.args) != len(y.args):
		return false
	}
	for i := range x.args {
		if !b.unify(x.args[i], y.args[i]) {
			return false
		}
	}
	return true
}

func (b binding) bind(v int, t *term) bool {
	if b.holds(t, v) {
		return false // no type is a part of itself
	}
	b[v] = t
	return true
}

func (b binding) holds(t *term, v int) bool {
	t = b.resolve(t)
	return t.v == v && v >= 0 || slices.ContainsFunc(t.args, func(a *term) bool { return b.holds(a, v) })
}

// ifaceVars is where an interface's variables are numbered from, after any type's.
const ifaceVars = 1 << 16

// satisfies reports whether a value of ts's type, or a pointer to one, may satisfy it: some
// instance of the two when either is generic.
func (ts *typeSum) satisfies(it *ifaceSum) bool {
	var b binding
	for _, im := range it.methods {
		m, ok := ts.methods[im.name]
		if !ok {
			return false
		}
		if !generic(m.sig) && !generic(im.sig) {
			if m.sig != im.sig {
				return false
			}
			continue
		}
		if b == nil {
			b = binding{}
		}
		x, _ := readTerm(m.sig, 0)
		y, _ := readTerm(im.sig, ifaceVars)
		if !b.unify(x, y) {
			return false
		}
	}
	for _, set := range it.sets {
		if !slices.ContainsFunc(set, func(alt string) bool {
			return generic(alt[1:]) || generic(ts.under) || alt == "~"+ts.under || alt == "="+ts.self || alt == "=(* "+ts.self+")"
		}) {
			return false
		}
	}
	return true
}

// ---- summaries ----

// ifaceSumOf is interface iface's summary, sym its symbol; false when it asks for no method.
func ifaceSumOf(rs *runState, pkg *types.Package, sym string, iface *types.Interface) (ifaceSum, bool) {
	is := ifaceSum{sym: sym}
	if pkg != nil {
		is.pkg = strings.Clone(pkg.Path())
	}
	w := &termWriter{}
	for i := range iface.NumMethods() {
		im := iface.Method(i)
		ms, ok := rs.symbolOf(im)
		if !ok {
			return is, false
		}
		is.methods = append(is.methods, ifaceMethod{name: methodKey(im), sig: w.sig(im), sym: ms.String()})
	}
	if !iface.IsMethodSet() {
		is.sets = typeSets(w, iface, 0)
	}
	return is, len(is.methods) > 0
}

// typeSets are the unions iface and what it embeds name.
func typeSets(w *termWriter, iface *types.Interface, depth int) [][]string {
	var out [][]string
	for e := range iface.EmbeddedTypes() {
		var set []string
		switch t := types.Unalias(e).(type) {
		case *types.Union:
			for u := range t.Terms() {
				if types.IsInterface(u.Type()) {
					set = nil // an interface among the alternatives: any type may be in it
					break
				}
				set = append(set, setTerm(w, u.Type(), u.Tilde()))
			}
		default:
			if in, ok := t.Underlying().(*types.Interface); ok {
				if depth < 16 {
					out = append(out, typeSets(w, in, depth+1)...)
				}
				continue
			}
			set = []string{setTerm(w, t, false)}
		}
		if len(set) > 0 {
			out = append(out, set)
		}
	}
	return out
}

func setTerm(w *termWriter, t types.Type, tilde bool) string {
	if tilde {
		return "~" + underTerm(w, t)
	}
	return "=" + w.term(t)
}

// underTerm is the term of t's underlying type; every struct has one, for the size of theirs.
func underTerm(w *termWriter, t types.Type) string {
	if _, ok := t.Underlying().(*types.Struct); ok {
		return "struct"
	}
	return w.term(t.Underlying())
}

// scopeInterfaces are the interfaces asking for methods that pkg declares, exported ones alone
// when exported.
func scopeInterfaces(rs *runState, pkg *types.Package, exported bool) []ifaceSum {
	var out []ifaceSum
	scope := pkg.Scope()
	for _, name := range scope.Names() {
		tn, ok := scope.Lookup(name).(*types.TypeName)
		if !ok || tn.IsAlias() || exported && !tn.Exported() {
			continue
		}
		iface, ok := tn.Type().Underlying().(*types.Interface)
		if !ok || iface.NumMethods() == 0 {
			continue
		}
		sym, ok := rs.symbolOf(tn)
		if !ok {
			continue
		}
		if is, ok := ifaceSumOf(rs, pkg, sym.String(), iface); ok {
			out = append(out, is)
		}
	}
	return out
}

// errorInterface is the summary of the universe's error, of no package.
func errorInterface() ifaceSum {
	is, _ := ifaceSumOf(&runState{}, nil, errorSymbol.String(), types.Universe.Lookup("error").Type().Underlying().(*types.Interface))
	return is
}

// summarize is the package's summary; with imports, the interfaces of the packages it imports from
// outside the workspace too (a platform pass's, whose dependencies nothing else reads).
func (e *emitter) summarize(imports bool) *summary {
	pkg := e.cp.types
	if pkg == nil {
		return nil
	}
	s := &summary{pkg: pkg.Path(), ifaces: scopeInterfaces(e.rs, pkg, false)}
	for _, l := range e.lits {
		if is, ok := ifaceSumOf(e.rs, pkg, l.sym, l.iface); ok {
			s.ifaces = append(s.ifaces, is)
		}
	}
	placed := map[string]graph.Decl{}
	for _, d := range e.frag.Decls {
		if d.Kind == graph.KindInterface {
			placed[d.Symbol] = d
		}
	}
	for i, it := range s.ifaces {
		if d, ok := placed[it.sym]; ok {
			s.ifaces[i].file, s.ifaces[i].span = e.cp.paths[d.File], d.Span
		}
	}
	if imports {
		for _, imp := range pkg.Imports() {
			if !e.rs.workspace(imp.Path()) {
				s.ifaces = append(s.ifaces, scopeInterfaces(e.rs, imp, true)...)
			}
		}
	}
	s.types = typesOf(e.rs, pkg, func(o types.Object) (string, graph.Span, bool) {
		sp, ok := e.declAt[o]
		if !ok {
			return "", graph.Span{}, false
		}
		return e.cp.paths[e.fileAt[o]], sp, true
	})
	return s
}

// typesOf are the summaries of the types pkg declares at its top, where at tells the place of its
// declarations.
func typesOf(rs *runState, pkg *types.Package, at func(types.Object) (file string, sp graph.Span, declared bool)) []typeSum {
	var out []typeSum
	scope := pkg.Scope()
	for _, name := range scope.Names() {
		tn, ok := scope.Lookup(name).(*types.TypeName)
		if !ok || tn.IsAlias() {
			continue
		}
		file, sp, declared := at(tn)
		if !declared {
			continue
		}
		named, _ := tn.Type().(*types.Named)
		if named == nil || types.IsInterface(named) {
			continue
		}
		tsym, ok := rs.symbolOf(tn)
		if !ok {
			continue
		}
		named = instance(named)
		w := &termWriter{}
		ts := typeSum{sym: tsym.String(), file: file, span: sp, methods: map[string]methodSum{}}
		ms := types.NewMethodSet(types.NewPointer(named))
		for i := range ms.Len() {
			sel := ms.At(i)
			f, ok := sel.Obj().(*types.Func)
			if !ok {
				continue
			}
			msym, ok := rs.symbolOf(f)
			if !ok {
				continue
			}
			m := methodSum{sig: w.sig(f), sym: msym.String()}
			if mf, msp, ok := at(f.Origin()); ok {
				m.ours, m.file, m.span = true, mf, msp
			} else if f.Pkg() != nil && f.Pkg() != pkg && rs.workspace(f.Pkg().Path()) {
				m.ours, m.file, m.span = true, file, sp
			}
			for _, fld := range through(sel.Recv(), sel.Index()) {
				if fs, ok := rs.symbolOf(fld); ok {
					m.via = append(m.via, fs.String())
				}
			}
			ts.methods[methodKey(f)] = m
		}
		if len(ts.methods) > 0 {
			ts.self, ts.under = w.term(named), underTerm(w, named)
			out = append(out, ts)
		}
	}
	return out
}

// instance is named as its own declaration sees it: a generic type with its parameters as its
// arguments, which has a method set, where the bare one has none.
func instance(named *types.Named) *types.Named {
	tps := named.TypeParams()
	if tps.Len() == 0 {
		return named
	}
	args := make([]types.Type, tps.Len())
	for i := range args {
		args[i] = tps.At(i)
	}
	inst, err := types.Instantiate(nil, named, args, false)
	if n, ok := inst.(*types.Named); err == nil && ok {
		return n
	}
	return named
}

// ---- relations ----

// crossRef is an edge relate found, on the file at path.
type crossRef struct {
	ref  graph.Ref
	path string
}

// relate is the implements, overrides and satisfies edges from the types of the summaries to the interfaces
// they may satisfy, each once, in one order. together reports whether code of two packages may be
// in one program (nil: any two).
func relate(sums []*summary, ifaces []ifaceSum, together func(typ, iface string) bool) []crossRef {
	// By an interface's first method, the first summary of an interface alone.
	byFirst := map[string][]int{}
	known := map[string]bool{}
	for i, it := range ifaces {
		k := it.sym
		for _, m := range it.methods {
			k += "\x00" + m.name + m.sig
		}
		if !known[k] {
			known[k] = true
			byFirst[it.methods[0].name] = append(byFirst[it.methods[0].name], i)
		}
	}
	var out []crossRef
	seen := map[crossRef]bool{}
	add := func(x crossRef) {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	for _, s := range sums {
		for _, ts := range s.types {
			names := make([]string, 0, len(ts.methods))
			for n := range ts.methods {
				names = append(names, n)
			}
			slices.Sort(names)
			for _, first := range names {
				for _, i := range byFirst[first] {
					it := &ifaces[i]
					if together != nil && !together(s.pkg, it.pkg) || !ts.satisfies(it) {
						continue
					}
					add(crossRef{graph.Ref{From: ts.sym, To: it.sym, Rel: graph.RelImplements, Span: ts.span}, ts.file})
					for _, im := range it.methods {
						m := ts.methods[im.name]
						if m.ours {
							add(crossRef{graph.Ref{From: m.sym, To: im.sym, Rel: graph.RelOverrides, Span: m.span}, m.file})
						}
						for _, f := range m.via { // without the field the type does not satisfy it
							add(crossRef{graph.Ref{From: f, To: it.sym, Rel: graph.RelSatisfies, Span: ts.span}, ts.file})
						}
					}
				}
			}
		}
	}
	return out
}
