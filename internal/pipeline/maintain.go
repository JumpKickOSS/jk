package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/gitsrc"
	"jumpkick.build/jk/internal/gopack/cacheprog"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/ownwrite"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// The cache's retention, as the reference engine runs it: at an idle boundary, a pass the next
// job makes yield. It is due once a day, as soon as the running estimate of the cache passes the
// limit by a quarter, and when the volume holding the home runs low (cachelimit.go). Every user
// of the shared CAS names what it still holds (the action records, the gocacheprog index, the
// laid-down package files, the graph service's marked fragments), and everything else past the
// grace is swept. The windows run first; then the limit takes, while the cache is over it, heavy
// outputs, action records, go command entries, laid-down packages, planning files, git sources,
// graphs and toolchains, in that order, least recently used first in each.
const (
	// PruneEvery is the cadence of the retention pass.
	PruneEvery = 24 * time.Hour
	// packageWindow is how long a laid-down package file may go unused before it goes.
	packageWindow = 30 * 24 * time.Hour
	// gitWindow is how long a git dependency's repository or tree may go unused before it goes;
	// gitGrace how long after a use the limit spares it: a job of another jkd on the home may still
	// read a tree it was handed, and holds nothing to say so.
	gitWindow = 30 * 24 * time.Hour
	gitGrace  = 24*time.Hour + gitsrc.UseStampEvery
	// toolchainWindow is how long a toolchain jk installed may go unused before it goes.
	toolchainWindow = 60 * 24 * time.Hour
	lastPrunedFile  = ".last-pruned"
)

// Tier names, in the limit's order: what each costs to lose, per byte, rises down the list.
const (
	TierHeavy      = "heavy"
	TierActions    = "actions"
	TierGo         = "go"
	TierPackages   = "packages"
	TierImages     = "images"
	TierPlan       = "plan"
	TierGit        = "git"
	TierGraph      = "graph"
	TierToolchains = "toolchains"
)

// maintenance serialises retention passes and keeps the running estimate's base.
type maintenance struct {
	mu sync.Mutex
	// users are the cache's users outside the store (AddCacheUser).
	users []CacheUser
	// est guards the fields below, apart from mu: a job never waits on a pass to read or add to
	// them.
	est sync.Mutex
	// written is p.store.Written() when the last pass measured the cache; installed the bytes of
	// toolchains installed since.
	written   int64
	installed int64
	// lowEpisode is what this daemon knows of the low-space episode's record (spaceCheck).
	lowEpisode int
}

// CacheUser is a user of the cache outside the store and its users' tiers (jkd's graph service):
// Expire runs its own windows at the start of every pass; Evict is its tier of the limit, taking
// its least recently used data until need bytes are freed or none is left (nothing used within
// grace). Both return the bytes freed.
type CacheUser struct {
	Name   string
	Expire func(ctx context.Context) int64
	Evict  func(ctx context.Context, need int64, grace time.Duration) (entries int, freed int64)
}

// AddCacheUser adds u to every retention pass.
func (p *Pipeline) AddCacheUser(u CacheUser) {
	p.maint.mu.Lock()
	defer p.maint.mu.Unlock()
	p.maint.users = append(p.maint.users, u)
}

// MaintainReport is what one retention pass did.
type MaintainReport struct {
	Ran     bool   // false: not due yet (and not forced)
	Why     string // passAsked, passDaily, passSize or passLow
	Limit   CacheLimit
	Target  int64 // the limit, or half of it on a low volume
	Actions action.PruneReport
	// What the windows took.
	GoTrimmed  int // gocacheprog index entries unused past their window
	Packages   int // laid-down package directories unused past theirs
	Images     int // base images unused past theirs
	Outputs    int // output trees under <home>/out whose repository is gone (workspace.OrphanOutputDirs)
	Kept       int // plan cache and digest files removed (pruneKept)
	GitSources int // git repositories and trees unused for gitWindow
	Toolchains int // toolchains jk installed, unused for toolchainWindow
	Runs       int // journal runs past their window, in workspaces nobody builds in
	// Tiers is what the limit took, tier by tier in its order.
	Tiers []protocol.CacheTier
	// FreedBytes is everything the pass removed; CacheBytes what the cache holds after it.
	FreedBytes, CacheBytes int64
	// Unmanaged names the stores a link takes out of the home: neither counted nor pruned.
	Unmanaged []string
	// Unmet says why the pass left the cache over its target, "" when it met it.
	Unmet string
	Took  time.Duration
}

// volume reads the volume holding the home.
func (p *Pipeline) volume() (osfile.Space, error) {
	if p.cfg.VolumeSpace != nil {
		return p.cfg.VolumeSpace(p.cfg.Home)
	}
	return osfile.VolumeSpace(p.cfg.Home)
}

