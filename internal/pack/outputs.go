package pack

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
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
//   - store "digest": nothing recorded but the digest (DERIVED content:<name>).
//
// jkd owns a declared output: it clears it before the action runs (unless store digest, which the
// tool updates in place), restores it on a hit unless it is already current, and touches it at no
// other time. Every output's path is checked, before it is cleared or restored, to resolve inside
// its base: a link in its parents cannot point a removal outside the tree.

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

// contained checks that output o's path resolves inside its base: its nearest existing ancestor,
// links followed, lies under the base's own resolved path.
func (pa *PlannedAction) contained(o protocol.OutputDecl) error {
	base := pa.outputBase(o.Base)
	if base == "" {
		return fmt.Errorf("%s: output %s is relative to the workspace root, and jkd has none", pa.ID, o.Name)
	}
	rb, err := filepath.EvalSymlinks(base)
	if err != nil {
		if os.IsNotExist(err) && o.Base == "" {
			return nil // the output directory is made below
		}
		return fmt.Errorf("%s: output %s: %w", pa.ID, o.Name, err)
	}
	p := filepath.Dir(pa.outputPath(o))
	for {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			if r != rb && !strings.HasPrefix(r, rb+string(filepath.Separator)) {
				return fmt.Errorf("%s: output %s (%s) resolves to %s, outside %s", pa.ID, o.Name, o.Path, r, rb)
			}
			return nil
		}
		parent := filepath.Dir(p)
		if parent == p || len(p) <= len(base) {
			return nil
		}
		p = parent
	}
}

// storedOutputs is what a run's outputs put in the cache: files by record name, the paths of
// outputs packed whole and the link lists of trees with links, by output name.
type storedOutputs struct {
	files  map[string]string
	packed map[string]string
	links  map[string][]string
	// plain: every file is under the member's output directory (StoreFiles' fast path).
	plain bool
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
		if strings.HasPrefix(rel, recPacked) || strings.HasPrefix(rel, recLinks) {
			return "" // unpacked, or linked, by the caller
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
	for _, o := range pa.Outputs {
		if !currentOne(outs[o.Name]) {
			if o.Store == protocol.StoreDigest {
				return false, false, nil
			}
			stale[o.Name] = true
		}
	}
	if len(stale) == 0 {
		return false, true, nil
	}
	for _, o := range pa.Outputs {
		if !stale[o.Name] {
			continue
		}
		if err := pa.contained(o); err != nil {
			return false, false, err
		}
		_ = os.RemoveAll(outs[o.Name].Path)
	}
	c := x.m.cfg.Cache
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
	}
	return true, true, nil
}

// makeLinks makes the links a "@links/" blob lists under root. A link's path is a safe relative
// path, and nothing may already be there (a file laid down, a link made twice): a record that
// says otherwise was not written by collect.
func (x *Executor) makeLinks(d cas.Digest, root string) error {
	rd, err := x.m.cfg.Cache.OpenBlob(d)
	if err != nil {
		return err
	}
	b, err := io.ReadAll(rd)
	if cerr := rd.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		if line == "" {
			continue
		}
		rel, target, ok := strings.Cut(line, "\x00")
		if !ok || !action.IsSafeRelative(rel) || target == "" {
			return fmt.Errorf("bad link line %q", line)
		}
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.Symlink(filepath.FromSlash(target), p); err != nil {
			return err
		}
	}
	return nil
}

// currentOne reports whether an output on disk already has its recorded digest.
func currentOne(o OutputInfo) bool {
	if o.Content == absent {
		_, err := os.Lstat(o.Path)
		return err != nil
	}
	d, _, err := digestPath(o.Path)
	return err == nil && d == o.Content
}

// collect digests the declared outputs and their interfaces, and says what the cache keeps.
func collect(pa *PlannedAction, outs map[string]OutputInfo, produced []protocol.ProducedOutput) (storedOutputs, error) {
	st := storedOutputs{files: map[string]string{}, packed: map[string]string{}, links: map[string][]string{}, plain: true}
	reported := map[string]protocol.ProducedOutput{}
	for _, p := range produced {
		reported[p.Name] = p
	}
	for _, o := range pa.Outputs {
		info := outs[o.Name]
		fi, err := os.Stat(info.Path)
		missing := err != nil || (o.Kind == "dir" && fi.IsDir() && emptyDir(info.Path) && reported[o.Name].Absent)
		if missing || reported[o.Name].Absent {
			if !o.Optional {
				return st, fmt.Errorf("%s did not write its output %s (%s)", pa.ID, o.Name, o.Path)
			}
			if o.Store != protocol.StoreDigest {
				_ = os.RemoveAll(info.Path)
			}
			info.Content = absent
			outs[o.Name] = info
			continue
		}
		if fi.IsDir() != (o.Kind == "dir") {
			return st, fmt.Errorf("%s: output %s is declared a %s", pa.ID, o.Name, o.Kind)
		}
		d, files, links, err := digestTree(info.Path)
		if err != nil {
			return st, err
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
				rel, err := filepath.Rel(base, f)
				if err != nil {
					return st, err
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
	c := x.m.cfg.Cache
	if len(st.files)+len(st.packed)+len(st.links) == 0 {
		_, err := c.StoreVerdict(ctx, spec)
		return err
	}
	if st.plain {
		files := make([]string, 0, len(st.files))
		for _, f := range st.files {
			files = append(files, f)
		}
		slices.Sort(files)
		_, err := c.StoreFiles(ctx, spec, pa.OutDir, files)
		return err
	}
	blobs := map[string]cas.Digest{}
	for _, name := range sortedKeys(st.packed) {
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
	for _, name := range sortedKeys(st.links) {
		d, _, err := c.PutBlob(strings.NewReader(strings.Join(st.links[name], "\n") + "\n"))
		if err != nil {
			return fmt.Errorf("output %s: links: %w", name, err)
		}
		blobs[recLinks+name] = d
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
		home, err := x.m.resolveToolchain(ctx, t)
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

// GraphReports are the absolute paths of the action's outputs that hold a report in
// protocol.ReportGraph (exact graph facts), in declaration order.
func (pa *PlannedAction) GraphReports() []string {
	var out []string
	for _, r := range pa.Reports {
		if r.Format != protocol.ReportGraph {
			continue
		}
		for _, o := range pa.Outputs {
			if o.Name == r.Output {
				out = append(out, pa.outputPath(o))
			}
		}
	}
	return out
}
