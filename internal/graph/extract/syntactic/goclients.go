package syntactic

import (
	"go/ast"
	"go/token"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// The routes a Go client requests (inferred route mentions, as TypeScript's; routes.go's path
// rules), read by syntax in a file that imports the client: net/http's Get, Head, Post and
// PostForm (the package's, or a client's: Get and Head with one argument, Post and PostForm only
// in a file with no other router), NewRequest and NewRequestWithContext (a literal method or
// http.MethodX; any method when computed); resty's request methods on a chain through R(), and
// Execute(method, url), with the base a client variable of this file was made with
// (resty.New().SetBaseURL(url)). A URL is a literal, + of strings, fmt.Sprintf's format (a literal
// or a string constant of this file; a verb a variable), url.JoinPath and path.Join of them, a
// string constant of this file or a variable of the function given one (u.String() of a URL
// url.Parse read); a computed base before '/' is dropped. A function that makes a request
// of its parameter is a client wrapper (goclientwrap.go). Not read: a URL built with url.URL, a
// request built in one function and sent in another, other clients (the generated ones of an
// OpenAPI spec).

// goAnchorPkgs are the import paths a Go file names when it holds a form this package reads as an
// anchor (Supersedes): the routers (goRouterOf), the clients, and os for the environment; and a
// test's Setenv (testing's), and a string starting with '/' or with a base address's verb before
// one (a path, or a Sprintf format of one, a client wrapper of another file may be called with),
// and a page global a rendered script sets (window.NAME =), and a request written as text
// (routetext.go: "GET /x").
var goAnchorPkgs = []string{`"net/http"`, "github.com/gorilla/mux", "github.com/go-chi/chi", "github.com/gin-gonic/gin",
	"github.com/labstack/echo", "github.com/gofiber/fiber", "github.com/go-resty/resty", "resty.dev/", `"os"`, ".Setenv(", `"/`,
	`"%s/`, `"%v/`, "window.", `"GET `, `"POST `, `"PUT `, `"PATCH `, `"DELETE `}

// goClient is an HTTP client package a file imports.
type goClient uint8

const (
	goHTTPClient goClient = 1 << iota // net/http
	goResty
)

// goClients is the clients the file imports.
func (g *goWalker) goClients() goClient {
	if g.clientSet == nil {
		var c goClient
		for _, p := range g.imports {
			switch {
			case p == "net/http":
				c |= goHTTPClient
			case strings.HasPrefix(p, "github.com/go-resty/resty") || strings.HasPrefix(p, "resty.dev/"):
				c |= goResty
			}
		}
		g.clientSet = &c
	}
	return *g.clientSet
}

// goHTTPCalls are net/http's request functions: the method each makes, and the URL argument's
// place and the arguments the call takes.
var goHTTPCalls = map[string]struct {
	method    string
	url, argc int
}{
	"Get": {"GET", 0, 1}, "Head": {"HEAD", 0, 1}, "Post": {"POST", 0, 3}, "PostForm": {"POST", 0, 2},
	"NewRequest": {"", 1, 3}, "NewRequestWithContext": {"", 2, 4},
}

// goRestyVerbs are resty's request methods.
var goRestyVerbs = map[string]string{"Get": "GET", "Post": "POST", "Put": "PUT", "Patch": "PATCH",
	"Delete": "DELETE", "Head": "HEAD", "Options": "OPTIONS"}

// clientCall records the request a client call makes.
func (g *goWalker) clientCall(e *ast.CallExpr) {
	sel, ok := e.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	name := sel.Sel.Name
	hc, isHTTP := goHTTPCalls[name]
	rv, isResty := goRestyVerbs[name]
	if !isHTTP && !isResty && name != "Execute" {
		return
	}
	cs := g.goClients()
	if cs == 0 {
		return
	}
	pkg := ""
	if x, ok := sel.X.(*ast.Ident); ok {
		pkg = g.imports[x.Name]
	}
	switch {
	case cs&goResty != 0 && g.restyChain(sel.X):
		switch {
		case isResty && len(e.Args) == 1:
			g.goRequest(rv, -1, g.restyBase(sel.X), e.Args[0])
		case name == "Execute" && len(e.Args) == 2:
			g.goRequest(g.goMethod(e.Args[0]), g.paramOf(e.Args[0]), g.restyBase(sel.X), e.Args[1])
		}
	case cs&goHTTPClient != 0 && isHTTP && len(e.Args) == hc.argc:
		method, mp := hc.method, -1
		if method == "" {
			if pkg != "net/http" {
				return // NewRequest is the package's
			}
			method, mp = g.goMethod(e.Args[hc.url-1]), g.paramOf(e.Args[hc.url-1])
		} else if pkg != "net/http" && hc.argc > 1 && g.routers()&^goNetHTTP != 0 {
			return // a router's Post(path, handlers…)
		}
		g.goRequest(method, mp, "", e.Args[hc.url])
	}
}

// goMethod is the HTTP method an expression names: a string literal, http.MethodX; any ("*")
// when computed.
func (g *goWalker) goMethod(e ast.Expr) string {
	if s, _, ok := stringArg(e); ok && routeMethods[strings.ToUpper(s)] {
		return strings.ToUpper(s)
	}
	if sel, ok := e.(*ast.SelectorExpr); ok {
		if m := strings.ToUpper(strings.TrimPrefix(sel.Sel.Name, "Method")); routeMethods[m] {
			return m
		}
	}
	return "*"
}

// restyChain reports whether a call's receiver is a resty request: a chain through R() or
// NewRequest().
func (g *goWalker) restyChain(x ast.Expr) bool {
	for {
		c, ok := x.(*ast.CallExpr)
		if !ok {
			return false
		}
		s, ok := c.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		if (s.Sel.Name == "R" || s.Sel.Name == "NewRequest") && len(c.Args) == 0 {
			return true
		}
		x = s.X
	}
}

// restyBase is the base the client a resty chain starts from was made with in this file.
func (g *goWalker) restyBase(x ast.Expr) string {
	for {
		switch v := x.(type) {
		case *ast.CallExpr:
			s, ok := v.Fun.(*ast.SelectorExpr)
			if !ok {
				return ""
			}
			if s.Sel.Name == "SetBaseURL" || s.Sel.Name == "SetHostURL" {
				if len(v.Args) == 1 {
					return g.goURL(v.Args[0])
				}
			}
			x = s.X
		case *ast.Ident:
			return g.clientBases[v.Name]
		default:
			return ""
		}
	}
}

// clientVar records c := resty.New().SetBaseURL(url) (or SetHostURL) as the base c's requests
// carry.
func (g *goWalker) clientVar(lhs, rhs []ast.Expr) {
	if len(lhs) != 1 || len(rhs) != 1 || g.goClients()&goResty == 0 {
		return
	}
	id, ok := lhs[0].(*ast.Ident)
	if !ok {
		return
	}
	if b := g.restyBase(rhs[0]); b != "" && !strings.Contains(b, hole) {
		if g.clientBases == nil {
			g.clientBases = map[string]string{}
		}
		g.clientBases[id.Name] = b
	}
}

// goRequest records a client's request of method (the function's parameter at methodParam, -1
// for none) to the URL expression at, under base; one whose URL ends in a parameter of the
// function makes the function a client wrapper instead (goclientwrap.go).
func (g *goWalker) goRequest(method string, methodParam int, base string, at ast.Expr) {
	text := joinBase(base, g.goURL(at))
	if g.requestSink(method, methodParam, text, at) {
		return
	}
	p := clientPath(unmark(text))
	if p == "" {
		return
	}
	g.b.Mention(graph.Mention{From: g.from, Kind: graph.MentionAnchor, AnchorKind: graph.AnchorRoute,
		Text: method + " " + p, Rel: graph.RelUses, Span: g.span(at.Pos(), at.End())})
}

// goURL is the text of a URL expression, computed parts as holes (routes.go).
func (g *goWalker) goURL(e ast.Expr) string {
	switch v := e.(type) {
	case *ast.BasicLit:
		if s, _, ok := stringArg(v); ok {
			return s
		}
	case *ast.BinaryExpr:
		if v.Op == token.ADD {
			return g.goURL(v.X) + g.goURL(v.Y)
		}
	case *ast.ParenExpr:
		return g.goURL(v.X)
	case *ast.Ident:
		return g.goLocalURL(v)
	case *ast.CallExpr:
		if g.joinCall(v) != "" {
			return g.joinURL(v.Args)
		}
		if s, ok := v.Fun.(*ast.SelectorExpr); ok && len(v.Args) > 0 && s.Sel.Name == "Sprintf" {
			if x, ok := s.X.(*ast.Ident); ok && g.imports[x.Name] == "fmt" {
				if f, _, ok := stringArg(v.Args[0]); ok {
					return formatHoles(f)
				}
				// A format a constant of the file holds: pathRepo = "%s/api/repos/%d".
				if id, ok := v.Args[0].(*ast.Ident); ok && !g.boundInside(id.Name) {
					if f, ok := g.goConst(id.Name); ok {
						return formatHoles(f)
					}
				}
			}
		}
		// u.String() of a variable holding a URL (u, err := url.Parse(…)).
		if s, ok := v.Fun.(*ast.SelectorExpr); ok && len(v.Args) == 0 && s.Sel.Name == "String" {
			if x, ok := s.X.(*ast.Ident); ok {
				if t, ok := g.urlIdent(x.Name); ok {
					return t
				}
			}
		}
	}
	return hole
}

// goConst is the string a package-level constant of this file holds (a literal, or + of them);
// false when none, or more than one, of that name does.
func (g *goWalker) goConst(name string) (string, bool) {
	if g.consts == nil {
		g.consts = map[string]*string{}
		for _, it := range g.items {
			d, ok := it.decl.(*ast.GenDecl)
			if !ok || d.Tok != token.CONST {
				continue
			}
			for _, sp := range d.Specs {
				vs, ok := sp.(*ast.ValueSpec)
				if !ok || len(vs.Values) != len(vs.Names) {
					continue
				}
				for i, n := range vs.Names {
					if _, twice := g.consts[n.Name]; twice {
						g.consts[n.Name] = nil
						continue
					}
					if s, ok := goLiteral(vs.Values[i]); ok {
						g.consts[n.Name] = &s
					} else {
						g.consts[n.Name] = nil
					}
				}
			}
		}
	}
	if s := g.consts[name]; s != nil {
		return *s, true
	}
	return "", false
}

// goLiteral is a string literal's value, or + of them.
func goLiteral(e ast.Expr) (string, bool) {
	switch v := e.(type) {
	case *ast.BasicLit:
		if v.Kind == token.STRING {
			s, err := strconv.Unquote(v.Value)
			return s, err == nil
		}
	case *ast.BinaryExpr:
		if v.Op == token.ADD {
			l, ok1 := goLiteral(v.X)
			r, ok2 := goLiteral(v.Y)
			return l + r, ok1 && ok2
		}
	case *ast.ParenExpr:
		return goLiteral(v.X)
	}
	return "", false
}
