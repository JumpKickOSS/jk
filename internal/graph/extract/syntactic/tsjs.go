package syntactic

import (
	"path"
	"regexp"
	"strings"

	ts "github.com/odvcencio/gotreesitter"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/ids"
)

// tsGlobals are values every script environment provides: a use of one no
// declaration shadows produces nothing.
var tsGlobals = setOf("console", "window", "document", "globalThis", "self", "Math", "JSON", "Object", "Array",
	"Promise", "Number", "String", "Boolean", "Symbol", "Error", "TypeError", "RangeError", "SyntaxError",
	"Date", "RegExp", "Map", "Set", "WeakMap", "WeakSet", "WeakRef", "Reflect", "Proxy", "Intl", "BigInt",
	"parseInt", "parseFloat", "isNaN", "isFinite", "setTimeout", "clearTimeout", "setInterval",
	"clearInterval", "setImmediate", "queueMicrotask", "structuredClone", "fetch", "require", "module",
	"exports", "process", "Buffer", "__dirname", "__filename", "undefined", "NaN", "Infinity", "arguments",
	"URL", "URLSearchParams", "TextEncoder", "TextDecoder", "AbortController", "AbortSignal", "Event",
	"EventTarget", "navigator", "location", "localStorage", "sessionStorage", "performance", "crypto",
	"alert", "Function", "Uint8Array", "ArrayBuffer", "DataView", "Int32Array", "Float64Array",
	"Float32Array", "Uint32Array", "Int8Array", "Uint16Array", "Int16Array", "Uint8ClampedArray",
	"encodeURIComponent", "decodeURIComponent", "encodeURI", "decodeURI", "atob", "btoa", "Blob", "File",
	"FormData", "Headers", "Request", "Response", "WebSocket", "Worker", "MessageChannel", "Atomics",
	"SharedArrayBuffer", "eval", "AggregateError", "FinalizationRegistry", "Iterator")

// tsGlobalTypes are the standard library's type names.
var tsGlobalTypes = setOf("Array", "ReadonlyArray", "Promise", "PromiseLike", "Record", "Partial", "Required",
	"Readonly", "Pick", "Omit", "Exclude", "Extract", "NonNullable", "ReturnType", "Parameters",
	"InstanceType", "ConstructorParameters", "Awaited", "Map", "Set", "WeakMap", "WeakSet", "ReadonlyMap",
	"ReadonlySet", "Iterable", "Iterator", "IterableIterator", "AsyncIterable", "AsyncIterator",
	"AsyncIterableIterator", "Generator", "AsyncGenerator", "Error", "Date", "RegExp", "Function", "Object",
	"String", "Number", "Boolean", "Symbol", "BigInt", "ArrayLike", "Uint8Array", "ArrayBuffer",
	"HTMLElement", "Element", "Node", "Event", "Document", "Window", "JSX", "PropertyKey",
	"TemplateStringsArray", "ThisType", "Lowercase", "Uppercase", "Capitalize", "Uncapitalize",
	"PropertyDescriptor", "TypedPropertyDescriptor", "Console", "URL", "Response", "Request", "Headers",
	"AbortSignal", "Buffer", "NodeJS")

