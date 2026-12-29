package refactor

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/graph/textuse"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/internal/osfile"
)

// A project may not build before a refactoring: a package half written, a tool missing. A failed
// build after the edits then says nothing by itself. The refactoring is judged by what the edits
// add: the build of the tree without them (standing) and the one with them are compared, and a
// change that adds no error, whose files the type checker read whole before and after, is kept, and
// says that the project did not build before. What a package that does not type-check does with the
// name is another matter: the compiler does not say all of it, so nothing is edited there or where
// such a package writes the name (halfRead).

// standing is a build of the tree without the change, and the members it built (none: every one).
type standing struct {
	run     tools.Run
	members []string
}

// covers reports whether s built every one of members (none: every member there is).
func (s *standing) covers(members []string) bool {
	switch {
	case s == nil:
		return false
	case len(s.members) == 0:
		return true
	}
	return len(members) > 0 && !slices.ContainsFunc(members, func(m string) bool { return !slices.Contains(s.members, m) })
}

// failed reports whether s is a build that failed.
func (s *standing) failed() bool { return s != nil && !s.run.Success() }

// tried writes a change (put) and proves it (prove). Where the build after it fails and no build of
// the tree without it says whether that failed too, the change is undone, the tree is built without
// it, and the change is written and proven again unless it added an error. A change that did not
// prove may be undone already: its undo says the same again.
func (e *call) tried(ctx context.Context, r tools.RefactorRequest, c check, ch changed, put func() (*undoRec, error)) (*undoRec, proof, error) {
	u, err := put()
	if err != nil {
		return nil, proof{}, err
	}
	e.keep(u)
	pr, err := e.prove(ctx, r, c, ch)
	if err != nil || pr.ok || pr.unjudged == nil || !u.undo().whole() {
		return u, pr, err
	}
	run, err := e.build(ctx, r, pr.unjudged.members)
	if err != nil {
		return u, pr, err
	}
	if run.Cancelled() {
		pr.fail.cancelled = true
		pr.fail.why += ", and the build of the tree without it, which says whether that failed too, was cancelled before it finished"
		return u, pr, nil
	}
	e.before = &standing{run: run, members: pr.unjudged.members}
	if judged := e.judged(ctx, c, ch, *pr.unjudged, pr.run); !judged.ok {
		return u, judged, nil
	}
	e.log.Info("refactor: the project did not build before the change either, writing it again", "build", run.BuildNumber)
	e.wrote = slices.DeleteFunc(e.wrote, func(w *undoRec) bool { return w == u })
	if u, err = put(); err != nil {
		return nil, proof{}, err
	}
	e.keep(u)
	pr, err = e.prove(ctx, r, c, ch)
	return u, pr, err
}

// judged is the proof of a change after which run, a build of scope, failed: by the errors it added
// to the ones the tree without it had.
func (e *call) judged(ctx context.Context, c check, ch changed, scope buildScope, run tools.Run) proof {
	f := e.buildFailure(ctx, run, c.what)
	switch {
	case run.Cancelled():
		return proof{fail: f, run: run}
	case !e.before.covers(scope.members):
		return proof{fail: f, run: run, unjudged: &scope}
	case !e.before.failed():
		return proof{fail: f, run: run}
	}
	fresh, told := added(c.v.Root, e.before.run, run, ch.edits)
	switch {
	case !told:
		f.why += fmt.Sprintf(", as it did before %s (build #%d), and one of the two names no error to compare them by", c.what, e.before.run.BuildNumber)
		return proof{fail: f, run: run}
	case len(fresh) > 0:
		f.why += fmt.Sprintf(" with %s it did not have before (build #%d failed already), the first %s", count(len(fresh), "error"), e.before.run.BuildNumber, findingSaid(c.v.Root, fresh[0]))
		f.at = nil
		for _, x := range fresh {
			f.at = append(f.at, place{path: x.File, line: x.Line, col: byteCol(x.File, x.Line, x.Col)})
		}
		return proof{fail: f, run: run}
	}
	if h := readHalf(c.v, ch.were(), c.names, true); h.any() {
		f.why += fmt.Sprintf(", as it did before %s, and %s (fix that first)", c.what, h.why())
		return proof{fail: f, run: run}
	}
	had := errorsOf(e.before.run)
	return proof{ok: true, run: run, stood: true, checked: fmt.Sprintf("the project did not build before %s either (%s, the first %s), and build #%d after %s has no error that it did not have",
		c.what, count(len(had), "error"), findingSaid(c.v.Root, had[0]), run.BuildNumber, c.what)}
}

// were are the files ch wrote, as they were named before it.
func (ch changed) were() []string {
	out := slices.Clone(ch.paths)
	for i, p := range out {
		for _, m := range ch.moves {
			if m.To == p {
				out[i] = m.From
			}
		}
	}
	return out
}

// errorsOf is run's errors.
func errorsOf(run tools.Run) []tools.Finding {
	return slices.DeleteFunc(slices.Clone(run.Findings), func(f tools.Finding) bool { return !f.Error })
}

