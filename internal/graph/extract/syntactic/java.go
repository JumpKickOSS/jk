package syntactic

import (
	"slices"
	"strings"

	ts "github.com/odvcencio/gotreesitter"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/ids"
)

// javaLang are java.lang types a simple name most likely means: a use of
// one that the file does not declare or import produces nothing.
var javaLang = map[string]bool{
	"Object": true, "String": true, "Integer": true, "Long": true, "Short": true, "Byte": true,
	"Character": true, "Boolean": true, "Double": true, "Float": true, "Number": true, "Void": true,
	"Math": true, "System": true, "Thread": true, "Runnable": true, "Iterable": true, "Comparable": true,
	"CharSequence": true, "StringBuilder": true, "Class": true, "Enum": true, "Record": true,
	"Exception": true, "RuntimeException": true, "Error": true, "Throwable": true, "Override": true,
	"Deprecated": true, "SuppressWarnings": true, "FunctionalInterface": true, "SafeVarargs": true,
	"IllegalArgumentException": true, "IllegalStateException": true, "NullPointerException": true,
	"UnsupportedOperationException": true, "IndexOutOfBoundsException": true, "InterruptedException": true,
	"AutoCloseable": true, "Cloneable": true, "ClassCastException": true, "ArithmeticException": true,
	"ArrayIndexOutOfBoundsException": true, "CloneNotSupportedException": true, "ReflectiveOperationException": true,
	"ClassNotFoundException": true, "SecurityException": true, "StackOverflowError": true, "OutOfMemoryError": true,
	"AssertionError": true, "Process": true, "ProcessBuilder": true, "Runtime": true, "ThreadLocal": true,
	"StringBuffer": true, "Appendable": true, "Readable": true, "Module": true, "ClassLoader": true,
	"InheritableThreadLocal": true, "StrictMath": true, "ScopedValue": true, "StackWalker": true,
}

var javaModifiers = map[string]bool{
	"public": true, "protected": true, "private": true, "static": true, "final": true, "abstract": true,
	"default": true, "synchronized": true, "native": true, "transient": true, "volatile": true,
	"strictfp": true, "sealed": true, "non-sealed": true,
}

// jtype is a type the file declares, found in the first pass.
type jtype struct {
	sym       graph.Symbol
	qual      string
	name      string
	outer     *jtype
	iface     bool // members are public by default
	enum      bool // constructors are private by default
	nested    map[string]*jtype
	fields    map[string]*jfield
	methods   map[string][]jmethod
	ctors     []jmethod
	superNode *ts.Node
	super     string
	counts    map[string]int
}

type jfield struct {
	sym     string
	typNode *ts.Node
}

type jmethod struct {
	sym     string
	arity   int
	varargs bool
}

type javaWalker struct {
	*base
	pkg        ids.Package
	jpkg       string
	imports    map[string]string // simple name -> qualified
	wildcards  []string
	statics    map[string]string // member -> owner qualified
	staticWild []string
	top        map[string]*jtype
	byQual     map[string]*jtype
	types      map[uint32]*jtype // by name start byte
	members    map[uint32]string // member symbols by name start byte
	cur        *jtype
	from       string
	parent     string
	root       *ts.Node
	// The web frameworks the file imports (once webDone), the route annotations of the type being
	// walked, the file's string constants (nil until asked) and the prefix a router call opened
	// (javaroutes.go).
	webDone    bool
	webs       jWeb
	webCls     *jWebClass
	consts     map[string]*string
	routeScope jRouteScope
	bases      map[string]string // client variables' base URLs (nil until asked, javaclients.go)
}

func newJavaWalker(b *base, o Options, p string) *javaWalker {
	b.scheme = ids.SchemeJava
	return &javaWalker{base: b, pkg: o.javaPackage(p), imports: map[string]string{}, statics: map[string]string{},
		top: map[string]*jtype{}, byQual: map[string]*jtype{}, types: map[uint32]*jtype{}, members: map[uint32]string{}}
}

func isJavaTypeDecl(t string) bool {
	switch t {
	case "class_declaration", "interface_declaration", "enum_declaration", "record_declaration",
		"annotation_type_declaration":
		return true
	}
	return false
}

// dotted is a (scoped) identifier's text without whitespace or comments.
func (j *javaWalker) dotted(n *ts.Node) string {
	switch j.typ(n) {
	case "identifier", "type_identifier":
		return j.text(n)
	case "scoped_identifier", "scoped_type_identifier", "field_access":
		var parts []string
		for i := 0; i < n.ChildCount(); i++ {
			c := n.Child(i)
			if c.IsNamed() && !isComment(j.typ(c)) {
				parts = append(parts, j.dotted(c))
			}
		}
		return strings.Join(parts, ".")
	}
	return ""
}

// lastIdent is the last identifier of a (scoped) name.
func (j *javaWalker) lastIdent(n *ts.Node) *ts.Node {
	switch j.typ(n) {
	case "identifier", "type_identifier":
		return n
	}
	for i := n.ChildCount() - 1; i >= 0; i-- {
		c := n.Child(i)
		if c.IsNamed() && !isComment(j.typ(c)) {
			return j.lastIdent(c)
		}
	}
	return n
}

// recovered is a type whose declaration node a parse error broke up: its
// keyword and name, and the members that follow them inside ERROR nodes.
type recovered struct {
	kind    string
	name    *ts.Node
	members []*ts.Node
	t       *jtype
}

// scan sorts the top of the file into whole nodes and recovered types.
func (j *javaWalker) scan(n *ts.Node, items []*ts.Node, units []*recovered) ([]*ts.Node, []*recovered) {
	pending := ""
	for i := 0; i < n.ChildCount(); i++ {
		c := n.Child(i)
		t := j.typ(c)
		var cur *recovered
		if len(units) > 0 {
			cur = units[len(units)-1]
		}
		switch {
		case !c.IsNamed():
			switch t {
			case "class", "interface", "enum", "record", "@interface":
				pending = t
			}
		case c.IsError():
			items, units = j.scan(c, items, units)
		case t == "identifier" && pending != "":
			units = append(units, &recovered{kind: pending, name: c})
			pending = ""
		case cur != nil && (isJavaMember(t) || isJavaTypeDecl(t)):
			cur.members = append(cur.members, c)
		default:
			pending = ""
			items = append(items, c)
		}
	}
	return items, units
}

func isJavaMember(t string) bool {
	switch t {
	case "field_declaration", "constant_declaration", "method_declaration", "constructor_declaration",
		"compact_constructor_declaration", "annotation_type_element_declaration", "enum_constant",
		"class_body", "interface_body", "enum_body", "enum_body_declarations", "annotation_type_body",
		"static_initializer":
		return true
	}
	return false
}

