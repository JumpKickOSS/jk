package refactor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// A pack whose exact tier keeps the compiler state of its last answer can prove a refactoring's
// change in place of the member's build (protocol.RefactorRules.Proves): once the change is written
// it compares the tree after with that state, which was the tree before. A change it proves is kept
// with no build; one it refutes is restored; one it cannot tell is proven by the build,
// as without it. Only a change of one member's files is asked: a build of several members also
// builds what one reads of another (its compiled output), which no one member's compiler state holds.

// changeProver is the graph service asking a pack to prove a written change
// (graphsvc.Service.Prove).
type changeProver interface {
	Prove(ctx context.Context, dir, member, pack string, ch protocol.Change) (protocol.Proof, error)
}

// packProof asks pack to prove the change of member's files edits and moves made, written. decided
// is false when the pack cannot tell, or cannot be asked: the build proves it then. A refuted
// change's failure says why, after what ("the edits").
func (e *Engine) packProof(ctx context.Context, dir, member, pack, what string, edits map[string][]Edit, moves []Move) (p proof, decided bool) {
	cp, ok := e.cfg.Graphs.(changeProver)
	if !ok || pack == "" {
		return proof{}, false
	}
	pr, err := cp.Prove(ctx, dir, member, pack, change(edits, moves))
	switch {
	case err != nil:
		if ctx.Err() != nil {
			return proof{}, false
		}
		e.log.Info("refactor: the pack's proof failed, building", "pack", pack, "err", err)
	case pr.Verdict == protocol.ProofProven:
		return proof{ok: true, checked: pr.Said}, true
	case pr.Verdict == protocol.ProofRefuted:
		f := failure{why: "after " + what + " " + pr.Why}
		for _, d := range pr.Errors {
			if d.Location != nil {
				f.at = append(f.at, place{path: d.Location.File, line: d.Location.Line, col: d.Location.Col})
			}
		}
		return proof{fail: f}, true
	default:
		e.log.Info("refactor: the pack cannot prove the change, building", "pack", pack, "why", pr.Why)
	}
	return proof{}, false
}

// change is edits and moves as the pack contract carries them, in a stable order.
func change(edits map[string][]Edit, moves []Move) protocol.Change {
	var ch protocol.Change
	paths := make([]string, 0, len(edits))
	for p := range edits {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		for _, x := range edits[p] {
			ch.Edits = append(ch.Edits, protocol.SpanEdit{Path: p, Line: x.Span.Start.Line, Col: x.Span.Start.Col,
				EndLine: x.Span.End.Line, EndCol: x.Span.End.Col, Old: x.Old, New: x.New})
		}
	}
	for _, m := range moves {
		ch.Moves = append(ch.Moves, protocol.PathMove{From: m.From, To: m.To})
	}
	return ch
}

// proverOf is the member and pack that prove a change of the declaration id in place of a build of
// members (nil: every member of the workspace): the one member's pack whose rules are id's
// language's and say it proves. ok is false when a build must prove it: the build covers several
// members, or the member's pack does not prove.
func proverOf(v graphsvc.View, members []string, id string) (member, pack string, ok bool) {
	if members == nil {
		for _, m := range v.Members {
			members = append(members, m.Dir)
		}
	}
	if len(members) != 1 {
		return "", "", false
	}
	scheme, _, _ := strings.Cut(id, " ")
	for _, m := range v.Members {
		if m.Dir != members[0] {
			continue
		}
		for _, pk := range m.Packs {
			if r := v.Refactor[pk]; r != nil && r.Proves && slices.Contains(r.Schemes, scheme) {
				return m.Dir, pk, true
			}
		}
	}
	return "", "", false
}

