package gograph

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/tools/go/packages"

	"jumpkick.build/jk/internal/graph"
)

// Interfaces declared below a package's scope: a literal (in a type assertion, a parameter, a
// constraint, a field) and a type a function declares. A method is called through one as through
// any other, so each is a symbol with its methods, where one that asks for none is left out.

// ifaceLit is one such interface of a file, named from the syntax alone.
type ifaceLit struct {
	lit *ast.InterfaceType
	// name is the identifier a function declares it with, nil for a literal.
	name *ast.Ident
	node ast.Node // the whole declaration
	// below is its symbol's descriptors after the package's.
	below []graph.Descriptor
	// params are the type parameters in scope where it is written.
	params []string
}

// methodNames are the methods it writes itself (one it embeds is its own interface's).
func (l ifaceLit) methodNames() []*ast.Ident {
	var out []*ast.Ident
	for _, m := range l.lit.Methods.List {
		out = append(out, m.Names...)
	}
	return out
}

// literalsOf are f's, in source order; base is f's file name, which names those in no declaration
// that is a symbol (func init, var _).
func literalsOf(f *ast.File, base string) []ifaceLit {
	var out []ifaceLit
	taken := map[string]int{}
	walk := func(n ast.Node, owner []graph.Descriptor, params []string, skip *ast.InterfaceType) {
		if n == nil {
			return
		}
		prefix := ""
		if len(owner) == 0 {
			prefix = base + " "
		}
		add := func(l ifaceLit, name string) {
			if len(l.methodNames()) == 0 {
				return
			}
			name = prefix + name
			k := fmt.Sprint(owner, name)
			if taken[k]++; taken[k] > 1 {
				name += strconv.Itoa(taken[k])
			}
			l.below, l.params = append(slices.Clone(owner), graph.Descriptor{Kind: graph.Type, Name: name}), params
			out = append(out, l)
		}
		named := map[*ast.InterfaceType]bool{skip: true}
		ast.Inspect(n, func(n ast.Node) bool {
			switch t := n.(type) {
			case *ast.TypeSpec:
				if it, ok := t.Type.(*ast.InterfaceType); ok {
					named[it] = true
					add(ifaceLit{lit: it, name: t.Name, node: t}, t.Name.Name)
				}
			case *ast.InterfaceType:
				if !named[t] {
					add(ifaceLit{lit: t, node: t}, "interface")
				}
			}
			return true
		})
	}
	names := func(fl *ast.FieldList) []string {
		var out []string
		if fl != nil {
			for _, p := range fl.List {
				for _, n := range p.Names {
					out = append(out, n.Name)
				}
			}
		}
		return out
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			params := names(d.Type.TypeParams)
			var owner []graph.Descriptor
			if d.Recv != nil && len(d.Recv.List) > 0 {
				x := d.Recv.List[0].Type
				if id := embeddedIdent(x); id != nil {
					owner = append(owner, graph.Descriptor{Kind: graph.Type, Name: id.Name})
				}
				ast.Inspect(x, func(n ast.Node) bool {
					if id, ok := n.(*ast.Ident); ok && (len(owner) == 0 || id.Name != owner[0].Name) {
						params = append(params, id.Name)
					}
					return true
				})
			}
			if d.Name.Name == "_" || d.Name.Name == "init" && d.Recv == nil {
				owner = nil
			} else {
				owner = append(owner, graph.Descriptor{Kind: graph.Method, Name: d.Name.Name})
			}
			walk(d.Type, owner, params, nil)
			if d.Body != nil {
				walk(d.Body, owner, params, nil)
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					owner, params := []graph.Descriptor{{Kind: graph.Type, Name: s.Name.Name}}, names(s.TypeParams)
					if s.TypeParams != nil {
						walk(s.TypeParams, owner, params, nil)
					}
					if st, ok := s.Type.(*ast.StructType); ok {
						for _, fld := range st.Fields.List {
							o := owner
							if len(fld.Names) > 0 {
								o = append(slices.Clone(owner), graph.Descriptor{Kind: graph.Term, Name: fld.Names[0].Name})
							}
							walk(fld.Type, o, params, nil)
						}
						continue
					}
					self, _ := s.Type.(*ast.InterfaceType)
					walk(s.Type, owner, params, self)
				case *ast.ValueSpec:
					var owner []graph.Descriptor
					for _, n := range s.Names {
						if n.Name != "_" {
							owner = []graph.Descriptor{{Kind: graph.Term, Name: n.Name}}
							break
						}
					}
					if s.Type != nil {
						walk(s.Type, owner, nil, nil)
					}
					for _, v := range s.Values {
						walk(v, owner, nil, nil)
					}
				}
			}
		}
	}
	return out
}

