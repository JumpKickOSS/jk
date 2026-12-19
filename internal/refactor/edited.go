package refactor

import (
	"bytes"
	"os"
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
// they fit in shownBudget, else each file with its changed lines' numbers ("  path:3,7,12"). A line
// is numbered as the file now reads; a file that cannot be read, or no root, lists numbers.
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
	for i, f := range files {
		ns := make([]string, len(f.lines))
		for i, l := range f.lines {
			ns[i] = strconv.Itoa(l)
		}
		s := "  " + f.path + ":" + strings.Join(ns, ",")
		if size += len(s) + 1; size > shownBudget {
			numbers = append(numbers, moreFiles(files[i:], func(f file) string { return f.path }))
			break
		}
		numbers = append(numbers, s)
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

// moreFiles is the line that counts the edited files past the budget, by their top directory:
// the -O jsonl record and the answer's new_sha carry them, and the files themselves show them.
func moreFiles[F any](rest []F, path func(F) string) string {
	var dirs []string
	count := map[string]int{}
	for _, f := range rest {
		d, _, ok := strings.Cut(path(f), "/")
		if !ok {
			d = "."
		}
		if count[d] == 0 {
			dirs = append(dirs, d)
		}
		count[d]++
	}
	var parts []string
	for _, d := range dirs {
		parts = append(parts, strconv.Itoa(count[d])+" in "+d+"/")
	}
	return "  and " + strconv.Itoa(len(rest)) + " more file" + map[bool]string{true: "", false: "s"}[len(rest) == 1] + ": " + strings.Join(parts, ", ")
}
