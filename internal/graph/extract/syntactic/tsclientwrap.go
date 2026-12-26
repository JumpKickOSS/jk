package syntactic

import (
	"bytes"
	"slices"
	"strings"

	ts "github.com/odvcencio/gotreesitter"

	"jumpkick.build/jk/internal/graph"
)

// TypeScript's and JavaScript's client wrappers (clientwrap.go): a function of the module (a
// function declaration, a const arrow or function) or a method of a class of the module whose
// parameter it makes a request's URL end in, through fetch (or a fetch passed in: fetchImpl,
// fetchFn, a name ending in Fetch), an HTTP client of the file, or another wrapper; a call of one
// with a path. A wrapper's key is "ts:<module>#<function>#i" or "ts:<module>#<Class>.<method>#i";
// a callee is a function or class of the module, one imported from a relative module (by name or
// through a namespace), this (a method of the class), a field of the class whose type or value
// the syntax names (a field's type, a parameter property's, this.x = new X() or a typed
// parameter), or a variable of the function made with new X() or typed X. A field's URL is the
// value the class gives it (a field's initializer, this.base = config.apiUrl + "/api" in the
// constructor); a variable of the function holds the URL it is declared with. An HTTP client
// instance a module makes (axios.create, ky.create) is a wrapper of its verbs for the modules
// that import it. A method a class inherits (this.get in a class that extends another, of this
// module or one imported) is the extended class's; a default export's wrappers are also keyed as
// "<module>#default.…", which its importers name. Not read: a wrapper of an object literal's
// method, a client passed as a value of an untyped parameter, a method inherited through more
// than one other module's class.

// A function declared inside a wrapper context (a declaration, a const arrow or function) is a
// context of its own, keyed "<the context around it>~<name>": one that makes the calls of an API
// object it returns, by get and post functions of its own, is the common case.

// tsWrapFn is the wrapper context of the function being walked: its key, its parameters by name
// (their places) and the URL texts and wrapper types of its variables. The names of the context
// around it are seen from it; its own places start at base, so that a place says whose it is.
type tsWrapFn struct {
	key    string
	outer  *tsWrapFn
	base   int
	params []tsParam
	vals   map[string]string
	types  map[string]string
}

// maxParams bounds the parameters of one context a place can name.
const maxParams = 64

// owner is the context whose parameter is at place at, and its place there.
func (fn *tsWrapFn) owner(at int) (*tsWrapFn, int) {
	for fn.outer != nil && at < fn.base {
		fn = fn.outer
	}
	return fn, at - fn.base
}

// args is a call's arguments as fn's own parameters: another context's are none.
func (fn *tsWrapFn) args(args []wrapArg) []wrapArg {
	out := slices.Clone(args)
	for i, a := range out {
		if a.param < 0 {
			continue
		}
		out[i].param = -1
		if a.param >= fn.base && a.param < fn.base+maxParams {
			out[i].param = a.param - fn.base
		}
	}
	return out
}

// value is what name holds, by the innermost context that has it: a parameter, or a URL's text.
func (fn *tsWrapFn) value(name string) (string, bool) {
	for ; fn != nil; fn = fn.outer {
		for _, p := range fn.params {
			if string(p.name) == name {
				return paramMark(p.at), true
			}
		}
		if v, ok := fn.vals[name]; ok {
			return v, true
		}
	}
	return "", false
}

// tsParam is a parameter of a wrapper context: its name (the source's bytes) and place.
type tsParam struct {
	name []byte
	at   int
}

// param is the place of the parameter named name, false for none.
func (fn *tsWrapFn) param(name []byte) (int, bool) {
	for ; fn != nil; fn = fn.outer {
		for _, p := range fn.params {
			if bytes.Equal(p.name, name) {
				return p.at, true
			}
		}
		if _, ok := fn.vals[string(name)]; ok {
			return 0, false
		}
	}
	return 0, false
}

// takes reports whether fn, or a context around it, has a parameter.
func (fn *tsWrapFn) takes() bool {
	for ; fn != nil; fn = fn.outer {
		if len(fn.params) > 0 {
			return true
		}
	}
	return false
}

// forget drops a parameter given another value.
func (fn *tsWrapFn) forget(name []byte) {
	for ; fn != nil; fn = fn.outer {
		fn.params = slices.DeleteFunc(fn.params, func(p tsParam) bool { return bytes.Equal(p.name, name) })
	}
}