// under is the symbol of the declaration below pkg (its symbol) at ds.
func under(pkg graph.Symbol, ds []graph.Descriptor) graph.Symbol {
	for _, d := range ds {
		pkg = pkg.Child(d)
	}
	return pkg
}

// litType is one of the checked package's: its symbol and its type.
type litType struct {
	sym   string
	iface *types.Interface
}

// literals declares the interfaces of file f that are below the package's scope.
func (e *emitter) literals(file int, f *ast.File) {
	if e.cp.types == nil {
		return
	}
	pkg := e.rs.modulePrefix(e.cp.types)
	if e.rs.lits == nil {
		e.rs.lits = map[types.Object]graph.Symbol{}
	}
	for _, l := range literalsOf(f, filepath.Base(e.cp.paths[file])) {
		var iface *types.Interface
		sym := under(pkg, l.below)
		for _, id := range l.methodNames() {
			fn, ok := e.cp.info.Defs[id].(*types.Func)
			if !ok || fn.Signature().Recv() == nil {
				continue
			}
			e.rs.lits[fn] = sym.Child(graph.Descriptor{Kind: graph.Method, Name: id.Name})
			if it, ok := fn.Signature().Recv().Type().Underlying().(*types.Interface); ok {
				iface = it
			}
		}
		if iface == nil {
			continue // the checker did not read it
		}
		s := sym.String()
		e.lits = append(e.lits, litType{s, iface})
		d := graph.Decl{Symbol: s, Kind: graph.KindInterface, Subkind: "interface-literal", Name: l.below[len(l.below)-1].Name,
			Visibility: graph.VisPackage, File: file, Extent: e.span(l.node.Pos(), l.node.End()),
			Span:      e.span(l.lit.Interface, l.lit.Interface+token.Pos(len("interface"))),
			Signature: clip(types.TypeString(iface, e.qualifier()))}
		if l.name != nil {
			d.Subkind, d.Span = "interface", e.identSpan(l.name)
			if obj := e.cp.info.Defs[l.name]; obj != nil {
				e.rs.lits[obj] = sym
			}
		}
		if len(l.below) > 1 {
			d.Parent = under(pkg, l.below[:len(l.below)-1]).String()
		}
		e.frag.Decls = append(e.frag.Decls, d)
		for _, m := range l.lit.Methods.List {
			for _, n := range m.Names {
				e.addDecl(file, n, m, graph.KindMethod, "interface-method", s, m.Doc)
			}
		}
	}
}

// litSymbol is the symbol of an interface declared below its package's scope, or of a method of
// one. Another package's object names no declaration: it is found by where it is written, in the
// workspace's own sources ([runState.written]).
func (rs *runState) litSymbol(o types.Object) (graph.Symbol, bool) {
	if s, ok := rs.lits[o]; ok {
		return s, true
	}
	return rs.written(o)
}

// written is the symbol of the declaration at the place of o, an object export data gave: a member
// of a type keeps the place it is written at, whatever type the reader says it is of.
func (rs *runState) written(o types.Object) (graph.Symbol, bool) {
	if rs.rd == nil || !o.Pos().IsValid() || o.Pkg() == nil || !rs.workspace(o.Pkg().Path()) {
		return graph.Symbol{}, false
	}
	p := rs.fset.Position(o.Pos())
	below, ok := rs.rd.members(p.Filename)[fmt.Sprintf("%d:%s", p.Line, o.Name())]
	return under(rs.modulePrefix(o.Pkg()), below), ok
}

