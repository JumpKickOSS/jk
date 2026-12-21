package graphsvc

import (
	"context"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
)

// SweepReport is what one Sweep deleted.
type SweepReport struct {
	// Keys are fragment cache keys no tracked file names any more; Blobs fragment blobs no
	// table refers to, Bytes their size.
	Keys, Blobs int
	Bytes       int64
	// Unmarked are the fragment blobs in a store another retention sweeps (Config.StoreSwept)
	// whose marks went: that sweep deletes them unless another user names them.
	Unmarked      int
	UnmarkedBytes int64
}

// Sweep deletes the fragment cache keys and fragment blobs that no workspace still uses: a
// syntactic key is live while some workspace's table holds a file whose content digest and
// extractor versions make it (the table records exactly those keys), a blob while a table (or a
// workspace in memory) refers to it. Workspaces this service knows only from disk count through
// their table.json. Entries written within Config.SweepGrace are spared (a refresh that has not
// written its table yet). In the daemon's CAS only blobs this service stored are candidates (it
// marks each under StateDir/graph/owned); other blobs are never touched. A parse helper's spool
// no running helper owns is removed once older than the grace (a process that died left it).
//
// Every workspace's lock is held while the live set is read and the dead entries deleted, so a
// refresh cannot start using an entry the sweep is deleting.
func (s *Service) Sweep(ctx context.Context) (SweepReport, error) {
	var rep SweepReport
	grace := s.cfg.SweepGrace
	if grace == 0 {
		grace = defaultSweepGrace
	}
	cutoff := time.Now().Add(-grace)

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return rep, ErrClosed
	}
	states := make([]*wsState, 0, len(s.ws))
	for _, st := range s.ws {
		states = append(states, st)
	}
	s.mu.Unlock()
	slices.SortFunc(states, func(a, b *wsState) int { return strings.Compare(a.root, b.root) })
	for _, st := range states {
		st.mu.Lock()
		defer st.mu.Unlock()
	}

	liveKeys, liveBlobs := map[string]bool{}, map[string]bool{}
	add := func(files []*fileRec) {
		for _, rec := range files {
			for _, r := range rec.Syn {
				if r.Key != "" {
					liveKeys[r.Key] = true
				}
				if r.Blob != "" {
					liveBlobs[r.Blob] = true
				}
			}
			for _, r := range rec.Exact {
				if r.Blob != "" {
					liveBlobs[r.Blob] = true
				}
			}
		}
	}
	for _, st := range states {
		if !st.loaded {
			continue
		}
		files := make([]*fileRec, 0, len(st.files))
		for _, rec := range st.files {
			files = append(files, rec)
		}
		add(files)
		for _, b := range st.units {
			liveBlobs[b] = true
		}
	}
	// Tables on disk: other workspaces, and the persisted state of those in memory (a table
	// being written names nothing the memory does not).
	base := filepath.Join(s.cfg.StateDir, "graph")
	tables, _ := filepath.Glob(filepath.Join(base, "*", "table.json"))
	for _, p := range tables {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var t table
		if err := json.Unmarshal(b, &t); err != nil {
			// An unreadable table protects nothing it names; it is ignored by load as well.
			continue
		}
		add(t.Files)
	}

	old := func(info fs.FileInfo) bool { return info.ModTime().Before(cutoff) }
	// Spools a parse helper of a process that died left behind.
	if entries, err := os.ReadDir(base); err == nil {
		s.pendMu.Lock()
		live := maps.Clone(s.spools)
		s.pendMu.Unlock()
		for _, e := range entries {
			p := filepath.Join(base, e.Name())
			if !isSpool(e.Name()) || live[p] {
				continue
			}
			if info, err := e.Info(); err == nil && old(info) {
				os.Remove(p)
			}
		}
	}
	// The key index.
	keysDir := s.keys.dir
	_ = filepath.WalkDir(keysDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || ctx.Err() != nil {
			return nil
		}
		rel, err := filepath.Rel(keysDir, p)
		if err != nil {
			return nil
		}
		key := "sha256:" + strings.ReplaceAll(filepath.ToSlash(rel), "/", "")
		if liveKeys[key] {
			return nil
		}
		if info, err := d.Info(); err == nil && old(info) && os.Remove(p) == nil {
			rep.Keys++
		}
		return nil
	})
	// The blobs.
	switch b := s.blobs.(type) {
	case dirBlobs:
		_ = filepath.WalkDir(b.dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || ctx.Err() != nil {
				return nil
			}
			rel, err := filepath.Rel(b.dir, p)
			if err != nil {
				return nil
			}
			h := strings.ReplaceAll(filepath.ToSlash(rel), "/", "")
			if !cas.IsDigest(h) || liveBlobs[h] {
				return nil
			}
			if info, err := d.Info(); err == nil && old(info) && os.Remove(p) == nil {
				rep.Blobs++
				rep.Bytes += info.Size()
			}
			return nil
		})
	case casBlobs:
		_ = filepath.WalkDir(b.owned, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || ctx.Err() != nil {
				return nil
			}
			rel, err := filepath.Rel(b.owned, p)
			if err != nil {
				return nil
			}
			h := strings.ReplaceAll(filepath.ToSlash(rel), "/", "")
			if !cas.IsDigest(h) || liveBlobs[h] {
				return nil
			}
			info, err := d.Info()
			if err != nil || !old(info) {
				return nil
			}
			dg, err := cas.ParseDigest(h)
			if err != nil {
				return nil
			}
			var size int64
			if bi, err := b.s.Stat(dg); err == nil {
				size = bi.Size
			}
			if s.cfg.StoreSwept {
				// Unmarked, the blob is the store's retention's to delete, which knows every user.
				if os.Remove(p) == nil {
					rep.Unmarked++
					rep.UnmarkedBytes += size
				}
				return nil
			}
			if b.s.Delete(dg) == nil && os.Remove(p) == nil {
				rep.Blobs++
				rep.Bytes += size
			}
			return nil
		})
	}
	return rep, ctx.Err()
}

// MarkedBlobs tells retain each fragment blob the service whose Config.StateDir is stateDir
// stored in a shared CAS (Config.Store) and still marks as its own. The shared store's retention
// pass counts them live: they are this service's to keep while a table names them and to delete
// when none does (Sweep), never another user's sweep's.
func MarkedBlobs(ctx context.Context, stateDir string, retain func(cas.Digest)) error {
	owned := filepath.Join(stateDir, "graph", "owned")
	err := filepath.WalkDir(owned, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(owned, p)
		if err != nil {
			return nil
		}
		if dg, err := cas.ParseDigest(strings.ReplaceAll(filepath.ToSlash(rel), "/", "")); err == nil {
			retain(dg)
		}
		return nil
	})
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