// tsWrapState is a file's client wrapper reading.
type tsWrapState struct {
	wraps   wrappers
	fn      *tsWrapFn
	next    string              // the key of the function about to be walked
	inner   map[*binding]string // the keys of the functions declared inside contexts
	funcs   map[string]bool     // the module's functions and classes by name
	clients []string            // the module's top-level variables, which may be client instances
	classes []*tsClass          // the module's classes walked
}

// fetchLike reports whether a callee's name is fetch's, or that of a fetch passed in.
func fetchLike(name []byte) bool {
	if len(name) < 5 {
		return false
	}
	if len(name) > 5 && bytes.HasSuffix(name, []byte("Fetch")) {
		return true
	}
	for _, f := range fetchNames {
		if bytes.EqualFold(name, f) {
			return true
		}
	}
	return false
}

var fetchNames = [][]byte{[]byte("fetch"), []byte("$fetch"), []byte("_fetch"), []byte("fetchimpl"), []byte("fetchfn"),
	[]byte("fetchfunc"), []byte("fetchfunction")}

// wrapDefs records the module's functions, classes and their methods as wrapper keys it may
// define, and its top-level variables.
func (g *tsWalker) wrapDefs(stmts []*ts.Node) {
	w := &g.an.wrap
	for _, s := range stmts {
		if g.typ(s) == "export_statement" {
			d := g.field(s, "declaration")
			if d == nil {
				d = g.field(s, "value") // export default class X {…}, as some grammars read it
			}
			if d == nil {
				continue
			}
			if g.hasToken(s, "default") {
				if n := g.name(d); n != nil {
					// Its importers name it "default": its wrappers are reached by that key too.
					w.wraps.aliases = append(w.wraps.aliases, [2]string{g.modKey() + "#" + g.text(n), g.modKey() + "#default"})
				}
			}
			s = d
		}
		switch g.typ(s) {
		case "function_declaration", "generator_function_declaration":
			if n := g.name(s); n != nil {
				g.wrapFunc(g.text(n))
			}
		case "class_declaration", "abstract_class_declaration":
			n := g.name(s)
			if n == nil {
				continue
			}
			g.wrapFunc(g.text(n)) // its methods are defined when it is walked (wrapClass)
		case "lexical_declaration", "variable_declaration":
			for _, d := range g.named(s) {
				if g.typ(d) != "variable_declarator" || g.typ(g.name(d)) != "identifier" {
					continue
				}
				name := g.text(g.name(d))
				if isFunctionValue(g.typ(g.field(d, "value"))) {
					g.wrapFunc(name)
				} else {
					w.clients = append(w.clients, name)
				}
			}
		}
	}
}

func (g *tsWalker) wrapFunc(name string) {
	w := &g.an.wrap
	if w.funcs == nil {
		w.funcs = map[string]bool{}
	}
	w.funcs[name] = true
	w.wraps.define(g.modKey() + "#" + name)
}

// typeKey is the wrapper key prefix of a class a type or constructor names: one of the module's,
// or one imported from a relative module.
func (g *tsWalker) typeKey(n *ts.Node) string {
	switch g.typ(n) {
	case "type_annotation":
		if c := g.named(n); len(c) == 1 {
			return g.typeKey(c[0])
		}
	case "generic_type":
		if c := g.named(n); len(c) > 0 {
			return g.typeKey(c[0])
		}
	case "type_identifier", "identifier":
		name := g.raw(n)
		if k := g.an.rel[string(name)]; strings.Contains(k, "#") {
			return k
		}
		if g.an.wrap.funcs[string(name)] {
			return g.modKey() + "#" + string(name)
		}
	case "nested_type_identifier", "member_expression":
		// ns.Client of a namespace import
		if c := g.named(n); len(c) == 2 && g.typ(c[0]) == "identifier" {
			if k := g.an.rel[g.text(c[0])]; k != "" && !strings.Contains(k, "#") {
				return k + "#" + g.text(c[1])
			}
		}
	}
	return ""
}

// newKey is the wrapper key prefix of the class a value is made as (new X(…)).
func (g *tsWalker) newKey(v *ts.Node) string {
	v = g.unwrap(v)
	if g.typ(v) == "new_expression" {
		return g.typeKey(g.field(v, "constructor"))
	}
	return ""
}

// wrapClass starts a module class's wrapper reading as it is walked: its key; what it gives its
// fields and its methods are read when first asked (classInfo).
func (g *tsWalker) wrapClass(body *ts.Node, name string) {
	g.class.key, g.class.body = g.modKey()+"#"+name, body
	g.an.wrap.classes = append(g.an.wrap.classes, g.class)
}

