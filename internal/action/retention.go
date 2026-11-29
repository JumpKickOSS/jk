package action

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
)

// Layout says how a cache tier is laid out on disk, which decides what one victim is.
type Layout int

const (
	// Files: a flat or sharded tree of files. One victim is one file.
	Files Layout = iota + 1
	// Subtrees: a directory of self-contained trees. One victim is one child tree; a loose file
	// beside them is residue.
	Subtrees
	// NestedSubtrees: two levels of Subtrees; the cap applies per parent.
	NestedSubtrees
	// Delegated: bounded by its own pass (the action cache's Prune), run through
	// Retention.Delegate.
	Delegated
	// Unbounded: deliberately unbounded, and Bound.Reason says why.
	Unbounded
)

type capKind int

const (
	capNone capKind = iota
	capCount
	capResetOverBytes
	capResetAlways
)

// Cap is what a bound does once its window has run.
type Cap struct {
	kind capKind
	n    int64
}

// NoCap: the window is the whole policy.
func NoCap() Cap { return Cap{} }

// CountCap keeps at most max survivors, oldest mtime out first.
func CountCap(max int) Cap { return Cap{kind: capCount, n: int64(max)} }

// ResetOverBytes deletes the whole tier when it holds more than budget bytes: for tiers whose
// mtime is not a use clock, where ranking victims would be guesswork.
func ResetOverBytes(budget int64) Cap { return Cap{kind: capResetOverBytes, n: budget} }

// ResetAlways deletes the tier on every pass: for links and snapshots recreated on demand.
func ResetAlways() Cap { return Cap{kind: capResetAlways} }

// Bound is what holds one tier down: an optional window, then a cap. The window runs
// unconditionally; only then does the cap act. Clocks are mtimes (atime is off on many
// filesystems); where mtime is not a use clock the bound should not rank: cap by count or reset.
type Bound struct {
	Layout Layout
	Window time.Duration // <= 0: none
	Cap    Cap
	Reason string // required for Unbounded, empty otherwise
}

// FilesBound bounds a tree of files.
func FilesBound(window time.Duration, c Cap) Bound {
	return Bound{Layout: Files, Window: window, Cap: c}
}

// SubtreesBound bounds a directory of trees.
func SubtreesBound(window time.Duration, c Cap) Bound {
	return Bound{Layout: Subtrees, Window: window, Cap: c}
}

// NestedSubtreesBound bounds two levels of trees, capping per parent.
func NestedSubtreesBound(window time.Duration, c Cap) Bound {
	return Bound{Layout: NestedSubtrees, Window: window, Cap: c}
}

// DelegatedBound hands the tier to Retention.Delegate.
func DelegatedBound() Bound { return Bound{Layout: Delegated} }

// UnboundedBound keeps a tier forever, for the reason given (bookkeeping, not cache).
func UnboundedBound(reason string) Bound { return Bound{Layout: Unbounded, Reason: reason} }

// Tiers maps each top-level entry under a cache root to its bound. The table is the whole
// design: an entry the table does not name is residue and is reclaimed, so the only way to keep
// a new tier is to give it a bound, or an Unbounded one with a reason. A tier cannot grow without
// limit because its bound lives somewhere nobody calls.
type Tiers map[string]Bound

// Validate checks every bound is well formed.
func (t Tiers) Validate() error {
	for name, b := range t {
		if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
			return fmt.Errorf("tier %q: want one path element", name)
		}
		switch b.Layout {
		case Files, Subtrees, NestedSubtrees, Delegated:
			if b.Reason != "" {
				return fmt.Errorf("tier %q: only an unbounded tier gives a reason", name)
			}
		case Unbounded:
			if strings.TrimSpace(b.Reason) == "" {
				return fmt.Errorf("tier %q: an unbounded tier must say why", name)
			}
		default:
			return fmt.Errorf("tier %q: no layout", name)
		}
		if b.Cap.kind != capNone && b.Cap.kind != capResetAlways && b.Cap.n <= 0 {
			return fmt.Errorf("tier %q: a cap needs a positive limit", name)
		}
	}
	return nil
}

