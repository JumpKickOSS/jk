package pack

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/bundle"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/filesum"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// A marked output (store marked) is an installer's tree, node_modules: its files kept in bundles
// with an index (bundles.go), its shape in the "@links/<name>" blob (shape lines, below), and judged
// by one marker file (OutputDecl.Marker) whose digest the record holds as DERIVED marker:<name>.
//
//   - collect reads the whole tree once, after the run that made it, and puts its bundles in the
//     store as it reads them: its files, its links (a
//     Windows junction as one too, its absolute target made relative to the link), its empty
//     directories. A link that leads out of the output's base (the member or the workspace), or a
//     symbolic link with an absolute target (it would lead into this checkout from any other),
//     makes the run uncacheable: no other checkout could get the tree back as it is.
//   - A hit compares the marker alone: on disk with the recorded digest, the tree is left as it
//     is (the builds' own caches under it stay, as with store digest). Otherwise every marked
//     output naming that marker is removed and laid down again: the files where nothing is
//     (layTree: copied or cloned, never hard-linked), the marker staged beside its place, then the
//     shape, then the marker renamed into it. A restore cut short (a missing blob, a crash) leaves no
//     marker, so the next build removes the rest and restores again, or runs the tool.
//   - A run never clears it first: the tool that owns it updates it in place.

// Shape line kinds: a line is "<rel>\x00<target>" for a symbolic link, with "\x00junction" for a
// Windows directory junction (target relative to the link, made absolute again on restore) or
// "\x00dir" (no target) for an empty directory.
const (
	shapeJunction = "junction"
	shapeDir      = "dir"
)

// markedTree is a marked output's tree as a walk finds it.
type markedTree struct {
	files []bundle.File     // its regular files, sorted by path
	sums  map[string]string // of its links ("link:"), junctions ("junction:") and empty directories ("dir"): their part of the tree's digest
	shape []string          // its shape lines, sorted
	// unrestorable says why no other checkout could get the tree back as it is ("" when one can).
	unrestorable string
}

// walkMarkedTree finds what is at root, which is output o of pa, reading no file.
func walkMarkedTree(o protocol.OutputDecl, root string) (markedTree, error) {
	t := markedTree{sums: map[string]string{}}
	empty := map[string]bool{} // directories with no entry seen yet
	links := map[string]string{}
	err := filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		delete(empty, path.Dir(rel))
		typ := de.Type()
		switch {
		case typ&(fs.ModeSymlink|fs.ModeIrregular) != 0:
			target, junction, ok, err := osfile.ReadTreeLink(p, typ)
			if err != nil {
				return err
			}
			if !ok {
				return nil
			}
			kind := "link:"
			if junction {
				r, err := filepath.Rel(filepath.Dir(p), target)
				if err != nil {
					t.unrestorable = fmt.Sprintf("the junction %s leads to %s, on another volume", rel, target)
					return nil
				}
				target, kind = r, shapeJunction+":"
			}
			target = filepath.ToSlash(target)
			t.sums[rel] = kind + target
			links[rel] = target
			line := rel + "\x00" + target
			if junction {
				line += "\x00" + shapeJunction
			}
			t.shape = append(t.shape, line)
		case de.IsDir():
			empty[rel] = true
		case typ.IsRegular():
			info, err := de.Info()
			if err != nil {
				return err
			}
			t.files = append(t.files, bundle.File{Rel: rel, Size: info.Size()})
		}
		return nil
	})
	if err != nil {
		return t, err
	}
	for rel := range empty {
		t.sums[rel] = shapeDir
		t.shape = append(t.shape, rel+"\x00\x00"+shapeDir)
	}
	slices.SortFunc(t.files, func(a, b bundle.File) int { return strings.Compare(a.Rel, b.Rel) })
	sort.Strings(t.shape)
	if t.unrestorable == "" {
		if err := linksStayInBase(o.Path, links); err != nil {
			t.unrestorable = err.Error()
		}
	}
	if t.unrestorable != "" {
		t.unrestorable = fmt.Sprintf("output %s: %s; another checkout could not get it back as it is", o.Name, t.unrestorable)
	}
	return t, nil
}

