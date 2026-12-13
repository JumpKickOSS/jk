package refactor

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
)

// rename is the rename tool: build, plan from exact facts, write with an undo record, build
// again, prove the compiler's references are the planned ones, and run the edited members' tests
// when asked. Any failure after the write undoes every file.
func (e *Engine) rename(ctx context.Context, r tools.RefactorRequest) (string, error) {
	if id, ok := graph.ParseAnchor(r.Address); ok {
		return e.renameAnchor(ctx, r, id)
	}
	start := time.Now()
	v, sc, err := e.exactView(ctx, r, r.To)
	if err != nil {
		return "", err
	}
	root := v.Root
	pend := readPending(e.stateDir(root))
	if strings.TrimSpace(r.Also) != "" && pend != nil && pend.Address == normAddress(r.Address) && pend.To == r.To {
		return e.applyAlso(ctx, r, v, pend)
	}
	p, err := planRename(v.Graph, root, v.Refactor, r.Address, r.To, builtMembers(v))
	if err != nil {
		if pend != nil && pend.Address == normAddress(r.Address) && pend.To == r.To {
			return pend.again(), nil
		}
		return "", err
	}
	if len(p.Edits) == 0 {
		return "", refuse("Nothing was edited: no exact occurrence of %s spells its name.", r.Address)
	}
	if strings.TrimSpace(r.Also) != "" {
		chosen, err := chooseAlso(p.Candidates, r.Also)
		if err != nil {
			return "", err
		}
		for _, c := range chosen {
			p.Edits[c.Path] = append(p.Edits[c.Path], Edit{Path: c.Path, Span: c.Span, Old: c.Old, New: c.New})
		}
		p.Candidates = slices.DeleteFunc(p.Candidates, func(c Candidate) bool {
			return slices.ContainsFunc(chosen, func(x Candidate) bool { return x.ID == c.ID })
		})
	}
	u, err := apply(root, e.stateDir(root), p.Edits, p.Moves)
	if err != nil {
		return "", err
	}
	e.keep(u)
	touched := touchedPaths(p.Edits, p.Moves)
	if sc.members != nil {
		for _, m := range members(v.Members, touched) {
			if !slices.Contains(sc.members, m) {
				sc = buildScope{} // an edit outside the scope (it cannot be): check everything
			}
		}
	}
	run, err := e.build(ctx, r, sc.members)
	if err != nil {
		u.undo()
		return "", err
	}
	if !run.Success() {
		if uerr := u.undo(); uerr != nil {
			return "", fmt.Errorf("refactor: the rename did not compile, and undoing it failed: %w", uerr)
		}
		return "", p.notTried(e.notKept(ctx, run, "the edits"))
	}
	after, err := e.cfg.Graphs.Settled(ctx, r.Dir)
	if err != nil {
		u.undo()
		return "", err
	}
	proven, why := p.prove(after.Graph)
	if proven {
		proven, why = checkedClean(v.Graph, after.Graph, touched)
	}
	if !proven {
		if uerr := u.undo(); uerr != nil {
			return "", fmt.Errorf("refactor: the proof failed (%s), and undoing it failed: %w", why, uerr)
		}
		return "", refuse("Nothing was kept: the build passed, but the compiler's references are not the planned ones (%s), so every file was restored.", why)
	}
	u.forget()
	if err := writePending(e.stateDir(root), &pending{Address: p.Address, To: p.To, Candidates: p.Candidates, Said: p.summaryLines(), At: time.Now()}); err != nil {
		e.log.Warn("refactor: keeping the candidates", "err", err)
	}
	var b strings.Builder
	b.WriteString(p.render())
	fmt.Fprintf(&b, "Checked by JumpKick: build #%d%s passed; the compiler finds the new name at every planned site and the old one nowhere (%s).", run.BuildNumber, sc.describe(), since(start))
	if r.Check {
		ms := members(v.Members, touched)
		test, err := e.job(ctx, tools.JobSpec{Kind: "test", Dir: r.Dir, Members: ms, Session: r.Session, Goal: r.Goal})
		switch {
		case err != nil:
			fmt.Fprintf(&b, " The tests of %s did not run: %v.", strings.Join(ms, ", "), err)
		case test.Success():
			n := 0
			if test.Tests != nil {
				n = test.Tests.Passed
			}
			fmt.Fprintf(&b, " Tests of %s: %d passed (build #%d).", strings.Join(ms, ", "), n, test.BuildNumber)
		default:
			fmt.Fprintf(&b, "\nThe tests of the edited members failed (the rename is kept; it compiles and is proven):\n%s", e.failText(ctx, test))
		}
	}
	if len(p.Candidates) > 0 {
		b.WriteString("\nNot done: the uses listed above as c… were matched by name only and not edited; apply them with also=\"c1,c2\" (or all).")
	}
	return b.String(), nil
}