// CacheLimit is the limit in force, read now (the settings and the volume).
func (p *Pipeline) CacheLimit() CacheLimit {
	vol, verr := p.volume()
	l, _ := ReadCacheLimit(p.cfg.Home, p.getenv, vol, verr)
	return l
}

func (p *Pipeline) lastPassPath() string { return filepath.Join(p.cfg.Home, "cache", lastPrunedFile) }

// estimate is the running estimate of the cache's size: the last pass's figure and the bytes
// written since (this daemon's store, the go command's helpers, toolchain installs). The
// helpers' record files read are returned for a pass to forget.
func (p *Pipeline) estimate(last lastPass) (int64, []string) {
	goBytes, files := cacheprog.Written(filepath.Join(p.cfg.Home, "cache", "go"))
	p.maint.est.Lock()
	defer p.maint.est.Unlock()
	return last.CacheBytes + (p.store.Written() - p.maint.written) + goBytes + p.maint.installed, files
}

// noteInstalled adds a toolchain jk installed to the running estimate.
func (p *Pipeline) noteInstalled(home string) {
	b, _ := treeSize(home)
	p.maint.est.Lock()
	p.maint.installed += b
	p.maint.est.Unlock()
}

// Maintain runs the cache's retention pass when one is due (passDue), or when force is set. A
// pass cancelled through ctx (a job arrived) leaves the record unwritten, so the next idle
// boundary runs it again; what it deleted was safe to delete.
func (p *Pipeline) Maintain(ctx context.Context, force bool) (MaintainReport, error) {
	p.maint.mu.Lock()
	defer p.maint.mu.Unlock()
	p.scratch.Sweep(ctx, time.Now())
	p.forgetGone(time.Now())
	last := readLastPass(p.lastPassPath())
	vol, verr := p.volume()
	limit, lerr := ReadCacheLimit(p.cfg.Home, p.getenv, vol, verr)
	if lerr != nil {
		p.log.Warn("cache limit", "err", lerr)
	}
	est, _ := p.estimate(last)
	why, target := passDue(passInputs{Now: time.Now(), Last: last, Limit: limit.Bytes, Estimate: est, Space: vol, SpaceErr: verr})
	if force {
		why = passAsked
	}
	if why == "" {
		return MaintainReport{}, nil
	}
	return p.prune(ctx, cachePolicy(), why, limit, target, last)
}

// cachePolicy is the store's retention policy: action.DefaultPolicy, and a graph report kept
// apart from its action (pack.ReportTask) never heavy: a large one (jk's tree: 36 MiB) is what the
// action's next incremental run starts from, and it went 12 hours after its last use.
func cachePolicy() action.Policy {
	pol := action.DefaultPolicy()
	if pol.Heavy != nil {
		pol.Heavy.Light = func(task, _ string) bool { return pack.IsReportTask(task) }
	}
	return pol
}

// maintainWith runs the retention pass now under pol, toward the limit.
func (p *Pipeline) maintainWith(ctx context.Context, pol action.Policy) (MaintainReport, error) {
	p.maint.mu.Lock()
	defer p.maint.mu.Unlock()
	last := readLastPass(p.lastPassPath())
	vol, verr := p.volume()
	limit, _ := ReadCacheLimit(p.cfg.Home, p.getenv, vol, verr)
	target := limit.Bytes
	if lowSpace(vol, verr) {
		target /= 2
	}
	return p.prune(ctx, pol, passAsked, limit, target, last)
}

// The parts of the home the cache is: each counts against the limit (cacheParts), and its
// removals stay inside the home. A link that takes one out of the home is neither counted nor
// pruned.
func (p *Pipeline) inHome(rel string) bool {
	return osfile.Within(p.cfg.Home, filepath.Join(p.cfg.Home, filepath.FromSlash(rel)))
}