func (j *javaWalker) run(root *ts.Node) {
	j.root = root
	items, units := j.scan(root, nil, nil)
	for _, it := range items {
		switch j.typ(it) {
		case "package_declaration":
			for _, c := range j.named(it) {
				if name := j.dotted(c); name != "" {
					j.jpkg = name
					if j.typ(c) == "identifier" || j.typ(c) == "scoped_identifier" {
						j.b.Decl(graph.Decl{Symbol: ids.Java(j.pkg, name).String(), Kind: graph.KindModule,
							Subkind: "package", Name: name, Span: span(c), Extent: span(it)})
					}
					break
				}
			}
		case "import_declaration":
			j.importDecl(it)
		}
	}
	j.collectTops(root, items, units)
	j.push(false)
	for _, it := range items {
		j.from, j.parent, j.cur = "", "", nil
		switch t := j.typ(it); {
		case t == "package_declaration", t == "import_declaration", isComment(t):
		case isJavaTypeDecl(t):
			j.typeDecl(it)
		default:
			j.node(it, graph.RelRead)
		}
	}
	for _, u := range units {
		j.recoveredDecl(u)
	}
	j.pop()
}

// collectTops registers the top-level types, whole and recovered, in source
// order. In a file with errors a type that starts indented is taken to be
// nested in the last less indented one: a parse error that closed the outer
// class early leaves its nested types at the top of the tree.
func (j *javaWalker) collectTops(root *ts.Node, items []*ts.Node, units []*recovered) {
	type top struct {
		start uint32
		node  *ts.Node
		unit  *recovered
	}
	var tops []top
	for _, it := range items {
		if isJavaTypeDecl(j.typ(it)) {
			tops = append(tops, top{start: it.StartByte(), node: it})
		}
	}
	for _, u := range units {
		tops = append(tops, top{start: u.name.StartByte(), unit: u})
	}
	slices.SortFunc(tops, func(a, b top) int { return int(a.start) - int(b.start) })
	type open struct {
		indent int
		t      *jtype
	}
	var stack []open
	broken := root.HasError()
	for _, tp := range tops {
		indent := j.lineIndent(tp.start)
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		var outer *jtype
		if broken && len(stack) > 0 {
			outer = stack[len(stack)-1].t
		}
		var t *jtype
		if tp.unit != nil {
			u := tp.unit
			t = j.newType(u.name, outer, u.kind == "interface" || u.kind == "@interface", u.kind == "enum")
			u.t = t
			j.collectNodes(t, u.members)
		} else {
			t = j.collect(tp.node, outer)
		}
		if t != nil {
			stack = append(stack, open{indent: indent, t: t})
		}
	}
}

// recoveredDecl declares a recovered type (with no visibility: its
// modifiers are lost) and its members.
func (j *javaWalker) recoveredDecl(u *recovered) {
	t := u.t
	kind, sub := graph.KindType, "class"
	switch u.kind {
	case "interface":
		kind, sub = graph.KindInterface, "interface"
	case "enum":
		kind, sub = graph.KindEnum, "enum"
	case "record":
		sub = "record"
	case "@interface":
		kind, sub = graph.KindInterface, "annotation"
	}
	end := u.name
	if len(u.members) > 0 {
		end = u.members[len(u.members)-1]
	}
	parent := ""
	if t.outer != nil {
		parent = t.outer.sym.String()
	}
	sym := t.sym.String()
	j.b.Decl(graph.Decl{Symbol: sym, Kind: kind, Subkind: sub, Name: t.name, Span: span(u.name),
		Extent: graph.Span{Start: span(u.name).Start, End: span(end).End}, Parent: parent,
		Signature: u.kind + " " + t.name, Tags: []string{"recovered"}})
	j.from, j.parent, j.cur = sym, sym, t
	j.push(false)
	j.bodyNodes(t, u.members)
	j.pop()
	j.from, j.parent, j.cur = "", "", nil
}

func (j *javaWalker) named(n *ts.Node) []*ts.Node {
	if n == nil {
		return nil
	}
	var out []*ts.Node
	for i := 0; i < n.ChildCount(); i++ {
		if c := n.Child(i); c.IsNamed() && !isComment(j.typ(c)) {
			out = append(out, c)
		}
	}
	return out
}

func (j *javaWalker) importDecl(n *ts.Node) {
	static := j.hasToken(n, "static")
	var name *ts.Node
	wild := false
	for _, c := range j.named(n) {
		switch j.typ(c) {
		case "identifier", "scoped_identifier":
			name = c
		case "asterisk":
			wild = true
		}
	}
	if name == nil {
		return
	}
	full := j.dotted(name)
	last := j.lastIdent(name)
	switch {
	case wild && static:
		j.staticWild = append(j.staticWild, full)
		j.qualified("", full, graph.RelImport, last)
	case wild:
		j.wildcards = append(j.wildcards, full)
		j.qualified("", full, graph.RelImport, last)
	case static:
		if i := strings.LastIndexByte(full, '.'); i > 0 {
			j.statics[full[i+1:]] = full[:i]
			j.member("", full[:i], full[i+1:], graph.RelImport, last)
		}
	default:
		j.imports[j.text(last)] = full
		j.qualified("", full, graph.RelImport, last)
	}
}

// newType registers the type named at name inside outer (nil at the top).
func (j *javaWalker) newType(name *ts.Node, outer *jtype, iface, enum bool) *jtype {
	var sym graph.Symbol
	if outer == nil {
		sym = ids.Java(j.pkg, j.jpkg, ids.Type(j.text(name)))
	} else {
		sym = outer.sym.Child(ids.Type(j.text(name)))
	}
	t := &jtype{sym: sym, qual: sym.Qualified(), name: j.text(name), outer: outer, iface: iface, enum: enum,
		nested: map[string]*jtype{}, fields: map[string]*jfield{}, methods: map[string][]jmethod{},
		counts: map[string]int{}}
	j.types[name.StartByte()] = t
	j.byQual[t.qual] = t
	if outer == nil {
		if _, dup := j.top[t.name]; !dup {
			j.top[t.name] = t
		}
	} else if _, dup := outer.nested[t.name]; !dup {
		outer.nested[t.name] = t
	}
	return t
}

// collect registers a type declaration, its members and nested types, with
// the symbols the second pass declares.
func (j *javaWalker) collect(n *ts.Node, outer *jtype) *jtype {
	name := j.name(n)
	if name == nil {
		return nil
	}
	t := j.newType(name, outer, j.typ(n) == "interface_declaration" || j.typ(n) == "annotation_type_declaration",
		j.typ(n) == "enum_declaration")
	sym := t.sym
	if sc := j.field(n, "superclass"); sc != nil {
		if ts := j.named(sc); len(ts) > 0 {
			t.superNode = ts[0]
		}
	}
	if j.typ(n) == "record_declaration" {
		for _, p := range j.named(j.field(n, "parameters")) {
			if id := j.name(p); id != nil && j.typ(p) == "formal_parameter" {
				s := sym.Child(ids.Term(j.text(id))).String()
				t.fields[j.text(id)] = &jfield{sym: s, typNode: j.field(p, "type")}
				j.members[id.StartByte()] = s
			}
		}
	}
	j.collectBody(t, j.field(n, "body"))
	return t
}

func (j *javaWalker) collectBody(t *jtype, body *ts.Node) {
	if body != nil {
		j.collectNodes(t, j.named(body))
	}
}

