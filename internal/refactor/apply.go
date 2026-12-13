package refactor

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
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
	moved := map[string]string{}
	for _, m := range moves {
		moved[m.From] = m.To
	}
	paths := make([]string, 0, len(edits)+len(moves))
	for p := range edits {
		paths = append(paths, p)
	}
	for _, m := range moves {
		if _, ok := edits[m.From]; !ok {
			paths = append(paths, m.From)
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
	if err := u.save(); err != nil {
		os.RemoveAll(u.dir)
		return nil, err
	}
	for _, f := range u.Files {
		dst := f.Path
		if to, ok := moved[f.Path]; ok {
			dst = to
		}
		fn := filepath.Join(root, filepath.FromSlash(dst))
		if err := cas.WriteFileAtomic(fn, next[f.Path], f.Mode); err != nil {
			return nil, errors.Join(err, u.undo())
		}
		if dst != f.Path {
			if err := os.Remove(filepath.Join(root, filepath.FromSlash(f.Path))); err != nil {
				return nil, errors.Join(err, u.undo())
			}
		}
	}
	return u, nil
}

// spliced is b with edits (sorted, each on one line with byte columns) applied.
func spliced(b []byte, edits []Edit) ([]byte, error) {
	if len(edits) == 0 {
		return b, nil
	}
	lines := strings.SplitAfter(string(b), "\n")
	byLine := map[int][]Edit{}
	for _, e := range edits {
		byLine[e.Span.Start.Line] = append(byLine[e.Span.Start.Line], e)
	}
	for n, es := range byLine {
		if n < 1 || n > len(lines) {
			return nil, fmt.Errorf("line %d is past the end", n)
		}
		l := lines[n-1]
		// Right to left, so earlier columns hold.
		slices.SortFunc(es, func(a, b Edit) int { return b.Span.Start.Col - a.Span.Start.Col })
		for i, e := range es {
			if i > 0 && e.Span.End.Col > es[i-1].Span.Start.Col {
				return nil, fmt.Errorf("line %d: overlapping edits", n)
			}
			s, t := e.Span.Start.Col-1, e.Span.End.Col-1
			if s < 0 || t > len(l) || l[s:t] != e.Old {
				return nil, fmt.Errorf("line %d no longer reads %q at column %d", n, e.Old, e.Span.Start.Col)
			}
			l = l[:s] + e.New + l[t:]
		}
		lines[n-1] = l
	}
	return []byte(strings.Join(lines, "")), nil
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
func (p *pending) again() string {
	var b strings.Builder
	fmt.Fprintf(&b, "Already renamed %s to %s; this call changed nothing.", p.Address, p.To)
	if len(p.Applied) > 0 {
		b.WriteString(" Applied since: " + strings.Join(p.Applied, ",") + ".")
	}
	b.WriteByte('\n')
	for _, l := range p.Said {
		if strings.HasPrefix(l, "  c") || strings.HasPrefix(l, "Matched by name") {
			continue
		}
		b.WriteString(l + "\n")
	}
	if len(p.Candidates) == 0 {
		b.WriteString("It left nothing to apply.")
	} else {
		b.WriteString("Left to apply with also:\n")
		for _, l := range candidateLines(p.Candidates)[1:] {
			b.WriteString(l + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func writeAtomic(fn string, b []byte, mode os.FileMode) error {
	return cas.WriteFileAtomic(fn, b, mode)
}