func setOf(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

var tsModifiers = setOf("export", "default", "declare", "abstract", "static", "readonly", "async", "override",
	"get", "set", "accessor", "public", "private", "protected")

type tsClass struct {
	qual  string
	super string
	// route is a Nest controller's path ("" for a class that is none, tsanchors.go), scope its
	// key (tsmounts.go).
	route, scope string
	// key is a module class's wrapper key prefix, fields its fields' classes' and urls the URL
	// texts its fields hold (tsclientwrap.go).
	key          string
	fields, urls map[string]string
	superKey     string   // the wrapper key prefix of the class it extends, when the syntax names one
	body         *ts.Node // the class's body, read when first asked (classInfo)
	read         bool
}

type tsWalker struct {
	*base
	dialect  language
	opts     Options
	pkg      ids.Package
	file     string
	dir      string
	modRoot  graph.Symbol
	from     string
	parent   string
	class    *tsClass
	pre      map[uint32]*binding // locals bound ahead of their declaration
	exported map[string]bool     // names an export list exports
	script   bool                // no module: its top-level names are every script's
	an       tsAnchors           // what the anchor forms read (tsanchors.go)
}

// commonJS finds what makes a file with no import or export a CommonJS module, whose top-level
// names are its own.
var commonJS = regexp.MustCompile(`\bmodule\.exports\b|\bexports\.\w|\brequire\(`)

func newTSWalker(b *base, o Options, p string, l language) *tsWalker {
	b.scheme = ids.SchemeTS
	root, pkg := o.tsRoot(p)
	rel, _ := under(root, p)
	dir := path.Dir(p)
	if dir == "." {
		dir = ""
	}
	return &tsWalker{base: b, dialect: l, opts: o, pkg: pkg, file: p, dir: dir,
		modRoot: ids.TS(pkg, ids.TSModule(rel)), pre: map[uint32]*binding{}, exported: map[string]bool{}}
}

func (g *tsWalker) named(n *ts.Node) []*ts.Node {
	if n == nil {
		return nil
	}
	var out []*ts.Node
	for _, c := range n.Children() {
		if c.IsNamed() && !isComment(g.typ(c)) {
			out = append(out, c)
		}
	}
	return out
}

// statements is a block's statements, ERROR nodes flattened.
func (g *tsWalker) statements(n *ts.Node, out []*ts.Node) []*ts.Node {
	if n == nil {
		return out
	}
	for _, c := range n.Children() {
		if !c.IsNamed() || isComment(g.typ(c)) {
			continue
		}
		if c.IsError() {
			out = g.statements(c, out)
			continue
		}
		out = append(out, c)
	}
	return out
}

// tsRecovered is a class whose declaration node a parse error broke up
// into loose tokens and members at the top of the tree.
type tsRecovered struct {
	name     *ts.Node
	exported bool
	heritage *ts.Node
	members  []*ts.Node
	methods  []*tsRecoveredMethod
}

// tsRecoveredMethod is a method of a recovered class cut off after its
// parameters: the statements that follow are its body.
type tsRecoveredMethod struct {
	name, params *ts.Node
	body         []*ts.Node
}

func isTSMember(t string) bool {
	switch t {
	case "public_field_definition", "field_definition", "method_definition", "method_signature",
		"abstract_method_signature", "class_static_block", "index_signature", "decorator":
		return true
	}
	return false
}

// tsScan is the state of a scan of the top of a module.
type tsScan struct {
	stmts             []*ts.Node
	units             []*tsRecovered
	pending, exported bool
	cur               *tsRecovered
	method            *tsRecoveredMethod
	methodName        *ts.Node
}

func (sc *tsScan) end() {
	sc.cur, sc.method, sc.methodName, sc.pending, sc.exported = nil, nil, nil, false, false
}

// scan sorts the top of a module into statements and recovered classes.
func (g *tsWalker) scan(n *ts.Node, sc *tsScan) {
	// Not Child(i), which counts from the first child: what error recovery leaves may have 100,000.
	for _, c := range n.Children() {
		t := g.typ(c)
		switch {
		case !c.IsNamed() && c.ChildCount() > 0:
			g.scan(c, sc) // a hidden repeat node
		case !c.IsNamed():
			switch t {
			case "export":
				sc.exported = true
			case "class":
				sc.pending = true
			case "{", "}", ";", "default", "abstract", "declare", "(", ")":
			default:
				sc.pending, sc.exported = false, false
			}
		case isComment(t):
		case c.IsError() || t == "_property_name":
			g.scan(c, sc)
		case sc.pending && (t == "identifier" || t == "type_identifier"):
			sc.end()
			sc.cur = &tsRecovered{name: c, exported: sc.exported}
			sc.units = append(sc.units, sc.cur)
		case sc.cur != nil && t == "class_heritage":
			sc.cur.heritage = c
		case sc.cur != nil && sc.method == nil && isTSMember(t):
			sc.cur.members = append(sc.cur.members, c)
		case sc.cur != nil && sc.method == nil && (t == "property_identifier" || t == "private_property_identifier"):
			sc.methodName = c
		case sc.cur != nil && sc.methodName != nil && t == "formal_parameters":
			sc.method = &tsRecoveredMethod{name: sc.methodName, params: c}
			sc.cur.methods = append(sc.cur.methods, sc.method)
			sc.methodName = nil
		case sc.method != nil && g.lineIndent(c.StartByte()) > 0:
			sc.method.body = append(sc.method.body, c)
		default:
			sc.end()
			sc.stmts = append(sc.stmts, c)
		}
	}
}

func (g *tsWalker) run(root *ts.Node) {
	g.push(true)
	var sc tsScan
	g.scan(root, &sc)
	stmts, units := sc.stmts, sc.units
	g.script = !commonJS.Match(g.src)
	for _, s := range stmts {
		if t := g.typ(s); t == "import_statement" || t == "export_statement" {
			g.script = false
		}
		g.collectExports(s)
	}
	g.wrapDefs(stmts)
	for _, u := range units {
		sym := g.modRoot.Child(ids.Type(g.text(u.name)))
		if g.inCurrent(g.text(u.name)) == nil {
			g.bind(&binding{name: g.text(u.name), sym: sym.String(), typeOwner: sym.Qualified()})
		}
	}
	g.fileRoutes(stmts)
	g.block(stmts, &g.modRoot)
	g.exportMounts(stmts)
	for _, u := range units {
		g.recoveredClass(u)
	}
	g.wrapEmit()
	g.pop()
}

// recoveredClass declares a recovered class and its members.
func (g *tsWalker) recoveredClass(u *tsRecovered) {
	sym := g.modRoot.Child(ids.Type(g.text(u.name)))
	ss := sym.String()
	end := u.name
	if len(u.members) > 0 {
		end = u.members[len(u.members)-1]
	}
	g.b.Decl(graph.Decl{Symbol: ss, Kind: graph.KindType, Subkind: "class", Name: g.text(u.name),
		Visibility: g.visibility(g.text(u.name), u.exported, &g.modRoot), Span: span(u.name),
		Extent: graph.Span{Start: span(u.name).Start, End: span(end).End}, Signature: "class " + g.text(u.name),
		Tags: []string{"recovered"}})
	saveClass := g.class
	g.class = &tsClass{qual: sym.Qualified()}
	g.from, g.parent = ss, ss
	g.push(false)
	if u.heritage != nil {
		g.heritageOf(u.heritage)
	}
	for _, m := range u.members {
		g.from, g.parent = ss, ss
		g.classMember(m, sym)
	}
	for _, m := range u.methods {
		mn := g.memberName(m.name)
		if mn == "" {
			continue
		}
		ms := sym.Child(ids.Method(mn, "")).String()
		g.b.Decl(graph.Decl{Symbol: ms, Kind: graph.KindMethod, Name: mn, Visibility: g.memberVis(m.name, m.name),
			Span: span(m.name), Extent: graph.Span{Start: span(m.name).Start, End: span(m.params).End},
			Parent: ss, Signature: g.signature(m.name.StartByte(), m.params.EndByte()), Tags: []string{"recovered"}})
		g.from, g.parent = ms, ms
		g.push(true)
		g.params(m.params)
		g.block(m.body, nil)
		g.pop()
	}
	g.pop()
	g.class = saveClass
	g.from, g.parent = "", ""
}

func (g *tsWalker) collectExports(s *ts.Node) {
	if g.typ(s) != "export_statement" || g.field(s, "source") != nil {
		return
	}
	if ec := g.firstOf(s, "export_clause"); ec != nil {
		for _, sp := range g.named(ec) {
			if name := g.name(sp); name != nil {
				g.exported[g.text(name)] = true
			}
		}
	}
}

// block binds a block's declarations, then walks its statements. ctr is the
// module or namespace whose members the declarations are, nil for a block
// inside a function (locals).
func (g *tsWalker) block(stmts []*ts.Node, ctr *graph.Symbol) {
	for _, s := range stmts {
		g.hoist(s, ctr)
	}
	for _, s := range stmts {
		g.stmt(s, ctr, false)
	}
}

func (g *tsWalker) nameOf(n *ts.Node) *ts.Node { return g.name(n) }

// hoist binds the names a statement declares before any statement of the
// block is walked: functions and classes are usable before their
// declaration, and a let or const shadows an outer name in its whole block.
func (g *tsWalker) hoist(s *ts.Node, ctr *graph.Symbol) {
	switch t := g.typ(s); t {
	case "export_statement":
		if d := g.field(s, "declaration"); d != nil {
			g.hoist(d, ctr)
		}
	case "ambient_declaration":
		for _, c := range g.named(s) {
			g.hoist(c, ctr)
		}
	case "expression_statement":
		if c := g.named(s); len(c) == 1 && g.typ(c[0]) == "internal_module" {
			g.hoist(c[0], ctr)
		}
	case "import_statement":
		if ctr != nil {
			g.importBindings(s)
		}
	case "class_declaration", "abstract_class_declaration", "class":
		if name := g.nameOf(s); name != nil {
			g.hoistName(name, s, ctr, ids.Type(g.text(name)), graph.KindType, "class", true)
		}
	case "interface_declaration":
		if name := g.nameOf(s); name != nil {
			g.hoistName(name, s, ctr, ids.Type(g.text(name)), graph.KindInterface, "interface", true)
		}
	case "type_alias_declaration":
		if name := g.nameOf(s); name != nil {
			g.hoistName(name, s, ctr, ids.Type(g.text(name)), graph.KindType, "alias", true)
		}
	case "enum_declaration":
		if name := g.nameOf(s); name != nil {
			g.hoistName(name, s, ctr, ids.Type(g.text(name)), graph.KindEnum, "enum", true)
		}
	case "function_declaration", "generator_function_declaration", "function_signature":
		if name := g.nameOf(s); name != nil {
			g.hoistName(name, s, ctr, ids.Method(g.text(name), ""), graph.KindFunction, "", false)
		}
	case "internal_module", "module":
		if ctr == nil {
			return
		}
		segs := g.nsSegments(g.nameOf(s))
		if len(segs) > 0 {
			sym := ctr.Child(ids.Namespace(g.text(segs[0])))
			if g.lookupHere(g.text(segs[0])) == nil {
				g.bind(&binding{name: g.text(segs[0]), sym: sym.String(), typeOwner: sym.Qualified()})
			}
		}
	case "lexical_declaration", "variable_declaration":
		if ctr == nil && g.typ(s) == "variable_declaration" {
			// var is function-scoped: bind it in the function's scope.
			sc := g.scope
			for g.scope.parent != nil && !g.scope.fn {
				g.scope = g.scope.parent
			}
			g.hoistVars(s, ctr)
			g.scope = sc
			return
		}
		g.hoistVars(s, ctr)
	}
}

func (g *tsWalker) lookupHere(name string) *binding { return g.inCurrent(name) }

func (g *tsWalker) hoistName(name, n *ts.Node, ctr *graph.Symbol, d graph.Descriptor, kind graph.DeclKind, sub string, typeLike bool) {
	if ctr != nil {
		sym := ctr.Child(d)
		bd := &binding{name: g.text(name), sym: sym.String()}
		if typeLike {
			bd.typeOwner = sym.Qualified()
		}
		if g.lookupHere(bd.name) == nil {
			g.bind(bd)
		}
		return
	}
	if bd := g.local(name, n, kind, sub, g.parent, ""); bd != nil {
		g.pre[name.StartByte()] = bd
		if kind == graph.KindFunction {
			g.wrapInner(bd, bd.name)
		}
	}
}

func (g *tsWalker) hoistVars(s *ts.Node, ctr *graph.Symbol) {
	constant := g.hasToken(s, "const")
	for _, d := range g.named(s) {
		if g.typ(d) != "variable_declarator" {
			continue
		}
		name := g.name(d)
		value := g.field(d, "value")
		typ := g.typeQual(g.field(d, "type"))
		if typ == "" {
			typ = g.valueType(value)
		}
		module := g.requireModules(value)
		g.patternNames(name, func(id *ts.Node) {
			if ctr != nil {
				sym := ctr.Child(ids.Term(g.text(id)))
				if g.lookupHere(g.text(id)) == nil {
					g.bind(&binding{name: g.text(id), sym: sym.String(), typ: typ, module: module})
				}
				return
			}
			kind := graph.KindVariable
			if constant {
				kind = graph.KindConstant
			}
			if bd := g.local(id, d, kind, "", g.parent, typ); bd != nil {
				bd.module = module
				g.pre[id.StartByte()] = bd
				if value != nil && id == name && isFunctionValue(g.typ(value)) {
					g.wrapInner(bd, bd.name)
				}
			}
		})
	}
}

// patternNames calls f on each identifier a binding pattern declares.
func (g *tsWalker) patternNames(p *ts.Node, f func(id *ts.Node)) {
	switch g.typ(p) {
	case "identifier", "shorthand_property_identifier_pattern":
		f(p)
	case "object_pattern", "array_pattern", "rest_pattern":
		for _, c := range g.named(p) {
			g.patternNames(c, f)
		}
	case "pair_pattern":
		g.patternNames(g.field(p, "value"), f)
	case "assignment_pattern", "object_assignment_pattern":
		g.patternNames(g.field(p, "left"), f)
	}
}

// patternDefaults walks the default values and computed keys of a pattern.
func (g *tsWalker) patternDefaults(p *ts.Node) {
	switch g.typ(p) {
	case "object_pattern", "array_pattern", "rest_pattern":
		for _, c := range g.named(p) {
			g.patternDefaults(c)
		}
	case "pair_pattern":
		if k := g.field(p, "key"); g.typ(k) == "computed_property_name" {
			g.node(k, graph.RelRead)
		}
		g.patternDefaults(g.field(p, "value"))
	case "assignment_pattern", "object_assignment_pattern":
		g.patternDefaults(g.field(p, "left"))
		g.node(g.field(p, "right"), graph.RelRead)
	}
}

func (g *tsWalker) nsSegments(n *ts.Node) []*ts.Node {
	switch g.typ(n) {
	case "identifier":
		return []*ts.Node{n}
	case "nested_identifier", "member_expression":
		var out []*ts.Node
		for _, c := range g.named(n) {
			out = append(out, g.nsSegments(c)...)
		}
		return out
	case "property_identifier":
		return []*ts.Node{n}
	}
	return nil
}

// relativeTarget is the workspace-relative path a relative module
// specifier names, and false for a bare package or one outside the
// workspace.
func (g *tsWalker) relativeTarget(spec string) (string, bool) {
	if !(spec == "." || spec == ".." || strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../")) {
		return "", false
	}
	p := path.Clean(path.Join(g.dir, spec))
	if p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return "", false
	}
	return p, true
}

