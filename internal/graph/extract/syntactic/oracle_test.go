package syntactic

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// gorootSample is n Go files of GOROOT/src, spread evenly over the sorted
// list of non-test-data files no larger than maxBytes.
func gorootSample(t testing.TB, n int, maxBytes int64) []string {
	t.Helper()
	root := filepath.Join(runtime.GOROOT(), "src")
	var all []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if name := d.Name(); name == "testdata" || name == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, ".go") {
			if info, err := d.Info(); err == nil && info.Size() <= maxBytes {
				all = append(all, p)
			}
		}
		return nil
	})
	if err != nil || len(all) == 0 {
		t.Skipf("no GOROOT sources under %s", root)
	}
	slices.Sort(all)
	if n >= len(all) {
		return all
	}
	out := make([]string, 0, n)
	for i := range n {
		out = append(out, all[i*len(all)/n])
	}
	return out
}

// oracleDecls is go/parser's view of a file's package-level declarations:
// "func F 12", "method T.M 30", "type T 5", "const C 7", "var V 9".
func oracleDecls(fset *token.FileSet, f *ast.File) []string {
	var out []string
	line := func(id *ast.Ident) int { return fset.Position(id.Pos()).Line }
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				out = append(out, fmt.Sprintf("func %s %d", d.Name.Name, line(d.Name)))
				continue
			}
			if len(d.Recv.List) == 0 {
				continue
			}
			t := d.Recv.List[0].Type
			for {
				switch x := t.(type) {
				case *ast.StarExpr:
					t = x.X
					continue
				case *ast.ParenExpr:
					t = x.X
					continue
				case *ast.IndexExpr:
					t = x.X
					continue
				case *ast.IndexListExpr:
					t = x.X
					continue
				}
				break
			}
			if id, ok := t.(*ast.Ident); ok {
				out = append(out, fmt.Sprintf("method %s.%s %d", id.Name, d.Name.Name, line(d.Name)))
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					out = append(out, fmt.Sprintf("type %s %d", s.Name.Name, line(s.Name)))
				case *ast.ValueSpec:
					kw := "var"
					if d.Tok == token.CONST {
						kw = "const"
					}
					for _, id := range s.Names {
						if id.Name != "_" {
							out = append(out, fmt.Sprintf("%s %s %d", kw, id.Name, line(id)))
						}
					}
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// ourDecls is the same view of our fragment.
func ourDecls(f *graph.Fragment) []string {
	var out []string
	for _, d := range f.Decls {
		if strings.HasPrefix(d.Symbol, "local ") {
			continue
		}
		s, err := graph.ParseSymbol(d.Symbol)
		if err != nil {
			continue
		}
		descs := s.Descriptors[1:]
		line := d.Span.Start.Line
		switch {
		case len(descs) == 1 && d.Kind == graph.KindFunction:
			out = append(out, fmt.Sprintf("func %s %d", d.Name, line))
		case len(descs) == 2 && d.Kind == graph.KindMethod && strings.HasPrefix(d.Signature, "func"):
			out = append(out, fmt.Sprintf("method %s.%s %d", descs[0].Name, d.Name, line))
		case len(descs) == 1 && d.Kind.IsTypeLike():
			out = append(out, fmt.Sprintf("type %s %d", d.Name, line))
		case len(descs) == 1 && d.Kind == graph.KindConstant:
			out = append(out, fmt.Sprintf("const %s %d", d.Name, line))
		case len(descs) == 1 && d.Kind == graph.KindVariable:
			out = append(out, fmt.Sprintf("var %s %d", d.Name, line))
		}
	}
	slices.Sort(out)
	return out
}

// diff is a minus b and b minus a, as multisets.
func diff(a, b []string) (onlyA, onlyB []string) {
	count := map[string]int{}
	for _, x := range a {
		count[x]++
	}
	for _, x := range b {
		count[x]--
	}
	for k, n := range count {
		for ; n > 0; n-- {
			onlyA = append(onlyA, k)
		}
		for ; n < 0; n++ {
			onlyB = append(onlyB, k)
		}
	}
	slices.Sort(onlyA)
	slices.Sort(onlyB)
	return onlyA, onlyB
}

func TestGoMatchesGoParser(t *testing.T) {
	n, size := 80, int64(64<<10)
	if testing.Short() || raceEnabled {
		n = 15
	}
	if os.Getenv("SYNTACTIC_ORACLE_ALL") != "" {
		n, size = 1<<30, 1<<30 // every GOROOT file
	}
	files := gorootSample(t, n, size)
	if n > len(files) {
		n = len(files)
	}
	x := NewGo(testOptions)
	checked, decls := 0, 0
	for _, file := range files {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		af, err := parser.ParseFile(fset, file, src, parser.SkipObjectResolution)
		if err != nil {
			continue // a deliberately broken file
		}
		rel, _ := filepath.Rel(runtime.GOROOT(), file)
		frag, err := x.Extract(filepath.ToSlash(rel), src)
		if err != nil {
			t.Fatal(err)
		}
		if err := frag.Validate(); err != nil {
			t.Fatalf("%s: %v", rel, err)
		}
		if frag.Files[0].Partial {
			t.Logf("%s: parse stopped early; skipped", rel)
			continue
		}
		want, got := oracleDecls(fset, af), ourDecls(frag)
		missing, extra := diff(want, got)
		if len(missing)+len(extra) > 0 {
			t.Errorf("%s: missing %v, extra %v", rel, missing, extra)
		}
		checked++
		decls += len(want)
	}
	if checked < n*3/4 {
		t.Errorf("only %d of %d files compared", checked, n)
	}
	t.Logf("%d GOROOT files, %d package-level declarations: equal to go/parser", checked, decls)
}

func TestConcurrentExtract(t *testing.T) {
	type input struct {
		path string
		src  []byte
	}
	var inputs []input
	for _, fx := range fixtures {
		inputs = append(inputs, input{fx.path, readFixture(t, fx.file)})
	}
	n := 24
	if raceEnabled || testing.Short() {
		n = 8
	}
	for _, file := range gorootSample(t, n, 16<<10) {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, input{"goroot/" + filepath.Base(filepath.Dir(file)) + "/" + filepath.Base(file), src})
	}
	var r graph.Registry
	if err := Register(&r, testOptions); err != nil {
		t.Fatal(err)
	}
	run := func(in input) string {
		f, err := r.For(in.path)[0].Extract(in.path, in.src)
		if err != nil {
			t.Error(err)
			return ""
		}
		b, err := json.Marshal(f)
		if err != nil {
			t.Error(err)
		}
		return string(b)
	}
	want := make([]string, len(inputs))
	for i, in := range inputs {
		want[i] = run(in)
	}
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := range inputs {
				i := (k + w*3) % len(inputs)
				if got := run(inputs[i]); got != want[i] {
					t.Errorf("worker %d: %s differs from the sequential extraction", w, inputs[i].path)
				}
			}
		}()
	}
	wg.Wait()
}

