package pipeline

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/srctree"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// CodeEmbedUnbuilt is the warning that a build takes in a directory another project's build makes,
// and that project, in the member's own tree, is no member: jk does not build it, and what is
// there is missing or older than its sources.
const CodeEmbedUnbuilt = "core:embed-unbuilt"

// unbuiltEmbeds warns, once per directory, of what the plan's actions embed (protocol.RoleEmbed)
// that a project no member lists would build. An embedded file a member's build writes is no path
// input by now (it is that build's output), so what is left is on disk as something else left it.
//
// It stays quiet where the project means it: a directory whose files the ignore files do not leave
// out is committed, [workspace] exclude names a project built some other way, and a directory
// newer than its project's sources is up to date, whoever built it.
func (p *Pipeline) unbuiltEmbeds(ctx context.Context, mgr *pack.Manager, w *workspace.Workspace, plan *pack.Plan) []protocol.Diagnostic {
	embedded := map[string]map[string]bool{} // directory -> the files embedded from it
	suffixes := map[string]bool{}            // of the sources of the code that embeds: not the project's
	for _, pa := range plan.Actions {
		if !slices.ContainsFunc(pa.Inputs, func(in protocol.Input) bool { return in.Role == protocol.RoleEmbed }) {
			continue
		}
		for _, in := range pa.Inputs {
			if in.Path == "" || in.Tree || in.Names || in.Base == protocol.BaseWorkspace {
				continue
			}
			if in.Role != protocol.RoleEmbed {
				suffixes[path.Ext(in.Path)] = true
				continue
			}
			f := filepath.Join(pa.Dir, filepath.FromSlash(in.Path))
			dir := filepath.Dir(f)
			if embedded[dir] == nil {
				embedded[dir] = map[string]bool{}
			}
			embedded[dir][f] = true
		}
	}
	type built struct {
		workspace.Unlisted
		dir protocol.BuiltDir
	}
	found := map[string]built{}    // the built directory, absolute
	files := map[string][]string{} // its embedded files
	reads := map[string][]protocol.BuiltDir{}
	for dir, fs := range embedded {
		for _, u := range w.UnlistedAbove(dir) {
			builds, ok := reads[u.ID]
			if !ok {
				r, err := mgr.ReadMember(ctx, u.Pack, withRoot(u.Read, w.Root))
				if err != nil {
					p.log.Info("an unlisted project was not read", "project", u.Read.Dir, "err", err)
				}
				builds = r.Builds
				reads[u.ID] = builds
			}
			for _, b := range builds {
				if out := filepath.Join(u.Read.Dir, filepath.FromSlash(b.Dir)); dirWithin(dir, out) {
					found[out] = built{u, b}
					for f := range fs {
						files[out] = append(files[out], f)
					}
				}
			}
		}
	}
	var diags []protocol.Diagnostic
	for _, out := range slices.Sorted(maps.Keys(found)) {
		b := found[out]
		state := ""
		if newest, any := builtFiles(files[out]); !any {
			state = "holds nothing built"
		} else if src := newerSource(w.Root, b.Read.Dir, out, suffixes, newest); src != "" {
			state = "is older than " + path.Join(b.ID, src)
		} else {
			continue
		}
		dir := path.Join(b.ID, b.dir.Dir)
		diags = append(diags, protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: CodeEmbedUnbuilt,
			Message: fmt.Sprintf("%s is embedded in the build and %s: it is made by %s in %s, which jk did not run, as %s is no member of the workspace.\n%s",
				dir, state, b.dir.By, b.ID, b.ID, listMember(w, b.ID))})
	}
	return diags
}