// modulesOf is the module names a relative specifier may name: the file
// itself and, when the specifier has no extension, its index file.
func (g *tsWalker) modulesOf(target, spec string) []string {
	root, _ := g.opts.tsRoot(target + "/x")
	rel, ok := under(root, target)
	if !ok {
		rel = target
	}
	mod := ids.TSModule(rel)
	out := []string{mod}
	if mod == rel && path.Base(rel) != "index" {
		out = append(out, rel+"/index")
	}
	_ = spec
	return out
}

func (g *tsWalker) sourceOf(n *ts.Node) (string, *ts.Node) {
	src := g.field(n, "source")
	if src == nil {
		return "", nil
	}
	if f := g.firstOf(src, "string_fragment"); f != nil {
		return g.text(f), f
	}
	return strings.Trim(g.text(src), "'\"`"), src
}

func (g *tsWalker) importBindings(n *ts.Node) {
	spec, _ := g.sourceOf(n)
	target, rel := g.relativeTarget(spec)
	var mods []string
	if rel {
		mods = g.modulesOf(target, spec)
	}
	quals := func(name string) []string {
		out := make([]string, len(mods))
		for i, m := range mods {
			out[i] = m + "." + name
		}
		return out
	}
	if rc := g.firstOf(n, "import_require_clause"); rc != nil {
		if id := g.firstOf(rc, "identifier"); id != nil {
			g.importedPkg(g.text(id), spec)
			g.bind(&binding{name: g.text(id), module: mods, external: !rel})
		}
		return
	}
	clause := g.firstOf(n, "import_clause")
	for _, c := range g.named(clause) {
		switch g.typ(c) {
		case "identifier":
			g.importedPkg(g.text(c), spec)
			g.importedRel(g.text(c), spec, "default")
			g.bind(&binding{name: g.text(c), quals: quals("default"), unique: rel, external: !rel})
		case "namespace_import":
			if id := g.firstOf(c, "identifier"); id != nil {
				g.importedPkg(g.text(id), spec)
				g.importedRel(g.text(id), spec, "")
				g.bind(&binding{name: g.text(id), module: mods, external: !rel})
			}
		case "named_imports":
			for _, sp := range g.named(c) {
				name := g.name(sp)
				if name == nil {
					continue
				}
				local := name
				if a := g.field(sp, "alias"); a != nil {
					local = a
				}
				orig := strings.Trim(g.text(name), "'\"")
				g.importedPkg(g.text(local), spec)
				g.importedRel(g.text(local), spec, orig)
				bd := &binding{name: g.text(local), quals: quals(orig), unique: rel, external: !rel}
				if len(bd.quals) > 0 {
					bd.typeOwner = bd.quals[0]
				}
				if orig != bd.name {
					bd.orig = orig
				}
				g.bind(bd)
			}
		}
	}
}

// moduleMention mentions the file a relative specifier names; a specifier
// written with a .js extension (as ESM TypeScript writes it) also tries the
// path without it, which finds the .ts source.
func (g *tsWalker) moduleMention(spec string, at *ts.Node, rel string) {
	target, ok := g.relativeTarget(spec)
	if !ok {
		return
	}
	g.b.Mention(graph.Mention{From: "", Kind: graph.MentionModule, Text: target, Rel: rel, Span: span(at),
		Suffixes: ids.TSExtensions})
	for _, ext := range []string{".js", ".jsx", ".mjs", ".cjs"} {
		if s, ok := strings.CutSuffix(target, ext); ok && s != "" {
			g.b.Mention(graph.Mention{From: "", Kind: graph.MentionModule, Text: s, Rel: rel, Span: span(at),
				Suffixes: ids.TSExtensions})
			break
		}
	}
}

// requireModules is the modules of a require("./x") value.
func (g *tsWalker) requireModules(v *ts.Node) []string {
	if g.typ(v) != "call_expression" {
		return nil
	}
	fn := g.field(v, "function")
	if g.typ(fn) != "identifier" || g.text(fn) != "require" {
		return nil
	}
	args := g.named(g.field(v, "arguments"))
	if len(args) != 1 || g.typ(args[0]) != "string" {
		return nil
	}
	spec := strings.Trim(g.text(args[0]), "'\"`")
	if t, ok := g.relativeTarget(spec); ok {
		return g.modulesOf(t, spec)
	}
	return nil
}

func (g *tsWalker) visibility(name string, exported bool, ctr *graph.Symbol) string {
	if exported || ctr == &g.modRoot && (g.script || g.exported[name]) {
		return graph.VisPublic
	}
	return graph.VisPrivate
}

func (g *tsWalker) tags(nodes ...*ts.Node) []string {
	var out []string
	for _, n := range nodes {
		if n == nil {
			continue
		}
		for _, c := range n.Children() {
			t := g.typ(c)
			switch {
			case !c.IsNamed() && tsModifiers[t]:
				out = append(out, t)
			case t == "accessibility_modifier" || t == "override_modifier":
				out = append(out, strings.TrimSpace(g.text(c)))
			case t == "decorator":
				name := ""
				for _, d := range g.named(c) {
					if g.typ(d) == "call_expression" {
						d = g.field(d, "function")
					}
					name = g.text(d)
					break
				}
				if name != "" {
					out = append(out, "@"+name)
				}
			}
		}
	}
	return out
}

func (g *tsWalker) sigUntil(start *ts.Node, n *ts.Node, bodyField string) string {
	end := n.EndByte()
	if b := g.field(n, bodyField); b != nil {
		end = b.StartByte()
	}
	return g.signature(start.StartByte(), end)
}

// stmt walks one statement. ctr is the module or namespace whose members
// its declarations are (nil inside a function); exported says it is the
// declaration of an export statement.
func (g *tsWalker) stmt(s *ts.Node, ctr *graph.Symbol, exported bool) {
	g.stmtWith(s, s, ctr, exported)
}

