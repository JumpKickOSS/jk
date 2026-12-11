package syntactic

import (
	"strings"

	ts "github.com/odvcencio/gotreesitter"

	"jumpkick.build/jk/internal/graph"
)

// The routes a Java server declares, read by syntax (graph.Declared when the file imports the
// framework the annotation or the router comes from, graph.Inferred when only the annotation's
// name says so; a router call is read only in a file that imports its framework).
//
// Annotations: Spring MVC and WebFlux (@RequestMapping on the type joined to @GetMapping,
// @PostMapping, … or @RequestMapping(method = …) on the method; value and path, one or an array;
// a mapping with no method serves any), JAX-RS and Jakarta REST (@Path on the type joined to a
// method's @Path, with @GET, @POST, …; a method with a @Path and no method is a sub-resource
// locator, not a route), Micronaut (@Controller with @Get, @Post, …: value, uri and uris). A path
// is a literal, + of literals, or a static final String of this file. Router calls: Helidon SE
// (routing.get("/x", h), rules.any(…), register("/x", rules -> …) a prefix for the lambda),
// Javalin (app.get("/x", h), ApiBuilder's get and path("/x", () -> …)), Vert.x Web
// (router.get("/x"), route("/x"), route(HttpMethod.GET, "/x")), Spring's functional routes
// (route().GET("/x", h), RequestPredicates.GET("/x"), path("/x", b -> …) and nest(path("/x"), …)
// a prefix). A call is declared when its receiver's type, or the class a chain starts from, is the
// framework's; otherwise inferred.
//
// Variables: Spring's "{id}" and "{id:\\d+}", JAX-RS's "{id: [0-9]+}", Javalin's "{id}" and
// "<path>" are a variable segment; "**", "{*rest}" and Micronaut's "{+path}" the rest; a single
// "*" one segment in an annotation, the rest at the end of a router call's path; Micronaut's
// "{?max}" query part is dropped.
//
// Not read: a path from another file's constant (ApiPaths.ORDERS), a prefix applied elsewhere
// (Spring's context path, JAX-RS's @ApplicationPath, a Helidon service registered under a path in
// another file, a Vert.x sub-router mounted elsewhere), a JAX-RS sub-resource reached through its
// locator, routes built in a loop, and Kotlin (no grammar here).

// jWeb is a set of the web frameworks and HTTP clients a Java file imports.
type jWeb uint32

const (
	jSpring   jWeb = 1 << iota // Spring MVC and WebFlux annotations
	jSpringFn                  // Spring's functional routes (WebFlux and WebMvc.fn)
	jJaxRS                     // JAX-RS and Jakarta REST
	jMicronaut
	jHelidon
	jJavalin
	jVertx
	// The clients (javaclients.go).
	jFeign           // Spring Cloud OpenFeign's @FeignClient, OpenFeign's @RequestLine
	jHTTPInterface   // Spring's HTTP interfaces (@HttpExchange)
	jMicronautClient // Micronaut's declarative @Client
	jRestClient      // MicroProfile's @RegisterRestClient
	jSpringClient    // RestTemplate, RestClient and WebClient
	jJdkHTTP         // java.net.http
)

// jFluent are the frameworks whose routes are router calls.
const jFluent = jSpringFn | jHelidon | jJavalin | jVertx

// jWebPkgs are the packages, and the packages under them, each framework's names come from.
var jWebPkgs = []struct {
	pkg string
	web jWeb
}{
	{"org.springframework.web.bind.annotation", jSpring},
	{"org.springframework.web.reactive.function.server", jSpringFn},
	{"org.springframework.web.servlet.function", jSpringFn},
	{"javax.ws.rs", jJaxRS},
	{"jakarta.ws.rs", jJaxRS},
	{"io.micronaut.http.annotation", jMicronaut},
	{"io.helidon.webserver", jHelidon},
	{"io.javalin", jJavalin},
	{"io.vertx.ext.web", jVertx},
	{"io.vertx.reactivex.ext.web", jVertx},
	{"io.vertx.rxjava3.ext.web", jVertx},
	{"io.vertx.mutiny.ext.web", jVertx},
	{"org.springframework.cloud.openfeign", jFeign},
	{"feign", jFeign},
	{"org.springframework.web.service.annotation", jHTTPInterface},
	{"io.micronaut.http.client.annotation", jMicronautClient},
	{"org.eclipse.microprofile.rest.client", jRestClient},
	{"org.springframework.web.client", jSpringClient},
	{"org.springframework.web.reactive.function.client", jSpringClient},
	{"java.net.http", jJdkHTTP},
}

