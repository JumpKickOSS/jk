package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// The housekeeping around a build (daemon.OpsService): clean a workspace's outputs, measure and
// prune jkd's state, and the toolchains/* family (ops_toolchains.go); why steps ran
// (explain.go) and what a change reaches (affected.go).

// outputDir is the workspace's output tree, as the pack manager lays it out: <root>/target, or
// a directory under jkd's home for a root with no jk.toml (workspace.OutputDir).
func (p *Pipeline) outputDir(root string) string { return workspace.OutputDir(p.cfg.Home, root) }

// outputLinksInto is the user's own say on links in the way of outputs: [build] output-links-into
// in <home>/config.toml, and JK_OUTPUT_LINKS_INTO (a path list) in jkd's environment. A link
// between a workspace root and an output that resolves inside one of these directories is
// accepted (an output tree kept on a fast disk on purpose); every other link is refused
// (pack.JudgeOutputPath). Never read from a project: a repository cannot name where its build
// writes outside it.
func (p *Pipeline) outputLinksInto() []string { return ReadOutputLinksInto(p.cfg.Home, p.getenv) }

// ReadOutputLinksInto reads [Pipeline.outputLinksInto]'s settings; relative entries are dropped.
func ReadOutputLinksInto(home string, getenv func(string) string) []string {
	var file struct {
		Build struct {
			OutputLinksInto []string `toml:"output-links-into"`
		} `toml:"build"`
	}
	var dirs []string
	if b, err := os.ReadFile(filepath.Join(home, "config.toml")); err == nil && toml.Unmarshal(b, &file) == nil {
		dirs = append(dirs, file.Build.OutputLinksInto...)
	}
	if getenv != nil {
		dirs = append(dirs, filepath.SplitList(getenv("JK_OUTPUT_LINKS_INTO"))...)
	}
	return slices.DeleteFunc(dirs, func(d string) bool { return !filepath.IsAbs(d) })
}

// Clean removes the workspace's output tree, or the members' parts of it: <root>/target/<member>
// and the persistent state of the members' actions. It never touches the caches, so the next
// build restores from them what is still current. It is refused while a job holds the workspace
// (jobs on one workspace share its output tree).
func (p *Pipeline) Clean(ctx context.Context, in protocol.CleanParams) (protocol.CleanResult, error) {
	e, loc, err := p.workspace(in.Dir)
	if err != nil {
		return protocol.CleanResult{}, err
	}
	if !e.run.TryLock() {
		return protocol.CleanResult{}, rpc.Errorf(rpc.CodeInvalidRequest, "a job is running on %s: wait for it, or `jk cancel` it, then clean", loc.Root)
	}
	defer e.run.Unlock()
	out := p.outputDir(loc.Root)
	res := protocol.CleanResult{Root: loc.Root}
	var targets []string
	members := in.Members
	if len(members) == 1 && members[0] == "." {
		members = nil
	}
	if len(members) == 0 {
		targets = []string{out}
	} else {
		e.mu.Lock()
		w := e.w
		e.mu.Unlock()
		var ids []string
		for _, m := range members {
			sel, err := w.Select(m)
			if err != nil {
				return res, rpc.Errorf(rpc.CodeInvalidParams, "%v", err)
			}
			ids = append(ids, sel...)
		}
		slices.Sort(ids)
		for _, id := range slices.Compact(ids) {
			if id == "." {
				targets = []string{out}
				break
			}
			targets = append(targets, filepath.Join(out, filepath.FromSlash(id)))
			targets = append(targets, stateDirsOf(filepath.Join(out, ".state"), id)...)
		}
	}
	for _, t := range targets {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if !within(out, t) {
			continue // a member id cannot name a path outside the tree, but check
		}
		// A repository can commit `target` (or a directory inside it) as a link: following it,
		// `clean -m docs` removed <wherever it points>/docs. A link at t itself is safe (RemoveAll
		// takes the link alone); one on the way to it is refused, as a build refuses it.
		if err := pack.JudgeOutputPath("clean", t, false, p.outputLinksInto(), loc.Root, out); err != nil {
			return res, rpc.Errorf(rpc.CodeInvalidRequest, "%v", err)
		}
		bytes, files := treeSize(t)
		if files == 0 && bytes == 0 {
			if _, err := os.Lstat(t); err != nil {
				continue
			}
		}
		if !in.DryRun {
			if err := removeHeld(ctx, os.RemoveAll, t, 3*time.Second); err != nil {
				return res, fmt.Errorf("clean %s: %w", t, err)
			}
		}
		res.Removed = append(res.Removed, protocol.CleanedPath{Path: t, Bytes: bytes, Files: files})
		res.Bytes += bytes
	}
	if len(res.Removed) == 0 {
		res.Note = "nothing to clean"
	} else {
		res.Note = "caches kept: the next build restores what is still current"
	}
	return res, nil
}

