// Package fswatch reports changes under a directory tree by polling file stamps (size and
// modification time): no file-event dependency, the same on every OS and on network volumes. It
// skips output trees, version control, dot directories, writers' staging temps (cas.IsStaging) and
// editors' backup files; a file jk wrote itself (the lock, the agent wiring) is no change when the
// poller's Own says so, while a person's edit of the same file is. jk watch (in the client) and jk dev (in jkd) share it.
package fswatch

import (
	"context"
	"errors"
	"io/fs"
	"os"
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

// OutputDirs are the names of the directories tools write their outputs to. One is skipped only
// directly under the watched root or a project's directory (Poller.projects): the same name deeper is
// a source directory (a package named build).
var OutputDirs = []string{"target", "build", "out", "dist"}

// toolDirs are directories never watched wherever they are; a dot directory is not either.
var toolDirs = []string{"node_modules"}

// Watcher reports changes under a root.
type Watcher interface {
	// Wait blocks until something changed (the changed paths, slash-separated and relative to
	// the root), or ctx ends. A change it found as ctx ended is returned, never dropped.
	Wait(ctx context.Context) ([]string, error)
	// Changed is what changed since the last answer of either, looked for now; empty when nothing
	// did.
	Changed() ([]string, error)
}

// Poller compares file stamps every interval. One goroutine uses it at a time.
type Poller struct {
	root string
	// Interval is the fixed poll period; zero adapts it to the scan's cost (MinInterval to
	// MaxInterval, about 50 times the last scan).
	Interval time.Duration
	// projects are the names (patterns of one segment) of the files that mark a project's directory.
	projects []string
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

// NewPoller watches root from now on (the files there now are the baseline). projects are the file
// names, or patterns of them, that mark a project's directory (protocol.ProjectInfo.ProjectFiles).
func NewPoller(root string, interval time.Duration, projects ...string) *Poller {
	w := &Poller{root: root, Interval: interval, projects: projects}
	w.last = w.scan()
	return w
}

// skipped reports whether a walked entry is never watched; rel is slash-separated.
func (w *Poller) skipped(p, rel string, d fs.DirEntry) bool {
	name := d.Name()
	if d.IsDir() {
		return rel != "." && (strings.HasPrefix(name, ".") || slices.Contains(toolDirs, name) ||
			slices.Contains(OutputDirs, name) && (name == rel || w.isProject(filepath.Dir(p))))
	}
	return cas.IsStaging(name) || strings.HasSuffix(name, "~") || strings.HasSuffix(name, ".swp") ||
		strings.HasPrefix(name, ".#") || (strings.HasPrefix(name, "#") && strings.HasSuffix(name, "#"))
}

// isProject reports whether dir holds a file that marks a project.
func (w *Poller) isProject(dir string) bool {
	for _, n := range w.projects {
		if strings.ContainsAny(n, `*?[`) {
			es, _ := os.ReadDir(dir)
			if slices.ContainsFunc(es, func(e fs.DirEntry) bool { ok, _ := filepath.Match(n, e.Name()); return ok }) {
				return true
			}
		} else if _, err := os.Lstat(filepath.Join(dir, n)); err == nil {
			return true
		}
	}
	return false
}

func (w *Poller) scan() map[string]stamp {
	t0 := time.Now()
	out := map[string]stamp{}
	// What cannot be read for a moment is as it was, not deleted.
	keep := func(rel string) {
		for p, s := range w.last {
			if rel == "." || p == rel || strings.HasPrefix(p, rel+"/") {
				if _, ok := out[p]; !ok {
					out[p] = s
				}
			}
		}
	}
	_ = filepath.WalkDir(w.root, func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(w.root, p)
		rel = filepath.ToSlash(rel)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				keep(rel)
			}
			return nil
		}
		if w.skipped(p, rel, d) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				out[rel] = stamp{fi.Size(), fi.ModTime().UnixNano()}
			} else if !errors.Is(err, fs.ErrNotExist) {
				keep(rel)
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
		if changed, err := w.Changed(); err != nil || len(changed) > 0 {
			return changed, err
		}
	}
}

// Changed implements Watcher.
func (w *Poller) Changed() ([]string, error) {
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
	slices.Sort(changed)
	return changed, nil
}

// Settle gathers changes until a look after quiet finds none, or until most has passed since the
// first (a burst that never goes quiet still settles); most <= 0 waits for quiet however long.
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
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
		more, err := w.Changed()
		if err != nil {
			return nil, err
		}
		if len(more) == 0 {
			break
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
