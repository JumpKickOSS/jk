package query

import (
	"cmp"
	"fmt"
	"path"
	"slices"

	"jumpkick.build/jk/internal/graph"
)

// FileUsagesResult is who depends on a file: the files that import it (the file itself, a
// declaration of it, or the package it is in), the files that use what it declares without
// importing it, then the anchors it names.
type FileUsagesResult struct {
	Path string
	// Package is the declared package (module) the file is in when other files import it whole:
	// they import the file through it.
	Package graph.Node
	// Imports are the edges that import the file, a declaration of it or its package; Uses the
	// other uses of its declarations in files that import none of these. Neither holds
	// an edge found in the file itself.
	Imports []graph.Edge
	Uses    []graph.Edge
	// Code says the file declares something: an answer about it says who imports it, even no one.
	Code    bool
	Anchors AnchorsResult
	// Elsewhere are the places that name the file in code no extractor reads.
	Elsewhere []graph.Place
	// Move, when set, is the call that moves the file and rewrites its importers, said after
	// them; the caller sets it where a pack moves the file.
	Move     string
	Tally    graph.Tally
	Coverage graph.Coverage
	Complete bool
	gaps     gaps
}

// FileUsages is everything that depends on the file at p, by the graph's edges: imports of the
// file, of what it declares or of its package (relations import and exports), then the other
// uses of its declarations from files that do not import it, and the anchors it names.
func FileUsages(g *graph.Graph, p string) FileUsagesResult {
	r := FileUsagesResult{Path: p, Anchors: FileAnchors(g, p)}
	r.Tally, r.Coverage, r.gaps = r.Anchors.Tally, r.Anchors.Coverage, r.Anchors.gaps
	if !r.Anchors.Found {
		return r
	}
	decls := g.FileDecls(p)
	own := map[string]bool{}
	for _, d := range decls {
		if d.Kind != graph.KindModule {
			own[d.ID] = true
		}
	}
	imports := []string{graph.FileID(p)}
	for _, d := range decls {
		switch {
		case d.Kind == graph.KindModule:
			r.Package = d
			continue
		case !own[d.Parent] && r.Package.ID == "":
			r.Package = moduleOf(g, d)
		}
		imports = append(imports, d.ID)
	}
	r.Code = len(own) > 0
	importing := map[string]bool{}
	for _, id := range imports {
		for _, e := range g.Incoming(id, graph.RelImport, graph.RelExports) {
			if e.File != "" && e.File != p {
				r.Imports = append(r.Imports, e)
				importing[e.File] = true
			}
		}
	}
	whole := false
	if r.Package.ID != "" {
		for _, e := range g.Incoming(r.Package.ID, graph.RelImport) {
			if e.File != "" && e.File != p {
				r.Imports = append(r.Imports, e)
				importing[e.File] = true
				whole = true
			}
		}
	}
	if !whole {
		r.Package = graph.Node{}
	}
	for _, id := range imports[1:] {
		for _, e := range g.Incoming(id) {
			if e.File != "" && e.File != p && !importing[e.File] && e.Rel != graph.RelContains && e.Rel != graph.RelDefines {
				r.Uses = append(r.Uses, e)
			}
		}
	}
	files := []string{p}
	for _, es := range [][]graph.Edge{r.Imports, r.Uses} {
		for _, e := range es {
			r.Tally.Add(e.Grade)
			files = append(files, e.File)
		}
	}
	for _, row := range r.Anchors.Rows {
		for _, e := range row.Others {
			files = append(files, e.File)
		}
	}
	r.Coverage, r.gaps = coverageOf(g, files)
	r.gaps.addUnsearched(&r.Coverage, g) // an importer may be in a file not searched
	r.gaps.anchors = len(r.Anchors.Rows) > 0
	r.gaps.elsewhere = g.NamedElsewhere(p)
	r.Elsewhere = r.gaps.elsewhere
	for _, id := range imports[1:] {
		if n, ok := g.Node(id); ok {
			r.gaps.hide([]graph.Node{n})
		}
	}
	r.Complete = r.Tally.CompleteOver(r.Coverage) && !r.gaps.doubted()
	return r
}

// moduleOf is the declared package (module) a top-level declaration is in: its symbol's owner,
// where the graph declares that as a module.
func moduleOf(g *graph.Graph, d graph.Node) graph.Node {
	s, err := graph.ParseSymbol(d.ID)
	if err != nil {
		return graph.Node{}
	}
	o, ok := s.Owner()
	if !ok {
		return graph.Node{}
	}
	if n, ok := g.Node(o.String()); ok && n.Kind == graph.KindModule {
		return n
	}
	return graph.Node{}
}