// linksStayInBase resolves the links of a marked tree at prefix (its path in its base, "/"
// separated) as the kernel would, inside the base, and refuses one that climbs out of the base:
// a workspace's own package linked from node_modules stays in it, a link to elsewhere would not.
func linksStayInBase(prefix string, links map[string]string) error {
	folded := make(map[string]string, len(links))
	for rel, target := range links {
		folded[action.FoldName(prefix+"/"+rel)] = target
	}
	for rel, target := range links {
		if err := linkTargetSafe(rel, target); err != nil {
			return err
		}
		if !resolvesInside(folded, prefix+"/"+rel, target) {
			return fmt.Errorf("the link %s -> %s leads out of the %s", rel, target, "tree's base")
		}
	}
	return nil
}

// markerPath is where output o's marker is on disk.
func (pa *PlannedAction) markerPath(o protocol.OutputDecl) string {
	return filepath.Join(pa.outputBase(o.Base), filepath.FromSlash(o.Marker))
}

// markerDigest is the digest of the marker at p, or absent.
func markerDigest(p string) string {
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return absent
	}
	d, err := filesum.Sum(p, fi)
	if err != nil {
		return absent
	}
	return d
}

// staleMarked are the marked outputs of pa (by name) whose marker does not have the digest record
// outs holds: each is removed and laid down again. Outputs that share a marker are stale together.
func staleMarked(pa *PlannedAction, outs map[string]OutputInfo) map[string]bool {
	stale := map[string]bool{}
	judged := map[string]bool{} // marker path -> current
	for _, o := range pa.Outputs {
		if o.Store != protocol.StoreMarked || pa.detached(o.Name) {
			continue
		}
		p := pa.markerPath(o)
		cur, ok := judged[p]
		if !ok {
			cur = markerDigest(p) == outs[o.Name].Marker
			judged[p] = cur
		}
		if !cur {
			stale[o.Name] = true
		}
	}
	return stale
}

// beforeMarkers, set by tests, runs when a restore has laid down everything but the markers: where
// a crash would leave the tree.
var beforeMarkers func(*PlannedAction)

// restoreMarked lays the stale marked outputs down from r: each removed, then its files where
// nothing is, then its shape, then the markers. ok false (the action runs) when the record does not
// hold them whole; the outputs are then removed again.
func (x *Executor) restoreMarked(ctx context.Context, pa *PlannedAction, r *action.Record, outs map[string]OutputInfo, stale map[string]bool) (ok bool, err error) {
	start := time.Now()
	markers := map[string]bool{}
	for _, o := range pa.Outputs {
		if !stale[o.Name] {
			continue
		}
		if err := x.m.judgeOutput(pa, o); err != nil {
			return false, err
		}
		_ = os.RemoveAll(outs[o.Name].Path)
		markers[pa.markerPath(o)] = true
	}
	fail := func(why string, args ...any) (bool, error) {
		x.m.logf("action %s: "+why, append([]any{pa.ID}, args...)...)
		for _, o := range pa.Outputs {
			if stale[o.Name] {
				_ = os.RemoveAll(outs[o.Name].Path)
			}
		}
		return false, nil
	}
	c := x.m.cfg.Cache
	var laid treeCount
	count := &layCount{x: x, pa: pa, every: progressEvery, last: start}
	begin := func(n treeCount) {
		laid.add(n)
		count.expect(n.files)
		if n.said() {
			x.beginPhase(pa, protocol.PhaseRestore, "restoring "+n.words()+" from cache")
		}
	}
	if !c.FetchBlobs(ctx, r) {
		return fail("marked outputs not restored: the cache lacks some of them")
	}
	// A marker goes beside its place, and into it once everything else is in: whole or not there.
	var mu sync.Mutex
	staged := map[string]string{}
	at := func(p string) string {
		if !markers[p] {
			return p
		}
		mu.Lock()
		defer mu.Unlock()
		staged[p] = p + ".jk-restore"
		return staged[p]
	}
	for _, o := range pa.Outputs {
		info := outs[o.Name]
		if !stale[o.Name] || info.Content == absent {
			continue
		}
		if err := os.MkdirAll(info.Path, 0o755); err != nil {
			return fail("output %s: %v", o.Name, err)
		}
		if err := layTree(ctx, c, r, o.Name, info.Path, at, begin, count.laid); err != nil {
			return fail("output %s not restored: %v", o.Name, err)
		}
		if out, ok := r.Outputs[recLinks+o.Name]; ok {
			b, err := c.ReadBlob(out.Blob)
			if err != nil {
				return fail("output %s: shape: %v", o.Name, err)
			}
			if err := makeShape(b, info.Path, o.Path); err != nil {
				return fail("output %s: shape: %v", o.Name, err)
			}
		}
	}
	if beforeMarkers != nil {
		beforeMarkers(pa)
	}
	for p, tmp := range staged {
		if err := cas.CommitStaged(tmp, p); err != nil {
			return fail("marker %s: %v", p, err)
		}
	}
	count.end()
	x.endPhase(pa, protocol.PhaseRestore, start, laid)
	return true, nil
}