// prune is one retention pass toward target; the caller holds p.maint.mu.
func (p *Pipeline) prune(ctx context.Context, pol action.Policy, why string, limit CacheLimit, target int64, last lastPass) (MaintainReport, error) {
	rep := MaintainReport{Ran: true, Why: why, Limit: limit, Target: target}
	start := time.Now()
	home := p.cfg.Home
	p.maint.est.Lock()
	writtenAt, installedAt := p.store.Written(), p.maint.installed
	p.maint.est.Unlock()
	_, goFiles := p.estimate(last)
	managed := map[string]bool{}
	for _, rel := range []string{"cache/cas", "cache/actions", "cache/go", "cache/packages", "cache/images", "cache/plan", "cache/digests", "cache/git", "graph", "toolchains"} {
		if managed[rel] = p.inHome(rel); !managed[rel] {
			rep.Unmanaged = append(rep.Unmanaged, rel)
		}
	}
	var freed int64
	if !pol.DryRun {
		for _, u := range p.maint.users {
			if managed["graph"] && u.Expire != nil {
				freed += u.Expire(ctx)
			}
		}
		// The records of jk's own writes no watch consumed (internal/ownwrite).
		ownwrite.Prune(home, start)
		for _, dir := range []string{"cache/plan", "cache/digests"} {
			if managed[dir] {
				n, b := pruneKept(ctx, filepath.Join(home, filepath.FromSlash(dir)), keptBudget, time.Now())
				rep.Kept += n
				freed += b
			}
		}
		for _, d := range workspace.OrphanOutputDirs(home) {
			if ctx.Err() != nil {
				break
			}
			if err := os.RemoveAll(d); err == nil {
				rep.Outputs++
			}
		}
		if p.journal != nil {
			n, err := p.journal.Prune()
			if rep.Runs = n; err != nil {
				p.log.Warn("pruning the journal", "err", err)
			}
		}
		if managed["cache/git"] {
			n, b := p.evictGit(ctx, math.MaxInt64, gitWindow)
			rep.GitSources += n
			freed += b
		}
		if managed["toolchains"] {
			p.stampHeld()
			if gc, err := p.tools.GC(ctx, toolchain.GCOptions{Unused: toolchainWindow}); err == nil {
				rep.Toolchains = len(gc.Removed)
				freed += gc.Bytes
			}
		}
	}
	// What the cache holds outside the store and its users' entries, after the windows.
	// The store's share is what the target leaves after them, never under a quarter of the target:
	// past that the other tiers go instead (below), and what they cannot free is said.
	outside := p.outsideBytes(managed)
	pol.Target = max(target-outside, target/storeShareDen, 1)
	// The graph service's fragments (its state is under the home: internal/daemoncmd's front
	// StateDir): pinned here, its own to free.
	pol.Live = []func(context.Context, func(cas.Digest)) error{
		func(ctx context.Context, retain func(cas.Digest)) error {
			return graphsvc.MarkedBlobs(ctx, home, retain)
		},
	}
	pol.Holders = nil
	// What the holders listed, for the sweep after a graph's eviction (below): their entries'
	// blobs stay, and nothing is listed, trimmed or counted twice.
	var goHeld, pkgHeld, imgHeld []action.HeldEntry
	if managed["cache/go"] {
		pol.Holders = append(pol.Holders, action.Holder{Name: TierGo, Entries: func(ctx context.Context) ([]action.HeldEntry, error) {
			es, n, err := p.goEntries(ctx, pol.DryRun)
			rep.GoTrimmed += n
			goHeld = es
			return es, err
		}})
	}
	if managed["cache/packages"] {
		pol.Holders = append(pol.Holders, action.Holder{Name: TierPackages, Entries: func(ctx context.Context) ([]action.HeldEntry, error) {
			es, n, b, err := p.packageEntries(ctx, pol.DryRun)
			rep.Packages += n
			freed += b
			pkgHeld = es
			return es, err
		}})
	}
	if managed["cache/images"] {
		pol.Holders = append(pol.Holders, action.Holder{Name: TierImages, Entries: func(ctx context.Context) ([]action.HeldEntry, error) {
			es, n, err := p.imageEntries(ctx, pol.DryRun)
			rep.Images += n
			imgHeld = es
			return es, err
		}})
	}
	if !managed["cache/cas"] || !managed["cache/actions"] {
		rep.Took = time.Since(start)
		return rep, fmt.Errorf("the store or the action cache is a link out of %s: neither is counted nor pruned", home)
	}
	var err error
	rep.Actions, err = p.cache.Prune(ctx, pol)
	if err != nil {
		rep.Took = time.Since(start)
		return rep, err
	}
	freed += rep.Actions.FreedBytes + rep.Actions.SweptBytes
	for _, t := range rep.Actions.Tiers {
		rep.Tiers = append(rep.Tiers, protocol.CacheTier{Name: t.Name, Entries: t.Entries, Bytes: t.Bytes})
	}
	total := rep.Actions.FinalBytes + outside
	if !pol.DryRun {
		for _, tier := range p.outerTiers(managed) {
			if ctx.Err() != nil {
				break
			}
			t := protocol.CacheTier{Name: tier.name}
			if total > target {
				t.Entries, t.Bytes = tier.evict(ctx, total-target)
				total -= t.Bytes
				freed += t.Bytes
			}
			if t.Name == TierGraph && t.Entries > 0 {
				// The graphs that went dropped their marks on fragments only they named: a sweep
				// of the store deletes those no other user (an action record) names. It is a
				// second walk of the store: the graphs' tier comes after the store's by the limit's
				// order, so their marks cannot go before the first. The sweep runs no window and
				// takes nothing for the target; the holders' entries are those the first walk
				// listed; the grace holds as in every pass.
				sweep := pol
				sweep.Target, sweep.Heavy = 0, nil
				sweep.ActionWindow, sweep.MemoWindow, sweep.MemoMaxEntries, sweep.ForeignWindow = 0, 0, 0, 0
				sweep.Holders = []action.Holder{
					{Name: TierGo, Entries: func(context.Context) ([]action.HeldEntry, error) { return goHeld, nil }},
					{Name: TierPackages, Entries: func(context.Context) ([]action.HeldEntry, error) { return pkgHeld, nil }},
					{Name: TierImages, Entries: func(context.Context) ([]action.HeldEntry, error) { return imgHeld, nil }},
				}
				if r, err := p.cache.Prune(ctx, sweep); err == nil {
					b := r.FreedBytes + r.SweptBytes
					t.Bytes += b
					total -= b
					freed += b
				}
			}
			rep.Tiers = append(rep.Tiers, t)
		}
	}
	rep.FreedBytes, rep.CacheBytes = freed, max(total, 0)
	if !pol.DryRun && ctx.Err() == nil && rep.CacheBytes > target {
		rep.Unmet = unmetReason(rep, target, pol.Target, outside)
	}
	rep.Took = time.Since(start)
	if pol.DryRun {
		return rep, nil
	}
	if err := ctx.Err(); err != nil {
		return rep, err
	}
	lp := lastPass{At: time.Now().UTC(), TookMs: rep.Took.Milliseconds(), Why: why, CacheBytes: rep.CacheBytes,
		FreedBytes: rep.FreedBytes, LimitBytes: limit.Bytes, TargetBytes: target, Tiers: rep.Tiers,
		LowAt: last.LowAt, LowFree: last.LowFree, Unmet: rep.Unmet}
	if vol, verr := p.volume(); lowSpace(vol, verr) {
		lp.LowAt, lp.LowFree = lp.At, vol.Free
	}
	if err := writeLastPass(p.lastPassPath(), lp); err != nil {
		return rep, err
	}
	p.maint.est.Lock()
	p.maint.written = writtenAt
	p.maint.installed -= installedAt
	p.maint.est.Unlock()
	cacheprog.ForgetWritten(goFiles)
	return rep, nil
}

