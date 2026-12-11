package syntactic

import (
	"strings"

	ts "github.com/odvcencio/gotreesitter"

	"jumpkick.build/jk/internal/graph"
)

// The routes a Java client requests (inferred route mentions, as TypeScript's; routes.go's path
// rules): read by syntax, only in a file that imports the client.
//
// Declarative clients, each method a request: Spring Cloud OpenFeign (@FeignClient's path, or the
// path of a literal url, joined to Spring's mappings on the methods), OpenFeign's @RequestLine("GET
// /x"), Spring's HTTP interfaces (@HttpExchange on the type, @GetExchange and kin on the methods),
// Micronaut's @Client (its path, or a literal URL's) with @Get and kin, MicroProfile's
// @RegisterRestClient (a literal baseUri's path) with JAX-RS's annotations.
//
// Calls: java.net.http (HttpRequest.newBuilder(uri) or .uri(…), then GET(), POST(…), method("X",
// …); GET when none is named), RestTemplate (getForObject and kin, put, delete, exchange and
// execute with an HttpMethod), WebClient and RestClient (get(), post(), …, method(HttpMethod.X),
// then uri("/x/{id}", …)) with a base a WebClient.create(url) or builder().baseUrl(url) of this
// file gave the variable or field. A URL is a literal, + of strings, String.format's format
// (a verb a variable), a static final String of this file and URI.create(…) of one; a URI
// template's "{id}" is a variable. Not read: a URI built with a lambda or UriComponentsBuilder,
// JAX-RS's client API (client.target(url).path(…)), OkHttp and Apache's clients, a base set in
// another file (a Spring bean's).

// clientClass records what a declarative client's type annotation says: its methods are requests,
// under the base the annotation names.
func (j *javaWalker) clientClass(c *jWebClass, simple string, a *ts.Node) {
	c.client = true
	switch simple {
	case "HttpExchange":
		c.spring = j.annoStrings(a, "value", "url")
		if c.spring == nil {
			c.spring = []jstr{{at: a}}
		}
		if s := j.annoStrings(a, "method"); len(s) == 1 && routeMethods[strings.ToUpper(s[0].s)] {
			c.springMethods = []string{strings.ToUpper(s[0].s)}
		}
	case "FeignClient":
		if s := j.annoStrings(a, "path"); len(s) == 1 {
			c.base = s[0].s
		} else if s := j.annoStrings(a, "url"); len(s) == 1 {
			c.base = urlBase(s[0].s)
		}
	case "Client":
		base := ""
		if s := j.annoStrings(a, "path"); len(s) == 1 {
			base = s[0].s
		} else if s := j.annoStrings(a, "value"); len(s) == 1 {
			base = urlBase(s[0].s)
		}
		c.micronaut = &jstr{s: base, at: a}
	case "RegisterRestClient":
		if s := j.annoStrings(a, "baseUri"); len(s) == 1 {
			c.base = urlBase(s[0].s)
		}
		if c.jaxrs == nil {
			c.jaxrs = &jstr{at: a}
		}
	}
}

// urlBase is the path a literal base URL names ("http://orders/api" is "/api", "/api" itself), ""
// for a placeholder or a service id.
func urlBase(u string) string {
	if strings.HasPrefix(u, "/") {
		return u
	}
	if i := strings.Index(u, "://"); i > 0 && !strings.ContainsAny(u, "${") {
		if k := strings.IndexByte(u[i+3:], '/'); k >= 0 {
			return u[i+3+k:]
		}
	}
	return ""
}

// jExchangeVerbs are Spring's HTTP interface method annotations.
var jExchangeVerbs = map[string]string{"GetExchange": "GET", "PostExchange": "POST", "PutExchange": "PUT",
	"DeleteExchange": "DELETE", "PatchExchange": "PATCH"}

// clientMethod records the request a declarative client's method annotation names: Spring's
// @GetExchange and kin (or @HttpExchange), OpenFeign's @RequestLine.
func (j *javaWalker) clientMethod(c *jWebClass, simple string, a *ts.Node) {
	switch simple {
	case "RequestLine":
		s := j.annoStrings(a, "value")
		if len(s) != 1 {
			return
		}
		if m, p, ok := strings.Cut(strings.TrimSpace(s[0].s), " "); ok && routeMethods[m] {
			if i := strings.IndexByte(p, '?'); i >= 0 {
				p = p[:i]
			}
			j.clientRoute(m, "", strings.TrimSpace(p), s[0].at)
		}
	case "FeignClient", "Client", "RegisterRestClient":
	default:
		methods := []string{jExchangeVerbs[simple]}
		if simple == "HttpExchange" {
			methods = c.springMethods
			if s := j.annoStrings(a, "method"); len(s) == 1 && routeMethods[strings.ToUpper(s[0].s)] {
				methods = []string{strings.ToUpper(s[0].s)}
			}
			if methods == nil {
				methods = []string{"*"}
			}
		}
		paths := j.annoStrings(a, "value", "url")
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
					j.clientRoute(m, pre.s, p.s, p.at)
				}
			}
		}
	}
}

