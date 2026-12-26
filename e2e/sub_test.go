package e2e

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestSubtestsWaitForLateWrites: a subtest that runs jk in a directory of its own under its parent's
// daemon calls env.sub, whose cleanup waits for what jkd writes there after a build returned; without
// it the removal of the directory races that write, now and then, on a loaded machine.
func TestSubtestsWaitForLateWrites(t *testing.T) {
	files, err := filepath.Glob("*_test.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no test files: %v", err)
	}
	fset := token.NewFileSet()
	for _, f := range files {
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, at := range runsWithoutSub(file) {
			t.Errorf("%s: a subtest runs jk in a directory of its own with its parent's env: use e := e.sub(t)", fset.Position(at))
		}
	}
}

func TestRunsWithoutSub(t *testing.T) {
	for name, c := range map[string]struct {
		body string
		want int
	}{
		"its own directory":        {`dir := fixture(t, "app"); e.jk(dir, "build")`, 1},
		"derived from its own":     {`d := t.TempDir(); app := filepath.Join(d, "app"); e.run(app, nil, "jk")`, 1},
		"by the first build":       {`dir := fixture(t, "app"); firstJavaBuild(t, e, dir, "build")`, 1},
		"in place":                 {`e.jk(t.TempDir(), "build")`, 1},
		"with sub":                 {`e := e.sub(t); dir := fixture(t, "app"); e.jk(dir, "build")`, 0},
		"with sub's cleanup alone": {`_ = e.sub(t); dir := fixture(t, "app"); e.jk(dir, "build")`, 0},
		"a daemon of its own":      {`e := newEnv(t); dir := fixture(t, "app"); e.jk(dir, "build")`, 0},
		"its parent's directory":   {`e.jk(dir, "build")`, 0},
	} {
		t.Run(name, func(t *testing.T) {
			file, err := parser.ParseFile(token.NewFileSet(), "x.go", "package x\nfunc f() { t.Run(\"\", func(t *testing.T) { "+c.body+" }) }", 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := runsWithoutSub(file); len(got) != c.want {
				t.Errorf("%d runs found, want %d", len(got), c.want)
			}
		})
	}
}

// runsWithoutSub are the subtests of file, one place each, that run jk by an env from outside them in
// a directory made for them (by t.TempDir, or a helper given their t), and never call env.sub.
func runsWithoutSub(file *ast.File) []token.Pos {
	var found []token.Pos
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || !isMethod(call, "Run") || len(call.Args) != 2 {
			return true
		}
		sub, ok := call.Args[1].(*ast.FuncLit)
		if !ok || len(sub.Type.Params.List) != 1 || len(sub.Type.Params.List[0].Names) != 1 {
			return true
		}
		t := sub.Type.Params.List[0].Names[0].Name
		mine := map[string]bool{} // names declared in the subtest
		own := map[string]bool{}  // of those, the ones holding a directory made for it
		made := func(x ast.Expr) bool {
			yes := false
			ast.Inspect(x, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.Ident:
					yes = yes || own[n.Name]
				case *ast.CallExpr:
					yes = yes || isMethod(n, "TempDir") || slices.ContainsFunc(n.Args, func(a ast.Expr) bool {
						id, ok := a.(*ast.Ident)
						return ok && id.Name == t
					})
				}
				return !yes
			})
			return yes
		}
		var at token.Pos
		waits := false
		ast.Inspect(sub.Body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt:
				for i, l := range n.Lhs {
					id, ok := l.(*ast.Ident)
					if !ok || n.Tok != token.DEFINE {
						continue
					}
					mine[id.Name] = true
					own[id.Name] = made(n.Rhs[min(i, len(n.Rhs)-1)])
				}
			case *ast.CallExpr:
				waits = waits || isMethod(n, "sub")
				if env, dir := runOf(n); at == token.NoPos && env != "" && !mine[env] && made(dir) {
					at = n.Pos()
				}
			}
			return true
		})
		if at != token.NoPos && !waits {
			found = append(found, at)
		}
		return true
	})
	return found
}

// runOf is the env a call runs jk by, a name, and the directory it runs it in ("" for another call).
func runOf(call *ast.CallExpr) (string, ast.Expr) {
	var env, dir ast.Expr
	if f, ok := call.Fun.(*ast.Ident); ok && strings.HasPrefix(f.Name, "firstJavaBuild") && len(call.Args) > 2 {
		env, dir = call.Args[1], call.Args[2]
	} else if (isMethod(call, "jk") || isMethod(call, "run")) && len(call.Args) > 0 {
		env, dir = call.Fun.(*ast.SelectorExpr).X, call.Args[0]
	}
	if e, ok := env.(*ast.Ident); ok {
		return e.Name, dir
	}
	return "", nil
}

func isMethod(call *ast.CallExpr, name string) bool {
	s, ok := call.Fun.(*ast.SelectorExpr)
	return ok && s.Sel.Name == name
}