// check is what a refactoring's proof is made of: what the tree was, what is asked of it after the
// change, and how the answer says it. It decides nothing by itself: [call.prove] is the one road
// every refactoring's proof takes, whatever built it, and no field turns off what it reads.
type check struct {
	v     graphsvc.View // the tree before the change
	what  string        // the change in words ("the edits", "the move")
	names []string      // what a use of what changed spells
	ids   []string      // the declarations that changed, as they were
	scope buildScope    // the members a build proves it by; more when the change edits another's file
	// pack, when set, is the member and pack whose own proof stands for a build of members.
	pack func(members []string) (member, pack string, ok bool)
	// unbuilt says why no build proves the change ("no compiler reads the name"): the graph after
	// it alone does.
	unbuilt string
	// planned reports whether the graph after the change is as planned, else why not, a clause:
	// edits are the ones written, taken the candidates among them. Nil plans nothing of its own.
	planned func(g *graph.Graph, edits map[string][]Edit, taken []Candidate) (ok bool, why string)
	// built words a passed build of scope where it says more than that it passed.
	built func(run tools.Run, scope buildScope) string
	// found is what the graph after showed, after the build's or the pack's words.
	found string
}

// changed is a change as it was written.
type changed struct {
	edits map[string][]Edit
	taken []Candidate
	moves []Move
	// paths are the files it wrote, as they are named after it.
	paths []string
}

// prove proves a change as written: a build of the members it reaches (or their pack's proof)
// passes, and then, always, the graph after it, settled, is as planned, every file the compiler
// read whole before it it still reads whole ([checkedClean]), and what the build does not cover is
// said ([apartOf]). An error says nothing was judged; a graphUnread, that the build passed and the
// graph after it could not be read.
func (e *call) prove(ctx context.Context, r tools.RefactorRequest, c check, ch changed) (proof, error) {
	pr, passed, err := e.compiled(ctx, r, c, ch)
	if err != nil || !pr.ok {
		return pr, err
	}
	after, err := e.cfg.Graphs.Settled(ctx, r.Dir)
	if err != nil && pr.stood {
		return pr, err // no build passed: without the graph nothing proves it
	}
	if err != nil {
		return pr, &graphUnread{err}
	}
	ok, why := true, ""
	if c.planned != nil {
		ok, why = c.planned(after.Graph, ch.edits, ch.taken)
	}
	if ok {
		ok, why = checkedClean(c.v.Graph, after.Graph, ch.paths, ch.moves, after.Stopped, fileReader(c.v.Root))
	}
	if ok {
		ok, why = exactAgain(c.v, after, ch.paths)
	}
	if ok && pr.stood {
		ok, why = e.stoodWhole(c.v, after, e.scopeOf(c, ch), ch)
	}
	if !ok {
		return proof{fail: failure{why: passed + why}, run: pr.run}, nil
	}
	if c.unbuilt != "" {
		pr.checked = strings.TrimPrefix(c.found+"; "+pr.checked, "; ")
		return pr, nil
	}
	pr.checked += c.found
	if pr.apart, err = apartOf(c.v, after.Graph, ch.paths, c.names); err != nil {
		return pr, err
	}
	said, left := outsideOf(after, after.Graph.Aside(c.ids), c.elsewhere(), ch.paths, c.names)
	pr.apart += said
	pr.left = left
	if h := readHalf(c.v, ch.were(), c.names, false); len(h.uses) > 0 {
		// A build that passed did not compile them (tests).
		pr.apart += ". Not proven at " + firstPaths(h.uses, 5) + ": the name is written there in a package that did not type-check before " + c.what + " either"
		pr.left = append(slices.Clone(pr.left), h.files...)
	}
	pr.checked += pr.apart
	return pr, nil
}

// exactAgain reports whether the type checker read again the members holding paths, the files the
// change wrote: a pass that failed says nothing of what the change did to the files no build
// compiles (tests, other platforms' files), whose facts are then those of before it.
func exactAgain(before, after graphsvc.View, paths []string) (bool, string) {
	for _, m := range members(after.Members, paths) {
		if err := after.Failed[m]; err != "" && before.Failed[m] == "" {
			return false, "the type checker could not read " + m + " again (" + firstLine(err) + ")"
		}
	}
	return true, ""
}

// elsewhere are the places that write what changed in code no extractor reads, as they read now.
func (c check) elsewhere() []graph.Place {
	var ns []graph.Node
	for _, id := range c.ids {
		if n, ok := c.v.Graph.Node(id); ok {
			ns = append(ns, n)
		}
	}
	return c.v.Graph.WrittenElsewhere(ns...)
}