// findingSaid is f as an answer names it.
func findingSaid(root string, f tools.Finding) string {
	if f.File == "" {
		return clip(f.Message, shownClip)
	}
	return fmt.Sprintf("%s:%d: %s", inRoot(root, f.File), f.Line, clip(f.Message, shownClip))
}

// inRoot is file, absolute as a compiler names it, relative to root; as it is where it is not in it.
func inRoot(root, file string) string {
	if rel, err := filepath.Rel(osfile.RealPath(root), osfile.RealPath(file)); err == nil && filepath.IsLocal(rel) {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(file)
}

// added is the errors of after that before did not have, by file and message: an edit moves lines,
// and a message writes a renamed name as it is now. told is false when one of the two names none,
// which leaves nothing to compare.
func added(root string, before, after tools.Run, edits map[string][]Edit) (fresh []tools.Finding, told bool) {
	was, now := errorsOf(before), errorsOf(after)
	if len(was) == 0 || len(now) == 0 {
		return nil, false
	}
	words := map[string]bool{}
	for _, es := range edits {
		for _, x := range es {
			if isWord(x.Old) && isWord(x.New) {
				words[x.Old], words[x.New] = true, true
			}
		}
	}
	key := func(f tools.Finding) string {
		var b strings.Builder
		for m := f.Message; m != ""; {
			i := 0
			for i < len(m) && (textuse.NameByte(m[i]) || m[i] >= 0x80) {
				i++
			}
			switch {
			case i == 0:
				b.WriteByte(m[0])
				m = m[1:]
				continue
			case words[m[:i]]:
				b.WriteByte(0)
			default:
				b.WriteString(m[:i])
			}
			m = m[i:]
		}
		return inRoot(root, f.File) + "\x00" + b.String()
	}
	had := map[string]int{}
	for _, f := range was {
		had[key(f)]++
	}
	for _, f := range now {
		k := key(f)
		if had[k]--; had[k] < 0 {
			fresh = append(fresh, f)
		}
	}
	return fresh, true
}

// isWord reports whether s is one name.
func isWord(s string) bool {
	for i := range len(s) {
		if !textuse.NameByte(s[i]) && s[i] < 0x80 {
			return false
		}
	}
	return s != ""
}

// half is what the type checker did not read whole that a change needs.
type half struct {
	touched string   // a file it did not read whole, of a package the change edits ("" for none)
	uses    []string // places ("file:line") that write a name where it did not bind it
	files   []string // their files
}

func (h half) any() bool { return h.touched != "" || len(h.uses) > 0 }

// why says it, a clause.
func (h half) why() string {
	if h.touched != "" {
		return h.touched + " does not type-check, so what its package does with the name is not known whole"
	}
	return firstPaths(h.uses, 5) + map[bool]string{true: " writes", false: " write"}[len(h.uses) == 1] +
		" the name in a package that does not type-check, or uses one that does not, so whether it is a use is not known"
}

// readHalf is what the graph of v does not say whole of a change to files paths and of names: a file
// that does not type-check beside one of paths (files of one directory are one package, or may be),
// and each place that writes one of names, bound to nothing, in such a package or in one that uses it,
// directly or through others (a type that is not known takes the errors with it: a member of it is
// neither bound nor a problem). A comment or a string is no use. Projects of their own are [apartOf]'s. With
// unread, a file that a build compiles and that has no exact facts is one that does not type-check.
func readHalf(v graphsvc.View, paths, names []string, unread bool) half {
	exts := map[string]bool{}
	for _, p := range paths {
		exts[path.Ext(p)] = true
	}
	built, ps := builtMembers(v), &projects{v: v, dirs: map[string]string{}}
	bad, dirs := map[string]string{}, map[string][]string{}
	v.Graph.Nodes(func(n graph.Node) bool {
		if n.Type != graph.FileNode || !exts[path.Ext(n.File)] || !built(n.File) {
			return true
		}
		if own, err := ps.of(n.File); err == nil && own != "" {
			return true
		}
		d := path.Dir(n.File)
		dirs[d] = append(dirs[d], n.File)
		if n.Tier == graph.Exact && n.Partial || n.Tier != graph.Exact && unread {
			if bad[d] == "" || n.File < bad[d] {
				bad[d] = n.File
			}
		}
		return true
	})
	if len(bad) == 0 {
		return half{}
	}
	var h half
	for _, p := range paths {
		if h.touched == "" {
			h.touched = bad[path.Dir(p)]
		}
	}
	reaches := map[string]bool{} // by directory: whether it is bad, or uses one that is
	var reach func(d string) bool
	reach = func(d string) bool {
		if got, ok := reaches[d]; ok {
			return got
		}
		reaches[d] = bad[d] != ""
		for _, f := range dirs[d] {
			if reaches[d] {
				break
			}
			for _, x := range v.Graph.FileEdges(f) {
				if to, ok := v.Graph.Node(x.To); ok && to.File != "" && path.Dir(to.File) != d && reach(path.Dir(to.File)) {
					reaches[d] = true
					break
				}
			}
		}
		return reaches[d]
	}
	for _, d := range slices.Sorted(maps.Keys(dirs)) {
		slices.Sort(dirs[d])
		for _, f := range dirs[d] {
			if ls := unbound(v.Graph, v.Root, f, names); len(ls) > 0 && reach(d) {
				h.files = append(h.files, f)
				for _, l := range ls {
					h.uses = append(h.uses, fmt.Sprintf("%s:%d", f, l))
				}
			}
		}
	}
	return h
}

// unbound is the lines of file p on which one of names stands as a word that the graph binds to no
// declaration, outside comments and strings.
func unbound(g *graph.Graph, root, p string, names []string) []int {
	b := textuse.Read(root, p)
	if b == nil || !slices.ContainsFunc(names, func(w string) bool { return w != "" && bytes.Contains(b, []byte(w)) }) {
		return nil
	}
	edges, decls := g.FileEdges(p), g.FileDecls(p)
	var out []int
	block := false
	for i, l := range bytes.Split(b, []byte("\n")) {
		var comment []bool
		comment, block = commentBytes(l, block)
		for _, w := range names {
			for off := 0; w != ""; {
				j := bytes.Index(l[off:], []byte(w))
				if j < 0 {
					break
				}
				s, e := off+j, off+j+len(w)
				off = e
				if s > 0 && (textuse.NameByte(l[s-1]) || l[s-1] >= 0x80) || e < len(l) && (textuse.NameByte(l[e]) || l[e] >= 0x80) || comment != nil && comment[s] || quoted(l[:s]) {
					continue
				}
				span := graph.SpanOn(i+1, s+1, e+1)
				bound := slices.ContainsFunc(edges, func(x graph.Edge) bool { return x.Grade == graph.Bound && x.Span == span }) ||
					slices.ContainsFunc(decls, func(n graph.Node) bool { return n.Span == span })
				if !bound && !slices.Contains(out, i+1) {
					out = append(out, i+1)
				}
			}
		}
	}
	return out
}

// quoted reports whether l, a line up to a place, leaves a string open there.
func quoted(l []byte) bool {
	var open byte
	for i := 0; i < len(l); i++ {
		switch c := l[i]; {
		case open != 0 && c == '\\' && open != '`':
			i++
		case open == c:
			open = 0
		case open == 0 && (c == '"' || c == '`'):
			open = c
		}
	}
	return open != 0
}

// standsApart refuses, before anything is planned, where the workspace does not build and what the
// request names cannot be known whole: the facts of a member are missing or old, or a package that
// declares or writes the name does not type-check. A refactoring of anything else goes on.
func (e *call) standsApart(ctx context.Context, r tools.RefactorRequest, v graphsvc.View, sc buildScope) error {
	if !e.before.failed() {
		return nil
	}
	if !e.freshFor(v, sc.members) {
		return e.notExact(ctx, e.before.run)
	}
	var paths []string
	for _, a := range strings.Split(r.Address, ",") {
		nodes, _ := query.Resolve(v.Graph, normAddress(a))
		for _, n := range nodes {
			if n.File != "" {
				paths = append(paths, n.File)
			}
		}
	}
	if len(paths) == 0 {
		return nil // the plan says what the address is not
	}
	if h := readHalf(v, paths, bareNames(r.Address, ""), true); h.any() {
		return refuse("%s: %s; fix this first:\n%s", notBuildingWhy, h.why(), e.failText(ctx, e.before.run))
	}
	return nil
}

// freshFor reports whether v's exact facts of members are those of the files as they are.
func (e *Engine) freshFor(v graphsvc.View, members []string) bool {
	var noBuild func(string) bool
	if e.cfg.NoBuild != nil {
		noBuild = func(p string) bool { return e.cfg.NoBuild(v.Root, p) }
	}
	return v.FreshFor(members, noBuild) && hasExact(v)
}

// stoodWhole reports whether, after a change to a project that did not build before it, the type
// checker read again whole every file the change wrote that it can read, and its members' facts are
// of the files as they are: no passing build says so then.
func (e *Engine) stoodWhole(before, after graphsvc.View, scope buildScope, ch changed) (bool, string) {
	for i, was := range ch.were() {
		p := ch.paths[i]
		old, known := before.Graph.Node(graph.FileID(was))
		if known && old.Tier != graph.Exact {
			continue // a document, a template: nothing type-checks it
		}
		if now, ok := after.Graph.Node(graph.FileID(p)); !ok || now.Tier != graph.Exact || now.Partial {
			return false, "the type checker did not read " + p + " whole after it, and the project does not build"
		}
	}
	if !e.freshFor(after, scope.members) {
		return false, "the type checker did not read all of it again, and the project does not build"
	}
	return true, ""
}