// link extracts the fixtures whose path has prefix and links them.
func link(t *testing.T, prefix string) *graph.Graph {
	t.Helper()
	l := graph.NewLinker("test")
	for _, fx := range fixtures {
		if strings.HasPrefix(fx.file, prefix) {
			if err := l.Put(extractFixture(t, fx)); err != nil {
				t.Fatal(err)
			}
		}
	}
	return l.Graph()
}

// edge finds the edge from from to to with rel, and reports its grade.
func edge(g *graph.Graph, from, to, rel string) (graph.Grade, bool) {
	for _, e := range g.Outgoing(from, rel) {
		if e.To == to {
			return e.Grade, true
		}
	}
	return 0, false
}

func TestLinkGo(t *testing.T) {
	g := link(t, "go/")
	const p = "go gomod example.com/m . `example.com/m/shop`/"
	const mainFn = "go gomod example.com/m . `example.com/m/cmd`/main()."
	for _, tc := range []struct {
		from, to, rel string
		grade         graph.Grade
	}{
		// A typed receiver of another package: declared.
		{mainFn, p + "Cart#Add().", graph.RelCall, graph.Declared},
		// Through the embedded base: declared.
		{mainFn, p + "base#ID().", graph.RelCall, graph.Declared},
		{mainFn, p + "NewCart().", graph.RelCall, graph.Declared},
		{mainFn, p + "Item#Name.", graph.RelWrite, graph.Declared},
		// d's type is a call's result: a unique name, inferred.
		{mainFn, p + "Cart#Total().", graph.RelCall, graph.Declared},
		{graph.FileID("cmd/main.go"), p, graph.RelImport, graph.Declared},
		// Same package, other file.
		{p + "Cart#Total().", p + "Item#Price().", graph.RelCall, graph.Declared},
		{p + "Cart#", p + "base#", graph.RelInherits, graph.Declared},
	} {
		got, ok := edge(g, tc.from, tc.to, tc.rel)
		if !ok || got != tc.grade {
			t.Errorf("%s -%s-> %s: grade %v (found %v), want %v", short(tc.from), tc.rel, short(tc.to), got, ok, tc.grade)
		}
	}
	// The inferred edge is the one at d.Total() (line 14); c.Total() at line 12 is declared.
	inferred := false
	for _, e := range g.Outgoing(mainFn, graph.RelCall) {
		if e.To == p+"Cart#Total()." && e.Span.Start.Line == 14 && e.Grade == graph.Inferred {
			inferred = true
		}
	}
	if !inferred {
		t.Errorf("d.Total() has no inferred edge: %v", g.Outgoing(mainFn, graph.RelCall))
	}
}