// clientRoute records a declarative client's request of method to path under prefix and the
// type's base, at the node at: a mention of the route, when it names a literal segment.
func (j *javaWalker) clientRoute(method, prefix, path string, at *ts.Node) {
	if j.webCls != nil && j.webCls.base != "" {
		prefix = j.webCls.base + "/" + strings.TrimPrefix(prefix, "/")
	}
	r := serverRoute(method, "", javaRoutePath(prefix, path))
	if !hasLiteral(r) {
		return
	}
	j.b.Mention(graph.Mention{From: j.from, Kind: graph.MentionAnchor, AnchorKind: graph.AnchorRoute,
		Text: r, Rel: graph.RelUses, Span: span(at)})
}

// hasLiteral reports whether a route ("METHOD /path") names a segment that is neither a variable
// nor the rest.
func hasLiteral(route string) bool {
	_, p, ok := strings.Cut(route, " ")
	if !ok {
		return false
	}
	for _, s := range strings.Split(p, "/") {
		if s != "" && s != "{}" && s != "**" {
			return true
		}
	}
	return false
}

// jRestTemplate are RestTemplate's request methods and the HTTP method each makes ("" when an
// HttpMethod argument names it).
var jRestTemplate = map[string]string{"getForObject": "GET", "getForEntity": "GET", "headForHeaders": "HEAD",
	"postForObject": "POST", "postForEntity": "POST", "postForLocation": "POST", "put": "PUT", "delete": "DELETE",
	"patchForObject": "PATCH", "optionsForAllow": "OPTIONS", "exchange": "", "execute": ""}

// jClientVerbs are WebClient's and RestClient's request starts.
var jClientVerbs = map[string]string{"get": "GET", "post": "POST", "put": "PUT", "patch": "PATCH",
	"delete": "DELETE", "head": "HEAD", "options": "OPTIONS"}

// clientCall records the request a client call makes: RestTemplate's, WebClient's and RestClient's
// uri(…), java.net.http's newBuilder chain.
func (j *javaWalker) clientCall(n, obj, name, args *ts.Node) {
	ws := j.web()
	if ws&(jSpringClient|jJdkHTTP) == 0 {
		return
	}
	m := string(j.raw(name))
	_, rt := jRestTemplate[m]
	if !rt && m != "uri" && m != "newBuilder" {
		return
	}
	a := j.named(args)
	switch {
	case rt && ws&jSpringClient != 0 && len(a) > 0:
		method := jRestTemplate[m]
		if (m == "put" || m == "delete") && ws&(jHelidon|jJavalin|jVertx) != 0 {
			return // a router's
		}
		if method == "" {
			if len(a) < 2 {
				return // exchange(RequestEntity, …): its URL is the entity's
			}
			method = "*"
			if v := j.text(j.lastIdent(a[1])); routeMethods[v] {
				method = v
			}
		}
		j.request(method, "", a[0])
	case m == "uri" && ws&jSpringClient != 0 && len(a) > 0 && j.typ(obj) == "method_invocation":
		verb := j.text(j.name(obj))
		method, ok := jClientVerbs[verb]
		if verb == "method" {
			ma := j.named(j.field(obj, "arguments"))
			if len(ma) != 1 {
				return
			}
			method, ok = j.text(j.lastIdent(ma[0])), true
			if !routeMethods[method] {
				method = "*"
			}
		}
		if !ok || len(j.named(j.field(obj, "arguments"))) > 0 && verb != "method" {
			return
		}
		j.request(method, j.clientBase(j.field(obj, "object")), a[0])
	case m == "newBuilder" && ws&jJdkHTTP != 0:
		j.jdkRequest(n, a)
	}
}

// jdkRequest records the request a java.net.http builder chain makes, from newBuilder(uri) up:
// its uri(…), and GET(), POST(…), PUT(…), DELETE() or method("X", …) (GET when none is named).
func (j *javaWalker) jdkRequest(n *ts.Node, a []*ts.Node) {
	var uri *ts.Node
	if len(a) == 1 {
		uri = a[0]
	}
	method := "GET"
	for p := n.Parent(); j.typ(p) == "method_invocation" && sameNode(j.field(p, "object"), n); n, p = p, p.Parent() {
		pa := j.named(j.field(p, "arguments"))
		switch m := j.text(j.name(p)); {
		case m == "uri" && len(pa) == 1:
			uri = pa[0]
		case m == "method" && len(pa) == 2:
			method = "*"
			if s, _, ok := j.jString(pa[0]); ok && routeMethods[strings.ToUpper(s)] {
				method = strings.ToUpper(s)
			}
		case routeMethods[m]:
			method = m
		}
	}
	if uri != nil {
		j.request(method, "", uri)
	}
}