// classInfo is the class being walked, its methods defined as wrapper keys and the types and URL
// values it gives its fields read (field declarations, parameter properties and assignments to
// this.x in the constructor); nil outside a module class.
func (g *tsWalker) classInfo() *tsClass {
	c := g.class
	if c == nil || c.key == "" {
		return nil
	}
	if !c.read {
		g.readClass(c)
	}
	return c
}

func (g *tsWalker) readClass(c *tsClass) {
	c.read = true
	body := c.body
	set := func(field, typ, url string) {
		if typ != "" {
			if c.fields == nil {
				c.fields = map[string]string{}
			}
			c.fields[field] = typ
		}
		if url != "" && url != hole && strings.Contains(url, "/") {
			if c.urls == nil {
				c.urls = map[string]string{}
			}
			c.urls[field] = url
		}
	}
	for _, m := range g.statements(body, nil) {
		switch g.typ(m) {
		case "method_definition":
			if mn := g.memberName(g.name(m)); mn != "" {
				g.an.wrap.wraps.define(c.key + "." + mn)
			}
		}
		switch g.typ(m) {
		case "public_field_definition", "field_definition":
			n := g.name(m)
			if n == nil {
				n = g.field(m, "property")
			}
			f := g.memberName(n)
			if f == "" {
				continue
			}
			v := g.field(m, "value")
			t := g.typeKey(g.field(m, "type"))
			if t == "" && v != nil {
				t = g.newKey(v)
			}
			url := ""
			if v != nil && g.mayHoldPath(v, 3) {
				url = g.url(v)
			}
			set(f, t, url)
		case "method_definition":
			if g.memberName(g.name(m)) != "constructor" {
				continue
			}
			params := map[string]string{}
			for _, p := range g.named(g.field(m, "parameters")) {
				id := g.field(p, "pattern")
				if g.typ(id) != "identifier" {
					continue
				}
				t := g.typeKey(g.field(p, "type"))
				params[g.text(id)] = t
				if g.firstOf(p, "accessibility_modifier") != nil || g.hasToken(p, "readonly") {
					set(g.text(id), t, "")
				}
			}
			b := g.field(m, "body")
			for _, s := range g.statements(b, nil) {
				if g.typ(s) != "expression_statement" {
					continue
				}
				a := g.named(s)
				if len(a) != 1 || g.typ(a[0]) != "assignment_expression" {
					continue
				}
				l, r := g.field(a[0], "left"), g.unwrap(g.field(a[0], "right"))
				if g.typ(l) != "member_expression" {
					continue
				}
				obj, prop := memberParts(l)
				if g.typ(obj) != "this" {
					continue
				}
				t := g.newKey(r)
				if g.typ(r) == "identifier" {
					t = params[g.text(r)]
				}
				url := ""
				if g.mayHoldPath(r, 3) {
					url = g.url(r)
				}
				set(g.text(prop), t, url)
			}
		}
	}
}

// wrapEnter starts the wrapper context of a function about to be walked (n its node), when its
// key was set (wrapNext); a function inside one keeps the context it is in.
func (g *tsWalker) wrapEnter(n *ts.Node) func() {
	w := &g.an.wrap
	key := w.next
	w.next = ""
	if key == "" {
		return nil
	}
	save := w.fn
	fn := &tsWrapFn{key: key}
	if strings.Contains(key, "~") && save != nil {
		fn.outer, fn.base = save, save.base+maxParams
	}
	i := fn.base
	if list := g.field(n, "parameters"); list != nil {
		for k := 0; k < list.ChildCount(); k++ {
			p := list.Child(k)
			if !p.IsNamed() {
				continue
			}
			pattern, typ := p, (*ts.Node)(nil)
			switch g.typ(p) {
			case "required_parameter", "optional_parameter":
				pattern, typ = g.field(p, "pattern"), g.field(p, "type")
			case "assignment_pattern":
				pattern = g.field(p, "left")
			case "comment":
				continue
			}
			if g.typ(pattern) == "identifier" {
				name := g.raw(pattern)
				if string(name) == "this" {
					continue
				}
				fn.params = append(fn.params, tsParam{name, i})
				if typ != nil {
					if t := g.typeKey(typ); t != "" {
						fn.setType(string(name), t)
					}
				}
			}
			i++
		}
	} else if p := g.field(n, "parameter"); g.typ(p) == "identifier" { // x => …
		fn.params = []tsParam{{g.raw(p), fn.base}}
	}
	w.fn = fn
	return func() { w.fn = save }
}

