package refactor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"jumpkick.build/jk/internal/callform"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// The rename of a file: address moves the file (or a directory, where its pack moves those). What
// a move means is the pack's (protocol.RefactorFileMoves): a pack whose exact tier answers the
// edits a move needs (the specifiers naming the file in its importers, and the moved file's own)
// is asked for them, from the compiler state its facts are read from (and may refuse the move,
// saying why); a pack whose names mean something keeps what the name means. The edits and the move
// are written with an undo record and proven by a build of the member, as a rename's are, and
// restored when it fails. Every other spelling of the old path in the workspace's files (a
// document, a configuration string) is a candidate, listed and applied with also.

// fileMover is the graph service as a rename of a file asks it (graphsvc.Service).
type fileMover interface {
	fileLister
	OwnerOf(ctx context.Context, dir, p string) (graphsvc.FileOwner, error)
	MoveEdits(ctx context.Context, dir, member, pack string, moves []protocol.PathMove) (protocol.ExtractResult, error)
}

// isFileAddress reports whether a rename's address names a file.
func isFileAddress(a string) bool { return strings.HasPrefix(strings.TrimSpace(a), "file:") }

// renameFile moves the file or directory address names to r.To.
func (e *call) renameFile(ctx context.Context, r tools.RefactorRequest) (string, error) {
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
	from, isDir, err := moveSource(root, r.Address)
	if err != nil {
		if same {
			return e.again(pend, callform.Of(ctx)), nil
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
	var fm2 *protocol.RefactorFileMoves
	if own.Rules != nil {
		fm2 = own.Rules.FileMoves
	}
	var ns *namespaces
	if fm2 != nil && fm2.Namespace != "" && !isDir {
		ns = &namespaces{sep: fm2.Namespace, home: func() (nsHome, bool) {
			v, err := e.cfg.Graphs.Settled(ctx, r.Dir)
			if err != nil || v.Graph == nil {
				return nsHome{}, false
			}
			return homeOf(v.Graph, from, fm2.Namespace)
		}}
	}
	to, into, err := moveDest(root, from, isDir, r.To, ns)
	if err != nil {
		if same {
			return e.again(pend, callform.Of(ctx)), nil
		}
		return "", err
	}
	if dest, err := fm.OwnerOf(ctx, r.Dir, to); err == nil && dest.Member != own.Member {
		return "", refuse("Nothing was moved: %s is in member %s and %s would be in %s; a move between members is not done here, so move it by hand and fix its importers.", from, own.Member, to, orRoot(dest.Member))
	}
	if err := moveAllowed(own, fm2, from, to, isDir); err != nil {
		return "", err
	}
	moves, err := expandMoves(root, from, to, isDir)
	if err != nil {
		return "", err
	}
	edits := map[string][]Edit{}
	var notes []string // what names the file and the pack did not edit
	var spelled []protocol.Spelling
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
		notes, spelled = res.Notes, res.Spellings
		if edits, err = moveEdits(root, res.Edits); err != nil {
			return "", err
		}
	}
	v, err := e.cfg.Graphs.Settled(ctx, r.Dir)
	if err != nil {
		return "", err
	}
	ms, err := readManifests(root, own.Members, v.Refactor)
	if err != nil {
		return "", err
	}
	ms.edits(v.Graph, own.Rules, append(fileTypes(v.Graph, own.Rules, moves), respelledTypes(v.Graph, own.Rules, from, spelled)...), edits)
	// A build proves the move where a pack builds the file; a file no pack builds is only moved.
	build := own.Pack != "" && fm2 != nil
	c := check{v: v, what: "the move", names: declaredNames(v.Graph, moves)}
	if build {
		c.scope.members = members(own.Members, append(touchedPaths(edits, moves), from))
		// The pack's own proof first, where it gives one: exact for a move, and seconds
		// cheaper than the member's check build.
		c.pack = func(ms []string) (string, string, bool) {
			return own.Member, own.Pack, own.Rules.Proves && slices.Equal(ms, []string{own.Member})
		}
		c.built = func(run tools.Run, _ buildScope) string {
			return e.buildPassed(ctx, r, run, " of "+strings.Join(orRootAll(c.scope.members), ", "))
		}
	} else {
		c.unbuilt = "no build: no pack builds " + from
	}
	out, err := e.attempt(ctx, trial{r: r, root: root, members: own.Members, edits: edits, moves: moves, move: true, check: c})
	if err != nil {
		var no *refusal
		if len(notes) > 0 && errors.As(err, &no) { // what failed may be one of these
			return "", refuse("%s\n%s", no.msg, strings.Join(noteLines(notes), "\n"))
		}
		return "", err
	}
	if isDir {
		removeEmptyDirs(filepath.Join(root, filepath.FromSlash(from)))
	}
	// The mentions are read from the tree as moved: the moved files under their new paths, the
	// edited lines as they now read.
	cands := pathMentions(root, movedPaths(paths, moves), from, to, isDir)
	if len(spelled) > 0 {
		cands = mergeMentions(cands, nameMentions(root, movedPaths(paths, moves), spelled))
	}
	notes = append(notes, elsewhereNotes(root, v.Graph, moves, cands)...)
	body := moveSummary(from, to, into, isDir, edits, moves, out.edited, len(notes) > 0)
	if !isDir {
		es := out.edits[from]
		if es == nil {
			es = out.edits[to]
		}
		if line := movedFileLine(root, from, to, es, out.edited); line != "" {
			body = append(body, line)
		}
	}
	if len(notes) > 0 {
		body = append(body, noteLines(notes)...)
	}
	if err := e.pend(e.stateDir(root), &pending{Address: normAddress(r.Address), To: r.To, Candidates: cands, Said: body, At: time.Now(), Anchor: !build}); err != nil {
		e.log.Warn("refactor: keeping the candidates", "err", err)
	}
	body = append(body, mentionLines(cands)...)
	const unsearched = " Not searched: paths built at run time, files jk does not read (ignored, binary or over 1 MiB)."
	if len(notes) > 0 {
		notDone := "Not done: edit by hand what is listed above."
		if len(cands) > 0 {
			notDone = "Not done: edit by hand what is listed above; the mentions still spell the old path, and where they mean the file moved, apply them with " + callform.Of(ctx).Also("c1,c2") + " (or all)."
		}
		return out.render(body, cands, start, notDone+unsearched, notDone+unsearched), nil
	}
	return out.render(body, cands, start,
		"Not done: the mentions above still spell the old path; where they mean the file moved, apply them with "+callform.Of(ctx).Also("c1,c2")+" (or all)."+unsearched,
		"Nothing is left: no file jk reads spells the old path, from the root or from its own directory."+unsearched), nil
}

// mergeMentions is a with the mentions of b that lie in none of a's, numbered anew by place.
func mergeMentions(a, b []Candidate) []Candidate {
	out := slices.Clone(a)
	for _, c := range b {
		if !slices.ContainsFunc(a, func(x Candidate) bool {
			return x.Path == c.Path && x.Span.Start.Less(c.Span.End) && c.Span.Start.Less(x.Span.End)
		}) {
			out = append(out, c)
		}
	}
	numberCandidates(out)
	return out
}

// elsewhereNotes are the lines that name one of the files moved by its path in code no extractor reads
// (through an alias, say) and that no candidate is on.
func elsewhereNotes(root string, g *graph.Graph, moves []Move, cands []Candidate) []string {
	var from []string
	for _, m := range moves {
		from = append(from, m.From)
	}
	fs := newFiles(root)
	var out []string
	for _, p := range g.NamedElsewhere(from...) {
		if slices.ContainsFunc(moves, func(m Move) bool { return m.From == p.File }) || // its own names went with it
			slices.ContainsFunc(cands, func(c Candidate) bool { return c.Path == p.File && c.Span.Start.Line == p.Line }) {
			continue
		}
		l, _ := fs.line(p.File, p.Line)
		out = append(out, fmt.Sprintf("%s:%d  %s", p.File, p.Line, strings.TrimSpace(clip(strings.TrimSpace(l), 100))))
	}
	return out
}

// declaredNames are the names the files moves moves declare.
func declaredNames(g *graph.Graph, moves []Move) []string {
	from := map[string]bool{}
	for _, m := range moves {
		from[m.From] = true
	}
	names := map[string]bool{}
	g.Nodes(func(n graph.Node) bool {
		if from[n.File] && n.Declared() && !query.IsLocal(n.ID) && n.Kind != graph.KindParameter && n.Name != "" {
			names[n.Name] = true
		}
		return true
	})
	return slices.Sorted(maps.Keys(names))
}

func orRoot(m string) string {
	if m == "" || m == "." {
		return "the workspace root"
	}
	return m
}

// moveSource is the workspace path (slash-separated, root-relative) of a rename's file: address,
// and whether it is a directory.
func moveSource(root, address string) (from string, isDir bool, err error) {
	raw, err := relTo(root, strings.TrimPrefix(strings.TrimSpace(address), "file:"))
	if err != nil {
		return "", false, refuse("Nothing was moved: %s is not under the workspace root.", address)
	}
	from = path.Clean(raw)
	if from == "." || strings.HasPrefix(from, "../") || from == ".." {
		return "", false, refuse("Nothing was moved: %s is not a file under the workspace root.", address)
	}
	info, err := os.Stat(filepath.Join(root, filepath.FromSlash(from)))
	if err != nil {
		return "", false, refuse("Nothing was moved: no file %s in this workspace.", from)
	}
	return from, info.IsDir(), nil
}

// relTo is s (a path, slash- or native-separated, absolute inside root or relative to it)
// slash-separated and relative to root.
func relTo(root, s string) (string, error) {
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

// namespaces is how a move's destination may name a namespace, where the moved file's pack keeps
// one directory per namespace (protocol.RefactorFileMoves.Namespace): sep separates a name's
// parts, home is the moved file's own namespace (read only when a destination is no path).
type namespaces struct {
	sep  string
	home func() (nsHome, bool)
}

// nsHome is where a member's namespaces live, read off one file's: every name starts with prefix
// (its parts no directory spells, a module's path), and the rest of its parts are directories
// under root (a source root, or the member's own directory).
type nsHome struct {
	prefix []string
	root   string
}

// homeOf is the nsHome of the namespace the file p declares into (its declarations' symbols'
// namespace descriptors, joined by sep): the last parts of its name are the directories p's
// directory ends with. A name no directory of p's spells (an external test's package) is taken
// only when p declares into no other.
func homeOf(g *graph.Graph, p, sep string) (nsHome, bool) {
	var first *nsHome
	dir := path.Dir(p)
	for _, d := range g.FileDecls(p) {
		sym, err := graph.ParseSymbol(d.ID)
		if err != nil {
			continue
		}
		var names []string
		for _, ds := range sym.Descriptors {
			if ds.Kind != graph.Namespace {
				break
			}
			names = append(names, ds.Name)
		}
		if len(names) == 0 {
			continue
		}
		parts := nameParts(strings.Join(names, sep), sep)
		h := homeFrom(parts, dir)
		if len(h.prefix) < len(parts) || dir == "." {
			return h, true
		}
		if first == nil {
			first = &h
		}
	}
	if first != nil {
		return *first, true
	}
	return nsHome{}, false
}

// homeFrom is the nsHome of a namespace of the name parts whose files are in dir.
func homeFrom(parts []string, dir string) nsHome {
	var dirs []string
	if dir != "." && dir != "" {
		dirs = strings.Split(dir, "/")
	}
	k := 0
	for k < len(parts) && k < len(dirs) && parts[len(parts)-1-k] == dirs[len(dirs)-1-k] {
		k++
	}
	return nsHome{prefix: parts[:len(parts)-k], root: strings.Join(dirs[:len(dirs)-k], "/")}
}

// nameParts is a namespace's name split at sep, its empty parts dropped.
func nameParts(name, sep string) []string {
	return slices.DeleteFunc(strings.Split(name, sep), func(s string) bool { return s == "" })
}

// moveDest is where a rename of the file or directory from moves to to, and the namespace it
// names when it names one (into). to is, as a person most plainly means it:
//   - a directory (one that exists, or a path ending in a separator): the file keeps its name,
//     moves into it (a directory that does not exist takes that path);
//   - a path ending in the file's extension, from the workspace root (a bare name: the same
//     directory);
//   - where the file's pack keeps a directory per namespace (ns), a namespace's name: the file
//     moves into its directory, keeping its name; a name outside the member's namespaces is
//     refused.
//
// Anything else (a path without the file's extension, a directory that would read as a host
// or a module's path) is refused, saying the forms that work: nothing is guessed.
func moveDest(root, from string, isDir bool, to string, ns *namespaces) (dest, into string, err error) {
	t, err := relTo(root, strings.TrimPrefix(strings.TrimSpace(to), "file:"))
	if err != nil || t == "" {
		return "", "", refuse("Nothing was moved: give to as the new path, relative to the workspace root.")
	}
	ext := path.Ext(from)
	inside := strings.HasSuffix(t, "/")
	t = path.Clean(t)
	isDirAt := func(p string) bool {
		fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(p)))
		return err == nil && fi.IsDir()
	}
	switch {
	case isDir:
		if !strings.Contains(t, "/") && !inside {
			t = path.Join(path.Dir(from), t) // a bare name: the same directory
		}
		if (inside || isDirAt(t)) && exists(root, t) && !sameFile(root, from, t) {
			t = path.Join(t, path.Base(from))
		}
	case inside || isDirAt(t) && !sameFile(root, from, t):
		t = path.Join(t, path.Base(from))
	case ext != "" && path.Ext(t) == ext:
		if !strings.Contains(t, "/") {
			t = path.Join(path.Dir(from), t) // a bare name: the same directory
		}
	case ns != nil && strings.Contains(t, ns.sep) && !strings.HasPrefix(t, "."):
		h, ok := ns.home()
		if !ok {
			return "", "", refuse("Nothing was moved: jk cannot tell which package %s declares into, so it cannot place %s; give the new path, ending in %s.", from, t, ext)
		}
		parts := nameParts(t, ns.sep)
		if len(parts) <= len(h.prefix) || !slices.Equal(parts[:len(h.prefix)], h.prefix) {
			return "", "", refuse("Nothing was moved: %s is no package of this member, whose packages start %s; give one of them, or the new path.", t, strings.Join(append(slices.Clone(h.prefix), ""), ns.sep))
		}
		into = strings.Join(parts, ns.sep)
		t = path.Join(append([]string{h.root}, append(parts[len(h.prefix):], path.Base(from))...)...)
	default:
		forms := fmt.Sprintf("a path ending in %s (%s/%s) or a directory ending in / (%s/)", ext, t, path.Base(from), t)
		if ns != nil {
			forms = fmt.Sprintf("a path ending in %s (%s/%s), a directory ending in / (%s/) or a package's name", ext, t, path.Base(from), t)
		}
		return "", "", refuse("Nothing was moved: %s is no directory and does not end in %s; give %s.", t, ext, forms)
	}
	if t == "." || t == ".." || strings.HasPrefix(t, "../") {
		return "", "", refuse("Nothing was moved: %s is not under the workspace root.", to)
	}
	if first, _, _ := strings.Cut(t, "/"); into == "" && strings.Contains(t, "/") && strings.Index(first, ".") > 0 && !exists(root, first) {
		return "", "", refuse("Nothing was moved: %s would make a directory %s, which reads as a host or a module's path; give the new path from the workspace root.", t, first)
	}
	if t == from {
		return "", "", refuse("Nothing was moved: %s is already at %s.", from, t)
	}
	if isDir && strings.HasPrefix(t+"/", from+"/") {
		return "", "", refuse("Nothing was moved: %s cannot move into itself (%s).", from, t)
	}
	if taken(root, from, t) {
		return "", "", refuse("Nothing was moved: %s exists already; give another path, or move it away first.", t)
	}
	if !isDir && path.Ext(t) != ext {
		return "", "", refuse("Nothing was moved: %s would change its extension (%s to %s), which changes what it is; keep %s.", from, ext, path.Ext(t), ext)
	}
	return t, into, nil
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

// moveSummary is the answer's body: what moved, and the edited files (editedLines); named says that a
// file names it which was not edited.
func moveSummary(from, to, into string, isDir bool, edits map[string][]Edit, moves []Move, edited []string, named bool) []string {
	n := 0
	for _, es := range edits {
		n += len(es)
	}
	what := "Moved " + from + " to " + to
	if into != "" {
		what = "Moved " + from + " into package " + into + ": " + to
	}
	if isDir {
		what += fmt.Sprintf(" (%d file%s)", len(moves), plural(len(moves)))
	}
	head := what + ": no file names it."
	if named {
		head = what + ": no file was edited."
	}
	if n > 0 {
		head = fmt.Sprintf("%s: %d edit%s in %d file%s.", what, n, plural(n), len(edits), plural(len(edits)))
	}
	return append([]string{head}, edited...)
}

// movedShown is the most edited lines of a moved file movedFileLine quotes, and leftShown the most
// files it names that stayed at the old place.
const (
	movedShown = 2
	leftShown  = 5
)

// movedFileLine says, in one line, what a moved file's own edited lines now read (es, its edits,
// by its old path: the pack's, such as the clause naming its package) where the answer's list of
// edited lines (edited) does not show them, and which files stayed in its old directory, when any
// did: what agents ran head and ls for after every move on the agent bench, though the move knew
// both. "" when neither applies.
func movedFileLine(root, from, to string, es []Edit, edited []string) string {
	var parts []string
	shown := slices.ContainsFunc(edited, func(l string) bool { return strings.HasPrefix(strings.TrimSpace(l), to+":") })
	if ls := changedLines(es); len(ls) > 0 && !shown {
		if src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(to))); err == nil {
			text := strings.Split(string(src), "\n")
			var lines []string
			for _, l := range ls {
				if l >= 1 && l <= len(text) && strings.TrimSpace(text[l-1]) != "" {
					lines = append(lines, fmt.Sprintf(":%d `%s`", l, clip(strings.TrimSpace(text[l-1]), shownClip)))
				}
			}
			if len(lines) > 0 {
				more := ""
				if len(lines) > movedShown {
					more = fmt.Sprintf(" (and %d more edited line%s)", len(lines)-movedShown, plural(len(lines)-movedShown))
					lines = lines[:movedShown]
				}
				parts = append(parts, to+strings.Replace(strings.Join(lines, ", "), " `", " now reads `", 1)+more)
			}
		}
	}
	dir := path.Dir(from)
	if ents, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(dir))); err == nil && dir != path.Dir(to) {
		var left []string
		for _, e := range ents {
			if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				left = append(left, e.Name())
			}
		}
		if len(left) > 0 {
			where := dir + "/"
			if dir == "." {
				where = "the workspace root"
			}
			more := ""
			if len(left) > leftShown {
				more = fmt.Sprintf(" and %d more", len(left)-leftShown)
				left = left[:leftShown]
			}
			parts = append(parts, fmt.Sprintf("%s still holds %s%s", where, strings.Join(left, ", "), more))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "; ") + "."
}

