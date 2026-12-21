package pipeline

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/ci"
	"jumpkick.build/jk/internal/gopack/cacheprog"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/ownwrite"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/workspace"
)

// The cache's retention, as the reference engine runs it: at an idle boundary, on a cadence, a
// pass the next job makes yield. Every user of the shared CAS names what it still holds (the
// action records, the gocacheprog index, the laid-down package files, the graph service's marked
// fragments, which it sweeps itself), and everything else past the grace is swept.
const (
	// PruneEvery is the cadence of the retention pass.
	PruneEvery = 24 * time.Hour
	// packageWindow is how long a laid-down package file may go unused before it goes.
	packageWindow = 30 * 24 * time.Hour
	// defaultCacheBudget bounds the action records and the blobs they hold (8 GiB under CI),
	// unless JK_MAX_CACHE_SIZE_GB says otherwise, as the reference engine's [cache] default.
	defaultCacheBudget   = 4 << 30
	defaultCICacheBudget = 8 << 30
	lastPrunedFile       = ".last-pruned"
)

// maintenance serialises retention passes.
type maintenance struct {
	mu sync.Mutex
	// also run first in every pass (OnRetention).
	also []func(context.Context)
}

// OnRetention adds f to every retention pass, run first: jkd's graph service expires the graphs
// of workspaces no longer graph-active and sweeps what only they named.
func (p *Pipeline) OnRetention(f func(context.Context)) {
	p.maint.mu.Lock()
	defer p.maint.mu.Unlock()
	p.maint.also = append(p.maint.also, f)
}

// MaintainReport is what one retention pass did.
type MaintainReport struct {
	Ran        bool // false: not due yet (and not forced)
	Actions    action.PruneReport
	GoTrimmed  int // gocacheprog index entries unused past their window
	Packages   int // laid-down package directories unused past theirs
	Outputs    int // output trees under <home>/out whose repository is gone (workspace.OrphanOutputDirs)
	Kept       int // plan cache and digest files removed (pruneKept)
	Took       time.Duration
	BudgetByte int64
}

// CacheBudget is the action cache's byte budget from the environment: JK_MAX_CACHE_SIZE_GB
// (fractions allowed), else 8 GiB on a real CI (ci.Hosted: a larger cache is doing more, so CI set
// by hand, a coding agent's verification build, keeps a laptop's budget), else 4 GiB.
func CacheBudget(getenv func(string) string) int64 {
	if v := strings.TrimSpace(getenv("JK_MAX_CACHE_SIZE_GB")); v != "" {
		if gb, err := strconv.ParseFloat(v, 64); err == nil && gb > 0 {
			return int64(gb * (1 << 30))
		}
	}
	if _, on := ci.Hosted(getenv); on {
		return defaultCICacheBudget
	}
	return defaultCacheBudget
}

// Maintain runs the cache's retention pass when PruneEvery has passed since the last one that
// finished, or when force is set. A pass cancelled through ctx (a job arrived) leaves the cadence
// unmarked, so the next idle boundary runs it again; what it deleted was safe to delete.
func (p *Pipeline) Maintain(ctx context.Context, force bool) (MaintainReport, error) {
	p.maint.mu.Lock()
	defer p.maint.mu.Unlock()
	stamp := filepath.Join(p.cfg.Home, "cache", lastPrunedFile)
	if fi, err := os.Stat(stamp); !force && err == nil && time.Since(fi.ModTime()) < PruneEvery {
		return MaintainReport{}, nil
	}
	return p.prune(ctx, cachePolicy(p.getenv), stamp)
}

// cachePolicy is the cache's retention policy: action.DefaultPolicy with the budget the
// environment sets, and a graph report kept apart from its action (pack.ReportTask) never heavy:
// a large one (jk's tree: 36 MiB) is what the action's next incremental run starts from, and it
// went 12 hours after its last use.
func cachePolicy(getenv func(string) string) action.Policy {
	pol := action.DefaultPolicy()
	pol.ActionBudget = CacheBudget(getenv)
	if pol.Heavy != nil {
		pol.Heavy.Light = func(task, _ string) bool { return pack.IsReportTask(task) }
	}
	return pol
}

// maintainWith runs the retention pass now under pol (its Live sets are the pipeline's).
func (p *Pipeline) maintainWith(ctx context.Context, pol action.Policy) (MaintainReport, error) {
	p.maint.mu.Lock()
	defer p.maint.mu.Unlock()
	return p.prune(ctx, pol, filepath.Join(p.cfg.Home, "cache", lastPrunedFile))
}

