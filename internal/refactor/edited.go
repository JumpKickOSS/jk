package refactor

import (
	"bytes"
	"fmt"
	"maps"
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
// they fit in shownBudget, else each file with its changed lines' numbers ("  path:3,7,12"), those
// of a directory on one line ("  dir/ a.go:3 b.go:7,9") when that fits; past it, a screenful,
// the edited files and lines counted by directory (countedLines), and full is every changed line
// as it now reads ("path:line  text"), for the record the answer names (record): no agent on the
// agent bench used the 5 to 7 KB list of a 90- or 130-file change (tk-measure, 2026-12-19), and
// every fact stays one read away, the lines themselves included (agents ran head on a moved file
// to see what its edited lines read). full is nil when nothing was cut. A line is numbered as the file now reads; a
// file that cannot be read, or no root, lists numbers.
func editedLines(root string, edits map[string][]Edit, moves []Move) (lines, full []string) {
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
		if to, ok := moved[p]; ok {
			p = to
		}
		files = append(files, file{p, changedLines(es)})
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
		if size = len(strings.Join(numbers, "\n")) + 1; size > shownBudget {
			var counted []countedFile
			for _, f := range files {
				counted = append(counted, countedFile{f.path, len(f.lines)})
				full = append(full, fileLines(root, f.path, f.lines, at(f))...)
			}
			return countedLines(counted), full
		}
	}
	if root == "" {
		return numbers, nil
	}
	var shown []string
	size = 0
	for _, f := range files {
		src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f.path)))
		if err != nil {
			return numbers, nil
		}
		text := bytes.Split(src, []byte("\n"))
		for _, l := range f.lines {
			if l < 1 || l > len(text) {
				return numbers, nil
			}
			line := strings.TrimSpace(string(text[l-1]))
			if line == "" {
				continue // a blank line an edit added says nothing
			}
			s := "  " + f.path + ":" + strconv.Itoa(l) + "  " + clip(line, shownClip)
			if size += len(s) + 1; size > shownBudget {
				return numbers, nil
			}
			shown = append(shown, s)
		}
	}
	return shown, nil
}

// changedLines is the numbers of the lines es changed in their file, as it reads after them.
func changedLines(es []Edit) []int {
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
	return slices.Compact(ls)
}

// fileLines is the record's lines for the file at p (workspace-relative under root) and its
// changed lines ls: each as it now reads ("p:3  text", clipped as an answer's are), a blank one
// left out; where the file cannot be read, one line of its numbers (numbers).
func fileLines(root, p string, ls []int, numbers string) []string {
	src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
	if root == "" || err != nil {
		return []string{p + ":" + numbers}
	}
	text := bytes.Split(src, []byte("\n"))
	var out []string
	for _, l := range ls {
		if l < 1 || l > len(text) {
			return []string{p + ":" + numbers}
		}
		if line := strings.TrimSpace(string(text[l-1])); line != "" {
			out = append(out, p+":"+strconv.Itoa(l)+"  "+clip(line, shownClip))
		}
	}
	return out
}

// countedGroups is the most directories countedLines names: past it, the deepest are counted
// under their parents.
const countedGroups = 8

// countedFile is an edited file and how many of its lines changed.
type countedFile struct {
	path  string
	lines int
}

// countedLines counts the edited files and lines by directory ("  src/main/ 79 files, 160
// lines"), at most countedGroups directories (countedDirs).
func countedLines(files []countedFile) []string {
	dirs := countedDirs(files)
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		out = append(out, fmt.Sprintf("  %s %d file%s, %d line%s", d.dir, d.files, plural(d.files), d.lines, plural(d.lines)))
	}
	return out
}

// countedDir is a directory ("./" for the workspace root) and the files and lines counted in it.
type countedDir struct {
	dir          string
	files, lines int
}

// countedDirs counts files and their lines by directory, sorted, at most countedGroups
// directories: past it, the deepest directories are folded into their parents, level by level, up
// to the workspace root ("./").
func countedDirs(files []countedFile) []countedDir {
	type count struct{ files, lines int }
	by := map[string]*count{}
	for _, f := range files {
		d, _ := path.Split(f.path)
		c := by[d]
		if c == nil {
			c = &count{}
			by[d] = c
		}
		c.files++
		c.lines += f.lines
	}
	depth := func(d string) int { return strings.Count(d, "/") }
	for len(by) > countedGroups {
		deepest := 0
		for d := range by {
			deepest = max(deepest, depth(d))
		}
		if deepest == 0 {
			break
		}
		for d, c := range by {
			if depth(d) != deepest {
				continue
			}
			up := path.Dir(strings.TrimSuffix(d, "/")) + "/"
			if up == "./" {
				up = ""
			}
			if by[up] == nil {
				by[up] = &count{}
			}
			by[up].files += c.files
			by[up].lines += c.lines
			delete(by, d)
		}
	}
	dirs := slices.Sorted(maps.Keys(by))
	out := make([]countedDir, 0, len(dirs))
	for _, d := range dirs {
		c := by[d]
		shown := d
		if shown == "" {
			shown = "./"
		}
		out = append(out, countedDir{shown, c.files, c.lines})
	}
	return out
}

// record is what a kept refactoring's answer leaves out to stay short: each file's edited lines
// past a screenful (editedLines), the names of the functions threaded through past a few. The
// engine writes it beside the workspace's refactoring state (recordFile) and the answer ends with
// one line naming that file, so every fact the answer cut is one read away. A nil record cuts
// nothing.
type record struct {
	parts []string
}

// recordPrefix and recordSuffix frame the name of a record's file in a workspace's refactoring
// state directory: answer-<time>-<random>.txt, one per answer (Engine.writeRecord).
const (
	recordPrefix = "answer-"
	recordSuffix = ".txt"
)

// add keeps lines under head.
func (r *record) add(head string, lines []string) {
	if r == nil || len(lines) == 0 {
		return
	}
	r.parts = append(r.parts, head)
	r.parts = append(r.parts, lines...)
}

// names is names joined by commas: past shown of them, with a record, the first shown and the
// count of the rest, which the record keeps under head, every one.
func (r *record) names(head string, names []string, shown int) string {
	if r == nil || len(names) <= shown {
		return strings.Join(names, ", ")
	}
	r.parts = append(r.parts, head+": "+strings.Join(names, ", "))
	return fmt.Sprintf("%s and %d more", strings.Join(names[:shown], ", "), len(names)-shown)
}

// empty reports whether nothing was cut.
func (r *record) empty() bool { return r == nil || len(r.parts) == 0 }

// recordLine is the answer's line naming the record's file at path.
func recordLine(path string) string {
	return "Cut from this answer, every file's lines and name in full: " + path
}
