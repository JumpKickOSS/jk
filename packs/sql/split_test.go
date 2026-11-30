package sqlpack

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSplit(t *testing.T) {
	cases := []struct {
		name, src string
		want      []string
	}{
		{"plain", "select 1; select 2", []string{"select 1", "select 2"}},
		{"empty and comments", " ; -- c\n/* a /* nested */ b */ ;select 1;\n-- trailing", []string{"select 1"}},
		{"quotes", `select 'a;b', "c;d", E'e\';f' ; select 2`, []string{`select 'a;b', "c;d", E'e\';f'`, "select 2"}},
		{"doubled quote", "select 'it''s; fine'; x", []string{"select 'it''s; fine'", "x"}},
		{"dollar", "create function f() returns int as $body$ begin; return 1; end $body$ language plpgsql; next",
			[]string{"create function f() returns int as $body$ begin; return 1; end $body$ language plpgsql", "next"}},
		{"dollar params are not quotes", "select $1, $2; select 3", []string{"select $1, $2", "select 3"}},
		{"atomic", "create function f() returns int language sql begin atomic select 1; select case when true then 2 end; end; next",
			[]string{"create function f() returns int language sql begin atomic select 1; select case when true then 2 end; end", "next"}},
		{"transaction begin", "begin; select 1; commit;", []string{"begin", "select 1", "commit"}},
		{"psql", "\\connect db\nselect 1;\n  \\restrict k\nselect 2;", []string{"\\connect db", "select 1", "\\restrict k", "select 2"}},
		{"copy", "copy t (a) from stdin;\n1\t;x\n\\.\nselect 1;", []string{"copy t (a) from stdin", "1\t;x\n\\.", "select 1"}},
		{"unterminated", "select 'oops; more", []string{"select 'oops; more"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for _, s := range Split(c.src) {
				got = append(got, s.Text)
				if c.src[s.Offset:s.Offset+len(s.Text)] != s.Text {
					t.Errorf("offset %d does not hold %q", s.Offset, s.Text)
				}
			}
			if strings.Join(got, "|") != strings.Join(c.want, "|") {
				t.Errorf("Split(%q)\n got %q\nwant %q", c.src, got, c.want)
			}
		})
	}
}

func TestSplitLines(t *testing.T) {
	got := Split("\n\nselect 1;\n-- x\nselect\n2;")
	if len(got) != 2 || got[0].Line != 3 || got[1].Line != 5 {
		t.Fatalf("lines: %+v", got)
	}
}

// TestSplitMatchesLibpgQuery compares the splitter with libpg_query's own (with its parser)
// on every fixture file the parser accepts whole.
func TestSplitMatchesLibpgQuery(t *testing.T) {
	compared := 0
	for _, p := range tree(t, "testdata") {
		if !strings.HasSuffix(p, ".sql") {
			continue
		}
		b, err := os.ReadFile(filepath.Join("testdata", p))
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		ref, err := testParser.Split(context.Background(), src)
		if err != nil {
			continue // psql lines, COPY data, syntax errors: libpg_query refuses the whole file
		}
		var want []string
		for _, s := range ref {
			want = append(want, strings.TrimSpace(trimComments(src[s.Offset:s.Offset+s.Len])))
		}
		var got []string
		for _, s := range Split(src) {
			got = append(got, s.Text)
		}
		if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
			t.Errorf("%s:\n got %q\nwant %q", p, got, want)
		}
		compared++
	}
	if compared < 8 {
		t.Fatalf("compared only %d files", compared)
	}
}

// trimComments drops the comments and blanks before a statement (libpg_query's ranges start
// after the previous ';').
func trimComments(s string) string { return s[skipSpaceAndComments(s, 0):] }
