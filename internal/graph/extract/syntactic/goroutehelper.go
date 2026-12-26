package syntactic

import (
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// Routes registered through a function of the file, which hands a pattern it is given to a router:
//
//	api := func(pattern string, h http.HandlerFunc) { mux.Handle(pattern, s.authed(h)) }
//	api("GET /api/history", s.history)
//
// The function is a local variable holding a closure, or a function or method the file declares.
// A call of it with a literal pattern is read as the router's own call it makes, the call's
// arguments in place of its parameters ("GET "+path with them), and declares the route there. Not
// read: a function another file declares, one given a pattern that is no literal, and a router the
// function makes itself.

// routeHelper is a function that may register a route it is given: its parameters' names by place,
// and the calls its body makes with one of them.
type routeHelper struct {
	params []string
	calls  []*ast.CallExpr
}

// helperOf is the route helper a function is, nil when it passes no parameter on to a call.
func helperOf(typ *ast.FuncType, body *ast.BlockStmt) *routeHelper {
	if typ == nil || typ.Params == nil || body == nil {
		return nil
	}
	h := &routeHelper{}
	for _, f := range typ.Params.List {
		if len(f.Names) == 0 {
			h.params = append(h.params, "")
		}
		for _, id := range f.Names {
			h.params = append(h.params, id.Name)
		}
	}
	made := map[string]bool{} // the body's own variables: a router among them is not the caller's
	passes := func(e ast.Expr) bool {
		found := false
		ast.Inspect(e, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			found = found || ok && id.Name != "_" && slices.Contains(h.params, id.Name)
			_, lit := n.(*ast.FuncLit)
			return !lit
		})
		return found
	}
	ast.Inspect(body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.AssignStmt:
			for _, l := range n.Lhs {
				if id, ok := l.(*ast.Ident); ok {
					made[id.Name] = true
				}
			}
		case *ast.CallExpr:
			c := n
			if sel, ok := n.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Methods" {
				if inner, ok := sel.X.(*ast.CallExpr); ok { // gorilla: r.Handle(p, h).Methods("GET")
					c = inner
				}
			}
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && made[id.Name] {
					return true
				}
			}
			for _, a := range c.Args[:min(2, len(c.Args))] {
				if passes(a) {
					h.calls = append(h.calls, n)
					return c == n
				}
			}
		}
		return true
	})
	if len(h.calls) == 0 {
		return nil
	}
	return h
}

// routeFuncs records the closures an assignment's variables hold.
func (g *goWalker) routeFuncs(lhs, rhs []ast.Expr) {
	if g.routers() == 0 || len(lhs) != len(rhs) {
		return
	}
	for i, r := range rhs {
		lit, ok := r.(*ast.FuncLit)
		id, isIdent := lhs[i].(*ast.Ident)
		if !ok || !isIdent {
			continue
		}
		if bd := g.inCurrent(id.Name); bd != nil {
			if h := helperOf(lit.Type, lit.Body); h != nil {
				if g.routeLocals == nil {
					g.routeLocals = map[*binding]*routeHelper{}
				}
				g.routeLocals[bd] = h
			}
		}
	}
}

// helperNamed is the route helper a call names, nil for none.
func (g *goWalker) helperNamed(fn ast.Expr) *routeHelper {
	if id, ok := fn.(*ast.Ident); ok {
		if h := g.routeLocals[g.lookup(id.Name)]; h != nil {
			return h
		}
	}
	if g.routeDecls == nil {
		g.routeDecls = map[string]*routeHelper{}
		for _, it := range g.items {
			d, ok := it.decl.(*ast.FuncDecl)
			if !ok || d.Name == nil {
				continue
			}
			k := d.Name.Name
			if d.Recv != nil {
				t, _ := receiverType(d.Recv)
				if t == nil {
					continue
				}
				k = t.Name + "." + k
			}
			if h := helperOf(d.Type, d.Body); h != nil {
				g.routeDecls["go:"+g.ip+"."+k] = h
			}
		}
	}
	if len(g.routeDecls) == 0 {
		return nil
	}
	return g.routeDecls[g.calleeKey(fn)]
}

// helperDepth bounds helpers that call helpers.
const helperDepth = 3

// helperCall records the routes a call of a route helper declares.
func (g *goWalker) helperCall(e *ast.CallExpr) {
	if g.routers() == 0 || !slices.ContainsFunc(e.Args, func(a ast.Expr) bool {
		s, _, ok := stringArg(a)
		return ok && strings.Contains(s, "/")
	}) {
		return
	}
	g.helperRoutes(e, helperDepth)
}

func (g *goWalker) helperRoutes(e *ast.CallExpr, depth int) {
	h := g.helperNamed(e.Fun)
	if h == nil || depth == 0 {
		return
	}
	args := map[string]ast.Expr{}
	for i, p := range h.params {
		if p != "" && p != "_" && i < len(e.Args) {
			args[p] = e.Args[i]
		}
	}
	was := g.routeAt
	defer func() { g.routeAt = was }()
	if was == nil {
		for _, a := range e.Args {
			if s, lit, ok := stringArg(a); ok && strings.Contains(s, "/") {
				sp := g.span(lit.Pos()+1, lit.End()-1)
				g.routeAt = &sp
				break
			}
		}
	}
	for _, c := range h.calls {
		call := given(c, args).(*ast.CallExpr)
		if undo := g.routeCall(call); undo != nil {
			undo()
		}
		g.helperRoutes(call, depth-1)
	}
}

// given is an expression of a helper's body with the caller's arguments for its parameters; two
// literals joined are one.
func given(e ast.Expr, args map[string]ast.Expr) ast.Expr {
	switch e := e.(type) {
	case *ast.Ident:
		if a := args[e.Name]; a != nil {
			return a
		}
	case *ast.ParenExpr:
		return given(e.X, args)
	case *ast.SelectorExpr:
		return &ast.SelectorExpr{X: given(e.X, args), Sel: e.Sel}
	case *ast.BinaryExpr:
		x, y := given(e.X, args), given(e.Y, args)
		if a, _, ok := stringArg(x); ok && e.Op == token.ADD {
			if b, _, ok := stringArg(y); ok {
				return &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(a + b)}
			}
		}
	case *ast.CallExpr:
		c := &ast.CallExpr{Fun: given(e.Fun, args), Lparen: e.Lparen, Rparen: e.Rparen}
		for _, a := range e.Args {
			c.Args = append(c.Args, given(a, args))
		}
		return c
	}
	return e
}

// patternSpan is where a route's pattern is written: the literal's text, or the helper's caller's.
func (g *goWalker) patternSpan(lit *ast.BasicLit) graph.Span {
	if g.routeAt != nil {
		return *g.routeAt
	}
	return g.span(lit.Pos()+1, lit.End()-1)
}
