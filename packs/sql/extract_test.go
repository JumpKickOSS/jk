package sqlpack

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// anchorLines renders a fragment's anchors as "<rel> <anchor id> <grade> <line>:<col>", sorted.
func anchorLines(f *graph.Fragment) []string {
	var out []string
	for _, a := range f.Anchors {
		out = append(out, fmt.Sprintf("%s %s %s %d:%d", a.Rel, graph.MustAnchorID(a.Kind, a.Name), a.Grade, a.Span.Start.Line, a.Span.Start.Col))
	}
	sort.Strings(out)
	return out
}

// TestExtractFixtures reads every fixture file alone, as the graph does, and compares its
// anchors with the golden.
func TestExtractFixtures(t *testing.T) {
	x := &Extractor{parser: testParser}
	var b strings.Builder
	for _, p := range tree(t, "testdata") {
		if !strings.HasSuffix(p, ".sql") {
			continue
		}
		src, err := os.ReadFile(filepath.Join("testdata", p))
		if err != nil {
			t.Fatal(err)
		}
		f, err := x.Extract(p, src)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Validate(); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		b.WriteString("== " + p + "\n")
		if o := f.Files[0].Order; o != "" {
			b.WriteString("order " + strings.ReplaceAll(o, "\x00", " | ") + "\n")
		}
		for _, l := range anchorLines(f) {
			b.WriteString(l + "\n")
		}
		for _, m := range f.Mentions {
			fmt.Fprintf(&b, "lead %s %s %d:%d\n", m.Rel, graph.MustAnchorID(m.AnchorKind, m.Text), m.Span.Start.Line, m.Span.Start.Col)
		}
		for _, d := range f.Decls {
			fmt.Fprintf(&b, "decl %s %s %d:%d %q parent=%q\n", d.Subkind, d.Symbol, d.Span.Start.Line, d.Span.Start.Col, d.Signature, d.Parent)
		}
		for _, r := range f.Refs {
			fmt.Fprintf(&b, "%s %s %d:%d\n", r.Rel, r.To, r.Span.Start.Line, r.Span.Start.Col)
		}
		for _, a := range f.Anchors {
			if a.From != "" {
				fmt.Fprintf(&b, "from %s: %s %s\n", a.From, a.Rel, graph.MustAnchorID(a.Kind, a.Name))
			}
		}
		for _, g := range f.Files[0].Gaps {
			fmt.Fprintf(&b, "gap %d %s: %s\n", g.Line, g.Text, g.Why)
		}
	}
	golden(t, "anchors", b.String())
}

func TestExtractIDs(t *testing.T) {
	x := &Extractor{parser: testParser}
	f, err := x.Extract("db/V1__x.sql", []byte("CREATE TABLE Orders (ID int, \"Note\" text);\nCREATE TABLE billing.invoices (n int REFERENCES orders);\n"))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(anchorLines(f), "\n")
	for _, want := range []string{
		"defines table:orders declared 1:14",
		"defines column:orders.id declared 1:22",
		"defines column:orders.Note declared 1:30",
		"defines table:billing.invoices declared 2:14",
		"defines column:billing.invoices.n declared 2:32",
		"uses table:orders declared 2:49",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

// TestExtractUndo: a down migration defines and drops nothing; what it names it alters.
func TestExtractUndo(t *testing.T) {
	x := &Extractor{parser: testParser}
	f, err := x.Extract("migrations/0002_x.down.sql", []byte("DROP TABLE orders;"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(anchorLines(f), "\n"); got != "alters table:orders declared 1:0" {
		t.Errorf("got %q", got)
	}
}

// TestParseTreesGolden: the WebAssembly parser's tree of every statement of the fixtures equals
// the committed golden (a changed module or libpg_query shows here first).
func TestParseTreesGolden(t *testing.T) {
	var b strings.Builder
	for _, p := range tree(t, "testdata") {
		if !strings.HasSuffix(p, ".sql") {
			continue
		}
		src, err := os.ReadFile(filepath.Join("testdata", p))
		if err != nil {
			t.Fatal(err)
		}
		b.WriteString("== " + p + "\n")
		for _, st := range Split(string(src)) {
			if st.Kind != "" {
				continue
			}
			tree, err := testParser.Parse(context.Background(), st.Text)
			if err != nil {
				fmt.Fprintf(&b, "%d: error %v\n", st.Line, err)
				continue
			}
			var v any
			if err := json.Unmarshal(tree, &v); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&b, "%d: %s\n", st.Line, tree)
		}
	}
	golden(t, "trees", b.String())
}

// T-SQL's names and batches: each part of a name in brackets of its own ([dbo].[orders]) is one
// name, and a GO line ends the statement before it (which needs no semicolon) and is no part of
// the one after it.
func TestExtractTSQL(t *testing.T) {
	x := &Extractor{parser: testParser}
	src := "CREATE TABLE [dbo].[orders] (\n  [id] INT IDENTITY(1,1),\n  [status] NVARCHAR(20)\n)\nGO\n" +
		"CREATE TABLE [sales].[Order Lines] ([order_id] INT)\r\ngo 2\r\n" +
		"ALTER TABLE dbo.[orders] ADD [note] NVARCHAR(MAX)\n  GO -- the end\nDROP TABLE [dbo].\"old\"\n"
	f, err := x.Extract("db/V1__x.sql", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range anchorLines(f) {
		got = append(got, l[:strings.LastIndexByte(l, ':')]) // no column
	}
	want := []string{
		"defines column:orders.id inferred 2", "defines column:orders.note inferred 8", "defines column:orders.status inferred 3",
		"defines column:sales.Order Lines.order_id inferred 6", "defines table:orders inferred 1",
		"defines table:sales.Order Lines inferred 6", "drops table:old inferred 10", RelAlters + " table:orders inferred 8",
	}
	sort.Strings(got)
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}