func (g *tsWalker) stmtWith(s, outer *ts.Node, ctr *graph.Symbol, exported bool) {
	if ctr == nil {
		g.node(s, graph.RelRead)
		return
	}
	saveFrom, saveParent := g.from, g.parent
	defer func() { g.from, g.parent = saveFrom, saveParent }()
	switch t := g.typ(s); t {
	case "export_statement":
		g.exportStmt(s, ctr)
	case "import_statement":
		g.importStmt(s)
	case "ambient_declaration":
		for _, c := range g.named(s) {
			g.stmtWith(c, outer, ctr, exported)
		}
	case "expression_statement":
		if c := g.named(s); len(c) == 1 && g.typ(c[0]) == "internal_module" {
			g.namespace(c[0], outer, ctr, exported)
			return
		}
		g.node(s, graph.RelRead)
	case "class_declaration", "abstract_class_declaration":
		g.classDecl(s, outer, ctr, exported)
	case "interface_declaration":
		g.interfaceDecl(s, outer, ctr, exported)
	case "type_alias_declaration":
		g.typeAlias(s, outer, ctr, exported)
	case "enum_declaration":
		g.enumDecl(s, outer, ctr, exported)
	case "function_declaration", "generator_function_declaration", "function_signature":
		g.functionDecl(s, outer, ctr, exported)
	case "lexical_declaration", "variable_declaration":
		g.varDecl(s, outer, ctr, exported)
	case "internal_module":
		g.namespace(s, outer, ctr, exported)
	case "module":
		// declare module "x" { … }: its contents are not this module's.
		if body := g.field(s, "body"); body != nil {
			g.push(false)
			for _, c := range g.statements(body, nil) {
				g.node(c, graph.RelRead)
			}
			g.pop()
		}
	default:
		g.node(s, graph.RelRead)
	}
}

func (g *tsWalker) importStmt(s *ts.Node) {
	spec, at := g.sourceOf(s)
	if at == nil {
		if rc := g.firstOf(s, "import_require_clause"); rc != nil {
			spec, at = g.sourceOf(rc)
		}
	}
	if at == nil {
		return
	}
	g.moduleMention(spec, at, graph.RelImport)
	target, ok := g.relativeTarget(spec)
	if !ok {
		return
	}
	mods := g.modulesOf(target, spec)
	if named := g.firstOf(g.firstOf(s, "import_clause"), "named_imports"); named != nil {
		for _, sp := range g.named(named) {
			if name := g.name(sp); name != nil {
				for _, m := range mods {
					g.qualified("", m+"."+strings.Trim(g.text(name), "'\""), graph.RelImport, name)
				}
			}
		}
	}
}

func (g *tsWalker) exportStmt(s *ts.Node, ctr *graph.Symbol) {
	if d := g.field(s, "declaration"); d != nil {
		g.stmtWith(d, s, ctr, true)
		return
	}
	spec, at := g.sourceOf(s)
	if at != nil {
		g.moduleMention(spec, at, graph.RelExports)
		target, ok := g.relativeTarget(spec)
		if ec := g.firstOf(s, "export_clause"); ec != nil && ok {
			mods := g.modulesOf(target, spec)
			for _, sp := range g.named(ec) {
				if name := g.name(sp); name != nil {
					for _, m := range mods {
						g.qualified("", m+"."+g.text(name), graph.RelExports, name)
					}
				}
			}
		}
		return
	}
	if ec := g.firstOf(s, "export_clause"); ec != nil {
		for _, sp := range g.named(ec) {
			if name := g.name(sp); name != nil {
				g.ident(name, graph.RelExports)
			}
		}
		return
	}
	if v := g.field(s, "value"); v != nil {
		switch g.typ(v) {
		case "class", "function_expression", "function", "generator_function", "arrow_function":
			if g.name(v) == nil {
				g.anonymousDefault(s, v, ctr)
				return
			}
		}
		g.node(v, graph.RelRead)
	}
}

// anonymousDefault declares `export default class {…}` and
// `export default function () {…}` under the name the checker gives them.
func (g *tsWalker) anonymousDefault(s, v *ts.Node, ctr *graph.Symbol) {
	at := s
	for _, c := range s.Children() {
		if g.typ(c) == "default" {
			at = c
		}
	}
	if g.typ(v) == "class" {
		sym := ctr.Child(ids.Type("default"))
		ss := sym.String()
		g.b.Decl(graph.Decl{Symbol: ss, Kind: graph.KindType, Subkind: "class", Name: "default",
			Visibility: graph.VisPublic, Span: span(at), Extent: span(s), Signature: g.sigUntil(s, v, "body"),
			Doc: g.doc(s), Tags: g.tags(s, v)})
		g.classBody(v, sym, ctr)
		return
	}
	sym := ctr.Child(ids.Method("default", "")).String()
	g.b.Decl(graph.Decl{Symbol: sym, Kind: graph.KindFunction, Name: "default", Visibility: graph.VisPublic,
		Span: span(at), Extent: span(s), Signature: g.sigUntil(s, v, "body"), Doc: g.doc(s), Tags: g.tags(s, v)})
	g.function(v, sym, sym)
}

func (g *tsWalker) declare(sym graph.Symbol, kind graph.DeclKind, sub string, name, n, outer *ts.Node, ctr *graph.Symbol, exported bool, parent, sig string) string {
	s := sym.String()
	g.b.Decl(graph.Decl{Symbol: s, Kind: kind, Subkind: sub, Name: g.text(name),
		Visibility: g.visibility(g.text(name), exported, ctr), Span: span(name), Extent: span(outer),
		Parent: parent, Signature: sig, Doc: g.doc(outer), Tags: g.tags(outer, n)})
	return s
}

func (g *tsWalker) ctrParent(ctr *graph.Symbol) string {
	if ctr == &g.modRoot {
		return ""
	}
	return ctr.String()
}

func (g *tsWalker) classDecl(n, outer *ts.Node, ctr *graph.Symbol, exported bool) {
	name := g.nameOf(n)
	if name == nil {
		g.node(n, graph.RelRead)
		return
	}
	sym := ctr.Child(ids.Type(g.text(name)))
	sub := "class"
	if g.typ(n) == "abstract_class_declaration" {
		sub = "abstract-class"
	}
	g.declare(sym, graph.KindType, sub, name, n, outer, ctr, exported, g.ctrParent(ctr), g.sigUntil(outer, n, "body"))
	g.classBody(n, sym, ctr)
}

// classBody walks a class's heritage and members, declaring the members of
// a class with a global symbol.
func (g *tsWalker) classBody(n *ts.Node, sym graph.Symbol, ctr *graph.Symbol) {
	ss := sym.String()
	saveClass := g.class
	g.class = &tsClass{qual: sym.Qualified()}
	var ctl bool
	g.class.route, ctl = g.controllerPrefix(n)
	g.class.scope = g.nestClass(n, ctl)
	if name := g.nameOf(n); name != nil && g.an.wrap.funcs[g.text(name)] && ctr == &g.modRoot {
		g.wrapClass(g.field(n, "body"), g.text(name))
	}
	g.from, g.parent = ss, ss
	g.push(false)
	g.typeParams(g.field(n, "type_parameters"))
	g.decorators(n)
	g.heritage(n, ss)
	body := g.field(n, "body")
	g.an.decos = g.an.decos[:0]
	for _, m := range g.statements(body, nil) {
		g.from, g.parent = ss, ss
		g.classMember(m, sym)
		if g.typ(m) == "decorator" {
			g.an.decos = append(g.an.decos, m)
		} else {
			g.an.decos = g.an.decos[:0]
		}
	}
	g.pop()
	g.class = saveClass
}

func (g *tsWalker) decorators(n *ts.Node) {
	for _, c := range n.Children() {
		if g.typ(c) == "decorator" {
			for _, d := range g.named(c) {
				g.node(d, graph.RelCall)
			}
		}
	}
}

func (g *tsWalker) heritage(n *ts.Node, from string) {
	h := g.firstOf(n, "class_heritage")
	if h == nil {
		// JavaScript: class A extends B has the heritage inline.
		h = n
	}
	g.heritageOf(h)
}