// makeShape makes a marked tree's shape lines under root (the output at prefix in its base) after
// its files were laid down: its links and junctions, refused as makeLinksFrom refuses a crafted
// record, but allowed to lead out of the tree while they stay in its base; and its empty
// directories.
func makeShape(b []byte, root, prefix string) error {
	var links []string
	var dirs []string
	all := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		if line == "" {
			continue
		}
		rel, rest, _ := strings.Cut(line, "\x00")
		target, kind, _ := strings.Cut(rest, "\x00")
		if !action.IsSafeRelative(rel) {
			return fmt.Errorf("bad shape line %q", line)
		}
		switch {
		case kind == shapeDir && target == "":
			dirs = append(dirs, rel)
		case (kind == "" || kind == shapeJunction) && target != "":
			links = append(links, line)
			all[rel] = target
		default:
			return fmt.Errorf("bad shape line %q", line)
		}
	}
	if err := linksStayInBase(prefix, all); err != nil {
		return err
	}
	for _, rel := range dirs {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if way := osfile.LinkOnTheWay(root, p, false, nil); way != "" {
			return fmt.Errorf("directory %s: %s is a link or file on its way", rel, way)
		}
		if err := os.MkdirAll(p, 0o755); err != nil {
			return err
		}
	}
	return makeLinksAs(links, root)
}

// collectMarked reads marked output o (on disk at info.Path) into info and st: its content and
// marker digests, its shape, and, with a cache in into, its files, put there as they are read. A tree no other
// checkout could get back, or that the cache will not take, is digested alone.
func collectMarked(ctx context.Context, pa *PlannedAction, o protocol.OutputDecl, info *OutputInfo, st *storedOutputs, into keeping) error {
	t, err := walkMarkedTree(o, info.Path)
	if err != nil {
		return err
	}
	if t.unrestorable != "" && st.unrestorable == "" {
		st.unrestorable = t.unrestorable
	}
	c, n := into.cache, countFiles(t.files)
	if t.unrestorable != "" {
		c = nil
	}
	if c != nil {
		if err := storable(t.files, c); err != nil {
			st.refused, c = err, nil
		}
	}
	if c != nil && into.begin != nil {
		into.begin(n)
	}
	sums, saved, err := bundle.Read(ctx, info.Path, t.files, c)
	if errors.Is(err, bundle.ErrNotKept) {
		// The run's result stands, as when any other output cannot be stored.
		st.refused, c = err, nil
		sums, saved, err = bundle.Read(ctx, info.Path, t.files, nil)
	}
	if err != nil {
		return err
	}
	for i, f := range t.files {
		t.sums[f.Rel] = sums[i]
	}
	info.Content = treeDigest(t.sums)
	info.Marker = markerDigest(pa.markerPath(o))
	if c != nil {
		st.plain = false
		st.trees[o.Name] = saved
		st.kept.add(n)
		if len(t.shape) > 0 {
			st.links[o.Name] = t.shape
		}
	}
	return nil
}

// storable says why c would not keep files (nil when it would): a name no record holds, or no room.
func storable(files []bundle.File, c *action.Cache) error {
	var size int64
	for _, f := range files {
		if !action.IsSafeRelative(f.Rel) {
			return fmt.Errorf("output name %q is not a safe relative path", f.Rel)
		}
		size += f.Size
	}
	if !c.Admits(size) {
		return action.ErrNotAdmitted
	}
	return nil
}
