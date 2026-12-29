package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// The project/* family (protocol/project.go): templates, a new project, template lint and an
// import, each answered by a pack. jkd picks the pack from the descriptors (no host starts to
// choose), gives it a directory that need not be a workspace yet, and keeps the neutral half
// itself: where a new project goes, whether a workspace above takes it as a member, and the edit
// that lists it there.

// noWorkspaceError is a directory in no workspace or project: the error a caller may answer by
// working outside one (project/new, project/import), unlike a manifest that does not load.
type noWorkspaceError struct{ err *workspace.Error }

func (e *noWorkspaceError) Error() string { return e.err.Error() }
func (e *noWorkspaceError) Unwrap() error { return e.err }

// managerFor is the pack manager that serves dir: its workspace's, else one rooted at dir itself,
// kept beside the workspaces (a workspace later found at dir takes it over).
func (p *Pipeline) managerFor(dir string) (*pack.Manager, error) {
	e, _, err := p.workspace(dir)
	if err == nil {
		_, m := e.current()
		return m, nil
	}
	// A directory with the files of several packs, or build files of several tools that the wrapper
	// rule does not decide, is to the project verbs one with no workspace yet: what decides it is the
	// jk.toml they write.
	var nw *noWorkspaceError
	var tc *workspace.ToolChoiceError
	if !errors.As(err, &nw) && !errors.As(err, &tc) {
		return nil, err
	}
	return p.managerAt(filepath.Clean(dir))
}

// Serves says whether a loaded pack's descriptor lists method.
func (p *Pipeline) Serves(method string) bool { return len(p.packsServing(method)) > 0 }

// packsServing are the loaded packs whose descriptor lists method, in load order.
func (p *Pipeline) packsServing(method string) []protocol.Descriptor {
	var out []protocol.Descriptor
	for _, d := range p.descs {
		if slices.Contains(d.Methods, method) {
			out = append(out, d)
		}
	}
	return out
}

// callPack calls method of packName's host.
//
// The asker's environment is carried on ctx (asked) by each project/* method, as a job's:
// the pack host is started on a toolchain its homes name (toolchain.Hints) and fetched from the
// release site it names (packDir), whichever step starts it first. The pack answers in it too: it
// asks for it (job/env), as for any other request of its.
func (p *Pipeline) callPack(ctx context.Context, mgr *pack.Manager, packName, method string, params, result any) error {
	h, err := mgr.Host(packName)
	if err != nil {
		return err
	}
	return h.Call(ctx, method, params, result)
}

// asked is ctx of a question or an edit asked with env, by one that wants no network when offline:
// what starts a pack's host reads both (packDir, bootHost).
func asked(ctx context.Context, env map[string]string, offline bool) context.Context {
	ctx = pack.WithJobEnv(ctx, env)
	if offline {
		ctx = pack.WithOffline(ctx)
	}
	return ctx
}

// ProjectTemplates answers project/templates: every serving pack's templates, each tagged with
// its pack.
func (p *Pipeline) ProjectTemplates(ctx context.Context, in protocol.TemplatesParams) (protocol.TemplatesResult, error) {
	ctx, in.Env = asked(ctx, in.Env, in.Offline), nil
	out := protocol.TemplatesResult{Templates: []protocol.TemplateInfo{}}
	packs := p.packsServing("project/templates")
	if len(packs) == 0 {
		return out, fmt.Errorf("no pack loaded here ships templates (%s)", strings.Join(p.Packs(), ", "))
	}
	dir := in.Dir
	if dir == "" {
		dir, _ = os.Getwd()
	}
	mgr, err := p.managerFor(dir)
	if err != nil {
		return out, err
	}
	for _, d := range packs {
		var r protocol.TemplatesResult
		if err := p.callPack(ctx, mgr, d.Pack, "project/templates", in, &r); err != nil {
			return out, err
		}
		for _, t := range r.Templates {
			t.Pack = d.Pack
			out.Templates = append(out.Templates, t)
		}
	}
	return out, nil
}

