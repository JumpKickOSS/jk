package syntactic

import (
	"go/ast"
	"strings"

	ts "github.com/odvcencio/gotreesitter"
)

// Requests written as text, with no client call that makes them: what a test's table, a fake
// server's routing map or a log line holds, and what a route's rename has to change as surely as
// a client's call (graph.Builder.RouteText). Two forms, in every language this package reads:
//
//   - a string written whole as a method and a URL or path: "GET /orders",
//     "POST http://shop.test/api/orders/1" (a fake fetch's key, a mux pattern another router
//     reads, a message);
//   - a row of a table, a composite or array literal, or an object, whose elements are one
//     method (a literal of an HTTP method written in capitals, or any case under a key named
//     method; Go's http.MethodX) and a path: {"POST", "/api/orders", body, 201},
//     ["GET", "/orders/1"], { method: "get", path: "/orders" }. The first element that is a path
//     is the request's; a computed base before it is dropped (srv.URL + "/orders").
//
// A literal path with a concrete segment ("/orders/7") fits a route's variable, as a client's
// does. What fits no route links nothing.

// routeWords is the request a string written whole as a method and a URL names ("GET /orders"),
// "" for any other string.
func routeWords(s string) string {
	m, rest, ok := strings.Cut(s, " ")
	if !ok || !routeMethods[m] {
		return ""
	}
	p := clientPath(strings.TrimLeft(rest, " "))
	if p == "" {
		return ""
	}
	return m + " " + p
}

// rowMethod is the method a row's element names, "" when it names none: a literal in capitals,
// or in any case under a key named method.
func rowMethod(s, key string) string {
	if routeMethods[s] {
		return s
	}
	if u := strings.ToUpper(s); strings.EqualFold(key, "method") && routeMethods[u] {
		return u
	}
	return ""
}

// routeString records the request a Go string literal written whole as one names.
func (g *goWalker) routeString(lit *ast.BasicLit) {
	s, _, ok := stringArg(lit)
	if !ok || len(s) < 5 || s[0] < 'A' || s[0] > 'Z' {
		return
	}
	if r := routeWords(s); r != "" {
		g.b.RouteText(g.from, r, g.span(lit.Pos(), lit.End()))
	}
}

// routeRow records the request a Go composite literal's elements name as a row.
func (g *goWalker) routeRow(elts []ast.Expr) {
	if len(elts) < 2 {
		return
	}
	method, path := "", ""
	var at ast.Expr
	for _, e := range elts {
		key := ""
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			e = kv.Value
			if id, ok := kv.Key.(*ast.Ident); ok {
				key = id.Name
			}
		}
		switch v := e.(type) {
		case *ast.BasicLit:
			if s, _, ok := stringArg(v); ok {
				if m := rowMethod(s, key); m != "" {
					if method != "" {
						return // two methods: not one request
					}
					method = m
					continue
				}
			}
		case *ast.SelectorExpr:
			if x, ok := v.X.(*ast.Ident); ok && g.imports[x.Name] == "net/http" {
				if m := strings.ToUpper(strings.TrimPrefix(v.Sel.Name, "Method")); strings.HasPrefix(v.Sel.Name, "Method") && routeMethods[m] {
					if method != "" {
						return
					}
					method = m
				}
			}
			continue
		case *ast.BinaryExpr:
		default:
			continue
		}
		if at == nil {
			if p := clientPath(unmark(g.goURL(e))); p != "" {
				at, path = e, p
			}
		}
	}
	if method != "" && at != nil {
		g.b.RouteText(g.from, method+" "+path, g.span(at.Pos(), at.End()))
	}
}

// routeString records the request a TypeScript or JavaScript string written whole as one names.
func (g *tsWalker) routeString(n *ts.Node) {
	raw := g.raw(n)
	if len(raw) < 7 || raw[1] < 'A' || raw[1] > 'Z' {
		return
	}
	s, _, ok := g.stringValue(n)
	if !ok {
		return
	}
	if r := routeWords(s); r != "" {
		g.b.RouteText(g.from, r, span(n))
	}
}

// routeRow records the request an array's elements or an object's values name as a row.
func (g *tsWalker) routeRow(n *ts.Node) {
	els := g.named(n)
	if len(els) < 2 {
		return
	}
	method, path := "", ""
	var at *ts.Node
	for _, e := range els {
		key := ""
		if g.typ(e) == "pair" {
			k := g.field(e, "key")
			if s, _, ok := g.stringValue(k); ok {
				key = s
			} else {
				key = g.text(k)
			}
			e = g.field(e, "value")
		}
		switch g.typ(e) {
		case "string":
			if s, _, ok := g.stringValue(e); ok {
				if m := rowMethod(s, key); m != "" {
					if method != "" {
						return
					}
					method = m
					continue
				}
			}
		case "template_string", "binary_expression":
		default:
			continue
		}
		if at == nil {
			if p := clientPath(unmark(g.url(e))); p != "" {
				at, path = e, p
			}
		}
	}
	if method != "" && at != nil {
		g.b.RouteText(g.from, method+" "+path, span(at))
	}
}
