package refactor

import (
	"bytes"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// shownBudget is the most bytes a kept refactoring's answer spends showing its changed lines as they
// now read: past it each edited file is listed with its line numbers only. It is the tools/list a
// client naming build and code pays on every turn (codeListing in the MCP tools' tests): a small
// edit set (a rename's dozen sites in a few files) fits, and the agent has nothing to read again to
// see what the edit did; a wide one would cost more than one search of the new name, which it lists.
const shownBudget = 2_000

// shownClip is the most bytes of one shown line, after its indentation.
const shownClip = 120

// editedLines is how a kept refactoring's answer lists the files edits and moves changed, written:
// each changed line as it now reads ("  path:line  text", the path a moved file's new one) when
// they fit in shownBudget, else each file with its changed lines' numbers ("  path:3,7,12"), and
// past the budget those of a directory on one line ("  dir/ a.go:3 b.go:7,9"): every file is
// named, as agents get every fact. A line is numbered as the file now reads; a file that cannot be
// read, or no root, lists numbers.
func editedLines(root string, edits map[string][]Edit, moves []Move) []string {
	moved := map[string]string{}
	for _, m := range moves {
		moved[m.From] = m.To
	}
	type file struct {
		path  string
		lines []int
	}
	var files []file
	for p, es := range edits {
		es = slices.Clone(es)
		sortEdits(es)
		var ls []int
		delta := 0
		for _, e := range es {
			start := e.Span.Start.Line + delta
			nl := strings.Count(e.New, "\n")
			for l := start; l <= start+nl; l++ {
				ls = append(ls, l)
			}
			delta += nl - (e.Span.End.Line - e.Span.Start.Line)
		}
		slices.Sort(ls)
		if to, ok := moved[p]; ok {
			p = to
		}
		files = append(files, file{p, slices.Compact(ls)})
	}
	slices.SortFunc(files, func(a, b file) int { return strings.Compare(a.path, b.path) })

	numbers := make([]string, 0, len(files))
	size := 0
	at := func(f file) string {
		ns := make([]string, len(f.lines))
		for i, l := range f.lines {
			ns[i] = strconv.Itoa(l)
		}
		return strings.Join(ns, ",")
	}
	for _, f := range files {
		s := "  " + f.path + ":" + at(f)
		size += len(s) + 1
		numbers = append(numbers, s)
	}
	if size > shownBudget {
		numbers = numbers[:0]
		var dir string
		for _, f := range files {
			d, base := path.Split(f.path)
			if d != dir || len(numbers) == 0 {
				dir = d
				shown := d
				if shown == "" {
					shown = "./"
				}
				numbers = append(numbers, "  "+shown)
			}
			numbers[len(numbers)-1] += " " + base + ":" + at(f)
		}
	}
	if root == "" {
		return numbers
	}
	var shown []string
	size = 0
	for _, f := range files {
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f.path)))
		if err != nil {
			return numbers
		}
		text := bytes.Split(src, []byte("\n"))
		for _, l := range f.lines {
			if l < 1 || l > len(text) {
				return numbers
			}
			line := strings.TrimSpace(string(text[l-1]))
			if line == "" {
				continue // a blank line an edit added says nothing
			}
			s := "  " + f.path + ":" + strconv.Itoa(l) + "  " + clip(line, shownClip)
			if size += len(s) + 1; size > shownBudget {
				return numbers
			}
			shown = append(shown, s)
		}
	}
	return shown
}
