package syntactic

import (
	"go/ast"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// Mounts of Go servers (graph.MountFact): a prefix one file puts on the routes another declares.
// A router a function receives is keyed by the function and the parameter's place
// ("go:example.com/m/orders.Register#0"), one it returns by the function ("…Routes#return"), so
// the call that passes or mounts it and the function that declares its routes spell the key
// alike; a router a function makes and keeps is keyed by its name there.
//
// Read: chi's Mount("/api", orders.Routes()) and Route("/api", orders.Register); a router or a
// group passed to a package's function (orders.Register(r.Group("/orders")), v1.Register(api)),
// gin, echo, fiber and chi alike. A parameter is a router when its type is one (chi.Router,
// *gin.RouterGroup, *echo.Group, fiber.Router, *mux.Router, *http.ServeMux, …). Not read: a router
// passed to a method (h.Register(api): its type is not known by syntax), one held in a struct
// field, and gorilla's PathPrefix on a router another file made.

// goRouterTypes are the router types a parameter's type names, by package.
var goRouterTypes = map[goRouter]map[string]bool{
	goNetHTTP: setOf("ServeMux"),
	goGorilla: setOf("Router"),
	goChi:     setOf("Router", "Mux"),
	goGin:     setOf("Engine", "RouterGroup", "IRouter", "IRoutes"),
	goEcho:    setOf("Echo", "Group"),
	goFiber:   setOf("Router", "App", "Group"),
}

// goRouterMakers are the calls that make a router, by package.
var goRouterMakers = map[goRouter]map[string]bool{
	goNetHTTP: setOf("NewServeMux"),
	goGorilla: setOf("NewRouter"),
	goChi:     setOf("NewRouter", "NewMux"),
	goGin:     setOf("New", "Default"),
	goEcho:    setOf("New"),
	goFiber:   setOf("New"),
}

// pkgRouter is the router package a selector's package names, 0 for none.
func (g *goWalker) pkgRouter(x ast.Expr) goRouter {
	if id, ok := x.(*ast.Ident); ok {
		return goRouterOf(g.imports[id.Name])
	}
	return 0
}

// routerType reports whether a parameter's type is a router.
func (g *goWalker) routerType(t ast.Expr) bool {
	if s, ok := t.(*ast.StarExpr); ok {
		t = s.X
	}
	sel, ok := t.(*ast.SelectorExpr)
	return ok && goRouterTypes[g.pkgRouter(sel.X)][sel.Sel.Name]
}

// funcScopes starts a function's router keys: its router parameters' and, for a router it makes
// and returns, its return's.
func (g *goWalker) funcScopes(n *ast.FuncDecl) {
	g.routeScope, g.scopeBase, g.returned = nil, "", nil
	if g.routers() == 0 || n.Recv != nil || n.Name == nil {
		return
	}
	g.scopeBase = "go:" + g.ip + "." + n.Name.Name
	i := 0
	for _, f := range n.Type.Params.List {
		for _, id := range f.Names {
			if g.routerType(f.Type) {
				g.setScope(id.Name, g.scopeBase+"#"+strconv.Itoa(i))
			}
			i++
		}
	}
	if n.Body == nil {
		return
	}
	ast.Inspect(n.Body, func(x ast.Node) bool {
		switch x := x.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			for _, r := range x.Results {
				if id, ok := r.(*ast.Ident); ok {
					if g.returned == nil {
						g.returned = map[string]bool{}
					}
					g.returned[id.Name] = true
				}
			}
		}
		return true
	})
}

func (g *goWalker) setScope(name, scope string) {
	if g.routeScope == nil {
		g.routeScope = map[string]string{}
	}
	g.routeScope[name] = scope
}

// scopeOf is the key of the router a receiver is: a router parameter, a router the function makes
// or a group of one.
func (g *goWalker) scopeOf(x ast.Expr) string {
	if id, ok := x.(*ast.Ident); ok {
		return g.routeScope[id.Name]
	}
	return ""
}

// routeVar keys v = chi.NewRouter() (and the other routers' makers) by the function and v, or
// by its return when the function returns v; and a group v = r.Group("/x") by r's key.
func (g *goWalker) routeVar(lhs, rhs []ast.Expr) {
	if name, scope, ok := g.varScope(lhs, rhs); ok {
		g.setScope(name, scope)
	}
}

