package refactor

import (
	"bytes"
	"context"
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/textuse"
	"jumpkick.build/jk/internal/mcp/tools"
)

// The rename of an anchor: a name that code, manifests and configuration files spell alike and no
// compiler checks (env:SHOP_API_URL). It has no one declaration: what declares it is the set of
// the places the extractors read it at by its literal name, set or read (a .env file, a compose
// file, a workflow, os.Getenv("X"), process.env.X). The rename edits each of those that spells the
// name, in every file and language; the places only matched by name (the name in a string, a
// message or a document: inferred mentions) and every other whole-word spelling of it in the
// workspace's files (a comment, a file no extractor reads) are candidates, listed and applied with
// also, as a symbol's rename lists its unbound uses. No build checks it: no compiler reads the
// name. The proof is the graph after the edits: the new name set or read at every planned site and
// the old one at none.

// anchorRenameKinds are the anchor kinds a rename takes: those whose key is the name as written,
// so the new name spelled at each site is the new anchor.
var anchorRenameKinds = map[string]bool{graph.AnchorEnv: true}

// anchorNameRE is a name an anchor rename gives.
var anchorNameRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`) })

// anchorPlan is an anchor rename computed from the graph, before anything is written.
type anchorPlan struct {
	Address, To  string // "env:OLD", "NEW"
	oldID, newID string
	old          string
	Edits        map[string][]Edit
	planned      map[string][]Edit // Edits before any candidate was taken: the sites the proof requires
	defs, uses   int
	Candidates   []Candidate
	asked        []Candidate // the candidates the person chose (also)
	// Left are the uses matched by name only not taken, each with why (a pun the parse cannot place).
	Left []LeftLocal
}

// planAnchorRename computes the rename of anchor id (address as asked) to to from g's facts and,
// for the candidates no extractor read, the whole-word spellings of the name in files (workspace
// paths under root).
func planAnchorRename(g *graph.Graph, root string, files []string, address, id, to string, form callform.Form) (*anchorPlan, error) {
	kind := graph.AnchorKindOf(id)
	to = strings.TrimSpace(to)
	if !anchorRenameKinds[kind] {
		return nil, refuse("Nothing was edited: renaming a %s anchor is not in jkd yet; %s lists where it is named.", kind, form.Usages(address))
	}
	n, ok := g.Node(id)
	if !ok {
		return nil, refuse("Nothing was edited: no file in this workspace sets or reads %s.", id)
	}
	old := strings.TrimPrefix(id, kind+":")
	if !anchorNameRE().MatchString(to) {
		return nil, refuse("Nothing was edited: %q is not a name for %s.", to, kind)
	}
	if to == old {
		return nil, refuse("Nothing was edited: %s is already named %s.", id, to)
	}
	newID := graph.MustAnchorID(kind, to)
	if occ := g.Occurrences(newID); len(occ) > 0 {
		return nil, refuse("Nothing was edited: %s is already set or read (%s:%d); the rename would make two names one.", newID, occ[0].File, occ[0].Span.Line())
	}
	p := &anchorPlan{Address: id, To: to, oldID: n.ID, newID: newID, old: old, Edits: map[string][]Edit{}}
	fs := newFiles(root)
	type key struct {
		path string
		line int
		col  int
	}
	seen := map[key]bool{}
	var other []string
	for _, e := range g.Occurrences(id) {
		if e.File == "" || !e.Span.Start.Known() {
			continue
		}
		k := key{e.File, e.Span.Start.Line, e.Span.Start.Col}
		if seen[k] {
			continue
		}
		seen[k] = true
		text, _ := fs.text(e.File, e.Span)
		// The name an anchor is read by in code is a property's (process.env.PORT, config.port): at a
		// pun (const { PORT } = process.env) the value keeps its name.
		newText := to
		if text == old {
			u, isPun, unknown := fs.pun(e.File, e.Span)
			switch {
			case unknown != "" && e.Grade.Grounded():
				return nil, punRefusal(old, e.File, e.Span.Start.Line, unknown)
			case unknown != "":
				p.Left = append(p.Left, punLeft(old, e.File, e.Span.Start.Line, unknown))
				continue
			case isPun:
				newText, _ = u.Apart(to, old)
			}
		}
		if !e.Grade.Grounded() {
			if text == old {
				line, _ := fs.line(e.File, e.Span.Start.Line)
				p.Candidates = append(p.Candidates, Candidate{Path: e.File, Span: e.Span, Grade: e.Grade, Symbol: id, Line: line, Old: old, New: newText})
			}
			continue
		}
		if text != old {
			other = append(other, fmt.Sprintf("%s:%d", e.File, e.Span.Start.Line))
			continue
		}
		p.Edits[e.File] = append(p.Edits[e.File], Edit{Path: e.File, Span: e.Span, Old: old, New: newText})
		if e.Rel == graph.RelDefines {
			p.defs++
		} else {
			p.uses++
		}
	}
	if len(other) > 0 {
		slices.Sort(other)
		what := fmt.Sprintf("%d places that set or read %s do not", len(other), id)
		if len(other) == 1 {
			what = "1 place that sets or reads " + id + " does not"
		}
		return nil, refuse("Nothing was edited: %s spell its name as written (%s); rename %s there by hand.",
			what, strings.Join(firstN(other, 5), ", "), map[bool]string{true: "it", false: "them"}[len(other) == 1])
	}
	if len(p.Edits) == 0 {
		return nil, refuse("Nothing was edited: no place sets or reads %s by its name; %s lists where it is mentioned.", id, form.Usages(address))
	}
	// Every other whole-word spelling in the workspace's files: a comment, a file no extractor reads.
	for _, f := range files {
		for _, s := range wordSpans(root, f, old) {
			if seen[key{f, s.Start.Line, s.Start.Col}] {
				continue
			}
			line, _ := fs.line(f, s.Start.Line)
			newText := to
			if u, isPun, unknown := fs.pun(f, s); unknown != "" {
				p.Left = append(p.Left, punLeft(old, f, s.Start.Line, unknown))
				continue
			} else if isPun {
				newText, _ = u.Apart(to, old)
			}
			p.Candidates = append(p.Candidates, Candidate{Path: f, Span: s, Grade: graph.Inferred, Text: true, Line: line, Old: old, New: newText})
		}
	}
	numberCandidates(p.Candidates)
	for path := range p.Edits {
		sortEdits(p.Edits[path])
	}
	p.planned = p.Edits
	return p, nil
}

// wordSpans is every whole-word spelling of word in workspace file p (not binary, at most
// textuse.MaxFile bytes): bounded by what cannot be in a name.
func wordSpans(root, p, word string) []graph.Span {
	path := filepath.Join(root, filepath.FromSlash(p))
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() || st.Size() > textuse.MaxFile {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(b, []byte(word)) || bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 {
		return nil
	}
	var out []graph.Span
	for i, l := range bytes.Split(b, []byte("\n")) {
		for off := 0; ; {
			j := bytes.Index(l[off:], []byte(word))
			if j < 0 {
				break
			}
			s, e := off+j, off+j+len(word)
			if (s == 0 || !textuse.NameByte(l[s-1])) && (e == len(l) || !textuse.NameByte(l[e])) {
				out = append(out, graph.SpanOn(i+1, s+1, e+1))
			}
			off = e
		}
	}
	return out
}

func sortEdits(es []Edit) {
	slices.SortFunc(es, func(a, b Edit) int {
		if a.Span.Start.Less(b.Span.Start) {
			return -1
		}
		if b.Span.Start.Less(a.Span.Start) {
			return 1
		}
		return 0
	})
}

// prove checks the graph after the edits: the new name is set or read at every planned site and
// nowhere else, and the old one is set or read nowhere. edits are what was written: the plan's
// with the candidates taken, which the extractors may read at the new name or not (they were
// matched by name).
func (p *anchorPlan) prove(g *graph.Graph, edits map[string][]Edit, taken []Candidate) (bool, string) {
	for _, e := range g.Occurrences(p.oldID) {
		if e.Grade.Grounded() {
			return false, fmt.Sprintf("%s is still %s at %s:%d", p.oldID, verbOf(e.Rel), e.File, e.Span.Line())
		}
	}
	var want, got, byName []site
	for path, es := range p.planned {
		for _, e := range es {
			want = append(want, site{path, shift(edits[path], e.Span.Start)})
		}
	}
	for _, c := range taken {
		byName = append(byName, site{c.Path, shift(edits[c.Path], c.Span.Start)})
	}
	for _, e := range g.Occurrences(p.newID) {
		if s := (site{e.File, e.Span.Start}); e.Grade.Grounded() && e.File != "" && (!slices.Contains(byName, s) || slices.Contains(want, s)) {
			got = append(got, s)
		}
	}
	sortSites(want)
	sortSites(got)
	want, got = slices.Compact(want), slices.Compact(got)
	if !slices.Equal(want, got) {
		return false, fmt.Sprintf("%s: %d site%s planned, %d found%s", p.newID, len(want), plural(len(want)), len(got), firstDiff(want, got))
	}
	return true, ""
}

func verbOf(rel string) string {
	if rel == graph.RelDefines {
		return "set"
	}
	return "read"
}

// lines is the answer's body: counts, the edited files (editedLines), candidates.
func (p *anchorPlan) lines(edited []string) []string {
	n := p.defs + p.uses
	out := []string{fmt.Sprintf("Renamed %s to %s: %d edit%s in %d file%s (%d where it is set, %d where it is read).",
		p.Address, p.To, n, plural(n), len(p.Edits), plural(len(p.Edits)), p.defs, p.uses)}
	if len(p.asked) > 0 {
		out = append(out, byNameLine(p.asked, "as asked"))
	}
	if len(p.Left) > 0 {
		out = append(out, leftLine(p.Left))
	}
	out = append(out, edited...)
	return append(out, candidateLines(p.Candidates)...)
}

// renameAnchor is the rename tool for an anchor (id, from the address): plan from the graph,
// write with an undo record, prove from the graph after the edits, and run the edited members'
// tests when asked or while uses matched by name only remain. A failed proof undoes every file. No
// build runs before or after: the facts are the extractors', not a compiler's.
func (e *call) renameAnchor(ctx context.Context, r tools.RefactorRequest, id string) (string, error) {
	start := time.Now()
	v, err := e.cfg.Graphs.Settled(ctx, r.Dir)
	if err != nil {
		return "", err
	}
	root := v.Root
	pend := readPending(e.stateDir(root))
	same := pend != nil && pend.Address == id && pend.To == strings.TrimSpace(r.To)
	if strings.TrimSpace(r.Also) != "" && same {
		return e.applyAlso(ctx, r, v, pend)
	}
	var files []string
	v.Graph.Nodes(func(n graph.Node) bool {
		if n.Type == graph.FileNode && n.File != "" {
			files = append(files, n.File)
		}
		return true
	})
	slices.Sort(files)
	p, err := planAnchorRename(v.Graph, root, files, r.Address, id, r.To, callform.Of(ctx))
	if err != nil {
		if same {
			return e.again(pend, callform.Of(ctx)), nil
		}
		return "", err
	}
	var chosen []Candidate
	if strings.TrimSpace(r.Also) != "" {
		if chosen, err = chooseAlso(p.Candidates, r.Also); err != nil {
			return "", err
		}
		p.Candidates = slices.DeleteFunc(p.Candidates, func(c Candidate) bool {
			return slices.ContainsFunc(chosen, func(x Candidate) bool { return x.ID == c.ID })
		})
		p.Edits, p.asked = withTaken(p.Edits, chosen), chosen
	}
	out, err := e.attempt(ctx, trial{r: r, root: root, members: v.Members, edits: p.Edits, cands: p.Candidates,
		prove: func(ctx context.Context, edits map[string][]Edit, taken []Candidate) (proof, error) {
			after, err := e.cfg.Graphs.Settled(ctx, r.Dir)
			if err != nil {
				return proof{}, err
			}
			if ok, why := p.prove(after.Graph, edits, append(slices.Clone(chosen), taken...)); !ok {
				return proof{fail: failure{why: fmt.Sprintf("the graph after the edits does not read the new name at every planned site (%s)", why)}}, nil
			}
			return proof{ok: true, checked: fmt.Sprintf("the graph after the edits sets or reads %s at every planned site and %s nowhere; no build: no compiler reads the name", p.newID, id)}, nil
		}})
	if err != nil {
		return "", err
	}
	p.Candidates = settled(root, p.Candidates, out.edits, nil)
	said := p.lines(out.edited)
	if err := e.pend(e.stateDir(root), &pending{Address: id, To: p.To, Candidates: p.Candidates, Said: said, At: time.Now(), Anchor: true}); err != nil {
		e.log.Warn("refactor: keeping the candidates", "err", err)
	}
	const unsearched = " Not searched: names built at run time, files jk does not read."
	done := "Nothing is left: no file jk reads sets, reads or spells the old name."
	if n := len(chosen) + len(p.Left); n > 0 {
		done = "Left to check by hand: the uses edited or left by name only above. No other place jk reads sets, reads or spells the old name."
	}
	return out.render(said, p.Candidates, start,
		"Not done: the places listed above as c… name it in text only and were not edited; apply them with "+callform.Of(ctx).Also("c1,c2")+" (or all)."+unsearched,
		done+unsearched), nil
}
