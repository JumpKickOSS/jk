package sqlpack

import (
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
)

// Keys, indexes and enums are sql symbols declared where a migration makes them; a foreign key
// has edges to the table and column it references; a later migration's drop is a reference.
func TestKeysIndexesEnumsInTheGraph(t *testing.T) {
	ws := map[string]string{
		"db/migration/V1__init.sql": "CREATE TYPE order_status AS ENUM ('new', 'paid');\n" +
			"CREATE TABLE customers (id bigint PRIMARY KEY, email text UNIQUE);\n" +
			"CREATE TABLE orders (\n  id bigint PRIMARY KEY,\n  customer_id bigint CONSTRAINT orders_customer_fk REFERENCES customers (id),\n  status order_status\n);\n" +
			"CREATE INDEX orders_status_idx ON orders (status);\n",
		"db/migration/V2__more.sql": "ALTER TYPE order_status ADD VALUE 'shipped';\nDROP INDEX orders_status_idx;\n" +
			"ALTER TABLE orders DROP CONSTRAINT orders_customer_fk;\n",
	}
	g := linkWorkspace(t, ws, nil)
	want := map[string]string{ // symbol -> "subkind file:line"
		"sql . . . customers#customers_pkey.":      "primary key db/migration/V1__init.sql:2",
		"sql . . . customers#customers_email_key.": "unique key db/migration/V1__init.sql:2",
		"sql . . . orders#orders_pkey.":            "primary key db/migration/V1__init.sql:4",
		"sql . . . orders#orders_customer_fk.":     "foreign key db/migration/V1__init.sql:5",
		"sql . . . orders_status_idx.":             "index db/migration/V1__init.sql:8",
		"sql . . . order_status#":                  "enum db/migration/V1__init.sql:1",
		"sql . . . order_status#paid.":             "enum value db/migration/V1__init.sql:1",
		"sql . . . order_status#shipped.":          "enum value db/migration/V2__more.sql:1",
	}
	for id, w := range want {
		n, ok := g.Node(id)
		if !ok {
			t.Errorf("no node %s", id)
			continue
		}
		if got := n.Subkind + " " + n.File + ":" + itoa(n.Span.Line()); got != w {
			t.Errorf("%s: %s, want %s", id, got, w)
		}
	}
	if n, _ := g.Node("sql . . . order_status#paid."); n.Parent != "sql . . . order_status#" {
		t.Errorf("enum value parent: %q", n.Parent)
	}
	var to []string
	for _, e := range g.Outgoing("sql . . . orders#orders_customer_fk.", graph.RelUses) {
		to = append(to, e.To)
	}
	slices.Sort(to)
	if !slices.Equal(to, []string{"column:customers.id", "table:customers"}) {
		t.Errorf("the foreign key's edges: %v", to)
	}
	var dropped []string
	for _, id := range []string{"sql . . . orders_status_idx.", "sql . . . orders#orders_customer_fk."} {
		for _, e := range g.Incoming(id, graph.RelDrops) {
			dropped = append(dropped, e.File+":"+itoa(e.Span.Line()))
		}
	}
	if !slices.Equal(dropped, []string{"db/migration/V2__more.sql:2", "db/migration/V2__more.sql:3"}) {
		t.Errorf("drops: %v", dropped)
	}
	f := query.Find(g, "orders_*")
	if text := f.Text(2000); !strings.Contains(text, "orders_status_idx") || !strings.Contains(text, "foreign key") {
		t.Errorf("find orders_*:\n%s", text)
	}
	u := query.Usages(g, "table:customers").Text(2000)
	if !strings.Contains(u, "orders.orders_customer_fk  db/migration/V1__init.sql:5") {
		t.Errorf("usages of table:customers does not show the key:\n%s", u)
	}
}
