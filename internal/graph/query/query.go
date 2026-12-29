// Package query answers the code tools' questions over a [graph.Graph]:
// usages of a symbol or anchor, finding declarations by name, a file's
// outline and anchors, and the transitive impact of a change. Every answer is
// a structured result (rows, a [graph.Tally] of the edges it rests on, the
// [graph.Coverage] of the files it depends on, and an honest Complete flag)
// with a Text rendering under a token budget, in the Java implementation's
// answer format wherever that format is language-neutral.
//
// Complete is true only when every edge the answer counts is bound or
// declared AND every file that could hold such an edge was read whole by a
// type checker (an exact-tier fragment, not partial). A graph built from
// syntactic facts alone therefore never claims completeness, however clean
// its grades look.
package query

import (
	"cmp"
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
	"unsafe"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/outline"
	"jumpkick.build/jk/protocol"
)

// DefaultBudget is the token budget an answer gets when the caller names
// none (the Java tools' default).
const DefaultBudget = 2000

// FileKindCode is the file kind ([graph.File.Kind]) of source code: the
// files any symbol's use may be in, so the files a usages answer depends on.
const FileKindCode = "code"

// gaps is what an answer's completeness line names besides its counts: a sample of the files
// only a parser read, a sample of the files nothing read, and what kind of answer it is.
type gaps struct {
	syntactic []string
	// partial is a sample of the files not read whole.
	partial []string
	// outline is a sample of the files only the outline tier read.
	outline []string
	unread  []graph.UnreadFile
	// anchors: the answer is about anchors, which are matched by their literal names in the
	// files an extractor reads; scripts, computed names and unread kinds of files never are.
	anchors bool
	// hidden are the symbols the answer is about whose uses a compiler may leave no trace of
	// ([graph.Decl.Partial]).
	hidden []string
	// dispatch: the answer is about a method, and calls through an interface or supertype reach
	// it only in type-checked facts.
	dispatch bool
	// unsearched are the files the answer did not search, by why ([graph.UnreadFile.Reason]).
	unsearched map[string][]string
	// noBuild is a sample of the files no build compiles.
	noBuild []string
	// dynamic counts, by the context a pack gave them ("dynamic Groovy"), the marked sites of
	// calls a language dispatches at run time by name, which no compiler bound; others counts
	// the marked sites besides them.
	dynamic map[string]int
	others  int
	// dynamicAccess: some of the dynamic sites read or write a property.
	dynamicAccess bool
	// unlisted are the uses by a name of the answer's on values whose type is not known, which
	// too many declarations share to list, or whose name only run time knows ([graph.Graph.Unlisted]).
	unlisted []graph.Edge
	// alike are the declarations a value of the answer's type may be written with, unseen by the
	// checker ([Alike]).
	alike []graph.Node
	// shapes are members of types the answer's type may be passed as with nothing that says so.
	shapes []graph.Node
	// unseen are the ways the answer's declaration, which nothing uses, may be used that no use
	// shows ([Unseen]).
	unseen []string
	// outside are the methods declared outside the workspace that the answer's satisfy or override:
	// code there may call them through those.
	outside []string
	// elsewhere are the places that write the answer's name, or the file's path, in code no extractor
	// reads ([graph.Graph.WrittenElsewhere]).
	elsewhere []graph.Place
	// unfollowed are the files with parts their extractor read but could not follow
	// ([graph.File.Gaps]) among those an anchor answer rests on: the files that name the anchor
	// and every file of their series (the migrations that build a schema).
	unfollowed []fileGaps
	// searchedLast: the answer ends with what it searched and what not ([gaps.searchedLine]), so
	// its completeness line leaves the files not searched to it.
	searchedLast bool
	// exts counts the files searched by extension; otherLangs the code files of other
	// languages, which cannot name a symbol of the answer's, by extension.
	exts, otherLangs map[string]int
}

// hide notes the symbols among ns whose uses may be missing ([graph.Node.Partial]).
func (gp *gaps) hide(ns []graph.Node) {
	for _, n := range ns {
		if n.Type == graph.SymbolNode && n.Partial && !slices.Contains(gp.hidden, n.Label()) {
			gp.hidden = append(gp.hidden, n.Label())
		}
	}
}

// noteUnlisted notes the uses by name that may be of ns without an edge to one, but those at
// the places the answer lists.
func (gp *gaps) noteUnlisted(g *graph.Graph, ns []graph.Node, listed []graph.Edge) {
	type place struct {
		file string
		span graph.Span
	}
	seen := map[place]bool{}
	for _, e := range slices.Concat(gp.unlisted, listed) {
		seen[place{e.File, e.Span}] = true
	}
	for _, n := range ns {
		for _, e := range g.Unlisted(n) {
			if pl := (place{e.File, e.Span}); !seen[pl] {
				seen[pl] = true
				gp.unlisted = append(gp.unlisted, e)
			}
		}
	}
}

// unlistedLines name the first of them, by why each is not listed.
func (gp *gaps) unlistedLines() []string {
	var out []string
	const byValue, byStart, built = 0, 1, 2
	for _, why := range []int{byValue, byStart, built} {
		n := 0
		var at []string
		for _, e := range gp.unlisted {
			is := byValue
			switch {
			case e.Context == graph.UseBuilt:
				is = built
			case e.StartsOnly():
				is = byStart
			}
			if is != why {
				continue
			}
			if n++; n <= sample {
				at = append(at, fmt.Sprintf("%s:%d", e.File, e.Span.Line()))
			}
		}
		if n == 0 {
			continue
		}
		s := count(n, "use") + " by name on a value whose type is not known may be of it, and the declarations of the name are too many to list it under each: "
		switch why {
		case byStart:
			s = count(n, "use") + " by a name made at run time may be of it: "
		case built:
			s = count(n, "use") + " through a declaration of the name that a build wrote may be of it, for which source it was made from is not known: "
		}
		s += strings.Join(at, ", ")
		if n > sample {
			s += ", …"
		}
		out = append(out, s)
	}
	return out
}

// placesShown is the most files Places names.
const placesShown = 10

// Places are places by file, "src/App.x:3,12, src/B.x:1 and 4 more files".
func Places(ps []graph.Place) string {
	var files []string
	lines := map[string][]int{}
	for _, p := range ps {
		if lines[p.File] == nil {
			files = append(files, p.File)
		}
		lines[p.File] = append(lines[p.File], p.Line)
	}
	var out []string
	for _, f := range files[:min(len(files), placesShown)] {
		out = append(out, f+":"+joinLines(lines[f]))
	}
	s := strings.Join(out, ", ")
	if n := len(files) - placesShown; n > 0 {
		s += " and " + count(n, "more file")
	}
	return s
}

// doubted reports whether uses may be missing whatever the edges and files say.
func (gp *gaps) doubted() bool {
	return gp.anchors || len(gp.hidden) > 0 || len(gp.unlisted) > 0 || len(gp.alike) > 0 || len(gp.shapes) > 0 || len(gp.unseen) > 0 || len(gp.outside) > 0 || len(gp.elsewhere) > 0
}

// fileGaps are one file's gaps.
type fileGaps struct {
	path string
	gaps []graph.Gap
}

// unfollowedOf are the files among paths, and the files of every series one of them is in, that
// have gaps, in series order then by path.
func unfollowedOf(g *graph.Graph, paths []string) []fileGaps {
	var out []fileGaps
	seen := map[string]bool{}
	add := func(p string) {
		if seen[p] {
			return
		}
		seen[p] = true
		if gs := g.FileGaps(p); len(gs) > 0 {
			out = append(out, fileGaps{p, gs})
		}
	}
	series := map[string]bool{}
	for _, p := range compact(paths) {
		if s, _, ok := g.FileOrder(p); ok && !series[s] {
			series[s] = true
			for _, f := range g.SeriesFiles(s) {
				add(f)
			}
		}
		add(p)
	}
	return out
}

// unfollowedLine says how much of what an anchor answer rests on was not followed, naming the
// first places: "" when everything was.
func (gp *gaps) unfollowedLine() string {
	if len(gp.unfollowed) == 0 {
		return ""
	}
	n := 0
	var named []string
	for _, f := range gp.unfollowed {
		n += len(f.gaps)
		for _, x := range f.gaps {
			if len(named) < 5 {
				named = append(named, fmt.Sprintf("%s:%d %s (%s)", f.path, x.Line, x.Text, x.Why))
			}
		}
	}
	s := fmt.Sprintf("Not read whole: %s in %s defining it or its series %s not followed, so what they do to it is unknown: %s",
		count(n, "part"), count(len(gp.unfollowed), "file"), map[bool]string{true: "was", false: "were"}[n == 1], strings.Join(named, "; "))
	if n > len(named) {
		s += "; …"
	}
	return s + "."
}

// dynamicContext reports whether an edge's context says the call is dispatched at run time by
// name (a pack's "dynamic", or "dynamic <language>").
func dynamicContext(ctx string) bool { return ctx == "dynamic" || strings.HasPrefix(ctx, "dynamic ") }

// countMarked counts the answer's marked sites (inferred or ambiguous) by place, a place with
// only dynamic calls under its context; sites in files no build compiles are not counted.
func (gp *gaps) countMarked(g *graph.Graph, sites []graph.Edge) {
	type place struct {
		file string
		span graph.Span
	}
	ctx := map[place]string{}
	for _, e := range sites {
		if !e.Grade.Marked() || g.NoBuild(e.File) {
			continue
		}
		pl := place{e.File, e.Span}
		gp.dynamicAccess = gp.dynamicAccess || dynamicContext(e.Context) && e.Rel != graph.RelCall
		c, seen := ctx[pl]
		switch {
		case !dynamicContext(e.Context):
			ctx[pl] = ""
		case !seen:
			ctx[pl] = e.Context
		case c != e.Context:
			ctx[pl] = ""
		}
	}
	for _, c := range ctx {
		if c == "" {
			gp.others++
			continue
		}
		if gp.dynamic == nil {
			gp.dynamic = map[string]int{}
		}
		gp.dynamic[c]++
	}
}

// dynamicLines say how many marked sites are uses bound at run time, by context.
func (gp *gaps) dynamicLines() []string {
	var out []string
	noun := "call"
	if gp.dynamicAccess {
		noun = "use"
	}
	for _, c := range slices.Sorted(maps.Keys(gp.dynamic)) {
		n := gp.dynamic[c]
		out = append(out, fmt.Sprintf("%s %s %s (resolved at run time), listed as inferred", count(n, noun), map[bool]string{true: "is", false: "are"}[n == 1], c))
	}
	return out
}

// addUnsearched counts every file of the tree the answer did not search that is no code
// ([graph.UnreadFile.Unsearched]: no extractor reads its kind, or it is over the size bound):
// each answer says how many, and why.
func (gp *gaps) addUnsearched(c *graph.Coverage, g *graph.Graph) {
	for _, u := range g.Unread() {
		if u.Unsearched {
			gp.unsearchedFile(c, u.Path, u.Reason)
		}
	}
}

func (gp *gaps) unsearchedFile(c *graph.Coverage, p, why string) {
	c.Unsearched++
	if gp.unsearched == nil {
		gp.unsearched = map[string][]string{}
	}
	gp.unsearched[why] = append(gp.unsearched[why], p)
}

// noBuildLine says how many of the files counted no build compiles, with a sample: read by a
// parser only, for good.
func (gp *gaps) noBuildLine(c graph.Coverage) string {
	if c.NoBuild == 0 {
		return ""
	}
	s := fmt.Sprintf("%s no build compiles (outside every member or every source folder of %s member, or left out by %s toolchain) %s read by a parser only: %s",
		count(c.NoBuild, "file"), map[bool]string{true: "its", false: "their"}[c.NoBuild == 1], map[bool]string{true: "its", false: "their"}[c.NoBuild == 1],
		map[bool]string{true: "was", false: "were"}[c.NoBuild == 1], strings.Join(gp.noBuild, ", "))
	if c.NoBuild > len(gp.noBuild) {
		s += ", …"
	}
	return s
}

// whyOutline is why an answer about uses did not search a file only the outline tier read.
const whyOutline = "read at the outline tier only, which records no references"

// whyAside is why an answer about uses did not count a source file that writes the name.
const whyAside = "it writes the name, but nothing a build compiles imports it"

// addOutlineUnsearched counts, for an answer about uses, the files only the outline tier read as
// not searched: that tier records declarations and anchors, never a use of a symbol.
func (gp *gaps) addOutlineUnsearched(c *graph.Coverage, g *graph.Graph) {
	for _, p := range outlineFilesOf(g) {
		gp.unsearchedFile(c, p, whyOutline)
	}
}

// outlineFile counts a file only the outline tier read among those an answer rests on.
func (gp *gaps) outlineFile(c *graph.Coverage, p string, partial bool) {
	c.Files++
	c.Outline++
	if partial {
		c.Partial++
		if len(gp.partial) < sample {
			gp.partial = append(gp.partial, p)
		}
	}
	if len(gp.outline) < sample {
		gp.outline = append(gp.outline, p)
	}
}

// outlineFilesOf is the files of g only the outline tier read, in path order, computed once per
// graph's contents.
func outlineFilesOf(g *graph.Graph) []string {
	return g.Memo(outlineFilesKey, func() any {
		var out []string
		g.FileSummaries(func(f graph.FileSummary) bool {
			if f.Tier == graph.Outline {
				out = append(out, strings.Clone(f.Path))
			}
			return true
		})
		slices.Sort(out)
		return pathList(out)
	}).(pathList)
}

// pathList is a memoized list of paths, which says what it holds (graph.HeapSizer).
type pathList []string

// HeapBytes is graph.HeapSizer.
func (l pathList) HeapBytes() int64 {
	n := int64(cap(l)) * 16
	for _, p := range l {
		n += int64(len(p))
	}
	return n
}

const outlineFilesKey = "query.outlineFiles"

// unsearchedLine says how many files the answer did not search and why: by reason, the
// commonest first, each with its files when there are at most two, else their commonest
// extensions (the base name when a file has none: Makefile, Dockerfile).
// unsearchedUnlessLast is [gaps.unsearchedLine] for a completeness line: "" when the answer ends
// with its searched line, which says it.
func (gp *gaps) unsearchedUnlessLast(c graph.Coverage) string {
	if gp.searchedLast {
		return ""
	}
	return gp.unsearchedLine(c)
}

func (gp *gaps) unsearchedLine(c graph.Coverage) string {
	if c.Unsearched == 0 {
		return ""
	}
	return fmt.Sprintf("%s %s not searched: %s", count(c.Unsearched, "file"),
		map[bool]string{true: "was", false: "were"}[c.Unsearched == 1], strings.Join(gp.unsearchedGroups(), ", "))
}

// unsearchedGroups are the files not searched by why, most first: "253 .md, 161 .json, … (why)",
// or the paths of a group of one or two.
func (gp *gaps) unsearchedGroups() []string {
	whys := slices.Collect(maps.Keys(gp.unsearched))
	slices.SortFunc(whys, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(gp.unsearched[b]), len(gp.unsearched[a])), strings.Compare(a, b))
	})
	var groups []string
	for _, why := range whys {
		files := gp.unsearched[why]
		if len(files) <= 2 {
			groups = append(groups, strings.Join(compact(files), ", ")+" ("+why+")")
			continue
		}
		kinds := map[string]int{}
		for _, f := range files {
			kinds[extOf(f)]++
		}
		groups = append(groups, byKind(kinds)+" ("+why+")")
	}
	return groups
}