// javaAnchorPkgs are the packages a Java file names when it holds a form this package reads as an
// anchor (Supersedes).
var javaAnchorPkgs = func() []string {
	out := make([]string, len(jWebPkgs))
	for i, p := range jWebPkgs {
		out[i] = p.pkg
	}
	return out
}()

// jWebOf is the framework a qualified name or package belongs to.
func jWebOf(q string) jWeb {
	for _, p := range jWebPkgs {
		if strings.HasPrefix(q, p.pkg) && (len(q) == len(p.pkg) || q[len(p.pkg)] == '.') {
			return p.web
		}
	}
	return 0
}

// web is the frameworks the file imports (by name, a wildcard, or a static import).
func (j *javaWalker) web() jWeb {
	if !j.webDone {
		j.webDone = true
		for _, q := range j.imports {
			j.webs |= jWebOf(q)
		}
		for _, q := range j.statics {
			j.webs |= jWebOf(q)
		}
		for _, q := range j.wildcards {
			j.webs |= jWebOf(q)
		}
		for _, q := range j.staticWild {
			j.webs |= jWebOf(q)
		}
	}
	return j.webs
}

// jRouteAnnos are the annotations a route is declared with, by simple name, and the framework
// each is of.
var jRouteAnnos = map[string]jWeb{
	"RequestMapping": jSpring, "GetMapping": jSpring, "PostMapping": jSpring, "PutMapping": jSpring,
	"DeleteMapping": jSpring, "PatchMapping": jSpring,
	"Path": jJaxRS, "ApplicationPath": jJaxRS, "GET": jJaxRS, "POST": jJaxRS, "PUT": jJaxRS, "DELETE": jJaxRS,
	"HEAD": jJaxRS, "OPTIONS": jJaxRS, "PATCH": jJaxRS,
	"Controller": jMicronaut, "Get": jMicronaut, "Post": jMicronaut, "Put": jMicronaut, "Delete": jMicronaut,
	"Patch": jMicronaut, "Head": jMicronaut, "Options": jMicronaut, "Trace": jMicronaut,
	"FeignClient": jFeign, "RequestLine": jFeign, "Client": jMicronautClient, "RegisterRestClient": jRestClient,
	"HttpExchange": jHTTPInterface, "GetExchange": jHTTPInterface, "PostExchange": jHTTPInterface,
	"PutExchange": jHTTPInterface, "DeleteExchange": jHTTPInterface, "PatchExchange": jHTTPInterface,
}

// jSpringVerbs are Spring's method mappings.
var jSpringVerbs = map[string]string{"GetMapping": "GET", "PostMapping": "POST", "PutMapping": "PUT",
	"DeleteMapping": "DELETE", "PatchMapping": "PATCH"}

// jWebClass is what a type's annotations say of its methods' routes.
type jWebClass struct {
	spring        []jstr   // @RequestMapping's (or @HttpExchange's) paths (nil: none)
	springMethods []string // their methods
	jaxrs         *jstr    // @Path's
	micronaut     *jstr    // @Controller's (or @Client's)
	// client says the methods are requests a declarative client makes (javaclients.go), under
	// base.
	client bool
	base   string
}

// jstr is a string an annotation or a call names, and the node its span is.
type jstr struct {
	s  string
	at *ts.Node
}

// annoName is an annotation's simple name and the qualified name its file gives it ("" when
// neither its spelling nor an import says).
func (j *javaWalker) annoName(a *ts.Node) (simple, qual string) {
	n := j.field(a, "name")
	if n == nil {
		return "", ""
	}
	if j.typ(n) == "identifier" {
		simple = j.text(n)
		return simple, j.imports[simple]
	}
	return j.text(j.lastIdent(n)), j.dotted(n)
}

