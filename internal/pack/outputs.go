package pack

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/bundle"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/protocol"
)

// Where outputs live and how they are kept (protocol README, Actions; OutputDecl.Base and
// OutputDecl.Store):
//
//   - base "out" (default): <OutputRoot>/<member>/<path>; recorded under <path>, relative to the
//     member's output directory, as always.
//   - base "member" or "workspace": the output is in the source tree (node_modules, dist); its
//     files are recorded under "@member/<path>" or "@workspace/<path>". An out-base path may not
//     start with "@", so the names cannot meet.
//   - a tree holding symbolic links, store "files": its files as above, and one small blob,
//     "@links/<output name>", listing its links ("<relative path>\x00<target>" lines), which are
//     made after the files on restore. A link is never followed, so no file is laid down
//     through one.
//   - store "packed": one tar blob of the whole tree, recorded as "@packed/<output name>" and
//     unpacked on restore.
//   - store "marked": an installer's tree, its files in bundles (marked.go, bundles.go).
//   - store "digest": nothing recorded but the digest (DERIVED content:<name>).
//
// jkd owns a declared output: it clears it before the action runs (unless store digest, which the
// tool updates in place), restores it on a hit unless it is already current, and touches it at no
// other time. Every output's path is judged, before it is cleared, made or restored, as the kernel
// walks it from the workspace root (Manager.JudgePath): a link on the way (a committed `target`
// link, a link an earlier output left) is refused, so no removal or write leaves the tree.

const (
	recMember   = "@member/"
	recWS       = "@workspace/"
	recPacked   = "@packed/"
	recLinks    = "@links/"
	recReserved = "@"
)

// outputPath is where output o of pa lives on disk.
func (pa *PlannedAction) outputPath(o protocol.OutputDecl) string {
	return filepath.Join(pa.outputBase(o.Base), filepath.FromSlash(o.Path))
}

func (pa *PlannedAction) outputBase(base string) string {
	switch base {
	case protocol.BaseMember:
		return pa.Dir
	case protocol.BaseWorkspace:
		return pa.Root
	}
	return pa.OutDir
}

// inputBase is the directory a path or glob input is relative to, and the prefix its key names
// carry ("//" for the workspace root).
func (pa *PlannedAction) inputBase(base string) (dir, prefix string) {
	if base == protocol.BaseWorkspace {
		return pa.Root, "//"
	}
	return pa.Dir, ""
}

// recordPrefix is the record name of output o's own path (its files lie under it).
func recordPrefix(o protocol.OutputDecl) string {
	switch o.Base {
	case protocol.BaseMember:
		return recMember + o.Path
	case protocol.BaseWorkspace:
		return recWS + o.Path
	}
	return o.Path
}

// judgeOutput refuses output o of pa when its path, walked from the workspace root as the kernel
// walks it, passes a link (or a Windows junction, or anything but a directory) before it, and
// when it is itself a link and its tool updates it in place (store digest or marked, or a kept
// report: not cleared before a run): a directory output must then be a directory, a file output a
// regular file (the install marker
// node_modules/.package-lock.json an earlier install left, under this home or another, is one
// and passes). A repository could otherwise commit its output directory, or a directory on the
// way to a member's outputs, as a link, and a build would clear and write wherever it points. A
// link into a directory the user named ([Config.OutputLinksInto]) is the user's choice and passes.
func (m *Manager) judgeOutput(pa *PlannedAction, o protocol.OutputDecl) error {
	if pa.outputBase(o.Base) == "" {
		return fmt.Errorf("%s: output %s is relative to the workspace root, and jkd has none", pa.ID, o.Name)
	}
	what, p := pa.ID+": output "+o.Name, pa.outputPath(o)
	kept := inPlace(o) || pa.keptReport(o.Name) != nil
	if err := m.JudgePath(what, p, kept && o.Kind == "dir"); err != nil || !kept || o.Kind == "dir" {
		return err
	}
	if fi, err := os.Lstat(p); err == nil && !fi.Mode().IsRegular() {
		return fmt.Errorf("%s: %s is a link (or not a regular file); jk does not let a tool write an output through a link (remove %s; the next build makes it again)", what, p, p)
	}
	return nil
}

// inPlace reports whether output o is updated in place by its tool, never cleared by jkd before a
// run (store digest and store marked).
func inPlace(o protocol.OutputDecl) bool {
	return o.Store == protocol.StoreDigest || o.Store == protocol.StoreMarked
}

