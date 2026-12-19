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
			got := editedLines(r, c.edits, c.moves)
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

// Past the budget even as numbers (the agent bench's ladder threads a parameter through 90 files,
// JK-KMJDM), the files past it are counted by their top directory.
// Past the budget every edited file is still named, a directory's on one line (agents get every
// fact; the review of JK-KMJDM found the rest counted by directory only).
func TestEditedLinesNamesEveryFile(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files int
		dirs  int
	}{
		{"few files: one line each", 5, 5},
		{"150 files in 15 directories, past the budget", 150, 15},
		{"90 files each in its own directory", 90, 90},
	} {
		t.Run(tc.name, func(t *testing.T) {
			edits := map[string][]Edit{}
			var want []string
			for i := range tc.files {
				d := fmt.Sprintf("src/pkg%03d/", i%tc.dirs)
				if i%10 == 0 {
					d = "test/"
				}
				p := fmt.Sprintf("%sFile%03d.ts", d, i)
				edits[p] = []Edit{{Path: p, Span: graph.SpanOn(3, 1, 2), Old: "a", New: "b"}}
				want = append(want, p)
			}
			got := editedLines("", edits, nil)
			text := strings.Join(got, "\n")
			for _, p := range want {
				d, base := path.Split(p)
				if !strings.Contains(text, p+":3") && !regexp.MustCompile(`(?m)^  `+regexp.QuoteMeta(d)+`( \S+)* `+regexp.QuoteMeta(base)+`:3( |$)`).MatchString(text) {
					t.Errorf("%s is not named:\n%s", p, text)
				}
			}
			if size := len(text); size > shownBudget && len(got) >= tc.files {
				t.Errorf("%d bytes on %d lines for %d files: not grouped", size, len(got), tc.files)
			}
		})
	}
}