// heritageOf walks the extends and implements clauses among h's children.
func (g *tsWalker) heritageOf(h *ts.Node) {
	for _, c := range g.named(h) {
		switch g.typ(c) {
		case "extends_clause":
			for i := 0; i < c.ChildCount(); i++ {
				v := c.Child(i)
				if !v.IsNamed() || isComment(g.typ(v)) {
					continue
				}
				if c.FieldNameForChild(i, g.lang) == "type_arguments" || g.typ(v) == "type_arguments" {
					g.node(v, graph.RelTypeRef)
					continue
				}
				if g.class != nil && g.class.super == "" {
					g.class.super = g.exprOwner(v)
					g.class.superKey = g.typeKey(v)
				}
				if g.typ(v) == "identifier" {
					g.typeIdent(v, graph.RelInherits)
				} else {
					g.node(v, graph.RelInherits)
				}
			}
		case "implements_clause":
			for _, t := range g.named(c) {
				g.typeNode(t, graph.RelImplements)
			}
		case "extends_type_clause":
			for _, t := range g.named(c) {
				g.typeNode(t, graph.RelInherits)
			}
		}
	}
}

// exprOwner is the qualified name a heritage expression names, without
// emitting facts.
func (g *tsWalker) exprOwner(v *ts.Node) string {
	switch g.typ(v) {
	case "identifier", "type_identifier":
		if bd := g.lookup(g.text(v)); bd != nil {
			return bd.typeOwner
		}
	case "member_expression", "nested_type_identifier":
		obj := g.field(v, "object")
		if obj == nil {
			obj = g.field(v, "module")
		}
		prop := g.field(v, "property")
		if prop == nil {
			prop = g.name(v)
		}
		if g.typ(obj) == "identifier" {
			if bd := g.lookup(g.text(obj)); bd != nil {
				if len(bd.module) > 0 {
					return bd.module[0] + "." + g.text(prop)
				}
				if bd.typeOwner != "" {
					return bd.typeOwner + "." + g.text(prop)
				}
			}
		}
	case "generic_type":
		if c := g.named(v); len(c) > 0 {
			return g.exprOwner(c[0])
		}
	}
	return ""
}

// memberName is a class or interface member's name, "" for a computed one.
func (g *tsWalker) memberName(n *ts.Node) string {
	switch g.typ(n) {
	case "property_identifier", "private_property_identifier", "identifier", "type_identifier":
		return g.text(n)
	case "string":
		return strings.Trim(g.text(n), "'\"`")
	case "number":
		return g.text(n)
	}
	return ""
}

func (g *tsWalker) memberVis(n, name *ts.Node) string {
	if g.typ(name) == "private_property_identifier" {
		return graph.VisPrivate
	}
	if am := g.firstOf(n, "accessibility_modifier"); am != nil {
		return strings.TrimSpace(g.text(am))
	}
	return graph.VisPublic
}

func (g *tsWalker) classMember(m *ts.Node, cls graph.Symbol) {
	cs := cls.String()
	switch g.typ(m) {
	case "method_definition", "method_signature", "abstract_method_signature":
		name := g.name(m)
		mn := g.memberName(name)
		if mn == "" {
			g.node(name, graph.RelRead)
			g.function(m, cs, g.parent)
			return
		}
		var sym graph.Symbol
		kind, sub := graph.KindMethod, ""
		switch {
		case mn == "constructor" && !g.hasToken(m, "static"):
			sym, kind = cls.Child(ids.Method("constructor", "")), graph.KindConstructor
		case g.hasToken(m, "get"):
			sym, kind, sub = cls.Child(ids.Term(mn)), graph.KindProperty, "getter"
		case g.hasToken(m, "set"):
			sym, kind, sub = cls.Child(ids.Term(mn)), graph.KindProperty, "setter"
		default:
			sym = cls.Child(ids.Method(mn, ""))
		}
		s := sym.String()
		g.b.Decl(graph.Decl{Symbol: s, Kind: kind, Subkind: sub, Name: mn, Visibility: g.memberVis(m, name),
			Span: span(name), Extent: span(m), Parent: cs, Signature: g.sigUntil(m, m, "body"), Doc: g.doc(m),
			Tags: g.tags(m)})
		if g.class != nil && g.class.route != "" {
			g.from = s
			g.nestRoutes(m, g.an.decos)
		}
		g.decorators(m)
		if kind == graph.KindConstructor {
			g.parameterProperties(m, cls)
		}
		if g.class != nil && g.class.key != "" {
			g.an.wrap.next = g.class.key + "." + mn
		}
		g.function(m, s, s)
	case "public_field_definition", "field_definition":
		name := g.name(m)
		if name == nil {
			name = g.field(m, "property")
		}
		mn := g.memberName(name)
		g.decorators(m)
		if mn == "" {
			g.node(name, graph.RelRead)
		} else {
			s := cls.Child(ids.Term(mn)).String()
			g.b.Decl(graph.Decl{Symbol: s, Kind: graph.KindProperty, Name: mn, Visibility: g.memberVis(m, name),
				Span: span(name), Extent: span(m), Parent: cs, Signature: g.signature(m.StartByte(), m.EndByte()),
				Doc: g.doc(m), Tags: g.tags(m)})
			g.from, g.parent = s, s
		}
		g.typeNode(g.field(m, "type"), graph.RelTypeRef)
		g.push(true)
		g.node(g.field(m, "value"), graph.RelRead)
		g.pop()
	case "class_static_block":
		g.push(true)
		g.node(g.field(m, "body"), graph.RelRead)
		g.pop()
	default:
		g.node(m, graph.RelRead)
	}
}

// parameterProperties declares constructor(public x: T) parameters as
// properties of the class.
func (g *tsWalker) parameterProperties(m *ts.Node, cls graph.Symbol) {
	for _, p := range g.named(g.field(m, "parameters")) {
		if g.typ(p) != "required_parameter" && g.typ(p) != "optional_parameter" {
			continue
		}
		if g.firstOf(p, "accessibility_modifier") == nil && !g.hasToken(p, "readonly") {
			continue
		}
		id := g.field(p, "pattern")
		if g.typ(id) != "identifier" {
			continue
		}
		vis := graph.VisPublic
		if am := g.firstOf(p, "accessibility_modifier"); am != nil {
			vis = strings.TrimSpace(g.text(am))
		}
		g.b.Decl(graph.Decl{Symbol: cls.Child(ids.Term(g.text(id))).String(), Kind: graph.KindProperty,
			Subkind: "parameter-property", Name: g.text(id), Visibility: vis, Span: span(id), Extent: span(p),
			Parent: cls.String(), Signature: g.signature(p.StartByte(), p.EndByte()), Tags: g.tags(p)})
	}
}

func (g *tsWalker) interfaceDecl(n, outer *ts.Node, ctr *graph.Symbol, exported bool) {
	name := g.nameOf(n)
	if name == nil {
		g.node(n, graph.RelRead)
		return
	}
	sym := ctr.Child(ids.Type(g.text(name)))
	ss := g.declare(sym, graph.KindInterface, "interface", name, n, outer, ctr, exported, g.ctrParent(ctr),
		g.sigUntil(outer, n, "body"))
	g.from, g.parent = ss, ss
	g.push(false)
	g.typeParams(g.field(n, "type_parameters"))
	g.heritage(n, ss)
	g.objectMembers(g.field(n, "body"), &sym)
	g.pop()
}

// objectMembers walks an interface body or object type; with owner set its
// property and method signatures are declared as members of owner.
func (g *tsWalker) objectMembers(body *ts.Node, owner *graph.Symbol) {
	for _, m := range g.statements(body, nil) {
		switch g.typ(m) {
		case "property_signature", "method_signature":
			name := g.name(m)
			mn := g.memberName(name)
			if owner == nil || mn == "" {
				g.node(m, graph.RelTypeRef)
				continue
			}
			kind, d := graph.KindProperty, ids.Term(mn)
			if g.typ(m) == "method_signature" {
				kind, d = graph.KindMethod, ids.Method(mn, "")
			}
			os := owner.String()
			s := owner.Child(d).String()
			g.b.Decl(graph.Decl{Symbol: s, Kind: kind, Name: mn, Visibility: graph.VisPublic, Span: span(name),
				Extent: span(m), Parent: os, Signature: g.signature(m.StartByte(), m.EndByte()), Doc: g.doc(m),
				Tags: g.tags(m)})
			g.from = s
			g.node(m, graph.RelTypeRef)
			g.from = os
		default:
			g.node(m, graph.RelTypeRef)
		}
	}
}