func (j *javaWalker) collectNodes(t *jtype, members []*ts.Node) {
	for _, m := range members {
		switch tt := j.typ(m); {
		case isJavaTypeDecl(tt):
			j.collect(m, t)
		case tt == "field_declaration" || tt == "constant_declaration":
			for _, d := range j.fields(m, "declarator") {
				if id := j.name(d); id != nil {
					s := t.sym.Child(ids.Term(j.text(id))).String()
					if _, dup := t.fields[j.text(id)]; !dup {
						t.fields[j.text(id)] = &jfield{sym: s, typNode: j.field(m, "type")}
					}
					j.members[id.StartByte()] = s
				}
			}
		case tt == "enum_constant":
			if id := j.name(m); id != nil {
				s := t.sym.Child(ids.Term(j.text(id))).String()
				t.fields[j.text(id)] = &jfield{sym: s}
				j.members[id.StartByte()] = s
			}
		case tt == "method_declaration" || tt == "annotation_type_element_declaration":
			if id := j.name(m); id != nil {
				name := j.text(id)
				s := t.sym.Child(ids.Method(name, ids.Overload(t.counts[name]))).String()
				t.counts[name]++
				arity, varargs := j.arity(j.field(m, "parameters"))
				t.methods[name] = append(t.methods[name], jmethod{sym: s, arity: arity, varargs: varargs})
				j.members[id.StartByte()] = s
			}
		case tt == "constructor_declaration" || tt == "compact_constructor_declaration":
			if id := j.name(m); id != nil {
				s := t.sym.Child(ids.Method(ids.JavaConstructor, ids.Overload(len(t.ctors)))).String()
				arity, varargs := j.arity(j.field(m, "parameters"))
				if tt == "compact_constructor_declaration" {
					arity = -1
				}
				t.ctors = append(t.ctors, jmethod{sym: s, arity: arity, varargs: varargs})
				j.members[id.StartByte()] = s
			}
		case tt == "enum_body_declarations" || tt == "class_body" || tt == "interface_body" || tt == "enum_body" ||
			tt == "annotation_type_body" || m.IsError():
			j.collectBody(t, m)
		}
	}
}

func (j *javaWalker) arity(params *ts.Node) (int, bool) {
	n, varargs := 0, false
	for _, p := range j.named(params) {
		switch j.typ(p) {
		case "formal_parameter":
			n++
		case "spread_parameter":
			n++
			varargs = true
		}
	}
	return n, varargs
}

func (j *javaWalker) modifiers(n *ts.Node) (vis string, tags []string, static, final bool) {
	mods := j.firstOf(n, "modifiers")
	if mods == nil {
		return "", nil, false, false
	}
	for i := 0; i < mods.ChildCount(); i++ {
		c := mods.Child(i)
		switch t := j.typ(c); {
		case t == "marker_annotation" || t == "annotation":
			if name := j.name(c); name != nil {
				tags = append(tags, "@"+j.dotted(name))
			}
		case !c.IsNamed() && javaModifiers[t]:
			tags = append(tags, t)
			switch t {
			case "public", "protected", "private":
				vis = t
			case "static":
				static = true
			case "final":
				final = true
			}
		}
	}
	return vis, tags, static, final
}

// sigStart is where a declaration's signature starts: after its leading
// annotations.
func (j *javaWalker) sigStart(n *ts.Node) uint32 {
	start := n.StartByte()
	if mods := j.firstOf(n, "modifiers"); mods != nil && mods.StartByte() == start {
		for i := 0; i < mods.ChildCount(); i++ {
			c := mods.Child(i)
			if t := j.typ(c); t == "marker_annotation" || t == "annotation" || isComment(t) {
				start = c.EndByte()
				continue
			}
			break
		}
	}
	return start
}

func (j *javaWalker) memberVis(vis string, owner *jtype) string {
	if vis != "" {
		return vis
	}
	if owner != nil && owner.iface {
		return graph.VisPublic
	}
	return graph.VisPackage
}

func (j *javaWalker) annotations(n *ts.Node) {
	if mods := j.firstOf(n, "modifiers"); mods != nil {
		for _, c := range j.named(mods) {
			j.node(c, graph.RelRead)
		}
	}
}

func (j *javaWalker) typeDecl(n *ts.Node) {
	name := j.name(n)
	var t *jtype
	if name != nil {
		t = j.types[name.StartByte()]
	}
	if t == nil {
		j.node(n, graph.RelRead)
		return
	}
	kind, sub := graph.KindType, "class"
	switch j.typ(n) {
	case "interface_declaration":
		kind, sub = graph.KindInterface, "interface"
	case "enum_declaration":
		kind, sub = graph.KindEnum, "enum"
	case "record_declaration":
		sub = "record"
	case "annotation_type_declaration":
		kind, sub = graph.KindInterface, "annotation"
	}
	vis, tags, _, _ := j.modifiers(n)
	if vis == "" {
		vis = graph.VisPackage
		if t.outer != nil && t.outer.iface {
			vis = graph.VisPublic
		}
	}
	body := j.field(n, "body")
	end := n.EndByte()
	if body != nil {
		end = body.StartByte()
	}
	parent := ""
	if t.outer != nil {
		parent = t.outer.sym.String()
	}
	sym := t.sym.String()
	j.b.Decl(graph.Decl{Symbol: sym, Kind: kind, Subkind: sub, Name: t.name, Visibility: vis, Span: span(name),
		Extent: span(n), Parent: parent, Signature: j.signature(j.sigStart(n), end), Doc: j.doc(n), Tags: tags})
	saveCur, saveFrom, saveParent, saveWeb := j.cur, j.from, j.parent, j.webCls
	j.cur, j.from, j.parent = t, sym, sym
	j.webCls = j.webClass(n)
	j.push(false)
	j.annotations(n)
	j.typeParams(j.field(n, "type_parameters"))
	if t.superNode != nil {
		j.typeRef(t.superNode, graph.RelInherits)
		t.super = j.typeQual(t.superNode)
	}
	if si := j.field(n, "interfaces"); si != nil {
		rel := graph.RelImplements
		for _, tl := range j.named(si) {
			for _, ty := range j.named(tl) {
				j.typeRef(ty, rel)
			}
		}
	}
	if ext := j.firstOf(n, "extends_interfaces"); ext != nil {
		for _, tl := range j.named(ext) {
			for _, ty := range j.named(tl) {
				j.typeRef(ty, graph.RelInherits)
			}
		}
	}
	if perm := j.firstOf(n, "permits"); perm != nil {
		j.node(perm, graph.RelTypeRef)
	}
	if j.typ(n) == "record_declaration" {
		for _, p := range j.named(j.field(n, "parameters")) {
			id := j.name(p)
			if id == nil {
				continue
			}
			fs := j.members[id.StartByte()]
			j.b.Decl(graph.Decl{Symbol: fs, Kind: graph.KindField, Subkind: "component", Name: j.text(id),
				Visibility: graph.VisPrivate, Span: span(id), Extent: span(p), Parent: sym,
				Signature: j.signature(p.StartByte(), p.EndByte())})
			j.from = fs
			j.typeRef(j.field(p, "type"), graph.RelTypeRef)
			j.from = sym
		}
	}
	j.body(t, body)
	j.pop()
	j.cur, j.from, j.parent, j.webCls = saveCur, saveFrom, saveParent, saveWeb
}

