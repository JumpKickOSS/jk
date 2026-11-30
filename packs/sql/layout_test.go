package sqlpack

import (
	"strings"
	"testing"
)

func TestLayouts(t *testing.T) {
	paths := []string{
		"svc/src/main/resources/db/migration/V2__b.sql",
		"svc/src/main/resources/db/migration/V10__c.sql",
		"svc/src/main/resources/db/migration/V1_1__a2.sql",
		"svc/src/main/resources/db/migration/V1__a.sql",
		"svc/src/main/resources/db/migration/R__views.sql",
		"svc/src/main/resources/db/migration/U2__b.sql",
		"migrations/10_more.up.sql", "migrations/2_two.up.sql", "migrations/2_two.down.sql", "migrations/1_one.up.sql",
		"prisma/migrations/20260102000000_b/migration.sql", "prisma/migrations/20260101000000_a/migration.sql",
		"sql/010_x.sql", "sql/9_y.sql", "sql/002_z.sql",
		"README.md",
	}
	var got []string
	for _, l := range Layouts(paths) {
		got = append(got, l.Tool+" "+l.Dir+": "+strings.Join(l.Files, " ")+" | undo "+strings.Join(l.Undo, " "))
	}
	want := []string{
		"flyway svc/src/main/resources/db/migration: svc/src/main/resources/db/migration/V1__a.sql svc/src/main/resources/db/migration/V1_1__a2.sql " +
			"svc/src/main/resources/db/migration/V2__b.sql svc/src/main/resources/db/migration/V10__c.sql svc/src/main/resources/db/migration/R__views.sql" +
			" | undo svc/src/main/resources/db/migration/U2__b.sql",
		"golang-migrate migrations: migrations/1_one.up.sql migrations/2_two.up.sql migrations/10_more.up.sql | undo migrations/2_two.down.sql",
		"prisma prisma/migrations: prisma/migrations/20260101000000_a/migration.sql prisma/migrations/20260102000000_b/migration.sql | undo ",
		"plain sql: sql/002_z.sql sql/9_y.sql sql/010_x.sql | undo ",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestUndoes(t *testing.T) {
	for p, want := range map[string]bool{
		"m/1_a.down.sql": true, "m/1_a.up.sql": false, "db/U3__x.sql": true, "db/V3__x.sql": false, "db/undo.sql": false,
	} {
		if Undoes(p) != want {
			t.Errorf("Undoes(%s) = %v", p, !want)
		}
	}
}

func TestSniff(t *testing.T) {
	for src, want := range map[string]string{
		"CREATE TABLE t (id serial);":                           DialectPostgres,
		"CREATE TABLE `t` (id int) ENGINE=InnoDB;":              DialectMySQL,
		"CREATE TABLE [dbo].[t] (id int IDENTITY(1,1))\nGO\n":   DialectSQLServer,
		"CREATE TABLE t (id INTEGER PRIMARY KEY AUTOINCREMENT)": DialectSQLite,
		"CREATE TABLE t (n NUMBER(10), s VARCHAR2(20));":        DialectOracle,
	} {
		if got := Sniff(src); got != want {
			t.Errorf("Sniff(%q) = %s, want %s", src, got, want)
		}
	}
}
