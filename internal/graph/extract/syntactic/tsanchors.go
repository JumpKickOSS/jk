package syntactic

import (
	"bytes"
	"path"
	"strings"

	ts "github.com/odvcencio/gotreesitter"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/envconfig"
	"jumpkick.build/jk/internal/graph/extract/ids"
)

// The anchors of TypeScript and JavaScript code, read by syntax: what the program reads from the
// environment, the routes a server declares, and the routes a client requests. Every form is of
// the syntactic tier: a receiver's type is not checked, only how it was made in this file or which
// packages the file imports.
//
// Environment (graph.Declared): process.env.X and process.env["X"], import.meta.env.X (Vite's
// MODE, DEV, PROD, SSR and BASE_URL are not variables), Bun.env.X, Deno.env.get("X") (set: a
// definition), an assignment to one (a definition), destructuring ({ X, Y: y, Z = "" } =
// process.env) and an alias of the object (const env = process.env; env.X), a parameter among
// them when its default or its type says it is one (env: NodeJS.ProcessEnv = process.env). A
// name ConfigService reads (configService.get("DB_URL")), written as a variable, is an inferred
// mention: it links only to a variable some file sets or reads. So is a name written as one with
// an underscore in a string, a template's text, a regular expression or an object's key (an error
// message, a test's environment).
//
// Routes served (graph.Declared when the router was made in this file by a framework's constructor,
// graph.Inferred when only an import says the file uses one): Express, Koa's router, Fastify,
// Hono, Polka, Restify, hapi and Elysia method calls (app.get("/orders/:id", h), router.route("/x")
// .get(h), fastify.route({ method, url }), server.route({ method, path })), with a prefix the
// router was made with (new Router({ prefix }), new Hono().basePath(…)); Nest controllers
// (@Controller("orders") with @Get(":id")); Next.js route handlers (app/**/route.ts exporting GET,
// POST, …) and API routes (pages/api/**, any method). A prefix applied elsewhere (app.use("/api",
// router), Nest's setGlobalPrefix, a plugin's prefix) is a mount (tsmounts.go). Not read: routes
// built in a loop or from computed paths, and file routes of other frameworks.
//
// Clients (inferred route mentions): fetch, $fetch and ofetch, axios (axios(url), axios(config),
// axios.get, request), ky (ky(url), ky.get), Angular's HttpClient (this.http.get), and instances
// made in this file (axios.create({ baseURL }), ky.create or extend({ prefixUrl })) with their base
// joined. A URL is read from a string, a template literal and + concatenation: a computed segment
// is a variable, a computed base before '/' is dropped, as is a scheme and host, and a const of
// this file holding a string is read as its string. A request whose path is computed from its
// start, or names no literal segment, is not recorded. The method is the call's (fetch: GET, or
// the options' literal method; any method when the options are computed). A fetch passed in (a
// parameter, a field or a function named fetchImpl, $fetch, resilientFetch …) is fetch. A function
// or method that requests its parameter is a client wrapper (tsclientwrap.go): its calls, here or
// in a file importing it, request the path they pass under the wrapper's prefix.

// tsServerPkgs are the packages whose routers declare routes by method calls.
var tsServerPkgs = setOf("express", "fastify", "koa-router", "@koa/router", "hono", "polka", "restify", "@hapi/hapi", "elysia")

// tsClientPkgs are the HTTP clients whose method calls request a route.
var tsClientPkgs = setOf("axios", "ky", "ofetch", "@angular/common/http")

// tsVerbs are the router and client calls named for their method; all is any method.
var tsVerbs = map[string]string{"get": "GET", "post": "POST", "put": "PUT", "patch": "PATCH", "delete": "DELETE",
	"del": "DELETE", "head": "HEAD", "options": "OPTIONS", "all": "*"}

// tsNestVerbs are Nest's (and routing-controllers') route decorators.
var tsNestVerbs = map[string]string{"Get": "GET", "Post": "POST", "Put": "PUT", "Patch": "PATCH", "Delete": "DELETE",
	"Head": "HEAD", "Options": "OPTIONS", "All": "*"}

// viteBuiltins are what import.meta.env carries that no environment sets.
var viteBuiltins = setOf("MODE", "DEV", "PROD", "SSR", "BASE_URL")

// tsRole is what a variable of the file was made as: a router (server) or an HTTP client, with
// the prefix or base its routes and requests carry.
type tsRole struct {
	server, client bool
	prefix         string
	// scope is a router's key (tsmounts.go); param says it is a plugin function's parameter, its
	// routes inferred.
	scope string
	param bool
}