// unmetReason says why a pass left the cache over its target: the store kept its share, and
// what the other tiers hold that they could not give up (in use, within the grace, held by a
// running jkd, or a pack's own cache, which is never evicted).
func unmetReason(rep MaintainReport, target, storeTarget, outside int64) string {
	var why []string
	if rep.Actions.FinalBytes > storeTarget {
		why = append(why, fmt.Sprintf("the store holds %s in use or within the grace", humanBytes(rep.Actions.FinalBytes)))
	} else if rep.Actions.FinalBytes >= storeTarget && storeTarget > 1 {
		why = append(why, fmt.Sprintf("the store kept its share, %s", humanBytes(storeTarget)))
	}
	why = append(why, fmt.Sprintf("the rest (graphs, planning files, git sources, toolchains, the packs' own caches) holds %s that is in use, within the grace or held by a running jk",
		humanBytes(max(rep.CacheBytes-rep.Actions.FinalBytes, 0))))
	return fmt.Sprintf("over its target of %s by %s: %s", humanBytes(target), humanBytes(rep.CacheBytes-target), strings.Join(why, "; "))
}

// outerTier is one of the limit's tiers outside the store: evict frees need bytes or more unless
// nothing is left, and returns how many entries went and the bytes.
type outerTier struct {
	name  string
	evict func(ctx context.Context, need int64) (int, int64)
}

// evictGit removes git repositories and trees unused for idle, the least recently used first, until
// need bytes are freed.
func (p *Pipeline) evictGit(ctx context.Context, need int64, idle time.Duration) (n int, freed int64) {
	before := time.Now().Add(-idle)
	store := p.gitStore()
	for _, k := range store.ByUse(ctx) {
		if freed >= need || ctx.Err() != nil || !k.LastUsed.Before(before) {
			break
		}
		if store.Evict(k, before) {
			n++
			freed += k.Bytes
		}
	}
	return n, freed
}

