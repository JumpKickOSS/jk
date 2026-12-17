package gitsrc

import (
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/fstamp"
)

// heldTree is what a tree directory's last full check (manifest.verify) saw: its record, the
// record file's stamp, and every folder's stamp. While each of those and each file's recorded
// stamp still hold, the tree is the one checked: a file edited moves its own stamp, and an entry
// added, removed or renamed moves its folder's. So a use stats the folders and files, and reads
// neither the record nor any folder's listing.
type heldTree struct {
	m      *manifest
	record int64            // the record file's stamp, folded
	dirs   map[string]int64 // folder (slash path, "." the tree's root) → its stamp, folded
}

// remember keeps m, just checked in full, as dir's held tree when every stamp it rests on can
// vouch (a file system with fine timestamps and change times, nothing racy); else forgets dir,
// so its next use is checked in full again.
func (s *Store) remember(dir string, m *manifest) {
	s.mu.Lock()
	delete(s.held, dir)
	s.mu.Unlock()
	now := time.Now()
	window := fstamp.Probe(filepath.Dir(dir))
	if window > time.Second {
		return
	}
	// The record may have been written just now (its stamps restamped): jk's own file, whose
	// stamp only tells a later use it was written again.
	rec, _, err := fstamp.Stat(recordPath(dir))
	if err != nil {
		return
	}
	h := &heldTree{m: m, record: rec.Fold(), dirs: map[string]int64{}}
	h.dirs["."] = 0
	for _, r := range m.Entries {
		if r.Kind == "file" && r.Stamp == 0 {
			return // a file hashed on every use: no stamp vouches for it
		}
		if r.Kind == "dir" {
			h.dirs[r.Path] = 0
		}
		for d := path.Dir(r.Path); d != "."; d = path.Dir(d) {
			h.dirs[d] = 0
		}
	}
	for d := range h.dirs {
		st, _, err := fstamp.Stat(filepath.Join(dir, filepath.FromSlash(d)))
		if err != nil || st.Ctime == 0 || st.Racy(now, fstamp.DefaultRacyWindow) {
			return
		}
		h.dirs[d] = st.Fold()
	}
	s.mu.Lock()
	if s.held == nil {
		s.held = map[string]*heldTree{}
	}
	s.held[dir] = h
	s.mu.Unlock()
}

// holds is dir's held tree's record when every stamp it rests on still holds, else nil (the
// caller checks the tree in full).
func (s *Store) holds(dir string) *manifest {
	s.mu.Lock()
	h := s.held[dir]
	s.mu.Unlock()
	if h == nil {
		return nil
	}
	if st, _, err := fstamp.Stat(recordPath(dir)); err != nil || st.Fold() != h.record {
		return nil
	}
	for d, want := range h.dirs {
		if st, _, err := fstamp.Stat(filepath.Join(dir, filepath.FromSlash(d))); err != nil || st.Fold() != want {
			return nil
		}
	}
	// Each file's stamp, on a few goroutines: a stat each.
	var next atomic.Int64
	var moved atomic.Bool
	var wg sync.WaitGroup
	n := min(runtime.GOMAXPROCS(0), 8)
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !moved.Load() {
				i := int(next.Add(1) - 1)
				if i >= len(h.m.Entries) {
					return
				}
				r := h.m.Entries[i]
				p := filepath.Join(dir, filepath.FromSlash(r.Path))
				fi, err := os.Lstat(p)
				switch {
				case err != nil:
					moved.Store(true)
				case r.Kind == "file":
					if !fi.Mode().IsRegular() || fstamp.Of(p, fi).Fold() != r.Stamp {
						moved.Store(true)
					}
				case r.Kind == "link" && linksAreLinks:
					if t, err := os.Readlink(p); err != nil || t != r.Target {
						moved.Store(true)
					}
				case r.Kind == "link":
					moved.Store(true) // a file holding the target: checked in full
				case r.Kind == "dir":
					if !fi.IsDir() {
						moved.Store(true)
					}
				}
			}
		}()
	}
	wg.Wait()
	if moved.Load() {
		return nil
	}
	return h.m
}
