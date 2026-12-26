package sqlpack

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	gotoken "go/token"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/packs/sql/pgwasm"
)

// renamed is the extractor under another name, version or tier.
type renamed struct {
	graph.Extractor
	name, version string
	tier          graph.Tier
}

func (r renamed) Name() string     { return r.name }
func (r renamed) Version() string  { return r.version }
func (r renamed) Tier() graph.Tier { return r.tier }

// TestSQLKeyInputs: the SQL pack plans no step; what it reads is kept by file (graph.CacheKey), and
// each thing that key holds has a row here whose edit must move it. One with no row fails.
func TestSQLKeyInputs(t *testing.T) {
	x := &Extractor{parser: testParser}
	const file, text = "db/V1__users.sql", "CREATE TABLE users (id int);"
	key := func(x graph.Extractor, path, text string) string {
		return graph.CacheKey(x, path, graph.Digest([]byte(text)))
	}
	as := func(edit func(*renamed)) graph.Extractor {
		r := renamed{Extractor: x, name: x.Name(), version: x.Version(), tier: x.Tier()}
		edit(&r)
		return r
	}
	rows := map[string]struct {
		x          graph.Extractor
		path, text string
	}{
		"digest":            {x, file, "CREATE TABLE people (id int);"},
		"path":              {x, "db/U1__users.sql", text}, // the same text undoes a migration there
		"x.Name()":          {as(func(r *renamed) { r.name = "sql2" }), file, text},
		"x.Version()":       {as(func(r *renamed) { r.version = "5+" + pgwasm.ModuleSum()[:12] }), file, text},
		"x.Tier().String()": {as(func(r *renamed) { r.tier++ }), file, text},
	}
	for name, r := range rows {
		if key(r.x, r.path, r.text) == key(x, file, text) {
			t.Errorf("%s moved and the key did not", name)
		}
	}
	if key(as(func(*renamed) {}), file, text) != key(x, file, text) {
		t.Error("the key moved with nothing changed")
	}
	// Another parser module is another version.
	if !strings.Contains(x.Version(), pgwasm.ModuleSum()[:12]) {
		t.Errorf("version %s does not name the parser module", x.Version())
	}

	fset := gotoken.NewFileSet()
	f, err := parser.ParseFile(fset, "../../internal/graph/extractor.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	keyed := 0
	ast.Inspect(f, func(n ast.Node) bool {
		if d, ok := n.(*ast.FuncDecl); ok && d.Name.Name != "CacheKey" {
			return false
		}
		if lit, ok := n.(*ast.CompositeLit); ok {
			for _, e := range lit.Elts {
				if _, constant := e.(*ast.BasicLit); constant {
					continue
				}
				var b bytes.Buffer
				if err := printer.Fprint(&b, fset, e); err != nil {
					t.Fatal(err)
				}
				keyed++
				if _, ok := rows[b.String()]; !ok {
					t.Errorf("%s is in the key and no row edits it: add one", b.String())
				}
			}
		}
		return true
	})
	if keyed != len(rows) {
		t.Errorf("the key holds %d things, the table %d", keyed, len(rows))
	}
}