const sample = 5

// extOf is a file's kind as an answer counts files: its extension, else its base name.
func extOf(p string) string {
	if e := path.Ext(p); e != "" {
		return e
	}
	return path.Base(p)
}

// searchedLine is the last line of an answer about uses: the files it searched by kind and how,
// and the kinds it did not, so "complete" says over what.
func (gp *gaps) searchedLine(c graph.Coverage) string {
	s := protocol.GraphSearchedLine + count(c.Files, "file") + " that could use it"
	if len(gp.exts) > 0 {
		s += " (" + byKind(gp.exts) + ")"
	}
	var not []string
	if len(gp.otherLangs) > 0 {
		not = append(not, byKind(gp.otherLangs)+" (other languages, whose code cannot name it)")
	}
	if c.Unsearched > 0 {
		not = append(not, gp.unsearchedGroups()...)
	}
	if len(not) > 0 {
		s += ". Not searched: " + strings.Join(not, "; ")
	}
	return s + "."
}

// byKind is file counts by kind, most first: "837 .go, 90 .vue, …".
func byKind(m map[string]int) string {
	kinds := slices.Collect(maps.Keys(m))
	slices.SortFunc(kinds, func(a, b string) int { return cmp.Or(cmp.Compare(m[b], m[a]), strings.Compare(a, b)) })
	var parts []string
	for i, e := range kinds {
		if i == 4 {
			parts = append(parts, "…")
			break
		}
		parts = append(parts, fmt.Sprintf("%d %s", m[e], e))
	}
	return strings.Join(parts, ", ")
}
func (gp *gaps) count(c *graph.Coverage, g *graph.Graph, p string, tier graph.Tier, partial bool) {
	path := p
	c.Files++
	if gp.exts == nil {
		gp.exts = map[string]int{}
	}
	gp.exts[extOf(p)]++
	if g.NoBuild(path) {
		// No build compiles it: its parser's facts are final, and a parse that stopped early in a
		// file no compiler reads (a fixture of broken source) is no gap either.
		c.NoBuild++
		if len(gp.noBuild) < sample {
			gp.noBuild = append(gp.noBuild, path)
		}
		return
	}
	if tier != graph.Exact {
		c.Syntactic++
		if len(gp.syntactic) < sample {
			gp.syntactic = append(gp.syntactic, path)
		}
	}
	if partial {
		c.Partial++
		if len(gp.partial) < sample {
			gp.partial = append(gp.partial, path)
		}
	}
}

// addUnread counts the files the walk skipped that could hold a use: every one when exts is nil,
// else those with one of exts as their extension or that say they can use a symbol of one of
// schemes, and every directory the walk did not look inside (any file may be there).
func (gp *gaps) addUnread(c *graph.Coverage, g *graph.Graph, exts map[string]bool, schemes []string) {
	for _, u := range g.Unread() {
		if u.Unsearched {
			continue
		}
		if exts != nil && !strings.HasSuffix(u.Path, "/") && !exts[path.Ext(u.Path)] &&
			!slices.ContainsFunc(u.Schemes, func(s string) bool { return slices.Contains(schemes, s) }) {
			continue
		}
		c.Files++
		c.Unread++
		if len(gp.unread) < sample {
			gp.unread = append(gp.unread, u)
		}
	}
}

// codeCoverage is the coverage of every code file in g that could hold a use of a symbol of one
// of schemes (every code file when schemes is empty): a file whose declarations are all of other
// schemes is another language's and cannot name the symbol; a file that names no symbol at all
// (a config script of one default export) counts when it shares an extension with a file of one
// of schemes (a Go file that names nothing counts for a Go symbol; a vite.config.ts does not: no
// checker of TypeScript could find a Go use in it, and its anchors are read whatever its tier).
// Files the walk skipped count as unread: all of them with no schemes, else those sharing an
// extension with a file counted.
func codeCoverage(g *graph.Graph, schemes ...string) (graph.Coverage, gaps) {
	return scopedCoverage(g, nil, schemes...)
}

// scopedCoverage is codeCoverage for uses of targets: besides another language's files, it
// leaves out the type-checked files of a package that cannot use them. A package (a symbol's
// scheme, manager and package name: a Go module, a Maven artifact) can use a target's package
// when it is that package or when one of its type-checked files refers to a symbol of it. So a
// nested module that does not compile and does not depend on the target's (a Go module that
// imports nothing of it) does not make an answer about the target incomplete.
func scopedCoverage(g *graph.Graph, targets []graph.Node, schemes ...string) (graph.Coverage, gaps) {
	var c graph.Coverage
	var gp gaps
	if len(schemes) == 0 {
		g.IDPrefix("file:", func(n graph.Node) bool {
			if n.Kind == FileKindCode {
				gp.count(&c, g, n.File, n.Tier, n.Partial)
			}
			return true
		})
		gp.addUnread(&c, g, nil, nil)
		gp.addUnsearched(&c, g)
		return c, gp
	}
	files := codeFilesOf(g)
	want := map[string]bool{}
	for _, n := range targets {
		if n.Type == graph.SymbolNode {
			if id := packageOf(n.ID); id != "" {
				want[id] = true
			}
		}
	}
	var sees map[string]bool // packages that can use a target's
	if len(want) > 0 {
		sees = map[string]bool{}
		for id := range want {
			sees[id] = true
		}
		for _, f := range files {
			if f.tier == graph.Exact && slices.ContainsFunc(f.uses, func(u string) bool { return want[u] }) {
				for _, o := range f.own {
					sees[o] = true
				}
			}
		}
	}
	// The extensions of the files that name a symbol of schemes: a file naming none counts when
	// it has one of them.
	langs := map[string]bool{}
	for _, f := range files {
		if slices.ContainsFunc(f.schemes, func(s string) bool { return slices.Contains(schemes, s) }) {
			langs[path.Ext(f.path)] = true
		}
	}
	exts := map[string]bool{}
	for _, f := range files {
		if len(f.schemes) > 0 && !slices.ContainsFunc(f.schemes, func(s string) bool { return slices.Contains(schemes, s) }) {
			if gp.otherLangs == nil {
				gp.otherLangs = map[string]int{}
			}
			gp.otherLangs[extOf(f.path)]++
			continue
		}
		if len(f.schemes) == 0 && !langs[path.Ext(f.path)] {
			continue
		}
		if sees != nil && f.tier == graph.Exact && len(f.own) > 0 && !slices.ContainsFunc(f.own, func(o string) bool { return sees[o] }) {
			continue
		}
		gp.count(&c, g, f.path, f.tier, f.partial)
		exts[path.Ext(f.path)] = true
	}
	gp.addUnread(&c, g, exts, schemes)
	gp.addUnsearched(&c, g)
	return c, gp
}

// packageOf is a symbol id's package (graph.PackageOf).
func packageOf(id string) string { return graph.PackageOf(id) }

// CodeCoverage is the coverage of every code file in g, the files the walk skipped included, and
// the sentence that says whether an answer over edges graded t is complete ("Complete: …" or "Not
// complete: …"); what ends "every file that could …" ("use it").
func CodeCoverage(g *graph.Graph, t graph.Tally, what string) (graph.Coverage, string) {
	c, gp := codeCoverage(g)
	return c, completeness(t, c, gp, what)
}

// Warm computes what the first usages question on g would otherwise compute (every code file's
// schemes, from the file summaries g was built with), so a service can do it as soon as it has a
// new graph, and
// reports whether it computed it: false when it was already computed for g's contents (a mapped
// file standing in for a warmed graph shares its memo, graph.Graph.StandIn).
func Warm(g *graph.Graph) bool {
	computed := false
	g.Memo(codeFilesKey, func() any { computed = true; return codeFiles(scanCodeFiles(g)) })
	return computed
}

// Unchecked is g's code files that lack the exact facts a type checker here gives their language,
// in id order: one that names a symbol of a language some exact file names a symbol of, or, naming
// none, has such a file's extension, as an answer about those symbols counts them
// ([graph.Coverage.Syntactic]); and one silent reports, of a member whose checker gave no file any
// facts. Files no build compiles are not among them, nor are those of a language no checker here
// reads (a source fixture of another language): what their parser read is all there is to have.
func Unchecked(g *graph.Graph, silent func(path string) bool) []string {
	files := codeFilesOf(g)
	langs, exts := map[string]bool{}, map[string]bool{}
	for _, f := range files {
		if f.tier != graph.Exact {
			continue
		}
		for _, s := range f.schemes {
			langs[s] = true
		}
		exts[path.Ext(f.path)] = true
	}
	delete(langs, "local") // no language's: any file may have these two
	delete(langs, outline.Scheme)
	var out []string
	for _, f := range files {
		if f.tier == graph.Exact || g.NoBuild(f.path) {
			continue
		}
		if silent(f.path) || slices.ContainsFunc(f.schemes, func(s string) bool { return langs[s] }) ||
			exts[path.Ext(f.path)] && !slices.ContainsFunc(f.schemes, func(s string) bool { return s != "local" && s != outline.Scheme }) {
			out = append(out, f.path)
		}
	}
	return out
}

// codeFile is a code file node with its schemes, the packages of its declarations (own) and of
// the symbols it refers to (uses; packageOf).
type codeFile struct {
	path      string
	tier      graph.Tier
	partial   bool
	schemes   []string
	own, uses []string
}

// codeFilesOf is every code file of g with its schemes, in id order, computed once per graph's
// contents from the file summaries the graph was built with (graph.Graph.FileSummaries: some
// words a file, not the files' edges).
func codeFilesOf(g *graph.Graph) []codeFile {
	return g.Memo(codeFilesKey, func() any { return codeFiles(scanCodeFiles(g)) }).(codeFiles)
}

// codeFiles is the memoized list of code files, which says what it holds (graph.HeapSizer): the
// records and their paths; the schemes and packages are one copy each for the whole list, counted
// by their slices only.
type codeFiles []codeFile

// HeapBytes is graph.HeapSizer.
func (l codeFiles) HeapBytes() int64 {
	n := int64(cap(l)) * int64(unsafe.Sizeof(codeFile{}))
	for _, f := range l {
		n += int64(len(f.path)) + int64(cap(f.schemes)+cap(f.own)+cap(f.uses))*16
	}
	return n
}

const codeFilesKey = "query.codeFiles"

// scanCodeFiles is codeFilesOf computed. Its strings are copies: the memo outlives g when a
// mapped file stands in for it. A file's schemes are those of the symbols it declares, else of
// those it refers to (none when it names no symbol at all).
func scanCodeFiles(g *graph.Graph) []codeFile {
	var out []codeFile
	names := map[string]string{} // one copy of each scheme and package
	clone := func(list []string) []string {
		if len(list) == 0 {
			return nil
		}
		c := make([]string, len(list))
		for i, s := range list {
			k, ok := names[s]
			if !ok {
				k = strings.Clone(s)
				names[k] = k
			}
			c[i] = k
		}
		return c
	}
	g.FileSummaries(func(f graph.FileSummary) bool {
		if f.Kind != FileKindCode {
			return true
		}
		cf := codeFile{path: strings.Clone(f.Path), tier: f.Tier, partial: f.Partial}
		cf.schemes = clone(f.Names[graph.DeclScheme])
		if len(cf.schemes) == 0 {
			cf.schemes = clone(f.Names[graph.RefScheme])
		}
		cf.own, cf.uses = clone(f.Names[graph.OwnPackage]), clone(f.Names[graph.UsedPackage])
		out = append(out, cf)
		return true
	})
	return out
}

// schemesOf are the symbol schemes of nodes (none for anchors and files).
func schemesOf(ns []graph.Node) []string {
	var out []string
	for _, n := range ns {
		if n.Type != graph.SymbolNode {
			continue
		}
		if sc, _, ok := strings.Cut(n.ID, " "); ok && !slices.Contains(out, sc) {
			out = append(out, sc)
		}
	}
	return out
}

// coverageOf is the coverage of the code files among paths, and of the files
// among them only the outline tier read (counted as [graph.Coverage.Outline]).
// Other files (configuration a syntactic scanner reads) have no type checker:
// their facts are read from definition syntax, declared at best, and do not
// count against coverage. A path the walk skipped counts as unread.
func coverageOf(g *graph.Graph, paths []string) (graph.Coverage, gaps) {
	var c graph.Coverage
	var gp gaps
	paths = compact(paths)
	for _, p := range paths {
		n, ok := g.Node(graph.FileID(p))
		switch {
		case !ok:
		case n.Kind == FileKindCode:
			gp.count(&c, g, p, n.Tier, n.Partial)
		case n.Tier == graph.Outline:
			gp.outlineFile(&c, p, n.Partial)
		}
	}
	for _, u := range g.Unread() {
		if _, ok := slices.BinarySearch(paths, u.Path); ok && !u.Unsearched {
			c.Files++
			c.Unread++
			gp.unread = append(gp.unread, u)
		}
	}
	return c, gp
}

// notRead is why the graph holds no facts for the file at p, a file of the tree the walk left
// unread, counting it in c: "" when the graph knows no such file.
func notRead(g *graph.Graph, p string, c *graph.Coverage, gp *gaps) string {
	u, ok := g.UnreadOf(p)
	if !ok {
		return ""
	}
	if u.Unsearched {
		gp.unsearchedFile(c, u.Path, u.Reason)
		return u.Reason
	}
	c.Files++
	c.Unread++
	gp.unread = append(gp.unread, u)
	return u.Reason
}

// notReadText says a file's facts of a kind (declarations, anchors) are unknown because the
// graph did not read it.
func notReadText(p, why, what string) string {
	return fmt.Sprintf("Not complete: %s was not read by the graph (%s), so its %s are unknown; read the file itself.", p, why, what)
}

func compact(s []string) []string {
	s = slices.Clone(s)
	slices.Sort(s)
	return slices.Compact(s)
}

