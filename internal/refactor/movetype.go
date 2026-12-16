package refactor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// A rename of a type to a qualified name in another namespace ("stock.Inventory") moves the type
// there, where its pack's rules say it does (protocol.RefactorRules.TypeMoves): what moves with
// it, where it lands and every edit the move needs are the pack's answer, from the compiler state
// its exact tier reads (the declarations, the files it writes new, moves whole or leaves with
// nothing to declare, the qualifiers and imports at every use), or a refusal that says why. The
// change is written with an undo record and proven by a build of every member it touched, as a
// file move's is, and restored when the build fails.

// typeMoveAsked is planRename's answer to a qualified new name for a type whose pack moves types:
// not a refusal, the rename is a type move.
type typeMoveAsked struct{ node graph.Node }

func (t *typeMoveAsked) Error() string { return "a type move: " + t.node.ID }

// typeMover is the graph service as a type move asks it (graphsvc.Service).
type typeMover interface {
	OwnerOf(ctx context.Context, dir, p string) (graphsvc.FileOwner, error)
	MoveTypeEdits(ctx context.Context, dir, member, pack string, mv protocol.TypeMove) (protocol.ExtractResult, error)
}

// moveType moves the type n to r.To through its pack.
func (e *Engine) moveType(ctx context.Context, r tools.RefactorRequest, v graphsvc.View, n graph.Node, start time.Time) (string, error) {
	tm, ok := e.cfg.Graphs.(typeMover)
	if !ok {
		return "", refuse("Nothing was moved: this daemon cannot ask its packs what a type move edits; move %s by hand.", r.Address)
	}
	root := v.Root
	own, err := tm.OwnerOf(ctx, r.Dir, n.File)
	if err != nil {
		return "", err
	}
	if own.Pack == "" || own.Rules == nil || !own.Rules.TypeMoves {
		return "", refuse("Nothing was moved: no pack of %s moves %s's types; move it by hand.", orRoot(own.Member), n.File)
	}
	res, err := tm.MoveTypeEdits(ctx, r.Dir, own.Member, own.Pack, protocol.TypeMove{Symbol: n.ID, File: n.File, To: strings.TrimSpace(r.To)})
	if err != nil {
		return "", refuse("Nothing was moved: the %s pack could not say what the move edits (%v).", own.Pack, err)
	}
	for _, d := range res.Diagnostics {
		if d.Severity == protocol.SeverityError {
			return "", refuse("Nothing was moved: %s", d.Message)
		}
	}
	edits, err := moveEdits(root, res.Edits)
	if err != nil {
		return "", err
	}
	var moves []Move
	for _, m := range res.Moves {
		from, to := inside(m.From), inside(m.To)
		if from == "" || to == "" {
			return "", refuse("Nothing was moved: the pack asked to move %s to %s, outside the workspace.", m.From, m.To)
		}
		moves = append(moves, Move{From: from, To: to})
	}
	creates := map[string]string{}
	for _, c := range res.Creates {
		p := inside(c.Path)
		if p == "" {
			return "", refuse("Nothing was moved: the pack asked to write %s, outside the workspace.", c.Path)
		}
		creates[p] = c.Text
	}
	var deletes []string
	for _, d := range res.Deletes {
		p := inside(d)
		if p == "" {
			return "", refuse("Nothing was moved: the pack asked to delete %s, outside the workspace.", d)
		}
		deletes = append(deletes, p)
	}
	if len(edits)+len(moves)+len(creates) == 0 {
		return "", refuse("Nothing was moved: the %s pack answered no change for moving %s to %s.", own.Pack, r.Address, r.To)
	}
	touched := touchedPaths(edits, moves)
	touched = append(touched, slices.Collect(maps.Keys(creates))...)
	ms := members(own.Members, touched)
	var failed *tools.Run
	out, err := e.attempt(ctx, trial{r: r, root: root, members: own.Members, edits: edits, moves: moves, creates: creates, deletes: deletes,
		prove: func(ctx context.Context, written map[string][]Edit, _ []Candidate) (proof, error) {
			run, err := e.build(ctx, r, ms)
			if err != nil {
				return proof{}, err
			}
			if !run.Success() {
				failed = &run
				return proof{fail: e.buildFailure(ctx, run, "the move")}, nil
			}
			failed = nil
			return proof{ok: true, checked: fmt.Sprintf("build #%d of %s passed", run.BuildNumber, strings.Join(orRootAll(ms), ", "))}, nil
		}})
	if err != nil {
		var ref *refusal
		if errors.As(err, &ref) && failed != nil && !failed.Cancelled() {
			if run, berr := e.build(ctx, r, ms); berr == nil && !run.Success() {
				return "", refuse("Nothing was moved: %s does not build without the move either, so every file was restored; fix this first:\n%s", strings.Join(orRootAll(ms), ", "), e.failText(ctx, run))
			}
		}
		return "", err
	}
	body := typeMoveSummary(r.Address, r.To, edits, moves, creates, deletes, res.Notes)
	if err := writePending(e.stateDir(root), &pending{Address: normAddress(r.Address), To: r.To, Said: body, At: time.Now()}); err != nil {
		e.log.Warn("refactor: keeping the move's answer", "err", err)
	}
	return out.render(body, nil, start, "", "Not searched: strings, names built at run time, files no build of this platform compiles."), nil
}

// inside is p cleaned, or "" when it leaves the workspace.
func inside(p string) string {
	p = path.Clean(strings.ReplaceAll(p, `\`, "/"))
	if p == "." || p == ".." || strings.HasPrefix(p, "../") || path.IsAbs(p) {
		return ""
	}
	return p
}

func orRootAll(ms []string) []string {
	if len(ms) == 0 {
		return []string{"the workspace"}
	}
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = orRoot(m)
	}
	return out
}

// typeMoveSummary is a type move's answer body: what moved where, the pack's notes, and each file
// with the lines edited (a moved file under its new path), written new or deleted.
func typeMoveSummary(address, to string, edits map[string][]Edit, moves []Move, creates map[string]string, deletes []string, notes []string) []string {
	n := 0
	for _, es := range edits {
		n += len(es)
	}
	files := len(edits) + len(creates) + len(deletes)
	for _, m := range moves {
		if _, ok := edits[m.From]; !ok {
			files++
		}
	}
	out := []string{fmt.Sprintf("Moved %s to %s: %d edit%s, %d file%s changed.", address, to, n, plural(n), files, plural(files))}
	out = append(out, notes...)
	moved := map[string]string{}
	for _, m := range moves {
		moved[m.From] = m.To
	}
	var lines []string
	for p, es := range edits {
		var ls []string
		for _, e := range es {
			if l := fmt.Sprint(e.Span.Start.Line); !slices.Contains(ls, l) {
				ls = append(ls, l)
			}
		}
		if to, ok := moved[p]; ok {
			lines = append(lines, "  "+to+":"+strings.Join(ls, ",")+" (from "+p+")")
			continue
		}
		lines = append(lines, "  "+p+":"+strings.Join(ls, ","))
	}
	for _, m := range moves {
		if _, ok := edits[m.From]; !ok {
			lines = append(lines, "  "+m.To+" (from "+m.From+")")
		}
	}
	for p := range creates {
		lines = append(lines, "  "+p+" (new)")
	}
	for _, p := range deletes {
		lines = append(lines, "  "+p+" (deleted: nothing left in it)")
	}
	slices.Sort(lines)
	return append(out, lines...)
}