func (g *tsWalker) typeAlias(n, outer *ts.Node, ctr *graph.Symbol, exported bool) {
	name := g.nameOf(n)
	if name == nil {
		g.node(n, graph.RelRead)
		return
	}
	sym := ctr.Child(ids.Type(g.text(name)))
	ss := g.declare(sym, graph.KindType, "alias", name, n, outer, ctr, exported, g.ctrParent(ctr),
		g.signature(outer.StartByte(), n.EndByte()))
	g.from, g.parent = ss, ss
	g.push(false)
	g.typeParams(g.field(n, "type_parameters"))
	g.typeNode(g.field(n, "value"), graph.RelTypeRef)
	g.pop()
}

func (g *tsWalker) enumDecl(n, outer *ts.Node, ctr *graph.Symbol, exported bool) {
	name := g.nameOf(n)
	if name == nil {
		g.node(n, graph.RelRead)
		return
	}
	sym := ctr.Child(ids.Type(g.text(name)))
	ss := g.declare(sym, graph.KindEnum, "enum", name, n, outer, ctr, exported, g.ctrParent(ctr),
		g.sigUntil(outer, n, "body"))
	g.enumMembers(g.field(n, "body"), &sym, ss)
}

func (g *tsWalker) enumMembers(body *ts.Node, sym *graph.Symbol, parent string) {
	for _, m := range g.named(body) {
		var name, value *ts.Node
		switch g.typ(m) {
		case "property_identifier", "string", "identifier":
			name = m
		case "enum_assignment":
			name, value = g.name(m), g.field(m, "value")
		default:
			g.node(m, graph.RelRead)
			continue
		}
		mn := g.memberName(name)
		if mn != "" && sym != nil {
			s := sym.Child(ids.Term(mn)).String()
			g.b.Decl(graph.Decl{Symbol: s, Kind: graph.KindConstant, Subkind: "enum-member", Name: mn,
				Visibility: graph.VisPublic, Span: span(name), Extent: span(m), Parent: parent,
				Signature: g.signature(m.StartByte(), m.EndByte()), Doc: g.doc(m)})
			g.from = s
		}
		g.node(value, graph.RelRead)
		g.from = parent
	}
}

func (g *tsWalker) functionDecl(n, outer *ts.Node, ctr *graph.Symbol, exported bool) {
	name := g.nameOf(n)
	if name == nil {
		g.node(n, graph.RelRead)
		return
	}
	sym := ctr.Child(ids.Method(g.text(name), ""))
	sub := ""
	if g.typ(n) == "generator_function_declaration" {
		sub = "generator"
	} else if g.typ(n) == "function_signature" {
		sub = "signature"
	}
	ss := g.declare(sym, graph.KindFunction, sub, name, n, outer, ctr, exported, g.ctrParent(ctr),
		g.sigUntil(outer, n, "body"))
	if ctr == &g.modRoot && g.an.wrap.funcs[g.text(name)] {
		g.an.wrap.next = g.modKey() + "#" + g.text(name)
	}
	g.function(n, ss, ss)
}

var functionSubkind = map[string]string{
	"arrow_function": "arrow", "function_expression": "function", "function": "function",
	"generator_function": "generator",
}

func isFunctionValue(t string) bool {
	switch t {
	case "arrow_function", "function_expression", "function", "generator_function":
		return true
	}
	return false
}

func (g *tsWalker) varDecl(n, outer *ts.Node, ctr *graph.Symbol, exported bool) {
	constant := g.hasToken(n, "const")
	for _, d := range g.named(n) {
		if g.typ(d) != "variable_declarator" {
			g.node(d, graph.RelRead)
			continue
		}
		name := g.name(d)
		value := g.field(d, "value")
		g.declarator(name, value, constant)
		first := ""
		g.patternNames(name, func(id *ts.Node) {
			kind, sub := graph.KindVariable, ""
			if constant {
				kind = graph.KindConstant
			}
			if value != nil && isFunctionValue(g.typ(value)) && id == name {
				kind, sub = graph.KindFunction, functionSubkind[g.typ(value)]
			}
			extent := d
			if len(g.named(n)) == 1 {
				extent = outer
			}
			end := d.EndByte()
			if value != nil && isFunctionValue(g.typ(value)) {
				if b := g.field(value, "body"); b != nil && g.typ(b) == "statement_block" {
					end = b.StartByte()
				}
			}
			kw := ""
			if outer != n || len(g.named(n)) > 0 {
				kw = g.signature(outer.StartByte(), d.StartByte()) + " "
			}
			s := ctr.Child(ids.Term(g.text(id))).String()
			g.b.Decl(graph.Decl{Symbol: s, Kind: kind, Subkind: sub, Name: g.text(id),
				Visibility: g.visibility(g.text(id), exported, ctr), Span: span(id), Extent: span(extent),
				Parent: g.ctrParent(ctr), Signature: kw + g.signature(d.StartByte(), end), Doc: g.doc(outer),
				Tags: g.tags(outer, n)})
			if first == "" {
				first = s
			}
		})
		if first != "" {
			g.from, g.parent = first, first
		}
		g.patternDefaults(name)
		g.typeNode(g.field(d, "type"), graph.RelTypeRef)
		g.push(true)
		if ctr == &g.modRoot && value != nil && isFunctionValue(g.typ(value)) && g.typ(name) == "identifier" && g.an.wrap.funcs[g.text(name)] {
			g.an.wrap.next = g.modKey() + "#" + g.text(name)
		}
		g.node(value, graph.RelRead)
		g.pop()
	}
}

func (g *tsWalker) namespace(n, outer *ts.Node, ctr *graph.Symbol, exported bool) {
	segs := g.nsSegments(g.nameOf(n))
	body := g.field(n, "body")
	if len(segs) == 0 {
		g.node(body, graph.RelRead)
		return
	}
	sym := *ctr
	parent := g.ctrParent(ctr)
	for i, seg := range segs {
		sym = sym.Child(ids.Namespace(g.text(seg)))
		vis := graph.VisPublic
		if i == 0 {
			vis = g.visibility(g.text(seg), exported, ctr)
		}
		g.b.Decl(graph.Decl{Symbol: sym.String(), Kind: graph.KindModule, Subkind: "namespace", Name: g.text(seg),
			Visibility: vis, Span: span(seg), Extent: span(outer), Parent: parent,
			Signature: g.sigUntil(outer, n, "body"), Doc: g.doc(outer), Tags: g.tags(outer, n)})
		parent = sym.String()
	}
	if body == nil {
		return
	}
	inner := sym
	g.from, g.parent = parent, parent
	g.push(false)
	g.block(g.statements(body, nil), &inner)
	g.pop()
}

func (g *tsWalker) typeParams(list *ts.Node) {
	var rest []*ts.Node
	for _, p := range g.named(list) {
		if g.typ(p) != "type_parameter" {
			continue
		}
		if name := g.name(p); name != nil {
			if bd := g.local(name, p, graph.KindParameter, "type-parameter", g.parent, ""); bd != nil {
				bd.typeOwner = ""
			}
		}
		for i := 0; i < p.ChildCount(); i++ {
			if c := p.Child(i); c.IsNamed() && p.FieldNameForChild(i, g.lang) != "name" {
				rest = append(rest, c)
			}
		}
	}
	for _, c := range rest {
		g.typeNode(c, graph.RelTypeRef)
	}
}

// function walks a function's type parameters, parameters, return type and
// body; sym is its symbol (From of what it uses), parent the declaration
// its locals belong to.
func (g *tsWalker) function(n *ts.Node, from, parent string) {
	saveFrom, saveParent := g.from, g.parent
	if from != "" {
		g.from = from
	}
	if parent != "" {
		g.parent = parent
	}
	if restore := g.wrapEnter(n); restore != nil {
		defer restore()
	}
	g.push(true)
	if name := g.name(n); name != nil && (g.typ(n) == "function_expression" || g.typ(n) == "function" ||
		g.typ(n) == "generator_function") {
		g.local(name, n, graph.KindFunction, "", g.parent, "")
	}
	g.typeParams(g.field(n, "type_parameters"))
	if p := g.field(n, "parameter"); p != nil {
		g.local(p, p, graph.KindParameter, "", g.parent, "")
	}
	g.params(g.field(n, "parameters"))
	g.typeNode(g.field(n, "return_type"), graph.RelTypeRef)
	if restore := g.pluginParam(n); restore != nil {
		defer restore()
	}
	if body := g.field(n, "body"); body != nil {
		if g.typ(body) == "statement_block" {
			g.block(g.statements(body, nil), nil)
		} else {
			g.node(body, graph.RelRead)
		}
	}
	g.pop()
	g.from, g.parent = saveFrom, saveParent
}