// annoOf is whether an annotation's name is of framework w: declared when the file's imports or
// its own spelling say so, inferred when nothing says (a name of this package, or of a wildcard
// import), foreign (ok false) when they name another package.
func (j *javaWalker) annoOf(qual string, w jWeb) (graph.Grade, bool) {
	if qual != "" {
		if jWebOf(qual) != w {
			return graph.Inferred, false
		}
		return graph.Declared, true
	}
	for _, p := range j.wildcards {
		if jWebOf(p) == w {
			return graph.Declared, true
		}
	}
	return graph.Inferred, true
}

// routeAnnos is the route annotations in n's modifiers (nil when it has none).
func (j *javaWalker) routeAnnos(n *ts.Node) []*ts.Node {
	mods := j.firstOf(n, "modifiers")
	if mods == nil {
		return nil
	}
	var out []*ts.Node
	for i := 0; i < mods.ChildCount(); i++ {
		a := mods.Child(i)
		if t := j.typ(a); t != "annotation" && t != "marker_annotation" {
			continue
		}
		if _, ok := jRouteAnnos[string(j.raw(j.lastIdent(j.field(a, "name"))))]; ok {
			out = append(out, a)
		}
	}
	return out
}

// webClass is what a type's annotations say of its methods' routes, nil when they say nothing.
func (j *javaWalker) webClass(n *ts.Node) *jWebClass {
	var c *jWebClass
	for _, a := range j.routeAnnos(n) {
		simple, qual := j.annoName(a)
		if _, ok := j.annoOf(qual, jRouteAnnos[simple]); !ok {
			continue
		}
		if simple == "HttpExchange" || simple == "FeignClient" || simple == "Client" || simple == "RegisterRestClient" {
			if c == nil {
				c = &jWebClass{}
			}
			j.clientClass(c, simple, a)
			continue
		}
		switch simple {
		case "RequestMapping":
			if c == nil {
				c = &jWebClass{}
			}
			c.spring = j.annoStrings(a, "value", "path")
			if c.spring == nil {
				c.spring = []jstr{{at: a}}
			}
			c.springMethods = j.annoMethods(a)
		case "Path":
			if s := j.annoStrings(a, "value"); len(s) == 1 {
				if c == nil {
					c = &jWebClass{}
				}
				c.jaxrs = &s[0]
			}
		case "ApplicationPath":
			j.applicationPath(a)
		case "Controller":
			// Micronaut's (Spring's stereotype of the name is another package's).
			if c == nil {
				c = &jWebClass{}
			}
			c.micronaut = &jstr{s: "/", at: a}
			if s := j.annoStrings(a, "value"); len(s) == 1 {
				c.micronaut = &s[0]
			}
		}
	}
	return c
}

// webMethod records the routes a method's annotations declare under the type's (j.webCls).
func (j *javaWalker) webMethod(n *ts.Node) {
	annos := j.routeAnnos(n)
	if len(annos) == 0 {
		return
	}
	c := j.webCls
	if c == nil {
		c = &jWebClass{}
	}
	var jaxVerbs []*ts.Node
	var jaxPath *jstr
	for _, a := range annos {
		simple, qual := j.annoName(a)
		w := jRouteAnnos[simple]
		grade, ok := j.annoOf(qual, w)
		if !ok {
			continue
		}
		switch w {
		case jFeign, jHTTPInterface:
			j.clientMethod(c, simple, a)
		case jSpring:
			methods := []string{jSpringVerbs[simple]}
			if simple == "RequestMapping" {
				if methods = j.annoMethods(a); methods == nil {
					methods = c.springMethods
				}
				if methods == nil {
					methods = []string{"*"}
				}
			}
			paths := j.annoStrings(a, "value", "path")
			if paths == nil {
				paths = []jstr{{at: j.field(a, "name")}}
			}
			prefixes := c.spring
			if prefixes == nil {
				prefixes = []jstr{{}}
			}
			for _, pre := range prefixes {
				for _, p := range paths {
					for _, m := range methods {
						j.webRoute(jSpring, m, pre.s, p.s, p.at, grade)
					}
				}
			}
		case jJaxRS:
			if simple == "Path" {
				if s := j.annoStrings(a, "value"); len(s) == 1 {
					jaxPath = &s[0]
				}
			} else if routeMethods[simple] {
				jaxVerbs = append(jaxVerbs, a)
			}
		case jMicronaut:
			if c.micronaut == nil || simple == "Controller" {
				continue
			}
			paths := j.annoStrings(a, "value", "uri", "uris")
			if paths == nil {
				paths = []jstr{{s: "/", at: j.field(a, "name")}}
			}
			for _, p := range paths {
				j.webRoute(jMicronaut, strings.ToUpper(simple), c.micronaut.s, p.s, p.at, grade)
			}
		}
	}
	if c.jaxrs == nil {
		return
	}
	for _, a := range jaxVerbs {
		simple, qual := j.annoName(a)
		grade, _ := j.annoOf(qual, jJaxRS)
		p := jstr{at: j.field(a, "name")}
		if jaxPath != nil {
			p = *jaxPath
		}
		j.webRoute(jJaxRS, simple, c.jaxrs.s, p.s, p.at, grade)
	}
}