// Retention applies a tier table to one cache root.
type Retention struct {
	Root  string
	Tiers Tiers
	// Delegate runs a Delegated tier's own pass and returns what it removed.
	Delegate func(ctx context.Context, tier string) (Tally, error)
	// Grace protects anything younger (cas.MinAgeForSweep by default). The reset caps ignore it:
	// half a tier of derived snapshots is not a state worth aiming for.
	Grace  time.Duration
	Now    func() time.Time
	DryRun bool
}

// Tally counts regular files removed and their bytes.
type Tally struct {
	Files int
	Bytes int64
}

func (t Tally) plus(o Tally) Tally { return Tally{t.Files + o.Files, t.Bytes + o.Bytes} }

// RetentionReport is what one Run removed.
type RetentionReport struct {
	Tally
	// Residue lists the top-level names the table did not know, which the run reclaimed.
	Residue []string
}

// Run applies every tier's bound, then reclaims whatever the table does not name.
func (r Retention) Run(ctx context.Context) (RetentionReport, error) {
	var rep RetentionReport
	if err := r.Tiers.Validate(); err != nil {
		return rep, err
	}
	if fi, err := os.Stat(r.Root); err != nil || !fi.IsDir() {
		return rep, nil
	}
	if r.Grace <= 0 {
		r.Grace = cas.MinAgeForSweep
	}
	if r.Now == nil {
		r.Now = time.Now
	}
	now := r.Now()
	for _, name := range sortedKeys(r.Tiers) {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		b := r.Tiers[name]
		root := filepath.Join(r.Root, name)
		var t Tally
		var err error
		switch b.Layout {
		case Delegated:
			if r.Delegate != nil {
				t, err = r.Delegate(ctx, name)
			}
		case Unbounded:
		case Files:
			t, err = r.files(root, b, now)
		case Subtrees:
			t, err = r.subtrees(root, b, now)
		case NestedSubtrees:
			t, err = r.strays(root, now)
			if err == nil {
				parents, _ := os.ReadDir(root)
				for _, p := range parents {
					if p.IsDir() {
						var pt Tally
						pt, err = r.subtrees(filepath.Join(root, p.Name()), b, now)
						t = t.plus(pt)
						if err != nil {
							break
						}
					}
				}
			}
		}
		if err != nil {
			return rep, fmt.Errorf("tier %s: %w", name, err)
		}
		rep.Tally = rep.Tally.plus(t)
	}
	children, err := os.ReadDir(r.Root)
	if err != nil {
		return rep, err
	}
	for _, c := range children {
		if _, known := r.Tiers[c.Name()]; known {
			continue
		}
		p := filepath.Join(r.Root, c.Name())
		if now.Sub(newest(p)) < r.Grace {
			continue
		}
		t, err := r.remove(p)
		if err != nil {
			return rep, err
		}
		rep.Residue = append(rep.Residue, c.Name())
		rep.Tally = rep.Tally.plus(t)
	}
	return rep, nil
}

type tierEntry struct {
	path  string
	mtime time.Time
	size  int64
}

func expired(window time.Duration, now, mtime time.Time) bool {
	return window > 0 && now.Sub(mtime) >= window
}

func (r Retention) files(root string, b Bound, now time.Time) (Tally, error) {
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		return Tally{}, nil
	}
	if b.Cap.kind == capResetAlways {
		return r.remove(root)
	}
	var entries []tierEntry
	var total int64
	err := filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if err != nil || de.IsDir() {
			return nil
		}
		fi, err := de.Info()
		if err != nil || !fi.Mode().IsRegular() {
			return nil
		}
		entries = append(entries, tierEntry{p, fi.ModTime(), fi.Size()})
		total += fi.Size()
		return nil
	})
	if err != nil {
		return Tally{}, err
	}
	var out Tally
	var survivors []tierEntry
	for _, e := range entries {
		if expired(b.Window, now, e.mtime) && now.Sub(e.mtime) >= r.Grace {
			t, err := r.remove(e.path)
			if err != nil {
				return out, err
			}
			out = out.plus(t)
			total -= e.size
		} else {
			survivors = append(survivors, e)
		}
	}
	switch b.Cap.kind {
	case capCount:
		if extra := len(survivors) - int(b.Cap.n); extra > 0 {
			slices.SortStableFunc(survivors, func(a, c tierEntry) int { return a.mtime.Compare(c.mtime) })
			for _, e := range survivors[:extra] {
				if now.Sub(e.mtime) < r.Grace {
					continue
				}
				t, err := r.remove(e.path)
				if err != nil {
					return out, err
				}
				out = out.plus(t)
			}
		}
	case capResetOverBytes:
		if total > b.Cap.n {
			t, err := r.remove(root)
			if err != nil {
				return out, err
			}
			out = out.plus(t)
		}
	}
	if !r.DryRun && out.Files > 0 {
		pruneEmptyDirs(root)
	}
	return out, nil
}

