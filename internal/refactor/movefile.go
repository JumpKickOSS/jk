package refactor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// The rename of a file: address moves the file (or a directory, where its pack moves those). What
// a move means is the pack's (protocol.RefactorFileMoves): a pack whose exact tier answers the
// edits a move needs (the specifiers naming the file in its importers, and the moved file's own)
// is asked for them, from the compiler state its facts are read from; a pack whose files belong to
// their directory moves them only within it, keeping what the name means. The edits and the move
// are written with an undo record and proven by a build of the member, as a rename's are, and
// restored when it fails. Every other spelling of the old path in the workspace's files (a
// document, a configuration string) is a candidate, listed and applied with also.

// fileMover is the graph service as a rename of a file asks it (graphsvc.Service).
type fileMover interface {
	fileLister
	OwnerOf(ctx context.Context, dir, p string) (graphsvc.FileOwner, error)
	MoveEdits(ctx context.Context, dir, member, pack string, moves []protocol.PathMove) (protocol.ExtractResult, error)
}

// moveProver is the graph service asking a pack whether a written move holds
// (graphsvc.Service.MoveProof).
type moveProver interface {
	MoveProof(ctx context.Context, dir, member, pack string, moves []protocol.PathMove) (protocol.MoveProof, error)
}

// isFileAddress reports whether a rename's address names a file.
func isFileAddress(a string) bool { return strings.HasPrefix(strings.TrimSpace(a), "file:") }