// typeParams declares type parameters as locals; a parameter's first bound
// is the type a member access on a value of it resolves on.
func (j *javaWalker) typeParams(list *ts.Node) {
	type param struct {
		bd     *binding
		bounds []*ts.Node
	}
	var params []param
	for _, p := range j.named(list) {
		if j.typ(p) != "type_parameter" {
			continue
		}
		var cur param
		for _, c := range j.named(p) {
			switch j.typ(c) {
			case "type_identifier", "identifier":
				if bd := j.local(c, p, graph.KindParameter, "type-parameter", j.parent, ""); bd != nil {
					bd.typeOwner = "<tparam>"
					cur.bd = bd
				}
			case "type_bound":
				cur.bounds = append(cur.bounds, j.named(c)...)
			default:
				cur.bounds = append(cur.bounds, c)
			}
		}
		params = append(params, cur)
	}
	for _, p := range params {
		for i, b := range p.bounds {
			j.typeRef(b, graph.RelTypeRef)
			if i == 0 && p.bd != nil {
				p.bd.typ = j.typeQual(b)
			}
		}
	}
}

func (j *javaWalker) body(t *jtype, body *ts.Node) {
	if body != nil {
		j.bodyNodes(t, j.named(body))
	}
}

func (j *javaWalker) bodyNodes(t *jtype, members []*ts.Node) {
	sym := t.sym.String()
	for _, m := range members {
		j.from, j.parent = sym, sym
		switch tt := j.typ(m); {
		case isJavaTypeDecl(tt):
			j.typeDecl(m)
		case tt == "field_declaration" || tt == "constant_declaration":
			j.fieldDecl(t, m)
		case tt == "enum_constant":
			j.enumConstant(t, m)
		case tt == "method_declaration" || tt == "annotation_type_element_declaration" ||
			tt == "constructor_declaration" || tt == "compact_constructor_declaration":
			j.method(t, m)
		case tt == "enum_body_declarations" || tt == "class_body" || tt == "interface_body" || tt == "enum_body" ||
			tt == "annotation_type_body" || m.IsError():
			j.body(t, m)
		default:
			j.push(true)
			j.node(m, graph.RelRead)
			j.pop()
		}
	}
	j.from, j.parent = sym, sym
}

func (j *javaWalker) fieldDecl(t *jtype, n *ts.Node) {
	vis, tags, static, final := j.modifiers(n)
	kind := graph.KindField
	if j.typ(n) == "constant_declaration" || static && final || t.iface {
		kind = graph.KindConstant
	}
	vis = j.memberVis(vis, t)
	sig := j.signature(j.sigStart(n), n.EndByte())
	if len(sig) > 0 && sig[len(sig)-1] == ';' {
		sig = sig[:len(sig)-1]
	}
	doc := j.doc(n)
	first := ""
	decls := j.fields(n, "declarator")
	for _, d := range decls {
		id := j.name(d)
		if id == nil {
			continue
		}
		s := j.members[id.StartByte()]
		if s == "" {
			continue
		}
		j.b.Decl(graph.Decl{Symbol: s, Kind: kind, Name: j.text(id), Visibility: vis, Span: span(id),
			Extent: span(n), Parent: t.sym.String(), Signature: sig, Doc: doc, Tags: tags})
		if first == "" {
			first = s
		}
	}
	if first != "" {
		j.from = first
	}
	j.annotations(n)
	j.typeRef(j.field(n, "type"), graph.RelTypeRef)
	for _, d := range decls {
		if id := j.name(d); id != nil && j.members[id.StartByte()] != "" {
			j.from, j.parent = j.members[id.StartByte()], j.members[id.StartByte()]
		}
		j.push(true)
		j.node(j.field(d, "value"), graph.RelRead)
		j.pop()
	}
}

func (j *javaWalker) enumConstant(t *jtype, n *ts.Node) {
	id := j.name(n)
	if id == nil {
		return
	}
	s := j.members[id.StartByte()]
	_, tags, _, _ := j.modifiers(n)
	end := n.EndByte()
	if b := j.field(n, "body"); b != nil {
		end = b.StartByte()
	}
	j.b.Decl(graph.Decl{Symbol: s, Kind: graph.KindConstant, Subkind: "enum-constant", Name: j.text(id),
		Visibility: graph.VisPublic, Span: span(id), Extent: span(n), Parent: t.sym.String(),
		Signature: j.signature(j.sigStart(n), end), Doc: j.doc(n), Tags: tags})
	j.from, j.parent = s, s
	j.annotations(n)
	j.node(j.field(n, "arguments"), graph.RelRead)
	if b := j.field(n, "body"); b != nil {
		j.anonymousBody(b)
	}
}

func (j *javaWalker) method(t *jtype, n *ts.Node) {
	id := j.name(n)
	if id == nil {
		return
	}
	s := j.members[id.StartByte()]
	if s == "" {
		return
	}
	vis, tags, _, _ := j.modifiers(n)
	kind, sub := graph.KindMethod, ""
	switch j.typ(n) {
	case "constructor_declaration":
		kind = graph.KindConstructor
	case "compact_constructor_declaration":
		kind, sub = graph.KindConstructor, "compact"
	case "annotation_type_element_declaration":
		sub = "element"
	}
	body := j.field(n, "body")
	end := n.EndByte()
	if body != nil {
		end = body.StartByte()
	}
	sig := strings.TrimSuffix(j.signature(j.sigStart(n), end), ";")
	if vis == "" && kind == graph.KindConstructor && t.enum {
		vis = graph.VisPrivate
	}
	j.b.Decl(graph.Decl{Symbol: s, Kind: kind, Subkind: sub, Name: j.text(id), Visibility: j.memberVis(vis, t),
		Span: span(id), Extent: span(n), Parent: t.sym.String(), Signature: sig, Doc: j.doc(n), Tags: tags})
	j.from, j.parent = s, s
	j.push(true)
	j.annotations(n)
	j.webMethod(n)
	j.typeParams(j.field(n, "type_parameters"))
	j.typeRef(j.field(n, "type"), graph.RelTypeRef)
	j.params(j.field(n, "parameters"))
	if th := j.firstOf(n, "throws"); th != nil {
		for _, c := range j.named(th) {
			j.typeRef(c, graph.RelTypeRef)
		}
	}
	j.node(j.field(n, "value"), graph.RelRead)
	if body != nil {
		j.children(body)
	}
	j.pop()
}

func (j *javaWalker) params(list *ts.Node) {
	for _, p := range j.named(list) {
		switch j.typ(p) {
		case "formal_parameter":
			j.annotations(p)
			t := j.field(p, "type")
			j.typeRef(t, graph.RelTypeRef)
			if id := j.name(p); id != nil {
				j.local(id, p, graph.KindParameter, "", j.parent, j.typeQual(t))
			}
		case "spread_parameter":
			j.annotations(p)
			var typ string
			for _, c := range j.named(p) {
				switch j.typ(c) {
				case "variable_declarator":
					if id := j.name(c); id != nil {
						j.local(id, p, graph.KindParameter, "varargs", j.parent, typ)
					}
				case "modifiers":
				default:
					j.typeRef(c, graph.RelTypeRef)
				}
			}
		case "identifier":
			j.local(p, p, graph.KindParameter, "", j.parent, "")
		case "receiver_parameter":
		default:
			j.node(p, graph.RelRead)
		}
	}
}