// tsAnchors is the per-file state the anchor forms read: imported package names, variables made
// as routers or clients, aliases of the environment object and string constants.
type tsAnchors struct {
	pkgs      map[string]string // local name -> package specifier of an import or require
	roles     map[string]tsRole
	envAlias  map[string]bool
	envParams bool              // a parameter of the file is the environment object (binding.env)
	envAt     map[uint32]bool   // the start bytes of names a read or a definition was anchored at
	consts    map[string]string // const NAME = "string"; "" when NAME is bound twice
	serverPkg bool              // the file imports a server framework
	clientPkg bool              // the file imports an HTTP client
	decos     []*ts.Node        // the decorators before the class member being walked
	// mounts (tsmounts.go)
	modKey  string
	rel     map[string]string // local name -> key of a relative import (no '#': a namespace)
	plugins map[string]bool   // functions of the file that are Fastify plugins
	fastify bool              // the file imports fastify
	wrap    tsWrapState       // client wrappers (tsclientwrap.go)
}

// importedPkg records that the file binds name to package spec.
func (g *tsWalker) importedPkg(name, spec string) {
	if spec == "" || strings.HasPrefix(spec, ".") {
		return
	}
	if g.an.pkgs == nil {
		g.an.pkgs = map[string]string{}
	}
	pkg := spec
	if strings.HasPrefix(pkg, "hono/") {
		pkg = "hono"
	}
	g.an.pkgs[name] = pkg
	g.an.fastify = g.an.fastify || pkg == "fastify"
	g.an.serverPkg = g.an.serverPkg || tsServerPkgs[pkg]
	g.an.clientPkg = g.an.clientPkg || tsClientPkgs[pkg]
}

// memberParts is a member expression's object and property, read by their places (the first and
// the last child) rather than by field name, which costs the parser's field lookup an allocation.
func memberParts(n *ts.Node) (obj, prop *ts.Node) {
	if c := n.ChildCount(); c >= 2 {
		return n.Child(0), n.Child(c - 1)
	}
	return nil, nil
}

// tsCallNames are the callees' last names callAnchors reads; any other call is passed over before
// its arguments are looked at.
var tsCallNames = setOf("get", "post", "put", "patch", "delete", "del", "head", "options", "all", "on",
	"route", "request", "set", "has", "getOrThrow", "use", "register", "setGlobalPrefix")

// unwrap is the expression inside parentheses, await, a non-null assertion or a type assertion.
func (g *tsWalker) unwrap(n *ts.Node) *ts.Node {
	for n != nil {
		switch g.typ(n) {
		case "parenthesized_expression", "await_expression", "non_null_expression", "as_expression", "satisfies_expression":
			c := g.named(n)
			if len(c) == 0 {
				return n
			}
			n = c[0]
		default:
			return n
		}
	}
	return nil
}

// isEnvObject reports whether n is the environment object: process.env, import.meta.env, Bun.env,
// or a variable of the file bound to one.
func (g *tsWalker) isEnvObject(n *ts.Node) (vite, ok bool) {
	switch g.typ(n) {
	case "identifier":
		if len(g.an.envAlias) > 0 && g.an.envAlias[string(g.raw(n))] {
			return false, true
		}
		if g.an.envParams {
			bd := g.lookup(string(g.raw(n)))
			return false, bd != nil && bd.env
		}
		return false, false
	case "member_expression":
		obj, prop := memberParts(n)
		if !g.textIs(prop, "env") {
			return false, false
		}
		switch {
		case g.typ(obj) == "meta_property":
			return true, true
		case g.textIs(obj, "process"):
			return false, g.lookup("process") == nil
		case g.textIs(obj, "Bun"):
			return false, g.lookup("Bun") == nil
		}
	}
	return false, false
}

// envRead records a read (or with write, a definition) of variable name at n.
func (g *tsWalker) envRead(name string, vite bool, at *ts.Node, write bool) {
	if name == "" || vite && viteBuiltins[name] {
		return
	}
	rel := graph.RelUses
	if write {
		rel = graph.RelDefines
	}
	g.b.Anchor(g.from, graph.AnchorEnv, name, rel, graph.Declared, span(at))
	g.envMarked(at)
}

// envMarked notes that a name at n was anchored, so envWords does not mention it again.
func (g *tsWalker) envMarked(n *ts.Node) {
	if g.an.envAt == nil {
		g.an.envAt = map[uint32]bool{}
	}
	g.an.envAt[n.StartByte()] = true
}