// completeness is the answer's second line.
func completeness(t graph.Tally, c graph.Coverage, gp gaps, what string) string {
	if t.CompleteOver(c) && !gp.doubted() {
		s := protocol.GraphCompleteLine + "a type checker read every file a build compiles that could " + what + ", and every edge counted is bound or declared."
		if c.NoBuild == 0 {
			s = protocol.GraphCompleteLine + "a type checker read every file that could " + what + ", and every edge counted is bound or declared."
		}
		for _, l := range []string{gp.noBuildLine(c), gp.unsearchedUnlessLast(c)} {
			if l != "" {
				s += " " + strings.ToUpper(l[:1]) + l[1:] + "."
			}
		}
		return s
	}
	var why []string
	if n := len(gp.elsewhere); n > 0 {
		why = append(why, fmt.Sprintf("%s in files whose code jk does not read %s it and may use it: %s", count(n, "line"),
			map[bool]string{true: "names", false: "name"}[n == 1], Places(gp.elsewhere)))
	}
	if gp.anchors {
		why = append(why, "anchors match by literal name; scripts and computed names are not searched")
	}
	if n := len(gp.hidden); n > 0 {
		why = append(why, fmt.Sprintf("the compiler may leave no trace of a use of %s in what it writes (it copies the code into the caller, or the source spells no name): search the sources too",
			strings.Join(gp.hidden[:min(n, sample)], ", ")))
	}
	why = append(why, gp.unlistedLines()...)
	if n := len(gp.alike); n > 0 {
		var at []string
		for _, a := range gp.alike[:min(n, sample)] {
			at = append(at, location(a))
		}
		if n > sample {
			at = append(at, "…")
		}
		why = append(why, fmt.Sprintf("%s of the same name on %s that may be passed as its type, which no check binds to it: %s",
			count(n, "member"), map[bool]string{true: "a value", false: "values"}[n == 1], strings.Join(at, ", ")))
	}
	if n := len(gp.shapes); n > 0 {
		var at []string
		for _, s := range gp.shapes {
			at = append(at, s.Label()+" "+location(s))
		}
		why = append(why, fmt.Sprintf("a value of its type has every member %s asks for and may be passed as one, so a use of that one may be a use of it: %s",
			map[bool]string{true: "another type", false: "each of " + strconv.Itoa(n) + " other types"}[n == 1], someOf(at)))
	}
	why = append(why, gp.unseen...)
	if n := len(gp.outside); n > 0 {
		why = append(why, fmt.Sprintf("it implements or overrides %s, declared outside the workspace: code there may call it through %s, which no file here shows",
			OutsideLabels(gp.outside), map[bool]string{true: "that", false: "those"}[n == 1]))
	}
	if c.Unread > 0 {
		s := fmt.Sprintf("%s that could %s %s not read at all", count(c.Unread, "file"), what, map[bool]string{true: "was", false: "were"}[c.Unread == 1])
		if len(gp.unread) > 0 {
			var parts []string
			for _, u := range gp.unread {
				parts = append(parts, u.Path+" ("+u.Reason+")")
			}
			s += ": " + strings.Join(parts, ", ")
			if c.Unread > len(gp.unread) {
				s += ", …"
			}
		}
		why = append(why, s)
	}
	if c.Syntactic > 0 {
		s := fmt.Sprintf("%d of %d files have only syntactic facts (no type checker read them), so a use there may be missed or matched by name", c.Syntactic, c.Files)
		if len(gp.syntactic) > 0 {
			s += ": " + strings.Join(gp.syntactic, ", ")
			if c.Syntactic > len(gp.syntactic) {
				s += ", …"
			}
		}
		why = append(why, s)
		if gp.dispatch {
			why = append(why, "interface calls need type-checked facts")
		}
	}
	if c.Outline > 0 {
		s := fmt.Sprintf("%d of %d files %s only outline facts (declarations and structure with line ranges, read by a file format's scanner, no references)",
			c.Outline, c.Files, map[bool]string{true: "has", false: "have"}[c.Outline == 1])
		if len(gp.outline) > 0 && c.Outline < c.Files {
			s += ": " + strings.Join(gp.outline, ", ")
			if c.Outline > len(gp.outline) {
				s += ", …"
			}
		}
		why = append(why, s)
	}
	if c.Partial > 0 {
		s := fmt.Sprintf("%s %s not read whole (a parse stopped early, a statement was not followed, or the type checker reported problems there)", count(c.Partial, "file"), map[bool]string{true: "was", false: "were"}[c.Partial == 1])
		if len(gp.partial) > 0 {
			s += ": " + strings.Join(gp.partial, ", ")
			if c.Partial > len(gp.partial) {
				s += ", …"
			}
		}
		why = append(why, s)
	}
	if !t.Grounded() {
		why = append(why, gp.dynamicLines()...)
		if len(gp.dynamic) == 0 || gp.others > 0 {
			why = append(why, "lines marked (inferred) or (ambiguous) were matched by name")
		}
	}
	if l := gp.noBuildLine(c); l != "" {
		why = append(why, l)
	}
	if l := gp.unsearchedUnlessLast(c); l != "" {
		why = append(why, l)
	}
	return "Not complete: " + strings.Join(why, "; ") + "."
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func count(n int, noun string) string { return fmt.Sprintf("%d %s%s", n, noun, plural(n)) }

// OutsideLabels names the declarations outside the workspace that ids are, shortest name first
// (the more general), at most three and a count of the rest.
func OutsideLabels(ids []string) string {
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = OutsideLabel(id)
	}
	return firstThree(names)
}

// DeclaredLabels is [OutsideLabels] for declarations of which g's workspace has some, those by
// their short names.
func DeclaredLabels(g *graph.Graph, ids []string) string {
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = OutsideLabel(id)
		if n, ok := g.Node(id); ok && n.Declared() {
			names[i] = n.Label()
		}
	}
	return firstThree(names)
}

