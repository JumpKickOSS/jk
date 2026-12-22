package agents

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"jumpkick.build/jk/internal/cas"
)

// A wiring is written in two passes (docs/design/project-form.md): every file is read and edited in
// memory first (a writer with a plan), and only then written, AGENTS.md last. Its begin marker
// names the form of every file jk agents wrote beside it, so it lands only once each of them has:
// a write that fails stops there, nothing after it is written, and the marker keeps the form it
// had. The files written before it are this form's (the next job writes the rest).

// planned is one write of a plan.
type planned struct {
	file string // the path the step wrote (a symlink's, not its target's)
	text string
	drop bool // the file goes instead
	// sum, for a file the list names that this jk no longer writes (Result.retire), is its digest:
	// it goes only while its bytes are still those, and the empty directories above it with it.
	sum string
}

// plan is a pass's writes, in the order its steps made them.
type plan struct {
	entries []planned
	// wrote is every file commit wrote or removed, with the digests of its bytes before and after,
	// whether or not the commit ended well.
	wrote []Wrote
}

// Wrote is one file a commit changed: its path (a symlink's target) and the SHA-256 of its bytes
// right before the write and after it, "" for no file.
type Wrote struct{ File, Before, After string }

// commit writes p's files in order, root's AGENTS.md last, each through guard, a removal too. The
// first that cannot be written stops it: the error names that file relative to root, never the staging file
// beside it, and a guard's leftError comes back as it is. written is the files written before it,
// dirs the directories the writes created (both relative to root, slash-separated).
func (p *plan) commit(root string, guard func(string) error) (written, dirs []string, err error) {
	guide := filepath.Join(root, GuideFile)
	order := slices.Clone(p.entries)
	slices.SortStableFunc(order, func(a, b planned) int {
		switch {
		case a.file == guide && b.file != guide:
			return 1
		case a.file != guide && b.file == guide:
			return -1
		}
		return 0
	})
	for _, e := range order {
		rel := relSlash(root, e.file)
		missing := missingDirs(root, rel)
		file := e.lands()
		before := digestAt(file)
		switch {
		case e.drop && e.sum != "":
			err = retireNow(root, rel, e.sum, guard)
		case e.drop:
			if guard != nil {
				err = guard(e.file)
			}
			if err == nil {
				err = os.Remove(e.file)
			}
		default:
			err = writer{guard: guard}.write(e.file, e.text)
		}
		if want := e.want(); want != before && (err == nil || digestAt(file) == want) {
			p.wrote = append(p.wrote, Wrote{File: file, Before: before, After: want})
		}
		if left := (*leftError)(nil); errors.As(err, &left) {
			return written, dirs, left
		}
		if err != nil {
			if e.drop {
				return written, dirs, fmt.Errorf("%s cannot be removed (%v)", rel, bareErr(err))
			}
			return written, dirs, fmt.Errorf("%s cannot be written (%v)", rel, bareErr(err))
		}
		written = append(written, rel)
		for _, d := range missing {
			if exists(root, d) {
				dirs = appendOnce(dirs, d)
			}
		}
	}
	return written, dirs, nil
}

// lands is where e's write lands: the target of a symlink at its file, whose removal takes the link.
func (e planned) lands() string {
	if !e.drop {
		if target, _, err := resolve(e.file); err == nil {
			return target
		}
	}
	return e.file
}

// want is the digest of what e's write leaves at its file, "" for a removal.
func (e planned) want() string {
	if e.drop {
		return ""
	}
	return fullSum([]byte(e.text))
}

// digestAt is the digest of the file at path, "" where there is none to read.
func digestAt(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return fullSum(b)
}

func fullSum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// writable is the first error a write of p's files would meet, found before any is written: a
// file that does not open for writing, or a directory that takes no new file (each write stages
// its bytes beside the file and renames them over it).
func (p *plan) writable(root string) error {
	for _, e := range p.entries {
		rel := relSlash(root, e.file)
		if e.drop {
			// A removal needs its directory to take a change, not the file to open.
			if err := cas.CanStageIn(filepath.Dir(e.file)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("%s cannot be removed (its directory: %v)", rel, bareErr(err))
			}
			continue
		}
		target, _, err := resolve(e.file)
		if err != nil {
			return fmt.Errorf("%s cannot be written (%v)", rel, err)
		}
		if f, err := os.OpenFile(target, os.O_WRONLY, 0); err == nil {
			f.Close()
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s cannot be written (%v)", rel, bareErr(err))
		}
		if err := cas.CanStageIn(filepath.Dir(target)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s cannot be written (its directory: %v)", rel, bareErr(err))
		}
	}
	return nil
}

// unreadable is the first file of the wiring of hosts (those root is wired for) that is there but
// does not read: it may hold jk's entry, so it is never taken for a file without one. A path of an
// agent the project is not wired for is no part of its wiring, whatever is there (a file named
// .kiro, a directory at .codex/hooks.json).
func unreadable(root string, hosts []string) error {
	for _, h := range hosts {
		for _, f := range hostFiles[h] {
			if _, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f))); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("%s cannot be read (%v)", f, bareErr(err))
			}
		}
	}
	return nil
}

// bareErr is err without the path it names (a staging file's, or the whole path of a file the
// message names already).
func bareErr(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Err
	}
	return err
}

// relSlash is path relative to root, slash-separated; path itself when it is not under root.
func relSlash(root, path string) string {
	r, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(r)
}