// ProjectNew answers project/new. The target is absent or empty; the nearest jk.toml above it (up
// to a repository's top, the home directory or a ceiling; a group root does not count) is the
// project it joins as a member, unless NoMember. The pack renders the template into the target;
// jkd then lists the member in the root's [workspace] members.
func (p *Pipeline) ProjectNew(ctx context.Context, in protocol.NewProjectParams) (_ protocol.NewProjectResult, err error) {
	held := p.askerSecrets(in.Env)
	defer func() { err = maskedError(held, err) }()
	ctx, in.Env = asked(ctx, in.Env, in.Offline), nil
	var out protocol.NewProjectResult
	if in.Target == "" || !filepath.IsAbs(in.Target) {
		return out, fmt.Errorf("project/new: target must be an absolute directory, got %q", in.Target)
	}
	target := filepath.Clean(in.Target)
	if _, err := os.Stat(filepath.Join(target, workspace.ManifestName)); err == nil {
		return out, fmt.Errorf("%s already holds a project (%s)", target, workspace.ManifestName)
	}
	if ents, err := os.ReadDir(target); err == nil && len(ents) > 0 && !in.DryRun {
		return out, fmt.Errorf("%s is not empty: a new project goes into an empty or new directory", target)
	}
	packName, err := p.templatePack(ctx, filepath.Dir(target), in)
	if err != nil {
		return out, err
	}
	root := ""
	if !in.NoMember {
		root = joinedRoot(target, p.getenv)
	}
	in.Standalone = root == ""
	var mgr *pack.Manager
	if root != "" {
		if mgr, err = p.managerFor(root); err != nil && listsMember(root, target) {
			// The root does not load while a member it lists is missing: the one made here.
			mgr, err = p.managerAt(root)
		}
	} else {
		mgr, err = p.managerFor(filepath.Dir(target))
	}
	if err != nil {
		return out, err
	}
	params := in
	params.NoMember = false
	if err := p.callPack(ctx, mgr, packName, "project/new", params, &out); err != nil {
		return out, err
	}
	out.Pack = packName
	if out.Dir == "" {
		out.Dir = target
	}
	if root == "" || in.DryRun {
		return out, nil
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return out, err
	}
	rel = filepath.ToSlash(rel)
	manifest := filepath.Join(root, workspace.ManifestName)
	text, err := os.ReadFile(manifest)
	if err != nil {
		return out, err
	}
	edited, err := workspace.AddMember(string(text), rel)
	if err != nil {
		return out, fmt.Errorf("%s was made, but listing it in %s failed: %w", target, manifest, err)
	}
	if edited != string(text) {
		mode := os.FileMode(0o644)
		if fi, err := os.Stat(manifest); err == nil {
			mode = fi.Mode().Perm()
		}
		if err := cas.WriteFileAtomic(manifest, []byte(edited), mode); err != nil {
			return out, err
		}
	}
	out.Workspace, out.Member = root, rel
	return out, nil
}

// listsMember says whether root's manifest lists the directory target as a member already, by name
// or by a pattern.
func listsMember(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	text, err := os.ReadFile(filepath.Join(root, workspace.ManifestName))
	if err != nil {
		return false // the load that failed says why
	}
	edited, err := workspace.AddMember(string(text), filepath.ToSlash(rel))
	return err == nil && edited == string(text)
}

