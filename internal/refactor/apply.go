package refactor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/graph"
)

// undoRec is what a write left to undo it: every file's bytes before the write, and the files it
// created. It is on disk (manifest.json and one blob per file) before the first file is touched.
type undoRec struct {
	root, dir string
	Files     []undoFile `json:"files"`
	Created   []string   `json:"created,omitempty"`
	undone    bool
}

// written is the files the write left on disk, root-relative: each edited file under its new
// path when it moved; none once undone.
func (u *undoRec) written() []string {
	if u.undone {
		return nil
	}
	var out []string
	for _, f := range u.Files {
		if !slices.Contains(u.Created, f.Path) && fileExists(filepath.Join(u.root, filepath.FromSlash(f.Path))) {
			out = append(out, f.Path)
		}
	}
	for _, c := range u.Created {
		if fileExists(filepath.Join(u.root, filepath.FromSlash(c))) {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

type undoFile struct {
	Path string      `json:"path"`
	Blob string      `json:"blob"`
	Mode os.FileMode `json:"mode"`
}

// apply writes edits (each file's sorted) and moves under root, after recording how to undo them
// under state. Every edit's span must still read its old text, or nothing is written.
func apply(root, state string, edits map[string][]Edit, moves []Move) (*undoRec, error) {
	return applyFiles(root, state, edits, moves, nil, nil)
}

// applyFiles is apply that also writes the files of creates (path to text), each new, and deletes
// the files of deletes, each kept in the undo record.
func applyFiles(root, state string, edits map[string][]Edit, moves []Move, creates map[string]string, deletes []string) (*undoRec, error) {
	moved := map[string]string{}
	for _, m := range moves {
		moved[m.From] = m.To
	}
	paths := make([]string, 0, len(edits)+len(moves)+len(deletes))
	for p := range edits {
		paths = append(paths, p)
	}
	for _, m := range moves {
		if _, ok := edits[m.From]; !ok {
			paths = append(paths, m.From)
		}
	}
	gone := map[string]bool{}
	for _, d := range deletes {
		if _, ok := edits[d]; ok || moved[d] != "" {
			return nil, refuse("Nothing was edited: %s would be both changed and deleted.", d)
		}
		gone[d] = true
		paths = append(paths, d)
	}
	for p := range creates {
		if exists(root, p) {
			return nil, refuse("Nothing was edited: %s exists already.", p)
		}
	}
	slices.Sort(paths)
	// The new contents first: a span that no longer reads its old text refuses before any write.
	next := map[string][]byte{}
	u := &undoRec{root: root, dir: filepath.Join(state, "undo-"+strconv.FormatInt(time.Now().UnixNano(), 36))}
	if err := os.MkdirAll(u.dir, 0o700); err != nil {
		return nil, err
	}
	for i, p := range paths {
		fn := filepath.Join(root, filepath.FromSlash(p))
		old, err := os.ReadFile(fn)
		if err != nil {
			os.RemoveAll(u.dir)
			return nil, err
		}
		info, err := os.Stat(fn)
		if err != nil {
			os.RemoveAll(u.dir)
			return nil, err
		}
		b, err := spliced(old, edits[p])
		if err != nil {
			os.RemoveAll(u.dir)
			return nil, refuse("Nothing was edited: %s changed since its facts were read (%v); build and ask again.", p, err)
		}
		next[p] = b
		blob := "f" + strconv.Itoa(i)
		if err := os.WriteFile(filepath.Join(u.dir, blob), old, 0o600); err != nil {
			os.RemoveAll(u.dir)
			return nil, err
		}
		u.Files = append(u.Files, undoFile{Path: p, Blob: blob, Mode: info.Mode().Perm()})
	}
	for _, m := range moves {
		u.Created = append(u.Created, m.To)
	}
	made := slices.Sorted(maps.Keys(creates))
	u.Created = append(u.Created, made...)
	if err := u.save(); err != nil {
		os.RemoveAll(u.dir)
		return nil, err
	}
	for _, f := range u.Files {
		if gone[f.Path] {
			if err := os.Remove(filepath.Join(root, filepath.FromSlash(f.Path))); err != nil {
				return nil, errors.Join(err, u.undo())
			}
			continue
		}
		dst := f.Path
		if to, ok := moved[f.Path]; ok {
			dst = to
		}
		fn := filepath.Join(root, filepath.FromSlash(dst))
		src := filepath.Join(root, filepath.FromSlash(f.Path))
		if dst != f.Path && strings.EqualFold(dst, f.Path) {
			// A change of case only: on a file system that ignores case the two names are one
			// file, which a write then a remove would delete.
			if err := cas.WriteFileAtomic(src, next[f.Path], f.Mode); err != nil {
				return nil, errors.Join(err, u.undo())
			}
			if err := os.Rename(src, fn); err != nil {
				return nil, errors.Join(err, u.undo())
			}
			continue
		}
		if err := cas.WriteFileAtomic(fn, next[f.Path], f.Mode); err != nil {
			return nil, errors.Join(err, u.undo())
		}
		if dst != f.Path {
			if err := os.Remove(src); err != nil {
				return nil, errors.Join(err, u.undo())
			}
		}
	}
	for _, p := range made {
		fn := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(fn), 0o755); err != nil {
			return nil, errors.Join(err, u.undo())
		}
		if err := cas.WriteFileAtomic(fn, []byte(creates[p]), 0o644); err != nil {
			return nil, errors.Join(err, u.undo())
		}
	}
	return u, nil
}

// spliced is b with edits (byte columns; an edit may span lines) applied. In a file whose lines all
// end in CRLF, a line an edit writes ends in CRLF too.
func spliced(b []byte, edits []Edit) ([]byte, error) {
	if len(edits) == 0 {
		return b, nil
	}
	crlf := allCRLF(b)
	starts := lineStarts(b)
	type at struct {
		s, t int
		e    Edit
	}
	var es []at
	for _, e := range edits {
		s, ok1 := offsetOf(b, starts, e.Span.Start)
		t, ok2 := offsetOf(b, starts, e.Span.End)
		if !ok1 || !ok2 || t < s {
			return nil, fmt.Errorf("line %d is past the end", e.Span.Start.Line)
		}
		if string(b[s:t]) != e.Old {
			return nil, fmt.Errorf("line %d no longer reads %q at column %d", e.Span.Start.Line, e.Old, e.Span.Start.Col)
		}
		es = append(es, at{s, t, e})
	}
	// Right to left, so earlier offsets hold.
	slices.SortStableFunc(es, func(x, y at) int { return y.s - x.s })
	out := slices.Clone(b)
	for i, x := range es {
		if i > 0 && x.t > es[i-1].s {
			return nil, fmt.Errorf("line %d: overlapping edits", x.e.Span.Start.Line)
		}
		text := x.e.New
		if crlf {
			text = toCRLF(text)
		}
		out = append(out[:x.s:x.s], append([]byte(text), out[x.t:]...)...)
	}
	return out, nil
}

// allCRLF reports whether b has lines and every one of them ends in CRLF.
func allCRLF(b []byte) bool {
	n := bytes.Count(b, []byte("\n"))
	return n > 0 && bytes.Count(b, []byte("\r\n")) == n
}

// toCRLF is s with each LF that ends a line without CR ending it in CRLF.
func toCRLF(s string) string {
	if !strings.Contains(s, "\n") {
		return s
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' && (i == 0 || s[i-1] != '\r') {
			sb.WriteByte('\r')
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

// lineStarts is the byte offset each line of b starts at.
func lineStarts(b []byte) []int {
	out := []int{0}
	for i, c := range b {
		if c == '\n' {
			out = append(out, i+1)
		}
	}
	return out
}

// offsetOf is the byte offset of p (1-based line, 1-based byte column) in b.
func offsetOf(b []byte, starts []int, p graph.Pos) (int, bool) {
	if p.Line < 1 || p.Line > len(starts) || p.Col < 1 {
		return 0, false
	}
	o := starts[p.Line-1] + p.Col - 1
	end := len(b)
	if p.Line < len(starts) {
		end = starts[p.Line] // the line's newline is its last byte
	}
	if o > end {
		return 0, false
	}
	return o, true
}

// posOf is the position of byte offset o in b (1-based line, 1-based byte column).
func posOf(starts []int, o int) graph.Pos {
	i, found := slices.BinarySearch(starts, o)
	if !found {
		i--
	}
	return graph.Pos{Line: i + 1, Col: o - starts[i] + 1}
}

func (u *undoRec) save() error {
	b, err := json.Marshal(u)
	if err != nil {
		return err
	}
	return cas.WriteFileAtomic(filepath.Join(u.dir, "manifest.json"), b, 0o600)
}

// undo puts every file back as it was and removes what the write created, then forgets the
// record.
func (u *undoRec) undo() error {
	u.undone = true
	var errs []error
	for _, c := range u.Created {
		if err := os.Remove(filepath.Join(u.root, filepath.FromSlash(c))); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	// The directories the write made for them, once empty (a remove fails on one that is not).
	for _, c := range u.Created {
		for d := path.Dir(c); d != "." && d != "/"; d = path.Dir(d) {
			if os.Remove(filepath.Join(u.root, filepath.FromSlash(d))) != nil {
				break
			}
		}
	}
	for _, f := range u.Files {
		b, err := os.ReadFile(filepath.Join(u.dir, f.Blob))
		if err == nil {
			err = cas.WriteFileAtomic(filepath.Join(u.root, filepath.FromSlash(f.Path)), b, f.Mode)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		u.forget()
	}
	return errors.Join(errs...)
}

// forget drops the record once the write is kept.
func (u *undoRec) forget() { os.RemoveAll(u.dir) }

// pending is what the last rename left to apply: its candidates, kept for also and for the same
// call made again.
type pending struct {
	Address    string      `json:"address"`
	To         string      `json:"to"`
	Candidates []Candidate `json:"candidates,omitempty"`
	Applied    []string    `json:"applied,omitempty"`
	Said       []string    `json:"said,omitempty"`
	At         time.Time   `json:"at"`
	// Anchor says the rename was an anchor's: its candidates are applied without a build.
	Anchor bool `json:"anchor,omitempty"`
}

func readPending(dir string) *pending {
	b, err := os.ReadFile(filepath.Join(dir, "pending.json"))
	if err != nil {
		return nil
	}
	var p pending
	if json.Unmarshal(b, &p) != nil {
		return nil
	}
	return &p
}

// pend keeps p, the candidates a refactoring left, for a later also, and as its answer's record.
func (e *Engine) pend(dir string, p *pending) error {
	e.listed = p.Candidates
	return writePending(dir, p)
}

// again is the answer to a refactoring asked again (pending.again), its record listing what is left.
func (e *Engine) again(p *pending, form callform.Form) string {
	e.listed = p.Candidates
	return p.again(form)
}

func writePending(dir string, p *pending) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return cas.WriteFileAtomic(filepath.Join(dir, "pending.json"), b, 0o600)
}

// again is the answer to a rename made again after it was made: what it said, and what is left.
func (p *pending) again(form callform.Form) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Already renamed %s to %s; this call changed nothing.", p.Address, p.To)
	if len(p.Applied) > 0 {
		b.WriteString(" Applied since: " + strings.Join(p.Applied, ",") + ".")
	}
	b.WriteByte('\n')
	for _, l := range p.Said {
		if strings.HasPrefix(l, "  c") || strings.HasPrefix(l, "Matched by name") || strings.HasPrefix(l, "Left as written") || strings.HasPrefix(l, "In strings") {
			continue
		}
		b.WriteString(l + "\n")
	}
	work := slices.DeleteFunc(slices.Clone(p.Candidates), isProse)
	if len(work) == 0 {
		b.WriteString("It left nothing to apply.\n")
	} else {
		b.WriteString("Left to apply with " + form.AlsoName() + ":\n")
		for _, l := range candidateItems(work) {
			b.WriteString(l + "\n")
		}
	}
	if prose := slices.DeleteFunc(slices.Clone(p.Candidates), func(c Candidate) bool { return !isProse(c) }); len(prose) > 0 {
		b.WriteString(proseLine(prose, false, form) + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func writeAtomic(fn string, b []byte, mode os.FileMode) error {
	return cas.WriteFileAtomic(fn, b, mode)
}