// prune is one retention pass; the caller holds p.maint.mu.
func (p *Pipeline) prune(ctx context.Context, pol action.Policy, stamp string) (MaintainReport, error) {
	var rep MaintainReport
	start := time.Now()
	rep.Ran = true
	rep.BudgetByte = pol.ActionBudget
	if !pol.DryRun {
		for _, f := range p.maint.also {
			f(ctx)
		}
		// The records of jk's own writes no watch consumed (internal/ownwrite).
		ownwrite.Prune(p.cfg.Home, start)
	}
	pol.Live = []func(context.Context, func(cas.Digest)) error{
		func(ctx context.Context, retain func(cas.Digest)) error {
			ix, err := cacheprog.OpenIndex(filepath.Join(p.cfg.Home, "cache", "go", "index"))
			if err != nil {
				return err
			}
			rep.GoTrimmed, err = ix.Trim(ctx, cacheprog.TrimWindow, time.Now(), retain)
			return err
		},
		func(ctx context.Context, retain func(cas.Digest)) error {
			var err error
			rep.Packages, err = p.packagesLive(ctx, retain)
			return err
		},
		// The graph service's fragments (its state is under the home: internal/daemoncmd's front StateDir).
		func(ctx context.Context, retain func(cas.Digest)) error {
			return graphsvc.MarkedBlobs(ctx, p.cfg.Home, retain)
		},
	}
	if !pol.DryRun {
		rep.Kept = pruneKept(ctx, filepath.Join(p.cfg.Home, "cache", "plan"), keptBudget, time.Now())
		rep.Kept += pruneKept(ctx, filepath.Join(p.cfg.Home, "cache", "digests"), keptBudget, time.Now())
		for _, d := range workspace.OrphanOutputDirs(p.cfg.Home) {
			if ctx.Err() != nil {
				break
			}
			if err := os.RemoveAll(d); err == nil {
				rep.Outputs++
			}
		}
	}
	var err error
	rep.Actions, err = p.cache.Prune(ctx, pol)
	rep.Took = time.Since(start)
	if err != nil {
		return rep, err
	}
	if err := os.MkdirAll(filepath.Dir(stamp), 0o700); err != nil {
		return rep, err
	}
	return rep, os.WriteFile(stamp, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600)
}

// keptBudget bounds each directory of files kept across daemons (the plan cache's, the digest
// memo's): past it the least recently written go. A workspace's file is about its answers' size
// (jk's own tree: a few MiB) and is rewritten whenever its entries change.
const keptBudget = 256 << 20

// pruneKept removes from dir (<home>/cache/plan or <home>/cache/digests) the files not written
// for packageWindow (a workspace not built for a month), then the least recently written ones
// past budget, and a write's temporary file left for an hour (a daemon killed while it wrote).
// A file of a workspace still served is written again from memory at its next change.
func pruneKept(ctx context.Context, dir string, budget int64, now time.Time) (removed int) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	type kept struct {
		path string
		size int64
		at   time.Time
	}
	var live []kept
	var total int64
	for _, e := range ents {
		if ctx.Err() != nil {
			return removed
		}
		fi, err := e.Info()
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		p := filepath.Join(dir, e.Name())
		age := now.Sub(fi.ModTime())
		if age > packageWindow || (strings.Contains(e.Name(), ".tmp") && age > time.Hour) {
			if os.Remove(p) == nil {
				removed++
			}
			continue
		}
		live = append(live, kept{p, fi.Size(), fi.ModTime()})
		total += fi.Size()
	}
	slices.SortFunc(live, func(a, b kept) int { return a.at.Compare(b.at) })
	for _, k := range live {
		if total <= budget {
			break
		}
		if os.Remove(k.path) == nil {
			removed++
			total -= k.size
		}
	}
	return removed
}

// packagesLive walks <home>/cache/packages/<2>/<digest>/: a directory used within packageWindow
// holds its digest's blob; an older one goes.
func (p *Pipeline) packagesLive(ctx context.Context, retain func(cas.Digest)) (removed int, err error) {
	root := filepath.Join(p.cfg.Home, "cache", "packages")
	shards, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	now := time.Now()
	for _, sh := range shards {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		dirs, err := os.ReadDir(filepath.Join(root, sh.Name()))
		if err != nil {
			continue
		}
		for _, de := range dirs {
			d, perr := cas.ParseDigest(de.Name())
			dir := filepath.Join(root, sh.Name(), de.Name())
			fi, ierr := de.Info()
			if perr != nil || ierr != nil || !de.IsDir() {
				continue
			}
			if now.Sub(fi.ModTime()) < packageWindow {
				retain(d)
				continue
			}
			p.forgetPackages(dir)
			if os.RemoveAll(dir) == nil {
				removed++
			}
		}
	}
	return removed, nil
}

// packageChecked reports whether a laid-down package file was verified in this run, marking it
// used again when its mark has gone stale.
func (p *Pipeline) packageChecked(path string) bool {
	v, ok := p.pkgChecked.Load(path)
	if !ok {
		return false
	}
	if time.Since(v.(time.Time)) > cacheprog.UseResolution {
		p.packageUsed(path)
	}
	return true
}

// packageUsed records a laid-down package file as verified and marks its directory used: the
// clock packagesLive reads.
func (p *Pipeline) packageUsed(path string) {
	now := time.Now()
	_ = os.Chtimes(filepath.Dir(path), now, now)
	p.pkgChecked.Store(path, now)
}

func (p *Pipeline) forgetPackages(dir string) {
	p.pkgChecked.Range(func(k, _ any) bool {
		if filepath.Dir(k.(string)) == dir {
			p.pkgChecked.Delete(k)
		}
		return true
	})
}