// webRoute records the route of method at path under prefix, at the node at: a route the type's
// methods serve (on framework w's router of the module, javamounts.go), or one its declarative
// client requests.
func (j *javaWalker) webRoute(w jWeb, method, prefix, path string, at *ts.Node, grade graph.Grade) {
	if at == nil {
		return
	}
	if j.webCls != nil && j.webCls.client {
		j.clientRoute(method, prefix, path, at)
		return
	}
	if r := serverRoute(method, "", javaRoutePath(prefix, path)); r != "" {
		j.b.RouteOn(j.moduleScope(w), j.from, r, graph.RelDefines, grade, span(at))
	}
}

// javaRoutePath is prefix and path joined, each segment with a variable written as serverRoute
// reads it: "{}" for a variable, "*" (the rest) for "**", "{*rest}" and "{+path}"; a query or
// fragment template ("{?max}") is dropped.
func javaRoutePath(prefix, path string) string {
	full := "/" + strings.Trim(prefix, "/") + "/" + strings.TrimPrefix(path, "/")
	var segs []string
	depth, start := 0, 0
	flush := func(s string) bool {
		if i := strings.Index(s, "{?"); i >= 0 {
			s = s[:i]
		} else if i := strings.Index(s, "{&"); i >= 0 {
			s = s[:i]
		}
		switch {
		case s == "":
		case s == "**" || strings.HasPrefix(s, "{*") || strings.HasPrefix(s, "{+"):
			segs = append(segs, "*")
			return false
		case s == "*" || strings.HasPrefix(s, "<") && strings.HasSuffix(s, ">") || strings.Contains(s, "{"):
			segs = append(segs, "{}")
		default:
			segs = append(segs, s)
		}
		return true
	}
	for i := 0; i < len(full); i++ {
		switch full[i] {
		case '{':
			depth++
		case '}':
			depth--
		case '/':
			if depth <= 0 {
				if !flush(full[start:i]) {
					return "/" + strings.Join(segs, "/")
				}
				start = i + 1
			}
		}
	}
	flush(full[start:])
	return "/" + strings.Join(segs, "/")
}

// starRest is a router call's path with a last "*" written as the rest ("**"): Vert.x, Javalin
// and Helidon match the rest of the path there, where Spring's annotations match one segment.
func starRest(p string) string {
	if p == "*" || strings.HasSuffix(p, "/*") {
		return p + "*"
	}
	return p
}

// annoValue is the value an annotation gives one of keys ("value" is also its single unnamed
// argument), nil when it gives none.
func (j *javaWalker) annoValue(a *ts.Node, keys ...string) *ts.Node {
	args := j.field(a, "arguments")
	if args == nil {
		return nil
	}
	for _, c := range j.named(args) {
		if j.typ(c) != "element_value_pair" {
			if keys[0] == "value" {
				return c
			}
			continue
		}
		k := j.field(c, "key")
		for _, key := range keys {
			if j.textIs(k, key) {
				return j.field(c, "value")
			}
		}
	}
	return nil
}

// annoStrings is the strings an annotation gives the first of keys it names, one or an array:
// nil when it names none of them, or a value that is not a string this file says.
func (j *javaWalker) annoStrings(a *ts.Node, keys ...string) []jstr {
	v := j.annoValue(a, keys...)
	if v == nil {
		return nil
	}
	if j.typ(v) == "element_value_array_initializer" {
		var out []jstr
		for _, c := range j.named(v) {
			if s, at, ok := j.jString(c); ok {
				out = append(out, jstr{s, at})
			}
		}
		return out
	}
	if s, at, ok := j.jString(v); ok {
		return []jstr{{s, at}}
	}
	return []jstr{}
}