// outsideOf is what a proof says of the files outside the project's sources: aside, which write a
// name that changed and which no build compiles, elsewhere, the places that write it in code no
// extractor reads, the files answers count as unread that write one of
// names, and those of paths (the files edited) that the ignore files name; left are the ones not read.
func outsideOf(after graphsvc.View, aside []string, elsewhere []graph.Place, paths, names []string) (said string, left []string) {
	left = aside
	var out strings.Builder
	if n := len(aside); n > 0 {
		fmt.Fprintf(&out, ". Not read: %s, which %s the name; nothing a build compiles imports %s", firstPaths(aside, 5),
			map[bool]string{true: "writes", false: "write"}[n == 1], map[bool]string{true: "it", false: "them"}[n == 1])
	}
	if len(elsewhere) > 0 {
		fmt.Fprintf(&out, ". Not read: %s, where code jk does not read writes the name and may use it", query.Places(elsewhere))
		left = slices.Clone(left)
		for i := 0; i < len(elsewhere); {
			j := i
			for j < len(elsewhere) && elsewhere[j].File == elsewhere[i].File {
				j++
			}
			left = append(left, query.Places(elsewhere[i:j]))
			i = j
		}
	}
	var unread []string
	why := map[string]string{}
	for _, u := range after.Graph.Unread() {
		if !u.Unsearched && slices.ContainsFunc(paths, func(p string) bool { return path.Ext(p) == path.Ext(u.Path) }) {
			unread = append(unread, u.Path)
			why[u.Path] = u.Reason
		}
	}
	if hit := spelling(after.Root, unread, names); len(hit) > 0 {
		left = append(slices.Clone(left), hit...)
		fmt.Fprintf(&out, ". Not read: %s, which may use it (%s)", firstPaths(hit, 5), why[hit[0]])
	}
	if ig := slices.DeleteFunc(slices.Clone(paths), func(p string) bool { return !after.Ignored(p) }); len(ig) > 0 {
		slices.Sort(ig)
		fmt.Fprintf(&out, ". Edited though .gitignore names %s, as the compiler reads %s: %s; what generates %s must change too",
			map[bool]string{true: "it", false: "them"}[len(ig) == 1], map[bool]string{true: "it", false: "them"}[len(ig) == 1], firstPaths(ig, 5),
			map[bool]string{true: "it", false: "them"}[len(ig) == 1])
	}
	return out.String(), left
}

// firstPaths is paths joined by commas, the first n and the count of the rest.
func firstPaths(paths []string, n int) string {
	if len(paths) <= n {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(paths[:n], ", "), len(paths)-n)
}

// compiled is the first half of a proof, the compiler's: the pack's, or a build's. passed begins
// what the second half finds wrong.
func (e *call) compiled(ctx context.Context, r tools.RefactorRequest, c check, ch changed) (pr proof, passed string, err error) {
	if c.unbuilt != "" {
		return proof{ok: true, checked: c.unbuilt}, "", nil
	}
	scope := e.scopeOf(c, ch)
	if c.pack != nil {
		if m, pk, ok := c.pack(scope.members); ok {
			if pr, decided := e.packProof(ctx, r.Dir, m, pk, c.what, ch.edits, ch.moves); decided {
				return pr, "the project type-checks, but ", nil
			}
		}
	}
	run, err := e.build(ctx, r, scope.members)
	if err != nil {
		return proof{}, "", err
	}
	if !run.Success() {
		return e.judged(ctx, c, ch, scope, run), "the project did not build before " + c.what + " either, and ", nil
	}
	said := ""
	if c.built != nil {
		said = c.built(run, scope)
	} else {
		said = e.buildPassed(ctx, r, run, scope.describe())
	}
	return proof{ok: true, checked: said, run: run}, "the build passed, but ", nil
}

// scopeOf is the members whose build proves the change ch of c: every one where it edits a file
// outside c's scope (a candidate's).
func (e *call) scopeOf(c check, ch changed) buildScope {
	for _, m := range members(c.v.Members, ch.paths) {
		if c.scope.members != nil && !slices.Contains(c.scope.members, m) {
			return buildScope{}
		}
	}
	return c.scope
}