func (j *javaWalker) children(n *ts.Node) {
	for i := 0; i < n.ChildCount(); i++ {
		if c := n.Child(i); c.IsNamed() {
			j.node(c, graph.RelRead)
		}
	}
}

// lookupValue is the innermost value binding of name (type parameters and
// local classes are skipped).
func (j *javaWalker) lookupValue(name string) *binding {
	for s := j.scope; s != nil; s = s.parent {
		for i := len(s.names) - 1; i >= 0; i-- {
			if bd := s.names[i]; bd.name == name && bd.typeOwner == "" {
				return bd
			}
		}
	}
	return nil
}

func (j *javaWalker) lookupType(name string) *binding {
	for s := j.scope; s != nil; s = s.parent {
		for i := len(s.names) - 1; i >= 0; i-- {
			if bd := s.names[i]; bd.name == name && bd.typeOwner != "" {
				return bd
			}
		}
	}
	return nil
}

// jres is what a simple type name resolves to.
type jres struct {
	sym      string // a symbol of this file (Ref)
	qual     string // its qualified name (best guess when guess)
	jt       *jtype
	external bool // known to be outside the workspace, or a type parameter
	guess    bool // not imported or declared: same package, wildcards, or a unique name
}

func (j *javaWalker) resolveType(name string) jres {
	if bd := j.lookupType(name); bd != nil {
		// A type parameter resolves through its bound; a local class has
		// no qualified name.
		return jres{sym: bd.sym, qual: bd.typ, jt: j.byQual[bd.typ]}
	}
	for t := j.cur; t != nil; t = t.outer {
		if t.name == name && t.qual != "" {
			return jres{sym: t.sym.String(), qual: t.qual, jt: t}
		}
		if n := t.nested[name]; n != nil {
			return jres{sym: n.sym.String(), qual: n.qual, jt: n}
		}
	}
	if t := j.top[name]; t != nil {
		return jres{sym: t.sym.String(), qual: t.qual, jt: t}
	}
	if q, ok := j.imports[name]; ok {
		return jres{qual: q, jt: j.byQual[q]}
	}
	if javaLang[name] {
		return jres{qual: extOwner, external: true}
	}
	q := name
	if j.jpkg != "" {
		q = j.jpkg + "." + name
	}
	return jres{qual: q, guess: true}
}

// typeQual is the qualified name of a type expression's class or
// interface, "" for primitives, arrays, type parameters and `var`.
func (j *javaWalker) typeQual(t *ts.Node) string {
	switch j.typ(t) {
	case "type_identifier", "identifier":
		if j.text(t) == "var" {
			return ""
		}
		return j.resolveType(j.text(t)).qual
	case "scoped_type_identifier", "scoped_identifier":
		q, _, _ := j.scopedType(t)
		return q
	case "generic_type":
		if c := j.named(t); len(c) > 0 {
			return j.typeQual(c[0])
		}
	case "annotated_type":
		for _, c := range j.named(t) {
			if q := j.typeQual(c); q != "" {
				return q
			}
		}
	}
	return ""
}

// scopedType resolves a dotted type name: through a type the file knows
// when its head is one, else as a fully qualified name.
func (j *javaWalker) scopedType(t *ts.Node) (qual, sym string, last *ts.Node) {
	segs := j.segments(t, nil)
	if len(segs) == 0 {
		return "", "", nil
	}
	last = segs[len(segs)-1]
	head := j.resolveType(j.text(segs[0]))
	if head.external {
		return "", "", last
	}
	if !head.guess || capitalized(j.text(segs[0])) {
		qual = head.qual
		jt := head.jt
		for _, s := range segs[1:] {
			qual += "." + j.text(s)
			if jt != nil {
				jt = jt.nested[j.text(s)]
			}
		}
		if jt != nil {
			sym = jt.sym.String()
		}
		return qual, sym, last
	}
	parts := make([]string, len(segs))
	for i, s := range segs {
		parts[i] = j.text(s)
	}
	return strings.Join(parts, "."), "", last
}

func (j *javaWalker) segments(t *ts.Node, out []*ts.Node) []*ts.Node {
	switch j.typ(t) {
	case "type_identifier", "identifier":
		return append(out, t)
	case "scoped_type_identifier", "scoped_identifier", "field_access":
		for _, c := range j.named(t) {
			switch j.typ(c) {
			case "annotation", "marker_annotation", "type_arguments":
				j.node(c, graph.RelTypeRef)
			default:
				out = j.segments(c, out)
			}
		}
	}
	return out
}

// typeRef emits the facts of a type expression: each class or interface it
// names, with rel for the outermost one.
func (j *javaWalker) typeRef(t *ts.Node, rel string) {
	if t == nil {
		return
	}
	switch j.typ(t) {
	case "type_identifier", "identifier":
		name := j.text(t)
		if name == "var" {
			return
		}
		j.emitType(j.resolveType(name), name, rel, t)
	case "scoped_type_identifier", "scoped_identifier":
		q, s, last := j.scopedType(t)
		switch {
		case s != "":
			j.ref(j.from, s, rel, last)
		case q != "":
			j.qualified(j.from, q, rel, last)
		}
	case "generic_type":
		for i, c := range j.named(t) {
			if i == 0 {
				j.typeRef(c, rel)
			} else {
				j.node(c, graph.RelTypeRef)
			}
		}
	case "array_type", "annotated_type":
		for _, c := range j.named(t) {
			j.typeRef(c, rel)
		}
	case "integral_type", "floating_point_type", "boolean_type", "void_type", "dimensions":
	default:
		j.node(t, graph.RelTypeRef)
	}
}

func (j *javaWalker) emitType(r jres, name, rel string, at *ts.Node) {
	switch {
	case r.external:
		if r.sym != "" {
			j.ref(j.from, r.sym, rel, at)
		}
	case r.sym != "":
		j.ref(j.from, r.sym, rel, at)
	case r.guess:
		j.qualified(j.from, r.qual, rel, at)
		for i, w := range j.wildcards {
			if i == 4 {
				break
			}
			j.qualified(j.from, w+"."+name, rel, at)
		}
		j.uniqueName(j.from, name, rel, at, graph.KindType, graph.KindInterface, graph.KindEnum)
	default:
		j.qualified(j.from, r.qual, rel, at)
	}
}