// removeHeld removes p, trying again for at most wait while it fails: a file someone still holds
// cannot be deleted on Windows until it is closed. The results file is whole when its build
// settles, but a virus scanner or an indexer opens new files in the output tree, and a
// graph-active workspace's anchors file is written (a staging file renamed into place) a moment
// after the build.
func removeHeld(ctx context.Context, remove func(string) error, p string, wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for {
		err := remove(p)
		if err == nil || !time.Now().Before(deadline) || ctx.Err() != nil {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// stateDirsOf is the state directories of member id's actions: an action id starts with its
// member's id and a separator (stateName's spelling).
func stateDirsOf(stateRoot, id string) []string {
	ents, err := os.ReadDir(stateRoot)
	if err != nil {
		return nil
	}
	prefix := stateSafe(id) + "_"
	var out []string
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), prefix) {
			out = append(out, filepath.Join(stateRoot, e.Name()))
		}
	}
	return out
}

// stateSafe spells s as the pack manager spells an action id in a state directory's name.
func stateSafe(s string) string {
	b := []byte(s)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_') {
			b[i] = '_'
		}
	}
	return string(b)
}

func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// treeSize is the bytes and regular files under p (p itself when it is a file). Links are not
// followed.
func treeSize(p string) (bytes, files int64) {
	_ = filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type().IsRegular() {
			if fi, err := d.Info(); err == nil {
				bytes += fi.Size()
				files++
			}
		}
		return nil
	})
	return bytes, files
}

// storageWhat says what each known part of the jk home holds.
var storageWhat = map[string]string{
	"cache/cas":      "build outputs and downloads, by content",
	"cache/actions":  "action records: what each step produced",
	"cache/packages": "package files laid down for builds",
	"cache/packs":    "the packs' own caches",
	"cache/go":       "the go command's cache index",
	"cache/plan":     "planning answers kept across daemons",
	"cache/digests":  "file digests kept across daemons",
	"toolchains":     "toolchains jk installed",
	"journal":        "run history, transcripts and results",
	"graph":          "the code graph's snapshots",
	"daemon":         "the daemon's socket, log and leases",
	"creds":          "repository credentials",
	"bin":            "jk's own binaries",
	"packs":          "language packs",
	"out":            "outputs of projects with no jk.toml",
}

// storageParts names the parts of home: each directory under cache/, then each other top-level
// directory.
func storageParts(home string) []string {
	var out []string
	if ents, err := os.ReadDir(filepath.Join(home, "cache")); err == nil {
		for _, e := range ents {
			if e.IsDir() {
				out = append(out, "cache/"+e.Name())
			}
		}
	}
	if ents, err := os.ReadDir(home); err == nil {
		for _, e := range ents {
			if e.IsDir() && e.Name() != "cache" {
				out = append(out, e.Name())
			}
		}
	}
	sort.Strings(out)
	return out
}