// notPlanned is a [check.planned] whose reasons are of the compiler's references.
func notPlanned(ok bool, why string) (bool, string) {
	return ok, "the compiler's references are not the planned ones (" + why + ")"
}

// projects finds the project of its own a path is in, if any: the nearest directory above it,
// below its member's, that holds a file the rules of a pack of the member's name
// (RefactorRules.Projects).
type projects struct {
	v    graphsvc.View
	dirs map[string]string // by directory: the project's, "" for the member's own
}

func (ps *projects) of(p string) (string, error) {
	m := memberDir(ps.v.Members, p)
	if m == "" {
		return "", nil
	}
	return ps.dir(path.Dir(p), m)
}

func (ps *projects) dir(d, member string) (string, error) {
	if d == member || d == "." {
		return "", nil
	}
	if at, ok := ps.dirs[d]; ok {
		return at, nil
	}
	for _, m := range ps.v.Members {
		if m.Dir != member {
			continue
		}
		for _, pk := range m.Packs {
			r := ps.v.Refactor[pk]
			if r == nil {
				continue
			}
			for _, name := range r.Projects {
				_, err := os.Lstat(filepath.Join(ps.v.Root, filepath.FromSlash(d), name))
				if err == nil {
					ps.dirs[d] = d
					return d, nil
				}
				if !errors.Is(err, fs.ErrNotExist) {
					return "", err
				}
			}
		}
	}
	at, err := ps.dir(path.Dir(d), member)
	if err == nil {
		ps.dirs[d] = at
	}
	return at, err
}

// apartOf is what a proof says of the projects its build did not cover, "" where the change
// reaches none: those it edited or whose files use what changed. One whose every such file the
// type checker read whole after the edits is proven by that; of another, whose file it did not
// read whole before the edits either, or not at all, the answer says it is not. A file neither
// edited nor read whole may use what changed when it spells one of names.
func apartOf(v graphsvc.View, after *graph.Graph, touched, names []string) (string, error) {
	ps := &projects{v: v, dirs: map[string]string{}}
	in := map[string]string{} // files the build did not cover, by path
	var unread []string
	var ferr error
	code := func(p string) bool { // of the language of what was edited
		return slices.ContainsFunc(touched, func(t string) bool { return path.Ext(t) == path.Ext(p) })
	}
	after.Nodes(func(n graph.Node) bool {
		if n.Type != graph.FileNode || !code(n.File) {
			return true
		}
		d, err := ps.of(n.File)
		if err != nil {
			ferr = err
			return false
		}
		if d == "" {
			return true
		}
		in[n.File] = d
		if (n.Tier != graph.Exact || n.Partial) && !after.NoBuild(n.File) {
			unread = append(unread, n.File)
		}
		return true
	})
	if ferr != nil || len(in) == 0 {
		return "", ferr
	}
	reached, not := map[string]bool{}, map[string]string{}
	for _, p := range touched {
		if d := in[p]; d != "" {
			reached[d] = true
		}
	}
	slices.Sort(unread)
	for _, p := range slices.Compact(append(spelling(v.Root, unread, names), slices.DeleteFunc(unread, func(p string) bool { return !slices.Contains(touched, p) })...)) {
		if d := in[p]; not[d] == "" {
			not[d] = p
			delete(reached, d)
		}
	}
	var out strings.Builder
	if ds := slices.Sorted(maps.Keys(reached)); len(ds) > 0 {
		fmt.Fprintf(&out, "; the build does not cover %s (%s), where the type checker alone read the edited files again and found no new problem", andList(ds),
			map[bool]string{true: "a project of its own", false: "projects of their own"}[len(ds) == 1])
	}
	for _, d := range slices.Sorted(maps.Keys(not)) {
		fmt.Fprintf(&out, ". Not proven in %s: it is a project of its own, which the build does not cover, and the type checker did not read %s whole; build it there", d, not[d])
	}
	return out.String(), nil
}
