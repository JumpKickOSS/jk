package sqlpack

import (
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph/query"
)

// A statement the interpreter could not follow anywhere in an anchor's series of migrations is
// named in the answer about it, and counted against its coverage: a partial schema is never
// presented as whole.
func TestUnfollowedStatementsInAnswers(t *testing.T) {
	ws := map[string]string{
		"db/migration/V1__init.sql":      shopV1,
		"db/migration/V1_1__fix.sql":     "SELECT 1;\nDO $$ BEGIN EXECUTE 'ALTER TABLE orders RENAME COLUMN note TO memo'; END $$;\n",
		"db/migration/V2__index.sql":     "CREATE INDEX orders_status_idx ON orders (status);\n",
		"other/V1__elsewhere.sql":        "DO $$ BEGIN END $$;\n", // another series: not this schema's
		"db/migration/U1_1__undo.sql":    "DO $$ BEGIN END $$;\n", // an undo file: in no series, names nothing
		"db/migration/R__repeatable.sql": "CREATE RULE r AS ON INSERT TO orders DO NOTHING;\n",
	}
	g := linkWorkspace(t, ws, shopCode)
	r := query.Usages(g, "column:orders.note")
	text := r.Text(4000)
	want := "Not read whole: 2 parts in 2 files defining it or its series were not followed, so what they do to it is unknown: " +
		"db/migration/V1_1__fix.sql:2 DO $$ BEGIN EXECUTE 'ALTER TABLE orders RENAME COLUMN note …" +
		" (a DO block (static mode runs no procedural code)); db/migration/R__repeatable.sql:1 CREATE RULE r AS ON INSERT TO orders DO NOTHING (CREATE RULE)."
	if !strings.Contains(text, want) {
		t.Errorf("answer lacks\n%s\n%s", want, text)
	}
	if r.Coverage.Partial != 2 || r.Complete {
		t.Errorf("coverage %+v, complete %v", r.Coverage, r.Complete)
	}
	if !strings.Contains(text, "2 files were not read whole") {
		t.Errorf("the completeness line does not count them:\n%s", text)
	}
	if n, _ := g.Node("file:db/migration/V1_1__fix.sql"); !n.Partial {
		t.Error("a file with a statement not followed is read whole")
	}
}

// A file names at most maxGaps statements, then counts the rest; a file in another dialect is
// one gap.
func TestGapsCapped(t *testing.T) {
	x := &Extractor{parser: testParser}
	src := strings.Repeat("DO $$ BEGIN END $$;\n", maxGaps+5)
	f, err := x.Extract("db/V1__x.sql", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	gs := f.Files[0].Gaps
	if len(gs) != maxGaps+1 || gs[maxGaps].Text != "5 more statements" || gs[maxGaps].Line != maxGaps+5 {
		t.Fatalf("%d gaps, last %+v", len(gs), gs[len(gs)-1])
	}
	f, _ = x.Extract("db/V1__m.sql", []byte("CREATE TABLE `a` (`x` int) ENGINE=InnoDB;\nCREATE TABLE `b` (`y` int);\n"))
	if gs := f.Files[0].Gaps; len(gs) != 1 || !strings.HasPrefix(gs[0].Text, "2 statements (the whole file)") {
		t.Fatalf("mysql gaps: %+v", gs)
	}
}