// varScope is the variable an assignment gives a router or a group and the router's key.
func (g *goWalker) varScope(lhs, rhs []ast.Expr) (string, string, bool) {
	if g.scopeBase == "" || len(lhs) != 1 || len(rhs) != 1 {
		return "", "", false
	}
	id, ok := lhs[0].(*ast.Ident)
	call, isCall := rhs[0].(*ast.CallExpr)
	if !ok || !isCall {
		return "", "", false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", "", false
	}
	if goRouterMakers[g.pkgRouter(sel.X)][sel.Sel.Name] {
		if g.returned[id.Name] {
			return id.Name, g.scopeBase + "#return", true
		}
		return id.Name, g.scopeBase + "~" + id.Name, true
	}
	if sel.Sel.Name == "Group" {
		if s := g.scopeOf(sel.X); s != "" {
			return id.Name, s, true
		}
	}
	return "", "", false
}

// funcKey is the key prefix of the package function a call names: F of this package or pkg.F of
// an import; "" for a method, a function value or a standard library function.
func (g *goWalker) funcKey(fn ast.Expr) string {
	switch fn := fn.(type) {
	case *ast.Ident:
		return "go:" + g.ip + "." + fn.Name
	case *ast.SelectorExpr:
		x, ok := fn.X.(*ast.Ident)
		if !ok {
			return ""
		}
		p := g.imports[x.Name]
		if p == "" || goRouterOf(p) != 0 || !strings.Contains(strings.Split(p, "/")[0], ".") {
			return ""
		}
		return "go:" + p + "." + fn.Sel.Name
	}
	return ""
}

// routerArg is the prefix and the key a call's argument passes a router with: a router variable
// (a parameter, one made here, a group) or a group made in place (r.Group("/x")).
func (g *goWalker) routerArg(a ast.Expr) (prefix, under string, ok bool) {
	switch a := a.(type) {
	case *ast.Ident:
		p, grouped := g.routePrefix[a.Name]
		s := g.routeScope[a.Name]
		return p, s, grouped || s != ""
	case *ast.CallExpr:
		sel, isSel := a.Fun.(*ast.SelectorExpr)
		if !isSel || sel.Sel.Name != "Group" || len(a.Args) == 0 {
			return "", "", false
		}
		_, under, known := g.routerArg(sel.X)
		if !known {
			return "", "", false
		}
		p, _, lit := stringArg(a.Args[0])
		if !lit {
			return "", under, false
		}
		return strings.TrimSuffix(g.prefixOf(sel.X), "/") + p, under, true
	}
	return "", "", false
}

// passCall records the routers a call of a package function passes: each a mount of the
// function's parameter at the router's prefix.
func (g *goWalker) passCall(e *ast.CallExpr) {
	if g.routers() == 0 || len(e.Args) == 0 {
		return
	}
	k := g.funcKey(e.Fun)
	if k == "" {
		return
	}
	for i, a := range e.Args {
		if p, under, ok := g.routerArg(a); ok {
			m := graph.MountFact{Scope: k + "#" + strconv.Itoa(i), Prefix: mountPrefix(p), Under: under, Span: g.nodeSpan(a)}
			if m.Scope != m.Under {
				g.b.Mount(m)
			}
		}
	}
}

// chiMount records chi's r.Mount("/api", orders.Routes()) (or a router variable of the function)
// and r.Route("/api", orders.Register).
func (g *goWalker) chiMount(sel *ast.SelectorExpr, args []ast.Expr) {
	var k string
	switch sel.Sel.Name {
	case "Mount":
		switch a := args[1].(type) {
		case *ast.CallExpr:
			if f := g.funcKey(a.Fun); f != "" {
				k = f + "#return"
			}
		case *ast.Ident:
			k = g.routeScope[a.Name]
		}
	case "Route":
		if f := g.funcKey(args[1]); f != "" {
			k = f + "#0"
		}
	}
	if k == "" {
		return
	}
	m := graph.MountFact{Scope: k, Under: g.scopeOf(sel.X), Span: g.nodeSpan(args[1])}
	if p, _, ok := stringArg(args[0]); ok {
		m.Prefix = mountPrefix(strings.TrimSuffix(g.prefixOf(sel.X), "/") + p)
	} else {
		m.Unknown = true
	}
	if m.Scope != m.Under {
		g.b.Mount(m)
	}
}