// reclaimableGit is what the limit could take of the git sources now.
func (p *Pipeline) reclaimableGit(ctx context.Context) int64 {
	before := time.Now().Add(-gitGrace)
	var b int64
	for _, k := range p.gitStore().ByUse(ctx) {
		if k.LastUsed.Before(before) {
			b += k.Bytes
		}
	}
	return b
}

// outerTiers are the limit's tiers after the store's, in order: the planning files, the git
// sources, the graphs, the toolchains.
func (p *Pipeline) outerTiers(managed map[string]bool) []outerTier {
	grace := cas.MinAgeForSweep
	tiers := []outerTier{{TierPlan, func(ctx context.Context, need int64) (int, int64) {
		var dirs []string
		for _, d := range []string{"cache/plan", "cache/digests"} {
			if managed[d] {
				dirs = append(dirs, filepath.Join(p.cfg.Home, filepath.FromSlash(d)))
			}
		}
		return evictKept(ctx, dirs, need, time.Now(), grace)
	}}}
	tiers = append(tiers, outerTier{TierGit, func(ctx context.Context, need int64) (int, int64) {
		if !managed["cache/git"] {
			return 0, 0
		}
		return p.evictGit(ctx, need, gitGrace)
	}})
	tiers = append(tiers, outerTier{TierGraph, func(ctx context.Context, need int64) (int, int64) {
		var n int
		var freed int64
		for _, u := range p.maint.users {
			if managed["graph"] && u.Evict != nil && freed < need {
				k, b := u.Evict(ctx, need-freed, grace)
				n, freed = n+k, freed+b
			}
		}
		return n, freed
	}})
	tiers = append(tiers, outerTier{TierToolchains, func(ctx context.Context, need int64) (int, int64) {
		if !managed["toolchains"] {
			return 0, 0
		}
		var n int
		var freed int64
		now := time.Now()
		for _, m := range p.tools.ByUse(ctx) {
			if freed >= need || ctx.Err() != nil {
				break
			}
			// Never one used within the grace: its use stamp is written at most once in
			// UseStampEvery, so a stamp that old may stand for a use a moment ago (a shell's
			// activation, which holds nothing). Such a toolchain is never taken for size; what it
			// keeps over the limit the pass says (Unmet). One a running jkd holds (this one's jobs
			// and pack hosts among them: useToolchain) Evict refuses.
			if now.Sub(m.LastUsed) < toolchain.UseStampEvery+grace {
				continue
			}
			if p.tools.Evict(m) {
				p.log.Info("toolchain removed for the cache limit", "toolchain", m.Token(), "bytes", m.Bytes)
				n++
				freed += m.Bytes
			}
		}
		return n, freed
	}})
	return tiers
}

// The hold invariant: no path hands a store toolchain's home on (to a job, a binding's caller, a
// pack host) before useToolchain has returned nil for it in this daemon. A resolved home is
// recorded (p.homes, p.bindings) under p.mu; the hold is taken after p.mu is let go, since it may
// wait for another jk's removal (toolchain.Hold, up to two seconds); and every path that returns
// a home, a recorded one included, goes through handOut first. A reader that finds a home another
// goroutine recorded and is still holding waits on holdMu for that hold's answer, so it never
// returns the home before the hold is known good.

// handOut holds the install at home (useToolchain) before a caller hands the home on. When the
// install is gone (another jk removed it after it was resolved), every memo of the home is
// dropped, so the toolchain is resolved anew and installed again by the normal path, and the
// error says so.
func (p *Pipeline) handOut(home string) error {
	err := p.useToolchain(home)
	if err == nil {
		return nil
	}
	p.forgetHome(home)
	return fmt.Errorf("the toolchain at %s was removed from jk's store after it was chosen (another jk's cache pass); it is chosen again at the next use: %w", home, err)
}

// useToolchain holds the store install at home for this daemon's life (none for a discovered
// toolchain): its use is stamped (at most once a day) and a shared lock on its hold file keeps
// every jkd on this home, this one included, from removing it while this one runs. The first
// call for an install pays the stamp and the lock; the next pay a map lookup. It fails, holding
// nothing, only when the install is gone (toolchain.ErrInstallGone). A hold another jk's removal
// keeps from being taken in time (toolchain.ErrHoldBusy) is not remembered: the install was there,
// and the next use tries again.
func (p *Pipeline) useToolchain(home string) error {
	if home == "" || p.tools == nil {
		return nil
	}
	home = filepath.Clean(home)
	p.holdMu.Lock()
	defer p.holdMu.Unlock()
	if _, seen := p.holds[home]; seen {
		return nil
	}
	if p.holds == nil {
		p.holds = map[string]func(){}
	}
	inst, err := p.tools.InstallAt(home)
	if errors.Is(err, toolchain.ErrNotManaged) {
		p.holds[home] = func() {} // discovered: not jk's to remove
		return nil
	}
	if err != nil {
		return err
	}
	root := filepath.Clean(inst.Root)
	if _, held := p.holds[root]; held && root != home {
		p.holds[home] = func() {} // held through another home of the same install
		return nil
	}
	release, err := p.tools.Hold(inst)
	if errors.Is(err, toolchain.ErrInstallGone) {
		return err
	}
	if err != nil {
		p.log.Info("toolchain not held; held at its next use", "home", home, "err", err)
		return nil
	}
	p.holds[home] = release
	if root != home {
		p.holds[root] = func() {}
	}
	return nil
}