// templatePack is the pack that renders in's template: the one serving project/new, or, with
// several, the one whose templates are in in.Lang (or hold in.Template).
func (p *Pipeline) templatePack(ctx context.Context, dir string, in protocol.NewProjectParams) (string, error) {
	packs := p.packsServing("project/new")
	switch len(packs) {
	case 0:
		return "", fmt.Errorf("no pack loaded here makes projects from templates (%s)", strings.Join(p.Packs(), ", "))
	case 1:
		return packs[0].Pack, nil
	}
	ts, err := p.ProjectTemplates(ctx, protocol.TemplatesParams{Dir: dir, Lang: in.Lang, Offline: in.Offline})
	if err != nil {
		return "", err
	}
	var hit []string
	for _, t := range ts.Templates {
		if (in.Template == "" || t.ID == in.Template || t.Name == in.Template) && !slices.Contains(hit, t.Pack) {
			hit = append(hit, t.Pack)
		}
	}
	if len(hit) == 1 {
		return hit[0], nil
	}
	var names []string
	for _, d := range packs {
		names = append(names, d.Pack)
	}
	if len(hit) == 0 {
		return "", fmt.Errorf("no pack has the template %q%s (packs with templates: %s)", in.Template, langNote(in.Lang), strings.Join(names, ", "))
	}
	return "", fmt.Errorf("the packs %s each have a template %q: say which language with --lang", strings.Join(hit, " and "), in.Template)
}

func langNote(lang string) string {
	if lang == "" {
		return ""
	}
	return " in " + lang
}

// existing is the nearest directory at or above dir that exists.
func existing(dir string) string {
	for {
		if _, err := os.Stat(dir); err == nil || filepath.Dir(dir) == dir {
			return dir
		}
		dir = filepath.Dir(dir)
	}
}

// joinedRoot is the directory of the nearest jk.toml above target that a new project there joins
// as a member, or "": the climb stops after a directory holding .git (a repository's top), at the
// home directory and at the JK_CEILING_DIRECTORIES; a group root ([workspaces]) takes no member
// this way, nor does a jk.toml that belongs to another user.
func joinedRoot(target string, getenv func(string) string) string {
	home, _ := os.UserHomeDir()
	ceilings := workspace.Ceilings(getenv("JK_CEILING_DIRECTORIES"))
	for dir := filepath.Dir(target); ; {
		if slices.Contains(ceilings, dir) {
			return ""
		}
		manifest := filepath.Join(dir, workspace.ManifestName)
		if _, err := os.Stat(manifest); err == nil {
			if workspace.DeclaresGroup(dir) || osfile.ForeignOwner(manifest, existing(target)) != "" {
				return ""
			}
			return dir
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return ""
		}
		if home != "" && dir == filepath.Clean(home) {
			return ""
		}
		up := filepath.Dir(dir)
		if up == dir {
			return ""
		}
		dir = up
	}
}

// ProjectLint answers project/lint: every serving pack's lint over the paths, joined.
func (p *Pipeline) ProjectLint(ctx context.Context, in protocol.TemplateLintParams) (protocol.TemplateLintResult, error) {
	ctx, in.Env = asked(ctx, in.Env, in.Offline), nil
	var out protocol.TemplateLintResult
	packs := p.packsServing("project/lint")
	if len(packs) == 0 {
		return out, fmt.Errorf("no pack loaded here lints templates (%s)", strings.Join(p.Packs(), ", "))
	}
	mgr, err := p.managerFor(in.Dir)
	if err != nil {
		return out, err
	}
	for _, d := range packs {
		var r protocol.TemplateLintResult
		if err := p.callPack(ctx, mgr, d.Pack, "project/lint", in, &r); err != nil {
			return out, err
		}
		out.Checked += r.Checked
		out.Failures = append(out.Failures, r.Failures...)
	}
	return out, nil
}