// envParam reports whether a parameter is the environment object: its default is one
// (env = process.env), or its type names it (NodeJS.ProcessEnv, ProcessEnv). A pattern
// destructuring a default environment reads each name it takes.
func (g *tsWalker) envParam(pattern, typ, value *ts.Node) bool {
	env := false
	if value != nil {
		_, env = g.isEnvObject(g.unwrap(value))
	}
	if !env && typ != nil {
		if c := g.named(typ); len(c) == 1 {
			switch t := g.text(c[0]); t {
			case "NodeJS.ProcessEnv", "ProcessEnv":
				env = true
			}
		}
	}
	if !env {
		return false
	}
	if g.typ(pattern) == "object_pattern" && value != nil {
		g.declarator(pattern, value, false)
		return false
	}
	g.an.envParams = true
	return true
}

// envWords records each name written as an environment variable (envconfig.EnvWords) in the text
// of a string, a template's literal part, a regular expression or an object's key at n as an
// inferred mention: it links only to a variable some file sets or reads, so a constant's name in
// a string says nothing until one does. A string a read was anchored at is not one.
func (g *tsWalker) envWords(n *ts.Node) {
	raw := g.raw(n)
	if !envconfig.MayHoldEnvWord(raw) || g.an.envAt[n.StartByte()] {
		return
	}
	base := n.StartPoint()
	envconfig.EnvWords(raw, func(name string, start int) {
		line, col := int(base.Row)+1, int(base.Column)+start+1
		if nl := bytes.LastIndexByte(raw[:start], '\n'); nl >= 0 {
			line += bytes.Count(raw[:start], []byte{'\n'})
			col = start - nl
		}
		g.b.Mention(graph.Mention{From: g.from, Kind: graph.MentionAnchor, AnchorKind: graph.AnchorEnv, Text: name,
			Span: graph.SpanOn(line, col, col+len(name))})
	})
}

// envMember records obj.prop when obj is the environment object.
func (g *tsWalker) envMember(obj, prop *ts.Node, rel string) {
	if vite, ok := g.isEnvObject(obj); ok {
		g.envRead(g.text(prop), vite, prop, rel == graph.RelWrite)
	}
}

// globalMember records window.NAME and globalThis.NAME of a name written as a constant with an
// underscore (WOODPECKER_USER, __APP_STATE__): a page global a server's rendered script sets
// (graph.AnchorGlobal), read or, assigned here, defined. A browser's own globals (location, URL,
// CSS) are no such name; a local named window is not the global object.
func (g *tsWalker) globalMember(obj, prop *ts.Node, rel string) {
	if g.typ(obj) != "identifier" || !g.textIs(obj, "window") && !g.textIs(obj, "globalThis") {
		return
	}
	name := g.text(prop)
	if !pageGlobal(name) || g.lookup(g.text(obj)) != nil {
		return
	}
	r := graph.RelUses
	if rel == graph.RelWrite {
		r = graph.RelDefines
	}
	g.b.Anchor(g.from, graph.AnchorGlobal, name, r, graph.Declared, span(prop))
}