// members are the members the file at path declares in its types and interfaces, those below the
// package's scope and their names too, by "<line>:<name>": their descriptors after the package's.
// Export data tells a line, no column: the first of a line's stands for them.
func (r *reads) members(path string) map[string][]graph.Descriptor {
	r.mu.Lock()
	m := r.written[path]
	if m == nil {
		m = &writtenMembers{}
		r.written[path] = m
	}
	r.mu.Unlock()
	m.once.Do(func() {
		m.at = map[string][]graph.Descriptor{}
		f, _, _ := r.parse(path, true)
		if f == nil {
			return
		}
		note := func(id *ast.Ident, ds []graph.Descriptor) {
			k := fmt.Sprintf("%d:%s", r.fset.Position(id.Pos()).Line, id.Name)
			if _, ok := m.at[k]; !ok {
				m.at[k] = ds
			}
		}
		below := func(owner []graph.Descriptor, kind graph.DescriptorKind, id *ast.Ident) {
			note(id, append(slices.Clone(owner), graph.Descriptor{Kind: kind, Name: id.Name}))
		}
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gd.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok {
					continue
				}
				owner := []graph.Descriptor{{Kind: graph.Type, Name: ts.Name.Name}}
				switch t := ts.Type.(type) {
				case *ast.InterfaceType:
					for _, id := range (ifaceLit{lit: t}).methodNames() {
						below(owner, graph.Method, id)
					}
				case *ast.StructType:
					for _, fld := range t.Fields.List {
						for _, id := range fld.Names {
							below(owner, graph.Term, id)
						}
						if id := embeddedIdent(fld.Type); len(fld.Names) == 0 && id != nil {
							below(owner, graph.Term, id)
						}
					}
				}
			}
		}
		for _, l := range literalsOf(f, filepath.Base(path)) {
			if l.name != nil {
				note(l.name, l.below)
			}
			for _, id := range l.methodNames() {
				below(l.below, graph.Method, id)
			}
		}
	})
	return m.at
}

// writtenMembers are a file's ([reads.members]), found once.
type writtenMembers struct {
	once sync.Once
	at   map[string][]graph.Descriptor
}

// defined reports whether tn, a named struct or interface, may be defined from another type (type
// Cache a.Store) and so share the members that one declares: its own declaration writes neither
// struct nor interface after its name. Read from the source, as export data gives such a type the
// members as if its own; false where the source is not the workspace's.
func (rs *runState) defined(tn *types.TypeName) bool {
	if d, ok := rs.derived[tn]; ok {
		return d
	}
	d := false
	if rs.rd != nil && tn.Pos().IsValid() && tn.Pkg() != nil && rs.workspace(tn.Pkg().Path()) {
		p := rs.fset.Position(tn.Pos())
		if l, ok := rs.rd.line(p.Filename, p.Line); ok {
			_, after, _ := strings.Cut(l, tn.Name())
			d = !ownMembers.MatchString(after)
		}
	}
	if rs.derived == nil {
		rs.derived = map[*types.TypeName]bool{}
	}
	rs.derived[tn] = d
	return d
}

// ownMembers matches the start of a struct or an interface written in place.
var ownMembers = regexp.MustCompile(`\b(struct|interface)\s*\{`)

// line is line n (from 1) of the file at path.
func (r *reads) line(path string, n int) (string, bool) {
	r.mu.Lock()
	ls, ok := r.lines[path]
	r.mu.Unlock()
	if !ok {
		b, err := os.ReadFile(path)
		if err == nil {
			ls = strings.Split(string(b), "\n")
		}
		r.mu.Lock()
		r.lines[path] = ls
		r.mu.Unlock()
	}
	if n < 1 || n > len(ls) {
		return "", false
	}
	return ls[n-1], true
}

// workspace reports whether the package at path is one whose source is worked on: the main
// module's, a workspace's, or one a directory replaces.
func (rs *runState) workspace(path string) bool {
	p := rs.byPath[path]
	if p == nil || p.Module == nil {
		return false
	}
	return p.Module.Main || p.Module.Replace != nil && p.Module.Replace.Version == ""
}