// ProjectImport answers project/import: the source is the file given, else the first file in Dir
// that a pack's descriptor gives the role "import" (in the order its patterns are declared), of
// the tool the directory builds with where it holds several tools' build files; that pack imports
// it.
func (p *Pipeline) ProjectImport(ctx context.Context, in protocol.ImportParams) (_ protocol.ImportResult, err error) {
	var out protocol.ImportResult
	held := p.askerSecrets(in.Env)
	defer func() { err = maskedError(held, err) }()
	ctx, in.Env = asked(ctx, in.Env, in.Offline), nil
	packName, source, err := p.importer(in)
	if err != nil {
		return out, err
	}
	in.Source = source
	mgr, err := p.managerForImport(in, source)
	if err != nil {
		return out, err
	}
	defer p.settleOutputRoot(mgr)
	mark := p.net.mark()
	if err := p.callPack(ctx, mgr, packName, "project/import", in, &out); err != nil {
		return out, err
	}
	out.Network = p.net.since(mark)
	if said := trafficNotes(out.Network); out.Exit != 0 {
		out.Issues = append(out.Issues, said...) // it may be why the import stopped
	} else {
		out.Notes = append(out.Notes, said...)
	}
	out.Pack, out.Source = packName, source
	return secrets.Masked(held, out)
}

// maskedError is err with no secret of held and no URL's login in what it says.
func maskedError(held *secrets.Set, err error) error {
	if err == nil {
		return nil
	}
	text := err.Error()
	var re *rpc.Error
	if errors.As(err, &re) {
		text = re.Message
	}
	said := secrets.WithoutLogins(held.String(text))
	if said == text {
		return err
	}
	if re == nil {
		return errors.New(said)
	}
	masked := *re
	masked.Message = said
	return &masked
}

// askerSecrets is what of env must be in no answer, log or record: the values of its variables whose
// names say they are secret, and its proxies' logins. The tool an import runs may print either.
func (p *Pipeline) askerSecrets(env map[string]string) *secrets.Set {
	set := p.cfg.Held.Part()
	var values []string
	for k, v := range env {
		if secrets.LooksSecret(k) || secrets.Own(k) {
			values = append(values, secrets.Of(k, v)...)
		}
	}
	home, _ := os.UserHomeDir()
	set.Add(secrets.OutsidePaths(values, home, p.cfg.Home), nil)
	set.Add(netproxy.Logins(env))
	return set
}