func (fn *tsWrapFn) setType(name, key string) {
	if fn.types == nil {
		fn.types = map[string]string{}
	}
	fn.types[name] = key
}

// wrapVar records what a variable of a wrapper context is declared with: the URL it holds, the
// class it is made as.
func (g *tsWalker) wrapVar(name, typ, value *ts.Node) {
	fn := g.an.wrap.fn
	if fn == nil || g.typ(name) != "identifier" {
		return
	}
	if typ == nil && (value == nil || g.typ(g.unwrap(value)) != "new_expression" && !g.mayHoldPath(value, 3)) {
		if _, ok := fn.param(g.raw(name)); !ok {
			return // nothing a request is made with
		}
	}
	n := g.text(name)
	fn.forget(g.raw(name))
	if t := g.typeKey(typ); t != "" {
		fn.setType(n, t)
	} else if t := g.newKey(value); t != "" {
		fn.setType(n, t)
	}
	if value == nil {
		return
	}
	switch g.typ(g.unwrap(value)) {
	case "string", "template_string", "binary_expression", "identifier", "member_expression":
	default:
		return
	}
	if v := g.url(value); v != hole && strings.ContainsAny(v, "/"+markStart) {
		if fn.vals == nil {
			fn.vals = map[string]string{}
		}
		fn.vals[n] = v
	}
}

// wrapIdent is the URL text of an identifier of the wrapper context: a parameter, a variable.
func (g *tsWalker) wrapIdent(name string) (string, bool) {
	fn := g.an.wrap.fn
	if fn == nil {
		return "", false
	}
	return fn.value(name)
}

// wrapInner keys a function declared inside a wrapper context: bd its binding.
func (g *tsWalker) wrapInner(bd *binding, name string) {
	w := &g.an.wrap
	if w.fn == nil || bd == nil || w.inner[bd] != "" {
		return
	}
	k := w.fn.key + "~" + name
	for w.wraps.defined[k] { // another block's function of the name
		k += "'"
	}
	w.wraps.define(k)
	if w.inner == nil {
		w.inner = map[*binding]string{}
	}
	w.inner[bd] = k
}

// fieldURL is the URL text of this.x, the value the class gives the field.
func (g *tsWalker) fieldURL(n *ts.Node) (string, bool) {
	obj, prop := memberParts(n)
	if g.typ(obj) != "this" {
		return "", false
	}
	if c := g.classInfo(); c == nil || c.urls == nil {
		return "", false
	}
	v, ok := g.class.urls[g.text(prop)]
	return v, ok
}

// paramOf is the place of the wrapper context's parameter an expression is, -1 for none.
func (g *tsWalker) paramOf(n *ts.Node) int {
	fn := g.an.wrap.fn
	if fn == nil || n == nil {
		return -1
	}
	n = g.unwrap(n)
	if g.typ(n) != "identifier" {
		return -1
	}
	if i, ok := fn.param(g.raw(n)); ok {
		return i
	}
	return -1
}

// optionMethodParam is the parameter the method of a request's options is ({ method } or {
// method: m }), or the parameter the options are (the caller's options name the method); -1
// for none.
func (g *tsWalker) optionMethodParam(opts *ts.Node) int {
	if g.an.wrap.fn == nil {
		return -1
	}
	if g.typ(g.unwrap(opts)) == "identifier" {
		return g.paramOf(opts)
	}
	if g.typ(opts) != "object" {
		return -1
	}
	spread := -1
	for _, p := range g.named(opts) {
		switch g.typ(p) {
		case "spread_element": // { ...init, signal }: the caller's options name the method
			if c := g.named(p); len(c) == 1 && spread < 0 {
				spread = g.paramOf(c[0])
			}
		case "shorthand_property_identifier":
			if g.textIs(p, "method") {
				if i, ok := g.an.wrap.fn.param([]byte("method")); ok {
					return i
				}
			}
		case "pair":
			if g.textIs(g.field(p, "key"), "method") {
				return g.paramOf(g.field(p, "value"))
			}
		}
	}
	return spread
}

