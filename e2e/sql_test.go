package e2e

import (
	"strings"
	"testing"
)

// SQL files in the graph with no configuration: a Flyway layout's tables and columns are the
// graph's table: and column: anchors, defined where PostgreSQL's own parser (WebAssembly, in
// jkd) reads them; a rename drops the old column; a MySQL file is read by the floor as leads.
func TestSQLSchemaInTheGraph(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "sqlschema")
	if r := e.jk(dir, "code", "status", "--refresh"); r.code != 0 {
		t.Fatalf("graph: %s", r)
	}
	for _, c := range []struct {
		anchor string
		want   []string
	}{
		{"table:orders", []string{"db/migration/V1__init.sql:5", "db/migration/V2__rename_status.sql:1"}},
		{"column:orders.state", []string{"db/migration/V2__rename_status.sql:1"}},
		{"column:orders.status", []string{"db/migration/V1__init.sql:8", "db/migration/V2__rename_status.sql:1"}},
		{"column:customers.id", []string{"db/migration/V1__init.sql:2", "db/migration/V1__init.sql:5"}},
		{"table:audit", []string{"legacy/mysql.sql:1"}},
	} {
		r := e.jk(dir, "code", "usages", c.anchor)
		t.Logf("usages %s:\n%s", c.anchor, r.stdout)
		if r.code != 0 {
			t.Errorf("usages %s: %s", c.anchor, r)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(r.stdout, w) {
				t.Errorf("usages %s lacks %s:\n%s", c.anchor, w, r.stdout)
			}
		}
	}
}