// sameNode reports whether a and b are one node of the tree.
func sameNode(a, b *ts.Node) bool {
	return a != nil && b != nil && a.StartByte() == b.StartByte() && a.EndByte() == b.EndByte() && a.Symbol() == b.Symbol()
}

// request records a client's request of method to the URL expression at, under base.
func (j *javaWalker) request(method, base string, at *ts.Node) {
	p := clientPath(joinBase(base, j.url(at)))
	if p == "" {
		return
	}
	j.b.Mention(graph.Mention{From: j.from, Kind: graph.MentionAnchor, AnchorKind: graph.AnchorRoute,
		Text: method + " " + p, Rel: graph.RelUses, Span: span(at)})
}

// url is the text of a URL expression, computed parts as holes (routes.go): a URI template's
// "{id}" is one.
func (j *javaWalker) url(n *ts.Node) string {
	switch j.typ(n) {
	case "string_literal", "identifier":
		if s, _, ok := j.jString(n); ok {
			return templateHoles(s)
		}
	case "binary_expression":
		if j.hasToken(n, "+") {
			return j.url(j.field(n, "left")) + j.url(j.field(n, "right"))
		}
	case "parenthesized_expression":
		if c := j.named(n); len(c) == 1 {
			return j.url(c[0])
		}
	case "method_invocation":
		a := j.named(j.field(n, "arguments"))
		switch m := j.text(j.name(n)); {
		case (m == "create" || m == "of") && len(a) == 1:
			return j.url(a[0]) // URI.create(…)
		case (m == "format" || m == "formatted") && len(a) > 0:
			f := j.field(n, "object")
			if m == "format" {
				f = a[0]
			}
			if s, _, ok := j.jString(f); ok {
				return formatHoles(s)
			}
		}
	case "object_creation_expression":
		if a := j.named(j.field(n, "arguments")); len(a) == 1 && j.textIs(j.lastIdent(j.field(n, "type")), "URI") {
			return j.url(a[0])
		}
	}
	return hole
}

// templateHoles is a URI template with each "{…}" a hole.
func templateHoles(s string) string {
	if !strings.Contains(s, "{") {
		return s
	}
	var b strings.Builder
	depth := 0
	for _, c := range s {
		switch {
		case c == '{':
			if depth == 0 {
				b.WriteString(hole)
			}
			depth++
		case c == '}' && depth > 0:
			depth--
		case depth == 0:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// formatHoles is a printf format with each verb a hole ("%%" is '%').
func formatHoles(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			b.WriteByte(s[i])
			continue
		}
		if i+1 < len(s) && s[i+1] == '%' {
			b.WriteByte('%')
			i++
			continue
		}
		i++
		for i < len(s) && strings.IndexByte("+-# 0123456789.[]*", s[i]) >= 0 {
			i++
		}
		b.WriteString(hole)
	}
	return b.String()
}

// clientBase is the base URL a WebClient or RestClient variable or field of this file was made
// with (WebClient.create(url), builder().baseUrl(url)…build()), "" when none is known.
func (j *javaWalker) clientBase(recv *ts.Node) string {
	for j.typ(recv) == "method_invocation" {
		recv = j.field(recv, "object")
	}
	name := ""
	switch j.typ(recv) {
	case "identifier":
		name = j.text(recv)
	case "field_access":
		name = j.text(j.field(recv, "field"))
	default:
		return ""
	}
	if j.bases == nil {
		j.bases = map[string]string{}
		j.collectBases(j.root)
	}
	return j.bases[name]
}

// collectBases records each variable or field assigned a client made with a base URL; a name
// given two is given none.
func (j *javaWalker) collectBases(n *ts.Node) {
	for i := 0; i < n.ChildCount(); i++ {
		c := n.Child(i)
		var name, value *ts.Node
		switch j.typ(c) {
		case "variable_declarator":
			name, value = j.name(c), j.field(c, "value")
		case "assignment_expression":
			name, value = j.field(c, "left"), j.field(c, "right")
			if j.typ(name) == "field_access" {
				name = j.field(name, "field")
			}
		}
		if j.typ(name) == "identifier" && j.typ(value) == "method_invocation" {
			if b, ok := j.madeBase(value); ok {
				k := j.text(name)
				if old, twice := j.bases[k]; twice && old != b {
					b = ""
				}
				j.bases[k] = b
			}
		}
		j.collectBases(c)
	}
}

// madeBase is the base URL a client-making chain names: create(url) or baseUrl(url) in it.
func (j *javaWalker) madeBase(n *ts.Node) (string, bool) {
	for ; j.typ(n) == "method_invocation"; n = j.field(n, "object") {
		m := j.text(j.name(n))
		a := j.named(j.field(n, "arguments"))
		if (m == "baseUrl" || m == "create") && len(a) == 1 {
			u := j.url(a[0])
			if strings.Contains(u, hole) {
				return "", false
			}
			return u, true
		}
	}
	return "", false
}