// letGo releases this daemon's hold on the install rooted at root (an uninstall asked of it).
func (p *Pipeline) letGo(root string) {
	root = filepath.Clean(root)
	p.holdMu.Lock()
	defer p.holdMu.Unlock()
	for h, release := range p.holds {
		if osfile.Holds(root, h) {
			release()
			delete(p.holds, h)
		}
	}
}

// stampHeld records a use of every install this daemon holds (at most once a day each): a daemon
// that runs for weeks keeps them as recently used as its jobs made them, and they are not aged
// out the moment it lets go.
func (p *Pipeline) stampHeld() {
	p.holdMu.Lock()
	homes := slices.Collect(maps.Keys(p.holds))
	p.holdMu.Unlock()
	toolchain.TouchHomes(p.tools.Root(), homes, time.Now())
}

// releaseToolchains lets go of every hold, at the pipeline's close, stamping their use first.
func (p *Pipeline) releaseToolchains() {
	if p.tools != nil {
		p.stampHeld()
	}
	p.holdMu.Lock()
	defer p.holdMu.Unlock()
	for _, release := range p.holds {
		release()
	}
	p.holds = nil
}

// outsideBytes is what the cache holds outside the store and its holders' entries: the graphs'
// state, the planning files, the toolchains, and the cache's other parts.
func (p *Pipeline) outsideBytes(managed map[string]bool) int64 {
	var n int64
	for _, part := range cacheParts(p.cfg.Home) {
		switch part {
		case "cache/cas", "cache/actions", "cache/go", "cache/packages", "cache/images":
			continue // the store's pass measures these
		}
		if !managed[part] && !p.inHome(part) {
			continue
		}
		b, _ := treeSize(filepath.Join(p.cfg.Home, filepath.FromSlash(part)))
		n += b
	}
	return n
}

// cacheParts are the parts of the home that are cache, as they are on disk now: every directory
// under cache/ (the stores, the packs' own caches), the graphs, the toolchains and the records of
// jk's own writes. The installed jk (bin, versions), the installed packs, the journal (history,
// with its own retention), credentials, configuration and the daemon's state are not.
func cacheParts(home string) []string {
	var out []string
	if ents, err := os.ReadDir(filepath.Join(home, "cache")); err == nil {
		for _, e := range ents {
			if e.IsDir() || e.Type()&fs.ModeSymlink != 0 {
				out = append(out, "cache/"+e.Name())
			}
		}
	}
	for _, name := range []string{"graph", "toolchains", ownwrite.Dir} {
		if _, err := os.Lstat(filepath.Join(home, name)); err == nil {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// keptBudget bounds each directory of files kept across daemons (the plan cache's, the digest
// memo's): past it the least recently written go. A workspace's file is about its answers' size
// (jk's own tree: a few MiB) and is rewritten whenever its entries change.
const keptBudget = 256 << 20

// pruneKept removes from dir (<home>/cache/plan or <home>/cache/digests) the files not written
// for packageWindow (a workspace not built for a month), then the least recently written ones
// past budget, and a write's temporary file left for an hour (a daemon killed while it wrote).
// A file of a workspace still served is written again from memory at its next change.
func pruneKept(ctx context.Context, dir string, budget int64, now time.Time) (removed int, freed int64) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	var live []kept
	var total int64
	for _, e := range ents {
		if ctx.Err() != nil {
			return removed, freed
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
				freed += fi.Size()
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
			freed += k.size
		}
	}
	return removed, freed
}

type kept struct {
	path string
	size int64
	at   time.Time
}

// evictKept is the limit's planning-files tier: the least recently written files of dirs, none
// written within grace, until need bytes are freed.
func evictKept(ctx context.Context, dirs []string, need int64, now time.Time, grace time.Duration) (n int, freed int64) {
	var all []kept
	for _, dir := range dirs {
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			fi, err := e.Info()
			if err != nil || !fi.Mode().IsRegular() || now.Sub(fi.ModTime()) < grace {
				continue
			}
			all = append(all, kept{filepath.Join(dir, e.Name()), fi.Size(), fi.ModTime()})
		}
	}
	slices.SortFunc(all, func(a, b kept) int { return a.at.Compare(b.at) })
	for _, k := range all {
		if freed >= need || ctx.Err() != nil {
			break
		}
		if os.Remove(k.path) == nil {
			n++
			freed += k.size
		}
	}
	return n, freed
}

// goEntries trims the gocacheprog index to its window and lists the entries it kept, for the
// limit's go tier; it returns how many the window took.
func (p *Pipeline) goEntries(ctx context.Context, dryRun bool) ([]action.HeldEntry, int, error) {
	dir := filepath.Join(p.cfg.Home, "cache", "go", "index")
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil, 0, nil
	}
	ix, err := cacheprog.OpenIndex(dir)
	if err != nil {
		return nil, 0, err
	}
	var es []action.HeldEntry
	trim := ix.Trim
	if dryRun {
		trim = func(ctx context.Context, w time.Duration, now time.Time, keep func(cacheprog.Kept)) (int, error) {
			return 0, ix.List(ctx, w, now, keep)
		}
	}
	n, err := trim(ctx, cacheprog.TrimWindow, time.Now(), func(k cacheprog.Kept) {
		es = append(es, action.HeldEntry{Used: k.Used, Bytes: k.Bytes, Blobs: []cas.Digest{k.Output}, Evict: func() bool {
			// Used since the listing (a hit marks it): it stays.
			if fi, err := os.Lstat(k.Path); err != nil || fi.ModTime().After(k.Used) {
				return errors.Is(err, fs.ErrNotExist)
			}
			err := os.Remove(k.Path)
			return err == nil || errors.Is(err, fs.ErrNotExist)
		}})
	})
	return es, n, err
}