// StorageUsage measures every part of the jk home.
func (p *Pipeline) StorageUsage(ctx context.Context, in protocol.StorageParams) (protocol.StorageResult, error) {
	res := protocol.StorageResult{Home: p.cfg.Home, BudgetBytes: CacheBudget(p.getenv)}
	if fi, err := os.Stat(filepath.Join(p.cfg.Home, "cache", lastPrunedFile)); err == nil {
		res.LastPrunedAt = fi.ModTime().UnixMilli()
	}
	for _, name := range storageParts(p.cfg.Home) {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if len(in.Parts) > 0 && !slices.Contains(in.Parts, name) && !slices.Contains(in.Parts, strings.TrimPrefix(name, "cache/")) {
			continue
		}
		path := filepath.Join(p.cfg.Home, filepath.FromSlash(name))
		b, f := treeSize(path)
		res.Parts = append(res.Parts, protocol.StoragePart{Name: name, Path: path, Bytes: b, Files: f,
			What: storageWhat[name], Cleanable: strings.HasPrefix(name, "cache/")})
		res.Bytes += b
	}
	return res, nil
}

// cacheBytes is the size of the caches the retention pass bounds.
func (p *Pipeline) cacheBytes() int64 {
	b, _ := treeSize(filepath.Join(p.cfg.Home, "cache"))
	return b
}

// StorageClean runs the retention pass now (Maintain, forced), or says what it would take.
func (p *Pipeline) StorageClean(ctx context.Context, in protocol.StorageCleanParams) (protocol.StorageCleanResult, error) {
	res := protocol.StorageCleanResult{Before: p.cacheBytes()}
	if in.DryRun || in.OlderThanDays > 0 {
		pol := cachePolicy(p.getenv)
		pol.DryRun = in.DryRun
		if in.OlderThanDays > 0 {
			pol.ActionWindow = time.Duration(in.OlderThanDays) * 24 * time.Hour
		}
		if in.DryRun {
			// The live sets are not consulted on a dry run: it sweeps nothing, so it reports the
			// records a pass would evict and not the unreferenced blobs.
			rep, err := p.cache.Prune(ctx, pol)
			if err != nil {
				return res, err
			}
			res.Freed = rep.FreedBytes
			res.After = res.Before - rep.FreedBytes
			res.Notes = append(res.Notes, fmt.Sprintf("would evict %d action records (%s)", rep.DeletedRecords, humanBytes(rep.FreedBytes)))
			return res, nil
		}
		rep, err := p.maintainWith(ctx, pol)
		if err != nil {
			return res, err
		}
		res.Notes = maintainNotes(rep)
	} else {
		rep, err := p.Maintain(ctx, true)
		if err != nil {
			return res, err
		}
		res.Notes = maintainNotes(rep)
	}
	res.After = p.cacheBytes()
	if res.Before > res.After {
		res.Freed = res.Before - res.After
	}
	return res, nil
}

func maintainNotes(rep MaintainReport) []string {
	a := rep.Actions
	notes := []string{fmt.Sprintf("evicted %d action records and %d blobs; swept %d unreferenced blobs (%s)",
		a.DeletedRecords, a.DeletedBlobs, a.SweptBlobs, humanBytes(a.FreedBytes+a.SweptBytes))}
	if rep.Packages > 0 {
		notes = append(notes, fmt.Sprintf("removed %d laid-down packages unused for 30 days", rep.Packages))
	}
	if rep.Outputs > 0 {
		notes = append(notes, fmt.Sprintf("removed %d output trees of repositories that are gone", rep.Outputs))
	}
	if rep.Kept > 0 {
		notes = append(notes, fmt.Sprintf("removed %d plan cache and digest files", rep.Kept))
	}
	if rep.GoTrimmed > 0 {
		notes = append(notes, fmt.Sprintf("trimmed %d go cache entries", rep.GoTrimmed))
	}
	notes = append(notes, fmt.Sprintf("the action cache's budget is %s (JK_MAX_CACHE_SIZE_GB)", humanBytes(rep.BudgetByte)))
	return notes
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

var errNoKind = errors.New("no toolchain kind")
