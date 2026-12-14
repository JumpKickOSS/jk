package refactor

import (
	"context"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/protocol"
)

// A pack whose exact tier keeps the compiler state of its last answer can prove a refactoring's
// change in place of the member's build (protocol.RefactorRules.Proves): once the change is written
// it compares the tree after with that state, which was the tree before. A change it proves is kept
// with no build and no tests; one it refutes is restored; one it cannot tell is proven by the build,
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
		return proof{ok: true, untested: true, checked: pr.Said}, true
	case pr.Verdict == protocol.ProofRefuted:
		return proof{fail: failure{why: "after " + what + " " + pr.Why}}, true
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
// proof): the graph after the edits, settled, holds what check requires of it, and every edited
// file the compiler read whole before it still reads whole (checkedClean). why says how it does not.
func (e *Engine) graphProof(ctx context.Context, dir string, before *graph.Graph, root string, touched []string, check func(g *graph.Graph) (bool, string)) (bool, string, error) {
	after, err := e.cfg.Graphs.Settled(ctx, dir)
	if err != nil {
		return false, "", err
	}
	proven, why := check(after.Graph)
	if proven {
		proven, why = checkedClean(before, after.Graph, touched, after.Stopped, fileReader(root))
	}
	return proven, why, nil
}
