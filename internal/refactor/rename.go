package refactor

import (
	"context"
	"errors"
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
)

// rename is the rename tool: build, plan from exact facts, write with an undo record, build
// again, prove the compiler's references are the planned ones, and run the edited members' tests
// when asked or while uses matched by name only remain (trial.tests); where the compiler then points
// at such uses, once more with those (attempt).
// Any failure after the write undoes every file.
func (e *call) rename(ctx context.Context, r tools.RefactorRequest) (string, error) {
	if isFileAddress(r.Address) {
		return e.renameFile(ctx, r)
	}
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
	p, err := planRename(v.Graph, root, v.Refactor, r.Address, r.To, builtMembers(v), callform.Of(ctx))
	var tm *typeMoveAsked
	if errors.As(err, &tm) {
		return e.moveType(ctx, r, v, tm.node, start)
	}
	if err != nil {
		if pend != nil && pend.Address == normAddress(r.Address) && pend.To == r.To {
			return e.again(pend, callform.Of(ctx)), nil
		}
		return "", passFailed(v, err)
	}
	if len(p.Edits) == 0 {
		return "", refuse("Nothing was edited: no exact occurrence of %s spells its name.", r.Address)
	}
	var chosen []Candidate
	if strings.TrimSpace(r.Also) != "" {
		if chosen, err = chooseAlso(p.Candidates, r.Also); err != nil {
			return "", err
		}
		p.Candidates = slices.DeleteFunc(p.Candidates, func(c Candidate) bool {
			return slices.ContainsFunc(chosen, func(x Candidate) bool { return x.ID == c.ID })
		})
	}
	p.asked = chosen
	p.Edits = withTaken(p.Edits, chosen)
	// The trial never takes a comment or a string: a compiler reads neither.
	inCode := slices.DeleteFunc(slices.Clone(p.Candidates), listedApart)
	literals := slices.ContainsFunc(chosen, func(c Candidate) bool { return c.Where == inString })
	var seeds, names []string
	for _, rn := range p.Renames {
		seeds = append(seeds, rn.Old)
		if n, ok := v.Graph.Node(rn.Old); ok {
			names = append(names, n.Name)
		}
	}
	out, err := e.attempt(ctx, trial{r: r, root: root, members: v.Members, edits: p.Edits, moves: p.Moves, cands: inCode, literals: literals,
		graph: v.Graph, seeds: seeds,
		prove: func(ctx context.Context, edits map[string][]Edit, taken []Candidate) (proof, error) {
			touched := touchedPaths(edits, p.Moves)
			scope := sc.with(members(v.Members, p.through), len(v.Members))
			for _, m := range members(v.Members, touched) {
				if scope.members != nil && !slices.Contains(scope.members, m) {
					scope = buildScope{} // an edit outside the scope (a candidate's): check everything
				}
			}
			refs := func(g *graph.Graph) (bool, string) { return p.prove(g, edits, append(slices.Clone(chosen), taken...)) }
			// The pack's proof in place of the build, where it gives one.
			if m, pk, ok := proverOf(v, scope.members, p.Renames[0].Old); ok {
				if pr, decided := e.packProof(ctx, r.Dir, m, pk, "the edits", edits, p.Moves); decided {
					if !pr.ok {
						return pr, nil
					}
					proven, why, apart, err := e.graphProof(ctx, r.Dir, v, touched, names, refs)
					if err != nil {
						return proof{}, err
					}
					if !proven {
						return proof{fail: failure{why: fmt.Sprintf("the project type-checks, but the compiler's references are not the planned ones (%s)", why)}}, nil
					}
					pr.checked += "; the compiler finds the new name at every planned site and the old one nowhere" + apart
					return pr, nil
				}
			}
			run, err := e.build(ctx, r, scope.members)
			if err != nil {
				return proof{}, err
			}
			if !run.Success() {
				return proof{fail: e.buildFailure(ctx, run, "the edits")}, nil
			}
			proven, why, apart, err := e.graphProof(ctx, r.Dir, v, touched, names, refs)
			if err != nil {
				return proof{}, err
			}
			if !proven {
				return proof{fail: failure{why: fmt.Sprintf("the build passed, but the compiler's references are not the planned ones (%s)", why)}}, nil
			}
			return proof{ok: true, checked: e.buildPassed(ctx, r, run, scope.describe()) + "; the compiler finds the new name at every planned site and the old one nowhere" + apart}, nil
		}})
	if err != nil {
		return "", err
	}
	left := settled(root, without(p.Candidates, out.taken), out.edits, p.Moves)
	p.Candidates = left
	if err := e.pend(e.stateDir(root), &pending{Address: p.Address, To: p.To, Candidates: left, Said: p.summaryLines(out.edited), At: time.Now()}); err != nil {
		e.log.Warn("refactor: keeping the candidates", "err", err)
	}
	// The declarations that keep the old name are the graph's after the edits: a use the rename
	// edited (an object literal's property under a Pick) is no longer one.
	var after *graph.Graph
	if a, err := e.cfg.Graphs.Settled(ctx, r.Dir); err == nil {
		after = a.Graph
	}
	work := slices.DeleteFunc(slices.Clone(left), isProse)
	lo := p.leftoverLine(after, root, left)
	nd := notDone(work, callform.Of(ctx), p.unsearched())
	if nd != "" && lo != "" {
		nd += "\n" + lo
	}
	return out.render(p.summaryLines(out.edited), work, start, nd, renameDone(after, p, out.taken, lo)), nil
}