// managerForImport is the pack manager an import of source runs on. An import that writes the
// jk.toml of the directory it reads, where there is none yet, moves that workspace's output tree
// from under the home to <root>/target (workspace.OutputDir), so the first build after it found its
// manager planning under the old tree, replaced it and restarted its pack hosts: the import's JVM,
// with the classes it loaded and compiled and the documents it read, was dropped, and the build
// resolved on a cold one (JK-T5W0C). Such an import runs on a manager planning under the
// tree the workspace will have, so the build that follows finds it current and keeps its hosts, as
// the runtime-hosts principle asks. An import that writes no jk.toml after all (it failed) is
// followed by settleOutputRoot, which puts the workspace back on a manager under its own tree.
func (p *Pipeline) managerForImport(in protocol.ImportParams, source string) (*pack.Manager, error) {
	dir := filepath.Dir(source)
	mgr, err := p.managerFor(dir)
	if err != nil || in.DryRun || p.cfg.Home == "" {
		return mgr, err
	}
	manifest := filepath.Join(dir, workspace.ManifestName)
	if in.Out != "" && filepath.Clean(in.Out) != manifest {
		return mgr, nil
	}
	if _, err := os.Stat(manifest); err == nil {
		return mgr, nil
	}
	root := osfile.RealPath(dir)
	want := filepath.Join(root, workspace.OutputDirName)
	if mgr.OutputRoot() == want {
		return mgr, nil
	}
	e := p.entryOf(mgr)
	if e == nil || osfile.RealPath(e.root) != root {
		// dir is a member of a workspace rooted above it: its jk.toml does not move the root's tree.
		return mgr, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.mgr != mgr {
		return e.mgr, nil
	}
	next, inproc, err := p.newManagerOut(e.root, filepath.Join(e.root, workspace.OutputDirName))
	if err != nil {
		return mgr, nil
	}
	next.InheritRaised(mgr)
	p.retireManager(e, mgr)
	e.mgr, e.inproc = next, inproc
	return next, nil
}

// entryOf is the workspace entry mgr serves, or nil when it serves none any more.
func (p *Pipeline) entryOf(mgr *pack.Manager) *wsEntry {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, w := range p.workspaces {
		if _, m := w.current(); m == mgr {
			return w
		}
	}
	return nil
}

// settleOutputRoot replaces mgr, while it is its workspace's manager and plans under another tree
// than the workspace has (an import that wrote no jk.toml after all), by one planning under the
// workspace's own (workspace.OutputDir).
func (p *Pipeline) settleOutputRoot(mgr *pack.Manager) {
	e := p.entryOf(mgr)
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.mgr != mgr || mgr.OutputRoot() == p.outputDir(e.root) {
		return
	}
	next, inproc, err := p.newManager(e.root)
	if err != nil {
		return
	}
	next.InheritRaised(mgr)
	p.retireManager(e, mgr)
	e.mgr, e.inproc = next, inproc
}

// importer is the pack and the file an import reads.
func (p *Pipeline) importer(in protocol.ImportParams) (string, string, error) {
	var cands []importCand
	for _, d := range p.packsServing("project/import") {
		for _, nf := range d.NativeFiles {
			if nf.Role == workspace.RoleImport {
				cands = append(cands, importCand{d.Pack, nf.Pattern})
			}
		}
	}
	if len(cands) == 0 {
		return "", "", fmt.Errorf("no pack loaded here imports another tool's build (%s)", strings.Join(p.Packs(), ", "))
	}
	if in.Source != "" {
		src := in.Source
		if !filepath.IsAbs(src) {
			src = filepath.Join(in.Dir, src)
		}
		if _, err := os.Stat(src); err != nil {
			return "", "", fmt.Errorf("import: %w", err)
		}
		base := filepath.Base(src)
		for _, c := range cands {
			if ok, _ := filepath.Match(c.pattern, base); ok {
				return c.pack, src, nil
			}
		}
		return "", "", fmt.Errorf("no pack imports %s (it imports %s)", base, patterns(cands))
	}
	ents, err := os.ReadDir(in.Dir)
	if err != nil {
		return "", "", err
	}
	var names []string
	for _, e := range ents {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	// Reversed, so build.gradle.kts comes before build.gradle, as jk's import tries them.
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	first := func(among []string) (string, string) {
		for _, c := range cands {
			for _, n := range names {
				if ok, _ := filepath.Match(c.pattern, n); ok && (among == nil || slices.Contains(among, n)) {
					return c.pack, n
				}
			}
		}
		return "", ""
	}
	// Build files of several tools: the import reads the one the directory builds with (the
	// wrapper rule, workspace.BuildTool); where that rule picks none, the person names the file.
	_, files, err := p.claims.BuildTool(in.Dir)
	if tc := (*workspace.ToolChoiceError)(nil); errors.As(err, &tc) {
		var choices []string
		for _, tool := range tc.Packs {
			if _, n := first(tc.Files[tool]); n != "" {
				choices = append(choices, "jk import "+n)
			}
		}
		if len(choices) > 1 {
			return "", "", fmt.Errorf("%s: %s; name the file to import: %s", in.Dir, tc.Found, strings.Join(choices, " or "))
		}
	} else if err != nil {
		return "", "", err
	}
	if files != nil {
		if pk, n := first(files); n != "" {
			return pk, filepath.Join(in.Dir, n), nil
		}
	}
	if pk, n := first(nil); n != "" {
		return pk, filepath.Join(in.Dir, n), nil
	}
	return "", "", fmt.Errorf("no build file to import in %s (looked for %s)", in.Dir, patterns(cands))
}

// importCand is a pack and one file-name pattern it imports.
type importCand struct{ pack, pattern string }

func patterns(cs []importCand) string {
	var out []string
	for _, c := range cs {
		out = append(out, c.pattern)
	}
	return strings.Join(out, ", ")
}
