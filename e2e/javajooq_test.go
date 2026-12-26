package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestJavaJooqLiveSchema: jOOQ's classes generated from a database (an H2 one, made by a script jk
// is not told of) follow its schema: unchanged, the generator is a hit; changed, it runs again and
// the classes have the new column. A database that refuses fails the build with its reason.
func TestJavaJooqLiveSchema(t *testing.T) {
	e := langEnv(t)
	dir := t.TempDir()
	schema := filepath.Join(t.TempDir(), "schema.sql")
	write(t, schema, "CREATE TABLE book (id INT PRIMARY KEY, title VARCHAR(80));\n")
	writeTree(t, dir, map[string]string{
		"jk.toml": "name = \"db\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n" +
			"[java.dependencies]\njooq = { group = \"org.jooq\", version = \"3.21.10\" }\n\n" +
			"[java.jooq]\npackage = \"db.jooq\"\njdbc-user = \"sa\"\n" +
			"jdbc-url = \"jdbc:h2:mem:live;INIT=RUNSCRIPT FROM '" + filepath.ToSlash(schema) + "'\"\n",
	})
	table := func() string {
		found, _ := filepath.Glob(filepath.Join(dir, "target", "plugin", "generate-jooq", "generated", "jooq", "db", "jooq", "tables", "*.java"))
		all := ""
		for _, f := range found {
			b, _ := os.ReadFile(f)
			all += string(b)
		}
		return all
	}
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("first build: %s", tail(r.stdout+r.stderr, 40))
	}
	if !strings.Contains(table(), "TITLE") {
		t.Fatalf("no class of the table BOOK in %s", tail(r.stdout, 40))
	}
	r = e.jk(dir, "-O", "jsonl", "build")
	st := stepStatuses(t, r.stdout)
	if r.code != 0 || rootStep(st, "java:plugin-probe:generate-jooq") != "succeeded" || rootStep(st, "java:plugin:generate-jooq") == "succeeded" {
		t.Errorf("same schema: exit %d, %v; want the probe run and the generator a hit", r.code, st)
	}
	write(t, schema, "CREATE TABLE book (id INT PRIMARY KEY, title VARCHAR(80), price INT);\n")
	r = e.jk(dir, "-O", "jsonl", "build")
	st = stepStatuses(t, r.stdout)
	if r.code != 0 || rootStep(st, "java:plugin:generate-jooq") != "succeeded" || !strings.Contains(table(), "PRICE") {
		t.Errorf("a new column: exit %d, %v; want the generator run and its class with the column", r.code, st)
	}
	write(t, schema, "CREATE TABEL book;\n")
	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code == 0 || !strings.Contains(r.stdout, "key probe failed") {
		t.Errorf("a database that refuses: %s", tail(r.stdout+r.stderr, 20))
	}
}