// mentionLines lists the mentions of the old path a move did not edit, saying what they are: text
// that spells the path (a document, a comment, a string), which no import resolves, so an agent
// can judge them where they are listed (on the agent bench every move in a pack whose imports
// name files applied them with a second call, tk-measure 2026-12-19).
func mentionLines(cs []Candidate) []string {
	if len(cs) == 0 {
		return nil
	}
	return append([]string{fmt.Sprintf("Mentions of the old path in text, not edited (%d): documents, comments or strings that spell it, which no import resolves:", len(cs))}, candidateItems(cs)...)
}

// notesShown is the most notes of a move its answer lists.
const notesShown = 10

// noteLines lists what names a moved file and was not edited, as the pack says it.
func noteLines(notes []string) []string {
	out := []string{fmt.Sprintf("Names the file or its own place, not edited (%d):", len(notes))}
	for _, n := range notes[:min(len(notes), notesShown)] {
		out = append(out, "  "+n)
	}
	if more := len(notes) - notesShown; more > 0 {
		out = append(out, fmt.Sprintf("  and %d more", more))
	}
	return out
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

// spelt is a spelling of a moved path, old and new; below says that it is one from the directory of the
// file that writes it, which another directory's name before it makes another path.
type spelt struct {
	old, new string
	below    bool
}

// spellings are the old and new spellings of a move as file p (workspace-relative) may write
// them, longest first. A path below p's own directory may be written with no "./" (a manifest's or a
// configuration's "src/x.ts"), or after a variable for that directory ("<rootDir>/src/x.ts").
func spellings(p, from, to string, isDir bool) []spelt {
	var out []spelt
	below := false
	add := func(o, n string) {
		if o != "" && o != n && !slices.ContainsFunc(out, func(x spelt) bool { return x.old == o }) {
			out = append(out, spelt{o, n, below})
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
		if o, ok := strings.CutPrefix(o, "./"); ok && strings.Contains(o, "/") {
			below = true
			forms(o, strings.TrimPrefix(n, "./"))
		}
	}
	slices.SortStableFunc(out, func(a, b spelt) int { return len(b.old) - len(a.old) })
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
func mentionsIn(p string, b []byte, sp []spelt, isDir bool) []Candidate {
	starts := lineStarts(b)
	var taken [][2]int
	overlaps := func(s, t int) bool {
		return slices.ContainsFunc(taken, func(x [2]int) bool { return s < x[1] && x[0] < t })
	}
	isNew := func(t int) bool {
		return slices.ContainsFunc(sp, func(x spelt) bool { return t >= len(x.new) && string(b[t-len(x.new):t]) == x.new })
	}
	var out []Candidate
	for _, x := range sp {
		old := []byte(x.old)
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
			if s > 0 && b[s-1] == '.' && b[s] == '.' {
				continue // the end of ../
			}
			if x.below && s > 1 && b[s-1] == '/' && (pathNameByte(b[s-2]) || b[s-2] == '.' || b[s-2] == '*') {
				continue // below another directory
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
			out = append(out, Candidate{Path: p, Span: graph.Span{Start: sp, End: tp}, Grade: graph.Inferred, Symbol: "file:" + x.old,
				Line: line, Old: x.old, New: x.new, Text: true})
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