// node walks a statement or expression.
func (j *javaWalker) node(n *ts.Node, rel string) {
	if n == nil {
		return
	}
	switch t := j.typ(n); t {
	case "identifier":
		j.ident(n, rel)
	case "type_identifier", "scoped_type_identifier", "generic_type", "array_type", "annotated_type":
		j.typeRef(n, graph.RelTypeRef)
	case "this", "super", "string_literal", "character_literal", "decimal_integer_literal",
		"hex_integer_literal", "octal_integer_literal", "binary_integer_literal", "decimal_floating_point_literal",
		"hex_floating_point_literal", "true", "false", "null_literal", "integral_type", "floating_point_type",
		"boolean_type", "void_type", "line_comment", "block_comment", "text_block":
	case "field_access":
		j.fieldAccess(n, rel)
	case "method_invocation":
		j.invocation(n)
	case "object_creation_expression":
		j.creation(n)
	case "explicit_constructor_invocation":
		j.ctorCall(n)
	case "method_reference":
		j.methodRef(n)
	case "lambda_expression":
		j.push(true)
		p := j.field(n, "parameters")
		switch j.typ(p) {
		case "identifier":
			j.local(p, p, graph.KindParameter, "", j.parent, "")
		default:
			j.params(p)
		}
		j.node(j.field(n, "body"), graph.RelRead)
		j.pop()
	case "local_variable_declaration":
		j.localVars(n)
	case "block", "switch_block_statement_group", "switch_rule", "constructor_body":
		j.push(false)
		j.children(n)
		j.pop()
	case "for_statement", "try_with_resources_statement", "try_statement":
		j.push(false)
		j.children(n)
		j.pop()
	case "enhanced_for_statement":
		j.push(false)
		j.node(j.field(n, "value"), graph.RelRead)
		ty := j.field(n, "type")
		j.typeRef(ty, graph.RelTypeRef)
		if id := j.name(n); id != nil {
			j.local(id, n, graph.KindVariable, "", j.parent, j.typeQual(ty))
		}
		j.node(j.field(n, "body"), graph.RelRead)
		j.pop()
	case "resource":
		ty := j.field(n, "type")
		if ty == nil {
			j.children(n)
			return
		}
		j.typeRef(ty, graph.RelTypeRef)
		value := j.field(n, "value")
		j.node(value, graph.RelRead)
		if id := j.name(n); id != nil {
			typ := j.typeQual(ty)
			if typ == "" {
				typ = j.typeOf(value)
			}
			j.local(id, n, graph.KindVariable, "resource", j.parent, typ)
		}
	case "catch_clause":
		j.push(false)
		j.children(n)
		j.pop()
	case "catch_formal_parameter":
		var typ string
		if ct := j.firstOf(n, "catch_type"); ct != nil {
			types := j.named(ct)
			for _, c := range types {
				j.typeRef(c, graph.RelTypeRef)
			}
			if len(types) == 1 {
				typ = j.typeQual(types[0])
			}
		}
		if id := j.name(n); id != nil {
			j.local(id, n, graph.KindVariable, "", j.parent, typ)
		}
	case "instanceof_expression":
		j.node(j.field(n, "left"), graph.RelRead)
		right := j.field(n, "right")
		j.typeRef(right, graph.RelTypeRef)
		if id := j.name(n); id != nil {
			j.local(id, n, graph.KindVariable, "pattern", j.parent, j.typeQual(right))
		}
		for i := 0; i < n.ChildCount(); i++ {
			if c := n.Child(i); c.IsNamed() && n.FieldNameForChild(i, j.lang) == "" && !isComment(j.typ(c)) {
				j.node(c, graph.RelRead)
			}
		}
	case "type_pattern":
		var typ string
		for _, c := range j.named(n) {
			if j.typ(c) == "identifier" {
				j.local(c, n, graph.KindVariable, "pattern", j.parent, typ)
			} else {
				j.typeRef(c, graph.RelTypeRef)
				typ = j.typeQual(c)
			}
		}
	case "class_declaration", "interface_declaration", "enum_declaration", "record_declaration",
		"annotation_type_declaration":
		j.localType(n)
	case "assignment_expression":
		j.node(j.field(n, "left"), graph.RelWrite)
		j.node(j.field(n, "right"), graph.RelRead)
	case "update_expression":
		for _, c := range j.named(n) {
			j.node(c, graph.RelWrite)
		}
	case "cast_expression":
		for _, ty := range j.fields(n, "type") {
			j.typeRef(ty, graph.RelTypeRef)
		}
		j.node(j.field(n, "value"), graph.RelRead)
	case "labeled_statement":
		for _, c := range j.named(n) {
			if j.typ(c) != "identifier" {
				j.node(c, graph.RelRead)
			}
		}
	case "break_statement", "continue_statement":
	case "marker_annotation", "annotation":
		name := j.name(n)
		j.ctx = "annotation" // as the exact tier marks a use of a type as an annotation
		j.typeRef(name, graph.RelTypeRef)
		j.ctx = ""
		for _, a := range j.named(j.field(n, "arguments")) {
			if j.typ(a) == "element_value_pair" {
				j.node(j.field(a, "value"), graph.RelRead)
			} else {
				j.node(a, graph.RelRead)
			}
		}
	case "switch_label":
		for _, c := range j.named(n) {
			if j.typ(c) != "identifier" {
				j.node(c, graph.RelRead)
			}
		}
	case "class_literal":
		for _, c := range j.named(n) {
			j.typeRef(c, graph.RelTypeRef)
		}
	case "array_creation_expression":
		j.typeRef(j.field(n, "type"), graph.RelTypeRef)
		for i := 0; i < n.ChildCount(); i++ {
			if c := n.Child(i); c.IsNamed() && n.FieldNameForChild(i, j.lang) != "type" {
				j.node(c, graph.RelRead)
			}
		}
	case "parenthesized_expression":
		for _, c := range j.named(n) {
			j.node(c, rel)
		}
	default:
		j.children(n)
	}
}

func (j *javaWalker) localVars(n *ts.Node) {
	j.annotations(n)
	ty := j.field(n, "type")
	j.typeRef(ty, graph.RelTypeRef)
	typ := j.typeQual(ty)
	for _, d := range j.fields(n, "declarator") {
		value := j.field(d, "value")
		j.node(value, graph.RelRead)
		if id := j.name(d); id != nil {
			t := typ
			if t == "" {
				t = j.typeOf(value)
			}
			j.local(id, d, graph.KindVariable, "", j.parent, t)
		}
	}
}

// localType declares a class inside a method body as a local symbol and
// walks its body; its members get no declarations.
func (j *javaWalker) localType(n *ts.Node) {
	if name := j.name(n); name != nil {
		kind := graph.KindType
		switch j.typ(n) {
		case "interface_declaration", "annotation_type_declaration":
			kind = graph.KindInterface
		case "enum_declaration":
			kind = graph.KindEnum
		}
		if bd := j.local(name, n, kind, strings.TrimSuffix(j.typ(n), "_declaration"), j.parent, ""); bd != nil {
			bd.typeOwner = "<local>"
		}
	}
	j.push(false)
	j.typeParams(j.field(n, "type_parameters"))
	for i := 0; i < n.ChildCount(); i++ {
		c := n.Child(i)
		switch n.FieldNameForChild(i, j.lang) {
		case "name", "type_parameters":
			continue
		case "body":
			j.anonymousBody(c)
			continue
		}
		if c.IsNamed() {
			j.node(c, graph.RelTypeRef)
		}
	}
	j.pop()
}