func firstThree(names []string) string {
	slices.SortFunc(names, func(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b)) })
	names = slices.Compact(names)
	if len(names) > 3 {
		return strings.Join(names[:3], ", ") + fmt.Sprintf(" and %d more", len(names)-3)
	}
	if len(names) == 1 {
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// OutsideLabel is a symbol outside the workspace by its namespace and its display
// ("encoding/json.Marshaler.MarshalJSON()"), else id as it is.
func OutsideLabel(id string) string {
	s, err := graph.ParseSymbol(id)
	if err != nil || s.Local != "" {
		return id
	}
	var ns []string
	i := 0
	for i < len(s.Descriptors) && s.Descriptors[i].Kind == graph.Namespace {
		ns = append(ns, s.Descriptors[i].Name)
		i++
	}
	if i == len(s.Descriptors) {
		return strings.Join(ns, ".")
	}
	rest := graph.Symbol{Scheme: s.Scheme, Descriptors: s.Descriptors[i:]}.Display()
	if len(ns) == 0 {
		return rest
	}
	return strings.Join(ns, ".") + "." + rest
}

// mark is the grade mark an answer prints after a lead.
func mark(g graph.Grade) string {
	switch g {
	case graph.Inferred:
		return " (inferred)"
	case graph.Ambiguous:
		return " (ambiguous)"
	}
	return ""
}

func weaker(a, b graph.Grade) graph.Grade {
	if a == 0 {
		return b
	}
	if b.Stronger(a) {
		return a
	}
	return b
}

// location is "path:line" for a node (a declaration's name, a file).
func location(n graph.Node) string {
	if n.File == "" {
		return library(n)
	}
	if n.Type == graph.FileNode || n.Span.Line() == 0 {
		return n.File
	}
	return n.File + ":" + strconv.Itoa(n.Span.Line())
}

// library is where a symbol no workspace file declares comes from, as its id's package fields
// name it ("maven org.jspecify:jspecify 1.0.0", "jdk java.base"); "" when they name nothing.
func library(n graph.Node) string {
	s, err := graph.ParseSymbol(n.ID)
	if err != nil || s.IsLocal() || s.Manager == "" && s.Package == "" {
		return ""
	}
	return strings.TrimSpace(strings.Join([]string{s.Manager, s.Package, s.Version}, " "))
}

// extentRange is "path:from-to" (or "path:from") for a declaration.
func extentRange(n graph.Node) string {
	from, to := n.Span.Line(), n.Extent.End.Line
	if n.Extent.Known() {
		from = min(from, n.Extent.Line())
		if from == 0 {
			from = n.Extent.Line()
		}
	}
	if from == 0 {
		return n.File
	}
	if to > from {
		return fmt.Sprintf("%s:%d-%d", n.File, from, to)
	}
	return fmt.Sprintf("%s:%d", n.File, from)
}

// IsLocal reports whether id is a local symbol's node (a variable or parameter inside a body).
func IsLocal(id string) bool { return isLocal(id) }

func isLocal(id string) bool {
	_, _, ok := graph.ParseLocalNodeID(id)
	return ok
}

// Resolve is the nodes a question names: a node id as is (a symbol, a
// "file:" path, an anchor), or a name — "member", "Owner.member",
// "Owner#member", a qualified name — matched against declarations' display
// labels and qualified names; overloads all match. Local symbols match only
// by id. Closest is a few names near it when nothing matches.
//
// An address written with a name imports give a module that is another's ([graph.RelAlias]) is the
// one's.
func Resolve(g *graph.Graph, q string) (nodes, closest []graph.Node) {
	q = strings.TrimSpace(q)
	if nodes, closest = resolve(g, q); len(nodes) == 0 {
		if as := unaliased(g, q); as != "" {
			if ns, _ := resolve(g, as); len(ns) > 0 {
				return ns, nil
			}
		}
	}
	return nodes, closest
}

// unaliased is q with the name an import gives a module, which it starts with, as the module's own;
// "" when it starts with none.
func unaliased(g *graph.Graph, q string) string {
	want := strings.ReplaceAll(q, "#", ".")
	for i := len(want); i > 0; i = strings.LastIndexByte(want[:i], '.') {
		ns, _ := g.Find(want[:i], 0)
		for _, n := range ns {
			for _, e := range g.Incoming(n.ID, graph.RelAlias) {
				if s, err := graph.ParseSymbol(e.Context); err == nil && s.Qualified() != want[:i] {
					return s.Qualified() + want[i:]
				}
			}
		}
	}
	return ""
}

func resolve(g *graph.Graph, q string) (nodes, closest []graph.Node) {
	if n, ok := g.Node(q); ok {
		return []graph.Node{n}, nil
	}
	want, sig, hasSig := splitSignature(strings.ReplaceAll(q, "#", "."))
	leaf := want
	owner := ""
	if i := strings.LastIndexByte(want, '.'); i >= 0 {
		leaf, owner = want[i+1:], want[:i]
	}
	// "Type.Type(…)" names Type's constructors, as Java and C# spell them.
	// A member may have its type's name all the same (Render.Render of an interface).
	cands, _ := g.Find(leaf, 0)
	twin := ""
	named := func(label, qual, want string) bool {
		return label == want || qual == want || strings.HasSuffix(qual, "."+want) || strings.HasSuffix(qual, "/"+want)
	}
	if o := owner[strings.LastIndexByte(owner, '.')+1:]; o != "" && o == leaf {
		// A constructor is declared under its class's name, its id's member is "<init>".
		want, twin = owner+".<init>", want
		more, _ := g.Find("<init>", 0)
		cands = append(cands, more...)
	}
	modules := map[string]string{} // moduleNamed's names, by the module's id
	var overloads []graph.Node
	for _, n := range cands {
		if n.Type != graph.SymbolNode || isLocal(n.ID) || !n.Declared() {
			continue
		}
		label := n.Label()
		if i := strings.IndexByte(label, '('); i >= 0 {
			label = label[:i]
		}
		qual := ""
		s, err := graph.ParseSymbol(n.ID)
		if err == nil {
			qual = s.Qualified()
		}
		spoken := ""
		if err == nil && owner != "" {
			spoken = moduleNamed(g, s, modules)
		}
		if named(label, qual, want) || twin != "" && named(label, qual, twin) || spoken != "" && (spoken == want || spoken == twin) || n.Name == want && leaf == want {
			if hasSig {
				overloads = append(overloads, n)
				if err != nil || len(s.Descriptors) == 0 || !signatureMatches(s.Descriptors[len(s.Descriptors)-1].Disambiguator, sig) {
					continue
				}
			}
			nodes = append(nodes, n)
		}
	}
	if len(nodes) == 0 && !hasSig && (owner != "" || strings.Contains(q, ".")) {
		// No declaration in the workspace: a library symbol the exact tier names (a node without a
		// declaration), matched by its qualified name or Owner.member.
		for _, n := range cands {
			if n.Type != graph.SymbolNode || isLocal(n.ID) || n.Declared() {
				continue
			}
			s, err := graph.ParseSymbol(n.ID)
			if err != nil {
				continue
			}
			label := n.Label()
			if i := strings.IndexByte(label, '('); i >= 0 {
				label = label[:i]
			}
			if qual := s.Qualified(); named(label, qual, want) || twin != "" && named(label, qual, twin) {
				nodes = append(nodes, n)
			}
		}
	}
	if hasSig && len(nodes) == 0 && len(overloads) > 0 {
		// A signature no overload has: the overloads there are, as the closest names.
		slices.SortFunc(overloads, func(a, b graph.Node) int { return strings.Compare(a.ID, b.ID) })
		return nil, overloads[:min(len(overloads), 8)]
	}
	if len(nodes) == 0 && owner == "" && !hasSig {
		// A module's default export answers to its file's name, as its importers call it (a
		// single-file component PipelineStepList.vue is PipelineStepList where it is used).
		defs, _ := g.Find("default", 0)
		for _, n := range defs {
			base := path.Base(n.File)
			if n.Type == graph.SymbolNode && n.Declared() && !isLocal(n.ID) && n.Parent == "" &&
				strings.EqualFold(strings.TrimSuffix(base, path.Ext(base)), want) {
				nodes = append(nodes, n)
			}
		}
	}
	if len(nodes) == 0 && !hasSig && strings.Contains(q, "/") {
		// A module by its whole path, as an import writes it: its declaration has the name alone.
		for n := range g.Nodes {
			if n.Kind != graph.KindModule || !n.Declared() || isLocal(n.ID) {
				continue
			}
			if s, err := graph.ParseSymbol(n.ID); err == nil && s.Qualified() == q {
				nodes = append(nodes, n)
			}
		}
	}
	if calls := func(n graph.Node) bool {
		return n.Kind == graph.KindMethod || n.Kind == graph.KindFunction || n.Kind == graph.KindConstructor
	}; strings.HasSuffix(q, "()") && slices.ContainsFunc(nodes, calls) {
		nodes = slices.DeleteFunc(nodes, func(n graph.Node) bool { return !calls(n) }) // size(), not the field size
	}
	slices.SortFunc(nodes, func(a, b graph.Node) int { return strings.Compare(a.ID, b.ID) })
	if len(nodes) == 0 && leaf != "" {
		near, _ := g.Prefix(leaf[:min(3, len(leaf))], 40)
		for _, n := range near {
			if n.Declared() && n.Type == graph.SymbolNode && !isLocal(n.ID) && len(closest) < 5 {
				closest = append(closest, n)
			}
		}
	}
	return nodes, closest
}

// moduleNamed is the qualified name of s, a declaration, by the name its module declares for itself where
// its path ends in another ("lib.Foo" of the module "example.com/lib/v2", whose source says lib): what
// code that uses it writes. "" where the module declares none. names holds the names found.
func moduleNamed(g *graph.Graph, s graph.Symbol, names map[string]string) string {
	k := 0
	for k < len(s.Descriptors) && s.Descriptors[k].Kind == graph.Namespace {
		k++
	}
	if s.Local != "" || k == 0 || k == len(s.Descriptors) {
		return ""
	}
	m, member := s, s
	m.Descriptors, member.Descriptors = s.Descriptors[:k], s.Descriptors[k:]
	id := m.String()
	name, seen := names[id]
	if !seen {
		if n, ok := g.Node(id); ok && n.Declared() && n.Kind == graph.KindModule {
			name = n.Name
		}
		names[id] = name
	}
	if name == "" {
		return ""
	}
	return name + "." + member.Qualified()
}

// splitSignature splits "Owner.m(int, String)" into "Owner.m" and "int,String"; has reports
// whether q gave parameter types. "m()" names every overload of m, as a bare "m" does.
func splitSignature(q string) (name, sig string, has bool) {
	i := strings.IndexByte(q, '(')
	if i < 0 || !strings.HasSuffix(q, ")") {
		return q, "", false
	}
	sig = strings.Join(strings.Fields(q[i+1:len(q)-1]), "")
	return q[:i], sig, sig != ""
}

// signatureMatches reports whether a method's disambiguator fits the parameter list a question
// gave: the same disambiguator, or the same parameter types one by one, each written in full or
// by its last names ("String" fits "java.lang.String", "Map.Entry" fits "java.util.Map.Entry").
// A source-order disambiguator ("+1", the syntactic tier's) never fits a type list.
func signatureMatches(dis, sig string) bool {
	if dis == sig {
		return true
	}
	if dis == "" || strings.HasPrefix(dis, "+") {
		return false
	}
	have, want := strings.Split(dis, ","), strings.Split(sig, ",")
	if len(have) != len(want) {
		return false
	}
	for i := range have {
		h, w := have[i], want[i]
		if h != w && !strings.HasSuffix(h, "."+w) && !strings.HasSuffix(w, "."+h) {
			return false
		}
	}
	return true
}

func notFound(q string, closest []graph.Node) string {
	var b strings.Builder
	fmt.Fprintf(&b, "No node matching '%s' found.", q)
	if len(closest) > 0 {
		b.WriteString("\nClosest names:")
		for _, n := range closest {
			fmt.Fprintf(&b, "\n  %s  %s", n.Label(), location(n))
		}
	}
	return b.String()
}

func budgetOr(b int) int {
	if b <= 0 {
		return DefaultBudget
	}
	return b
}

// Usage is the uses of one target by one holder in one file.
type Usage struct {
	Holder graph.Node // the declaration (or file) the uses are in
	Target graph.Node
	File   string
	Lines  []int
	Grade  graph.Grade // the weakest grade among them
	Rel    string      // the relation, when every use has the same one
	// Through is set on a use of an interface (or supertype) method that a target implements
	// (overrides): a call there may dispatch to the target.
	Through bool
	// hows are the contexts of the uses, each once ("" for one that writes the name).
	hows []string
}

// UsagesResult is the answer to "who uses this?".
type UsagesResult struct {
	Query string
	// Form is how the text says the call that gives what a cut left out.
	Form    callform.Form
	Targets []graph.Node
	// Through are the interface or supertype methods the targets implement (one level of
	// overrides edges): their uses are calls that may dispatch to a target.
	Through []graph.Node
	Sites   []graph.Edge // every use, by file and span; uses of Through included
	Rows    []Usage      // direct grounded rows, direct leads, then rows through an interface
	Tally   graph.Tally
	// Verified counts the sites (places in files) where some edge to a target is bound or
	// declared; Unverified those matched by name only (inferred or ambiguous), which may be uses
	// of another declaration of the name.
	Verified, Unverified int
	Coverage             graph.Coverage
	Complete             bool
	Closest              []graph.Node
	gaps                 gaps
	// Wire are the JSON properties the targets are on the wire (json:<Type>.<name>, a tagged
	// field's), and Mirrors the declarations of the same property in other types, matched by that
	// name: the fields that define the same anchor and the properties of that name of a type of a
	// like name (another language's type of the same message, a client's). MirrorRows are their
	// uses, as Rows.
	Wire       []graph.Node
	Mirrors    []graph.Node
	MirrorRows []Usage
	// unseen are the ways the targets, which something uses, may be used that no use shows
	// ([Unseen]): no site is missing for them, and the text says them.
	unseen []string
	// entered says the runtime or a test runner calls a target.
	entered bool
	// hist is, for an anchor in files that apply in turn (migrations), what their order leaves.
	hist *anchorHist
	// read is, for an anchor nothing uses, what the graph read.
	read searched
	// implementations are the declarations that override a target, as "Label file:line", by
	// file.
	implementations []string
	// satisfies are the workspace's declarations a target implements or overrides that nothing
	// calls, as "Label file:line" (the calls of the others are among Sites): a target gone no longer
	// satisfies one, which is no compile error where a value's type is asked for it at run time.
	satisfies []string
	// Strings are, for types no code uses, the strings of the code that name one (textuse.Usages
	// finds them: a query reads no file); MoreStrings says there were more than it lists.
	Strings     []StringUse
	MoreStrings bool
	// Elsewhere are the places that write a target's name in code no extractor reads: each may be a
	// use, and the answer is not complete.
	Elsewhere []graph.Place
}

// StringUse is a place in a string literal that names a declaration: reflection, configuration or
// a message, which nothing checks.
type StringUse struct {
	Target, File string
	Span         graph.Span
}

// anchorHist is an anchor's history as an answer shows it ([graph.Graph.AnchorHistory]).
type anchorHist struct {
	gone bool
	// past are the definitions and uses before the drop that ended it in their series (history,
	// not places to change), as "file:line".
	past map[string]bool
	// ends are the drops that ended it, as "file:line", and now the names put in its place.
	ends, now []string
}

// Usages is every use of the symbol or anchor q names (every declaration of that name when q is
// a bare name): every edge arriving at it but containment, and every use of an interface or
// supertype method it implements (calls that may dispatch to it).
func Usages(g *graph.Graph, q string) UsagesResult {
	r := UsagesResult{Query: q}
	annotation := strings.HasPrefix(strings.TrimSpace(q), "@")
	if annotation {
		r.Targets, r.Closest = Resolve(g, strings.TrimPrefix(strings.TrimSpace(q), "@"))
	} else {
		r.Targets, r.Closest = Resolve(g, q)
	}
	isTarget := map[string]bool{}
	impl := map[string]bool{}
	for _, t := range r.Targets {
		isTarget[t.ID] = true
		for _, u := range g.Occurrences(t.ID) {
			// A method that overrides the target is an implementation, not a use (find
			// implements= and the through rows answer for those); the answer names it with the
			// declarations.
			if u.Rel != graph.RelOverrides {
				r.Sites = append(r.Sites, u)
			} else if n, ok := g.Node(u.From); ok && !impl[n.ID] {
				impl[n.ID] = true
				r.implementations = append(r.implementations, n.Label()+" "+location(n))
			}
		}
	}
	slices.SortFunc(r.implementations, func(a, b string) int {
		return strings.Compare(a[strings.LastIndexByte(a, ' ')+1:], b[strings.LastIndexByte(b, ' ')+1:])
	})
	via := map[string]bool{}
	var outside []string
	// Up every level: an override of an override runs for a call through the first.
	up := make([]string, len(r.Targets))
	for i, t := range r.Targets {
		up[i] = t.ID
	}
	for i := 0; i < len(up); i++ {
		for _, e := range g.Outgoing(up[i], graph.RelOverrides) {
			if isTarget[e.To] || via[e.To] {
				continue
			}
			if n, ok := g.Node(e.To); ok {
				via[e.To] = true
				up = append(up, e.To)
				r.Through = append(r.Through, n)
				called := len(r.Sites)
				for _, u := range g.Occurrences(e.To) {
					// Another type implementing the same method is not a use.
					if u.Rel != graph.RelOverrides && u.Rel != graph.RelImplements {
						r.Sites = append(r.Sites, u)
					}
				}
				if !n.Declared() {
					outside = append(outside, n.ID)
				} else if called == len(r.Sites) {
					r.satisfies = append(r.satisfies, n.Label()+" "+location(n))
				}
			}
		}
	}
	if annotation {
		r.Sites = annotationSites(r.Sites)
	}
	slices.SortFunc(r.Sites, func(a, b graph.Edge) int {
		return cmp.Or(strings.Compare(a.File, b.File), cmp.Compare(a.Span.Line(), b.Span.Line()), strings.Compare(a.From, b.From))
	})
	type key struct {
		from, to, file string
		lead           bool
		// def is the relation when it defines or drops the target: a file that defines an
		// anchor and uses it too (a table and a foreign key to it) is two rows.
		def string
	}
	at := map[key]int{}
	type place struct {
		file string
		span graph.Span
	}
	verified := map[place]bool{}
	for _, e := range r.Sites {
		pl := place{e.File, e.Span}
		verified[pl] = verified[pl] || !e.Grade.Marked()
	}
	for _, v := range verified {
		if v {
			r.Verified++
		} else {
			r.Unverified++
		}
	}
	for _, e := range r.Sites {
		if !g.NoBuild(e.File) {
			// A site in a file no build compiles is shown, but no compiled code uses the symbol
			// there: matched by name, it does not keep the answer from being complete.
			r.Tally.Add(e.Grade)
		}
		k := key{e.From, e.To, e.File, e.Grade.Marked(), ""}
		if e.Rel == graph.RelDefines || e.Rel == graph.RelDrops {
			k.def = e.Rel
		}
		i, ok := at[k]
		if !ok {
			holder, _ := g.Node(e.From)
			target, _ := g.Node(e.To)
			i = len(r.Rows)
			at[k] = i
			r.Rows = append(r.Rows, Usage{Holder: holder, Target: target, File: e.File, Rel: e.Rel, Through: via[e.To]})
		}
		u := &r.Rows[i]
		if l := e.Span.Line(); l > 0 && !slices.Contains(u.Lines, l) {
			u.Lines = append(u.Lines, l)
		}
		u.Grade = weaker(u.Grade, e.Grade)
		if u.Rel != e.Rel {
			u.Rel = ""
		}
		if !slices.Contains(u.hows, e.Context) {
			u.hows = append(u.hows, e.Context)
		}
	}
	slices.SortStableFunc(r.Rows, func(a, b Usage) int {
		return cmp.Or(cmpBool(a.Through, b.Through), cmpBool(a.Grade.Marked(), b.Grade.Marked()), strings.Compare(a.Target.Label(), b.Target.Label()),
			strings.Compare(a.Holder.Label(), b.Holder.Label()), strings.Compare(a.File, b.File))
	})
	anchor := len(r.Targets) == 1 && r.Targets[0].Type == graph.AnchorNode
	if anchor {
		var files []string
		for _, e := range r.Sites {
			files = append(files, e.File)
		}
		r.Coverage, r.gaps = coverageOf(g, files)
		r.gaps.anchors = true
		r.gaps.addUnsearched(&r.Coverage, g)
		r.hist = historyOf(g, r.Targets[0].ID)
		// An anchor's uses: sources, then tests, then what is not code, so a cut keeps the sources.
		rank := map[string]int{}
		uses := 0
		for _, u := range r.Rows {
			rank[u.File] = siteRank(g, u.File)
			if u.Rel != graph.RelDefines && u.Rel != graph.RelDrops {
				uses++
			}
		}
		slices.SortStableFunc(r.Rows, func(a, b Usage) int { return cmp.Compare(rank[a.File], rank[b.File]) })
		if uses == 0 {
			r.read = searchedFiles(g)
		}
		r.gaps.unfollowed = unfollowedOf(g, files)
		for _, f := range r.gaps.unfollowed {
			if n, ok := g.Node(graph.FileID(f.path)); ok && n.Kind != FileKindCode {
				r.Coverage.Files++ // counted in coverageOf already when it is code
				r.Coverage.Partial++
				if len(r.gaps.partial) < sample {
					r.gaps.partial = append(r.gaps.partial, f.path)
				}
			}
		}
	} else {
		r.Wire, r.Mirrors = wireMirrors(g, r.Targets)
		r.MirrorRows = mirrorRows(g, r.Mirrors)
		all := slices.Concat(r.Targets, r.Mirrors)
		r.Coverage, r.gaps = scopedCoverage(g, all, schemesOf(all)...)
		r.gaps.addOutlineUnsearched(&r.Coverage, g)
		var ids []string
		for _, t := range r.Targets {
			ids = append(ids, t.ID)
		}
		for _, p := range g.Aside(ids) {
			r.gaps.unsearchedFile(&r.Coverage, p, whyAside)
		}
		r.gaps.searchedLast = true
		r.gaps.dispatch = slices.ContainsFunc(r.Targets, func(n graph.Node) bool { return n.Kind == graph.KindMethod })
	}
	r.gaps.outside = outside
	r.gaps.countMarked(g, r.Sites)
	// Anchors are matched by literal names: no answer about one is complete.
	r.gaps.hide(r.Targets)
	r.gaps.noteUnlisted(g, slices.Concat(r.Targets, r.Through), r.Sites)
	for _, t := range r.Targets {
		r.gaps.alike = append(r.gaps.alike, slices.DeleteFunc(Alike(g, t), func(n graph.Node) bool {
			return isTarget[n.ID] || slices.ContainsFunc(r.gaps.alike, func(o graph.Node) bool { return o.ID == n.ID })
		})...)
		r.gaps.shapes = append(r.gaps.shapes, slices.DeleteFunc(shapes(g, t), func(n graph.Node) bool { return isTarget[n.ID] || via[n.ID] })...)
	}
	r.Elsewhere = g.WrittenElsewhere(r.Targets...)
	r.gaps.elsewhere = r.Elsewhere
	r.entered = slices.ContainsFunc(r.Targets, func(n graph.Node) bool { return entered(g, n) })
	if unseen := unseenOf(g, r.Targets); len(r.Sites) == 0 {
		r.gaps.unseen = unseen
	} else {
		r.unseen = unseen
	}
	r.Complete = len(r.Targets) > 0 && !r.gaps.doubted() && r.Tally.CompleteOver(r.Coverage)
	return r
}

// annotationSites are the uses of an annotation type as an annotation ("@Q" asks for them): the
// sites an exact tier marks so (context "annotation"); a tier that does not mark them gives every
// use but imports and doc links.
func annotationSites(sites []graph.Edge) []graph.Edge {
	marked := slices.ContainsFunc(sites, func(e graph.Edge) bool { return e.Context == ContextAnnotation })
	out := sites[:0]
	for _, e := range sites {
		if marked && e.Context == ContextAnnotation || !marked && e.Rel != graph.RelImport && e.Context != "doc" {
			out = append(out, e)
		}
	}
	return out
}

// ContextAnnotation is the context of a reference that is a use of an annotation type as one.
const ContextAnnotation = "annotation"

// Annotated reports whether declaration id carries an annotation of one of the types in set: an
// edge from it marked as an annotation's use (both tiers mark them), before its name in its own
// file. That is what stands on the declaration: not an annotation on one of its parameters or
// locals, which javac and the parser attribute to the enclosing declaration too, nor a use of the
// annotation type in its body (m.getAnnotation(Guard.class)).
func Annotated(g *graph.Graph, id string, set map[string]bool) bool {
	d, ok := g.Node(id)
	if !ok || d.File == "" || !d.Span.Known() {
		return false
	}
	for _, rel := range []string{graph.RelReference, graph.RelRead, graph.RelTypeRef} {
		for _, e := range g.Outgoing(id, rel) {
			if set[e.To] && e.Context == ContextAnnotation && e.File == d.File && e.Span.Less(d.Span) {
				return true
			}
		}
	}
	return false
}

// Scope is what n is declared in, by its id: a type or another declaration; for one at the top level
// the package or the file its language scopes it to, whatever unit its compiler makes of it (a
// function of two files of one package has one scope).
func Scope(n graph.Node) string {
	of := n.Parent
	if of == "" {
		of = n.ID
	}
	s, err := graph.ParseSymbol(of)
	if err != nil {
		return n.Parent
	}
	i := 0
	for i < len(s.Descriptors) && s.Descriptors[i].Kind == graph.Namespace {
		i++
	}
	if n.Parent != "" && i < len(s.Descriptors) {
		return n.Parent
	}
	s.Descriptors = s.Descriptors[:i]
	return s.String()
}

// overloads reports whether every node is declared in one scope: the overloads of one method, say.
func overloads(ns []graph.Node) bool {
	for _, n := range ns[1:] {
		if Scope(n) != Scope(ns[0]) {
			return false
		}
	}
	return true
}

func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	}
	return 1
}