// fileSites is one file's edges in a file's usages: its lines, its weakest grade, whether it
// re-exports the file.
type fileSites struct {
	path    string
	lines   []int
	grade   graph.Grade
	exports bool
}

// byFile groups edges by the file they are in: main sources first, then tests, each by path.
func byFile(es []graph.Edge) []fileSites {
	at := map[string]int{}
	var out []fileSites
	for _, e := range es {
		i, ok := at[e.File]
		if !ok {
			i = len(out)
			at[e.File] = i
			out = append(out, fileSites{path: e.File})
		}
		f := &out[i]
		f.grade = weaker(f.grade, e.Grade)
		f.exports = f.exports || e.Rel == graph.RelExports
		if l := e.Span.Line(); l > 0 && !slices.Contains(f.lines, l) {
			f.lines = append(f.lines, l)
		}
	}
	for i := range out {
		slices.Sort(out[i].lines)
	}
	slices.SortFunc(out, func(a, b fileSites) int {
		if c := cmpBool(TestPath(a.path), TestPath(b.path)); c != 0 {
			return c
		}
		return cmp.Compare(a.path, b.path)
	})
	return out
}

func (f fileSites) text() string {
	s := "  " + f.path
	if len(f.lines) > 0 {
		s += ":" + joinLines(f.lines)
	}
	if f.exports {
		s += " (re-exports it)"
	}
	return s + mark(f.grade)
}

// spread is "N files in M directories (K in main sources, T in tests)" of fs.
func spread(fs []fileSites) string {
	dirs := map[string]bool{}
	tests := 0
	for _, f := range fs {
		dirs[path.Dir(f.path)] = true
		if TestPath(f.path) {
			tests++
		}
	}
	d := "directory"
	if len(dirs) != 1 {
		d = "directories"
	}
	return fmt.Sprintf("%s in %d %s (%d in main sources, %d in tests)", count(len(fs), "file"), len(dirs), d, len(fs)-tests, tests)
}

// Completeness is the answer's completeness line.
func (r FileUsagesResult) Completeness() string {
	return completeness(r.Tally, r.Coverage, r.gaps, "import it")
}

// Text renders the file's usages under a budget of tokens: who imports it, who uses what it
// declares without importing it, the call that moves it, then the anchors it names.
func (r FileUsagesResult) Text(budget int) string {
	if !r.Anchors.Found || !r.Code && len(r.Imports) == 0 && len(r.Uses) == 0 {
		return r.Anchors.Text(budget)
	}
	imports, uses := byFile(r.Imports), byFile(r.Uses)
	var lines []string
	switch {
	case len(imports) == 0:
		lines = append(lines, fmt.Sprintf("No file %simports %s.", r.read(), r.Path))
	case r.Package.ID != "":
		lines = append(lines, fmt.Sprintf("%s is in package %s, imported by %s:", r.Path, r.Package.Label(), spread(imports)))
	default:
		lines = append(lines, fmt.Sprintf("%s is imported by %s:", r.Path, spread(imports)))
	}
	lines = append(lines, r.Completeness())
	for _, f := range imports {
		lines = append(lines, f.text())
	}
	if len(uses) > 0 {
		lines = append(lines, fmt.Sprintf("Used without an import of it by %s:", spread(uses)))
		for _, f := range uses {
			lines = append(lines, f.text())
		}
	}
	if r.Move != "" {
		lines = append(lines, "To move it and rewrite its importers: "+r.Move)
	}
	if len(r.Anchors.Rows) > 0 {
		lines = append(lines, r.Anchors.lines()...)
	} else if len(imports) == 0 {
		lines[0] = fmt.Sprintf("No file %simports %s, and it names no anchor.", r.read(), r.Path)
	}
	if l := r.gaps.searchedLine(r.Coverage); l != "" {
		lines = append(lines, l)
	}
	return graph.CutLines(lines, budgetOr(budget), "Raise the budget, or ask for one file's usages.")
}

// read qualifies "No file" where one jk does not read names the file.
func (r FileUsagesResult) read() string {
	if len(r.Elsewhere) > 0 {
		return "jk reads "
	}
	return ""
}

// Sites are every edge the answer rests on: the imports, the other uses, the anchors' other
// places.
func (r FileUsagesResult) Sites() []graph.Edge {
	out := slices.Concat(r.Imports, r.Uses)
	for _, row := range r.Anchors.Rows {
		out = append(out, row.Others...)
	}
	return out
}
