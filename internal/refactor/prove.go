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
	"jumpkick.build/jk/internal/graphsvc"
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

// graphProof is the second half of a symbol's proof, after the compiler's (a build, or a pack's
// proof): the graph after the edits, settled, holds what check requires of it, and every file the
// compiler read whole before them it still reads whole (checkedClean). why says how it does not.
// apart is what the proof says of the projects its build did not cover ([apartOf]), names the ones
// a use of what changed spells.
func (e *Engine) graphProof(ctx context.Context, dir string, v graphsvc.View, touched, names []string, check func(g *graph.Graph) (bool, string)) (ok bool, why, apart string, err error) {
	after, err := e.cfg.Graphs.Settled(ctx, dir)
	if err != nil {
		return false, "", "", err
	}
	if ok, why = check(after.Graph); ok {
		ok, why = checkedClean(v.Graph, after.Graph, touched, after.Stopped, fileReader(v.Root))
	}
	if !ok {
		return false, why, "", nil
	}
	apart, err = apartOf(v, after.Graph, touched, names)
	return err == nil, "", apart, err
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