// JudgePath is [JudgeOutputPath] over the manager's workspace, output and state roots and the
// user's [Config.OutputLinksInto].
func (m *Manager) JudgePath(what, p string, self bool) error {
	return JudgeOutputPath(what, p, self, m.cfg.OutputLinksInto, m.cfg.WorkspaceRoot, m.cfg.OutputRoot, m.cfg.StateRoot)
}

// JudgeOutputPath is nil when p may be removed, written or created by jk: walked from the first
// of roots that holds it by its text (the workspace root first, then the output tree when it lies
// elsewhere, under jk's home), no entry strictly below that root on the way to p (nor p itself,
// when self) is a link, a junction or a file, unless it is a link into one of allow (directories
// the user named in their own config.toml). Otherwise it is an error naming the entry, prefixed
// with what. A path under none of roots is refused.
func JudgeOutputPath(what, p string, self bool, allow []string, roots ...string) error {
	anchor := ""
	for _, a := range roots {
		if a != "" && osfile.Holds(a, p) {
			anchor = a
			break
		}
	}
	if anchor == "" {
		return fmt.Errorf("%s: %s is outside %s; jk writes outputs only there", what, p, strings.Join(slices.DeleteFunc(slices.Clone(roots), func(r string) bool { return r == "" }), " and "))
	}
	if link := osfile.LinkOnTheWay(anchor, p, self, allow); link != "" {
		return fmt.Errorf("%s: %s is a link (or not a directory) on the way to %s; jk does not write or remove outputs through a link out of the workspace (remove the link; to keep outputs on another disk on purpose, name that disk in your own config.toml: [build] output-links-into)", what, link, p)
	}
	return nil
}

// storedOutputs is what a run's outputs put in the cache: files by record name, each with the
// digest its output's token was made of (the store keeps those bytes or none), the paths of
// outputs packed whole and the link lists of trees with links, by output name.
type storedOutputs struct {
	files map[string]action.File
	// rooted are the report files that name the checkout, by record name: files whose Sum is that of
	// their kept form (checkout.go).
	rooted map[string]action.File
	here   *checkout
	packed map[string]string
	links  map[string][]string
	// trees are the marked outputs, by name, whose files are in the store already (bundles.go);
	// refused says why one is not though the run is to be kept.
	trees   map[string]bundle.Saved
	kept    treeCount // what trees hold
	refused error
	// plain: every file is under the member's output directory (StoreFiles' fast path).
	plain bool
	// unrestorable says why a marked output could not be laid down as it is in another checkout:
	// the run is then not stored ("" when every one could).
	unrestorable string
}

// keeping is where a run's outputs are kept: cache is nil when what is known by the end of the run
// forbids it. begin is told of each marked tree before it is read.
type keeping struct {
	cache *action.Cache
	here  *checkout
	begin func(treeCount)
}

// placer maps a record's names back to paths on disk, for the outputs named in only.
func (pa *PlannedAction) placer(only map[string]bool) func(rel string) string {
	type root struct{ prefix, name, base string }
	var roots []root
	for _, o := range pa.Outputs {
		roots = append(roots, root{recordPrefix(o), o.Name, pa.outputBase(o.Base)})
	}
	slices.SortFunc(roots, func(a, b root) int { return len(b.prefix) - len(a.prefix) })
	return func(rel string) string {
		if strings.HasPrefix(rel, recPacked) || strings.HasPrefix(rel, recLinks) || strings.HasPrefix(rel, recTree) || strings.HasPrefix(rel, recIndex) {
			return "" // unpacked, linked or laid down by the caller
		}
		for _, r := range roots {
			if rel != r.prefix && !strings.HasPrefix(rel, r.prefix+"/") {
				continue
			}
			if !only[r.name] {
				return ""
			}
			sub := rel
			switch {
			case strings.HasPrefix(rel, recMember):
				sub = strings.TrimPrefix(rel, recMember)
			case strings.HasPrefix(rel, recWS):
				sub = strings.TrimPrefix(rel, recWS)
			}
			return filepath.Join(r.base, filepath.FromSlash(sub))
		}
		return ""
	}
}