func (g *tsWalker) params(list *ts.Node) {
	for _, p := range g.named(list) {
		pattern, typ, value := p, (*ts.Node)(nil), (*ts.Node)(nil)
		switch g.typ(p) {
		case "required_parameter", "optional_parameter":
			pattern, typ, value = g.field(p, "pattern"), g.field(p, "type"), g.field(p, "value")
			g.decorators(p)
		case "assignment_pattern":
			pattern, value = g.field(p, "left"), g.field(p, "right")
		}
		g.typeNode(typ, graph.RelTypeRef)
		env := g.envParam(pattern, typ, value)
		g.node(value, graph.RelRead)
		g.patternDefaults(pattern)
		t := g.typeQual(typ)
		g.patternNames(pattern, func(id *ts.Node) {
			if bd := g.local(id, p, graph.KindParameter, "", g.parent, t); bd != nil && env {
				bd.env = true
			}
		})
	}
}

// typeQual is the qualified name of the class or interface a type
// annotation names.
func (g *tsWalker) typeQual(t *ts.Node) string {
	switch g.typ(t) {
	case "type_annotation":
		if c := g.named(t); len(c) == 1 {
			return g.typeQual(c[0])
		}
	case "type_identifier", "identifier":
		if bd := g.lookup(g.text(t)); bd != nil {
			return bd.typeOwner
		}
	case "generic_type", "nested_type_identifier":
		return g.exprOwner(t)
	}
	return ""
}

// valueType is the class a value's syntax says it is an instance of.
func (g *tsWalker) valueType(v *ts.Node) string {
	switch g.typ(v) {
	case "new_expression":
		return g.exprOwner(g.field(v, "constructor"))
	case "as_expression", "satisfies_expression":
		for _, c := range g.named(v)[1:] {
			return g.typeQual(c)
		}
	case "parenthesized_expression":
		if c := g.named(v); len(c) == 1 {
			return g.valueType(c[0])
		}
	}
	return ""
}

func (g *tsWalker) children(n *ts.Node) {
	for _, c := range n.Children() {
		if c.IsNamed() {
			g.node(c, graph.RelRead)
		}
	}
}

// typeNode walks a type expression.
func (g *tsWalker) typeNode(n *ts.Node, rel string) {
	if n == nil {
		return
	}
	switch g.typ(n) {
	case "type_identifier":
		g.typeIdent(n, rel)
	case "identifier":
		g.ident(n, rel)
	case "nested_type_identifier", "member_expression":
		g.nestedType(n, rel)
	case "generic_type", "type_annotation", "expression_with_type_arguments":
		for i, c := range g.named(n) {
			if i == 0 {
				g.typeNode(c, rel)
			} else {
				g.node(c, graph.RelTypeRef)
			}
		}
	default:
		g.node(n, graph.RelTypeRef)
	}
}

func (g *tsWalker) typeIdent(n *ts.Node, rel string) {
	name := g.text(n)
	if bd := g.lookup(name); bd != nil {
		g.use(g.from, bd, rel, n, graph.KindType, graph.KindInterface, graph.KindEnum)
		return
	}
	if tsGlobalTypes[name] {
		return
	}
	g.uniqueName(g.from, name, rel, n, graph.KindType, graph.KindInterface, graph.KindEnum)
}

// nestedType walks ns.T (a type) or a.b (in a heritage clause).
func (g *tsWalker) nestedType(n *ts.Node, rel string) {
	if g.typ(n) == "member_expression" {
		g.node(n, rel)
		return
	}
	mod, name := g.field(n, "module"), g.name(n)
	if mod == nil || name == nil {
		g.children(n)
		return
	}
	if g.typ(mod) == "identifier" {
		if bd := g.lookup(g.text(mod)); bd != nil {
			g.use(g.from, bd, graph.RelReference, mod)
			switch {
			case len(bd.module) > 0:
				for _, m := range bd.module {
					g.qualified(g.from, m+"."+g.text(name), rel, name)
				}
				return
			case bd.typeOwner != "":
				g.member(g.from, bd.typeOwner, g.text(name), rel, name)
				return
			}
		}
	} else {
		g.typeNode(mod, graph.RelReference)
	}
	g.uniqueName(g.from, g.text(name), rel, name, graph.KindType, graph.KindInterface, graph.KindEnum)
}

func (g *tsWalker) ident(n *ts.Node, rel string) {
	name := g.text(n)
	if bd := g.lookup(name); bd != nil {
		g.use(g.from, bd, rel, n)
		return
	}
	if tsGlobals[name] {
		return
	}
	g.uniqueName(g.from, name, rel, n, graph.KindFunction, graph.KindVariable, graph.KindConstant,
		graph.KindType, graph.KindEnum, graph.KindModule)
}