// anonymousBody walks the body of an anonymous or local class: an owner
// whose members have no global symbols.
func (j *javaWalker) anonymousBody(body *ts.Node) {
	saveCur := j.cur
	j.cur = &jtype{outer: saveCur, nested: map[string]*jtype{}, fields: map[string]*jfield{}, methods: map[string][]jmethod{}}
	for _, m := range j.named(body) {
		switch j.typ(m) {
		case "method_declaration", "constructor_declaration", "compact_constructor_declaration":
			j.push(true)
			j.annotations(m)
			j.typeParams(j.field(m, "type_parameters"))
			j.typeRef(j.field(m, "type"), graph.RelTypeRef)
			j.params(j.field(m, "parameters"))
			if b := j.field(m, "body"); b != nil {
				j.children(b)
			}
			j.pop()
		case "field_declaration", "constant_declaration":
			j.typeRef(j.field(m, "type"), graph.RelTypeRef)
			for _, d := range j.fields(m, "declarator") {
				j.node(j.field(d, "value"), graph.RelRead)
			}
		case "enum_body_declarations":
			j.anonymousBody(m)
		default:
			j.push(true)
			j.node(m, graph.RelRead)
			j.pop()
		}
	}
	j.cur = saveCur
}

// findField is a field named name on the current type or an enclosing one.
func (j *javaWalker) findField(name string) *jfield {
	for t := j.cur; t != nil; t = t.outer {
		if f := t.fields[name]; f != nil {
			return f
		}
	}
	return nil
}

// owner is the innermost named type around the code being walked.
func (j *javaWalker) owner() *jtype {
	for t := j.cur; t != nil; t = t.outer {
		if t.qual != "" {
			return t
		}
	}
	return nil
}

func (j *javaWalker) ident(n *ts.Node, rel string) {
	name := j.text(n)
	if bd := j.lookupValue(name); bd != nil {
		j.use(j.from, bd, rel, n)
		return
	}
	if f := j.findField(name); f != nil {
		j.ref(j.from, f.sym, rel, n)
		return
	}
	if owner, ok := j.statics[name]; ok {
		j.member(j.from, owner, name, rel, n)
		return
	}
	if j.cur != nil && j.cur.qual != "" {
		// An inherited field.
		j.member(j.from, j.cur.qual, name, rel, n)
		return
	}
	j.uniqueName(j.from, name, rel, n, graph.KindField, graph.KindConstant)
}

// receiver resolves the object of a member access: the qualified owner type
// when syntax says, and whether the object was a type (a static access).
// It emits the facts of the object expression itself.
func (j *javaWalker) receiver(obj *ts.Node) (owner string, jt *jtype) {
	switch j.typ(obj) {
	case "this":
		if j.cur != nil && j.cur.qual != "" {
			return j.cur.qual, j.cur
		}
		return "", nil
	case "super":
		if o := j.owner(); o != nil && j.cur == o {
			return o.super, j.byQual[o.super]
		}
		return "", nil
	case "identifier":
		name := j.text(obj)
		if bd := j.lookupValue(name); bd != nil {
			j.use(j.from, bd, graph.RelRead, obj)
			return bd.typ, j.byQual[bd.typ]
		}
		if f := j.findField(name); f != nil {
			j.ref(j.from, f.sym, graph.RelRead, obj)
			q := j.typeQual(f.typNode)
			return q, j.byQual[q]
		}
		if _, ok := j.statics[name]; ok {
			j.ident(obj, graph.RelRead)
			return "", nil
		}
		if !capitalized(name) {
			// A package name of a qualified access, or an inherited field.
			if j.cur != nil && j.cur.qual != "" {
				j.member(j.from, j.cur.qual, name, graph.RelRead, obj)
			}
			return "", nil
		}
		r := j.resolveType(name)
		if r.external && r.sym == "" {
			return r.qual, nil
		}
		j.emitType(r, name, graph.RelReference, obj)
		return r.qual, r.jt
	case "field_access":
		if t := j.typeOf(obj); t != "" {
			j.node(obj, graph.RelRead)
			return t, j.byQual[t]
		}
		if j.allIdents(obj) {
			segs := j.segments(obj, nil)
			if len(segs) > 0 && j.lookupValue(j.text(segs[0])) == nil && j.findField(j.text(segs[0])) == nil {
				q, s, last := j.scopedType(obj)
				if q != "" && capitalized(j.text(last)) {
					if s != "" {
						j.ref(j.from, s, graph.RelReference, last)
					} else {
						j.qualified(j.from, q, graph.RelReference, last)
					}
					return q, j.byQual[q]
				}
				if q != "" {
					return "", nil
				}
			}
		}
	}
	j.node(obj, graph.RelRead)
	t := j.typeOf(obj)
	return t, j.byQual[t]
}

func (j *javaWalker) allIdents(n *ts.Node) bool {
	switch j.typ(n) {
	case "identifier":
		return true
	case "field_access":
		for _, c := range j.named(n) {
			if !j.allIdents(c) {
				return false
			}
		}
		return true
	}
	return false
}

// typeOf is an expression's class when syntax and this file say.
func (j *javaWalker) typeOf(e *ts.Node) string {
	switch j.typ(e) {
	case "identifier":
		if bd := j.lookupValue(j.text(e)); bd != nil {
			return bd.typ
		}
		if f := j.findField(j.text(e)); f != nil {
			return j.typeQual(f.typNode)
		}
	case "this":
		if j.cur != nil {
			return j.cur.qual
		}
	case "field_access":
		owner := ""
		obj := j.field(e, "object")
		if j.typ(obj) == "this" {
			owner = j.typeOf(obj)
		} else {
			owner = j.typeOf(obj)
		}
		if jt := j.byQual[owner]; jt != nil {
			if f := jt.fields[j.text(j.field(e, "field"))]; f != nil {
				return j.typeQual(f.typNode)
			}
		}
	case "object_creation_expression":
		return j.typeQual(j.field(e, "type"))
	case "cast_expression":
		return j.typeQual(j.field(e, "type"))
	case "parenthesized_expression":
		if c := j.named(e); len(c) == 1 {
			return j.typeOf(c[0])
		}
	}
	return ""
}

func (j *javaWalker) fieldAccess(n *ts.Node, rel string) {
	obj, f := j.field(n, "object"), j.field(n, "field")
	if f == nil {
		j.children(n)
		return
	}
	name := j.text(f)
	if j.typ(obj) == "this" && j.cur != nil {
		if fd := j.cur.fields[name]; fd != nil {
			j.ref(j.from, fd.sym, rel, f)
			return
		}
	}
	if j.allIdents(n) {
		segs := j.segments(n, nil)
		if len(segs) > 1 && j.lookupValue(j.text(segs[0])) == nil && j.findField(j.text(segs[0])) == nil &&
			!capitalized(j.text(segs[0])) && j.statics[j.text(segs[0])] == "" {
			// a.b.C.f: a package-qualified name; the type is the last
			// capitalized segment before f.
			for i := len(segs) - 2; i >= 1; i-- {
				if capitalized(j.text(segs[i])) {
					parts := make([]string, i+1)
					for k := 0; k <= i; k++ {
						parts[k] = j.text(segs[k])
					}
					owner := strings.Join(parts, ".")
					j.qualified(j.from, owner, graph.RelReference, segs[i])
					if i == len(segs)-2 {
						j.member(j.from, owner, name, rel, f)
					}
					return
				}
			}
			return
		}
	}
	owner, jt := j.receiver(obj)
	j.memberAccess(owner, jt, name, rel, f)
}