// leftoverLine is the line naming the places the files g reads (after the rename) still write a
// renamed name, but for the candidates left (listed apart by id): "" where the rename read no
// text for the name (a local's: its name elsewhere is no use of it), or with no graph.
func (p *Plan) leftoverLine(g *graph.Graph, root string, left []Candidate) string {
	if g == nil || !p.strs {
		return ""
	}
	var names []string
	ids := map[string]bool{}
	for _, rn := range p.Renames {
		ids[rn.Old], ids[rn.New] = true, true
		if rn.Name != rn.To && rn.Kind != graph.KindConstructor && !slices.Contains(names, rn.Name) {
			names = append(names, rn.Name)
		}
	}
	skip := map[pathLine]bool{}
	for _, c := range left {
		skip[pathLine{c.Path, c.Span.Start.Line}] = true
	}
	return leftoverLine(p.Address, leftovers(g, root, names, ids, p.alike, skip))
}

// unsearched is what a symbol's rename did not read, after its closing line: what no rename reads,
// and the comments or strings it did not read for this name (a local's), or the files whose
// strings no reader reads that spell it.
func (p *Plan) unsearched() string {
	var not []string
	if !p.strs {
		not = append(not, "strings")
	}
	if !p.prose {
		not = append(not, "comments")
	}
	built := "names built at run time"
	if len(p.unseen) > 0 {
		built += " (" + strings.Join(p.unseen, "; ") + ")"
	}
	not = append(not, built)
	if len(p.unread) > 0 {
		not = append(not, fmt.Sprintf("strings in %d file%s jk does not parse (%s)", len(p.unread), plural(len(p.unread)), strings.Join(firstN(p.unread, 2), ", ")))
	}
	return " Not searched: " + strings.Join(append(not, "files jk does not read"), ", ") + "."
}

// notDone is the closing line of a rename that left candidates, its call in form, with what it did
// not search (unsearched) after it; "" when the only ones left are prose (isProse), which is no work
// left.
func notDone(left []Candidate, form callform.Form, unsearched string) string {
	left = slices.DeleteFunc(slices.Clone(left), isProse)
	switch {
	case len(left) == 0:
		return ""
	case !slices.ContainsFunc(left, func(c Candidate) bool { return !listedApart(c) }):
		return "Not done: the strings listed above still spell the old name; apply them with " + form.Also("strings") + " (or ids)." + unsearched
	}
	return "Not done: the uses listed above as c… were matched by name only and not edited; apply them with " + form.Also("c1,c2") + " (or all)." + unsearched
}

