package syntactic

import (
	"go/ast"
	"go/token"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// The routes a Go server declares, read from its router calls by syntax (graph.Declared at the
// pattern literal; the receiver's type is not checked, only that the file imports the router's
// package): net/http's Handle and HandleFunc ("GET /orders/{id}", a host dropped, a trailing '/'
// a subtree), gorilla/mux's with .Methods(…), chi's Get/Post/… and Method, gin's and echo's
// GET/POST/… and Handle/Add, fiber's Get/Post/…; a prefix from a Group or PathPrefix assigned to a
// variable in the same file, or a chi Route closure. Not read: a pattern computed at run time. A
// router mounted under a prefix elsewhere is a mount (gomounts.go); clients are goclients.go's.

// goRouter is a router package a file imports, by how its route calls are written.
type goRouter uint8

const (
	goNetHTTP goRouter = 1 << iota
	goGorilla
	goChi
	goGin   // GET, Any, Handle(method, path)
	goEcho  // GET, Any, Add(method, path)
	goFiber // Get, All
)

// goRouterOf is the router a package path is.
func goRouterOf(p string) goRouter {
	switch {
	case p == "net/http":
		return goNetHTTP
	case p == "github.com/gorilla/mux":
		return goGorilla
	case p == "github.com/go-chi/chi" || strings.HasPrefix(p, "github.com/go-chi/chi/v"):
		return goChi
	case p == "github.com/gin-gonic/gin":
		return goGin
	case p == "github.com/labstack/echo" || strings.HasPrefix(p, "github.com/labstack/echo/v"):
		return goEcho
	case strings.HasPrefix(p, "github.com/gofiber/fiber"):
		return goFiber
	}
	return 0
}

// routers is the routers the file imports.
func (g *goWalker) routers() goRouter {
	if g.routerSet == nil {
		var r goRouter
		for _, p := range g.imports {
			r |= goRouterOf(p)
		}
		g.routerSet = &r
	}
	return *g.routerSet
}

// stringArg is e's value when it is a string literal.
func stringArg(e ast.Expr) (string, *ast.BasicLit, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", nil, false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, lit, err == nil
}

// prefixOf is the route prefix a receiver carries: a variable a Group, PathPrefix or chi Route
// bound in this file.
func (g *goWalker) prefixOf(x ast.Expr) string {
	if id, ok := x.(*ast.Ident); ok {
		return g.routePrefix[id.Name]
	}
	return ""
}

// routeGroup records v := r.Group("/api") (gin, echo, fiber) and v := r.PathPrefix("/api").Subrouter()
// (gorilla) as the prefix v's routes carry.
func (g *goWalker) routeGroup(lhs []ast.Expr, rhs []ast.Expr) {
	if len(lhs) != 1 || len(rhs) != 1 || g.routers()&^goNetHTTP == 0 {
		return
	}
	id, ok := lhs[0].(*ast.Ident)
	if !ok {
		return
	}
	call, ok := rhs[0].(*ast.CallExpr)
	if !ok {
		return
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	if sel.Sel.Name == "Subrouter" {
		if inner, ok := sel.X.(*ast.CallExpr); ok {
			call = inner
			if sel, ok = inner.Fun.(*ast.SelectorExpr); !ok || sel.Sel.Name != "PathPrefix" {
				return
			}
		}
	}
	if (sel.Sel.Name != "Group" && sel.Sel.Name != "PathPrefix") || len(call.Args) == 0 {
		return
	}
	if p, _, ok := stringArg(call.Args[0]); ok && strings.HasPrefix(p, "/") {
		if g.routePrefix == nil {
			g.routePrefix = map[string]string{}
		}
		g.routePrefix[id.Name] = strings.TrimSuffix(g.prefixOf(sel.X), "/") + p
	}
}

// goVerbs are the route calls named for their method: gin and echo write them upper case, chi and
// fiber capitalised.
var goVerbs = map[string]string{
	"GET": "GET", "POST": "POST", "PUT": "PUT", "PATCH": "PATCH", "DELETE": "DELETE", "HEAD": "HEAD",
	"OPTIONS": "OPTIONS", "CONNECT": "CONNECT", "TRACE": "TRACE",
	"Get": "GET", "Post": "POST", "Put": "PUT", "Patch": "PATCH", "Delete": "DELETE", "Head": "HEAD",
	"Options": "OPTIONS", "Connect": "CONNECT", "Trace": "TRACE",
}

// routeCall records the route a router call declares, and returns what undoes a chi Route
// closure's prefix once its arguments are walked (nil when there is none).
func (g *goWalker) routeCall(e *ast.CallExpr) func() {
	rs := g.routers()
	sel, ok := e.Fun.(*ast.SelectorExpr)
	if rs == 0 || !ok || len(e.Args) < 2 {
		return nil
	}
	name := sel.Sel.Name
	// gorilla: r.HandleFunc("/x", h).Methods("GET", "POST").
	if name == "Methods" && rs&goGorilla != 0 {
		inner, ok := sel.X.(*ast.CallExpr)
		if !ok {
			return nil
		}
		isel, ok := inner.Fun.(*ast.SelectorExpr)
		if !ok || (isel.Sel.Name != "HandleFunc" && isel.Sel.Name != "Handle") || len(inner.Args) < 2 {
			return nil
		}
		for _, a := range e.Args {
			if m, _, ok := stringArg(a); ok {
				g.route(strings.ToUpper(m), g.prefixOf(isel.X), g.scopeOf(isel.X), inner.Args[0])
			}
		}
		g.methodsDone = append(g.methodsDone, inner)
		return nil
	}
	method, at := "", e.Args[0]
	switch {
	case (name == "Method" || name == "MethodFunc") && rs&goChi != 0,
		name == "Handle" && rs&goGin != 0, name == "Add" && rs&goEcho != 0:
		m, _, ok := stringArg(e.Args[0])
		if !ok || len(e.Args) < 3 {
			return nil
		}
		method, at = strings.ToUpper(m), e.Args[1]
	case name == "HandleFunc" || name == "Handle":
		for _, done := range g.methodsDone {
			if done == e {
				return nil
			}
		}
		if rs&(goNetHTTP|goGorilla|goChi) == 0 {
			return nil
		}
		p, lit, ok := stringArg(at)
		if !ok {
			return nil
		}
		method = "*"
		if m, rest, ok := strings.Cut(p, " "); ok && routeMethods[m] {
			method, p = m, strings.TrimLeft(rest, " ")
		}
		if x, ok := sel.X.(*ast.Ident); ok && g.imports[x.Name] == "net/http" || rs&(goGorilla|goChi) == 0 {
			// net/http's patterns: a host before the path, and a trailing '/' that serves the
			// subtree.
			if i := strings.IndexByte(p, '/'); i > 0 {
				p = p[i:]
			}
			if strings.HasSuffix(p, "/") {
				p += "{rest...}"
			}
		}
		if r := serverRoute(method, g.prefixOf(sel.X), p); r != "" {
			g.b.RouteOn(g.scopeOf(sel.X), g.from, r, graph.RelDefines, graph.Declared, g.span(lit.Pos()+1, lit.End()-1))
		}
		return nil
	case name == "Mount" && rs&goChi != 0:
		g.chiMount(sel, e.Args)
		return nil
	case name == "Route" && rs&goChi != 0:
		p, _, ok := stringArg(at)
		fn, isFn := e.Args[1].(*ast.FuncLit)
		if !isFn {
			g.chiMount(sel, e.Args)
			return nil
		}
		if !ok || fn.Type.Params == nil || len(fn.Type.Params.List) != 1 || len(fn.Type.Params.List[0].Names) != 1 {
			return nil
		}
		param := fn.Type.Params.List[0].Names[0].Name
		if g.routePrefix == nil {
			g.routePrefix = map[string]string{}
		}
		old, had := g.routePrefix[param]
		oldScope, hadScope := g.routeScope[param]
		g.routePrefix[param] = strings.TrimSuffix(g.prefixOf(sel.X), "/") + p
		if s := g.scopeOf(sel.X); s != "" {
			g.setScope(param, s)
		}
		return func() {
			if had {
				g.routePrefix[param] = old
			} else {
				delete(g.routePrefix, param)
			}
			if hadScope {
				g.routeScope[param] = oldScope
			} else if g.routeScope != nil {
				delete(g.routeScope, param)
			}
		}
	case (name == "Any" && rs&(goGin|goEcho) != 0) || (name == "All" && rs&goFiber != 0):
		method = "*"
	default:
		v, ok := goVerbs[name]
		upper := name == v
		if !ok || upper && rs&(goGin|goEcho) == 0 || !upper && rs&(goChi|goFiber) == 0 {
			return nil
		}
		method = v
	}
	g.route(method, g.prefixOf(sel.X), g.scopeOf(sel.X), at)
	return nil
}

// route records the route of method at the path literal at, under prefix, on the router keyed
// scope.
func (g *goWalker) route(method, prefix, scope string, at ast.Expr) {
	p, lit, ok := stringArg(at)
	if !ok {
		return
	}
	if r := serverRoute(method, prefix, p); r != "" {
		g.b.RouteOn(scope, g.from, r, graph.RelDefines, graph.Declared, g.span(lit.Pos()+1, lit.End()-1))
	}
}