// restore makes the outputs on disk what record r holds. Outputs already current are left alone
// (restored false when all are); a stale digest-only output makes it a miss (ok false: the action
// runs and its tool brings the output up to date).
func (x *Executor) restore(ctx context.Context, pa *PlannedAction, r *action.Record, outs map[string]OutputInfo) (restored, ok bool, err error) {
	stale := map[string]bool{}
	marked := staleMarked(pa, outs)
	here := x.m.here
	for _, o := range pa.Outputs {
		if pa.detached(o.Name) || o.Store == protocol.StoreMarked {
			continue
		}
		if info := outs[o.Name]; !pa.currentOne(o, info) && !(info.Rooted && here.current(info)) {
			if o.Store == protocol.StoreDigest {
				return false, false, nil
			}
			stale[o.Name] = true
		}
	}
	if len(stale)+len(marked) == 0 {
		return false, true, nil
	}
	if len(marked) > 0 {
		if ok, err := x.restoreMarked(ctx, pa, r, outs, marked); err != nil || !ok {
			return false, false, err
		}
		if len(stale) == 0 {
			return true, true, nil
		}
	}
	for _, o := range pa.Outputs {
		if !stale[o.Name] {
			continue
		}
		if err := x.m.judgeOutput(pa, o); err != nil {
			return false, false, err
		}
		_ = os.RemoveAll(outs[o.Name].Path)
	}
	c := x.cache()
	if len(r.Outputs) > 0 {
		ok, err := c.RestoreMapped(ctx, r, pa.placer(stale))
		if err != nil || !ok {
			return false, false, err
		}
	}
	for _, o := range pa.Outputs {
		info := outs[o.Name]
		if !stale[o.Name] || info.Content == absent {
			continue
		}
		if out, ok := r.Outputs[recPacked+o.Name]; ok {
			rd, err := c.OpenBlob(out.Blob)
			if err != nil {
				return false, false, nil
			}
			err = unpackTree(rd, info.Path)
			if cerr := rd.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				x.m.logf("action %s: output %s: unpack: %v", pa.ID, o.Name, err)
				_ = os.RemoveAll(info.Path)
				return false, false, nil
			}
			continue
		}
		if o.Kind == "dir" {
			if err := os.MkdirAll(info.Path, 0o755); err != nil {
				return false, false, err
			}
		}
		if out, ok := r.Outputs[recLinks+o.Name]; ok {
			if err := x.makeLinks(out.Blob, info.Path); err != nil {
				x.m.logf("action %s: output %s: links: %v", pa.ID, o.Name, err)
				_ = os.RemoveAll(info.Path)
				return false, false, nil
			}
		}
		if info.Rooted {
			if err := here.localize(info.Path); err != nil {
				return false, false, fmt.Errorf("output %s: %w", o.Name, err)
			}
		}
	}
	// On Windows a file laid down takes its folder's rights: a report is its owner's alone again.
	err = eachReport(pa, outs, func(o protocol.OutputDecl, masks bool, file string) error {
		if !masks || !stale[o.Name] {
			return nil
		}
		return osfile.OwnerOnly(file)
	})
	return err == nil, err == nil, err
}

// makeLinks makes the links a "@links/" blob lists under root, after the output's files were laid
// down. A record that breaks what collect writes was not written by it (a crafted or corrupt cache
// entry) and is refused before any link is made: a link's path must be a safe relative path that
// is no other link's on a case-insensitive file system; its target relative, and, resolved inside
// the tree with every listed link followed, never above root (linksStayInside). Each link is then
// made only where nothing is (no file laid down there, under any case), with no link or file on
// its way from root (osfile.LinkOnTheWay): nothing is written through one.
func (x *Executor) makeLinks(d cas.Digest, root string) error {
	b, err := x.cache().ReadBlob(d)
	if err != nil {
		return err
	}
	return makeLinksFrom(b, root)
}

// makeLinksFrom is makeLinks over the blob's bytes b.
func makeLinksFrom(b []byte, root string) error {
	links := map[string]string{}
	var lines []string
	for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		if line == "" {
			continue
		}
		rel, target, ok := strings.Cut(line, "\x00")
		if !ok || !action.IsSafeRelative(rel) || target == "" {
			return fmt.Errorf("bad link line %q", line)
		}
		links[rel] = target
		lines = append(lines, line)
	}
	if err := linksStayInside(links); err != nil {
		return err
	}
	return makeLinksAs(lines, root)
}