// renameDone is the closing line of a rename that left nothing to apply: what its proof showed
// (every proof of a symbol's rename reads the compiler's references after it), the places the
// files still write the old name (lo, leftoverLine) where the rename read text for it, else the
// declarations g (the graph after the edits; nil: not said) holds that keep the old name, which an
// agent searching the text finds next, and what was not searched. A parameter or local of the old
// name is not counted: the ones a field's rename weighed are said where it weighed them ("Left as
// they are", summaryLines), and any other is a body's own name, not this declaration's. Where the
// members of another type may be the renamed one's (Plan.fits), or uses were edited (taken, or
// asked) or left by name only, something is left: a compiler answers for none of them.
func renameDone(g *graph.Graph, p *Plan, taken []Candidate, lo string) string {
	rs := p.Renames
	none := "Nothing is left: the compiler finds no use of the old name"
	prose := slices.ContainsFunc(p.Candidates, isProse)
	if prose {
		none = "Nothing is left in code: the compiler finds no use of the old name"
	}
	var check []string
	if len(p.fits) > 0 {
		check = append(check, andList(firstN(p.fits, 4))+", of a type whose values may be passed as the renamed one's or the other way, which no build refuses")
	}
	if n := len(taken) + len(p.asked); n > 0 {
		check = append(check, fmt.Sprintf("the %d use%s edited by name only, which no compiler says %s this one's", n, plural(n), map[bool]string{true: "is", false: "are"}[n == 1]))
	}
	if slices.ContainsFunc(p.Left, func(l LeftLocal) bool { return l.byName }) {
		check = append(check, "the uses by name left above, which may be this one's")
	}
	if len(check) > 0 {
		none = "Left to check by hand: " + strings.Join(check, "; ") + ". The compiler finds no use of the old name"
	}
	switch {
	case p.strs && p.prose && !prose:
		none += ", and no string or comment writes it as one"
	case p.strs:
		none += ", and no string writes it as one"
	}
	if lo != "" {
		return none + ". " + lo + p.unsearched()
	}
	if g == nil || p.strs {
		return none + "." + p.unsearched()
	}
	renamed := map[string]bool{}
	for _, r := range rs {
		renamed[r.Old] = true
	}
	var others []string
	n := 0
	name := rs[0].Name
	nodes, _ := g.Find(name, 0)
	for _, nd := range nodes {
		if nd.Name != name || nd.Kind == "" || renamed[nd.ID] || nd.Kind == graph.KindParameter || query.IsLocal(nd.ID) {
			continue
		}
		n++
		if f := nd.File; f != "" && !slices.Contains(others, f) && len(others) < 2 {
			others = append(others, f)
		}
	}
	keep := ""
	if n > 0 {
		verb := "keep"
		if n == 1 {
			verb = "keeps"
		}
		keep = fmt.Sprintf("; %d other declaration%s named %s %s it (%s", n, plural(n), name, verb, strings.Join(others, ", "))
		if n > len(others) {
			keep += ", …"
		}
		keep += ")"
	}
	return none + keep + "." + p.unsearched()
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

func (p *Plan) summaryLines(edited []string) []string {
	n := 0
	for _, es := range p.Edits {
		n += len(es)
	}
	var out []string
	uses := n - p.decls - p.docs
	what := fmt.Sprintf("Renamed %s to %s: %d edit%s in %d file%s (%d declaration%s, %d use%s", p.Address, p.To, n, plural(n), len(p.Edits), plural(len(p.Edits)), p.decls, plural(p.decls), uses, plural(uses))
	if p.docs > 0 {
		what += fmt.Sprintf(", %d doc comment%s opening with the name", p.docs, plural(p.docs))
	}
	out = append(out, what+").")
	var also []string
	type localsOf struct{ name, to, word, how string }
	var order []localsOf
	in := map[localsOf][]string{}
	for _, rn := range p.Renames[1:] {
		switch {
		case rn.In != "":
			k := localsOf{rn.Name, rn.To, localWord(rn.Kind), rn.Why}
			if in[k] == nil {
				order = append(order, k)
			}
			in[k] = append(in[k], rn.In)
		case rn.Why != "constructor":
			also = append(also, fmt.Sprintf("%s → %s (%s)", label(rn.Old), rn.To, rn.Why))
		}
	}
	// The parameters and locals that went with a field, one entry per name and kind:
	// "owner → holder (parameters of Account(String,long) and Account.setOwner(String), assigned to it)".
	for _, k := range order {
		word := k.word
		if len(in[k]) > 1 {
			word += "s"
		}
		also = append(also, fmt.Sprintf("%s → %s (%s of %s, %s)", k.name, k.to, word, andList(in[k]), k.how))
	}
	if len(also) > 0 {
		out = append(out, "With it: "+strings.Join(also, ", ")+".")
	}
	if len(p.Left) > 0 {
		out = append(out, leftLine(p.Left))
	}
	out = append(out, edited...)
	for _, m := range p.Moves {
		out = append(out, "Moved "+m.From+" to "+m.To+".")
	}
	if len(p.asked) > 0 {
		out = append(out, byNameLine(p.asked, "as asked"))
	}
	return append(out, p.candidateLines()...)
}

// leftLine names what a rename left as it is, and why.
func leftLine(ls []LeftLocal) string {
	var left []string
	for _, l := range ls {
		left = append(left, fmt.Sprintf("%s in %s (%s)", l.Name, l.In, l.Why))
	}
	return "Left as they are: " + strings.Join(left, ", ") + "."
}

// unlisted adds to p.Left the uses by a renamed name that no answer lists under a declaration
// ([graph.Graph.Unlisted]): no build proves one was not of what is renamed.
func (p *Plan) unlisted(g *graph.Graph) {
	seen := map[string]bool{}
	for _, c := range p.Candidates {
		seen[fmt.Sprintf("%s:%d", c.Path, c.Span.Start.Line)] = true
	}
	more, shown := 0, 0
	for _, rn := range p.Renames {
		n, _ := g.Node(rn.Old)
		for _, e := range g.Unlisted(n) {
			at := fmt.Sprintf("%s:%d", e.File, e.Span.Start.Line)
			if seen[at] {
				continue
			}
			seen[at] = true
			if shown == byNameShown {
				more++
				continue
			}
			shown++
			why := "a use by name on a value whose type is not known"
			switch {
			case e.Context == graph.UseBuilt:
				why = "a use through a declaration a build wrote, for which source it was made from is not known"
			case e.StartsOnly():
				why = "a use by a name made at run time"
			}
			p.Left = append(p.Left, LeftLocal{Name: rn.Name, In: at, Why: why, byName: true})
		}
	}
	if more > 0 {
		p.Left[len(p.Left)-1].Why += fmt.Sprintf("; %d more like it", more)
	}
}

// byNameShown is the most sites byNameLine names.
const byNameShown = 6

// byNameLine names the sites a kept rename edited by name only, and why: by place and grade, not
// by text. Their lines are among the edited lines, as they now read; listed here again with the
// text they had, the answer read as if the old name were still there.
func byNameLine(cs []Candidate, why string) string {
	var sites []string
	for i, c := range cs {
		if i == byNameShown {
			sites = append(sites, fmt.Sprintf("and %d more", len(cs)-i))
			break
		}
		sites = append(sites, fmt.Sprintf("%s:%d (%s)", c.Path, c.Span.Start.Line, candidateGrade(c)))
	}
	return fmt.Sprintf("Edited by name only (%d): %s; %s.", len(cs), strings.Join(sites, ", "), strings.TrimSuffix(why, "."))
}

// candidateLines lists the uses matched by name only, which the rename did not edit.
func (p *Plan) candidateLines() []string {
	return candidateLinesMore(p.Candidates, p.moreStrs, p.moreProse, p.form)
}

// candidateLines lists cs, the uses a rename matched by name only and did not edit, under a header
// each: those in code and templates, then those in strings. Each has its grade ("text" for a
// spelling no extractor read, "template" for a template's expression). Its callers' lists (taken,
// tried, an anchor's) hold no mention in prose.
func candidateLines(cs []Candidate) []string {
	return candidateLinesMore(cs, false, false, callform.MCP)
}

// candidateLinesMore is candidateLines, the strings' header saying more were found than listed
// (moreStrs), and the mentions in comments or docs in one line after them (proseLine).
func candidateLinesMore(cs []Candidate, moreStrs, moreProse bool, form callform.Form) []string {
	var uses, strs, prose []Candidate
	for _, c := range cs {
		switch {
		case isProse(c):
			prose = append(prose, c)
		case c.Where == inString:
			strs = append(strs, c)
		default:
			uses = append(uses, c)
		}
	}
	var out []string
	if len(uses) > 0 {
		out = append(out, fmt.Sprintf("Matched by name only, not edited (%d):", len(uses)))
		out = append(out, candidateItems(uses)...)
	}
	count := func(n int, more bool) string {
		if more {
			return fmt.Sprintf("the first %d; more not listed", n)
		}
		return strconv.Itoa(n)
	}
	if len(strs) > 0 {
		out = append(out, fmt.Sprintf("In strings, not edited (%s):", count(len(strs), moreStrs)))
		out = append(out, candidateItems(strs)...)
	}
	if len(prose) > 0 {
		out = append(out, proseLine(prose, moreProse, form))
	}
	return out
}

// isProse reports whether c is a mention in a comment or a document. The answer gives those one
// line, as information: a test says nothing of prose, the code is renamed and proven without
// them, and listed as work left they drew a turn on the agent bench where the task needed none
// (r73-lad-sonnet, renames in two packs: 4 turns against plain's 3, JK-DZD7R). A string in
// code (a reflective name, a configuration key, a route) stays listed as work left.
func isProse(c Candidate) bool { return c.Where == inComment }

// proseLine is the one line for prose, the mentions in comments or docs a rename left as written:
// how many (more: more were found than listed), their ids, the first places, and the call that
// renames them.
func proseLine(prose []Candidate, more bool, form callform.Form) string {
	n := strconv.Itoa(len(prose))
	if more {
		n += "+"
	}
	what, them := n+" mentions in comments or docs", "them"
	if len(prose) == 1 && !more {
		what, them = "1 mention in a comment or doc", "it"
	}
	var places []string
	for i, c := range prose {
		if i == 3 {
			places = append(places, "…")
			break
		}
		places = append(places, fmt.Sprintf("%s:%d", c.Path, c.Span.Start.Line))
	}
	return fmt.Sprintf("Left as written: %s (%s: %s); %s renames %s.", what, idRange(prose), strings.Join(places, ", "), form.Also("comments"), them)
}

// idRange is cs's ids, a run of consecutive ones as c3-c7.
func idRange(cs []Candidate) string {
	ids := make([]string, len(cs))
	run, prev := len(cs) > 1, 0
	for i, c := range cs {
		ids[i] = c.ID
		n, err := strconv.Atoi(strings.TrimPrefix(c.ID, "c"))
		if err != nil || i > 0 && n != prev+1 {
			run = false
		}
		prev = n
	}
	if run {
		return ids[0] + "-" + ids[len(ids)-1]
	}
	return strings.Join(ids, ",")
}

// candidateItems is one line for each of cs.
// candidateGrade is how sure a match by name is, with where it is: "inferred template", "text",
// "comment", "string".
func candidateGrade(c Candidate) string {
	grade := c.Grade.String()
	switch {
	case c.Text:
		grade = "text"
	case c.Where == inTemplate:
		grade += " template"
	case c.Where == inComment:
		grade = "comment"
	case c.Where == inString:
		grade = "string"
	}
	return grade
}

func candidateItems(cs []Candidate) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, fmt.Sprintf("  %s %s %s:%d  %s", c.ID, candidateGrade(c), c.Path, c.Span.Start.Line, strings.TrimSpace(clip(c.Line, 100))))
	}
	return out
}

