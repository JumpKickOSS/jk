package pack

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/filesum"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// A marked output (store marked) is an installer's tree, node_modules: kept file by file as store
// files keeps a tree (a blob per file, under "@member/<path>/…" or "@workspace/<path>/…"), with
// its shape in the "@links/<name>" blob (shape lines, below), and judged by one marker file
// (OutputDecl.Marker) whose digest the record holds as DERIVED marker:<name>.
//
//   - collect reads the whole tree once, after the run that made it: its files, its links (a
//     Windows junction as one too, its absolute target made relative to the link), its empty
//     directories. A link that leads out of the output's base (the member or the workspace), or a
//     symbolic link with an absolute target (it would lead into this checkout from any other),
//     makes the run uncacheable: no other checkout could get the tree back as it is.
//   - A hit compares the marker alone: on disk with the recorded digest, the tree is left as it
//     is (the builds' own caches under it stay, as with store digest). Otherwise every marked
//     output naming that marker is removed and laid down again: the files where nothing is
//     (Cache.RestoreNew: copied or cloned, never hard-linked), then the shape, then the marker,
//     staged beside its place and renamed into it. A restore cut short (a missing blob, a crash) leaves no
//     marker, so the next build removes the rest and restores again, or runs the tool.
//   - A run never clears it first: the tool that owns it updates it in place.

// Shape line kinds: a line is "<rel>\x00<target>" for a symbolic link, with "\x00junction" for a
// Windows directory junction (target relative to the link, made absolute again on restore) or
// "\x00dir" (no target) for an empty directory.
const (
	shapeJunction = "junction"
	shapeDir      = "dir"
)

// markedTree is a marked output's tree as collect reads it.
type markedTree struct {
	content string        // its digest: treeDigest over its files, links ("link:"), junctions ("junction:") and empty directories ("dir")
	files   []action.File // its regular files, absolute
	shape   []string      // its shape lines, sorted
	// unrestorable says why no other checkout could get the tree back as it is ("" when one can).
	unrestorable string
}

// readMarkedTree reads the tree at root, which is output o of pa.
func readMarkedTree(pa *PlannedAction, o protocol.OutputDecl, root string) (markedTree, error) {
	var t markedTree
	sums := map[string]string{}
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
			sums[rel] = kind + target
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
			d, err := filesum.Sum(p, info)
			if err != nil {
				return err
			}
			sums[rel] = d
			f, err := summedFile(p, info, d)
			if err != nil {
				return err
			}
			t.files = append(t.files, f)
		}
		return nil
	})
	if err != nil {
		return t, err
	}
	for rel := range empty {
		sums[rel] = shapeDir
		t.shape = append(t.shape, rel+"\x00\x00"+shapeDir)
	}
	sortFiles(t.files)
	sort.Strings(t.shape)
	t.content = treeDigest(sums)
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

// markerRecord is the record name of output o's marker.
func markerRecord(o protocol.OutputDecl) string {
	switch o.Base {
	case protocol.BaseWorkspace:
		return recWS + o.Marker
	}
	return recMember + o.Marker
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
	markers := map[string]bool{}
	for _, o := range pa.Outputs {
		if !stale[o.Name] {
			continue
		}
		if err := x.m.judgeOutput(pa, o); err != nil {
			return false, err
		}
		_ = os.RemoveAll(outs[o.Name].Path)
		markers[markerRecord(o)] = true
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
	place := pa.placer(stale)
	c := x.m.cfg.Cache
	ok, err = c.RestoreNew(ctx, r, func(rel string) string {
		if markers[rel] {
			return ""
		}
		return place(rel)
	})
	if err != nil || !ok {
		_, _ = fail("marked outputs not restored")
		return false, err
	}
	for _, o := range pa.Outputs {
		info := outs[o.Name]
		if !stale[o.Name] || info.Content == absent {
			continue
		}
		if err := os.MkdirAll(info.Path, 0o755); err != nil {
			return fail("output %s: %v", o.Name, err)
		}
		if out, ok := r.Outputs[recLinks+o.Name]; ok {
			b, err := readBlob(c, out.Blob)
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
	// Each marker last, staged beside its place and renamed into it: whole or not there.
	staged := map[string]string{}
	ok, err = c.RestoreNew(ctx, r, func(rel string) string {
		if !markers[rel] {
			return ""
		}
		p := place(rel)
		staged[p] = p + ".jk-restore"
		_ = os.Remove(staged[p])
		return staged[p]
	})
	if err != nil || !ok {
		return fail("markers not restored: %v", err)
	}
	for p, tmp := range staged {
		if err := os.Rename(tmp, p); err != nil {
			return fail("marker %s: %v", p, err)
		}
	}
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
// marker digests, its files under their record names, its shape.
func collectMarked(pa *PlannedAction, o protocol.OutputDecl, info *OutputInfo, st *storedOutputs) error {
	t, err := readMarkedTree(pa, o, info.Path)
	if err != nil {
		return err
	}
	info.Content = t.content
	info.Marker = markerDigest(pa.markerPath(o))
	if t.unrestorable != "" {
		if st.unrestorable == "" {
			st.unrestorable = t.unrestorable
		}
		return nil
	}
	st.plain = false
	base, pre := pa.outputBase(o.Base), recordPrefix(o)
	pre = strings.TrimSuffix(pre, o.Path)
	for _, f := range t.files {
		rel, err := filepath.Rel(base, f.Path)
		if err != nil {
			return err
		}
		st.files[pre+filepath.ToSlash(rel)] = f
	}
	if len(t.shape) > 0 {
		st.links[o.Name] = t.shape
	}
	return nil
}
