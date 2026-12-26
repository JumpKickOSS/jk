package graphsvc

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
)

// A workspace is graph-active once something asked about its graph: a question (Graph, Answer,
// Settled: jk code, the graph methods and MCP tools, a refactoring) or an explicit Activate (an
// MCP session's first call). Only a graph-active workspace has its graph refreshed after a build
// (Background), gets the stale-anchor lines, and reads facts from a remote cache. The mark is a
// file in the workspace's saved state (activeFile: the root, its modification time the last
// activating event); a graph unused for Config.ActiveWindow, or whose root is gone, is deleted by
// Expire, which jkd runs with the cache's retention pass.

// activeFile names the mark in a workspace's state directory.
const activeFile = "active"

// DefaultActiveWindow is how long a graph is kept after the last event that activated it.
const DefaultActiveWindow = 14 * 24 * time.Hour

// activeTouch: an activation within this of the last one does not write the mark again.
const activeTouch = time.Minute

func (s *Service) activeWindow() time.Duration {
	if s.cfg.ActiveWindow > 0 {
		return s.cfg.ActiveWindow
	}
	return DefaultActiveWindow
}

// Activate marks the workspace holding dir graph-active now, without indexing it.
func (s *Service) Activate(ctx context.Context, dir string) error {
	_, st, release, err := s.hold(ctx, dir)
	if err != nil {
		return err
	}
	defer release()
	return st.activate()
}

// activate writes the workspace's mark (or moves its time to now).
func (st *wsState) activate() error {
	p := filepath.Join(st.dir, activeFile)
	now := st.svc.cfg.Now()
	if fi, err := os.Stat(p); err == nil && now.Sub(fi.ModTime()) < activeTouch && now.Sub(fi.ModTime()) >= 0 {
		return nil
	}
	if err := os.MkdirAll(st.dir, 0o755); err != nil {
		return err
	}
	// Whole or not at all: an expiry reads it meanwhile.
	if err := cas.WriteFileAtomic(p, []byte(st.root+"\n"), 0o644); err != nil {
		return err
	}
	return os.Chtimes(p, now, now)
}

// Active reports whether the workspace at root (absolute) is graph-active: activated within
// Config.ActiveWindow.
func (s *Service) Active(root string) bool {
	_, ok := s.LastActive(root)
	return ok
}

// LastActive is when the workspace at root (absolute) was last activated, ok false when it is
// not graph-active.
func (s *Service) LastActive(root string) (time.Time, bool) {
	root, err := filepath.Abs(root)
	if err != nil {
		return time.Time{}, false
	}
	for _, r := range []string{filepath.Clean(root), osfile.RealPath(root)} {
		if fi, err := os.Stat(filepath.Join(s.stateDirOf(r), activeFile)); err == nil {
			at := fi.ModTime()
			return at, s.cfg.Now().Sub(at) < s.activeWindow()
		}
	}
	return time.Time{}, false
}

// ExpireReport is what one Expire deleted.
type ExpireReport struct {
	// Unused are the graphs not activated within the window; Gone those whose root no longer
	// exists; Bytes their state on disk.
	Unused, Gone int
	Bytes        int64
}

// Expire deletes the saved state of every workspace that is not graph-active (never activated,
// last activated longer than Config.ActiveWindow ago) or whose root is gone, and drops it from
// memory; a workspace with an exact pass or a write running is left for the next one. A root it
// cannot stat for a reason other than its absence (a permission, a delete still pending) is not
// gone: an active graph there is kept, with a log line, and judged again at the next pass. A
// state directory it cannot delete (Windows: a file in it is open) keeps its marks (removeState)
// and is tried again at the next pass. The fragments only those graphs named go at the next
// Sweep.
func (s *Service) Expire(ctx context.Context) (ExpireReport, error) {
	var rep ExpireReport
	base := filepath.Join(s.cfg.StateDir, "graph")
	ents, err := os.ReadDir(base)
	if err != nil {
		if os.IsNotExist(err) {
			return rep, nil
		}
		return rep, err
	}
	now := s.cfg.Now()
	for _, e := range ents {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		dir := filepath.Join(base, e.Name())
		if !e.IsDir() || !isStateDir(dir) {
			continue
		}
		root, gone, unused := s.rootOf(dir), false, s.unused(dir, now)
		if root != "" {
			if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
				gone = true
			} else if err != nil && !unused {
				// Never deleted because of a permission or a pending delete: the next pass
				// sees the root gone, or there again.
				s.log.Info("graph: cannot tell whether a root is gone; its graph is kept until the next pass", "root", root, "err", err)
				continue
			}
		}
		if !gone && !unused {
			continue
		}
		var n int64
		// A question may have asked about it since the mark was read.
		expelled, err := s.expel(root, func() bool { return gone || s.unused(dir, now) }, func() error {
			n, _ = dirBytes(dir)
			return removeState(dir)
		})
		if err != nil {
			s.log.Warn("graph: an unused graph's state could not be deleted; tried again at the next pass", "root", root, "dir", dir, "err", err)
			continue
		}
		if !expelled {
			s.log.Info("graph: an unused graph is kept while it is asked about or a pass writes it; the next expiry takes it", "root", root, "gone", gone)
			continue
		}
		rep.Bytes += n
		if gone {
			rep.Gone++
		} else {
			rep.Unused++
		}
		s.log.Info("graph: deleted an unused graph", "root", root, "gone", gone, "bytes", n)
	}
	return rep, nil
}

// unused reports whether the workspace whose state is in dir was not activated within the window.
func (s *Service) unused(dir string, now time.Time) bool {
	fi, err := os.Stat(filepath.Join(dir, activeFile))
	return err != nil || now.Sub(fi.ModTime()) >= s.activeWindow()
}