// Completeness is the answer's completeness line ("Complete: …" or "Not complete: …", saying
// why: the files without type-checked facts, those no build compiles, the matches by name).
func (r UsagesResult) Completeness() string {
	if len(r.Targets) == 0 {
		return ""
	}
	return completeness(r.Tally, r.Coverage, r.gaps, "use it")
}

// Text renders the answer under a budget of tokens (0: [DefaultBudget]).
func (r UsagesResult) Text(budget int) string {
	if len(r.Targets) == 0 {
		return notFound(r.Query, r.Closest)
	}
	if len(r.Targets) == 1 && r.Targets[0].Type == graph.AnchorNode {
		return r.anchorText(budget)
	}
	files := map[string]bool{}
	type place struct {
		file string
		span graph.Span
	}
	places := map[place]bool{}
	// The declarations the uses are in, imports aside, and the code files whose top-level code
	// uses it (a test file's describe and it callbacks).
	codeFiles := map[string]bool{}
	for _, u := range r.Rows {
		if u.Holder.Type == graph.FileNode && u.Holder.Kind == FileKindCode {
			codeFiles[u.Holder.ID] = true
		}
	}
	holders := map[string]bool{}
	tests := 0
	for _, e := range r.Sites {
		files[e.File] = true
		places[place{e.File, e.Span}] = true
		if e.From != "" && e.Rel != graph.RelImport && (graph.TypeOf(e.From) == graph.SymbolNode || codeFiles[e.From]) && !holders[e.From] {
			holders[e.From] = true
			if TestPath(e.File) {
				tests++
			}
		}
	}
	subject := r.Targets[0].Label()
	several := len(r.Targets) > 1 && !overloads(r.Targets)
	if len(r.Targets) > 1 {
		if i := strings.IndexByte(subject, '('); i >= 0 {
			subject = subject[:i] + "()"
		}
		if several {
			subject = fmt.Sprintf("%s (%d declarations of that name, each use names its own)", r.Query, len(r.Targets))
		} else {
			subject += fmt.Sprintf(" (%d overloads)", len(r.Targets))
		}
	}
	if lib := library(r.Targets[0]); lib != "" && !r.Targets[0].Declared() {
		subject += " (" + lib + ")"
	}
	// A site is a place in a file: one name matched to several overloads is one site. The
	// holders are what the old engine counted (one per declaration that uses it), by path into
	// main and test sources.
	head := fmt.Sprintf("Usages of %s: %s in %s", subject, count(len(places), "site"), count(len(files), "file"))
	switch {
	case r.Unverified > 0:
		head += fmt.Sprintf(" (%d verified, %d unverified: matched by name only)", r.Verified, r.Unverified)
	case len(places) > 0:
		head += " (all verified)"
	}
	if len(holders) > 0 {
		head += fmt.Sprintf("; %s: %d in main sources, %d in tests", count(len(holders), "holder"), len(holders)-tests, tests)
	}
	lines := []string{head + ".",
		r.Completeness()}
	if l := r.declaredLine(); l != "" {
		lines = append(lines, l)
	}
	if len(r.Sites) == 0 {
		if len(r.Strings) > 0 {
			lines = append(lines, r.stringLines()...)
		} else if len(r.satisfies) > 0 {
			lines = append(lines, "No use found, but it implements "+someOf(r.satisfies)+": without it, or under another name, its type does not satisfy that, which a check at run time does not say.")
		} else {
			line := r.unused("Nothing uses it") + "."
			if r.entered {
				line = r.unused("No code uses it") + ": the runtime or a test runner calls it."
			}
			lines = append(lines, line)
		}
		return strings.Join(append(append(lines, r.wireLines()...), r.gaps.searchedLine(r.Coverage)), "\n")
	}
	if len(r.unseen) > 0 {
		lines = append(lines, "Beside these: "+strings.Join(r.unseen[:min(2, len(r.unseen))], "; ")+".")
	}
	var rows []string
	leads, through := false, ""
	for _, u := range r.Rows {
		if u.Through && through != u.Target.ID {
			through = u.Target.ID
			rows = append(rows, "through "+u.Target.Label()+" (an interface or supertype method it implements; such a call may dispatch here):")
		} else if !u.Through && u.Grade.Marked() && !leads {
			leads = true
			rows = append(rows, "inferred:")
		}
		row := "  " + u.Holder.Label() + "  " + u.File + ":" + joinLines(u.Lines) + mark(u.Grade) + u.how()
		if several && !u.Through {
			row += "  -> " + u.Target.Label()
		}
		rows = append(rows, row)
	}
	rows = append(rows, r.wireLines()...)
	last := r.gaps.searchedLine(r.Coverage)
	whole := strings.Join(append(slices.Clone(lines), rows...), "\n")
	if limit := graph.BudgetBytes(budgetOr(budget)); len(whole) > limit {
		return r.cutText(lines, rows, len(whole), budgetOr(budget)) + "\n" + last
	}
	return whole + "\n" + last
}

// usageFile is one file's sites in a cut usages answer.
type usageFile struct {
	path  string
	lines []int
	sites int
	grade graph.Grade // the weakest grade among them
}

// files are the files the sites are in, main sources first, then tests, each by path.
func (r UsagesResult) files() []usageFile {
	type place struct {
		file string
		span graph.Span
	}
	at := map[string]int{}
	seen := map[place]bool{}
	var out []usageFile
	for _, e := range r.Sites {
		i, ok := at[e.File]
		if !ok {
			i = len(out)
			at[e.File] = i
			out = append(out, usageFile{path: e.File})
		}
		f := &out[i]
		f.grade = weaker(f.grade, e.Grade)
		if pl := (place{e.File, e.Span}); !seen[pl] {
			seen[pl] = true
			f.sites++
		}
		if l := e.Span.Line(); l > 0 && !slices.Contains(f.lines, l) {
			f.lines = append(f.lines, l)
		}
	}
	for i := range out {
		slices.Sort(out[i].lines)
	}
	slices.SortStableFunc(out, func(a, b usageFile) int {
		return cmp.Or(cmpBool(TestPath(a.path), TestPath(b.path)), strings.Compare(a.path, b.path))
	})
	return out
}

// cutText is a usages answer past its budget: the head, then every file with its count of sites
// and their lines while they fit, then the rows (who uses it where) while they fit, so one call
// always names every file; the first line says what was cut and the call that gives it all.
// wholeBytes is the size of the answer uncut.
func (r UsagesResult) cutText(head, rows []string, wholeBytes, budget int) string {
	limit := graph.BudgetBytes(budget)
	files := r.files()
	used := len(strings.Join(head, "\n")) + len("\nFiles:")
	for _, f := range files {
		used += len(fileLine(f, false)) + 1
	}
	// Each file's lines while they fit, in order.
	withLines := 0
	for _, f := range files {
		extra := len(fileLine(f, true)) - len(fileLine(f, false))
		if used+extra > limit {
			break
		}
		used += extra
		withLines++
	}
	out := slices.Clone(head)
	out = append(out, fmt.Sprintf("Files (%d):", len(files)))
	for i, f := range files {
		out = append(out, fileLine(f, i < withLines))
	}
	// Then the rows, while they fit; a group's heading only with a row under it.
	shown, total, kept, full := 0, 0, []string{}, false
	var heading string
	for _, l := range rows {
		if !strings.HasPrefix(l, "  ") {
			heading = l
			continue
		}
		total++
		size := len(l) + 1
		if heading != "" {
			size += len(heading) + 1
		}
		if full = full || used+len("\nBy holder:")+size > limit; full {
			continue
		}
		if heading != "" {
			kept = append(kept, heading)
			heading = ""
		}
		kept = append(kept, l)
		used += size
		shown++
	}
	if len(kept) > 0 {
		out = append(out, "By holder:")
		out = append(out, kept...)
	}
	all := (wholeBytes + 2) / graph.CharsPerToken
	var cut []string
	if withLines < len(files) {
		cut = append(cut, fmt.Sprintf("the lines of %s", count(len(files)-withLines, "file")))
	}
	if shown < total {
		cut = append(cut, fmt.Sprintf("%d of %d rows (holder, file, lines)", total-shown, total))
	}
	more := ""
	if shown < total {
		more = fmt.Sprintf("\n... %d more rows cut", total-shown)
	}
	return fmt.Sprintf("[!] CUT to the ~%d-token budget: every file is listed; left out: %s. All of it, ~%d tokens: %s\n\n%s%s",
		budget, strings.Join(cut, " and "), all, r.Form.UsagesBudget(r.Query, all), strings.Join(out, "\n"), more)
}

// fileLine is one file of a cut usages answer: its path and count of sites, with their lines.
func fileLine(f usageFile, lines bool) string {
	s := "  " + f.path + "  " + count(f.sites, "site")
	if lines && len(f.lines) > 0 {
		s += ": " + joinLines(f.lines)
	}
	return s + mark(f.grade)
}

// declaredLine says where the targets are declared and, for methods, which declarations
// implement (override) them, at most [sample] each: the places a change of the target edits
// besides its uses.
func (r UsagesResult) declaredLine() string {
	var at []string
	for _, t := range r.Targets {
		if t.Declared() && t.File != "" && len(at) < sample {
			at = append(at, location(t))
		}
	}
	if len(at) == 0 {
		return ""
	}
	if len(r.Targets) > len(at) {
		at = append(at, "…")
	}
	s := "Declared at " + strings.Join(at, ", ")
	if n := len(r.implementations); n > 0 {
		s += fmt.Sprintf("; implemented by %d: %s", n, someOf(r.implementations))
	}
	if len(r.satisfies) > 0 && len(r.Sites) > 0 {
		s += "; implements " + someOf(r.satisfies)
	}
	return s + "."
}

// someOf lists the first of names.
func someOf(names []string) string {
	if len(names) > sample {
		return strings.Join(names[:sample], ", ") + ", …"
	}
	return strings.Join(names, ", ")
}

// unused is said of a declaration with no use found: said, where the answer is complete; else a use
// may be in what the answer says was missed.
func (r UsagesResult) unused(said string) string {
	if r.Tally.CompleteOver(r.Coverage) && !r.gaps.doubted() {
		return said
	}
	return "No use found"
}

// stringLines are the answer's lines for types no code uses that strings name, by file.
func (r UsagesResult) stringLines() []string {
	n := count(len(r.Strings), "string")
	if r.MoreStrings {
		n = "more than " + n
	}
	verb := map[bool]string{true: "names", false: "name"}[len(r.Strings) == 1 && !r.MoreStrings]
	lines := []string{r.unused("No code uses it") + ", but " + n + " " + verb + " it (reflection, configuration or a message; nothing checks these):"}
	for i := 0; i < len(r.Strings); {
		f := r.Strings[i].File
		var at []int
		for ; i < len(r.Strings) && r.Strings[i].File == f; i++ {
			if l := r.Strings[i].Span.Line(); !slices.Contains(at, l) {
				at = append(at, l)
			}
		}
		slices.Sort(at)
		lines = append(lines, "  "+f+":"+joinLines(at))
	}
	return lines
}

// wireLines are the answer's lines about the targets' JSON names: each mirror with its
// declaration and its uses, or that no other type declares the property.
func (r UsagesResult) wireLines() []string {
	if len(r.Wire) == 0 {
		return nil
	}
	names := make([]string, len(r.Wire))
	props := map[string]bool{}
	for i, w := range r.Wire {
		names[i] = w.ID
		_, p := wireParts(w.ID)
		props[p] = true
	}
	if len(r.Mirrors) == 0 {
		return []string{fmt.Sprintf("On the wire it is %s; no other type declares that property (a type of a like name, or a field of the same JSON name).", strings.Join(names, ", "))}
	}
	lines := []string{fmt.Sprintf("On the wire it is %s, the same property as (matched by name):", strings.Join(names, ", "))}
	for _, m := range r.Mirrors {
		n := 0
		for _, u := range r.MirrorRows {
			if u.Target.ID == m.ID {
				n += len(u.Lines)
			}
		}
		lines = append(lines, fmt.Sprintf("  %s  %s, %s:", m.Label(), location(m), count(n, "use")))
		for _, u := range r.MirrorRows {
			if u.Target.ID == m.ID {
				lines = append(lines, "    "+u.Holder.Label()+"  "+u.File+":"+joinLines(u.Lines)+mark(u.Grade))
			}
		}
	}
	return lines
}

// wireParts splits a JSON anchor's id into its type and property.
func wireParts(id string) (typ, prop string) {
	key := strings.TrimPrefix(id, graph.AnchorJSON+":")
	i := strings.LastIndexByte(key, '.')
	if i < 0 {
		return "", key
	}
	return key[:i], key[i+1:]
}

// wireMirrors are the JSON anchors the field or property targets are on the wire, and the other
// declarations of the same property: a field that defines one of those anchors (another
// language's or a client's copy of the type), and a field or property of the anchor's property
// name in a type whose name is the anchor's type's, or holds it or is held by it (Forge,
// PipelineWorkflow for Workflow). A target defines its anchors (a tagged field); a target that
// defines none (a property of another language's type) is on the wire as the anchor its own type
// and name key, or one of its name whose type is of a like name.
func wireMirrors(g *graph.Graph, targets []graph.Node) (wire, mirrors []graph.Node) {
	isTarget := map[string]bool{}
	for _, t := range targets {
		isTarget[t.ID] = true
	}
	seenW, seenM := map[string]bool{}, map[string]bool{}
	addW := func(id string) {
		if n, ok := g.Node(id); ok && !seenW[id] {
			seenW[id] = true
			wire = append(wire, n)
		}
	}
	addM := func(n graph.Node) {
		if !isTarget[n.ID] && !seenM[n.ID] {
			seenM[n.ID] = true
			mirrors = append(mirrors, n)
		}
	}
	for _, t := range targets {
		if t.Type != graph.SymbolNode || t.Kind != graph.KindField && t.Kind != graph.KindProperty {
			continue
		}
		own := false
		for _, e := range g.Outgoing(t.ID, graph.RelDefines) {
			if graph.AnchorKindOf(e.To) == graph.AnchorJSON {
				own = true
				addW(e.To)
			}
		}
		if !own {
			owner := parentName(g, t)
			if owner == "" {
				continue
			}
			g.IDPrefix(graph.AnchorJSON+":", func(a graph.Node) bool {
				if typ, p := wireParts(a.ID); p == t.Name && likeNames(typ, owner) {
					addW(a.ID)
				}
				return true
			})
		}
	}
	for _, w := range wire {
		for _, e := range g.Incoming(w.ID, graph.RelDefines) {
			if n, ok := g.Node(e.From); ok && n.Type == graph.SymbolNode {
				addM(n)
			}
		}
		typ, prop := wireParts(w.ID)
		cands, _ := g.Find(prop, 500)
		for _, c := range cands {
			if c.Type == graph.SymbolNode && (c.Kind == graph.KindField || c.Kind == graph.KindProperty) && c.Name == prop &&
				likeNames(typ, parentName(g, c)) {
				addM(c)
			}
		}
	}
	slices.SortFunc(mirrors, func(a, b graph.Node) int { return cmp.Or(strings.Compare(a.File, b.File), strings.Compare(a.ID, b.ID)) })
	return wire, mirrors
}

