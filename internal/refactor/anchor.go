package refactor

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/graph"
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
	defs, uses   int
	Candidates   []Candidate
}

// planAnchorRename computes the rename of anchor id (address as asked) to to from g's facts and,
// for the candidates no extractor read, the whole-word spellings of the name in files (workspace
// paths under root).
func planAnchorRename(g *graph.Graph, root string, files []string, address, id, to string) (*anchorPlan, error) {
	kind := graph.AnchorKindOf(id)
	to = strings.TrimSpace(to)
	if !anchorRenameKinds[kind] {
		return nil, refuse("Nothing was edited: renaming a %s anchor is not in jkd yet; usages(%q) lists where it is named.", kind, address)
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
		if !e.Grade.Grounded() {
			if text == old {
				line, _ := fs.line(e.File, e.Span.Start.Line)
				p.Candidates = append(p.Candidates, Candidate{Path: e.File, Span: e.Span, Grade: e.Grade, Symbol: id, Line: line, Old: old, New: to})
			}
			continue
		}
		if text != old {
			other = append(other, fmt.Sprintf("%s:%d", e.File, e.Span.Start.Line))
			continue
		}
		p.Edits[e.File] = append(p.Edits[e.File], Edit{Path: e.File, Span: e.Span, Old: old, New: to})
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
		return nil, refuse("Nothing was edited: no place sets or reads %s by its name; usages(%q) lists where it is mentioned.", id, address)
	}
	// Every other whole-word spelling in the workspace's files: a comment, a file no extractor reads.
	for _, f := range files {
		for _, s := range wordSpans(root, f, old) {
			if seen[key{f, s.Start.Line, s.Start.Col}] {
				continue
			}
			line, _ := fs.line(f, s.Start.Line)
			p.Candidates = append(p.Candidates, Candidate{Path: f, Span: s, Grade: graph.Inferred, Text: true, Line: line, Old: old, New: to})
		}
	}
	slices.SortFunc(p.Candidates, func(a, b Candidate) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		if a.Span.Start.Less(b.Span.Start) {
			return -1
		}
		if b.Span.Start.Less(a.Span.Start) {
			return 1
		}
		return 0
	})
	for i := range p.Candidates {
		p.Candidates[i].ID = fmt.Sprintf("c%d", i+1)
	}
	for path := range p.Edits {
		sortEdits(p.Edits[path])
	}
	return p, nil
}

// maxScan is the largest file whose text an anchor rename scans for its name.
const maxScan = 4 << 20

// wordSpans is every whole-word spelling of word in workspace file p (not binary, at most
// maxScan bytes): bounded by what cannot be in a name.
func wordSpans(root, p, word string) []graph.Span {
	path := filepath.Join(root, filepath.FromSlash(p))
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() || st.Size() > maxScan {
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
			if (s == 0 || !nameByte(l[s-1])) && (e == len(l) || !nameByte(l[e])) {
				out = append(out, graph.SpanOn(i+1, s+1, e+1))
			}
			off = e
		}
	}
	return out
}

func nameByte(c byte) bool {
	return c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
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
// nowhere else, and the old one is set or read nowhere.
func (p *anchorPlan) prove(g *graph.Graph) (bool, string) {
	for _, e := range g.Occurrences(p.oldID) {
		if e.Grade.Grounded() {
			return false, fmt.Sprintf("%s is still %s at %s:%d", p.oldID, verbOf(e.Rel), e.File, e.Span.Line())
		}
	}
	var want, got []site
	for path, es := range p.Edits {
		for _, e := range es {
			want = append(want, site{path, shift(es, e.Span.Start)})
		}
	}
	for _, e := range g.Occurrences(p.newID) {
		if e.Grade.Grounded() && e.File != "" {
			got = append(got, site{e.File, e.Span.Start})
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

// lines is the answer's body: counts, each edited file with its lines, candidates.
func (p *anchorPlan) lines() []string {
	n := p.defs + p.uses
	out := []string{fmt.Sprintf("Renamed %s to %s: %d edit%s in %d file%s (%d where it is set, %d where it is read).",
		p.Address, p.To, n, plural(n), len(p.Edits), plural(len(p.Edits)), p.defs, p.uses)}
	paths := make([]string, 0, len(p.Edits))
	for path := range p.Edits {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	for _, path := range paths {
		var ls []string
		for _, e := range p.Edits[path] {
			if l := strconv.Itoa(e.Span.Start.Line); !slices.Contains(ls, l) {
				ls = append(ls, l)
			}
		}
		out = append(out, "  "+path+":"+strings.Join(ls, ","))
	}
	return append(out, candidateLines(p.Candidates)...)
}

// renameAnchor is the rename tool for an anchor (id, from the address): plan from the graph,
// write with an undo record, prove from the graph after the edits, and run the edited members'
// tests when asked. A failed proof undoes every file. No build runs before or after: the facts
// are the extractors', not a compiler's.
func (e *Engine) renameAnchor(ctx context.Context, r tools.RefactorRequest, id string) (string, error) {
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
	p, err := planAnchorRename(v.Graph, root, files, r.Address, id, r.To)
	if err != nil {
		if same {
			return pend.again(), nil
		}
		return "", err
	}
	if strings.TrimSpace(r.Also) != "" {
		chosen, err := chooseAlso(p.Candidates, r.Also)
		if err != nil {
			return "", err
		}
		for _, c := range chosen {
			p.Edits[c.Path] = append(p.Edits[c.Path], Edit{Path: c.Path, Span: c.Span, Old: c.Old, New: c.New})
			sortEdits(p.Edits[c.Path])
		}
		p.Candidates = slices.DeleteFunc(p.Candidates, func(c Candidate) bool {
			return slices.ContainsFunc(chosen, func(x Candidate) bool { return x.ID == c.ID })
		})
	}
	u, err := apply(root, e.stateDir(root), p.Edits, nil)
	if err != nil {
		return "", err
	}
	e.keep(u)
	after, err := e.cfg.Graphs.Settled(ctx, r.Dir)
	if err != nil {
		u.undo()
		return "", err
	}
	if ok, why := p.prove(after.Graph); !ok {
		if uerr := u.undo(); uerr != nil {
			return "", fmt.Errorf("refactor: the proof failed (%s), and undoing it failed: %w", why, uerr)
		}
		return "", refuse("Nothing was kept: the graph after the edits does not read the new name at every planned site (%s), so every file was restored.", why)
	}
	u.forget()
	said := p.lines()
	if err := writePending(e.stateDir(root), &pending{Address: id, To: p.To, Candidates: p.Candidates, Said: said, At: time.Now(), Anchor: true}); err != nil {
		e.log.Warn("refactor: keeping the candidates", "err", err)
	}
	var b strings.Builder
	for _, l := range said {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "Checked by JumpKick: the graph after the edits sets or reads %s at every planned site and %s nowhere (%s; no build: no compiler reads the name).", p.newID, id, since(start))
	if r.Check {
		touched := touchedPaths(p.Edits, nil)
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
			fmt.Fprintf(&b, "\nThe tests of the edited members failed (the rename is kept):\n%s", e.failText(ctx, test))
		}
	}
	if len(p.Candidates) > 0 {
		b.WriteString("\nNot done: the places listed above as c… name it in text only and were not edited; apply them with also=\"c1,c2\" (or all).")
	}
	return b.String(), nil
}