// makeLinksAs makes the links of lines ("<rel>\x00<target>", or with "\x00junction" a Windows
// directory junction, its target relative to the link) under root, in order, once checked: a
// link's path must be a safe relative path that is no other link's on a case-insensitive file
// system, and each is made only where nothing is (no file laid down there, under any case), with
// no link or file on its way from root (osfile.LinkOnTheWay): nothing is written through one.
func makeLinksAs(lines []string, root string) error {
	var names action.FoldSet
	type link struct{ rel, target, kind string }
	order := make([]link, 0, len(lines))
	for _, line := range lines {
		rel, rest, _ := strings.Cut(line, "\x00")
		target, kind, _ := strings.Cut(rest, "\x00")
		if !action.IsSafeRelative(rel) || target == "" || (kind != "" && kind != shapeJunction) {
			return fmt.Errorf("bad link line %q", line)
		}
		if prev, ok := names.Add(rel, false); !ok {
			return fmt.Errorf("links %q and %q are one path on a case-insensitive file system, or one lies under the other", prev, rel)
		}
		order = append(order, link{rel, target, kind})
	}
	dirs := map[string]map[string]string{} // a directory's entries by folded name, as links are made
	for _, l := range order {
		p := filepath.Join(root, filepath.FromSlash(l.rel))
		if way := osfile.LinkOnTheWay(root, p, true, nil); way != "" {
			return fmt.Errorf("link %s: %s is already there, or a link or file is on its way", l.rel, way)
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		parent := filepath.Dir(p)
		here, ok := dirs[parent]
		if !ok {
			here = map[string]string{}
			ents, _ := os.ReadDir(parent)
			for _, e := range ents {
				here[action.FoldName(e.Name())] = e.Name()
			}
			dirs[parent] = here
		}
		base := action.FoldName(filepath.Base(p))
		if other, ok := here[base]; ok {
			return fmt.Errorf("link %s: %s is already there", l.rel, other)
		}
		var err error
		if l.kind == shapeJunction && runtime.GOOS == "windows" {
			err = osfile.MakeJunction(filepath.Join(parent, filepath.FromSlash(l.target)), p)
		} else {
			err = os.Symlink(filepath.FromSlash(l.target), p)
		}
		if err != nil {
			return err
		}
		here[base] = filepath.Base(p)
	}
	return nil
}

// byMarker reports whether output o is a store digest directory judged by its marker: its digest
// is the marker's.
func byMarker(o protocol.OutputDecl) bool { return o.Store == protocol.StoreDigest && o.Marker != "" }

// currentOne reports whether output decl is on disk with its recorded digest o.
func (pa *PlannedAction) currentOne(decl protocol.OutputDecl, o OutputInfo) bool {
	if byMarker(decl) && o.Content != absent {
		return markerDigest(pa.markerPath(decl)) == o.Content
	}
	if o.Content == absent {
		_, err := os.Lstat(o.Path)
		return err != nil
	}
	d, _, err := digestPath(o.Path)
	return err == nil && d == o.Content
}

// collect digests the declared outputs and their interfaces, and says what the cache keeps. The
// files of a marked output go into the cache as they are read.
func collect(ctx context.Context, pa *PlannedAction, outs map[string]OutputInfo, produced []protocol.ProducedOutput, into keeping) (storedOutputs, error) {
	st := storedOutputs{here: into.here, files: map[string]action.File{}, rooted: map[string]action.File{}, packed: map[string]string{}, links: map[string][]string{}, trees: map[string]bundle.Saved{}, plain: true}
	reported := map[string]protocol.ProducedOutput{}
	for _, p := range produced {
		reported[p.Name] = p
	}
	for _, o := range pa.Outputs {
		if pa.detached(o.Name) {
			continue // kept apart (detached.go)
		}
		info := outs[o.Name]
		fi, err := os.Stat(info.Path)
		missing := err != nil || (o.Kind == "dir" && fi.IsDir() && emptyDir(info.Path) && reported[o.Name].Absent)
		if missing || reported[o.Name].Absent {
			if !o.Optional {
				return st, fmt.Errorf("%s did not write its output %s (%s)", pa.ID, o.Name, o.Path)
			}
			if !inPlace(o) {
				_ = os.RemoveAll(info.Path)
			}
			info.Content = absent
			if o.Store == protocol.StoreMarked {
				info.Marker = markerDigest(pa.markerPath(o))
			}
			outs[o.Name] = info
			continue
		}
		if fi.IsDir() != (o.Kind == "dir") {
			return st, fmt.Errorf("%s: output %s is declared a %s", pa.ID, o.Name, o.Kind)
		}
		if o.Store == protocol.StoreMarked {
			if err := collectMarked(ctx, pa, o, &info, &st, into); err != nil {
				return st, err
			}
			outs[o.Name] = info
			continue
		}
		if byMarker(o) {
			info.Content = markerDigest(pa.markerPath(o))
			outs[o.Name] = info
			continue
		}
		for _, s := range o.Scratch {
			p := filepath.Join(info.Path, filepath.FromSlash(s))
			if err := JudgeOutputPath(pa.ID+": output "+o.Name, p, false, nil, info.Path); err != nil {
				return st, err
			}
			if err := os.RemoveAll(p); err != nil {
				return st, err
			}
		}
		d, files, links, err := digestTree(info.Path)
		if err != nil {
			return st, err
		}
		var kept map[string]cas.Digest // the files kept in another form than they are on disk
		if pa.isReport(o.Name) && o.Store != protocol.StorePacked {
			if d, kept, err = into.here.digestReport(info.Path); err != nil {
				return st, err
			}
			info.Rooted = len(kept) > 0
		}
		info.Content = d
		outs[o.Name] = info
		switch o.Store {
		case protocol.StoreDigest:
		case protocol.StorePacked:
			st.packed[o.Name] = info.Path
			st.plain = false
		default:
			if len(links) > 0 {
				st.links[o.Name] = links
				st.plain = false
			}
			base := pa.outputBase(o.Base)
			pre := ""
			switch o.Base {
			case protocol.BaseMember:
				pre, st.plain = recMember, false
			case protocol.BaseWorkspace:
				pre, st.plain = recWS, false
			}
			for _, f := range files {
				rel, err := filepath.Rel(base, f.Path)
				if err != nil {
					return st, err
				}
				if sum, ok := kept[f.Path]; ok {
					f.Sum, st.plain = sum, false
					st.rooted[pre+filepath.ToSlash(rel)] = f
					continue
				}
				st.files[pre+filepath.ToSlash(rel)] = f
			}
		}
	}
	for _, o := range pa.Outputs {
		if o.Interface == nil {
			continue
		}
		info := outs[o.Name]
		switch o.Interface.From {
		case "self":
			info.Interface = info.Content
		case "output":
			info.Interface = outs[o.Interface.Output].Content
		case "reported":
			info.Interface = strings.TrimPrefix(reported[o.Name].InterfaceDigest, "sha256:")
			if info.Interface == "" || strings.ContainsAny(info.Interface, " \t\r\n") {
				return st, fmt.Errorf("%s: output %s declares a reported interface the worker did not report", pa.ID, o.Name)
			}
		}
		outs[o.Name] = info
	}
	return st, nil
}

// store puts a run's outputs in the cache under spec.
func (x *Executor) store(ctx context.Context, pa *PlannedAction, spec action.Spec, outs map[string]OutputInfo, st storedOutputs) error {
	c := x.cache()
	if st.refused != nil {
		return st.refused
	}
	if len(st.files)+len(st.rooted)+len(st.packed)+len(st.links)+len(st.trees) == 0 {
		_, err := c.StoreVerdict(ctx, spec)
		return err
	}
	if st.plain {
		files := make([]action.File, 0, len(st.files))
		for _, f := range st.files {
			files = append(files, f)
		}
		sortFiles(files)
		_, err := c.StoreFiles(ctx, spec, pa.OutDir, files)
		return err
	}
	blobs := map[string]cas.Digest{}
	for _, name := range slices.Sorted(maps.Keys(st.rooted)) {
		f := st.rooted[name]
		pr, pw := io.Pipe()
		go func() { _, err := st.here.writePortable(pw, f.Path); pw.CloseWithError(err) }()
		d, _, err := c.PutBlob(pr)
		_ = pr.Close()
		if err != nil {
			return fmt.Errorf("output %s: %w", name, err)
		}
		if d != f.Sum {
			return fmt.Errorf("output %s changed while it was stored", name)
		}
		blobs[name] = d
	}
	for _, name := range slices.Sorted(maps.Keys(st.packed)) {
		root := st.packed[name]
		pr, pw := io.Pipe()
		keep := false
		for _, o := range pa.Outputs {
			keep = keep || o.Name == name && o.KeepTimes
		}
		go func() { pw.CloseWithError(packTree(root, pw, keep)) }()
		d, _, err := c.PutBlob(pr)
		_ = pr.Close()
		if err != nil {
			return fmt.Errorf("output %s: pack: %w", name, err)
		}
		// The archive is what the key promises only if the tree did not move while it was read.
		if now, _, _, err := digestTree(root); err != nil || now != outs[name].Content {
			return fmt.Errorf("output %s changed while it was packed", name)
		}
		blobs[recPacked+name] = d
	}
	for _, name := range slices.Sorted(maps.Keys(st.links)) {
		d, _, err := c.PutBlob(strings.NewReader(strings.Join(st.links[name], "\n") + "\n"))
		if err != nil {
			return fmt.Errorf("output %s: links: %w", name, err)
		}
		blobs[recLinks+name] = d
	}
	for _, name := range slices.Sorted(maps.Keys(st.trees)) {
		tree := st.trees[name]
		d, err := c.PutBytes(tree.Index)
		if err != nil {
			return fmt.Errorf("output %s: index: %w", name, err)
		}
		blobs[recIndex+name] = d
		for i, d := range tree.Blobs {
			blobs[bundleName(name, i)] = d
		}
	}
	_, err := c.StoreMixed(ctx, spec, st.files, blobs)
	return err
}

// ToolchainActivator is implemented by a ToolchainResolver that knows what an install of a kind
// contributes to a process environment (the kind's descriptor's activate). Without it, actions'
// toolchains change no environment.
type ToolchainActivator interface {
	Activation(ctx context.Context, kind, home string) (protocol.EnvActivation, error)
}

// activation is what the action's toolchains (its toolchain, then its tools) contribute to its
// processes' environment; nil when nothing.
func (x *Executor) activation(ctx context.Context, pa *PlannedAction) (*protocol.EnvActivation, error) {
	act, ok := x.m.cfg.Toolchains.(ToolchainActivator)
	if !ok {
		return nil, nil
	}
	var tokens []string
	if pa.Toolchain != "" {
		tokens = append(tokens, pa.Toolchain)
	}
	tokens = append(tokens, pa.Tools...)
	var envs []toolchain.Env
	for _, t := range tokens {
		tc, err := action.ParseToolchain(t)
		if err != nil {
			return nil, err
		}
		home, err := x.m.resolveToolchain(x.withJobEnv(ctx), t)
		if err != nil {
			return nil, fmt.Errorf("%s: toolchain %s: %w", pa.ID, t, err)
		}
		a, err := act.Activation(ctx, tc.Kind, home)
		if err != nil {
			return nil, fmt.Errorf("%s: toolchain %s: %w", pa.ID, t, err)
		}
		envs = append(envs, toolchain.Env{PathPrepend: a.Path, Set: a.Set, Unset: a.Unset})
	}
	return envActivation(toolchain.MergeEnv(envs...)), nil
}

// homeActivation is what the install of kind at home contributes to the environment of a process
// that runs on it (a host or a worker); nil when nothing, or when it cannot be told (logged).
func (m *Manager) homeActivation(ctx context.Context, kind, home string) *protocol.EnvActivation {
	act, ok := m.cfg.Toolchains.(ToolchainActivator)
	if !ok || kind == "" || home == "" {
		return nil
	}
	a, err := act.Activation(ctx, kind, home)
	if err != nil {
		m.logf("toolchain %s at %s: activation: %v", kind, home, err)
		return nil
	}
	return envActivation(toolchain.Env{PathPrepend: a.Path, Set: a.Set, Unset: a.Unset})
}

func envActivation(e toolchain.Env) *protocol.EnvActivation {
	if len(e.PathPrepend)+len(e.Set)+len(e.Unset) == 0 {
		return nil
	}
	return &protocol.EnvActivation{Path: e.PathPrepend, Set: e.Set, Unset: e.Unset}
}

// applyActivation is environ with a applied (PATH entries in front, variables set and removed).
func applyActivation(environ []string, a *protocol.EnvActivation) []string {
	if a == nil {
		return environ
	}
	return toolchain.Env{PathPrepend: a.Path, Set: a.Set, Unset: a.Unset}.Apply(environ, runtime.GOOS)
}

// GraphReports are the names of the action's outputs that hold a report in protocol.ReportGraph
// (exact graph facts), in declaration order. They are kept apart from the action's record
// (detached.go).
func (pa *PlannedAction) GraphReports() []string {
	var out []string
	for _, o := range pa.Outputs {
		if pa.detached(o.Name) {
			out = append(out, o.Name)
		}
	}
	return out
}
