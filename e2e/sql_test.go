package e2e

import (
	"strings"
	"testing"
)

// SQL files in the graph with no configuration: a Flyway layout's tables and columns are the
// graph's table: and column: anchors, defined where PostgreSQL's own parser (WebAssembly, in
// jkd) reads them; a later migration's rename leaves the old column no longer defined; a
// statement not followed is named; keys are sql symbols, a foreign key using what it references;
// a MySQL file is read by the floor as leads.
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
		{"column:orders.status", []string{"No longer defined: renamed or dropped by db/migration/V2__rename_status.sql:1 (now column:orders.state)",
			"db/migration/V1__init.sql:8",
			"Not read whole: 1 part in 1 file defining it or its series was not followed",
			"db/migration/V2__rename_status.sql:2 DO $$ BEGIN RAISE NOTICE 'backfill'; END $$ (a DO block"}},
		{"column:customers.id", []string{"db/migration/V1__init.sql:2", "orders.orders_customer_id_fkey  db/migration/V1__init.sql:5"}},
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
	r := e.jk(dir, "code", "find", "*_pkey")
	if r.code != 0 || !strings.Contains(r.stdout, "orders_pkey") || !strings.Contains(r.stdout, "primary key") {
		t.Errorf("find *_pkey:\n%s", r)
	}
	if r := e.jk(dir, "code", "status"); !strings.Contains(r.stdout, "2 partial") {
		t.Errorf("status does not count the files with statements not followed (a DO block, a MySQL file):\n%s", r)
	}
}