// ---- a dependency's ----

// hiddenInterfaces are the interfaces of dependency p (tp its types) that its export data does not
// tell: those its functions write or declare, and its unexported ones, as far as a type outside can
// satisfy them (errors.Is asks for interface{ Is(error) bool }, grpc's status for one with
// GRPCStatus). They are read from its sources, whose types are matched by name: one the names do
// not tell stands for any.
func hiddenInterfaces(rs *runState, p *packages.Package, tp *types.Package, parse func(path string) *ast.File) []ifaceSum {
	var out []ifaceSum
	base := rs.modulePrefix(tp)
	for _, fn := range p.GoFiles {
		f := parse(fn)
		if f == nil {
			continue
		}
		lits := literalsOf(f, filepath.Base(fn))
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gd.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok && !ts.Name.IsExported() {
					if it, ok := ts.Type.(*ast.InterfaceType); ok {
						l := ifaceLit{lit: it, below: []graph.Descriptor{{Kind: graph.Type, Name: ts.Name.Name}}}
						if ts.TypeParams != nil {
							for _, tpar := range ts.TypeParams.List {
								for _, n := range tpar.Names {
									l.params = append(l.params, n.Name)
								}
							}
						}
						lits = append(lits, l)
					}
				}
			}
		}
		for _, l := range lits {
			if is, ok := syntaxSum(under(base, l.below), l, f, tp); ok {
				out = append(out, is)
			}
		}
	}
	return out
}

// syntaxSum is the summary of an interface read from syntax alone; false when no type outside its
// package can satisfy it or it embeds one whose methods the syntax does not say.
func syntaxSum(sym graph.Symbol, l ifaceLit, f *ast.File, tp *types.Package) (ifaceSum, bool) {
	is := ifaceSum{sym: sym.String(), pkg: strings.Clone(tp.Path())}
	w := &syntaxTerms{file: f, pkg: tp, vars: map[string]int{}}
	for i, p := range l.params {
		w.vars[p] = i
	}
	for _, m := range l.lit.Methods.List {
		if len(m.Names) == 0 {
			// An embedded interface: its methods, where the package's types tell them.
			iface, ok := w.lookupInterface(m.Type)
			if !ok {
				return is, false
			}
			tw := &termWriter{}
			for i := range iface.NumMethods() {
				im := iface.Method(i)
				if !im.Exported() {
					return is, false
				}
				is.methods = append(is.methods, ifaceMethod{name: strings.Clone(im.Name()), sig: tw.sig(im),
					sym: sym.Child(graph.Descriptor{Kind: graph.Method, Name: strings.Clone(im.Name())}).String()})
			}
			continue
		}
		ft, ok := m.Type.(*ast.FuncType)
		if !ok {
			return is, false
		}
		for _, n := range m.Names {
			if !n.IsExported() {
				return is, false
			}
			name := strings.Clone(n.Name)
			is.methods = append(is.methods, ifaceMethod{name: name, sig: w.signature(ft), sym: sym.Child(graph.Descriptor{Kind: graph.Method, Name: name}).String()})
		}
	}
	return is, len(is.methods) > 0
}

// syntaxTerms writes type expressions as termWriter writes types.
type syntaxTerms struct {
	file *ast.File
	pkg  *types.Package
	vars map[string]int
	// any counts the variables written for types the syntax does not tell.
	any int
}

func (w *syntaxTerms) unknown() string {
	w.any++
	return "$" + strconv.Itoa(len(w.vars)+w.any)
}

func (w *syntaxTerms) signature(ft *ast.FuncType) string {
	list := func(fl *ast.FieldList) (string, bool) {
		var b strings.Builder
		variadic := false
		if fl != nil {
			for _, f := range fl.List {
				t := f.Type
				if e, ok := t.(*ast.Ellipsis); ok {
					variadic = true
					t = &ast.ArrayType{Elt: e.Elt}
				}
				for range max(1, len(f.Names)) {
					b.WriteString(" " + w.term(t))
				}
			}
		}
		return b.String(), variadic
	}
	in, variadic := list(ft.Params)
	out, _ := list(ft.Results)
	op := "(func"
	if variadic {
		op = "(func..."
	}
	return op + " (in" + in + ") (out" + out + "))"
}