// strays reclaims loose files in a tier of trees: residue such as an interrupted extract's
// archive, which no window or cap is written against.
func (r Retention) strays(root string, now time.Time) (Tally, error) {
	var out Tally
	children, _ := os.ReadDir(root)
	for _, c := range children {
		if c.IsDir() {
			continue
		}
		p := filepath.Join(root, c.Name())
		if now.Sub(newest(p)) < r.Grace {
			continue
		}
		t, err := r.remove(p)
		if err != nil {
			return out, err
		}
		out = out.plus(t)
	}
	return out, nil
}

func (r Retention) subtrees(root string, b Bound, now time.Time) (Tally, error) {
	if fi, err := os.Stat(root); err != nil || !fi.IsDir() {
		return Tally{}, nil
	}
	out, err := r.strays(root, now)
	if err != nil {
		return out, err
	}
	children, _ := os.ReadDir(root)
	var survivors []tierEntry
	for _, c := range children {
		if !c.IsDir() {
			continue
		}
		p := filepath.Join(root, c.Name())
		m := newest(p)
		if expired(b.Window, now, m) && now.Sub(m) >= r.Grace {
			t, err := r.remove(p)
			if err != nil {
				return out, err
			}
			out = out.plus(t)
		} else {
			survivors = append(survivors, tierEntry{path: p, mtime: m})
		}
	}
	if b.Cap.kind == capCount {
		if extra := len(survivors) - int(b.Cap.n); extra > 0 {
			slices.SortStableFunc(survivors, func(a, c tierEntry) int { return a.mtime.Compare(c.mtime) })
			for _, e := range survivors[:extra] {
				if now.Sub(e.mtime) < r.Grace {
					continue
				}
				t, err := r.remove(e.path)
				if err != nil {
					return out, err
				}
				out = out.plus(t)
			}
		}
	}
	return out, nil
}

// newest is the newest mtime anywhere under p, directories included: a tree in use is stamped
// by its writer, and a directory a writer just created is young.
func newest(p string) time.Time {
	var m time.Time
	filepath.WalkDir(p, func(_ string, de fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if fi, err := de.Info(); err == nil && fi.ModTime().After(m) {
			m = fi.ModTime()
		}
		return nil
	})
	return m
}

// remove deletes a file or a tree (or, in a dry run, measures it). It counts regular files.
func (r Retention) remove(p string) (Tally, error) {
	var t Tally
	filepath.WalkDir(p, func(_ string, de fs.DirEntry, err error) error {
		if err == nil && de.Type().IsRegular() {
			if fi, err := de.Info(); err == nil {
				t.Files++
				t.Bytes += fi.Size()
			}
		}
		return nil
	})
	if r.DryRun {
		return t, nil
	}
	if err := removeAll(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return t, err
	}
	return t, nil
}

// removeAll is os.RemoveAll that first makes read-only entries writable (a CAS blob is 0400, and
// Windows refuses to delete a read-only file).
func removeAll(p string) error {
	err := os.RemoveAll(p)
	if err == nil {
		return nil
	}
	filepath.WalkDir(p, func(q string, de fs.DirEntry, err error) error {
		if err == nil {
			if de.IsDir() {
				os.Chmod(q, 0o700)
			} else {
				os.Chmod(q, 0o600)
			}
		}
		return nil
	})
	return os.RemoveAll(p)
}

// pruneEmptyDirs removes directories under root left empty, deepest first; root stays.
func pruneEmptyDirs(root string) {
	var dirs []string
	filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if err == nil && de.IsDir() && p != root {
			dirs = append(dirs, p)
		}
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		os.Remove(dirs[i])
	}
}
