package sqlpack

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
)

// usesOf are the anchors a file's queries name, as "<rel> <anchor> <line>:<col>", a lead with "?",
// without what its other statements define.
func usesOf(t *testing.T, p, src string) []string {
	t.Helper()
	x := &Extractor{parser: testParser}
	f, err := x.Extract(p, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Validate(); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, a := range f.Anchors {
		if a.Rel != graph.RelDefines {
			out = append(out, fmt.Sprintf("%s %s %d", a.Rel, graph.MustAnchorID(a.Kind, a.Name), a.Span.Start.Line))
		}
	}
	for _, m := range f.Mentions {
		out = append(out, fmt.Sprintf("%s? %s %d", m.Rel, graph.MustAnchorID(m.AnchorKind, m.Text), m.Span.Start.Line))
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func TestQueryUses(t *testing.T) {
	for _, c := range []struct {
		name, path, src string
		want            []string
	}{
		{"a qualified column of an alias", "q.sql", "SELECT o.status FROM orders o JOIN customers c ON c.id = o.customer_id;", []string{
			"uses column:customers.id 1", "uses column:orders.customer_id 1", "uses column:orders.status 1",
			"uses table:customers 1", "uses table:orders 1"}},
		{"one table in sight", "q.sql", "SELECT count(*) FROM orders\nWHERE status = $1 ORDER BY created_at;", []string{
			"uses column:orders.created_at 2", "uses column:orders.status 2", "uses table:orders 1"}},
		{"two tables could have it", "q.sql", "SELECT status FROM orders, customers;", []string{
			"uses table:customers 1", "uses table:orders 1", "uses? column:customers.status 1", "uses? column:orders.status 1"}},
		{"a subquery sees the outer table", "q.sql", "SELECT 1 FROM orders o WHERE EXISTS (SELECT 1 FROM items WHERE order_id = o.id);", []string{
			"uses column:orders.id 1", "uses table:items 1", "uses table:orders 1", "uses? column:items.order_id 1", "uses? column:orders.order_id 1"}},
		{"a WITH query is no table", "q.sql", "WITH open AS (SELECT id FROM orders) SELECT open.id FROM open;", []string{
			"uses column:orders.id 1", "uses table:orders 1"}},
		{"a derived table's columns are its own", "q.sql", "SELECT s.n FROM (SELECT status AS n FROM orders) s;", []string{
			"uses column:orders.status 1", "uses table:orders 1"}},
		{"ORDER BY an output name", "q.sql", "SELECT upper(status) AS label FROM orders ORDER BY label;", []string{
			"uses column:orders.status 1", "uses table:orders 1"}},
		{"both sides of a UNION", "q.sql", "SELECT a FROM x UNION SELECT b FROM y ORDER BY a;", []string{
			"uses column:x.a 1", "uses column:y.b 1", "uses table:x 1", "uses table:y 1"}},
		{"USING", "q.sql", "SELECT 1 FROM a JOIN b USING (k);", []string{
			"uses table:a 1", "uses table:b 1", "uses? column:a.k 1", "uses? column:b.k 1"}},
		{"INSERT with a conflict", "q.sql", "INSERT INTO orders (id, status) VALUES ($1, $2)\nON CONFLICT (id) DO UPDATE SET status = excluded.status RETURNING total;", []string{
			"uses column:orders.id 1", "uses column:orders.id 2", "uses column:orders.status 1", "uses column:orders.status 2",
			"uses column:orders.total 2", "uses table:orders 1"}},
		{"UPDATE and DELETE", "q.sql", "UPDATE orders SET status = 'x' WHERE id = 1;\nDELETE FROM billing.invoices i WHERE i.paid;", []string{
			"uses column:billing.invoices.paid 2", "uses column:orders.id 1", "uses column:orders.status 1",
			"uses table:billing.invoices 2", "uses table:orders 1"}},
		{"MERGE", "q.sql", "MERGE INTO stock s USING moves m ON s.sku = m.sku WHEN MATCHED THEN UPDATE SET n = m.n;", []string{
			"uses column:moves.n 1", "uses column:moves.sku 1", "uses column:stock.n 1", "uses column:stock.sku 1",
			"uses table:moves 1", "uses table:stock 1"}},
		{"a view beside a schema", "schema.sql", "CREATE VIEW v AS SELECT status FROM orders;", []string{
			"uses column:orders.status 1", "uses table:orders 1"}},
		{"a partial index's and an expression's columns", "schema.sql", "CREATE TABLE orders (id int, gone date, name text);\nCREATE INDEX a ON orders (id)\nWHERE gone IS NULL;\nCREATE INDEX b ON orders (lower(name));", []string{
			"alters table:orders 2", "alters table:orders 4", "uses column:orders.gone 3", "uses column:orders.id 2", "uses column:orders.name 4"}},
		{"what checks, defaults and generated columns read", "schema.sql", "CREATE TABLE t (a int CHECK (a > 0), b int,\nc int GENERATED ALWAYS AS (a + b) STORED,\nCONSTRAINT k CHECK (b < c));", []string{
			"uses column:t.a 1", "uses column:t.a 2", "uses column:t.b 2", "uses column:t.b 3", "uses column:t.c 3"}},
		{"COPY and a trigger's columns", "q.sql", "COPY orders (id) TO STDOUT;\nCREATE TRIGGER t AFTER UPDATE OF status ON orders EXECUTE FUNCTION f();", []string{
			"uses column:orders.id 1", "uses column:orders.status 2", "uses table:orders 1", "uses table:orders 2"}},
		{"a tool's parameters name no column", "q.sql", "SELECT 1 FROM orders WHERE id = @status AND x = sqlc.arg(total);", []string{
			"uses column:orders.id 1", "uses column:orders.x 1", "uses table:orders 1"}},
		{"a parameter the parser rejects: leads", "q.sql", "SELECT o.status FROM orders o WHERE id = :total;", []string{
			"uses? column:orders.id 1", "uses? column:orders.o 1", "uses? column:orders.status 1",
			"uses? column:orders.select 1", "uses? column:orders.from 1", "uses? column:orders.where 1", "uses? table:orders 1"}},
		{"a migration's query ran once", "db/V2__fill.sql", "UPDATE orders SET status = 'x';", []string{
			"alters column:orders.status 1", "alters table:orders 1"}},
		{"a repeatable migration's runs again", "db/R__v.sql", "CREATE VIEW v AS SELECT status FROM orders;", []string{
			"uses column:orders.status 1", "uses table:orders 1"}},
		{"the catalogs are nobody's", "q.sql", "SELECT relname FROM pg_class;", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			slices.Sort(c.want)
			if got := usesOf(t, c.path, c.src); !slices.Equal(got, c.want) {
				t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(c.want, "\n  "))
			}
		})
	}
}

// TestUsagesOfAQueriedColumn: a column a query file selects is used, a name two tables could have
// links only to the one that has it, and a column nothing names is not called unused: queries in
// code are not read.
func TestUsagesOfAQueriedColumn(t *testing.T) {
	g := linkWorkspace(t, map[string]string{
		"db/V1__init.sql": "CREATE TABLE customers (id bigint, email text);\nCREATE TABLE orders (id bigint, status text, total int);\n",
		"report.sql":      "SELECT status FROM orders, customers;\n",
		"mysql.sql":       "SELECT `email` FROM customers;\n",
	}, nil)
	for q, want := range map[string][]string{
		"column:orders.status":   {"1 use (0 declared, 1 inferred)", "report.sql:1", "Queries written in code"},
		"column:customers.email": {"1 use", "mysql.sql:1"},
		"column:orders.total":    {"0 uses", "No use found in the 3 files the graph read", "Queries written in code"},
	} {
		text := query.Usages(g, q).Text(0)
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("%s: no %q in\n%s", q, w, text)
			}
		}
		if strings.Contains(text, "Nothing uses it") {
			t.Errorf("%s: called unused:\n%s", q, text)
		}
	}
	if g.Has("column:customers.status") {
		t.Error("a column no file defines became an anchor")
	}
}

func TestSniffReadsCodeOnly(t *testing.T) {
	for src, want := range map[string]string{
		"-- the `state` column\nCREATE TABLE t (state jsonb);": DialectPostgres,
		"/* ENGINE=InnoDB\nGO\n*/ SELECT 1;":                   DialectPostgres,
		"SELECT 'it''s `x` AUTO_INCREMENT';":                   DialectPostgres,
		"DO $$ BEGIN RAISE NOTICE '`x`'; END $$;":              DialectPostgres,
		"# it's MySQL\nCREATE TABLE `t` (id int);":             DialectMySQL,
		"-- `x`\nCREATE TABLE t (id int) ENGINE=InnoDB;":       DialectMySQL,
		"-- x\nCREATE TABLE [dbo].[t] (id int)\nGO\n":          DialectSQLServer,
	} {
		if got := Sniff(src); got != want {
			t.Errorf("%q is %s, want %s", src, got, want)
		}
	}
}