// renameFile moves the file or directory address names to r.To.
func (e *Engine) renameFile(ctx context.Context, r tools.RefactorRequest) (string, error) {
	start := time.Now()
	fm, ok := e.cfg.Graphs.(fileMover)
	if !ok {
		return "", refuse("Nothing was moved: this daemon cannot ask its packs what a move edits; move the file by hand.")
	}
	root, _, paths, err := fm.Files(ctx, r.Dir)
	if err != nil {
		return "", err
	}
	pend := readPending(e.stateDir(root))
	same := pend != nil && pend.Address == normAddress(r.Address) && pend.To == r.To
	if strings.TrimSpace(r.Also) != "" && same {
		return e.applyAlso(ctx, r, graphsvc.View{Root: root}, pend)
	}
	from, to, isDir, err := moveTarget(root, r.Address, r.To)
	if err != nil {
		if same {
			return pend.again(), nil
		}
		return "", err
	}
	own, err := fm.OwnerOf(ctx, r.Dir, from)
	if err != nil {
		return "", err
	}
	if own.Member == "" {
		return "", refuse("Nothing was moved: %s is in no member of this workspace; move it by hand.", from)
	}
	if dest, err := fm.OwnerOf(ctx, r.Dir, to); err == nil && dest.Member != own.Member {
		return "", refuse("Nothing was moved: %s is in member %s and %s would be in %s; a move between members is not done here, so move it by hand and fix its importers.", from, own.Member, to, orRoot(dest.Member))
	}
	var fm2 *protocol.RefactorFileMoves
	if own.Rules != nil {
		fm2 = own.Rules.FileMoves
	}
	if err := moveAllowed(own, fm2, from, to, isDir); err != nil {
		return "", err
	}
	moves, err := expandMoves(root, from, to, isDir)
	if err != nil {
		return "", err
	}
	edits := map[string][]Edit{}
	if fm2 != nil && fm2.Edits {
		res, err := fm.MoveEdits(ctx, r.Dir, own.Member, own.Pack, []protocol.PathMove{{From: from, To: to}})
		if err != nil {
			return "", refuse("Nothing was moved: the %s pack could not say what the move edits (%v).", own.Pack, err)
		}
		for _, d := range res.Diagnostics {
			if d.Severity == protocol.SeverityError {
				return "", refuse("Nothing was moved: %s", d.Message)
			}
		}
		if edits, err = moveEdits(root, res.Edits); err != nil {
			return "", err
		}
	}
	// A build proves the move where a pack builds the file; a file no pack builds is only moved.
	build := own.Pack != "" && fm2 != nil
	var failed *tools.Run
	out, err := e.attempt(ctx, trial{r: r, root: root, members: own.Members, edits: edits, moves: moves,
		prove: func(ctx context.Context, _ map[string][]Edit, _ []Candidate) (proof, error) {
			if !build {
				return proof{ok: true, untested: true, checked: "no build: no pack builds " + from}, nil
			}
			// The pack's own proof first, where it gives one: exact for a move, and seconds
			// cheaper than the member's check build.
			if mp, ok := e.cfg.Graphs.(moveProver); ok && fm2.Edits {
				pr, err := mp.MoveProof(ctx, r.Dir, own.Member, own.Pack, []protocol.PathMove{{From: from, To: to}})
				switch {
				case err != nil:
					e.log.Info("refactor: the pack's move proof failed, building", "pack", own.Pack, "err", err)
				case pr.Verdict == protocol.MoveProven:
					return proof{ok: true, untested: true, checked: pr.Said}, nil
				case pr.Verdict == protocol.MoveRefuted:
					return proof{fail: failure{why: "after the move " + pr.Why}}, nil
				default:
					e.log.Info("refactor: the pack cannot prove the move, building", "pack", own.Pack, "why", pr.Why)
				}
			}
			run, err := e.build(ctx, r, []string{own.Member})
			if err != nil {
				return proof{}, err
			}
			if !run.Success() {
				failed = &run
				return proof{fail: e.buildFailure(ctx, run, "the move")}, nil
			}
			failed = nil
			return proof{ok: true, checked: fmt.Sprintf("build #%d of %s passed", run.BuildNumber, orRoot(own.Member))}, nil
		}})
	if err != nil {
		var ref *refusal
		if errors.As(err, &ref) && failed != nil && !failed.Cancelled() {
			// Restored: does the member build without the move? If not, the move is not why.
			if run, berr := e.build(ctx, r, []string{own.Member}); berr == nil && !run.Success() {
				return "", refuse("Nothing was moved: %s does not build without the move either, so every file was restored; fix this first:\n%s", orRoot(own.Member), e.failText(ctx, run))
			}
		}
		return "", err
	}
	if isDir {
		removeEmptyDirs(filepath.Join(root, filepath.FromSlash(from)))
	}
	// The mentions are read from the tree as moved: the moved files under their new paths, the
	// edited lines as they now read.
	cands := pathMentions(root, movedPaths(paths, moves), from, to, isDir)
	body := moveSummary(from, to, isDir, edits, moves)
	if err := writePending(e.stateDir(root), &pending{Address: normAddress(r.Address), To: r.To, Candidates: cands, Said: body, At: time.Now(), Anchor: !build}); err != nil {
		e.log.Warn("refactor: keeping the candidates", "err", err)
	}
	body = append(body, mentionLines(cands)...)
	return out.render(body, cands, start, "Not done: the mentions of the old path listed above are not imports and were not edited; apply them with also=\"c1,c2\" (or all)."), nil
}

func orRoot(m string) string {
	if m == "" || m == "." {
		return "the workspace root"
	}
	return m
}