func (w *syntaxTerms) term(x ast.Expr) string {
	switch t := x.(type) {
	case *ast.ParenExpr:
		return w.term(t.X)
	case *ast.StarExpr:
		return "(* " + w.term(t.X) + ")"
	case *ast.ArrayType:
		if t.Len == nil {
			return "([] " + w.term(t.Elt) + ")"
		}
		if n, ok := t.Len.(*ast.BasicLit); ok {
			return "([" + n.Value + "] " + w.term(t.Elt) + ")"
		}
	case *ast.MapType:
		return "(map " + w.term(t.Key) + " " + w.term(t.Value) + ")"
	case *ast.FuncType:
		return w.signature(t)
	case *ast.InterfaceType:
		if t.Methods.NumFields() == 0 {
			return "(interface)"
		}
	case *ast.StructType:
		if t.Fields.NumFields() == 0 {
			return "(struct)"
		}
	case *ast.Ident:
		if n, ok := w.vars[t.Name]; ok {
			return "$" + strconv.Itoa(n)
		}
		if obj := w.lookup(t); obj != nil {
			return (&termWriter{}).term(obj.Type())
		}
	case *ast.SelectorExpr:
		if obj := w.lookup(t); obj != nil {
			return (&termWriter{}).term(obj.Type())
		}
	case *ast.IndexExpr:
		return w.instance(t.X, t.Index)
	case *ast.IndexListExpr:
		return w.instance(t.X, t.Indices...)
	}
	return w.unknown()
}

func (w *syntaxTerms) instance(x ast.Expr, args ...ast.Expr) string {
	obj := w.lookup(x)
	if obj == nil || obj.IsAlias() || obj.Pkg() == nil {
		return w.unknown()
	}
	s := "(" + obj.Pkg().Path() + "." + obj.Name()
	for _, a := range args {
		s += " " + w.term(a)
	}
	return s + ")"
}

// lookup is the type x names, where the package's export data holds it: its own, a universe type,
// or one of a package it imports; nil otherwise.
func (w *syntaxTerms) lookup(x ast.Expr) *types.TypeName {
	var obj types.Object
	switch t := x.(type) {
	case *ast.Ident:
		if obj = w.pkg.Scope().Lookup(t.Name); obj == nil && !w.declares(t.Name) {
			obj = types.Universe.Lookup(t.Name)
		}
	case *ast.SelectorExpr:
		id, ok := t.X.(*ast.Ident)
		if !ok {
			return nil
		}
		for _, im := range w.file.Imports {
			path, _ := strconv.Unquote(im.Path.Value)
			i := slices.IndexFunc(w.pkg.Imports(), func(p *types.Package) bool { return p.Path() == path })
			if i < 0 {
				continue
			}
			name := w.pkg.Imports()[i].Name()
			if im.Name != nil {
				name = im.Name.Name
			}
			if name == id.Name {
				obj = w.pkg.Imports()[i].Scope().Lookup(t.Sel.Name)
			}
		}
	}
	tn, _ := obj.(*types.TypeName)
	return tn
}

// declares reports whether the file declares name at its top: a type export data left out.
func (w *syntaxTerms) declares(name string) bool {
	return slices.ContainsFunc(w.file.Decls, func(d ast.Decl) bool {
		gd, ok := d.(*ast.GenDecl)
		return ok && slices.ContainsFunc(gd.Specs, func(s ast.Spec) bool {
			ts, ok := s.(*ast.TypeSpec)
			return ok && ts.Name.Name == name
		})
	})
}

func (w *syntaxTerms) lookupInterface(x ast.Expr) (*types.Interface, bool) {
	tn := w.lookup(x)
	if tn == nil {
		return nil, false
	}
	it, ok := tn.Type().Underlying().(*types.Interface)
	return it, ok && it.IsMethodSet()
}
