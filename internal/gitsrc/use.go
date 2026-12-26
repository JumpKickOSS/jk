package gitsrc

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
)

// UseStampEvery is how often a mirror's or tree's use is written down (<path>.used): a use costs a
// stat, and a stamp may be this much older than the last use.
const UseStampEvery = time.Hour

func usePath(p string) string { return p + ".used" }

// used stamps p, a mirror or a tree just handed on, as used now. A stamp that cannot be written (a
// read-only cache) leaves the older one: p goes sooner, and is fetched again.
func used(p string) {
	now := time.Now()
	if fi, err := os.Stat(usePath(p)); err == nil {
		if age := now.Sub(fi.ModTime()); age >= 0 && age < UseStampEvery {
			return
		}
		_ = os.Chtimes(usePath(p), now, now)
		return
	}
	_ = os.WriteFile(usePath(p), nil, 0o644)
}

// lastUse is when p was last used: its stamp's time, else its record's, else its own (what a crash
// left has only that).
func lastUse(p string) time.Time {
	for _, f := range []string{usePath(p), recordPath(p), p} {
		if fi, err := os.Lstat(f); err == nil {
			return fi.ModTime()
		}
	}
	return time.Time{}
}

// Kept is a repository's mirror, or one commit's tree, in the store.
type Kept struct {
	Path     string
	Bytes    int64
	LastUsed time.Time
	key      string // the repository's (urlKey)
}

// ByUse lists what the store holds, the least recently used first.
func (s *Store) ByUse(ctx context.Context) []Kept {
	var out []Kept
	list := func(dir, key string) {
		ents, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range ents {
			if !e.IsDir() || ctx.Err() != nil {
				continue
			}
			k := Kept{Path: filepath.Join(dir, e.Name()), key: key}
			if key == "" {
				k.key = e.Name()
			}
			k.LastUsed, k.Bytes = lastUse(k.Path), size(k.Path)
			out = append(out, k)
		}
	}
	list(filepath.Join(s.Dir, "db"), "")
	repos, _ := os.ReadDir(filepath.Join(s.Dir, "co"))
	for _, r := range repos {
		if r.IsDir() {
			list(filepath.Join(s.Dir, "co", r.Name()), r.Name())
		}
	}
	slices.SortStableFunc(out, func(a, b Kept) int { return a.LastUsed.Compare(b.LastUsed) })
	return out
}

func size(root string) int64 {
	var n int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// Evict removes k unless it was used since before, or its repository is in use now (a fetch or a
// checkout holds it), and reports whether it went. What goes is fetched again at its next use.
// Another jkd on the home may use the store too: before lies far enough back (the caller's grace)
// that no job of it still reads the tree.
func (s *Store) Evict(k Kept, before time.Time) bool {
	unlock, ok := s.tryLock(k.key)
	if !ok {
		return false
	}
	defer unlock()
	if !lastUse(k.Path).Before(before) {
		return false
	}
	s.mu.Lock()
	delete(s.held, k.Path)
	s.mu.Unlock()
	// The record first: a tree without one was never handed out, so what a crash or a file in use
	// (Windows) leaves of it is laid down again whole.
	if err := os.Remove(recordPath(k.Path)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if strings.HasPrefix(k.Path, filepath.Join(s.Dir, "db")+string(filepath.Separator)) {
		// The same for a mirror: without HEAD it is made anew.
		if err := os.Remove(filepath.Join(k.Path, "HEAD")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false
		}
	}
	if err := os.RemoveAll(k.Path); err != nil {
		return false
	}
	_ = os.Remove(usePath(k.Path))
	_ = os.Remove(filepath.Dir(k.Path)) // fails, as wanted, while it holds another tree
	return true
}

// tryLock is lock without waiting; false when the repository is in use, by this process or another.
func (s *Store) tryLock(key string) (func(), bool) {
	dir := filepath.Join(s.Dir, "lock")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, false
	}
	unlock, ok, err := cas.TryLockFile(filepath.Join(dir, key))
	return unlock, ok && err == nil
}
