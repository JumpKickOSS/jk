// Package fswatch reports changes under a directory tree by polling file stamps (size and
// modification time): no file-event dependency, the same on every OS and on network volumes. It
// skips output trees, version control, dot directories, writers' staging temps (cas.IsStaging) and
// editors' backup files; a file jk wrote itself (the lock, the agent wiring) is no change when the
// poller's Own says so, while a person's edit of the same file is. jk watch (in the client) and jk dev (in jkd) share it.
package fswatch

import (
	"context"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
)

// DefaultInterval is the poll period of a tree that scans fast; a slower scan stretches it so
// polling costs at most about 2% of one core (MaxInterval at most).
const (
	DefaultInterval = 250 * time.Millisecond
	MinInterval     = 100 * time.Millisecond
	MaxInterval     = 2 * time.Second
)

// SkipDirs are directories never watched: outputs and tools' state.
var SkipDirs = []string{"target", "node_modules", "build", "out", "dist", ".git", ".hg", ".svn", ".jj"}

// Watcher reports changes under a root.
type Watcher interface {
	// Wait blocks until something changed (the changed paths, slash-separated and relative to
	// the root), or ctx ends.
	Wait(ctx context.Context) ([]string, error)
}

// Poller compares file stamps every interval.
type Poller struct {
	root string
	// Interval is the fixed poll period; zero adapts it to the scan's cost (MinInterval to
	// MaxInterval, about 50 times the last scan).
	Interval time.Duration
	// Skip, when set, also leaves out these slash-separated directories relative to the root (and
	// everything under them).
	Skip []string
	// Own, when set, reports whether a changed file (its absolute path) holds what jk itself wrote
	// there (ownwrite.Mine): such a change wakes nothing.
	Own  func(path string) bool
	last map[string]stamp
	cost time.Duration
}

type stamp struct {
	size int64
	mod  int64
}

// NewPoller watches root from now on (the files there now are the baseline).
func NewPoller(root string, interval time.Duration, skip ...string) *Poller {
	w := &Poller{root: root, Interval: interval, Skip: skip}
	w.last = w.scan()
	return w
}

// Skipped reports whether a walked entry is never watched; rel is slash-separated.
func Skipped(rel string, d fs.DirEntry) bool {
	name := d.Name()
	if d.IsDir() {
		return rel != "." && (strings.HasPrefix(name, ".") || slices.Contains(SkipDirs, name))
	}
	return cas.IsStaging(name) || strings.HasSuffix(name, "~") || strings.HasSuffix(name, ".swp") ||
		strings.HasPrefix(name, ".#") || (strings.HasPrefix(name, "#") && strings.HasSuffix(name, "#"))
}

func (w *Poller) scan() map[string]stamp {
	t0 := time.Now()
	out := map[string]stamp{}
	_ = filepath.WalkDir(w.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(w.root, p)
		rel = filepath.ToSlash(rel)
		if Skipped(rel, d) || (d.IsDir() && slices.Contains(w.Skip, rel)) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				out[rel] = stamp{fi.Size(), fi.ModTime().UnixNano()}
			}
		}
		return nil
	})
	w.cost = time.Since(t0)
	return out
}

func (w *Poller) interval() time.Duration {
	if w.Interval > 0 {
		return w.Interval
	}
	return min(max(50*w.cost, MinInterval), MaxInterval)
}

// Wait implements Watcher.
func (w *Poller) Wait(ctx context.Context) ([]string, error) {
	for {
		t := time.NewTimer(w.interval())
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
		now := w.scan()
		var changed []string
		for p, s := range now {
			if o, ok := w.last[p]; !ok || o != s {
				changed = append(changed, p)
			}
		}
		for p := range w.last {
			if _, ok := now[p]; !ok {
				changed = append(changed, p)
			}
		}
		w.last = now
		if w.Own != nil {
			changed = slices.DeleteFunc(changed, func(p string) bool {
				_, there := now[p]
				return there && w.Own(filepath.Join(w.root, filepath.FromSlash(p)))
			})
		}
		if len(changed) > 0 {
			slices.Sort(changed)
			return changed, nil
		}
	}
}

// Settle gathers changes until none arrives for quiet, or until most has passed since the first
// (a burst that never goes quiet still settles); most <= 0 waits for quiet however long.
func Settle(ctx context.Context, w Watcher, first []string, quiet, most time.Duration) ([]string, error) {
	all := slices.Clone(first)
	start := time.Now()
	for quiet > 0 {
		wait := quiet
		if most > 0 {
			left := most - time.Since(start)
			if left <= 0 {
				break
			}
			wait = min(wait, left)
		}
		qctx, cancel := context.WithTimeout(ctx, wait)
		more, err := w.Wait(qctx)
		cancel()
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			break // quiet for the whole debounce (or the burst ran past most)
		}
		all = append(all, more...)
	}
	slices.Sort(all)
	return slices.Compact(all), nil
}

// Describe names a set of changed paths for a line: the one path, or the first and how many more.
func Describe(ps []string) string {
	switch len(ps) {
	case 0:
		return "nothing"
	case 1:
		return ps[0]
	default:
		return ps[0] + " and " + strconv.Itoa(len(ps)-1) + " more"
	}
}