// annoMethods is the methods @RequestMapping(method = …) names, nil when it names none.
func (j *javaWalker) annoMethods(a *ts.Node) []string {
	v := j.annoValue(a, "method")
	if v == nil {
		return nil
	}
	var out []string
	add := func(n *ts.Node) {
		if m := j.text(j.lastIdent(n)); routeMethods[m] {
			out = append(out, m)
		}
	}
	if j.typ(v) == "element_value_array_initializer" {
		for _, c := range j.named(v) {
			add(c)
		}
	} else {
		add(v)
	}
	return out
}

// jString is the value of a string expression this file says: a literal, + of them, a static
// final String of this file, in parentheses; at is the node its span is (a literal's text).
func (j *javaWalker) jString(n *ts.Node) (s string, at *ts.Node, ok bool) {
	switch j.typ(n) {
	case "string_literal":
		var b strings.Builder
		var frag *ts.Node
		parts := 0
		for _, c := range j.named(n) {
			parts++
			switch j.typ(c) {
			case "string_fragment":
				frag = c
				b.Write(j.raw(c))
			case "escape_sequence":
				b.WriteString(strings.TrimPrefix(j.text(c), `\`))
			default:
				return "", nil, false
			}
		}
		if parts == 1 && frag != nil {
			return b.String(), frag, true
		}
		return b.String(), n, true
	case "binary_expression":
		if !j.hasToken(n, "+") {
			return "", nil, false
		}
		l, _, ok1 := j.jString(j.field(n, "left"))
		r, _, ok2 := j.jString(j.field(n, "right"))
		return l + r, n, ok1 && ok2
	case "parenthesized_expression":
		if c := j.named(n); len(c) == 1 {
			return j.jString(c[0])
		}
	case "identifier":
		if s, ok := j.constString(j.text(n)); ok {
			return s, n, true
		}
	}
	return "", nil, false
}

// constString is the string a static final String field of this file named name holds, false
// when no field, or more than one, of that name holds one.
func (j *javaWalker) constString(name string) (string, bool) {
	if j.consts == nil {
		j.consts = map[string]*string{}
		j.collectConsts(j.root)
	}
	s := j.consts[name]
	if s == nil {
		return "", false
	}
	return *s, true
}

// collectConsts records the final String fields with a literal value in the type bodies under n
// (method bodies are not looked into).
func (j *javaWalker) collectConsts(n *ts.Node) {
	for _, c := range j.named(n) {
		switch t := j.typ(c); {
		case isJavaTypeDecl(t):
			j.collectConsts(j.field(c, "body"))
		case t == "class_body" || t == "interface_body" || t == "enum_body" || t == "enum_body_declarations":
			j.collectConsts(c)
		case t == "field_declaration" || t == "constant_declaration":
			if _, _, _, final := j.modifiers(c); !final && t == "field_declaration" {
				continue
			}
			for _, d := range j.fields(c, "declarator") {
				name := j.text(j.name(d))
				if _, twice := j.consts[name]; twice {
					j.consts[name] = nil
					continue
				}
				v := j.field(d, "value")
				if j.typ(v) == "identifier" {
					continue // another constant: not followed
				}
				if s, _, ok := j.jString(v); ok {
					j.consts[name] = &s
				} else {
					j.consts[name] = nil
				}
			}
		}
	}
}

// jFluentNames are the router calls fluentRoute reads; any other call is passed over before its
// arguments are looked at.
var jFluentNames = setOf("get", "post", "put", "patch", "delete", "head", "options", "any",
	"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS", "route", "path", "nest", "register")

// fluentRoute records the route a router call declares, and returns what undoes the prefix a call
// opens for its arguments (Javalin's path, Spring's path and nest, Helidon's register with a
// lambda), nil when it opens none.
func (j *javaWalker) fluentRoute(obj, name, args *ts.Node) func() {
	ws := j.web()
	if ws&jFluent == 0 || !jFluentNames[string(j.raw(name))] {
		return nil
	}
	m := j.text(name)
	a := j.named(args)
	if len(a) == 0 {
		return nil
	}
	path, at, isPath := j.jString(a[0])
	path = starRest(path)
	declared := func() graph.Grade {
		if j.routeScope.on && j.routeScope.declared || j.fluentDeclared(obj, m) {
			return graph.Declared
		}
		return graph.Inferred
	}
	switch {
	case m == "path" && len(a) == 2 && isPath && (ws&jJavalin != 0 && obj == nil || ws&jSpringFn != 0):
		return j.openRouteScope(path, declared() == graph.Declared)
	case m == "nest" && ws&jSpringFn != 0 && len(a) == 2 && j.typ(a[0]) == "method_invocation" && j.textIs(j.name(a[0]), "path"):
		pa := j.named(j.field(a[0], "arguments"))
		if len(pa) == 1 {
			if p, _, ok := j.jString(pa[0]); ok {
				return j.openRouteScope(p, declared() == graph.Declared)
			}
		}
	case m == "register" && ws&jHelidon != 0 && len(a) == 2 && isPath && j.typ(a[1]) == "lambda_expression":
		return j.openRouteScope(path, declared() == graph.Declared)
	case m == "route" && ws&jVertx != 0:
		switch {
		case len(a) == 1 && isPath:
			j.webRoute(jVertx, "*", j.routeScope.prefix, path, at, declared())
		case len(a) >= 2:
			if p, pat, ok := j.jString(a[1]); ok {
				if verb := j.text(j.lastIdent(a[0])); routeMethods[verb] {
					j.webRoute(jVertx, verb, j.routeScope.prefix, starRest(p), pat, declared())
				}
			}
		}
	case m == "path" || m == "nest" || m == "register" || m == "route":
	default:
		upper := m == strings.ToUpper(m)
		verb := strings.ToUpper(m)
		if m == "any" {
			verb = "*"
		}
		switch {
		case upper && ws&jSpringFn == 0, !upper && ws&(jHelidon|jJavalin|jVertx) == 0, m == "any" && ws&jHelidon == 0:
			return nil
		}
		switch {
		case isPath && (len(a) >= 2 || ws&jVertx != 0 && !upper || upper):
			j.webRoute(ws&jFluent, verb, j.routeScope.prefix, path, at, declared())
		case !isPath && j.routeScope.on && j.typ(a[0]) != "string_literal":
			// get(handler) inside a path's lambda: the prefix's own route.
			j.webRoute(ws&jFluent, verb, j.routeScope.prefix, "", name, declared())
		}
	}
	return nil
}

// jRouteScope is the prefix a router call opened for the calls in its arguments.
type jRouteScope struct {
	prefix   string
	on       bool
	declared bool
}

// openRouteScope opens prefix p (joined to the one open) for the arguments being walked.
func (j *javaWalker) openRouteScope(p string, declared bool) func() {
	old := j.routeScope
	j.routeScope = jRouteScope{prefix: strings.TrimSuffix(old.prefix, "/") + "/" + strings.Trim(p, "/"),
		on: true, declared: declared || old.on && old.declared}
	return func() { j.routeScope = old }
}

// fluentDeclared reports whether a router call's receiver is the framework's by this file: the
// declared type of the variable or field a chain starts from, the class a static call is made
// on, or a static import.
func (j *javaWalker) fluentDeclared(obj *ts.Node, m string) bool {
	for j.typ(obj) == "method_invocation" {
		m = j.text(j.name(obj))
		obj = j.field(obj, "object")
	}
	switch j.typ(obj) {
	case "":
		if owner := j.statics[m]; owner != "" {
			return jWebOf(owner) != 0
		}
		for _, w := range j.staticWild {
			if jWebOf(w) != 0 {
				return true
			}
		}
	case "identifier":
		if t := j.typeOf(obj); t != "" {
			return jWebOf(t) != 0
		}
		if name := j.text(obj); capitalized(name) {
			return jWebOf(j.imports[name]) != 0
		}
	case "field_access":
		if t := j.typeOf(obj); t != "" {
			return jWebOf(t) != 0
		}
		return jWebOf(j.dotted(obj)) != 0
	}
	return false
}