// calleeKey is the wrapper key prefix of the function or method a call names, "" for one that
// cannot be a wrapper of the workspace.
func (g *tsWalker) calleeKey(fn *ts.Node) string {
	fn = g.unwrap(fn)
	w := &g.an.wrap
	switch g.typ(fn) {
	case "identifier":
		name := g.text(fn)
		if g.boundInside(name) {
			if len(w.inner) > 0 {
				return w.inner[g.lookup(name)]
			}
			return "" // a parameter or local of the function, whatever the module names so
		}
		if k := g.an.rel[name]; strings.Contains(k, "#") {
			return k
		}
		if w.funcs[name] {
			return g.modKey() + "#" + name
		}
	case "member_expression":
		obj, prop := memberParts(fn)
		if g.typ(prop) != "property_identifier" {
			return ""
		}
		m := "." + g.text(prop)
		obj = g.unwrap(obj)
		switch g.typ(obj) {
		case "this":
			c := g.classInfo()
			if c == nil {
				break
			}
			if w.wraps.defined[c.key+m] {
				return c.key + m // a method of the class, not a field holding a function
			}
			// A method the class inherits: the class it extends, of this module or another.
			// One that the class gives a field of the name is no method; one the class it
			// extends does not define is no wrapper (no mount names it).
			if c.superKey != "" && c.fields[g.text(prop)] == "" && c.urls[g.text(prop)] == "" {
				if !strings.HasPrefix(c.superKey, g.modKey()+"#") || w.wraps.defined[c.superKey+m] {
					return c.superKey + m
				}
			}
		case "member_expression":
			o, f := memberParts(obj)
			if g.typ(o) != "this" {
				break
			}
			if c := g.classInfo(); c != nil {
				if k := c.fields[g.text(f)]; k != "" {
					return k + m
				}
			}
		case "identifier":
			name := g.text(obj)
			for f := w.fn; f != nil; f = f.outer {
				if k := f.types[name]; k != "" {
					return k + m
				}
			}
			if g.boundInside(name) {
				break
			}
			if k := g.an.rel[name]; k != "" {
				if !strings.Contains(k, "#") {
					return k + "#" + g.text(prop) // a namespace import's function
				}
				return k + m
			}
			if w.funcs[name] {
				return g.modKey() + "#" + name + m
			}
		}
	}
	return ""
}

// wrapperCall reads a call of a function that may be a client wrapper: an argument that is a
// request's path is a call of it, one ending in a parameter of the wrapper context makes the
// context a wrapper too.
func (g *tsWalker) wrapperCall(fn, arguments *ts.Node) {
	if arguments == nil || !g.mayCarryPath(arguments) {
		return
	}
	args := g.named(arguments)
	w := &g.an.wrap
	var texts []string
	for j, a := range args {
		switch g.typ(g.unwrap(a)) {
		case "string", "template_string":
			if !strings.Contains(g.text(a), "/") {
				continue
			}
		case "binary_expression", "member_expression":
		case "identifier":
			if w.fn == nil && g.an.consts[g.text(g.unwrap(a))] == "" {
				continue
			}
		default:
			continue
		}
		t := g.url(a)
		if !strings.ContainsAny(t, "/"+markStart) {
			continue
		}
		if texts == nil {
			texts = make([]string, len(args))
		}
		texts[j] = t
	}
	if texts == nil {
		return
	}
	k := g.calleeKey(fn)
	if k == "" {
		return
	}
	wargs := make([]wrapArg, len(args))
	for j, a := range args {
		wargs[j] = wrapArg{param: g.paramOf(a)}
		if s, _, ok := g.stringValue(a); ok && routeMethods[strings.ToUpper(s)] {
			wargs[j].method = strings.ToUpper(s)
		} else if g.typ(a) == "object" {
			if m := g.optionMethod(a, ""); m != "*" {
				wargs[j].method, wargs[j].none = m, m == ""
			}
		}
	}
	for j, t := range texts {
		if t == "" {
			continue
		}
		callee := k + "#" + itoa(j)
		if prefix, i, ok := endParam(t); ok && w.fn != nil {
			if !w.wraps.passes(callee, prefix) {
				continue
			}
			of, at := w.fn.owner(i)
			w.wraps.sinks = append(w.wraps.sinks, wrapSink{key: of.key + "#" + itoa(at), prefix: prefix, methodParam: -1,
				callee: callee, args: of.args(wargs), span: span(args[j])})
			if !strings.HasSuffix(prefix, "/") {
				continue
			}
		}
		if p := clientPath(unmark(t)); p != "" {
			w.wraps.calls = append(w.wraps.calls, wrapCall{callee: callee, path: p, args: wargs, from: g.from, span: span(args[j])})
		}
	}
}

