package syntactic

import (
	"go/ast"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/graph/extract/ids"
)

// Go's client wrappers (clientwrap.go): a function or method of a string parameter it makes a
// request's URL end in, with net/http or resty, or passes on to another wrapper; a call of one
// with a path. A wrapper's key is "go:<import path>.<Func>#i" or "go:<import path>.<Type>.<Method>#i";
// a callee is this package's function, a function of an imported package of the workspace's
// modules, or a method of a variable whose type the syntax names in one. A string variable of the
// function holds the URL it is first given (+, fmt.Sprintf of a literal or a constant format,
// url.JoinPath, path.Join), until it is assigned again; u, err := url.Parse(x) holds x's, and
// u.String() is it.

// wrapFunc starts a function's client reading: its key and its string parameters.
func (g *goWalker) wrapFunc(n *ast.FuncDecl) {
	g.wrapKey, g.urlParams, g.urlVals = "", nil, nil
	if n.Name == nil {
		return
	}
	if n.Recv == nil {
		g.wrapKey = "go:" + g.ip + "." + n.Name.Name
	} else if t, _ := receiverType(n.Recv); t != nil {
		g.wrapKey = "go:" + g.ip + "." + t.Name + "." + n.Name.Name
	} else {
		return
	}
	i := 0
	for _, f := range n.Type.Params.List {
		str := false
		if id, ok := f.Type.(*ast.Ident); ok && id.Name == "string" {
			str = true
		}
		if len(f.Names) == 0 {
			i++
			continue
		}
		for _, id := range f.Names {
			if str && id.Name != "_" {
				if bd := g.inCurrent(id.Name); bd != nil {
					if g.urlParams == nil {
						g.urlParams = map[*binding]int{}
					}
					g.urlParams[bd] = i
				}
			}
			i++
		}
	}
}

// defineFuncs records the file's functions and methods as wrapper keys it may define.
func (g *goWalker) defineFuncs() {
	for _, it := range g.items {
		d, ok := it.decl.(*ast.FuncDecl)
		if !ok || d.Name == nil {
			continue
		}
		if d.Recv == nil {
			g.wraps.define("go:" + g.ip + "." + d.Name.Name)
		} else if t, _ := receiverType(d.Recv); t != nil {
			g.wraps.define("go:" + g.ip + "." + t.Name + "." + d.Name.Name)
		}
	}
}

// urlTexts is the URL text each of an assignment's variables is given ("" for none known), read
// before the assignment binds them; setURLs records them after.
func (g *goWalker) urlTexts(lhs, rhs []ast.Expr) []string {
	if g.wrapKey == "" {
		return nil
	}
	vals := make([]string, len(lhs))
	switch {
	case len(lhs) == len(rhs):
		for i, r := range rhs {
			vals[i] = g.goURL(r)
		}
	case len(lhs) == 2 && len(rhs) == 1: // u, err := url.JoinPath(…), url.Parse(…)
		if c, ok := rhs[0].(*ast.CallExpr); ok {
			switch {
			case g.joinCall(c) == "net/url":
				vals[0] = g.goURL(c)
			case g.urlParse(c):
				vals[0] = g.goURL(c.Args[0])
			}
		}
	}
	return vals
}

// setURLs records the URL text a string variable of the function is given (or forgets it, for a
// variable given another value).
func (g *goWalker) setURLs(lhs []ast.Expr, vals []string, define bool) {
	if vals == nil {
		return
	}
	for i, l := range lhs {
		id, ok := l.(*ast.Ident)
		if !ok || id.Name == "_" {
			continue
		}
		bd := g.inCurrent(id.Name)
		if !define {
			bd = g.lookup(id.Name)
		}
		if bd == nil {
			continue
		}
		if _, param := g.urlParams[bd]; param {
			delete(g.urlParams, bd)
		}
		if v := vals[i]; v != "" && v != hole && strings.ContainsAny(v, "/"+markStart) {
			if g.urlVals == nil {
				g.urlVals = map[*binding]string{}
			}
			g.urlVals[bd] = v
		} else {
			delete(g.urlVals, bd)
		}
	}
}

// joinCall is "net/url" for url.JoinPath(…) and "path" for path.Join(…); "" otherwise.
func (g *goWalker) joinCall(c *ast.CallExpr) string {
	s, ok := c.Fun.(*ast.SelectorExpr)
	if !ok {
		return ""
	}
	x, ok := s.X.(*ast.Ident)
	if !ok {
		return ""
	}
	switch p := g.imports[x.Name]; {
	case p == "net/url" && s.Sel.Name == "JoinPath", p == "path" && s.Sel.Name == "Join":
		return p
	}
	return ""
}

// urlParse reports whether a call is url.Parse(…) or url.ParseRequestURI(…) of one argument.
func (g *goWalker) urlParse(c *ast.CallExpr) bool {
	s, ok := c.Fun.(*ast.SelectorExpr)
	if !ok || len(c.Args) != 1 || s.Sel.Name != "Parse" && s.Sel.Name != "ParseRequestURI" {
		return false
	}
	x, ok := s.X.(*ast.Ident)
	return ok && g.imports[x.Name] == "net/url"
}

// joinURL is the URL text of url.JoinPath's or path.Join's arguments.
func (g *goWalker) joinURL(args []ast.Expr) string {
	var b strings.Builder
	for i, a := range args {
		s := g.goURL(a)
		if i > 0 {
			b.WriteByte('/')
			s = strings.TrimPrefix(s, "/")
		}
		b.WriteString(strings.TrimSuffix(s, "/"))
	}
	return b.String()
}