// builtOutside are the members outside the plan whose builds write a file the plan's actions name: a
// selection that builds a program alone still takes in the page its other member makes, as the whole
// build does, and never the one an earlier build left there.
func builtOutside(ctx context.Context, mgr *pack.Manager, w *workspace.Workspace, plan *pack.Plan) ([]string, error) {
	named := map[string]map[string]bool{} // member outside the plan -> the directories in it of the files named
	owner := map[string]string{}          // directory -> the member outside the plan that holds it, or ""
	for _, pa := range plan.Actions {
		for _, in := range pa.Inputs {
			if in.Path == "" || in.Tree {
				continue
			}
			base := pa.Dir
			if in.Base == protocol.BaseWorkspace {
				base = w.Root
			}
			dir := filepath.Dir(filepath.Join(base, filepath.FromSlash(in.Path)))
			id, seen := owner[dir]
			if !seen {
				if id = w.MemberAt(dir); id != "" {
					if _, planned := plan.Members[id]; planned || w.Member(id).Primary == "" {
						id = ""
					}
				}
				owner[dir] = id
			}
			if id == "" {
				continue
			}
			if named[id] == nil {
				named[id] = map[string]bool{}
			}
			named[id][dir] = true
		}
	}
	var out []string
	for _, id := range slices.Sorted(maps.Keys(named)) {
		m := w.Member(id)
		read, err := w.MemberRead(id, m.Primary)
		if err != nil {
			return nil, err
		}
		r, err := mgr.ReadMember(ctx, m.Primary, read)
		if err != nil {
			return nil, fmt.Errorf("member %s: %w", id, err)
		}
		if slices.ContainsFunc(r.Builds, func(b protocol.BuiltDir) bool {
			built := filepath.Join(m.Dir, filepath.FromSlash(b.Dir))
			return slices.ContainsFunc(slices.Collect(maps.Keys(named[id])), func(dir string) bool { return dirWithin(dir, built) })
		}) {
			out = append(out, id)
		}
	}
	return out, nil
}

func withRoot(in protocol.MemberReadParams, root string) protocol.MemberReadParams {
	in.Root = root
	return in
}

func dirWithin(dir, base string) bool {
	return dir == base || strings.HasPrefix(dir, base+string(filepath.Separator))
}

// listMember is what to write in the root's jk.toml to make id a member beside the ones there are.
func listMember(w *workspace.Workspace, id string) string {
	if w.Manifest != nil && w.Manifest.Workspace != nil {
		return fmt.Sprintf("Try: add %q to `members` of [workspace] in %s", id, workspace.ManifestName)
	}
	var ids []string
	for _, m := range w.Members() {
		if m.From == nil {
			ids = append(ids, fmt.Sprintf("%q", m.ID))
		}
	}
	return fmt.Sprintf("Try: write in %s\n[workspace]\nmembers = [%s]", workspace.ManifestName, strings.Join(append(ids, fmt.Sprintf("%q", id)), ", "))
}

// builtFiles is when the newest of the files was written, and whether any is a build's: a hidden
// or empty one (.gitkeep) only keeps the directory there.
func builtFiles(files []string) (newest time.Time, any bool) {
	for _, f := range files {
		fi, err := os.Stat(f)
		if err != nil || fi.Size() == 0 || strings.HasPrefix(filepath.Base(f), ".") {
			continue
		}
		any = true
		if fi.ModTime().After(newest) {
			newest = fi.ModTime()
		}
	}
	return newest, any
}

// newerSource is a source of the project at dir, in the workspace at root, written after t, relative
// to dir; "" when there is none, or when the ignore files do not leave out what its build makes (out): it is committed, on
// purpose. Its sources are its files but out, what the ignore files leave out, hidden directories,
// installed packages and build outputs (workspace.DefaultPrune), and the files of the code that
// embeds it (suffixes).
func newerSource(root, dir, out string, suffixes map[string]bool, t time.Time) string {
	ign, base := srctree.IgnoresAt(root, dir)
	under := func(p string) string {
		rel, _ := filepath.Rel(dir, p)
		return path.Join(base, filepath.ToSlash(rel))
	}
	if !ign.Holds(under(out)) {
		return ""
	}
	newer := ""
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel := under(p)
		if d.IsDir() {
			if p == dir {
				return nil
			}
			if p == out || srctree.Hidden(d.Name()) || slices.Contains(workspace.DefaultPrune, d.Name()) || ign.Match(rel, true) {
				return fs.SkipDir
			}
			b, _ := os.ReadFile(filepath.Join(p, srctree.IgnoreFile))
			ign.Add(rel, string(b))
			return nil
		}
		if !d.Type().IsRegular() || suffixes[filepath.Ext(p)] || ign.Match(rel, false) {
			return nil
		}
		if fi, err := d.Info(); err == nil && fi.ModTime().After(t) {
			rel, _ := filepath.Rel(dir, p)
			newer = filepath.ToSlash(rel)
			return fs.SkipAll
		}
		return nil
	})
	return newer
}