// packageEntries walks <home>/cache/packages/<2>/<digest>/: a directory used within
// packageWindow is an entry holding its digest's blob, for the limit's packages tier; an older
// one goes now. It returns the entries, how many the window took and their bytes.
func (p *Pipeline) packageEntries(ctx context.Context, dryRun bool) (es []action.HeldEntry, removed int, freed int64, err error) {
	root := filepath.Join(p.cfg.Home, "cache", "packages")
	shards, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, 0, nil
	}
	if err != nil {
		return nil, 0, 0, err
	}
	now := time.Now()
	for _, sh := range shards {
		if err := ctx.Err(); err != nil {
			return es, removed, freed, err
		}
		if !sh.IsDir() || len(sh.Name()) != 2 {
			continue // a link, a staging file, .digests, .part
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
			own := p.packageOwnBytes(dir, d)
			if now.Sub(fi.ModTime()) < packageWindow {
				used := fi.ModTime()
				es = append(es, action.HeldEntry{Used: used, Bytes: own, Blobs: []cas.Digest{d}, Evict: func() bool {
					if fi, err := os.Lstat(dir); err != nil || fi.ModTime().After(used) {
						return errors.Is(err, fs.ErrNotExist)
					}
					if p.packageInUse(dir) {
						return false // a job of this daemon checked a file of it within the grace
					}
					return p.removePackage(dir)
				}})
				continue
			}
			if dryRun {
				continue
			}
			if p.removePackage(dir) {
				removed++
				freed += own
			}
		}
	}
	return es, removed, freed, nil
}

// removePackage removes a laid-down package directory and forgets its files' checks.
func (p *Pipeline) removePackage(dir string) bool {
	p.forgetPackages(dir)
	return os.RemoveAll(dir) == nil
}

// packageOwnBytes is the bytes of the files in a package directory that are not the blob itself:
// a hard link to the blob is the blob's bytes (counted once, in the store); a copy or a clone
// counts its own.
func (p *Pipeline) packageOwnBytes(dir string, d cas.Digest) int64 {
	blob, berr := os.Lstat(p.store.Path(d))
	var n int64
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		fi, err := e.Info()
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if berr == nil && os.SameFile(fi, blob) {
			continue
		}
		n += fi.Size()
	}
	return n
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
// clock packageEntries reads.
func (p *Pipeline) packageUsed(path string) {
	now := time.Now()
	_ = os.Chtimes(filepath.Dir(path), now, now)
	p.pkgChecked.Store(path, now)
}

// packageInUse reports whether a job of this daemon checked a file of a package directory within
// the grace: its mark on disk is written only every cacheprog.UseResolution.
func (p *Pipeline) packageInUse(dir string) bool {
	in := false
	p.pkgChecked.Range(func(k, v any) bool {
		if filepath.Dir(k.(string)) == dir && time.Since(v.(time.Time)) < cas.MinAgeForSweep {
			in = true
		}
		return !in
	})
	return in
}