// mayCarryPath reports, without allocating, whether a call's arguments may carry a request's path
// (mayHoldPath): first by their text, which names no '/', parameter, variable or constant of
// most calls.
func (g *tsWalker) mayCarryPath(arguments *ts.Node) bool {
	raw := g.raw(arguments)
	if bytes.IndexByte(raw, '/') >= 0 {
		return true
	}
	w := &g.an.wrap
	named := false
	if w.fn != nil {
		for f := w.fn; f != nil; f = f.outer {
			for _, p := range f.params {
				named = named || bytes.Contains(raw, p.name)
			}
			for v := range f.vals {
				named = named || bytes.Contains(raw, []byte(v))
			}
		}
	}
	named = named || g.class != nil && g.class.key != "" && bytes.Contains(raw, []byte("this."))
	if len(g.an.consts) > 64 {
		named = true
	} else {
		for k, v := range g.an.consts {
			named = named || strings.Contains(v, "/") && bytes.Contains(raw, []byte(k))
		}
	}
	if !named {
		return false
	}
	for i := 0; i < arguments.ChildCount(); i++ {
		if c := arguments.Child(i); c.IsNamed() && g.mayHoldPath(c, 3) {
			return true
		}
	}
	return false
}

// mayHoldPath reports, without allocating, whether an expression may hold a URL's path or a
// wrapper context's parameter: a string or template with a '/', a parameter, a variable or a
// field holding a URL, a string constant of the file, or + of one.
func (g *tsWalker) mayHoldPath(n *ts.Node, depth int) bool {
	w := &g.an.wrap
	switch g.typ(n) {
	case "string", "template_string":
		return bytes.IndexByte(g.raw(n), '/') >= 0 || g.typ(n) == "template_string" && w.fn.takes()
	case "identifier":
		name := g.raw(n)
		if w.fn != nil {
			if _, ok := w.fn.value(string(name)); ok {
				return true
			}
		}
		return g.an.consts[string(name)] != ""
	case "member_expression":
		obj, prop := memberParts(n)
		if g.typ(obj) != "this" {
			return false
		}
		c := g.classInfo()
		if c == nil || len(c.urls) == 0 {
			return false
		}
		_, ok := c.urls[string(g.raw(prop))]
		return ok
	case "binary_expression", "parenthesized_expression", "as_expression", "non_null_expression", "await_expression":
		if depth == 0 {
			return false
		}
		for i := 0; i < n.ChildCount(); i++ {
			if c := n.Child(i); c.IsNamed() && g.mayHoldPath(c, depth-1) {
				return true
			}
		}
	}
	return false
}

// requestSink records a request through a client whose URL text ends in a parameter of the
// wrapper context: the function wraps the client; true when it did (and the request is no
// request of its own unless the parameter is a whole segment).
func (g *tsWalker) requestSink(method string, methodParam int, text string, at *ts.Node) bool {
	fn := g.an.wrap.fn
	prefix, i, ok := endParam(text)
	if !ok || fn == nil {
		return false
	}
	of, at0 := fn.owner(i)
	absent := ""
	if methodParam >= 0 {
		absent = "GET" // what every client here makes of no options
		if method, methodParam = "", of.args([]wrapArg{{param: methodParam}})[0].param; methodParam < 0 {
			method = "*" // the function around names it
		}
	}
	g.an.wrap.wraps.sinks = append(g.an.wrap.wraps.sinks, wrapSink{key: of.key + "#" + itoa(at0), prefix: prefix, method: method,
		methodParam: methodParam, absent: absent, span: span(at)})
	return !strings.HasSuffix(prefix, "/")
}

// wrapEmit adds the file's client wrappers, the requests its calls of wrappers make, and the
// verbs of the client instances its top-level variables are.
func (g *tsWalker) wrapEmit() {
	w := &g.an.wrap
	if len(w.wraps.sinks)+len(w.wraps.calls) > 0 {
		for _, c := range w.classes {
			if !c.read {
				g.readClass(c) // its methods, which the calls of the file may name
			}
		}
	}
	w.wraps.emit(g.b)
	for _, name := range w.clients {
		r, ok := g.an.roles[name]
		if !ok || !r.client {
			continue
		}
		p, known := clientPrefix(r.prefix)
		for _, v := range []string{"get", "post", "put", "patch", "delete", "head", "options"} {
			g.b.Mount(graph.MountFact{Scope: g.modKey() + "#" + name + "." + v + "#0", Prefix: p, Unknown: !known,
				Method: tsVerbs[v], Client: true})
		}
	}
}