func normAddress(a string) string { return strings.TrimSpace(strings.ReplaceAll(a, "#", ".")) }

func touchedPaths(edits map[string][]Edit, moves []Move) []string {
	var out []string
	for p := range edits {
		out = append(out, p)
	}
	for _, m := range moves {
		out = append(out, m.To)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// render is the answer's body: counts, each edited file with its lines, moves, candidates.
func (p *Plan) render() string {
	var b strings.Builder
	for _, l := range p.summaryLines() {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	return b.String()
}

func (p *Plan) summaryLines() []string {
	n := 0
	for _, es := range p.Edits {
		n += len(es)
	}
	var out []string
	what := fmt.Sprintf("Renamed %s to %s: %d edit%s in %d file%s (%d declaration%s, %d use%s).", p.Address, p.To, n, plural(n), len(p.Edits), plural(len(p.Edits)), p.decls, plural(p.decls), n-p.decls, plural(n-p.decls))
	out = append(out, what)
	var also []string
	for _, rn := range p.Renames[1:] {
		if rn.Why != "constructor" {
			also = append(also, fmt.Sprintf("%s → %s (%s)", label(rn.Old), rn.To, rn.Why))
		}
	}
	if len(also) > 0 {
		out = append(out, "With it: "+strings.Join(also, ", ")+".")
	}
	paths := make([]string, 0, len(p.Edits))
	for path := range p.Edits {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	for _, path := range paths {
		var lines []string
		for _, e := range p.Edits[path] {
			if l := strconv.Itoa(e.Span.Start.Line); !slices.Contains(lines, l) {
				lines = append(lines, l)
			}
		}
		out = append(out, "  "+path+":"+strings.Join(lines, ","))
	}
	for _, m := range p.Moves {
		out = append(out, "Moved "+m.From+" to "+m.To+".")
	}
	return append(out, p.candidateLines()...)
}

// candidateLines lists the uses matched by name only, which the rename did not edit.
func (p *Plan) candidateLines() []string { return candidateLines(p.Candidates) }

// candidateLines lists cs, the uses a rename matched by name only and did not edit: each with its
// grade, or "text" for a spelling no extractor read.
func candidateLines(cs []Candidate) []string {
	if len(cs) == 0 {
		return nil
	}
	out := []string{fmt.Sprintf("Matched by name only, not edited (%d):", len(cs))}
	for _, c := range cs {
		grade := c.Grade.String()
		if c.Text {
			grade = "text"
		}
		out = append(out, fmt.Sprintf("  %s %s %s:%d  %s", c.ID, grade, c.Path, c.Span.Start.Line, strings.TrimSpace(clip(c.Line, 100))))
	}
	return out
}

// notTried adds to the refusal of a rename whose build failed the uses it matched by name only and
// did not edit: the build may have needed them (a property a string names).
func (p *Plan) notTried(err error) error {
	var r *refusal
	if len(p.Candidates) == 0 || !errors.As(err, &r) {
		return err
	}
	return refuse("%s\n%s\nIf the build needs them, rename again with also=\"c1,c2\" (or all).", r.msg, strings.Join(p.candidateLines(), "\n"))
}

func label(id string) string {
	s, err := graph.ParseSymbol(id)
	if err != nil {
		return id
	}
	return s.Display()
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// prove checks the graph after the rename's build: every renamed symbol's new id has exactly
// the planned sites, its old id none, and a renamed type's members their uses.
func (p *Plan) prove(g *graph.Graph) (bool, string) {
	for _, rn := range p.Renames {
		if rn.Old != rn.New {
			if n, ok := g.Node(rn.Old); ok && n.Declared() {
				return false, label(rn.Old) + " is still declared"
			}
			if occ := exactSites(g, rn.Old); len(occ) > 0 {
				return false, fmt.Sprintf("%s is still used at %s:%d", label(rn.Old), occ[0].path, occ[0].pos.Line)
			}
		}
		want := slices.Clone(p.expect[rn.Old])
		got := exactSites(g, rn.New)
		if n, ok := g.Node(rn.New); ok && n.Declared() {
			for _, d := range declSpans(g, n) {
				got = append(got, site{d.File, d.Span.Start})
			}
		}
		sortSites(want)
		sortSites(got)
		want, got = slices.Compact(want), slices.Compact(got)
		if !slices.Equal(want, got) {
			return false, fmt.Sprintf("%s: %d site%s planned, %d found%s", label(rn.New), len(want), plural(len(want)), len(got), firstDiff(want, got))
		}
	}
	if len(p.Renames) > 0 && isTypeKind(p.Renames[0].Kind) {
		prefix := descriptors(p.Renames[0].Old)
		for old, n := range p.count {
			now, ok := renameID(old, prefix, p.To)
			if !ok {
				continue
			}
			if got := len(exactSites(g, now)); got != n && !slices.ContainsFunc(p.Renames, func(r Rename) bool { return r.Old == old }) {
				return false, fmt.Sprintf("%s had %d uses and has %d", label(now), n, got)
			}
		}
	}
	return true, ""
}

// checkedClean is the proof's second half where a member's build runs no check of its own (a
// package with no type-check step): every edited file the compiler read whole before the edit it
// still reads whole, so the facts after it report no problem the edit made.
func checkedClean(before, after *graph.Graph, touched []string) (bool, string) {
	for _, p := range touched {
		was, ok := before.Node(graph.FileID(p))
		now, ok2 := after.Node(graph.FileID(p))
		if ok && ok2 && !was.Partial && now.Partial {
			return false, "the compiler reports problems in " + p + ", which it did not before the edit"
		}
	}
	return true, ""
}

// declSpans is the name of every declaration of n: its node's, and each other declaration of the
// one symbol (an overload's signature, a declaration merged with another), which the graph keeps as
// the edge containing it, at its name.
func declSpans(g *graph.Graph, n graph.Node) []graph.Edge {
	var out []graph.Edge
	if n.File != "" && n.Span.Start.Known() {
		out = append(out, graph.Edge{File: n.File, Span: n.Span})
	}
	for _, e := range g.Incoming(n.ID, graph.RelContains) {
		if e.Grade == graph.Bound && e.File != "" && e.Span.Start.Known() && (e.File != n.File || e.Span != n.Span) {
			out = append(out, e)
		}
	}
	return out
}

func exactSites(g *graph.Graph, id string) []site {
	var out []site
	for _, e := range g.Occurrences(id) {
		if e.Grade == graph.Bound && e.File != "" && e.Span.Start.Known() && e.Rel != graph.RelOverrides {
			out = append(out, site{e.File, e.Span.Start})
		}
	}
	return out
}

func sortSites(s []site) {
	slices.SortFunc(s, func(a, b site) int {
		if c := strings.Compare(a.path, b.path); c != 0 {
			return c
		}
		if a.pos.Less(b.pos) {
			return -1
		}
		if b.pos.Less(a.pos) {
			return 1
		}
		return 0
	})
}

func firstDiff(want, got []site) string {
	var out []string
	for _, w := range want {
		if !slices.Contains(got, w) && len(out) < 3 {
			out = append(out, fmt.Sprintf("planned but not found %s:%d:%d", w.path, w.pos.Line, w.pos.Col))
		}
	}
	for _, x := range got {
		if !slices.Contains(want, x) && len(out) < 6 {
			out = append(out, fmt.Sprintf("found but not planned %s:%d:%d", x.path, x.pos.Line, x.pos.Col))
		}
	}
	if len(out) == 0 {
		return ""
	}
	return "; " + strings.Join(out, ", ")
}

// applyAlso applies candidates a rename listed, by id or class, where their line still reads as
// it did; the build must pass, or they are undone.
func (e *Engine) applyAlso(ctx context.Context, r tools.RefactorRequest, v graphsvc.View, pend *pending) (string, error) {
	chosen, err := chooseAlso(pend.Candidates, r.Also)
	if err != nil {
		return "", err
	}
	fs := newFiles(v.Root)
	edits := map[string][]Edit{}
	var applied, changed []string
	for _, c := range chosen {
		if line, ok := fs.line(c.Path, c.Span.Start.Line); !ok || line != c.Line {
			changed = append(changed, c.ID)
			continue
		}
		edits[c.Path] = append(edits[c.Path], Edit{Path: c.Path, Span: c.Span, Old: c.Old, New: c.New})
		applied = append(applied, c.ID)
	}
	if len(applied) == 0 {
		return "", refuse("Nothing was edited: the lines of %s changed since the rename listed them.", strings.Join(changed, ","))
	}
	for path := range edits {
		slices.SortFunc(edits[path], func(a, b Edit) int {
			if a.Span.Start.Less(b.Span.Start) {
				return -1
			}
			return 1
		})
	}
	u, err := apply(v.Root, e.stateDir(v.Root), edits, nil)
	if err != nil {
		return "", err
	}
	e.keep(u)
	checked := "no build: no compiler reads the name"
	if !pend.Anchor {
		run, err := e.build(ctx, r, nil)
		if err != nil || !run.Success() {
			u.undo()
			if err != nil {
				return "", err
			}
			return "", e.notKept(ctx, run, "applying "+strings.Join(applied, ","))
		}
		checked = fmt.Sprintf("build #%d passed", run.BuildNumber)
	}
	u.forget()
	pend.Applied = append(pend.Applied, applied...)
	pend.Candidates = slices.DeleteFunc(pend.Candidates, func(c Candidate) bool { return slices.Contains(applied, c.ID) })
	_ = writePending(e.stateDir(v.Root), pend)
	out := fmt.Sprintf("Applied %s of the rename of %s to %s; %s.", strings.Join(applied, ","), pend.Address, pend.To, checked)
	if len(changed) > 0 {
		out += " Skipped " + strings.Join(changed, ",") + ": the line changed since."
	}
	if len(pend.Candidates) > 0 {
		var ids []string
		for _, c := range pend.Candidates {
			ids = append(ids, c.ID)
		}
		out += " Still listed: " + strings.Join(ids, ",") + "."
	}
	return out, nil
}

// chooseAlso is the candidates also names: ids (c1,c3), ranges (c2-c5), a grade or all.
func chooseAlso(cs []Candidate, also string) ([]Candidate, error) {
	also = strings.ReplaceAll(also, " ", "")
	var out []Candidate
	pick := func(c Candidate) {
		if !slices.ContainsFunc(out, func(x Candidate) bool { return x.ID == c.ID }) {
			out = append(out, c)
		}
	}
	for _, part := range strings.Split(also, ",") {
		switch part {
		case "all":
			for _, c := range cs {
				pick(c)
			}
			continue
		case "declared", "inferred", "ambiguous":
			for _, c := range cs {
				if c.Grade.String() == part && !c.Text {
					pick(c)
				}
			}
			continue
		case "text":
			for _, c := range cs {
				if c.Text {
					pick(c)
				}
			}
			continue
		}
		lo, hi, isRange := strings.Cut(part, "-")
		a, err1 := strconv.Atoi(strings.TrimPrefix(lo, "c"))
		b := a
		var err2 error
		if isRange {
			b, err2 = strconv.Atoi(strings.TrimPrefix(hi, "c"))
		}
		if err1 != nil || err2 != nil || b < a {
			return nil, refuse("Nothing was edited: also takes ids (c1,c3), ranges (c2-c5), declared, inferred, ambiguous, text or all, not %q.", part)
		}
		for i := a; i <= b; i++ {
			j := slices.IndexFunc(cs, func(c Candidate) bool { return c.ID == "c"+strconv.Itoa(i) })
			if j < 0 {
				return nil, refuse("Nothing was edited: the last rename listed no c%d.", i)
			}
			pick(cs[j])
		}
	}
	return out, nil
}