// parentName is the name of the declaration n is a member of; "" for none.
func parentName(g *graph.Graph, n graph.Node) string {
	if n.Parent == "" {
		return ""
	}
	p, ok := g.Node(n.Parent)
	if !ok {
		return ""
	}
	return p.Name
}

// likeNames reports whether two type names may name one message: equal but for case, or one
// holding the other (Workflow, PipelineWorkflow), the shorter of three letters at least.
func likeNames(a, b string) bool {
	a, b = graph.Fold(a), graph.Fold(b)
	if a == "" || b == "" {
		return false
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	return a == b || len(a) >= 3 && strings.Contains(b, a)
}

// mirrorRows are the uses of mirrors by holder and file, as [Usages] rows them.
func mirrorRows(g *graph.Graph, mirrors []graph.Node) []Usage {
	var rows []Usage
	for _, m := range mirrors {
		at := map[[2]string]int{}
		for _, e := range g.Occurrences(m.ID) {
			if e.Rel == graph.RelOverrides || e.Rel == graph.RelDefines {
				continue
			}
			k := [2]string{e.From, e.File}
			i, ok := at[k]
			if !ok {
				holder, _ := g.Node(e.From)
				i = len(rows)
				at[k] = i
				rows = append(rows, Usage{Holder: holder, Target: m, File: e.File, Rel: e.Rel, Grade: e.Grade})
			}
			u := &rows[i]
			if l := e.Span.Line(); l > 0 && !slices.Contains(u.Lines, l) {
				u.Lines = append(u.Lines, l)
			}
			u.Grade = weaker(u.Grade, e.Grade)
		}
	}
	for i := range rows {
		slices.Sort(rows[i].Lines)
	}
	slices.SortStableFunc(rows, func(a, b Usage) int {
		return cmp.Or(strings.Compare(a.Target.ID, b.Target.ID), cmpBool(TestPath(a.File), TestPath(b.File)), strings.Compare(a.File, b.File))
	})
	return rows
}

// historyOf is id's history for an answer; nil when no file of a series ended it.
func historyOf(g *graph.Graph, id string) *anchorHist {
	h := g.AnchorHistory(id)
	if len(h.Ends) == 0 {
		return nil
	}
	ah := &anchorHist{gone: h.Gone(), past: map[string]bool{}}
	for _, e := range g.Incoming(id, graph.RelDefines, graph.RelUses) {
		if h.Undone(e) {
			ah.past[e.File+":"+strconv.Itoa(e.Span.Line())] = true
		}
	}
	for _, e := range h.Ends {
		ah.ends = append(ah.ends, e.File+":"+strconv.Itoa(e.Span.Line()))
		if n := g.Successor(id, e); n != "" && !slices.Contains(ah.now, n) {
			ah.now = append(ah.now, n)
		}
	}
	return ah
}

// pastRow reports whether every line of a row is history: before the drop that ended the anchor.
func (h *anchorHist) pastRow(u Usage) bool {
	if h == nil || len(u.Lines) == 0 {
		return false
	}
	for _, l := range u.Lines {
		if !h.past[u.File+":"+strconv.Itoa(l)] {
			return false
		}
	}
	return true
}

func (r UsagesResult) anchorText(budget int) string {
	t := r.Targets[0]
	defs, uses, declared, inferred := 0, 0, 0, 0
	var defined, used, dropped, past []string
	for _, u := range r.Rows {
		row := "  " + siteText(u)
		switch u.Rel {
		case graph.RelDefines:
			if r.hist.pastRow(u) {
				past = append(past, row)
				continue
			}
			defs++
			defined = append(defined, row)
		case graph.RelDrops:
			dropped = append(dropped, row)
		default:
			if r.hist.pastRow(u) {
				past = append(past, row)
				continue
			}
			uses++
			if u.Grade.Grounded() {
				declared++
			} else {
				inferred++
			}
			used = append(used, row)
		}
	}
	head := t.ID
	if t.Name != "" && t.Name != strings.TrimPrefix(t.ID, graph.AnchorKindOf(t.ID)+":") {
		head += " (" + t.Name + ")"
	}
	lines := []string{fmt.Sprintf("%s: %s, %s (%d declared, %d inferred).", head, count(defs, "definition"), count(uses, "use"), declared, inferred),
		completeness(r.Tally, r.Coverage, r.gaps, "name it")}
	if l := r.gaps.unfollowedLine(); l != "" {
		lines = append(lines, l)
	}
	switch {
	case r.hist != nil && r.hist.gone:
		s := "No longer defined: renamed or dropped by " + strings.Join(r.hist.ends, ", ")
		if len(r.hist.now) > 0 {
			s += " (now " + strings.Join(r.hist.now, ", ") + ")"
		}
		lines = append(lines, s+"; a use is a place to change.")
	case defs == 0:
		lines = append(lines, "No file defines it.")
	default:
		lines = append(append(lines, "defined:"), defined...)
	}
	if len(past) > 0 {
		lines = append(append(lines, "before a later migration renamed or dropped it (history):"), past...)
	}
	if uses == 0 {
		no := r.read.noUseLine()
		lines = append(lines, strings.ToUpper(no[:1])+no[1:]+".")
	} else {
		lines = append(append(lines, "used:"), used...)
	}
	if l := unreadQueries(graph.AnchorKindOf(t.ID)); l != "" {
		lines = append(lines, l)
	}
	if len(dropped) > 0 {
		lines = append(append(lines, "dropped or renamed away:"), dropped...)
	}
	if inferred > 0 {
		lines = append(lines, "An inferred use was matched by text and nothing checked it; declared ones are read from annotations and definition files.")
	}
	return graph.CutLines(lines, budgetOr(budget), "Raise the budget, or narrow the question.")
}

// unreadQueries says which uses of a kind of anchor no extractor reads: a table's or a column's
// ("" for the other kinds).
func unreadQueries(kind string) string {
	if kind != graph.AnchorTable && kind != graph.AnchorColumn {
		return ""
	}
	return "Queries written in code (a string, a query builder, a mapped class) and in a routine's body are not read, and SELECT * names no column: search the text for the name before you remove or rename it."
}

func joinLines(ls []int) string {
	parts := make([]string, len(ls))
	for i, l := range ls {
		parts[i] = strconv.Itoa(l)
	}
	return strings.Join(parts, ",")
}

// FindResult is the answer to "which declarations match?".
type FindResult struct {
	Pattern  string
	Kinds    []graph.DeclKind
	Anchors  []graph.Node
	Decls    []graph.Node // by file, line, id
	Tally    graph.Tally  // the grades of the declarations' containment
	Coverage graph.Coverage
	Complete bool
	// Name and Filters are the asking call's name ("" for none) and its filters besides name and
	// kind (visibility, extends, implements, annotated): a listing past its budget names each
	// kind's call with them, in Form.
	Name    string
	Filters []callform.Arg
	Form    callform.Form
	// Instead is the line after "0 matches" that names a call which has some ("" for none).
	Instead  string
	defs     map[string][2]int // anchor id -> definitions, uses
	firstDef map[string]string
	gaps     gaps
}

// Find is every declaration whose name matches pattern (a whole-name glob:
// '*' any run, '?' one character, case ignored) and, when kinds are given,
// whose kind is one of them; with no kinds, also the anchors whose display
// name matches. Local symbols and files are left out.
func Find(g *graph.Graph, pattern string, kinds ...graph.DeclKind) FindResult {
	return find(g, pattern, nil, kinds)
}

// FindAmong is Find over the given candidates only (nodes some index already narrowed the
// question to, such as [Referrers]), in the same order and with the same filters.
func FindAmong(g *graph.Graph, pattern string, cands []graph.Node, kinds ...graph.DeclKind) FindResult {
	if cands == nil {
		cands = []graph.Node{}
	}
	return find(g, pattern, cands, kinds)
}

// Referrers is every node with an edge of one of rels (any when none) to a node of set: by id,
// or, for a key "name:<lower-case name>", to any node of that name. A superset of the
// declarations such a filter keeps, found from the targets' incoming edges instead of a scan of
// every node; the caller applies its filter to them.
func Referrers(g *graph.Graph, set map[string]bool, rels ...string) []graph.Node {
	seen := map[string]bool{}
	var out []graph.Node
	for id := range named(g, set) {
		for _, e := range g.Incoming(id, rels...) {
			if seen[e.From] {
				continue
			}
			seen[e.From] = true
			if n, ok := g.Node(e.From); ok {
				out = append(out, n)
			}
		}
	}
	slices.SortFunc(out, func(a, b graph.Node) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// named is set with its "name:" keys resolved to the nodes of that name.
func named(g *graph.Graph, set map[string]bool) map[string]bool {
	out := map[string]bool{}
	for k := range set {
		name, ok := strings.CutPrefix(k, "name:")
		if !ok {
			out[k] = true
			continue
		}
		ns, _ := g.Find(name, 0)
		for _, n := range ns {
			out[n.ID] = true
		}
	}
	return out
}

// Subtypes is every type below a type of set (as [Referrers] takes it), at any depth, by how it
// comes to be one: extending is by supertype clauses alone (a class of a class, an interface of
// an interface), implementing through some interface it or a type between them implements.
func Subtypes(g *graph.Graph, set map[string]bool) (extending, implementing map[string]bool) {
	extending, implementing = map[string]bool{}, map[string]bool{}
	type step struct {
		id   string
		impl bool
	}
	var todo []step
	for id := range named(g, set) {
		todo = append(todo, step{id, false})
	}
	for len(todo) > 0 {
		at := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		for _, e := range g.Incoming(at.id, graph.RelInherits, graph.RelImplements) {
			next, in := step{e.From, at.impl || e.Rel == graph.RelImplements}, extending
			if next.impl {
				in = implementing
			}
			if !in[next.id] {
				in[next.id] = true
				todo = append(todo, next)
			}
		}
	}
	return extending, implementing
}

// Below is the types of subs and, with members, the methods and fields each declares: the
// candidates of a question about subtypes ([FindAmong]).
func Below(g *graph.Graph, subs map[string]bool, members bool) []graph.Node {
	var out []graph.Node
	for id := range subs {
		n, ok := g.Node(id)
		if !ok {
			continue
		}
		out = append(out, n)
		if members {
			for _, m := range g.Members(id) {
				if !m.Kind.IsTypeLike() { // a nested type is no subtype for being in one
					out = append(out, m)
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b graph.Node) int { return strings.Compare(a.ID, b.ID) })
	return out
}

func find(g *graph.Graph, pattern string, given []graph.Node, kinds []graph.DeclKind) FindResult {
	r := FindResult{Pattern: pattern, Kinds: kinds, defs: map[string][2]int{}, firstDef: map[string]string{}}
	glob := strings.ToLower(pattern)
	qual, leaf, isDotted := dotted(pattern)
	// A kind's address ("route:*", "env:SHOP_*") matches the anchors of the kind as usages lists
	// them: by key or display name; an anchor's id names that anchor.
	kind, kglob, isKind := KindGlob(pattern)
	kglob = strings.ToLower(kglob)
	if isKind {
		isDotted = false
	}
	exact, isID := g.Node(strings.TrimSpace(pattern))
	isID = isID && exact.Type == graph.AnchorNode
	var nsNames map[string]string // namespace symbol -> its declared name ("" when none)
	keep := func(n graph.Node) bool {
		if isLocal(n.ID) {
			return false
		}
		switch n.Type {
		case graph.SymbolNode:
			if !n.Declared() || len(kinds) > 0 && !slices.Contains(kinds, n.Kind) || n.Subkind == literalInterface {
				return false
			}
			if globMatch(glob, graph.Fold(n.Name)) {
				return true
			}
			if !isDotted || !globMatch(leaf, graph.Fold(n.Name)) {
				return false
			}
			if nsNames == nil {
				nsNames = map[string]string{}
			}
			return qualifiedMatch(g, n.ID, qual, nsNames)
		case graph.AnchorNode:
			switch {
			case len(kinds) > 0:
				return false
			case isKind:
				return strings.HasPrefix(n.ID, kind+":") && kindMatch(n, kind, kglob)
			case isID:
				return n.ID == exact.ID
			}
			return globMatch(glob, graph.Fold(n.Name))
		}
		return false
	}
	var cands []graph.Node
	switch {
	case given != nil:
		cands = given
	case isKind:
		g.IDPrefix(kind+":", func(n graph.Node) bool {
			cands = append(cands, n)
			return true
		})
	case isID:
		cands = []graph.Node{exact}
	default:
		cands = candidates(g, glob, keep)
		if isDotted {
			seen := map[string]bool{}
			for _, n := range cands {
				seen[n.ID] = true
			}
			for _, n := range candidates(g, leaf, keep) {
				if !seen[n.ID] {
					seen[n.ID] = true
					cands = append(cands, n)
				}
			}
		}
	}
	for _, n := range cands {
		if !keep(n) {
			continue
		}
		if n.Type == graph.AnchorNode {
			r.Anchors = append(r.Anchors, n)
			d, u := 0, 0
			for _, e := range g.Incoming(n.ID) {
				if e.Rel == graph.RelDefines {
					if d == 0 {
						r.firstDef[n.ID] = e.File + ":" + strconv.Itoa(e.Span.Line())
					}
					d++
				} else {
					u++
				}
			}
			r.defs[n.ID] = [2]int{d, u}
			continue
		}
		r.Decls = append(r.Decls, n)
		for _, e := range g.Incoming(n.ID, graph.RelContains) {
			if e.File == n.File && e.Span == n.Span {
				r.Tally.Add(e.Grade)
				break
			}
		}
	}
	slices.SortFunc(r.Anchors, func(a, b graph.Node) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(r.Decls, func(a, b graph.Node) int {
		return cmp.Or(strings.Compare(a.File, b.File), cmp.Compare(a.Span.Line(), b.Span.Line()), strings.Compare(a.ID, b.ID))
	})
	r.Coverage, r.gaps = codeCoverage(g)
	seen := map[string]bool{}
	for _, d := range r.Decls {
		if d.Tier == graph.Outline && !seen[d.File] {
			seen[d.File] = true
			r.gaps.outlineFile(&r.Coverage, d.File, false)
		}
	}
	r.Complete = r.Tally.CompleteOver(r.Coverage)
	return r
}

// candidates is the nodes a lower-cased name glob can match: the name's from the index, a
// prefix's, or (a glob that starts with a wildcard) every node keep takes.
func candidates(g *graph.Graph, glob string, keep func(graph.Node) bool) []graph.Node {
	literal := glob
	if i := strings.IndexAny(glob, "*?"); i >= 0 {
		literal = glob[:i]
	}
	var cands []graph.Node
	switch {
	case literal == glob:
		cands, _ = g.Find(glob, 0)
	case literal != "":
		cands, _ = g.Prefix(literal, 0)
	default:
		g.Nodes(func(n graph.Node) bool {
			if keep(n) {
				cands = append(cands, n)
			}
			return true
		})
	}
	return cands
}

// dotted reads a find pattern that names an owner: "Owner.member", "pkg.Type", a qualified
// name, with '#' or "::" for '.' and a trailing parameter list ignored. qual is the lower-cased
// glob over the qualified name, leaf the one over the last name; ok is false for a plain name.
func dotted(pattern string) (qual, leaf string, ok bool) {
	p, _, _ := splitSignature(strings.TrimSpace(pattern))
	p = strings.NewReplacer("#", ".", "::", ".").Replace(p)
	i := strings.LastIndexByte(p, '.')
	if i <= 0 || i == len(p)-1 {
		return "", "", false
	}
	return strings.ToLower(p), strings.ToLower(p[i+1:]), true
}

// qualifiedMatch reports whether symbol id's qualified name ends in the glob qual at a name
// boundary ('.' or '/'): "com.acme.Shop" and "Shop.total" match "com.acme.Shop.total", and
// "spf13/cobra.Command" matches "github.com/spf13/cobra.Command". A namespace also answers to
// its declared name (a Go package "sqlite3" in "github.com/mattn/go-sqlite3"), remembered in names.
func qualifiedMatch(g *graph.Graph, id, qual string, names map[string]string) bool {
	s, err := graph.ParseSymbol(id)
	if err != nil {
		return false
	}
	at := func(q string) bool {
		q = graph.Fold(q)
		return globMatch(qual, q) || globMatch("*."+qual, q) || globMatch("*/"+qual, q)
	}
	if at(s.Qualified()) {
		return true
	}
	last := -1
	for i, d := range s.Descriptors {
		if d.Kind == graph.Namespace {
			last = i
		}
	}
	if last < 0 || last == len(s.Descriptors)-1 {
		return false
	}
	ns := graph.Symbol{Scheme: s.Scheme, Manager: s.Manager, Package: s.Package, Version: s.Version, Descriptors: s.Descriptors[:last+1]}
	key := ns.String()
	name, ok := names[key]
	if !ok {
		if n, found := g.Node(key); found {
			name = n.Name
		}
		names[key] = name
	}
	if name == "" {
		return false
	}
	rest := graph.Symbol{Descriptors: s.Descriptors[last+1:]}
	return at(name + "." + rest.Qualified())
}

// globMatch matches a whole name against a glob of '*' and '?' ('?' is one character): the
// usual backtracking to the last '*', linear for these globs and allocation-free.
func globMatch(glob, name string) bool {
	if glob == "*" {
		return true
	}
	if !strings.ContainsAny(glob, "*?") {
		return glob == name
	}
	gi, ni := 0, 0
	star, mark := -1, 0
	for ni < len(name) {
		if gi < len(glob) {
			switch c := glob[gi]; {
			case c == '*':
				star, mark = gi, ni
				gi++
				continue
			case c == '?':
				_, w := utf8.DecodeRuneInString(name[ni:])
				gi, ni = gi+1, ni+w
				continue
			case c == name[ni]:
				gi, ni = gi+1, ni+1
				continue
			}
		}
		if star < 0 {
			return false
		}
		// Let the last '*' take one more character of the name.
		_, w := utf8.DecodeRuneInString(name[mark:])
		mark += w
		gi, ni = star+1, mark
	}
	for gi < len(glob) && glob[gi] == '*' {
		gi++
	}
	return gi == len(glob)
}

// Completeness is the answer's completeness line, as UsagesResult's.
func (r FindResult) Completeness() string {
	return completeness(r.Tally, r.Coverage, r.gaps, "declare it")
}

// Text renders the matches under a budget of tokens.
func (r FindResult) Text(budget int) string {
	n := len(r.Anchors) + len(r.Decls)
	head := count(n, "match")
	if n != 1 {
		head = fmt.Sprintf("%d matches", n)
	}
	// With no match, "0 matches" is as sure as the coverage: say how far it reaches.
	lines := []string{head, r.Completeness()}
	if r.Instead != "" {
		lines = append(lines, r.Instead)
	}
	for _, a := range r.Anchors {
		du := r.defs[a.ID]
		row := graph.AnchorKindOf(a.ID) + "  " + a.ID
		if key := strings.TrimPrefix(a.ID, graph.AnchorKindOf(a.ID)+":"); a.Name != "" && a.Name != key {
			row += " (" + a.Name + ")"
		}
		row += "  " + count(du[0], "definition") + ", " + count(du[1], "use")
		if f := r.firstDef[a.ID]; f != "" {
			row += "  " + f
		}
		lines = append(lines, row)
	}
	for _, d := range r.Decls {
		kind := string(d.Kind)
		if d.Subkind != "" {
			kind = d.Subkind
		}
		if d.Visibility != "" {
			kind += " " + d.Visibility
		}
		lines = append(lines, kind+"  "+d.Label()+"  "+extentRange(d))
	}
	b := budgetOr(budget)
	if len(strings.Join(lines, "\n")) > graph.BudgetBytes(b) {
		if grouped, ok := r.byKind(head, lines, b); ok {
			return grouped
		}
	}
	return graph.CutLines(lines, b, "Narrow with a longer name or a kind.")
}

// MaxBudget is the most tokens an answer may be asked for: one past it would fill much of an
// agent's context.
const MaxBudget = 32_000

// byKind is a listing past its budget counted by kind, each kind with the call that lists it,
// most first: false when the matches are of one kind, which only a narrower name or filter
// splits.
func (r FindResult) byKind(head string, full []string, budget int) (string, bool) {
	counts := map[string]int{}
	anchor := map[string]bool{}
	for _, a := range r.Anchors {
		k := graph.AnchorKindOf(a.ID)
		counts[k]++
		anchor[k] = true
	}
	for _, d := range r.Decls {
		k := string(d.Kind)
		if d.Subkind != "" {
			k = d.Subkind
		}
		counts[k]++
	}
	if len(counts) < 2 {
		return "", false
	}
	kinds := make([]string, 0, len(counts))
	for k := range counts {
		kinds = append(kinds, k)
	}
	slices.SortFunc(kinds, func(x, y string) int { return cmp.Or(cmp.Compare(counts[y], counts[x]), strings.Compare(x, y)) })
	whole := (len(strings.Join(full, "\n")) + 2) / graph.CharsPerToken
	lines := []string{fmt.Sprintf("%s: listed they take ~%d tokens, past this answer's %d, so they are counted by kind; each kind's call lists it:", head, whole, budget), full[1]}
	for _, k := range kinds {
		var call string
		if anchor[k] {
			call = r.Form.Find(k+":*", r.Filters...)
			k += " anchor"
		} else {
			call = r.Form.Find(r.Name, append(slices.Clone(r.Filters), callform.Arg{Name: "kind", Value: callform.Bare(k)})...)
		}
		lines = append(lines, fmt.Sprintf("  %s  %d: %s", k, counts[strings.TrimSuffix(k, " anchor")], call))
	}
	narrow := "Narrow further with name (a glob: Shop*, or Owner.member), visibility, extends, implements or annotated."
	if whole <= MaxBudget {
		narrow += fmt.Sprintf(" Every one: raise the token budget to %d.", whole)
	}
	lines = append(lines, narrow)
	if len(strings.Join(lines, "\n")) >= len(strings.Join(full, "\n")) {
		return "", false // a short listing says more than its counts
	}
	return graph.CutLines(lines, budget, "Ask for one kind."), true
}

// OutlineRow is one declaration of a file's outline.
type OutlineRow struct {
	Node  graph.Node
	Depth int // 0 at the top of the file
}

// OutlineResult is a file's declarations, nested.
type OutlineResult struct {
	Path  string
	Found bool // the file is in the graph
	// NotRead is why the graph holds no facts for a file of the tree it did not read ("" when
	// it read it, or there is no such file): the answer is then not complete, not empty.
	NotRead  string
	Rows     []OutlineRow
	Tally    graph.Tally
	Coverage graph.Coverage
	Complete bool
	gaps     gaps
}

// FileOutline is the declarations of the file at path in source order, each
// with its nesting depth. Local symbols are left out.
func FileOutline(g *graph.Graph, p string) OutlineResult {
	r := OutlineResult{Path: p}
	if _, ok := g.Node(graph.FileID(p)); !ok {
		r.NotRead = notRead(g, p, &r.Coverage, &r.gaps)
		return r
	}
	r.Found = true
	decls := g.FileDecls(p)
	in := map[string]graph.Node{}
	for _, d := range decls {
		in[d.ID] = d
	}
	depth := func(n graph.Node) int {
		d := 0
		for seen := 0; n.Parent != "" && seen < 64; seen++ {
			parent, ok := in[n.Parent]
			if !ok {
				break
			}
			d++
			n = parent
		}
		return d
	}
	for _, e := range g.FileEdges(p) {
		if e.Rel == graph.RelContains {
			if _, ok := in[e.To]; ok {
				r.Tally.Add(e.Grade)
			}
		}
	}
	for _, d := range decls {
		if isLocal(d.ID) || inBody(d, in) {
			continue
		}
		r.Rows = append(r.Rows, OutlineRow{Node: d, Depth: depth(d)})
	}
	r.Coverage, r.gaps = coverageOf(g, []string{p})
	r.Complete = r.Tally.CompleteOver(r.Coverage)
	return r
}

// literalInterface is the subkind of an interface written in place, where a type is asked for: it
// has no name to look for, and is a symbol for the uses of its methods.
const literalInterface = "interface-literal"

// inBody reports whether d, one of a file's declarations in, is an interface written in place or
// inside a function, or a member of one: no part of what the file declares.
func inBody(d graph.Node, in map[string]graph.Node) bool {
	for n, ok := d, true; ok; n, ok = in[n.Parent] {
		if n.Subkind == literalInterface {
			return true
		}
		if p := in[n.Parent]; n.Kind == graph.KindInterface && (p.Kind == graph.KindFunction || p.Kind == graph.KindMethod) {
			return true
		}
	}
	return false
}

// Completeness is the answer's completeness line, as UsagesResult's: why the graph
// holds no facts for a file it did not read, "" for one with no declarations.
func (r OutlineResult) Completeness() string {
	if r.NotRead != "" {
		return notReadText(r.Path, r.NotRead, "declarations")
	}
	if len(r.Rows) == 0 {
		return ""
	}
	return completeness(r.Tally, r.Coverage, r.gaps, "hold one")
}

// Text renders the outline under a budget of tokens: numbered declaration
// headers, nested by indentation, the top-level ones with their range.
func (r OutlineResult) Text(budget int) string {
	if r.NotRead != "" {
		return notReadText(r.Path, r.NotRead, "declarations")
	}
	if !r.Found {
		return fmt.Sprintf("No file %s in the graph.", r.Path)
	}
	if len(r.Rows) == 0 {
		return r.Path + " has no declarations."
	}
	lines := []string{fmt.Sprintf("%s  (%s)", r.Path, count(len(r.Rows), "declaration")),
		r.Completeness()}
	width := len(strconv.Itoa(r.Rows[len(r.Rows)-1].Node.Span.Line()))
	for _, row := range r.Rows {
		n := row.Node
		head := n.Signature
		if head == "" {
			kind := string(n.Kind)
			if n.Subkind != "" {
				kind = n.Subkind
			}
			head = strings.TrimSpace(n.Visibility + " " + kind + " " + n.Name)
		}
		line := fmt.Sprintf("%*d| %s%s", width, n.Span.Line(), strings.Repeat("  ", row.Depth), head)
		if row.Depth == 0 {
			line += "  " + extentRange(n)
		}
		lines = append(lines, line)
	}
	return graph.CutLines(lines, budgetOr(budget), "Raise the budget, or ask for one declaration.")
}

// AnchorRow is one anchor a file names, with the other places that name it.
type AnchorRow struct {
	Anchor  graph.Node
	Line    int  // the first line of the file that names it
	Defined bool // the file defines it
	Others  []graph.Edge
}

// AnchorsResult is the anchors a file names.
type AnchorsResult struct {
	Path     string
	Found    bool
	NotRead  string      // as [OutlineResult.NotRead]
	Rows     []AnchorRow // by first line
	Tally    graph.Tally // the grades of the file's anchor edges and of the other places
	Coverage graph.Coverage
	Complete bool
	gaps     gaps
}

// FileAnchors is every anchor the file at path defines or uses, each with the
// other places (in other files) that name it.
func FileAnchors(g *graph.Graph, p string) AnchorsResult {
	r := AnchorsResult{Path: p}
	if _, ok := g.Node(graph.FileID(p)); !ok {
		r.NotRead = notRead(g, p, &r.Coverage, &r.gaps)
		return r
	}
	r.Found = true
	at := map[string]int{}
	files := []string{p}
	for _, e := range g.FileAnchors(p) {
		r.Tally.Add(e.Grade)
		i, ok := at[e.To]
		if !ok {
			n, _ := g.Node(e.To)
			i = len(r.Rows)
			at[e.To] = i
			r.Rows = append(r.Rows, AnchorRow{Anchor: n, Line: e.Span.Line()})
		}
		if e.Rel == graph.RelDefines {
			r.Rows[i].Defined = true
		}
	}
	for i := range r.Rows {
		row := &r.Rows[i]
		for _, e := range g.Incoming(row.Anchor.ID) {
			if e.File != p {
				row.Others = append(row.Others, e)
				r.Tally.Add(e.Grade)
				files = append(files, e.File)
			}
		}
		slices.SortStableFunc(row.Others, func(a, b graph.Edge) int { return cmpBool(a.Grade.Marked(), b.Grade.Marked()) })
	}
	slices.SortStableFunc(r.Rows, func(a, b AnchorRow) int { return cmp.Compare(a.Line, b.Line) })
	r.Coverage, r.gaps = coverageOf(g, files)
	r.gaps.anchors = true
	r.gaps.addUnsearched(&r.Coverage, g) // another place may name an anchor in a file not searched
	r.Complete = false                   // anchors are matched by literal names (gaps.anchors)
	return r
}

// Text renders the anchors under a budget of tokens.
func (r AnchorsResult) Text(budget int) string {
	if r.NotRead != "" {
		return notReadText(r.Path, r.NotRead, "anchors")
	}
	if !r.Found {
		return fmt.Sprintf("No file %s in the graph.", r.Path)
	}
	if len(r.Rows) == 0 {
		return noAnchorText(r.Path)
	}
	return graph.CutLines(r.lines(), budgetOr(budget), "Raise the budget, or ask for one anchor's usages.")
}

// noAnchorText says a file names no anchor.
func noAnchorText(p string) string {
	return fmt.Sprintf("No anchor in %s: no route, SQL table or column, config key, environment variable, port, image, service, CI job or page global is named there.", p)
}

// lines are the anchors' head and rows.
func (r AnchorsResult) lines() []string {
	lines := []string{fmt.Sprintf("%s: %s, each with the other places that name it:", r.Path, count(len(r.Rows), "anchor"))}
	for _, row := range r.Rows {
		lines = append(lines, "  "+row.text())
	}
	return lines
}

// TestPath reports whether the file at p is a test source by its path, as most build layouts
// name them: a directory test, tests, testFixtures, fixtures, testdata, it or __tests__ on the
// way, or a base name ending _test, Test, Tests, IT, .test or .spec before its extension.
func TestPath(p string) bool {
	dir, base := path.Split(p)
	for _, seg := range strings.Split(dir, "/") {
		switch seg {
		case "test", "tests", "testFixtures", "testfixtures", "fixtures", "testdata", "it", "__tests__":
			return true
		}
	}
	stem := strings.TrimSuffix(base, path.Ext(base))
	for _, suf := range []string{"_test", "Test", "Tests", "IT", ".test", ".spec"} {
		if strings.HasSuffix(stem, suf) && len(stem) > len(suf) {
			return true
		}
	}
	return false
}

// Dependent is one node a change reaches.
type Dependent struct {
	Node  graph.Node
	Hops  int
	Grade graph.Grade // the best grade of any path to it: a path is as sure as its weakest edge
	Via   string      // the node it reaches the change through (the next hop toward it)
	// Through is set when Via is an interface or supertype method a changed method implements:
	// the dependent calls that, and the call may dispatch to the change.
	Through string
}

// ImpactResult is everything that depends, transitively, on a change.
type ImpactResult struct {
	Query      []string
	Seeds      []graph.Node // what changed: the symbols, the files and every declaration in them
	Dependents []Dependent  // by hops, grade, label
	MaxHops    int
	Cut        bool // the walk stopped at MaxHops with more beyond
	// cutMain says a declaration beyond MaxHops is in the main sources (not a test's, by path);
	// mainTally counts the main sources' dependents alone.
	cutMain   bool
	mainTally graph.Tally
	Tally     graph.Tally
	Coverage  graph.Coverage
	Complete  bool
	gaps      gaps
	Closest   []graph.Node
	through   map[string]string // interface methods dependents go through: id -> label
	// Calls says the walk followed calls only ([Callers]).
	Calls bool
	// several counts the declarations the one name asked of names in several scopes, 0 for one.
	several int
}

// impactRels are the relations a dependency follows: every one but
// containment, an anchor's definition and what is no use.
func impactRel(rel string) bool {
	return rel != graph.RelContains && rel != graph.RelDefines && rel != graph.RelSatisfies && rel != graph.RelMayUse && rel != graph.RelAlias
}

// Impact is every node that reaches, over use edges (not containment), any
// of the symbols or files qs names, within maxHops (0: 8): its distance, its
// grade (the best path's weakest edge) and the node it goes through. A file
// stands for itself and every declaration in it; a type for itself and its
// members.
func Impact(g *graph.Graph, maxHops int, qs ...string) ImpactResult {
	return impact(g, maxHops, impactRel, qs)
}

// Callers is a method's transitive usages as the old engine's usages answered them: every
// declaration that calls one of the methods qs names, or calls one that does, within maxHops
// (0: 8), a call through an interface or supertype method it implements included. Other uses
// (a type use, a method reference read as a value) are not followed: they are [Impact]'s.
func Callers(g *graph.Graph, maxHops int, qs ...string) ImpactResult {
	r := impact(g, maxHops, func(rel string) bool { return rel == graph.RelCall }, qs)
	r.Calls = true
	return r
}

func impact(g *graph.Graph, maxHops int, follow func(rel string) bool, qs []string) ImpactResult {
	if maxHops <= 0 {
		maxHops = 8
	}
	r := ImpactResult{Query: qs, MaxHops: maxHops}
	seed := map[string]bool{}
	var asked []string // the declarations named, not their members
	var addTree func(n graph.Node)
	addTree = func(n graph.Node) {
		if seed[n.ID] {
			return
		}
		seed[n.ID] = true
		r.Seeds = append(r.Seeds, n)
		for _, m := range g.Members(n.ID) {
			addTree(m)
		}
	}
	for _, q := range qs {
		if p, ok := graph.PathOfFileID(q); ok || strings.Contains(q, "/") && !strings.Contains(q, " ") {
			if !ok {
				p = q
			}
			if fn, found := g.Node(graph.FileID(p)); found {
				addTree(fn)
				for _, d := range g.FileDecls(p) {
					addTree(d)
				}
				continue
			}
		}
		nodes, closest := Resolve(g, q)
		r.Closest = append(r.Closest, closest...)
		for _, n := range nodes {
			asked = append(asked, n.ID)
			addTree(n)
		}
		// A type's constructors answer to its name and are its members.
		own := slices.DeleteFunc(slices.Clone(nodes), func(n graph.Node) bool {
			return slices.ContainsFunc(nodes, func(t graph.Node) bool { return t.ID == n.Parent })
		})
		if len(own) > 1 && !overloads(own) {
			r.several = len(own)
		}
	}
	// One breadth-first walk per grade, admitting edges of that grade or
	// surer: the first walk to reach a node gives its grade and distance.
	best := map[string]*Dependent{}
	dispatch := map[string]bool{}
	for _, limit := range []graph.Grade{graph.Bound, graph.Declared, graph.Inferred, graph.Ambiguous} {
		dist := map[string]int{}
		via := map[string]string{}
		var frontier []string
		for id := range seed {
			dist[id] = 0
			frontier = append(frontier, id)
		}
		slices.Sort(frontier)
		for hop := 1; len(frontier) > 0; hop++ {
			var next []string
			// A method's callers through an interface or supertype method it implements depend
			// on it too: the interface method stands beside it at its distance (not itself a
			// dependent), and its uses are the next hop.
			var through []string
			for up := slices.Clone(frontier); len(up) > 0; up = up[1:] {
				id := up[0]
				for _, e := range g.Outgoing(id, graph.RelOverrides) {
					if limit.Stronger(e.Grade) {
						continue
					}
					if _, seen := dist[e.To]; !seen {
						dist[e.To], via[e.To] = dist[id], id
						dispatch[e.To] = true
						through = append(through, e.To)
						up = append(up, e.To)
					}
				}
			}
			for _, id := range append(frontier, through...) {
				for _, e := range g.Incoming(id) {
					if !follow(e.Rel) || limit.Stronger(e.Grade) {
						continue
					}
					if dispatch[id] && (e.Rel == graph.RelOverrides || e.Rel == graph.RelImplements) {
						continue // another implementation of the interface method does not depend on this one
					}
					if _, seen := dist[e.From]; seen {
						continue
					}
					if hop > maxHops {
						r.Cut = true
						if n, ok := g.Node(e.From); !ok || !TestPath(n.File) {
							r.cutMain = true
						}
						continue
					}
					dist[e.From] = hop
					via[e.From] = id
					next = append(next, e.From)
				}
			}
			frontier = next
		}
		for id, d := range dist {
			if d == 0 || best[id] != nil || dispatch[id] {
				continue
			}
			n, _ := g.Node(id)
			dep := &Dependent{Node: n, Hops: d, Grade: limit, Via: via[id]}
			if dispatch[dep.Via] {
				dep.Through = dep.Via
				if r.through == nil {
					r.through = map[string]string{}
				}
				if n, ok := g.Node(dep.Via); ok {
					r.through[dep.Via] = n.Label()
				}
			}
			best[id] = dep
		}
	}
	files := map[string]bool{}
	for _, d := range best {
		r.Dependents = append(r.Dependents, *d)
		if d.Node.File == "" || !g.NoBuild(d.Node.File) {
			r.Tally.Add(d.Grade) // a holder no build compiles is no compiled caller (Usages)
			if !TestPath(d.Node.File) {
				r.mainTally.Add(d.Grade)
			}
		}
		if d.Node.File != "" {
			files[d.Node.File] = true
		}
	}
	slices.SortFunc(r.Dependents, func(a, b Dependent) int {
		return cmp.Or(cmp.Compare(a.Hops, b.Hops), cmp.Compare(a.Grade, b.Grade), strings.Compare(a.Node.Label(), b.Node.Label()),
			strings.Compare(a.Node.ID, b.Node.ID))
	})
	r.Coverage, r.gaps = codeCoverage(g)
	for _, m := range asked {
		for _, e := range g.Outgoing(m, graph.RelOverrides) {
			if n, ok := g.Node(e.To); ok && !n.Declared() {
				r.gaps.outside = append(r.gaps.outside, e.To)
			}
		}
	}
	for _, s := range r.Seeds {
		r.gaps.anchors = r.gaps.anchors || s.Type == graph.AnchorNode
		r.gaps.dispatch = r.gaps.dispatch || s.Kind == graph.KindMethod
	}
	if !r.gaps.anchors {
		r.gaps.addOutlineUnsearched(&r.Coverage, g)
	}
	r.gaps.hide(r.Seeds)
	r.gaps.noteUnlisted(g, r.Seeds, nil)
	r.gaps.elsewhere = g.WrittenElsewhere(r.Seeds...)
	for _, d := range r.Dependents {
		r.gaps.hide([]graph.Node{d.Node})
		r.gaps.noteUnlisted(g, []graph.Node{d.Node}, nil)
	}
	r.Complete = len(r.Seeds) > 0 && !r.Cut && !r.gaps.doubted() && r.Tally.CompleteOver(r.Coverage)
	return r
}

// Completeness is the answer's completeness line, as UsagesResult's: "" when nothing was found to
// follow.
func (r ImpactResult) Completeness() string {
	if len(r.Seeds) == 0 {
		return ""
	}
	what := "depend on it"
	if r.Calls {
		what = "call it"
	}
	return completeness(r.Tally, r.Coverage, r.gaps, what)
}

// Text renders the dependents by hop under a budget of tokens.
func (r ImpactResult) Text(budget int) string {
	if len(r.Seeds) == 0 {
		return notFound(strings.Join(r.Query, ", "), r.Closest)
	}
	files := map[string]bool{}
	deepest := 0
	for _, d := range r.Dependents {
		files[d.Node.File] = true
		deepest = max(deepest, d.Hops)
	}
	subject := r.Seeds[0].Label()
	if len(r.Query) > 1 {
		subject = strings.Join(r.Query, ", ")
	} else if r.several > 0 {
		subject = fmt.Sprintf("%s (%d declarations of that name, taken together)", r.Query[0], r.several)
	}
	// A test reaches the change only to check it: the main sources' dependents come first, and the
	// tests' after them, so that a budget too small for both cuts the tests (said by count, with
	// the budget that shows them) and never the answer to what the change reaches in the program.
	var mains, tests []Dependent
	for _, d := range r.Dependents {
		if TestPath(d.Node.File) {
			tests = append(tests, d)
		} else {
			mains = append(mains, d)
		}
	}
	head := fmt.Sprintf("Everything that reaches %s: %s in %s", subject, count(len(r.Dependents), "dependent"), count(len(files), "file"))
	if r.Calls {
		head = fmt.Sprintf("Every caller that reaches %s: %d in %s", subject, len(r.Dependents), count(len(files), "file"))
	}
	if len(tests) > 0 || r.Calls {
		head += fmt.Sprintf(" (%d in main sources, %d in tests)", len(mains), len(tests))
	}
	if r.Cut && !r.cutMain {
		head += fmt.Sprintf(", stopped at %d hops: more tests lie beyond, raise max_hops for them.", r.MaxHops)
	} else if r.Cut {
		head += fmt.Sprintf(", stopped at %d hops: more lie beyond, raise max_hops for them.", r.MaxHops)
	} else if r.Complete {
		head += fmt.Sprintf(", every one: the chain ends after %s.", count(deepest, "hop"))
	} else {
		head += fmt.Sprintf(", as far as the facts reach: the chain ends after %s.", count(deepest, "hop"))
	}
	lines := []string{head, r.Completeness()}
	if len(r.Dependents) == 0 {
		none := "No dependent found."
		if r.Tally.CompleteOver(r.Coverage) && !r.gaps.doubted() {
			none = "Nothing depends on it."
		}
		return strings.Join(append(lines, none), "\n")
	}
	labels := map[string]string{}
	for _, s := range r.Seeds {
		labels[s.ID] = s.Label()
	}
	for _, d := range r.Dependents {
		labels[d.Node.ID] = d.Node.Label()
	}
	rows := func(deps []Dependent, prefix string) []string {
		var out []string
		hop := 0
		for _, d := range deps {
			if d.Hops != hop {
				hop = d.Hops
				if hop == 1 && r.Calls {
					out = append(out, "  "+prefix+"hop 1 (calls it directly):")
				} else if hop == 1 {
					out = append(out, "  "+prefix+"hop 1 (uses it directly):")
				} else {
					out = append(out, fmt.Sprintf("  %shop %d:", prefix, hop))
				}
			}
			row := "  " + d.Node.Label() + "  " + location(d.Node)
			if d.Through != "" {
				row += "  -> " + r.through[d.Through] + " (through the interface)"
			} else if v, ok := labels[d.Via]; ok && d.Hops > 1 {
				row += "  -> " + v
			}
			out = append(out, row+mark(d.Grade))
		}
		return out
	}
	mainRows := rows(mains, "")
	testPrefix := ""
	if len(mains) > 0 {
		testPrefix = "tests, "
	}
	testRows := rows(tests, testPrefix)
	budget = budgetOr(budget)
	whole := slices.Concat(lines, mainRows, testRows)
	size := len(whole) - 1
	for _, l := range whole {
		size += len(l)
	}
	if size <= graph.BudgetBytes(budget) || len(mains) == 0 || len(tests) == 0 {
		return graph.CutLines(whole, budget, "Raise the budget, or lower max_hops.")
	}
	// Past the budget with both: every main source's dependent, the tests by count.
	noun := "dependent"
	if r.Calls {
		noun = "caller"
	}
	testFiles := map[string]bool{}
	for _, d := range tests {
		testFiles[d.Node.File] = true
	}
	need := (size+2)/graph.CharsPerToken + 1
	part := fmt.Sprintf("Shown in part: the %d in main sources", len(mains))
	if !r.Complete && !r.cutMain && !r.gaps.anchors && len(r.gaps.hidden) == 0 && r.mainTally.CompleteOver(r.Coverage) {
		// What keeps the whole from complete is in the tests: the main sources' part is.
		part += fmt.Sprintf(", every one (each edge to them bound or declared, the chain ends after %s)", count(mains[len(mains)-1].Hops, "hop"))
	}
	lines = append(lines, fmt.Sprintf("%s; the %s in tests (%s) %s left out for the %d-token budget: token_budget=%d (CLI: --budget %d) lists them too.",
		part, count(len(tests), noun), count(len(testFiles), "file"), map[bool]string{true: "is", false: "are"}[len(tests) == 1],
		budget, need, need))
	return graph.CutLines(append(lines, mainRows...), budget, "Raise the budget, or lower max_hops.")
}