// node walks a statement or expression inside a function, or code at the
// top of a module that declares nothing.
func (g *tsWalker) node(n *ts.Node, rel string) {
	if n == nil {
		return
	}
	switch t := g.typ(n); t {
	case "identifier", "shorthand_property_identifier":
		g.ident(n, rel)
	case "type_identifier":
		g.typeIdent(n, graph.RelTypeRef)
	case "nested_type_identifier":
		g.nestedType(n, graph.RelTypeRef)
	case "generic_type":
		g.typeNode(n, graph.RelTypeRef)
	case "string":
		for _, c := range n.Children() {
			if g.typ(c) == "string_fragment" {
				g.envWords(c)
			}
		}
		g.routeString(n)
	case "string_fragment", "regex":
		g.envWords(n)
	case "property_identifier", "private_property_identifier", "statement_identifier", "number",
		"comment", "true", "false", "null", "undefined", "this", "super", "predefined_type",
		"escape_sequence", "html_comment", "hash_bang_line", "jsx_text", "import":
	case "member_expression":
		g.memberExpr(n, rel)
	case "subscript_expression":
		g.envSubscript(n, rel)
		g.children(n)
	case "call_expression":
		fn := g.field(n, "function")
		args := g.field(n, "arguments")
		g.callAnchors(fn, args)
		g.wrapperCall(fn, args)
		if g.typ(fn) == "import" || g.typ(fn) == "identifier" && g.text(fn) == "require" && g.lookup("require") == nil {
			if a := g.named(args); len(a) == 1 && g.typ(a[0]) == "string" {
				if f := g.firstOf(a[0], "string_fragment"); f != nil {
					g.moduleMention(g.text(f), f, graph.RelImport)
				}
			}
		}
		g.node(fn, graph.RelCall)
		g.node(g.field(n, "type_arguments"), graph.RelTypeRef)
		g.node(args, graph.RelRead)
	case "new_expression":
		g.node(g.field(n, "constructor"), graph.RelCall)
		g.node(g.field(n, "type_arguments"), graph.RelTypeRef)
		g.node(g.field(n, "arguments"), graph.RelRead)
	case "arrow_function", "function_expression", "function", "generator_function":
		g.function(n, "", "")
	case "method_definition":
		g.node(g.name(n), graph.RelRead)
		g.function(n, "", "")
	case "class":
		g.localClass(n, false)
	case "class_declaration", "abstract_class_declaration":
		g.localClass(n, true)
	case "function_declaration", "generator_function_declaration":
		parent := g.parent
		if name := g.name(n); name != nil {
			if bd := g.pre[name.StartByte()]; bd != nil {
				parent = bd.sym
				g.an.wrap.next = g.an.wrap.inner[bd]
			} else if bd := g.local(name, n, graph.KindFunction, "", g.parent, ""); bd != nil {
				parent = bd.sym
			}
		}
		g.function(n, "", parent)
	case "interface_declaration", "type_alias_declaration", "enum_declaration":
		if name := g.name(n); name != nil && g.pre[name.StartByte()] == nil {
			g.local(name, n, graph.KindType, strings.TrimSuffix(t, "_declaration"), g.parent, "")
		}
		g.push(false)
		g.typeParams(g.field(n, "type_parameters"))
		for i := 0; i < n.ChildCount(); i++ {
			c := n.Child(i)
			switch n.FieldNameForChild(i, g.lang) {
			case "name", "type_parameters":
				continue
			}
			if c.IsNamed() {
				if t == "enum_declaration" {
					g.enumMembers(c, nil, g.parent)
				} else {
					g.typeNode(c, graph.RelTypeRef)
				}
			}
		}
		g.pop()
	case "statement_block", "class_static_block":
		g.push(false)
		g.block(g.statements(n, nil), nil)
		g.pop()
	case "for_statement", "for_in_statement":
		g.push(false)
		if t == "for_in_statement" {
			left := g.field(n, "left")
			g.node(g.field(n, "right"), graph.RelRead)
			if g.field(n, "kind") != nil || g.hasToken(n, "const") || g.hasToken(n, "let") || g.hasToken(n, "var") {
				g.patternDefaults(left)
				g.patternNames(left, func(id *ts.Node) { g.local(id, n, graph.KindVariable, "", g.parent, "") })
			} else {
				g.node(left, graph.RelWrite)
			}
			g.node(g.field(n, "body"), graph.RelRead)
		} else {
			g.children(n)
		}
		g.pop()
	case "catch_clause":
		g.push(false)
		if p := g.field(n, "parameter"); p != nil {
			g.patternDefaults(p)
			g.patternNames(p, func(id *ts.Node) { g.local(id, p, graph.KindVariable, "", g.parent, "") })
		}
		g.typeNode(g.field(n, "type"), graph.RelTypeRef)
		g.node(g.field(n, "body"), graph.RelRead)
		g.pop()
	case "lexical_declaration", "variable_declaration":
		g.localVars(n)
	case "assignment_expression", "augmented_assignment_expression":
		left := g.field(n, "left")
		switch g.typ(left) {
		case "object_pattern", "array_pattern":
			g.patternDefaults(left)
			g.patternNames(left, func(id *ts.Node) { g.ident(id, graph.RelWrite) })
		default:
			g.node(left, graph.RelWrite)
		}
		g.node(g.field(n, "right"), graph.RelRead)
	case "update_expression":
		for _, c := range g.named(n) {
			g.node(c, graph.RelWrite)
		}
	case "parenthesized_expression", "non_null_expression":
		for _, c := range g.named(n) {
			g.node(c, rel)
		}
	case "pair":
		switch k := g.field(n, "key"); g.typ(k) {
		case "computed_property_name", "string":
			g.node(k, graph.RelRead)
		case "property_identifier":
			g.envWords(k)
		}
		g.node(g.field(n, "value"), graph.RelRead)
	case "jsx_opening_element", "jsx_self_closing_element":
		name := g.name(n)
		switch {
		case g.typ(name) == "identifier" && capitalized(g.text(name)):
			g.ident(name, graph.RelCall)
		case g.typ(name) == "member_expression" || g.typ(name) == "nested_identifier":
			g.node(name, graph.RelCall)
		}
		for i := 0; i < n.ChildCount(); i++ {
			if c := n.Child(i); c.IsNamed() && n.FieldNameForChild(i, g.lang) != "name" {
				g.node(c, graph.RelRead)
			}
		}
	case "jsx_closing_element":
	case "jsx_attribute":
		for _, c := range g.named(n) {
			if g.typ(c) != "property_identifier" && g.typ(c) != "jsx_namespace_name" {
				g.node(c, graph.RelRead)
			}
		}
	case "labeled_statement":
		g.node(g.field(n, "body"), graph.RelRead)
	case "break_statement", "continue_statement":
	case "required_parameter", "optional_parameter":
		// A parameter of a function type: only its type.
		g.typeNode(g.field(n, "type"), graph.RelTypeRef)
	case "property_signature", "method_signature", "index_signature", "call_signature", "construct_signature":
		for i := 0; i < n.ChildCount(); i++ {
			if c := n.Child(i); c.IsNamed() && n.FieldNameForChild(i, g.lang) != "name" {
				g.node(c, graph.RelTypeRef)
			}
		}
	case "import_statement", "export_statement":
		g.stmt(n, &g.modRoot, false)
	case "array", "object":
		g.routeRow(n)
		g.children(n)
	default:
		g.children(n)
	}
}

func (g *tsWalker) localVars(n *ts.Node) {
	constant := g.hasToken(n, "const")
	for _, d := range g.named(n) {
		if g.typ(d) != "variable_declarator" {
			g.node(d, graph.RelRead)
			continue
		}
		name := g.name(d)
		value := g.field(d, "value")
		g.declarator(name, value, constant)
		ty := g.field(d, "type")
		g.wrapVar(name, ty, value)
		g.typeNode(ty, graph.RelTypeRef)
		if value != nil && isFunctionValue(g.typ(value)) && g.typ(name) == "identifier" {
			g.an.wrap.next = g.an.wrap.inner[g.pre[name.StartByte()]]
		}
		g.node(value, graph.RelRead)
		g.patternDefaults(name)
		typ := g.typeQual(ty)
		if typ == "" {
			typ = g.valueType(value)
		}
		g.patternNames(name, func(id *ts.Node) {
			if bd := g.pre[id.StartByte()]; bd != nil {
				return
			}
			kind := graph.KindVariable
			if constant {
				kind = graph.KindConstant
			}
			g.local(id, d, kind, "", g.parent, typ)
		})
	}
}

// localClass walks a class declared inside a function or a class
// expression: a local symbol whose members get no declarations.
func (g *tsWalker) localClass(n *ts.Node, declaration bool) {
	parent := g.parent
	if name := g.name(n); name != nil {
		bd := g.pre[name.StartByte()]
		if bd == nil {
			if !declaration {
				g.push(false)
				defer g.pop()
			}
			bd = g.local(name, n, graph.KindType, "class", g.parent, "")
		}
		if bd != nil {
			parent = bd.sym
		}
	}
	saveClass, saveParent := g.class, g.parent
	g.class = &tsClass{}
	g.parent = parent
	g.push(false)
	g.typeParams(g.field(n, "type_parameters"))
	g.decorators(n)
	g.heritage(n, g.from)
	for _, m := range g.statements(g.field(n, "body"), nil) {
		switch g.typ(m) {
		case "method_definition", "method_signature", "abstract_method_signature":
			g.node(g.name(m), graph.RelRead)
			g.decorators(m)
			g.function(m, "", "")
		case "public_field_definition", "field_definition":
			g.decorators(m)
			g.typeNode(g.field(m, "type"), graph.RelTypeRef)
			g.push(true)
			g.node(g.field(m, "value"), graph.RelRead)
			g.pop()
		default:
			g.node(m, graph.RelRead)
		}
	}
	g.pop()
	g.class, g.parent = saveClass, saveParent
}

func (g *tsWalker) memberExpr(n *ts.Node, rel string) {
	obj, prop := g.field(n, "object"), g.field(n, "property")
	if prop == nil || (g.typ(prop) != "property_identifier" && g.typ(prop) != "private_property_identifier") {
		g.children(n)
		return
	}
	name := g.text(prop)
	g.envMember(obj, prop, rel)
	g.globalMember(obj, prop, rel)
	owner, mods := g.ownerOf(obj)
	switch {
	case len(mods) > 0:
		for _, m := range mods {
			g.qualified(g.from, m+"."+name, rel, prop)
		}
	case owner != "":
		g.member(g.from, owner, name, rel, prop)
	default:
		g.uniqueName(g.from, name, rel, prop, graph.KindMethod, graph.KindProperty, graph.KindConstant)
	}
}

// ownerOf emits the facts of a member access's object and returns the
// qualified owner type when syntax says, or the modules of a namespace
// import.
func (g *tsWalker) ownerOf(obj *ts.Node) (string, []string) {
	switch g.typ(obj) {
	case "this":
		if g.class != nil {
			return g.class.qual, nil
		}
	case "super":
		if g.class != nil {
			return g.class.super, nil
		}
	case "identifier":
		name := g.text(obj)
		bd := g.lookup(name)
		if bd == nil {
			g.ident(obj, graph.RelRead)
			return "", nil
		}
		if len(bd.module) > 0 {
			return "", bd.module
		}
		g.use(g.from, bd, graph.RelRead, obj)
		if bd.typeOwner != "" {
			return bd.typeOwner, nil
		}
		return bd.typ, nil
	case "new_expression":
		g.node(obj, graph.RelRead)
		return g.valueType(obj), nil
	case "parenthesized_expression":
		if c := g.named(obj); len(c) == 1 {
			return g.ownerOf(c[0])
		}
	}
	g.node(obj, graph.RelRead)
	return "", nil
}
