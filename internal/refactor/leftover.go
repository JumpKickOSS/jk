package refactor

import (
	"bytes"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/graph/textuse"
	"jumpkick.build/jk/protocol"
)

// What a rename leaves written under the old name, said in its answer: after a field's rename
// whose answer named only the local it left, every agent on the agent bench grepped the tree for
// the old name, case aside, to see that what was left was what the task kept (a column, a
// template's text and message key; r82, 5 of 5 runs). The answer now lists those places itself,
// each with why it was left: another declaration or use of another one, an anchor (a column, a
// configuration key) of the same name, or text no reader proves a use of the renamed one.

// leftover is a place the old name is still written after a rename: a word of a file's text.
type leftover struct {
	path string
	line int
	name string // the renamed name it writes, as the rename spells it
	why  string
}

// unjudged ends why a declaration was left whose type's values may be passed as the renamed one's.
const unjudged = "; a value of its type may be passed as this one, which no check judges"

// pathLine is a line of a file.
type pathLine struct {
	path string
	line int
}

// leftoverShown is the most groups (a file's places left for one reason) leftoverLine names.
const leftoverShown = 8

// leftovers is every place a file the graph g reads (code, a template, a document, a data file)
// still writes one of names as a word, its first letter in either case, but on the lines of skip
// (the places the answer lists apart: the candidates left), each with why the rename left it
// (leftoverWhy); alike are Plan.alike's, and renamed the renamed declarations' old and new ids, never another's. The
// files are read as they are now, after the rename's edits. Only a file that may hold the name is
// read whole: one at most textuse.MaxFile bytes, not binary (textuse.Read).
func leftovers(g *graph.Graph, root string, names []string, renamed, alike map[string]bool, skip map[pathLine]bool) []leftover {
	var words []string
	nameOf := map[string]string{}
	for _, n := range names {
		for _, w := range []string{n, flipFirst(n)} {
			if w != "" && !slices.Contains(words, w) {
				words = append(words, w)
				nameOf[w] = n
			}
		}
	}
	if len(words) == 0 {
		return nil
	}
	var paths []string
	g.Nodes(func(n graph.Node) bool {
		if n.Type == graph.FileNode && n.File != "" {
			paths = append(paths, n.File)
		}
		return true
	})
	slices.Sort(paths)
	paths = slices.Compact(paths)
	var out []leftover
	for _, f := range paths {
		b := textuse.Read(root, f)
		if b == nil || !slices.ContainsFunc(words, func(w string) bool { return bytes.Contains(b, []byte(w)) }) {
			continue
		}
		var edges []graph.Edge
		read := false
		for i, l := range bytes.Split(b, []byte("\n")) {
			if skip[pathLine{f, i + 1}] {
				continue
			}
			for _, w := range words {
				for off := 0; ; {
					j := bytes.Index(l[off:], []byte(w))
					if j < 0 {
						break
					}
					s, e := off+j, off+j+len(w)
					off = e
					if s > 0 && (textuse.NameByte(l[s-1]) || l[s-1] >= 0x80) || e < len(l) && (textuse.NameByte(l[e]) || l[e] >= 0x80) {
						continue
					}
					if !read {
						edges, read = g.FileEdges(f), true
					}
					out = append(out, leftover{path: f, line: i + 1, name: nameOf[w], why: leftoverWhy(g, edges, graph.Pos{Line: i + 1, Col: s + 1}, w, renamed, alike)})
				}
			}
		}
	}
	return out
}

// mocksAmong are the places of ls ("file:line") in files that put something in a module's place by their
// language's rules (RefactorRules.StandIns) and that the exact tier did not read: what it read, it
// followed.
func mocksAmong(g *graph.Graph, root string, ls []leftover, rules map[string]*protocol.RefactorRules) []string {
	var res []*regexp.Regexp
	for _, pk := range slices.Sorted(maps.Keys(rules)) {
		if r := rules[pk]; r != nil && r.StandIns != "" {
			if re, err := regexp.Compile(r.StandIns); err == nil {
				res = append(res, re)
			}
		}
	}
	if len(res) == 0 || len(ls) == 0 {
		return nil
	}
	exact := map[string]bool{}
	g.Nodes(func(n graph.Node) bool {
		if n.Type == graph.FileNode && n.Tier == graph.Exact {
			exact[n.File] = true
		}
		return true
	})
	is := map[string]bool{}
	var out []string
	for _, l := range ls {
		in, asked := is[l.path]
		if !asked && !exact[l.path] {
			text := []byte(l.path + "\n" + string(textuse.Read(root, l.path)))
			in = slices.ContainsFunc(res, func(re *regexp.Regexp) bool { return re.Match(text) })
			is[l.path] = in
		}
		if at := fmt.Sprintf("%s:%d", l.path, l.line); in && !slices.Contains(out, at) {
			out = append(out, at)
		}
	}
	return out
}