// pageGlobal reports whether name is written as a page global's: upper case letters and digits,
// with at least one underscore between words (leading and trailing ones allowed).
func pageGlobal(name string) bool {
	core := strings.Trim(name, "_")
	if core == "" || core[0] < 'A' || core[0] > 'Z' || !strings.Contains(core, "_") {
		return false
	}
	for i := 0; i < len(core); i++ {
		c := core[i]
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// envSubscript records process.env["X"].
func (g *tsWalker) envSubscript(n *ts.Node, rel string) {
	idx := g.field(n, "index")
	if t := g.typ(idx); t != "string" && t != "template_string" {
		return
	}
	if vite, ok := g.isEnvObject(g.field(n, "object")); ok {
		if s, at, ok := g.stringValue(idx); ok {
			g.envRead(s, vite, at, rel == graph.RelWrite)
		}
	}
}

// stringValue is a string literal's value and the node its span is (the fragment).
func (g *tsWalker) stringValue(n *ts.Node) (string, *ts.Node, bool) {
	switch g.typ(n) {
	case "string":
		parts := g.named(n)
		if len(parts) == 1 && g.typ(parts[0]) == "string_fragment" {
			return g.text(parts[0]), parts[0], true
		}
		t := g.text(n)
		if len(t) < 2 {
			return "", nil, false
		}
		return t[1 : len(t)-1], n, true
	case "template_string":
		parts := g.named(n)
		if len(parts) == 0 {
			return "", n, true
		}
		if len(parts) == 1 && g.typ(parts[0]) == "string_fragment" {
			return g.text(parts[0]), parts[0], true
		}
	}
	return "", nil, false
}

// declarator reads a variable declarator before its value is walked: a require of a package, the
// environment object destructured or aliased, a router or client made, a string constant.
func (g *tsWalker) declarator(name, value *ts.Node, constant bool) {
	value = g.unwrap(value)
	if name == nil || value == nil {
		return
	}
	if spec := g.requireSpec(value); spec != "" {
		switch g.typ(name) {
		case "identifier":
			g.importedPkg(g.text(name), spec)
			g.importedRel(g.text(name), spec, "default")
		case "object_pattern":
			g.patternNames(name, func(id *ts.Node) { g.importedPkg(g.text(id), spec) })
			for _, p := range g.named(name) {
				switch g.typ(p) {
				case "shorthand_property_identifier_pattern":
					g.importedRel(g.text(p), spec, g.text(p))
				case "pair_pattern":
					if k, v := g.field(p, "key"), g.field(p, "value"); g.typ(v) == "identifier" {
						g.importedRel(g.text(v), spec, g.text(k))
					}
				}
			}
		}
		return
	}
	if vite, ok := g.isEnvObject(value); ok {
		switch g.typ(name) {
		case "identifier":
			if g.an.envAlias == nil {
				g.an.envAlias = map[string]bool{}
			}
			g.an.envAlias[g.text(name)] = true
		case "object_pattern":
			for _, p := range g.named(name) {
				switch g.typ(p) {
				case "shorthand_property_identifier_pattern":
					g.envRead(g.text(p), vite, p, false)
				case "pair_pattern":
					if k := g.field(p, "key"); g.typ(k) == "property_identifier" {
						g.envRead(g.text(k), vite, k, false)
					} else if s, at, ok := g.stringValue(k); ok {
						g.envRead(s, vite, at, false)
					}
				case "object_assignment_pattern":
					if l := g.field(p, "left"); g.typ(l) == "shorthand_property_identifier_pattern" {
						g.envRead(g.text(l), vite, l, false)
					}
				}
			}
		}
		return
	}
	if g.typ(name) != "identifier" {
		return
	}
	switch g.typ(value) {
	case "string", "template_string", "call_expression", "new_expression", "identifier":
	default:
		return
	}
	n := g.text(name)
	if s, _, ok := g.stringValue(value); ok && constant {
		if g.an.consts == nil {
			g.an.consts = map[string]string{}
		}
		if _, twice := g.an.consts[n]; twice {
			s = ""
		}
		g.an.consts[n] = s
		return
	}
	if r, ok := g.roleOf(value); ok {
		if g.an.roles == nil {
			g.an.roles = map[string]tsRole{}
		}
		if r.server && r.scope == "" {
			r.scope = g.varScope(n)
		}
		r.param = false
		g.an.roles[n] = r
	}
}

// requireSpec is the package a require("x") call names, or "".
func (g *tsWalker) requireSpec(v *ts.Node) string {
	if g.typ(v) != "call_expression" || v.ChildCount() == 0 || !g.textIs(v.Child(0), "require") {
		return ""
	}
	a := g.named(g.field(v, "arguments"))
	if len(a) != 1 {
		return ""
	}
	s, _, _ := g.stringValue(a[0])
	return s
}

// pkgOf is the package an identifier was imported from.
func (g *tsWalker) pkgOf(n *ts.Node) string {
	if len(g.an.pkgs) == 0 || g.typ(n) != "identifier" {
		return ""
	}
	return g.an.pkgs[string(g.raw(n))]
}

// roleOf is what an expression makes: express(), express.Router(), Router() (from express),
// fastify(), polka(), new Hono() and its basePath(…), new Router({ prefix }) (Koa), new Elysia({
// prefix }), restify.createServer(), Hapi.server(); axios.create({ baseURL }), ky.create or
// extend({ prefixUrl }); and a variable already made as one.
func (g *tsWalker) roleOf(v *ts.Node) (tsRole, bool) {
	v = g.unwrap(v)
	switch g.typ(v) {
	case "identifier":
		if len(g.an.roles) == 0 {
			return tsRole{}, false
		}
		r, ok := g.an.roles[string(g.raw(v))]
		return r, ok
	case "new_expression":
		ctor := g.field(v, "constructor")
		pkg := g.pkgOf(ctor)
		if pkg == "" && g.typ(ctor) == "member_expression" {
			pkg = g.pkgOf(g.field(ctor, "object"))
		}
		if !tsServerPkgs[pkg] {
			return tsRole{}, false
		}
		r := tsRole{server: true}
		if a := g.named(g.field(v, "arguments")); len(a) > 0 {
			r.prefix = g.optionString(a[0], "prefix")
		}
		return r, true
	case "call_expression":
		if len(g.an.pkgs) == 0 && len(g.an.roles) == 0 {
			return tsRole{}, false // nothing in the file makes a router or a client
		}
		fn := v.Child(0)
		if g.typ(fn) == "identifier" {
			if tsServerPkgs[g.pkgOf(fn)] {
				return tsRole{server: true}, true
			}
			return tsRole{}, false
		}
		if g.typ(fn) != "member_expression" {
			return tsRole{}, false
		}
		obj, propNode := memberParts(fn)
		prop := g.text(propNode)
		pkg := g.pkgOf(obj)
		inner, innerOK := g.roleOf(obj)
		args := g.named(g.field(v, "arguments"))
		switch {
		case prop == "basePath" && innerOK && inner.server && len(args) > 0:
			if p, _, ok := g.stringValue(args[0]); ok {
				inner.prefix = strings.TrimSuffix(inner.prefix, "/") + p
				return inner, true
			}
		case (prop == "Router" || prop == "createServer" || prop == "server") && tsServerPkgs[pkg]:
			return tsRole{server: true}, true
		case (prop == "create" || prop == "extend") && (pkg == "axios" || pkg == "ky" || innerOK && inner.client):
			r := tsRole{client: true, prefix: inner.prefix}
			if len(args) > 0 {
				for _, key := range []string{"baseURL", "prefixUrl"} {
					if b := g.optionString(args[0], key); b != "" {
						r.prefix = b
					}
				}
			}
			return r, true
		}
	}
	return tsRole{}, false
}

// optionString is the string an object literal's key holds, "" when it holds none.
func (g *tsWalker) optionString(obj *ts.Node, key string) string {
	if v := g.option(obj, key); v != nil {
		s, _, _ := g.stringValue(v)
		return s
	}
	return ""
}

// option is the value of an object literal's key, nil when it has none.
func (g *tsWalker) option(obj *ts.Node, key string) *ts.Node {
	if g.typ(obj) != "object" {
		return nil
	}
	for _, p := range g.named(obj) {
		if g.typ(p) != "pair" {
			continue
		}
		k := g.field(p, "key")
		if g.textIs(k, key) {
			return g.field(p, "value")
		}
		if s, _, ok := g.stringValue(k); ok && s == key {
			return g.field(p, "value")
		}
	}
	return nil
}

// url is the text of a URL expression, computed parts as holes (routes.go).
func (g *tsWalker) url(n *ts.Node) string {
	n = g.unwrap(n)
	switch g.typ(n) {
	case "string":
		s, _, _ := g.stringValue(n)
		return s
	case "template_string":
		var b strings.Builder
		for _, c := range g.named(n) {
			switch g.typ(c) {
			case "string_fragment":
				b.WriteString(g.text(c))
			case "escape_sequence":
				t := g.text(c)
				b.WriteString(strings.TrimPrefix(t, `\`))
			case "template_substitution":
				// ${ORDERS}: a const of the file is its string.
				if e := g.named(c); len(e) == 1 {
					b.WriteString(g.url(e[0]))
				} else {
					b.WriteString(hole)
				}
			default:
				b.WriteString(hole)
			}
		}
		return b.String()
	case "binary_expression":
		if g.textIs(g.field(n, "operator"), "+") {
			return g.url(g.field(n, "left")) + g.url(g.field(n, "right"))
		}
	case "identifier":
		if s, ok := g.wrapIdent(g.text(n)); ok {
			return s
		}
		if s := g.an.consts[g.text(n)]; s != "" {
			return s
		}
	case "member_expression":
		if s, ok := g.fieldURL(n); ok {
			return s
		}
	case "new_expression":
		// new URL("/orders", base)
		if g.textIs(g.field(n, "constructor"), "URL") {
			if a := g.named(g.field(n, "arguments")); len(a) > 0 {
				return g.url(a[0])
			}
		}
	}
	return hole
}

// request records a client's request of method (the wrapper context's parameter at
// methodParam, -1 for none) to the URL expression at, under base; one whose URL ends in a
// parameter of the wrapper context makes the function a client wrapper instead
// (tsclientwrap.go).
func (g *tsWalker) request(method string, methodParam int, base string, at *ts.Node) {
	text := joinBase(base, g.url(at))
	if g.requestSink(method, methodParam, text, at) {
		return
	}
	p := clientPath(unmark(text))
	if p == "" {
		return
	}
	g.b.Mention(graph.Mention{From: g.from, Kind: graph.MentionAnchor, AnchorKind: graph.AnchorRoute,
		Text: method + " " + p, Rel: graph.RelUses, Span: span(at)})
}

// optionMethod is the method an options object names: def when it names none, any ("*") when it
// is computed (or spread from another object: { ...init, signal }).
func (g *tsWalker) optionMethod(opts *ts.Node, def string) string {
	if opts == nil {
		return def
	}
	if g.typ(opts) != "object" {
		return "*"
	}
	v := g.option(opts, "method")
	if v == nil {
		if g.firstOf(opts, "spread_element") != nil {
			return "*"
		}
		return def
	}
	if s, _, ok := g.stringValue(v); ok && routeMethods[strings.ToUpper(s)] {
		return strings.ToUpper(s)
	}
	return "*"
}

// serve records a route a server declares at the path literal at, on the router keyed scope.
func (g *tsWalker) serve(method, prefix, scope string, at *ts.Node, grade graph.Grade) {
	p, sp, ok := g.stringValue(at)
	if !ok {
		return
	}
	if r := serverRoute(method, prefix, p); r != "" {
		g.b.RouteOn(scope, g.from, r, graph.RelDefines, grade, span(sp))
	}
}

// handlerShaped reports whether a router call's last argument reads as a handler: a function, or a
// name of one.
func (g *tsWalker) handlerShaped(args []*ts.Node) bool {
	if len(args) < 2 {
		return false
	}
	switch g.typ(args[len(args)-1]) {
	case "arrow_function", "function_expression", "function", "identifier", "member_expression", "call_expression":
		return true
	}
	return false
}

// callAnchors records what a call of fn with the arguments list names: an environment variable,
// a route served, a request.
func (g *tsWalker) callAnchors(fn, arguments *ts.Node) {
	fn = g.unwrap(fn)
	switch g.typ(fn) {
	case "identifier":
		if r := g.raw(fn); string(r) != "fetch" && string(r) != "$fetch" && g.an.pkgs[string(r)] == "" && !g.an.roles[string(r)].client &&
			!fetchLike(r) {
			return
		}
		args := g.named(arguments)
		name := g.text(fn)
		bd := g.lookup(name)
		pkg := g.an.pkgs[name]
		switch {
		case len(args) == 0:
		case (name == "fetch" || name == "$fetch") && (bd == nil || bd.external) || pkg == "ofetch" || pkg == "ky":
			g.fetchCall(args)
		case name != "fetch" && name != "$fetch" && fetchLike(g.raw(fn)) && g.calleeKey(fn) == "":
			g.fetchCall(args) // a fetch passed in
		case pkg == "axios" || g.an.roles[name].client:
			g.axiosCall(args, g.an.roles[name].prefix)
		}
	case "member_expression":
		obj, prop := memberParts(fn)
		if !tsCallNames[string(g.raw(prop))] {
			if fetchLike(g.raw(prop)) && !g.an.wrap.wraps.inFile(g.calleeKey(fn)+"#0") {
				if args := g.named(arguments); len(args) > 0 {
					g.fetchCall(args) // this.fetchImpl(url, init), globalThis.fetch(url)
				}
			}
			return
		}
		args := g.named(arguments)
		name := g.text(prop)
		if len(args) == 0 {
			return
		}
		if g.textIs(obj, "Deno.env") && g.lookup("Deno") == nil {
			if s, at, ok := g.stringValue(args[0]); ok && (name == "get" || name == "set" || name == "has" || name == "delete") {
				g.envRead(s, false, at, name == "set")
			}
			return
		}
		if (name == "get" || name == "getOrThrow") && g.configReceiver(obj) {
			if s, at, ok := g.stringValue(args[0]); ok && envconfig.IsEnvName(s) {
				g.b.Mention(graph.Mention{From: g.from, Kind: graph.MentionAnchor, AnchorKind: graph.AnchorEnv, Text: s, Rel: graph.RelUses, Span: span(at)})
				g.envMarked(at)
			}
			return
		}
		if g.nestCall(obj, name, args) {
			return
		}
		g.methodCall(obj, name, args)
	}
}

// fetchCall records fetch(url, init?): the method is the options' (GET when none), or a
// parameter of the wrapper context ({ method }).
func (g *tsWalker) fetchCall(args []*ts.Node) {
	var opts *ts.Node
	if len(args) > 1 {
		opts = args[1]
	}
	g.request(g.optionMethod(opts, "GET"), g.optionMethodParam(opts), "", args[0])
}

// configReceiver reports whether a get's receiver is named as configuration: configService,
// this.config.
func (g *tsWalker) configReceiver(obj *ts.Node) bool {
	last := obj
	if g.typ(obj) == "member_expression" {
		last = g.field(obj, "property")
	}
	switch g.typ(last) {
	case "identifier", "property_identifier":
		return strings.Contains(strings.ToLower(g.text(last)), "config")
	}
	return false
}

// axiosCall records axios(url, config?) or axios(config) on a client with base.
func (g *tsWalker) axiosCall(args []*ts.Node, base string) {
	if g.typ(args[0]) == "object" {
		if u := g.option(args[0], "url"); u != nil {
			b := base
			if s := g.optionString(args[0], "baseURL"); s != "" {
				b = s
			}
			g.request(g.optionMethod(args[0], "GET"), g.optionMethodParam(args[0]), b, u)
		}
		return
	}
	var opts *ts.Node
	if len(args) > 1 {
		opts = args[1]
	}
	g.request(g.optionMethod(opts, "GET"), g.optionMethodParam(opts), base, args[0])
}

// methodCall records recv.name(args…): a router's route or a client's request.
func (g *tsWalker) methodCall(obj *ts.Node, name string, args []*ts.Node) {
	obj = g.unwrap(obj)
	verb, isVerb := tsVerbs[name]
	// Express: router.route("/orders").get(h).post(h).
	if isVerb && g.typ(obj) == "call_expression" {
		inner := g.field(obj, "function")
		for g.typ(inner) == "member_expression" {
			ip := g.text(g.field(inner, "property"))
			io := g.unwrap(g.field(inner, "object"))
			if ip == "route" {
				a := g.named(g.field(obj, "arguments"))
				role, known := g.roleOf(io)
				if len(a) == 1 && (known && role.server || g.an.serverPkg) {
					grade := graph.Inferred
					if known && !role.param {
						grade = graph.Declared
					}
					g.serve(verb, role.prefix, role.scope, a[0], grade)
				}
				return
			}
			if _, chained := tsVerbs[ip]; !chained || g.typ(io) != "call_expression" {
				return
			}
			obj, inner = io, g.field(io, "function")
		}
		return
	}
	role, known := g.roleOf(obj)
	if !known {
		switch {
		case tsClientPkgs[g.pkgOf(obj)]:
			role, known = tsRole{client: true}, true
		case g.an.serverPkg:
			role.server = true
		case g.an.clientPkg:
			role.client = true
		default:
			return
		}
	}
	grade := graph.Inferred
	if known && !role.param {
		grade = graph.Declared
	}
	if role.server && g.mountCall(name, args, role.prefix, role.scope) {
		return
	}
	switch {
	case role.server && isVerb:
		at := args[0]
		if _, _, ok := g.stringValue(at); ok && len(args) > 2 && !strings.HasPrefix(g.url(at), "/") {
			// Koa: router.get("name", "/path", h).
			at = args[1]
		}
		if !g.handlerShaped(args) {
			return
		}
		g.serve(verb, role.prefix, role.scope, at, grade)
	case role.server && name == "on" && len(args) > 2:
		// Hono: app.on("PURGE", "/cache", h), app.on(["GET", "POST"], "/x", h).
		for _, m := range g.methodsOf(args[0]) {
			g.serve(m, role.prefix, role.scope, args[1], grade)
		}
	case role.server && name == "route" && g.typ(args[0]) == "object":
		// Fastify { method, url } and hapi { method, path }.
		at := g.option(args[0], "url")
		if at == nil {
			at = g.option(args[0], "path")
		}
		if at == nil {
			return
		}
		ms := g.methodsOf(g.option(args[0], "method"))
		for _, m := range ms {
			g.serve(m, role.prefix, role.scope, at, grade)
		}
	case role.client && isVerb && name != "all" && name != "del":
		g.request(verb, -1, role.prefix, args[0])
	case role.client && name == "request":
		g.axiosCall(args, role.prefix)
	}
}

// methodsOf is the methods a string or an array of strings names ("*" for "*").
func (g *tsWalker) methodsOf(n *ts.Node) []string {
	var out []string
	add := func(v *ts.Node) {
		if s, _, ok := g.stringValue(v); ok {
			if m := strings.ToUpper(s); routeMethods[m] || m == "*" {
				out = append(out, m)
			}
		}
	}
	if g.typ(n) == "array" {
		for _, c := range g.named(n) {
			add(c)
		}
	} else if n != nil {
		add(n)
	}
	return out
}

// controllerPrefix is a Nest controller's path, from @Controller("orders"), @Controller({ path })
// or @Controller() on the class or the export around it; ok is false for a class that is none.
func (g *tsWalker) controllerPrefix(n *ts.Node) (string, bool) {
	look := []*ts.Node{n}
	if p := n.Parent(); p != nil && g.typ(p) == "export_statement" {
		look = append(look, p)
	}
	for _, x := range look {
		for i := 0; i < x.ChildCount(); i++ {
			d := x.Child(i)
			if g.typ(d) != "decorator" {
				continue
			}
			call := g.firstOf(d, "call_expression")
			fn := g.field(call, "function")
			if !g.textIs(fn, "Controller") && !g.textIs(fn, "JsonController") {
				continue
			}
			a := g.named(g.field(call, "arguments"))
			if len(a) == 0 {
				return "/", true
			}
			if s, _, ok := g.stringValue(a[0]); ok {
				return "/" + strings.Trim(s, "/"), true
			}
			if s := g.optionString(a[0], "path"); s != "" {
				return "/" + strings.Trim(s, "/"), true
			}
			return "", false // a computed path: its routes are unknown
		}
	}
	return "", false
}

// nestRoutes records the routes a controller method's decorators declare (@Get(":id"), @Post(),
// @Get(["a", "b"])): decos are the decorators written before it and on it.
func (g *tsWalker) nestRoutes(m *ts.Node, decos []*ts.Node) {
	for i := 0; i < m.ChildCount(); i++ {
		if c := m.Child(i); g.typ(c) == "decorator" {
			decos = append(decos, c)
		}
	}
	for _, d := range decos {
		call := g.firstOf(d, "call_expression")
		fn := g.field(call, "function")
		verb, ok := tsNestVerbs[g.text(fn)]
		if !ok || g.typ(fn) != "identifier" {
			continue
		}
		a := g.named(g.field(call, "arguments"))
		if len(a) == 0 {
			if r := serverRoute(verb, g.class.route, "/"); r != "" {
				g.b.RouteOn(g.class.scope, g.from, r, graph.RelDefines, graph.Declared, span(fn))
			}
			continue
		}
		paths := []*ts.Node{a[0]}
		if g.typ(a[0]) == "array" {
			paths = g.named(a[0])
		}
		for _, p := range paths {
			if s, sp, ok := g.stringValue(p); ok {
				if r := serverRoute(verb, g.class.route, "/"+strings.TrimPrefix(s, "/")); r != "" {
					g.b.RouteOn(g.class.scope, g.from, r, graph.RelDefines, graph.Declared, span(sp))
				}
			}
		}
	}
}

// fileRoute is the route a file's place declares in a Next.js app: under app/, a route.ts handler
// (route groups "(x)" and slots "@x" dropped); under pages/api/, an API route ("index" its
// directory). Dynamic segments: "[id]" a variable, "[...slug]" and "[[...slug]]" the rest. app is
// false for pages/api.
func fileRoute(p string) (route string, app bool) {
	segs := strings.Split(p, "/")
	base := segs[len(segs)-1]
	stem := strings.TrimSuffix(base, path.Ext(base))
	for i, s := range segs[:len(segs)-1] {
		var rest []string
		switch {
		case s == "app" && stem == "route":
			rest, app = segs[i+1:len(segs)-1], true
		case s == "pages" && i+1 < len(segs)-1 && segs[i+1] == "api" && !strings.HasPrefix(stem, "_"):
			rest = append(append([]string{}, segs[i+1:len(segs)-1]...), stem)
			if stem == "index" {
				rest = rest[:len(rest)-1]
			}
		default:
			continue
		}
		out := ""
		for _, r := range rest {
			switch {
			case strings.HasPrefix(r, "(") && strings.HasSuffix(r, ")"), strings.HasPrefix(r, "@"):
				continue
			case strings.HasPrefix(r, "[[...") || strings.HasPrefix(r, "[..."):
				return out + "/**", app
			case strings.HasPrefix(r, "[") && strings.HasSuffix(r, "]"):
				r = "{}"
			}
			out += "/" + r
		}
		if out == "" {
			out = "/"
		}
		return out, app
	}
	return "", false
}

// fileRoutes records the routes the file's place declares (fileRoute): an app/ handler per
// exported method function (export function GET, export const POST, export { h as PUT }), a
// pages/api route for any method at its default export.
func (g *tsWalker) fileRoutes(stmts []*ts.Node) {
	route, app := fileRoute(g.file)
	if route == "" {
		return
	}
	for _, s := range stmts {
		if g.typ(s) != "export_statement" {
			continue
		}
		if !app {
			if g.hasToken(s, "default") {
				g.b.Anchor("", graph.AnchorRoute, "* "+route, graph.RelDefines, graph.Declared, span(s))
				return
			}
			continue
		}
		method := func(id *ts.Node, sym string) {
			if m := g.text(id); routeMethods[m] {
				g.b.Anchor(sym, graph.AnchorRoute, m+" "+route, graph.RelDefines, graph.Declared, span(id))
			}
		}
		if d := g.field(s, "declaration"); d != nil {
			switch g.typ(d) {
			case "function_declaration", "generator_function_declaration":
				if id := g.name(d); id != nil {
					method(id, g.modRoot.Child(ids.Method(g.text(id), "")).String())
				}
			case "lexical_declaration", "variable_declaration":
				for _, vd := range g.named(d) {
					if id := g.name(vd); g.typ(id) == "identifier" {
						method(id, g.modRoot.Child(ids.Term(g.text(id))).String())
					}
				}
			}
			continue
		}
		if c := g.firstOf(s, "export_clause"); c != nil {
			for _, sp := range g.named(c) {
				id := g.field(sp, "alias")
				if id == nil {
					id = g.name(sp)
				}
				method(id, "")
			}
		}
	}
}