func (p *Pipeline) forgetPackages(dir string) {
	p.pkgChecked.Range(func(k, _ any) bool {
		if filepath.Dir(k.(string)) == dir {
			p.pkgChecked.Delete(k)
		}
		return true
	})
}

// spaceCheck reads the volume at a job's start (one statfs) and returns the warning the job
// carries once per episode of a low volume, kept on disk (<home>/cache/.disk-low) so that a
// daemon starting inside the episode does not give it again; free space falling a further
// lowFurther under the last warning gives it again. It is a warning, not a notice: the person
// must act, since jk can only take its own cache down to half its limit.
func (p *Pipeline) spaceCheck() *protocol.Diagnostic {
	vol, err := p.volume()
	low := lowSpace(vol, err)
	p.maint.est.Lock()
	defer p.maint.est.Unlock()
	path := p.lowEpisodePath()
	if !low {
		if p.maint.lowEpisode != episodeNone {
			// The episode ended: its record goes, and the next low volume is a new one.
			_ = os.Remove(path)
			p.maint.lowEpisode = episodeNone
		}
		return nil
	}
	ep, have := readLowEpisode(path)
	if have && vol.Free >= ep.WarnedFree-lowFurther {
		p.maint.lowEpisode = episodeOn
		return nil
	}
	if !have {
		ep.Since = time.Now().UTC()
	}
	ep.WarnedFree = vol.Free
	if werr := writeLowEpisode(path, ep); werr != nil {
		p.log.Warn("low-space episode not kept", "err", werr)
	}
	p.maint.lowEpisode = episodeOn
	limit, _ := ReadCacheLimit(p.cfg.Home, p.getenv, vol, err)
	msg := fmt.Sprintf("the disk holding %s has %s free (low: under %s); jk keeps its cache under half its limit, %s, until there is room again. Free space on that disk",
		p.cfg.Home, humanBytes(vol.Free), humanBytes(LowSpaceLine(vol.Total)), humanBytes(limit.Bytes/2))
	if last := readLastPass(p.lastPassPath()); last.Why == passLow && time.Since(last.At) < lowQuiet {
		msg += fmt.Sprintf("; its last pass freed %s, %s ago", humanBytes(last.FreedBytes), time.Since(last.At).Round(time.Minute))
	}
	return &protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: CodeDiskLow, Message: msg}
}

func (p *Pipeline) lowEpisodePath() string { return filepath.Join(p.cfg.Home, "cache", ".disk-low") }

// What a daemon knows of the low-space episode's record: unknown until its first check (it may
// have been left by another daemon), then whether one is on.
const (
	episodeUnknown = iota
	episodeNone
	episodeOn
)

// CodeDiskLow is the warning a job carries when the volume holding the home is low.
const CodeDiskLow = "core:disk-low"

// installToolchain is toolchain.Service.Install for a job: refused when the download and its
// unpacked tree would leave the volume holding the home low, and counted into the running
// estimate when it installs.
func (p *Pipeline) installToolchain(ctx context.Context, kind string, e toolchain.Entry, opts toolchain.InstallOptions) (toolchain.Installed, error) {
	if err := p.roomFor(e.SizeBytes, kind+" "+e.Version); err != nil {
		return toolchain.Installed{}, err
	}
	opts.Mirror = p.mirror(ctx, kind)
	inst, err := p.tools.Install(ctx, kind, e, opts)
	if err == nil {
		p.noteInstalled(inst.Root)
	}
	return inst, err
}

// installRoom is how much room an install of an archive of size bytes takes: the archive, the
// tree it unpacks to, and a margin.
func installRoom(size int64) int64 { return 4*size + installMargin }

// installMargin is the room a download leaves beside itself.
const installMargin = 256 << 20

// roomFor refuses a download of size bytes (unknown: 0, never refused) that would not fit on the
// volume holding the home. One that fits proceeds, a low volume or not: the low-space warning
// already asks the person for room, and failing the build would not make any.
func (p *Pipeline) roomFor(size int64, what string) error {
	if size <= 0 {
		return nil
	}
	vol, err := p.volume()
	if err != nil || vol.Total <= 0 {
		return nil
	}
	if need := installRoom(size); vol.Free < need {
		return fmt.Errorf("not downloading %s: it needs about %s with its unpacked tree, and the disk holding %s has %s free. Free space on that disk (jk cache clean takes jk's own cache to its limit)",
			what, humanBytes(need), p.cfg.Home, humanBytes(vol.Free))
	}
	return nil
}