func TestLinkJava(t *testing.T) {
	g := link(t, "java/")
	const p = "java maven com.acme:shapes 1.0 com/acme/"
	const mainFn = p + "app/Main#main()."
	for _, tc := range []struct {
		from, to, rel string
		grade         graph.Grade
	}{
		// new Shapes(): two constructors in another file, arity unknown there.
		{mainFn, p + "shapes/Shapes#`<init>`().", graph.RelCall, graph.Ambiguous},
		{mainFn, p + "shapes/Shapes#Circle#`<init>`().", graph.RelCall, graph.Declared},
		{mainFn, p + "shapes/Shapes#Circle#area().", graph.RelCall, graph.Declared},
		{mainFn, p + "app/Helper#run().", graph.RelCall, graph.Declared},
		// greet() is inherited from Base: found on the supertype.
		{mainFn, p + "app/Base#greet().", graph.RelCall, graph.Declared},
		{mainFn, p + "app/Base#hello().", graph.RelCall, graph.Declared},
		{mainFn, p + "shapes/Shapes#Circle#", graph.RelTypeRef, graph.Declared},
		{graph.FileID("src/main/java/com/acme/app/Main.java"), p + "shapes/Shapes#", graph.RelImport, graph.Declared},
	} {
		got, ok := edge(g, tc.from, tc.to, tc.rel)
		if !ok || got != tc.grade {
			t.Errorf("%s -%s-> %s: grade %v (found %v), want %v", short(tc.from), tc.rel, short(tc.to), got, ok, tc.grade)
		}
	}
	// shapes.add(c) has two overloads of arity 1 and 2 in another file: the
	// member mention links both, ambiguous.
	var adds []graph.Grade
	for _, e := range g.Outgoing(mainFn, graph.RelCall) {
		if strings.Contains(e.To, "Shapes#add(") {
			adds = append(adds, e.Grade)
		}
	}
	if len(adds) != 2 || adds[0] != graph.Ambiguous {
		t.Errorf("shapes.add: %v", adds)
	}
	// A unique name: Helper resolves by the same-package qualified mention
	// (declared) and the unique name (inferred); the graph keeps the stronger.
	if got, ok := edge(g, mainFn, p+"app/Helper#", graph.RelReference); !ok || got != graph.Declared {
		t.Errorf("Helper reference: %v %v", got, ok)
	}
}

func TestLinkTS(t *testing.T) {
	g := link(t, "ts/")
	const p = "ts npm shop-web 1.0.0 "
	for _, tc := range []struct {
		from, to, rel string
		grade         graph.Grade
	}{
		{p + "`src/ui/view`/CartView().", p + "`src/lib/cart`/makeCart.", graph.RelCall, graph.Declared},
		{p + "`src/lib/cart`/Cart#label.", p + "`src/lib/money`/format().", graph.RelCall, graph.Declared},
		{p + "`src/lib/cart`/Cart#label.", p + "`src/lib/money`/Money#", graph.RelCall, graph.Declared},
		{graph.FileID("web/src/ui/view.tsx"), graph.FileID("web/src/lib/cart.ts"), graph.RelImport, graph.Declared},
		{p + "`src/ui/legacy`/Legacy#render().", p + "`src/lib/cart`/makeCart.", graph.RelCall, graph.Declared},
	} {
		got, ok := edge(g, tc.from, tc.to, tc.rel)
		if !ok || got != tc.grade {
			t.Errorf("%s -%s-> %s: grade %v (found %v), want %v", tc.from, tc.rel, tc.to, got, ok, tc.grade)
		}
	}
	// c.total() on a value of unknown type: the unique name total is declared
	// twice (Cart and Totalled); only Cart is imported by the file, so the
	// linker narrows to it, inferred (never declared: it is a guess).
	var totals []string
	for _, e := range g.Outgoing(p+"`src/ui/view`/CartView().", graph.RelCall) {
		if strings.HasSuffix(e.To, "total().") {
			totals = append(totals, e.To+" "+e.Grade.String())
		}
	}
	if want := p + "`src/lib/cart`/Cart#total(). inferred"; len(totals) != 1 || totals[0] != want {
		t.Errorf("c.total(): %v, want [%s]", totals, want)
	}
}