// rootOf is the root whose state is in dir: what its mark says, else its table (never activated, or
// a mark cut short), else the workspace this process keeps there; "" when nothing says.
func (s *Service) rootOf(dir string) string {
	if b, err := os.ReadFile(filepath.Join(dir, activeFile)); err == nil {
		if root := strings.TrimSpace(string(b)); root != "" {
			return root
		}
	}
	if root := tableRoot(dir); root != "" {
		return root
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for root, st := range s.ws {
		if st.dir == dir {
			return root
		}
	}
	return ""
}

// tableRoot is the root the table in dir names, "" when it has none that reads.
func tableRoot(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "table.json"))
	if err != nil {
		return ""
	}
	var t struct {
		Root string `json:"root"`
	}
	_ = json.Unmarshal(b, &t)
	return t.Root
}

// removeState deletes a workspace's state directory, its marks (isStateDir) last: a removal
// that fails part way (Windows refuses to delete a file that is open without sharing delete)
// leaves a directory the next Expire still recognises and finishes, never an anonymous one no
// pass would take.
func removeState(dir string) error {
	ents, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	var first error
	for _, e := range ents {
		if slices.Contains(stateMarks, e.Name()) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil && first == nil {
			first = err
		}
	}
	if first != nil {
		return first
	}
	return os.RemoveAll(dir)
}

// stateMarks are the files that make a directory under graph/ a workspace's saved state.
var stateMarks = []string{"table.json", activeFile}

// isStateDir reports whether dir is a workspace's saved state (not the fragment index, the blob
// directory or the owned marks).
func isStateDir(dir string) bool {
	for _, f := range stateMarks {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			return true
		}
	}
	return false
}

// expel deletes the workspace at root, from memory and with remove from disk, under its lock: a
// question that arrives meanwhile waits, finds the state gone (hold) and starts on an empty one,
// rather than load or write files that are being deleted. It reports false, having done nothing,
// when still says the workspace is wanted again, or while a request uses it, an exact pass runs or
// a write is in flight. A remove that fails leaves the workspace out of memory all the same: the
// next question loads what is left. Config.OnForget is told of a workspace deleted.
func (s *Service) expel(root string, still func() bool, remove func() error) (bool, error) {
	s.mu.Lock()
	st := s.ws[root]
	made := st == nil
	if made {
		st = newState(s, root) // nothing is loaded: it stands for the root while its files go
		if root != "" {
			s.ws[root] = st
		}
	}
	s.mu.Unlock()
	done, err := func() (bool, error) {
		st.mu.Lock()
		defer st.mu.Unlock()
		drop := func() {
			st.gone = true
			s.mu.Lock()
			if s.ws[root] == st {
				delete(s.ws, root)
			}
			s.mu.Unlock()
		}
		if st.gone || st.working || st.inUse > 0 || st.inFlight.Load() > 0 || !still() {
			if made && !st.loaded && st.inUse == 0 {
				drop()
			}
			return false, nil
		}
		defer drop()
		return true, remove()
	}()
	if !done || err != nil {
		return false, err
	}
	s.envMu.Lock()
	delete(s.envs, filepath.Clean(root))
	s.envMu.Unlock()
	if s.cfg.OnForget != nil && root != "" {
		s.cfg.OnForget(root)
	}
	return true, nil
}

func dirBytes(dir string) (int64, error) {
	var n int64
	err := filepath.Walk(dir, func(_ string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			n += fi.Size()
		}
		return nil
	})
	return n, err
}

// EvictLRU is the cache limit's graph tier: it deletes the saved state of the least recently
// activated graphs (none activated within grace, none a pass is writing) until need bytes are
// freed or none is left, then sweeps the fragments only they named. It returns how many went and
// the bytes freed, their state and the swept fragments together.
func (s *Service) EvictLRU(ctx context.Context, need int64, grace time.Duration) (n int, freed int64) {
	base := filepath.Join(s.cfg.StateDir, "graph")
	ents, err := os.ReadDir(base)
	if err != nil {
		return 0, 0
	}
	type cand struct {
		dir, root string
		at        time.Time
	}
	var cs []cand
	for _, e := range ents {
		dir := filepath.Join(base, e.Name())
		if !e.IsDir() || !isStateDir(dir) {
			continue
		}
		fi, err := os.Stat(filepath.Join(dir, activeFile))
		if err != nil {
			continue // not graph-active: Expire's
		}
		cs = append(cs, cand{dir: dir, root: s.rootOf(dir), at: fi.ModTime()})
	}
	slices.SortStableFunc(cs, func(a, b cand) int { return a.at.Compare(b.at) })
	now := s.cfg.Now()
	for _, c := range cs {
		if freed >= need || ctx.Err() != nil {
			break
		}
		if now.Sub(c.at) < grace {
			continue
		}
		var b int64
		expelled, err := s.expel(c.root, func() bool {
			fi, err := os.Stat(filepath.Join(c.dir, activeFile))
			return err == nil && now.Sub(fi.ModTime()) >= grace
		}, func() error {
			b, _ = dirBytes(c.dir)
			return removeState(c.dir)
		})
		if err != nil {
			s.log.Info("graph: a graph the cache limit took could not be deleted; tried again at the next pass", "root", c.root, "err", err)
			continue
		}
		if !expelled {
			continue
		}
		s.log.Info("graph: deleted for the cache limit", "root", c.root, "bytes", b)
		n++
		freed += b
	}
	if n > 0 {
		if rep, err := s.Sweep(ctx); err == nil {
			freed += rep.Bytes
		}
	}
	return n, freed
}