// moveTarget is the workspace paths (slash-separated, root-relative) of a rename of address (a
// file: address) to to, and whether it moves a directory. to is a path relative to the workspace
// root (or absolute, inside it); a bare name keeps the directory; a target ending in a separator,
// or naming a directory that exists, keeps the name; a file's target without an extension takes
// the file's.
func moveTarget(root, address, to string) (from, dest string, isDir bool, err error) {
	rel := func(s string) (string, error) {
		s = strings.TrimSpace(strings.ReplaceAll(s, `\`, "/"))
		if native := filepath.FromSlash(s); filepath.IsAbs(native) {
			r, err := filepath.Rel(root, native)
			if err != nil {
				return "", err
			}
			s = filepath.ToSlash(r)
		}
		return s, nil
	}
	raw, err := rel(strings.TrimPrefix(strings.TrimSpace(address), "file:"))
	if err != nil {
		return "", "", false, refuse("Nothing was moved: %s is not under the workspace root.", address)
	}
	from = path.Clean(raw)
	if from == "." || strings.HasPrefix(from, "../") || from == ".." {
		return "", "", false, refuse("Nothing was moved: %s is not a file under the workspace root.", address)
	}
	info, err := os.Stat(filepath.Join(root, filepath.FromSlash(from)))
	if err != nil {
		return "", "", false, refuse("Nothing was moved: no file %s in this workspace.", from)
	}
	isDir = info.IsDir()
	t, err := rel(strings.TrimPrefix(strings.TrimSpace(to), "file:"))
	if err != nil || t == "" {
		return "", "", false, refuse("Nothing was moved: give to as the new path, relative to the workspace root.")
	}
	inside := strings.HasSuffix(t, "/")
	t = path.Clean(t)
	switch {
	case !strings.Contains(t, "/") && !inside:
		t = path.Join(path.Dir(from), t) // a bare name: the same directory
	}
	if fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(t))); err == nil && fi.IsDir() && !sameFile(root, from, t) {
		inside = true
	}
	if inside && !(isDir && !exists(root, t)) {
		t = path.Join(t, path.Base(from))
	}
	if !isDir && path.Ext(t) == "" && path.Ext(from) != "" {
		t += path.Ext(from)
	}
	if t == "." || t == ".." || strings.HasPrefix(t, "../") {
		return "", "", false, refuse("Nothing was moved: %s is not under the workspace root.", to)
	}
	if t == from {
		return "", "", false, refuse("Nothing was moved: %s is already at %s.", from, t)
	}
	if isDir && strings.HasPrefix(t+"/", from+"/") {
		return "", "", false, refuse("Nothing was moved: %s cannot move into itself (%s).", from, t)
	}
	if exists(root, t) && !sameFile(root, from, t) {
		return "", "", false, refuse("Nothing was moved: %s exists already; give another path, or move it away first.", t)
	}
	if !isDir && path.Ext(t) != path.Ext(from) {
		return "", "", false, refuse("Nothing was moved: %s would change its extension (%s to %s), which changes what it is; keep %s.", from, path.Ext(from), path.Ext(t), path.Ext(from))
	}
	return from, t, isDir, nil
}

func exists(root, p string) bool {
	_, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p)))
	return err == nil
}

// sameFile reports whether a and b are one file on disk (a change of case on a file system that
// ignores it).
func sameFile(root, a, b string) bool {
	x, err1 := os.Stat(filepath.Join(root, filepath.FromSlash(a)))
	y, err2 := os.Stat(filepath.Join(root, filepath.FromSlash(b)))
	return err1 == nil && err2 == nil && os.SameFile(x, y)
}

// moveAllowed refuses a move the pack's rules do not allow, saying what to do instead.
func moveAllowed(own graphsvc.FileOwner, fm *protocol.RefactorFileMoves, from, to string, isDir bool) error {
	if own.Pack != "" && fm == nil {
		return refuse("Nothing was moved: the %s pack says nothing of what moving its files means; move %s by hand and fix what names it.", own.Pack, from)
	}
	if fm == nil {
		if isDir {
			return refuse("Nothing was moved: no pack of %s moves directories; move %s by hand.", orRoot(own.Member), from)
		}
		return nil
	}
	if isDir && !fm.Directories {
		return refuse("Nothing was moved: the %s pack moves files, not directories; move the files of %s one by one.", own.Pack, from)
	}
	if fm.InDirectory != "" && path.Dir(from) != path.Dir(to) {
		return refuse("Nothing was moved: %s", fm.InDirectory)
	}
	for _, n := range fm.Names {
		re, err := regexp.Compile(n.Pattern)
		if err != nil {
			continue
		}
		was, now := re.FindString(path.Base(from)), re.FindString(path.Base(to))
		if was != now {
			what := fmt.Sprintf("%q marks %s", was, n.What)
			if was == "" {
				what = fmt.Sprintf("%q would mark %s", now, n.What)
			}
			return refuse("Nothing was moved: the new name changes what %s is (%s); give a name that keeps it.", from, what)
		}
	}
	return nil
}

// expandMoves is the file moves of moving from to to: the one file, or every file under a
// directory.
func expandMoves(root, from, to string, isDir bool) ([]Move, error) {
	if !isDir {
		return []Move{{From: from, To: to}}, nil
	}
	var out []Move
	base := filepath.Join(root, filepath.FromSlash(from))
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			if d.IsDir() {
				return nil
			}
			return refuse("Nothing was moved: %s holds %s, which is not a regular file; move it by hand.", from, p)
		}
		r, err := filepath.Rel(base, p)
		if err != nil {
			return err
		}
		r = filepath.ToSlash(r)
		out = append(out, Move{From: from + "/" + r, To: to + "/" + r})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, refuse("Nothing was moved: %s holds no file.", from)
	}
	return out, nil
}

// removeEmptyDirs removes dir and the directories under it that hold nothing, deepest first.
func removeEmptyDirs(dir string) {
	var dirs []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			dirs = append(dirs, p)
		}
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		_ = os.Remove(dirs[i]) // fails, as it should, on a directory that still holds something
	}
}

// moveEdits is a pack's answer as the engine's edits, each file's sorted; a path outside the
// workspace refuses.
func moveEdits(root string, in []protocol.SpanEdit) (map[string][]Edit, error) {
	out := map[string][]Edit{}
	for _, x := range in {
		p := path.Clean(strings.ReplaceAll(x.Path, `\`, "/"))
		if p == "." || p == ".." || strings.HasPrefix(p, "../") || path.IsAbs(p) {
			return nil, refuse("Nothing was moved: the pack asked to edit %s, outside the workspace.", x.Path)
		}
		out[p] = append(out[p], Edit{Path: p, Span: graph.Span{Start: graph.Pos{Line: x.Line, Col: x.Col}, End: graph.Pos{Line: x.EndLine, Col: x.EndCol}}, Old: x.Old, New: x.New})
	}
	for p := range out {
		sortEdits(out[p])
		out[p] = slices.CompactFunc(out[p], func(a, b Edit) bool { return a == b })
	}
	return out, nil
}

// moveSummary is the answer's body: what moved, and each edited file with its lines (the moved
// file's under its new path).
func moveSummary(from, to string, isDir bool, edits map[string][]Edit, moves []Move) []string {
	n := 0
	for _, es := range edits {
		n += len(es)
	}
	what := "Moved " + from + " to " + to
	if isDir {
		what += fmt.Sprintf(" (%d file%s)", len(moves), plural(len(moves)))
	}
	head := what + ": no file names it."
	if n > 0 {
		head = fmt.Sprintf("%s: %d edit%s in %d file%s.", what, n, plural(n), len(edits), plural(len(edits)))
	}
	out := []string{head}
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
			p = to
		}
		lines = append(lines, "  "+p+":"+strings.Join(ls, ","))
	}
	slices.Sort(lines)
	return append(out, lines...)
}

// mentionLines lists the mentions of the old path a move did not edit.
func mentionLines(cs []Candidate) []string {
	if len(cs) == 0 {
		return nil
	}
	return append([]string{fmt.Sprintf("Mentions of the old path, not edited (%d):", len(cs))}, candidateItems(cs)...)
}

// movedPaths is paths with each moved file under its new path.
func movedPaths(paths []string, moves []Move) []string {
	out := slices.Clone(paths)
	for i, p := range out {
		if j := slices.IndexFunc(moves, func(m Move) bool { return m.From == p }); j >= 0 {
			out[i] = moves[j].To
		}
	}
	return out
}

// pathMentions are the spellings of from left in the files at paths (workspace-relative) after a
// move to to, each a candidate spelling to instead: from as written from the workspace root and
// from the file's own directory, with and without its extension (a file) or followed by more of a
// path (a directory). A spelling counts at a path's boundaries: no name character before it (a
// separator may be, as in "<rootDir>/src/x"), none after, and not as the end of a new spelling.
func pathMentions(root string, paths []string, from, to string, isDir bool) []Candidate {
	stem := strings.TrimSuffix(path.Base(from), path.Ext(from))
	if isDir {
		stem = path.Base(from)
	}
	var out []Candidate
	for _, p := range spelling(root, paths, []string{stem}) {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if err != nil || len(b) > 1<<20 || bytes.IndexByte(b, 0) >= 0 {
			continue
		}
		out = append(out, mentionsIn(p, b, spellings(p, from, to, isDir), isDir)...)
	}
	for i := range out {
		out[i].ID = fmt.Sprintf("c%d", i+1)
	}
	return out
}

// spellings are the old and new spellings of a move as file p (workspace-relative) may write
// them, longest first.
func spellings(p, from, to string, isDir bool) [][2]string {
	var out [][2]string
	add := func(o, n string) {
		if o != "" && o != n && !slices.ContainsFunc(out, func(x [2]string) bool { return x[0] == o }) {
			out = append(out, [2]string{o, n})
		}
	}
	forms := func(o, n string) {
		add(o, n)
		if !isDir && path.Ext(o) != "" {
			add(strings.TrimSuffix(o, path.Ext(o)), strings.TrimSuffix(n, path.Ext(n)))
		}
	}
	forms(from, to)
	dir := path.Dir(p)
	if o, n := relFrom(dir, from), relFrom(dir, to); o != from {
		forms(o, n)
	}
	slices.SortStableFunc(out, func(a, b [2]string) int { return len(b[0]) - len(a[0]) })
	return out
}

// relFrom is target as a path relative to directory dir (both workspace-relative), "./"-prefixed
// when it does not climb.
func relFrom(dir, target string) string {
	r, err := filepath.Rel(filepath.FromSlash(dir), filepath.FromSlash(target))
	if err != nil {
		return ""
	}
	r = filepath.ToSlash(r)
	if !strings.HasPrefix(r, "../") {
		r = "./" + r
	}
	return r
}

// mentionsIn are the old spellings sp in b (file p) at a path's boundaries, none the end of a new
// spelling.
func mentionsIn(p string, b []byte, sp [][2]string, isDir bool) []Candidate {
	starts := lineStarts(b)
	var taken [][2]int
	overlaps := func(s, t int) bool {
		return slices.ContainsFunc(taken, func(x [2]int) bool { return s < x[1] && x[0] < t })
	}
	isNew := func(t int) bool {
		return slices.ContainsFunc(sp, func(x [2]string) bool { return t >= len(x[1]) && string(b[t-len(x[1]):t]) == x[1] })
	}
	var out []Candidate
	for _, x := range sp {
		old := []byte(x[0])
		for i := 0; ; {
			j := bytes.Index(b[i:], old)
			if j < 0 {
				break
			}
			s := i + j
			t := s + len(old)
			i = s + 1
			if s > 0 && pathNameByte(b[s-1]) || t < len(b) && (pathNameByte(b[t]) || b[t] == '/' && !isDir) || overlaps(s, t) || isNew(t) {
				continue
			}
			if t < len(b) && b[t] == '.' && t+1 < len(b) && pathNameByte(b[t+1]) && b[t+1] != '.' {
				continue // another file of the same stem (x.spec.ts beside x.ts)
			}
			taken = append(taken, [2]int{s, t})
			sp, tp := posOf(starts, s), posOf(starts, t)
			line := string(b[starts[sp.Line-1]:])
			if k := strings.IndexByte(line, '\n'); k >= 0 {
				line = line[:k]
			}
			out = append(out, Candidate{Path: p, Span: graph.Span{Start: sp, End: tp}, Grade: graph.Inferred, Symbol: "file:" + x[0],
				Line: strings.TrimSuffix(line, "\r"), Old: x[0], New: x[1], Text: true})
		}
	}
	slices.SortFunc(out, func(a, b Candidate) int {
		if a.Span.Start.Less(b.Span.Start) {
			return -1
		}
		return 1
	})
	return out
}

// pathNameByte is a byte a path's name may hold beside a spelling: a letter, a digit, _ or -.
func pathNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c >= 0x80
}