// leftoverWhy is why the word w at pos was left, by the graph's edges found in its file: another
// declaration or a use of one ("another declaration, Statement.line's local owner"), an anchor
// ("anchor column:accounts.owner"), else text no reader binds to the renamed declaration.
func leftoverWhy(g *graph.Graph, edges []graph.Edge, pos graph.Pos, w string, renamed, alike map[string]bool) string {
	var at *graph.Edge
	for i, e := range edges {
		if !e.Span.Contains(pos) || renamed[e.To] {
			continue
		}
		// The narrowest edge holding the word: a name's own span, not its declaration's whole.
		if at == nil || at.Span.Start.Less(e.Span.Start) || e.Span.End.Less(at.Span.End) {
			at = &edges[i]
		}
	}
	if at != nil {
		if graph.TypeOf(at.To) == graph.AnchorNode {
			return "anchor " + at.To
		}
		if n, ok := g.Node(at.To); ok && n.Type == graph.SymbolNode && strings.EqualFold(n.Name, w) {
			if query.IsLocal(n.ID) || n.Kind == graph.KindParameter {
				// A local's id names no place a reader knows: the function it is in does.
				if in := enclosing(g, g.FileDecls(n.File), n); in.ID != "" {
					return "another declaration, a " + localWord(n.Kind) + " of " + in.Label()
				}
				return "another declaration, a " + localWord(n.Kind)
			}
			if alike[at.To] {
				return "another declaration, " + label(at.To) + unjudged
			}
			return "another declaration, " + label(at.To)
		}
	}
	return "text, not proven a use of it"
}

// flipFirst is s with its first letter in the other case ("Owner" for "owner"); "" when s does not
// start with a letter.
func flipFirst(s string) string {
	if s == "" {
		return ""
	}
	c := s[0]
	switch {
	case c >= 'a' && c <= 'z':
		return string(c-'a'+'A') + s[1:]
	case c >= 'A' && c <= 'Z':
		return string(c-'A'+'a') + s[1:]
	}
	return ""
}

// leftoverLine is the answer's line for ls, the places a rename of address left writing an old
// name: which names, how many places, then each file's lines by why, at most leftoverShown of them and how many more;
// "" for none.
func leftoverLine(address string, ls []leftover) string {
	if len(ls) == 0 {
		return ""
	}
	var names []string
	for _, l := range ls {
		if !slices.Contains(names, l.name) {
			names = append(names, l.name)
		}
	}
	type group struct {
		path, why string
		lines     []int
		n         int // places: a line may hold more than one
	}
	var gs []*group
	for _, l := range ls {
		i := slices.IndexFunc(gs, func(g *group) bool { return g.path == l.path && g.why == l.why })
		if i < 0 {
			gs = append(gs, &group{path: l.path, why: l.why})
			i = len(gs) - 1
		}
		gs[i].n++
		if !slices.Contains(gs[i].lines, l.line) {
			gs[i].lines = append(gs[i].lines, l.line)
		}
	}
	var parts []string
	files := map[string]bool{}
	more := 0
	for i, g := range gs {
		if i >= leftoverShown {
			more += g.n
			files[g.path] = true
			continue
		}
		slices.Sort(g.lines)
		ns := make([]string, len(g.lines))
		for j, n := range g.lines {
			ns[j] = strconv.Itoa(n)
		}
		parts = append(parts, fmt.Sprintf("%s:%s (%s)", g.path, strings.Join(ns, ","), g.why))
	}
	tail := ""
	if more > 0 {
		tail = fmt.Sprintf("; and %d more in %d file%s", more, len(files), plural(len(files)))
	}
	none := "none a use"
	if slices.ContainsFunc(ls, func(l leftover) bool { return strings.HasSuffix(l.why, unjudged) }) {
		none = "none proven a use"
	}
	return fmt.Sprintf("Still spelled %s (%d place%s, first letter in either case), %s of %s: %s%s.",
		strings.Join(names, ", "), len(ls), plural(len(ls)), none, address, strings.Join(parts, "; "), tail)
}
