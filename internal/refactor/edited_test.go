package refactor

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// A small edit set is shown as its lines now read, each numbered as the file now reads (a
// multi-line edit before it moves it), a moved file under its new path; past the budget, or with a
// file it cannot read, each file is listed with its line numbers.
func TestEditedLines(t *testing.T) {
	edit := func(p string, line, col, endCol int, old, new string) Edit {
		return Edit{Path: p, Span: graph.SpanOn(line, col, endCol), Old: old, New: new}
	}
	wide := map[string]string{}
	wideEdits := map[string][]Edit{}
	for i := range 30 {
		p := "w/f" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + ".go"
		wide[p] = "x := Read() // " + strings.Repeat("padding ", 8) + "\n"
		wideEdits[p] = []Edit{edit(p, 1, 6, 10, "Read", "Value")}
	}
	for _, c := range []struct {
		name  string
		files map[string]string // after the edits
		edits map[string][]Edit
		moves []Move
		root  bool
		want  []string
	}{
		{"few: the lines as they now read",
			map[string]string{"a/a.go": "package a\n\n\tfunc Value() int { return 1 }\n", "b/b.go": "package b\nvar x = a.Value()\nvar y = a.Value() + a.Value()\n"},
			map[string][]Edit{
				"a/a.go": {edit("a/a.go", 3, 7, 11, "Read", "Value")},
				"b/b.go": {edit("b/b.go", 2, 11, 15, "Read", "Value"), edit("b/b.go", 3, 11, 15, "Read", "Value"), edit("b/b.go", 3, 22, 26, "Read", "Value")},
			}, nil, true,
			[]string{"  a/a.go:3  func Value() int { return 1 }", "  b/b.go:2  var x = a.Value()", "  b/b.go:3  var y = a.Value() + a.Value()"}},
		{"a moved file under its new path",
			map[string]string{"n/b.go": "package n\nvar x = Value()\n"},
			map[string][]Edit{"o/b.go": {edit("o/b.go", 2, 9, 13, "Read", "Value")}}, []Move{{From: "o/b.go", To: "n/b.go"}}, true,
			[]string{"  n/b.go:2  var x = Value()"}},
		{"an edit that adds lines numbers the later ones as the file now reads",
			map[string]string{"c.go": "package c\n\nimport (\n\t\"context\"\n)\n\nfunc F(ctx context.Context) {}\n"},
			map[string][]Edit{"c.go": {
				edit("c.go", 2, 1, 1, "", "\nimport (\n\t\"context\"\n)\n"),
				edit("c.go", 3, 8, 8, "", "ctx context.Context"),
			}}, nil, true,
			[]string{"  c.go:3  import (", "  c.go:4  \"context\"", "  c.go:5  )", "  c.go:7  func F(ctx context.Context) {}"}},
		{"many: each file's numbers", wide, wideEdits, nil, true, nil},
		{"no root: numbers",
			map[string]string{"a.go": "x\n"}, map[string][]Edit{"a.go": {edit("a.go", 1, 1, 2, "y", "x")}}, nil, false,
			[]string{"  a.go:1"}},
		{"a file it cannot read: numbers",
			map[string]string{}, map[string][]Edit{"gone.go": {edit("gone.go", 4, 1, 2, "y", "x")}}, nil, true,
			[]string{"  gone.go:4"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			for p, s := range c.files {
				fn := filepath.Join(root, filepath.FromSlash(p))
				if err := os.MkdirAll(filepath.Dir(fn), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(fn, []byte(s), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			r := root
			if !c.root {
				r = ""
			}
			got, full := editedLines(r, c.edits, c.moves)
			if full != nil {
				t.Errorf("nothing cut, yet a record:\n%s", strings.Join(full, "\n"))
			}
			if c.want == nil {
				if len(got) != len(c.edits) || !strings.HasSuffix(got[0], ".go:1") {
					t.Errorf("want one line of numbers per file, got:\n%s", strings.Join(got, "\n"))
				}
				return
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

// Past a screenful even as numbers by directory (the agent bench's ladder threads a parameter
// through 90 files and moves a file 130 import), the answer counts the edited files and lines by
// directory, and the record (full) names every file with its lines: no agent used the list
// (tk-measure, 2026-12-19), and every fact stays one read away.
func TestEditedLinesNamesEveryFile(t *testing.T) {
	for _, tc := range []struct {
		name    string
		files   int
		dirs    int
		counted bool
	}{
		{"few files: one line each", 5, 5, false},
		{"40 files in 4 directories: a directory's on one line", 40, 4, false},
		{"150 files in 15 directories, past the budget", 150, 15, true},
		{"90 files each in its own directory", 90, 90, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			edits := map[string][]Edit{}
			var want []string
			lines := 0
			for i := range tc.files {
				d := fmt.Sprintf("src/pkg%03d/", i%tc.dirs)
				if i%10 == 0 {
					d = "test/"
				}
				p := fmt.Sprintf("%sFile%03d.ts", d, i)
				edits[p] = []Edit{{Path: p, Span: graph.SpanOn(3, 1, 2), Old: "a", New: "b"}}
				want = append(want, p)
				lines++
			}
			got, full := editedLines("", edits, nil)
			text := strings.Join(got, "\n")
			if size := len(text); size > shownBudget {
				t.Errorf("%d bytes on %d lines for %d files: past a screenful", size, len(got), tc.files)
			}
			if (full != nil) != tc.counted {
				t.Fatalf("counted %v, want %v:\n%s", full != nil, tc.counted, text)
			}
			if !tc.counted {
				for _, p := range want {
					d, base := path.Split(p)
					if !strings.Contains(text, p+":3") && !regexp.MustCompile(`(?m)^  `+regexp.QuoteMeta(d)+`( \S+)* `+regexp.QuoteMeta(base)+`:3( |$)`).MatchString(text) {
						t.Errorf("%s is not named:\n%s", p, text)
					}
				}
				return
			}
			for _, p := range want {
				if !slices.Contains(full, p+":3") {
					t.Errorf("the record lacks %s:\n%s", p, strings.Join(full, "\n"))
				}
			}
			files, total := 0, 0
			for _, l := range got {
				var d string
				var f, n int
				if _, err := fmt.Sscanf(strings.ReplaceAll(strings.ReplaceAll(l, "files,", "files"), "file,", "file"), "  %s %d %s %d", &d, &f, new(string), &n); err != nil {
					t.Fatalf("%q: %v", l, err)
				}
				files += f
				total += n
			}
			if files != tc.files || total != lines || len(got) > countedGroups {
				t.Errorf("counted %d files and %d lines on %d lines, want %d and %d on at most %d:\n%s", files, total, len(got), tc.files, lines, countedGroups, text)
			}
		})
	}
}

// Counted by directory, the deepest directories fold into their parents until at most
// countedGroups are left, up to the root.
func TestCountedLines(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files []countedFile
		want  []string
	}{
		{"two trees fold to their packages' parents",
			[]countedFile{{"src/main/java/a/x/A.java", 2}, {"src/main/java/a/y/B.java", 1}, {"src/test/java/a/x/AT.java", 1}, {"src/main/java/a/z/C.java", 1},
				{"src/main/java/a/w/D.java", 1}, {"src/main/java/a/v/E.java", 1}, {"src/main/java/a/u/F.java", 1}, {"src/main/java/a/t/G.java", 1}, {"src/main/java/a/s/H.java", 1}},
			[]string{"  src/main/java/a/ 8 files, 9 lines", "  src/test/java/a/ 1 file, 1 line"}},
		{"many top directories fold to the root",
			func() []countedFile {
				var fs []countedFile
				for i := range 12 {
					fs = append(fs, countedFile{fmt.Sprintf("d%02d/f.go", i), 3})
				}
				return append(fs, countedFile{"main.go", 1})
			}(),
			[]string{"  ./ 13 files, 37 lines"}},
		{"few stay as they are", []countedFile{{"a/x.go", 1}, {"b/y.go", 2}}, []string{"  a/ 1 file, 1 line", "  b/ 1 file, 2 lines"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := countedLines(tc.files); !slices.Equal(got, tc.want) {
				t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
		})
	}
}

// record.names names a few and counts the rest, which the record keeps, every one; a list within
// shown is named whole and nothing is kept; with no record nothing is cut.
func TestRecordNames(t *testing.T) {
	five := []string{"a", "b", "c", "d", "e"}
	for _, tc := range []struct {
		name  string
		rec   *record
		names []string
		want  string
		kept  []string
	}{
		{"within shown: whole, nothing kept", &record{}, five[:3], "a, b, c", nil},
		{"past shown: a few and the count, the rest kept", &record{}, five, "a, b, c and 2 more", []string{"Head: a, b, c, d, e"}},
		{"no record: whole", nil, five, "a, b, c, d, e", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.rec.names("Head", tc.names, 3); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if tc.rec != nil && !slices.Equal(tc.rec.parts, tc.kept) {
				t.Errorf("kept %q, want %q", tc.rec.parts, tc.kept)
			}
		})
	}
}

// The generated files a change of parameters edited are each named, as files to regenerate: a few
// in the answer and the rest counted, the record keeping every one; with no record, all in the
// answer. None is ever dropped.
func TestSignatureNamesEveryGeneratedFile(t *testing.T) {
	gen := func(n int) []string {
		var out []string
		for i := range n {
			out = append(out, fmt.Sprintf("mocks/mock_%02d.go", i))
		}
		return out
	}
	for _, tc := range []struct {
		name  string
		files []string
		rec   *record
		line  string
		kept  []string
	}{
		{"a few: every one in the answer", gen(5), &record{},
			"Generated files edited (declarations and what forwards their parameters; regenerate to match the rest): mocks/mock_00.go, mocks/mock_01.go, mocks/mock_02.go, mocks/mock_03.go, mocks/mock_04.go.", nil},
		{"many: the first in the answer, every one in the record", gen(10), &record{},
			"Generated files edited (declarations and what forwards their parameters; regenerate to match the rest): 10 files (mocks/mock_00.go, mocks/mock_01.go, mocks/mock_02.go, mocks/mock_03.go, mocks/mock_04.go, mocks/mock_05.go, mocks/mock_06.go, mocks/mock_07.go and 2 more).",
			[]string{"Generated files edited, to regenerate: " + strings.Join(gen(10), ", ")}},
		{"many, no record: every one in the answer", gen(10), nil,
			"Generated files edited (declarations and what forwards their parameters; regenerate to match the rest): 10 files (" + strings.Join(gen(10), ", ") + ").", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &sigPlan{generated: tc.files, rec: tc.rec}
			out := p.summaryLines(nil)
			if !slices.Contains(out, tc.line) {
				t.Errorf("answer lacks %q:\n%s", tc.line, strings.Join(out, "\n"))
			}
			if tc.rec != nil && !slices.Equal(tc.rec.parts, tc.kept) {
				t.Errorf("kept %q, want %q", tc.rec.parts, tc.kept)
			}
		})
	}
}