func (j *javaWalker) memberAccess(owner string, jt *jtype, name, rel string, at *ts.Node) {
	switch {
	case jt != nil && jt.fields[name] != nil:
		j.ref(j.from, jt.fields[name].sym, rel, at)
	case jt != nil && jt.nested[name] != nil:
		j.ref(j.from, jt.nested[name].sym.String(), graph.RelReference, at)
	case owner != "":
		j.member(j.from, owner, name, rel, at)
	default:
		j.uniqueName(j.from, name, rel, at, graph.KindField, graph.KindConstant)
	}
}

func (j *javaWalker) argCount(args *ts.Node) int { return len(j.named(args)) }

// call links a call of name with argc arguments on owner: straight to the
// one declaration of this file whose arity fits, else a member mention.
func (j *javaWalker) call(owner string, jt *jtype, name string, argc int, at *ts.Node) {
	if jt != nil {
		var cands []jmethod
		if name == ids.JavaConstructor {
			cands = jt.ctors
		} else {
			cands = jt.methods[name]
		}
		if pick := pickArity(cands, argc); pick != "" {
			j.ref(j.from, pick, graph.RelCall, at)
			return
		}
		if name == ids.JavaConstructor && len(cands) == 0 {
			// The implicit default constructor: link the type.
			j.ref(j.from, jt.sym.String(), graph.RelCall, at)
			return
		}
	}
	if owner != "" {
		j.member(j.from, owner, name, graph.RelCall, at)
		return
	}
	if name != ids.JavaConstructor {
		j.uniqueName(j.from, name, graph.RelCall, at, graph.KindMethod)
	}
}

func pickArity(cands []jmethod, argc int) string {
	pick := ""
	for _, m := range cands {
		if m.arity == argc || m.varargs && argc >= m.arity-1 || m.arity < 0 {
			if pick != "" {
				return ""
			}
			pick = m.sym
		}
	}
	return pick
}

func (j *javaWalker) invocation(n *ts.Node) {
	obj, name, args := j.field(n, "object"), j.name(n), j.field(n, "arguments")
	j.node(j.field(n, "type_arguments"), graph.RelTypeRef)
	if name == nil {
		j.children(n)
		return
	}
	m := j.text(name)
	argc := j.argCount(args)
	if obj == nil {
		switch {
		case j.declaresMethod(m) != nil:
			t := j.declaresMethod(m)
			j.call(t.qual, t, m, argc, name)
		case j.statics[m] != "":
			j.member(j.from, j.statics[m], m, graph.RelCall, name)
		default:
			if o := j.owner(); o != nil && j.cur == o {
				j.member(j.from, o.qual, m, graph.RelCall, name)
			} else {
				j.uniqueName(j.from, m, graph.RelCall, name, graph.KindMethod)
			}
			for i, w := range j.staticWild {
				if i == 4 {
					break
				}
				j.member(j.from, w, m, graph.RelCall, name)
			}
		}
	} else {
		owner, jt := j.receiver(obj)
		j.call(owner, jt, m, argc, name)
	}
	j.clientCall(n, obj, name, args)
	undo := j.fluentRoute(obj, name, args)
	j.node(args, graph.RelRead)
	if undo != nil {
		undo()
	}
}

// declaresMethod is the innermost named type around the code that declares
// a method named name in this file.
func (j *javaWalker) declaresMethod(name string) *jtype {
	for t := j.cur; t != nil; t = t.outer {
		if t.qual != "" && len(t.methods[name]) > 0 {
			return t
		}
	}
	return nil
}

func (j *javaWalker) creation(n *ts.Node) {
	ty := j.field(n, "type")
	j.node(j.field(n, "type_arguments"), graph.RelTypeRef)
	if outer := j.firstOfField(n); outer != nil {
		j.node(outer, graph.RelRead)
	}
	args := j.field(n, "arguments")
	body := j.firstOf(n, "class_body")
	base := ty
	if j.typ(ty) == "generic_type" {
		if c := j.named(ty); len(c) > 0 {
			base = c[0]
			for _, a := range c[1:] {
				j.node(a, graph.RelTypeRef)
			}
		}
	}
	at := base
	if j.typ(base) == "scoped_type_identifier" {
		at = j.lastIdent(base)
	}
	q := j.typeQual(base)
	jt := j.byQual[q]
	if body == nil && q != "" {
		j.typeRef(base, graph.RelTypeRef)
		j.call(q, jt, ids.JavaConstructor, j.argCount(args), at)
	} else {
		j.typeRef(base, graph.RelTypeRef)
	}
	j.node(args, graph.RelRead)
	if body != nil {
		j.anonymousBody(body)
	}
}

// firstOfField is the unlabeled expression before `.new` in outer.new T().
func (j *javaWalker) firstOfField(n *ts.Node) *ts.Node {
	if n.ChildCount() > 0 {
		if c := n.Child(0); c.IsNamed() && n.FieldNameForChild(0, j.lang) == "" && j.typ(c) != "class_body" && !isComment(j.typ(c)) {
			return c
		}
	}
	return nil
}

func (j *javaWalker) ctorCall(n *ts.Node) {
	c := j.field(n, "constructor")
	args := j.field(n, "arguments")
	if obj := j.field(n, "object"); obj != nil {
		j.node(obj, graph.RelRead)
	}
	o := j.owner()
	if c != nil && o != nil && j.cur == o {
		switch j.typ(c) {
		case "this":
			j.call(o.qual, o, ids.JavaConstructor, j.argCount(args), c)
		case "super":
			if o.super != "" {
				j.call(o.super, j.byQual[o.super], ids.JavaConstructor, j.argCount(args), c)
			}
		}
	}
	j.node(args, graph.RelRead)
}

func (j *javaWalker) methodRef(n *ts.Node) {
	parts := j.named(n)
	if len(parts) == 0 {
		return
	}
	isNew := j.hasToken(n, "new")
	recv := parts[0]
	var name *ts.Node
	if len(parts) > 1 && !isNew {
		name = parts[len(parts)-1]
	}
	var owner string
	var jt *jtype
	switch j.typ(recv) {
	case "type_identifier", "scoped_type_identifier", "generic_type", "array_type":
		j.typeRef(recv, graph.RelTypeRef)
		owner = j.typeQual(recv)
		jt = j.byQual[owner]
	default:
		owner, jt = j.receiver(recv)
	}
	switch {
	case isNew && owner != "":
		at := recv
		if j.typ(recv) != "identifier" && j.typ(recv) != "type_identifier" {
			at = j.lastIdent(recv)
		}
		if jt != nil && len(jt.ctors) == 1 {
			j.ref(j.from, jt.ctors[0].sym, graph.RelCall, at)
		} else {
			j.member(j.from, owner, ids.JavaConstructor, graph.RelCall, at)
		}
	case name != nil:
		m := j.text(name)
		if jt != nil && len(jt.methods[m]) == 1 {
			j.ref(j.from, jt.methods[m][0].sym, graph.RelCall, name)
		} else if owner != "" {
			j.member(j.from, owner, m, graph.RelCall, name)
		} else {
			j.uniqueName(j.from, m, graph.RelCall, name, graph.KindMethod)
		}
	}
}
