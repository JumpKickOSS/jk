package catalog

import (
	"strings"
	"testing"
)

func table() *Table {
	return &Table{Name: "orders", Kind: KindTable,
		Columns:     []*Column{{Name: "id"}, {Name: "status"}, {Name: "customer_id"}},
		PrimaryKey:  &Key{Name: "orders_pkey", Columns: []string{"id"}},
		Uniques:     []Key{{Name: "orders_status_key", Columns: []string{"status"}}},
		ForeignKeys: []ForeignKey{{Name: "orders_customer_id_fkey", Columns: []string{"customer_id"}, Target: "customers"}},
		Indexes:     []Index{{Name: "orders_status_idx", Columns: []string{"status"}}},
	}
}

func TestTableEdits(t *testing.T) {
	cases := []struct {
		name string
		edit func(*Table) bool
		want string // the table after, as column names | keys
	}{
		{"drop column takes its keys", func(t *Table) bool { return t.DropColumn("status") }, "id customer_id | pk(id) fk(customer_id)"},
		{"drop missing column", func(t *Table) bool { return !t.DropColumn("nope") }, "id status customer_id | pk(id) u(status) fk(customer_id) i(status)"},
		{"rename column renames keys", func(t *Table) bool { return t.RenameColumn("status", "state") }, "id state customer_id | pk(id) u(state) fk(customer_id) i(state)"},
		{"drop primary key", func(t *Table) bool { return t.DropConstraint("orders_pkey") }, "id status customer_id | u(status) fk(customer_id) i(status)"},
		{"drop foreign key", func(t *Table) bool { return t.DropConstraint("orders_customer_id_fkey") }, "id status customer_id | pk(id) u(status) i(status)"},
		{"drop missing constraint", func(t *Table) bool { return !t.DropConstraint("nope") }, "id status customer_id | pk(id) u(status) fk(customer_id) i(status)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tb := table()
			if !c.edit(tb) {
				t.Fatal("edit reported the wrong result")
			}
			if got := shape(tb); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func shape(t *Table) string {
	var cols, keys []string
	for _, c := range t.Columns {
		cols = append(cols, c.Name)
	}
	if t.PrimaryKey != nil {
		keys = append(keys, "pk("+strings.Join(t.PrimaryKey.Columns, ",")+")")
	}
	for _, k := range t.Uniques {
		keys = append(keys, "u("+strings.Join(k.Columns, ",")+")")
	}
	for _, k := range t.ForeignKeys {
		keys = append(keys, "fk("+strings.Join(k.Columns, ",")+")")
	}
	for _, k := range t.Indexes {
		keys = append(keys, "i("+strings.Join(k.Columns, ",")+")")
	}
	return strings.Join(cols, " ") + " | " + strings.Join(keys, " ")
}

func TestSummary(t *testing.T) {
	d := &Database{}
	d.Schema("public", true).Tables = []*Table{table()}
	c := &Catalog{Source: "static", Parser: "p", Files: []string{"a.sql"}, Databases: []*Database{d}, NotFollowed: 2}
	if got, want := c.Summary(), "static, p: 1 file, 1 table, 3 columns; 2 statements not followed"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if d.Schema("public", false) == nil || d.Schema("other", false) != nil {
		t.Error("Schema lookup")
	}
}