// urlIdent is the URL text a variable of the function holds; false for one it does not know.
func (g *goWalker) urlIdent(name string) (string, bool) {
	if g.wrapKey == "" {
		return "", false
	}
	bd := g.lookup(name)
	if bd == nil {
		return "", false
	}
	if i, ok := g.urlParams[bd]; ok {
		return paramMark(i), true
	}
	if v, ok := g.urlVals[bd]; ok {
		return v, true
	}
	return "", false
}

// paramOf is the place of the function's string parameter an expression is, -1 for none.
func (g *goWalker) paramOf(e ast.Expr) int {
	id, ok := e.(*ast.Ident)
	if !ok || g.wrapKey == "" {
		return -1
	}
	if bd := g.lookup(id.Name); bd != nil {
		if i, ok := g.urlParams[bd]; ok {
			return i
		}
	}
	return -1
}

// inModules reports whether an import path is a package of the workspace's Go modules.
func (g *goWalker) inModules(p string) bool {
	for _, m := range g.goMods {
		if p == m || strings.HasPrefix(p, m+"/") {
			return true
		}
	}
	return false
}

// calleeKey is the wrapper key prefix of the function or method a call names, "" for one that
// cannot be a wrapper of the workspace.
func (g *goWalker) calleeKey(fn ast.Expr) string {
	switch fn := fn.(type) {
	case *ast.Ident:
		if goPredeclared[fn.Name] {
			return ""
		}
		if bd := g.lookup(fn.Name); bd != nil && bd.sym != ids.Go(g.mod, g.ip, ids.Method(fn.Name, "")).String() {
			return ""
		}
		return "go:" + g.ip + "." + fn.Name
	case *ast.SelectorExpr:
		if x, ok := fn.X.(*ast.Ident); ok && g.lookup(x.Name) == nil {
			if p := g.imports[x.Name]; p != "" && g.inModules(p) {
				return "go:" + p + "." + fn.Sel.Name
			}
			return ""
		}
		t := g.typeOf(fn.X)
		if !isNamedDesc(t) {
			return ""
		}
		if i := strings.LastIndexByte(t, '.'); i > 0 && (t[:i] == g.ip || g.inModules(t[:i])) {
			return "go:" + t + "." + fn.Sel.Name
		}
	}
	return ""
}

// wrapperCall reads a call of a function that may be a client wrapper: an argument that is a
// request's path is a call of it, one ending in a parameter of the function makes the function
// a wrapper too.
func (g *goWalker) wrapperCall(e *ast.CallExpr) {
	if len(e.Args) == 0 {
		return
	}
	var texts []string
	for j, a := range e.Args {
		switch a.(type) {
		case *ast.BasicLit, *ast.BinaryExpr, *ast.Ident, *ast.CallExpr, *ast.ParenExpr:
		default:
			continue
		}
		t := g.goURL(a)
		if !strings.ContainsAny(t, "/"+markStart) {
			continue
		}
		if texts == nil {
			texts = make([]string, len(e.Args))
		}
		texts[j] = t
	}
	if texts == nil {
		return
	}
	k := g.calleeKey(e.Fun)
	if k == "" {
		return
	}
	args := make([]wrapArg, len(e.Args))
	for j, a := range e.Args {
		args[j] = wrapArg{param: g.paramOf(a)}
		if m := g.goMethod(a); m != "*" {
			args[j].method = m
		}
	}
	for j, t := range texts {
		if t == "" {
			continue
		}
		callee := k + "#" + strconv.Itoa(j)
		sp := g.span(e.Args[j].Pos(), e.Args[j].End())
		if prefix, i, ok := endParam(t); ok && g.wrapKey != "" {
			if !g.wraps.passes(callee, prefix) {
				continue
			}
			g.wraps.sinks = append(g.wraps.sinks, wrapSink{key: g.wrapKey + "#" + strconv.Itoa(i), prefix: prefix, methodParam: -1,
				callee: callee, args: args, span: sp})
			if !strings.HasSuffix(prefix, "/") {
				continue
			}
		}
		if p := clientPath(unmark(t)); p != "" {
			g.wraps.calls = append(g.wraps.calls, wrapCall{callee: callee, path: p, args: args, from: g.from, span: sp})
		}
	}
}

// requestSink records a request through the client whose URL text ends in a parameter of the
// function: the function wraps the client; true when it did (and the request is no request of
// its own unless the parameter is a whole segment).
func (g *goWalker) requestSink(method string, methodParam int, text string, at ast.Expr) (wrapper bool) {
	prefix, i, ok := endParam(text)
	if !ok || g.wrapKey == "" {
		return false
	}
	if methodParam >= 0 {
		method = ""
	}
	g.wraps.sinks = append(g.wraps.sinks, wrapSink{key: g.wrapKey + "#" + strconv.Itoa(i), prefix: prefix, method: method,
		methodParam: methodParam, span: g.span(at.Pos(), at.End())})
	return !strings.HasSuffix(prefix, "/")
}

// goLocalURL is the URL text of an identifier: a variable of the function, or a constant of the
// file.
func (g *goWalker) goLocalURL(v *ast.Ident) string {
	if s, ok := g.urlIdent(v.Name); ok {
		return s
	}
	if s, ok := g.goConst(v.Name); ok {
		return s
	}
	return hole
}
