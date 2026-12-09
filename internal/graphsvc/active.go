package graphsvc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	_, st, err := s.resolve(ctx, dir)
	if err != nil {
		return err
	}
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
	if err := os.WriteFile(p, []byte(st.root+"\n"), 0o644); err != nil {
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
// memory; a workspace with an exact pass running is left for the next one. The fragments only
// those graphs named go at the next Sweep.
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
		root, gone, unused := "", false, true
		if b, err := os.ReadFile(filepath.Join(dir, activeFile)); err == nil {
			root = strings.TrimSpace(string(b))
			if fi, err := os.Stat(filepath.Join(dir, activeFile)); err == nil && now.Sub(fi.ModTime()) < s.activeWindow() {
				unused = false
			}
			if _, err := os.Stat(root); os.IsNotExist(err) {
				gone = true
			}
		}
		if !gone && !unused {
			continue
		}
		if root != "" && !s.forget(root) {
			continue // a pass runs: the next expiry
		}
		n, _ := dirBytes(dir)
		if err := os.RemoveAll(dir); err != nil {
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

// isStateDir reports whether dir is a workspace's saved state (not the fragment index, the blob
// directory or the owned marks).
func isStateDir(dir string) bool {
	for _, f := range []string{"table.json", activeFile} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			return true
		}
	}
	return false
}

// forget drops the workspace at root from memory unless an exact pass runs there; false then.
func (s *Service) forget(root string) bool {
	s.mu.Lock()
	st := s.ws[root]
	s.mu.Unlock()
	if st == nil {
		return true
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.working || st.inFlight.Load() > 0 {
		return false
	}
	s.mu.Lock()
	if s.ws[root] == st {
		delete(s.ws, root)
	}
	s.mu.Unlock()
	return true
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