// andList is items joined by commas, the last by "and".
func andList(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// localWord is what an answer calls a local of kind k.
func localWord(k graph.DeclKind) string {
	if k == graph.KindParameter {
		return "parameter"
	}
	return "local"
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
// the planned sites, its old id none, and a renamed type's members their uses. edits are what was
// written: the plan's with the candidates taken, whose sites the compiler may bind at the new id
// or not (they were matched by name).
func (p *Plan) prove(g *graph.Graph, edits map[string][]Edit, taken []Candidate) (bool, string) {
	for _, rn := range p.Renames {
		if rn.Old != rn.New {
			if n, ok := g.Node(rn.Old); ok && n.Declared() {
				return false, label(rn.Old) + " is still declared"
			}
			if occ := exactSites(g, rn.Old); len(occ) > 0 {
				return false, fmt.Sprintf("%s is still used at %s:%d", label(rn.Old), occ[0].path, occ[0].pos.Line)
			}
		}
		want := p.expected(rn.Old, edits)
		got := exactSites(g, rn.New)
		if n, ok := g.Node(rn.New); ok && n.Declared() {
			for _, d := range declSpans(g, n) {
				got = append(got, site{d.File, d.Span.Start})
			}
		}
		var byName []site
		var at []int
		for _, c := range taken {
			if c.Symbol == rn.Old {
				byName = append(byName, site{c.Path, c.Span.Start})
				at = append(at, c.at)
			}
		}
		byName = p.moved(byName, edits)
		for i := range byName {
			byName[i].pos.Col += at[i] // a pun written apart: the name past the edit's start
		}
		got = slices.DeleteFunc(got, func(s site) bool { return slices.Contains(byName, s) && !slices.Contains(want, s) })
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
// still reads whole, so the facts after it report no problem the edit made. A file the graph's
// last parse of a limit cut short (stopped, a busy machine) says nothing either way: it is read
// again, whole, under no indexing limit (read gives its content); where that cannot be done the
// reason says the parse stopped, never that the file has problems. A file not edited that a type
// checker read whole before and does not now is as much a problem of the edit's: what uses it may be
// in a project the build does not cover.
func checkedClean(before, after *graph.Graph, touched, stopped []string, read func(p string) ([]byte, error)) (bool, string) {
	for _, p := range touched {
		was, ok := before.Node(graph.FileID(p))
		now, ok2 := after.Node(graph.FileID(p))
		if !ok || !ok2 || was.Partial || !now.Partial {
			continue
		}
		if !slices.Contains(stopped, p) {
			return false, "the compiler reports problems in " + p + ", which it did not before the edit"
		}
		src, err := read(p)
		if err != nil {
			return false, fmt.Sprintf("the graph's parse of %s stopped at its limit, and reading it again failed (%v)", p, err)
		}
		whole, known, err := syntactic.ReadsWhole(p, src)
		switch {
		case err != nil:
			return false, fmt.Sprintf("the graph's parse of %s stopped at its limit, and so did reading it again (%v)", p, err)
		case !known:
			return false, "the graph's parse of " + p + " stopped at its limit, so whether the edit left a problem in it is unknown"
		case !whole:
			return false, "the parser reports a syntax error in " + p + ", which it did not before the edit"
		}
	}
	broken := ""
	after.Nodes(func(n graph.Node) bool {
		if n.Type != graph.FileNode || n.Tier != graph.Exact || !n.Partial || slices.Contains(touched, n.File) || slices.Contains(stopped, n.File) {
			return true
		}
		if was, ok := before.Node(n.ID); ok && was.Tier == graph.Exact && !was.Partial && (broken == "" || n.File < broken) {
			broken = n.File
		}
		return true
	})
	if broken != "" {
		return false, "the compiler reports problems in " + broken + ", which it did not before the edit"
	}
	return true, ""
}

// fileReader reads a workspace path (slash-separated, relative to root).
func fileReader(root string) func(p string) ([]byte, error) {
	return func(p string) ([]byte, error) { return os.ReadFile(filepath.Join(root, filepath.FromSlash(p))) }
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

// atUser reports whether e relates a type to one it implements, or to a method it gains, at the
// type's own name, where nothing written says so (Go's): no use to edit, though the two may have
// one name.
func atUser(g *graph.Graph, e graph.Edge) bool {
	if e.Rel != graph.RelImplements && e.Rel != "promotes" {
		return false
	}
	n, ok := g.Node(e.From)
	return ok && n.File == e.File && n.Span == e.Span
}

func exactSites(g *graph.Graph, id string) []site {
	var out []site
	for _, e := range g.Occurrences(id) {
		if e.Grade == graph.Bound && e.File != "" && e.Span.Start.Known() && e.Rel != graph.RelOverrides && !atUser(g, e) {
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
func (e *call) applyAlso(ctx context.Context, r tools.RefactorRequest, v graphsvc.View, pend *pending) (string, error) {
	chosen, err := chooseAlso(pend.Candidates, r.Also)
	if err != nil {
		return "", err
	}
	if len(chosen) == 0 {
		return "", refuse("Nothing was edited: of the uses the rename listed, none is left to apply for %s.", r.Also)
	}
	fs := newFiles(v.Root)
	edits := map[string][]Edit{}
	var applied, changed []string
	literals := false
	for _, c := range chosen {
		if line, ok := fs.line(c.Path, c.Span.Start.Line); !ok || line != c.Line {
			changed = append(changed, c.ID)
			continue
		}
		edits[c.Path] = append(edits[c.Path], Edit{Path: c.Path, Span: c.Span, Old: c.Old, New: c.New})
		applied = append(applied, c.ID)
		literals = literals || c.Where == inString
	}
	if len(applied) == 0 {
		return "", refuse("Nothing was edited: the lines of %s changed since the rename listed them.", strings.Join(changed, ","))
	}
	for path := range edits {
		sortEdits(edits[path])
	}
	// The candidates left on the lines about to be edited, where those read as listed.
	var beside []string
	for _, c := range pend.Candidates {
		line, ok := fs.line(c.Path, c.Span.Start.Line)
		if ok && line == c.Line && !slices.Contains(applied, c.ID) &&
			slices.ContainsFunc(edits[c.Path], func(e Edit) bool { return e.Span.Start.Line == c.Span.Start.Line }) {
			beside = append(beside, c.ID)
		}
	}
	u, err := e.put(trial{root: v.Root}, edits)
	if err != nil {
		return "", err
	}
	checked := "no build: no compiler reads the name"
	tests, lead := "", ""
	if !pend.Anchor {
		run, err := e.build(ctx, r, nil)
		if err != nil || !run.Success() {
			back := u.undo()
			if err != nil {
				return "", undone(err, back)
			}
			return "", e.notKept(ctx, run, "applying "+strings.Join(applied, ","), back)
		}
		checked = e.buildPassed(ctx, r, run, "")
		if literals {
			// A string's text is behaviour the compile does not prove: the edited members' tests
			// say whether it holds, as after a rename that edited strings. They never undo it.
			ts, err := e.testEdited(ctx, trial{r: r, root: v.Root, members: v.Members}, touchedPaths(edits, nil))
			if err != nil {
				return "", undone(err, u.undo())
			}
			tests = stringsTested + e.testsSaid(ctx, ts)
			lead = ts.lead
		}
	}
	u.forget()
	if pend.Anchor {
		// No build follows, so the graph takes the edits now: the stale record (and a build's
		// anchors file written from it) stops naming the places just edited before the answer,
		// not at whatever refresh comes next.
		if _, err := e.cfg.Graphs.Settled(ctx, r.Dir); err != nil {
			e.log.Info("refactor: the graph after applying candidates not refreshed", "address", pend.Address, "err", err)
		}
	}
	pend.Applied = append(pend.Applied, applied...)
	pend.Candidates = slices.DeleteFunc(pend.Candidates, func(c Candidate) bool { return slices.Contains(applied, c.ID) })
	for i, c := range pend.Candidates {
		if slices.Contains(beside, c.ID) {
			pend.Candidates[i] = settled(v.Root, []Candidate{c}, edits, nil)[0]
		}
	}
	if err := e.pend(e.stateDir(v.Root), pend); err != nil {
		e.log.Warn("refactor: keeping the candidates", "err", err)
	}
	out := fmt.Sprintf("Applied %s of the rename of %s to %s; %s.", strings.Join(applied, ","), pend.Address, pend.To, checked)
	if len(changed) > 0 {
		out += " Skipped " + strings.Join(changed, ",") + ": the line changed since."
	}
	if work := slices.DeleteFunc(slices.Clone(pend.Candidates), isProse); len(work) > 0 {
		var ids []string
		for _, c := range work {
			ids = append(ids, c.ID)
		}
		out += " Still listed: " + strings.Join(ids, ",") + "."
	}
	if prose := slices.DeleteFunc(slices.Clone(pend.Candidates), func(c Candidate) bool { return !isProse(c) }); len(prose) > 0 {
		out += " " + proseLine(prose, false, callform.Of(ctx))
	}
	if lead != "" {
		out = lead + "\n" + out
	}
	return out + tests, nil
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
				if c.Grade.String() == part && !c.Text && !listedApart(c) {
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
		case "comments", "strings":
			where := map[string]string{"comments": inComment, "strings": inString}[part]
			for _, c := range cs {
				if c.Where == where {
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
			return nil, refuse("Nothing was edited: also takes ids (c1,c3), ranges (c2-c5), declared, inferred, ambiguous, text, strings, comments or all, not %q.", part)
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
