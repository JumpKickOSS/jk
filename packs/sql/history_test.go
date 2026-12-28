package sqlpack

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/anchors"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
)

// codeUse is a file of code naming a column or table (as a harness's query-string reader will):
// one anchor mention per line, "column:orders.status" or "table:orders".
type codeUse = []string

// linkWorkspace is the graph of SQL files (read alone by the extractor, as the graph does) and
// code files (their mentions given), as one refresh links them.
func linkWorkspace(t *testing.T, sql map[string]string, code map[string]codeUse) *graph.Graph {
	t.Helper()
	x := &Extractor{parser: testParser}
	l := graph.NewLinker("t")
	for _, p := range slices.Sorted(maps.Keys(sql)) {
		f, err := x.Extract(p, []byte(sql[p]))
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Validate(); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range slices.Sorted(maps.Keys(code)) {
		f := &graph.Fragment{Unit: p, Tier: graph.Syntactic, Extractor: "code", Version: "1",
			Files: []graph.File{{Path: p, Kind: "code"}}}
		for i, id := range code[p] {
			kind, name, _ := strings.Cut(id, ":")
			f.Mentions = append(f.Mentions, graph.Mention{Kind: graph.MentionAnchor, AnchorKind: kind, Text: name, Span: graph.LineSpan(i + 1)})
		}
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	return l.Compact()
}

func withFiles(base map[string]string, edits map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range edits {
		if v == "" {
			delete(out, k)
		} else {
			out[k] = v
		}
	}
	return out
}

// placeLines renders stale places as "<old> -> <now> <file>:<line> (edited <file>)".
func placeLines(ps []anchors.Place) []string {
	var out []string
	for _, p := range ps {
		if p.Must {
			out = append(out, fmt.Sprintf("%s:%s -> %s %s:%d (edited %s)", p.Kind, p.Old, p.Now, p.File, p.Line, p.Edited))
		}
	}
	slices.Sort(out)
	return out
}

var shopV1 = "CREATE TABLE orders (\n  id bigint PRIMARY KEY,\n  status text NOT NULL,\n  note text\n);\n"

var shopCode = map[string]codeUse{
	"app/Repo.java": {"column:orders.status", "column:orders.note", "table:orders"},
}

// TestRenameByLaterMigration: a migration that renames a column leaves the old name stale in the
// code that still names it, pointing at the migration that renamed it; the earlier migration's
// definition is history, not a place to fix, and the old name is no longer current.
func TestRenameByLaterMigration(t *testing.T) {
	before := map[string]string{"db/migration/V1__init.sql": shopV1}
	after := withFiles(before, map[string]string{"db/migration/V2__rename.sql": "ALTER TABLE orders RENAME COLUMN status TO state;\n"})
	gb, ga := linkWorkspace(t, before, shopCode), linkWorkspace(t, after, shopCode)
	got := placeLines(anchors.Changes(gb, ga, []string{"db/migration/V2__rename.sql"}))
	want := []string{"column:orders.status -> orders.state app/Repo.java:1 (edited db/migration/V2__rename.sql)"}
	if !slices.Equal(got, want) {
		t.Errorf("stale places:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	text := query.Usages(ga, "column:orders.status").Text(4000)
	for _, w := range []string{"No longer defined: renamed or dropped by db/migration/V2__rename.sql:1 (now column:orders.state)"} {
		if !strings.Contains(text, w) {
			t.Errorf("usages of the renamed column lacks %q:\n%s", w, text)
		}
	}
}

// TestMigrationHistory applies each statement kind that changes a name, in each migration layout,
// and checks which names stand at the end and what the last migration leaves stale in code.
func TestMigrationHistory(t *testing.T) {
	const fly = "db/migration/"
	init := map[string]string{fly + "V1__init.sql": shopV1}
	tests := []struct {
		name    string
		base    map[string]string // the workspace before the edit
		edit    map[string]string // the edit ("" deletes a file)
		current []string          // anchors that stand at the end
		gone    []string          // anchors no longer defined
		stale   []string          // placeLines of the edit
	}{
		{name: "rename column", base: init, edit: map[string]string{fly + "V2__r.sql": "ALTER TABLE orders RENAME COLUMN status TO state;"},
			current: []string{"column:orders.state", "column:orders.note"}, gone: []string{"column:orders.status"},
			stale: []string{"column:orders.status -> orders.state app/Repo.java:1 (edited db/migration/V2__r.sql)"}},
		{name: "drop column", base: init, edit: map[string]string{fly + "V2__d.sql": "ALTER TABLE orders DROP COLUMN note;"},
			current: []string{"column:orders.status"}, gone: []string{"column:orders.note"},
			stale: []string{"column:orders.note ->  app/Repo.java:2 (edited db/migration/V2__d.sql)"}},
		{name: "alter type changes no name", base: init,
			edit:    map[string]string{fly + "V2__t.sql": "ALTER TABLE orders ALTER COLUMN status TYPE varchar(20);"},
			current: []string{"column:orders.status", "column:orders.note", "table:orders"}},
		{name: "drop and recreate a table", base: init,
			edit:    map[string]string{fly + "V2__re.sql": "DROP TABLE orders;\nCREATE TABLE orders (id bigint PRIMARY KEY, state text);\n"},
			current: []string{"table:orders", "column:orders.id", "column:orders.state"}, gone: []string{"column:orders.status", "column:orders.note"},
			stale: []string{"column:orders.note ->  app/Repo.java:2 (edited db/migration/V2__re.sql)",
				"column:orders.status ->  app/Repo.java:1 (edited db/migration/V2__re.sql)"}},
		{name: "rename table", base: init, edit: map[string]string{fly + "V2__rt.sql": "ALTER TABLE orders RENAME TO purchases;"},
			current: []string{"table:purchases"}, gone: []string{"table:orders", "column:orders.status", "column:orders.note"},
			stale: []string{"column:orders.note -> purchases.note app/Repo.java:2 (edited db/migration/V2__rt.sql)",
				"column:orders.status -> purchases.status app/Repo.java:1 (edited db/migration/V2__rt.sql)",
				"table:orders -> purchases app/Repo.java:3 (edited db/migration/V2__rt.sql)"}},
		{name: "move a table to another schema", base: init,
			edit:    map[string]string{fly + "V2__s.sql": "CREATE SCHEMA archive;\nALTER TABLE orders SET SCHEMA archive;\n"},
			current: []string{"table:archive.orders"}, gone: []string{"table:orders", "column:orders.status"},
			stale: []string{"column:orders.note -> archive.orders.note app/Repo.java:2 (edited db/migration/V2__s.sql)",
				"column:orders.status -> archive.orders.status app/Repo.java:1 (edited db/migration/V2__s.sql)",
				"table:orders -> archive.orders app/Repo.java:3 (edited db/migration/V2__s.sql)"}},
		{name: "drop table", base: init, edit: map[string]string{fly + "V2__dt.sql": "DROP TABLE orders;"},
			gone: []string{"table:orders", "column:orders.status", "column:orders.note", "column:orders.id"},
			stale: []string{"column:orders.note ->  app/Repo.java:2 (edited db/migration/V2__dt.sql)",
				"column:orders.status ->  app/Repo.java:1 (edited db/migration/V2__dt.sql)",
				"table:orders ->  app/Repo.java:3 (edited db/migration/V2__dt.sql)"}},
		{name: "renamed back by a later migration", base: withFiles(init, map[string]string{fly + "V2__r.sql": "ALTER TABLE orders RENAME COLUMN status TO state;"}),
			edit:    map[string]string{fly + "V3__back.sql": "ALTER TABLE orders RENAME COLUMN state TO status;"},
			current: []string{"column:orders.status"}, gone: []string{"column:orders.state"}},
		{name: "deleting the renaming migration undoes it", base: withFiles(init, map[string]string{fly + "V2__r.sql": "ALTER TABLE orders RENAME COLUMN status TO state;"}),
			edit:    map[string]string{fly + "V2__r.sql": ""},
			current: []string{"column:orders.status"}},
		{name: "Flyway versions compare as numbers", base: init,
			edit: map[string]string{fly + "V1_2__a.sql": "ALTER TABLE orders RENAME COLUMN status TO a;",
				fly + "V1_10__b.sql": "ALTER TABLE orders RENAME COLUMN a TO b;"},
			current: []string{"column:orders.b"}, gone: []string{"column:orders.status", "column:orders.a"},
			stale: []string{"column:orders.status -> orders.a app/Repo.java:1 (edited db/migration/V1_2__a.sql)"}},
		{name: "a Flyway undo file is not applied", base: withFiles(init, map[string]string{fly + "V2__r.sql": "ALTER TABLE orders RENAME COLUMN status TO state;"}),
			edit:    map[string]string{fly + "U2__r.sql": "ALTER TABLE orders RENAME COLUMN state TO status;"},
			current: []string{"column:orders.state"}, gone: []string{"column:orders.status"}},
		{name: "golang-migrate: up files by number, down files not applied",
			base: map[string]string{"migrations/1_init.up.sql": shopV1, "migrations/1_init.down.sql": "DROP TABLE orders;"},
			edit: map[string]string{"migrations/2_a.up.sql": "ALTER TABLE orders RENAME COLUMN status TO a;",
				"migrations/2_a.down.sql":  "ALTER TABLE orders RENAME COLUMN a TO status;",
				"migrations/10_b.up.sql":   "ALTER TABLE orders RENAME COLUMN a TO b;",
				"migrations/10_b.down.sql": "ALTER TABLE orders RENAME COLUMN b TO a;"},
			current: []string{"column:orders.b", "table:orders"}, gone: []string{"column:orders.status", "column:orders.a"},
			stale: []string{"column:orders.status -> orders.a app/Repo.java:1 (edited migrations/2_a.up.sql)"}},
		{name: "Prisma: migration directories by timestamp",
			base:    map[string]string{"prisma/migrations/20240101000000_init/migration.sql": shopV1},
			edit:    map[string]string{"prisma/migrations/20240201000000_rename/migration.sql": "ALTER TABLE \"orders\" RENAME COLUMN \"status\" TO \"state\";"},
			current: []string{"column:orders.state"}, gone: []string{"column:orders.status"},
			stale: []string{"column:orders.status -> orders.state app/Repo.java:1 (edited prisma/migrations/20240201000000_rename/migration.sql)"}},
		{name: "plain numbered files in natural order",
			base:    map[string]string{"sql/2_init.sql": shopV1},
			edit:    map[string]string{"sql/10_rename.sql": "ALTER TABLE orders RENAME COLUMN status TO state;"},
			current: []string{"column:orders.state"}, gone: []string{"column:orders.status"},
			stale: []string{"column:orders.status -> orders.state app/Repo.java:1 (edited sql/10_rename.sql)"}},
		{name: "a file with no number ends nothing (a teardown beside a schema)",
			base:    map[string]string{"sql/schema.sql": shopV1},
			edit:    map[string]string{"sql/teardown.sql": "DROP TABLE orders;"},
			current: []string{"table:orders", "column:orders.status"}},
		{name: "MySQL, read by the floor: a dropped table ends its columns",
			base: map[string]string{fly + "V1__init.sql": "CREATE TABLE `orders` (\n  `id` bigint,\n  `status` varchar(20),\n  `note` text\n) ENGINE=InnoDB;\n"},
			edit: map[string]string{fly + "V2__dt.sql": "DROP TABLE `orders`;"},
			gone: []string{"table:orders", "column:orders.status"},
			stale: []string{"column:orders.note ->  app/Repo.java:2 (edited db/migration/V2__dt.sql)",
				"column:orders.status ->  app/Repo.java:1 (edited db/migration/V2__dt.sql)",
				"table:orders ->  app/Repo.java:3 (edited db/migration/V2__dt.sql)"}},
		{name: "SQL Server, read by the floor: drop and recreate a table",
			base:    map[string]string{fly + "V1__init.sql": "CREATE TABLE [orders] (\n  [id] int,\n  [status] nvarchar(20),\n  [note] text\n);\nGO\n"},
			edit:    map[string]string{fly + "V2__re.sql": "DROP TABLE [orders];\nCREATE TABLE [orders] ([id] int, [state] nvarchar(20));\n"},
			current: []string{"table:orders", "column:orders.id", "column:orders.state"}, gone: []string{"column:orders.status", "column:orders.note"},
			stale: []string{"column:orders.note ->  app/Repo.java:2 (edited db/migration/V2__re.sql)",
				"column:orders.status ->  app/Repo.java:1 (edited db/migration/V2__re.sql)"}},
		{name: "SQLite, read by the floor: an added column stands, a rename is not read",
			base:    map[string]string{"migrations/1_init.up.sql": "CREATE TABLE orders (id INTEGER PRIMARY KEY AUTOINCREMENT, status TEXT, note TEXT);\n"},
			edit:    map[string]string{"migrations/2_more.up.sql": "ALTER TABLE orders ADD COLUMN shipped TEXT;\nALTER TABLE orders RENAME COLUMN status TO state;\nCREATE TABLE notes (id INTEGER PRIMARY KEY AUTOINCREMENT);\n"},
			current: []string{"column:orders.shipped", "column:orders.status"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			after := withFiles(tc.base, tc.edit)
			gb, ga := linkWorkspace(t, tc.base, shopCode), linkWorkspace(t, after, shopCode)
			for _, id := range tc.current {
				if h := ga.AnchorHistory(id); !h.Current() {
					t.Errorf("%s does not stand: %+v", id, h)
				}
			}
			for _, id := range tc.gone {
				if h := ga.AnchorHistory(id); !h.Gone() {
					t.Errorf("%s is not gone: standing %v, past %v", id, h.Standing, h.Past)
				}
			}
			got := placeLines(anchors.Changes(gb, ga, slices.Sorted(maps.Keys(tc.edit))))
			if !slices.Equal(got, tc.stale) {
				t.Errorf("stale places:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tc.stale, "\n"))
			}
		})
	}
}

// TestRenameRecordAcrossRefreshes: the place a rename left holds until the code names the new
// column, and goes when the renaming migration is deleted.
func TestRenameRecordAcrossRefreshes(t *testing.T) {
	const v2 = "db/migration/V2__r.sql"
	base := map[string]string{"db/migration/V1__init.sql": shopV1}
	renamed := withFiles(base, map[string]string{v2: "ALTER TABLE orders RENAME COLUMN status TO state;"})
	g0, g1 := linkWorkspace(t, base, shopCode), linkWorkspace(t, renamed, shopCode)
	var r anchors.Record
	r.Update(g0, g1, []string{v2}, nil)
	if len(placeLines(r.Places)) != 1 {
		t.Fatalf("after the rename: %v", placeLines(r.Places))
	}
	// An unrelated refresh keeps it.
	r.Update(g1, g1, []string{"db/migration/V1__init.sql"}, nil)
	if len(placeLines(r.Places)) != 1 {
		t.Fatalf("after an unrelated refresh: %v", placeLines(r.Places))
	}
	// Deleting the migration undoes the rename.
	g2 := linkWorkspace(t, base, shopCode)
	undo := r
	undo.Update(g1, g2, []string{v2}, nil)
	if len(undo.Places) != 0 {
		t.Errorf("after deleting the migration: %v", placeLines(undo.Places))
	}
	// The code fixed: no place is left.
	fixed := map[string]codeUse{"app/Repo.java": {"column:orders.state", "column:orders.note", "table:orders"}}
	g3 := linkWorkspace(t, renamed, fixed)
	r.Update(g1, g3, []string{"app/Repo.java"}, func(string) ([]byte, error) { return []byte("state\nnote\norders\n"), nil })
	if len(r.Places) != 0 {
		t.Errorf("after the code was fixed: %v", placeLines(r.Places))
	}
}
