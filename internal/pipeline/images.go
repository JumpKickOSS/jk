package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/go-containerregistry/pkg/name"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/image"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/packsdk"
	"jumpkick.build/jk/protocol"
)

// The kinds of step that make an image (docs/design/images.md).
const (
	kindImageBase  = "core:image-base"
	kindImageFiles = "core:image-files"
	kindImageLayer = "core:image-layer"
	kindImage      = "core:image"
	// ImageCode is the diagnostic code of what the image steps say.
	ImageCode = "core:image"
)

// defaultImagePlatform is every machine's: the same project gives the same image anywhere.
const defaultImagePlatform = "linux/amd64"

// images turns the images the packs plan into steps (pack.ImagePlanner) for one jk image job.
type images struct {
	w   *workspace.Workspace
	mgr *pack.Manager
	req protocol.ImageRequest
	// picked are the members asked for; named says the request named them.
	picked []string
	named  bool
	// release: the job is of the release its version names.
	release bool
	version string // jk's
	bases   *image.Bases
	env     map[string]string
	engine  func(name string) string // a program on the job's PATH, or ""
	suffix  func(pack string) string // what a pack's snapshots end in
	// user is the person's own [image], under every project's. Its base and user name no language,
	// and are not taken.
	user func() (workspace.Image, error)

	made []madeImage
	rode []string // front ends that ship in another member's program, as said
}

// madeImage is an image the plan makes.
type madeImage struct {
	id, member string
}

// imageResult is what an image step writes beside the image, and says.
type imageResult struct {
	Image  string `json:"image"`
	Digest string `json:"digest"`
	// Did is pushed, loaded or written; To where the last two went.
	Did string `json:"did"`
	To  string `json:"to,omitempty"`
	// Sent is how many blobs a push sent, those the registry lacked.
	Sent int `json:"sent,omitempty"`
}

// line is the result as a person reads it: the archive's path from root where it is below it.
func (r imageResult) line(root string) string {
	switch r.Did {
	case "loaded":
		return r.Image + " loaded into " + r.To
	case "wrote":
		to := r.To
		if rel, ok := osfile.Below(root, to); ok {
			to = rel
		}
		return r.Image + " written to " + to
	}
	return r.Image + " pushed"
}

// settings is the member's [image] table over its root's, and both over the person's own.
func (g *images) settings(id string) (set workspace.Image, asked bool, err error) {
	if set, asked, err = g.project(id); err != nil {
		return set, asked, err
	}
	u, err := g.user()
	return set.Over(u, false), asked, err
}

func (g *images) project(id string) (set workspace.Image, asked bool, err error) {
	m := g.w.Member(id)
	if m == nil {
		return set, false, nil
	}
	set, asked, err = m.Manifest.Image()
	if err != nil {
		return set, asked, err
	}
	root := g.w.Manifest
	if m.From != nil {
		root = m.From.Manifest
	}
	if root == nil || root == m.Manifest {
		return set, asked, nil
	}
	rs, has, err := root.Image()
	if err != nil || !has {
		return set, asked, err
	}
	base := g.sharesRoot(m)
	if !base && (rs.Base != "" && set.Base == "" || rs.User != "" && set.User == "") && g.mixed() {
		return set, asked, fmt.Errorf("the root's [image] base and user cannot be every member's: its members are of several languages; write them in %s",
			path.Join(id, workspace.ManifestName))
	}
	return set.Over(rs, base), asked, nil
}

// sharesRoot says whether what the root says of a base is about the member: it is of the root's own
// pack, or the root has none and all its members share one.
func (g *images) sharesRoot(m *workspace.Member) bool {
	if r := g.w.Member("."); r != nil && r.Primary != "" {
		return r.Primary == m.Primary
	}
	return !g.mixed()
}

// mixed says the root has no pack of its own and its members are of several.
func (g *images) mixed() bool {
	if r := g.w.Member("."); r != nil && r.Primary != "" {
		return false
	}
	first := ""
	for _, m := range g.w.Members() {
		if m.Primary == "" {
			continue
		}
		if first == "" {
			first = m.Primary
		}
		if m.Primary != first {
			return true
		}
	}
	return false
}

// Settings implements pack.ImagePlanner.
func (g *images) Settings(m pack.PlannedMember) (*protocol.ImageSettings, error) {
	set, asked, err := g.settings(m.ID)
	if err != nil {
		return nil, err
	}
	out := &protocol.ImageSettings{Base: secrets.WithoutImageLogin(set.Base), Name: secrets.WithoutImageLogin(set.Name), User: set.User, Platforms: set.Platforms, Ports: set.Ports,
		Env: set.Env, Labels: set.Labels, Asked: asked || g.named && slices.Contains(g.picked, m.ID)}
	if len(out.Platforms) == 0 {
		out.Platforms = []string{defaultImagePlatform}
	}
	return out, nil
}

// takes are the members whose output an [image.files] of the members asked for names: they are built
// too.
func (g *images) takes() ([]string, error) {
	var out []string
	for _, id := range g.picked {
		set, _, err := g.settings(id)
		if err != nil {
			return nil, err
		}
		for _, f := range set.Files {
			if g.w.Member(f.From) != nil && f.From != id && !slices.Contains(out, f.From) {
				out = append(out, f.From)
			}
		}
	}
	return out, nil
}

// Actions implements pack.ImagePlanner.
func (g *images) Actions(ctx context.Context, plan *pack.Plan) (acts []*pack.PlannedAction, refused []string) {
	g.made, g.rode = nil, nil
	bad := func(member, format string, args ...any) {
		refused = append(refused, g.label(member)+": "+fmt.Sprintf(format, args...))
	}
	outputs := map[string]protocol.Input{} // by member, what another's image may take of it
	programs := map[string]int{}
	defer func() { plan.Prune(g.unmade(plan.Images, acts), acts) }()
	for _, p := range plan.Images {
		if p.Output != nil {
			outputs[p.Member] = *p.Output
		}
		if len(p.Layers) == 0 {
			continue
		}
		programs[p.Member]++
	}
	// The members an image takes files of ship there.
	taken := map[string][]string{}
	for _, id := range g.picked {
		set, _, err := g.settings(id)
		if err != nil {
			return nil, []string{err.Error()}
		}
		for _, f := range set.Files {
			if g.w.Member(f.From) != nil {
				taken[f.From] = append(taken[f.From], id)
			}
		}
	}
	repos := map[string]string{}
	wanted := 0
	for _, p := range plan.Images {
		if !slices.Contains(g.picked, p.Member) || len(p.Layers) == 0 {
			continue
		}
		set, asked, err := g.settings(p.Member)
		if err != nil {
			bad(p.Member, "%v", err)
			continue
		}
		if p.Rides && !asked && !g.named {
			by := slices.Clone(taken[p.Member])
			if p.Output != nil {
				in, _, _ := plan.Source(p.Member, *p.Output)
				for _, m := range plan.TakenBy(p.Member, in.Action) {
					if !slices.Contains(by, m) {
						by = append(by, m)
					}
				}
			}
			if len(by) > 0 {
				for i, m := range by {
					if n := plan.Members[m].Name; m == "." && n != "" {
						by[i] = n // the root's member, by name
					}
				}
				g.rode = append(g.rode, fmt.Sprintf("%s ships in %s: no image of its own ([image] in its jk.toml asks for one)", g.label(p.Member), someMembers(by)))
				continue
			}
		}
		wanted++
		if g.req.Sign {
			bad(p.Member, "--sigstore: jk does not sign images yet")
			continue
		}
		ref, err := g.reference(plan, p, set, programs[p.Member] > 1)
		if err != nil {
			bad(p.Member, "%v", err)
			continue
		}
		id := pack.ImageID(p)
		if other := repos[ref.Name()]; other != "" {
			bad(p.Member, "its image and %s's would both be %s: give one another [image] name", other, image.Familiar(ref))
			continue
		}
		repos[ref.Name()] = g.label(p.Member)
		as, err := g.steps(plan, p, set, id, ref, outputs)
		if err != nil {
			bad(p.Member, "%v", err)
			continue
		}
		acts = append(acts, as...)
		g.made = append(g.made, madeImage{id: id, member: p.Member})
	}
	if wanted > 1 && g.req.Tarball != "" && !isDir(g.req.Tarball) {
		refused = append(refused, fmt.Sprintf("--tarball names one file and %d images are made: name a directory, or one member with -m", wanted))
	}
	if g.req.Main != "" && wanted == 0 && len(refused) == 0 {
		refused = append(refused, fmt.Sprintf("--main %s: no program of that name makes an image", g.req.Main))
	}
	return acts, refused
}

// unmade are the actions the packs planned for images none of acts makes, and for documents none
// attaches: they go unless something else reads what they make.
func (g *images) unmade(plans []protocol.ImagePlan, acts []*pack.PlannedAction) (ids []string) {
	reads := func(id string) bool {
		return slices.ContainsFunc(acts, func(a *pack.PlannedAction) bool {
			return slices.ContainsFunc(a.Inputs, func(in protocol.Input) bool { return in.Action == id })
		})
	}
	for _, p := range plans {
		for _, d := range p.Attach {
			if !reads(d.Input.Action) {
				ids = append(ids, d.Input.Action)
			}
		}
		if id := pack.ImageID(p); slices.ContainsFunc(g.made, func(m madeImage) bool { return m.id == id }) {
			continue
		}
		for _, u := range p.OnBase {
			ids = append(ids, u.Action)
		}
		for _, l := range p.Layers {
			for _, e := range l.Entries {
				if e.Input != nil && e.Input.Action != "" {
					ids = append(ids, e.Input.Action)
				}
			}
		}
	}
	return ids
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func (g *images) label(id string) string {
	if m := g.w.Member(id); m != nil && m.Label() != "" {
		return m.Label()
	}
	return id
}

var notInName = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`[^a-z0-9._-]+`) })
var notInTag = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`[^A-Za-z0-9._-]+`) })

// reference is what the image is called: [image] registry, name and tag, the request's over them. The
// name is by default the member's, its program's where it has several; the tag its version.
func (g *images) reference(plan *pack.Plan, p protocol.ImagePlan, set workspace.Image, several bool) (name.Tag, error) {
	m := plan.Members[p.Member]
	repo := set.Name
	if err := noImageLogin("[image] name", repo); err != nil {
		return name.Tag{}, err
	}
	if several {
		if repo != "" {
			return name.Tag{}, fmt.Errorf("[image] name %q would be the name of each of its programs' images; --main names one program, or leave name out", repo)
		}
		if p.Program != "" && p.Program != "." {
			repo = p.Program
		}
	}
	if repo == "" {
		repo = m.Name
		if repo == "" {
			repo = m.Read.Name
		}
		if repo == "" {
			repo = filepath.Base(m.Dir)
		}
	}
	if set.Name == "" || several {
		repo = strings.Trim(notInName().ReplaceAllString(strings.ToLower(path.Base(repo)), "-"), "-._")
	}
	registry := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(firstOf(g.req.Registry, set.Registry), "https://"), "docker://"), "/")
	if strings.HasPrefix(registry, "http://") {
		return name.Tag{}, fmt.Errorf("registry %s: images are moved over HTTPS (plain HTTP only to this machine, named without http://)", secrets.WithoutImageLogin(registry))
	}
	tag := firstOf(g.req.Tag, set.Tag)
	for _, part := range [][2]string{{"registry", registry}, {"tag", tag}} {
		if err := noImageLogin(part[0], part[1]); err != nil {
			return name.Tag{}, err
		}
	}
	if tag == "" {
		tag = "latest"
		if v := firstOf(m.Version, m.Read.Version); v != "" {
			if tag = v; !g.release {
				suffix := g.suffix(m.Pack)
				tag = strings.TrimSuffix(v, suffix) + suffix
			}
			tag = notInTag().ReplaceAllString(tag, "-")
		}
	}
	full := repo
	if registry != "" {
		full = registry + "/" + repo
	}
	ref, err := name.NewTag(full + ":" + tag)
	if err != nil {
		return ref, fmt.Errorf("%s:%s is not an image's name", full, tag)
	}
	if registry != "" && ref.RegistryStr() == name.DefaultRegistry && !strings.HasPrefix(registry, "docker.io") && !strings.HasPrefix(registry, "index.docker.io") {
		return ref, fmt.Errorf("registry %q names no host: write docker.io/%s for Docker Hub", registry, registry)
	}
	return ref, nil
}

// noImageLogin refuses an image's name, or the part of one that what is, given with a login.
func noImageLogin(what, given string) error {
	bare := secrets.WithoutImageLogin(given)
	if bare == given {
		return nil
	}
	host, _, _ := strings.Cut(bare, "/")
	return fmt.Errorf("%s %s is given with a login: name it without one, and run docker login %s or podman login %s, whose stored login jk uses", what, bare, host, host)
}

func firstOf(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

var placeholder = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\{([a-z][a-z0-9-]*)\}`) })

// baseOf is the image's base with its placeholders filled in.
func baseOf(p protocol.ImagePlan, set workspace.Image) (string, error) {
	base := firstOf(set.Base, p.Base)
	var unknown error
	base = placeholder().ReplaceAllStringFunc(base, func(s string) string {
		v, ok := p.Vars[strings.Trim(s, "{}")]
		if !ok {
			unknown = fmt.Errorf("[image] base: %s stands for nothing here", s)
		}
		return v
	})
	if unknown != nil {
		return "", unknown
	}
	if err := noImageLogin("[image] base", base); err != nil {
		return "", err
	}
	if _, err := name.ParseReference(base); err != nil {
		return "", fmt.Errorf("[image] base: %q is not an image's name", base)
	}
	return base, nil
}

func slug(s string) string {
	return strings.Trim(notInName().ReplaceAllString(strings.ToLower(s), "-"), "-.")
}

// steps are one image's: its base, a step for each layer, and the image.
func (g *images) steps(plan *pack.Plan, p protocol.ImagePlan, set workspace.Image, id string, ref name.Tag, outputs map[string]protocol.Input) ([]*pack.PlannedAction, error) {
	base, err := baseOf(p, set)
	if err != nil {
		return nil, err
	}
	platforms := set.Platforms
	if len(platforms) == 0 {
		platforms = []string{defaultImagePlatform}
	}
	layers := slices.Clone(p.Layers)
	if len(set.Files) > 0 {
		l := protocol.ImageLayer{Name: "files"}
		for _, f := range set.Files {
			e := protocol.ImageEntry{To: f.To}
			if g.w.Member(f.From) != nil && f.From != p.Member {
				in, ok := outputs[f.From]
				if !ok {
					return nil, fmt.Errorf("[image.files] %s: that member makes nothing an image could take", f.From)
				}
				in, sub, _ := plan.Source(f.From, in)
				if in.Action == "" {
					return nil, fmt.Errorf("[image.files] %s: that member makes nothing an image could take", f.From)
				}
				e.Input, e.Sub = &in, sub
			} else {
				e.Input = &protocol.Input{Path: f.From}
			}
			l.Entries = append(l.Entries, e)
		}
		layers = append(layers, l)
	}
	dir := "image/" + firstOf(slug(p.Program), "main")
	var acts []*pack.PlannedAction
	material := func(items ...protocol.KeyItem) protocol.KeyMaterial {
		return protocol.KeyMaterial{Version: image.Version, Material: items}
	}
	never := new(bool)

	ba := plan.CoreAction(p.Member, g.mgr, protocol.Action{ID: id + ":base", Kind: kindImageBase, Label: "base " + base, Stage: string(sched.StageResolve),
		Outputs: []protocol.OutputDecl{{Name: "base", Path: dir + "/base.json", Kind: "file"}}, Cacheable: never, Key: material()})
	ba.Core = func(ctx context.Context, r *pack.CoreRun) error {
		var bs []image.Base
		for _, pf := range platforms {
			b, err := g.bases.Resolve(ctx, base, pf)
			if err != nil {
				return err
			}
			bs = append(bs, b)
		}
		b, err := json.Marshal(bs)
		if err != nil {
			return err
		}
		return os.WriteFile(r.Output("base"), b, 0o644)
	}
	acts = append(acts, ba)

	for _, u := range p.OnBase {
		if !slices.Contains(platforms, u.Platform) {
			return nil, fmt.Errorf("the pack reads the base for %s, which its image is not for", u.Platform)
		}
		fid := id + ":base-files-" + strings.ReplaceAll(u.Platform, "/", "-")
		if !slices.ContainsFunc(acts, func(a *pack.PlannedAction) bool { return a.ID == fid }) {
			acts = append(acts, g.baseFiles(plan, p.Member, fid, ba.ID, u.Platform, dir))
		}
		pa := plan.Actions[u.Action]
		pa.Inputs = append(slices.Clone(pa.Inputs), protocol.Input{Role: protocol.RoleImageBase, Name: protocol.RoleImageBase, Action: fid, Output: "files"})
	}

	final := protocol.Action{ID: id, Kind: kindImage, Stage: string(sched.StagePackage), Delivers: true,
		Inputs:  []protocol.Input{{Role: "base", Name: "base", Action: ba.ID, Output: "base"}},
		Outputs: []protocol.OutputDecl{{Name: "result", Path: dir + "/image.json", Kind: "file"}}}
	var built []string // the names of the layer inputs, in order
	for _, l := range layers {
		if l.Platform != "" && !slices.Contains(platforms, l.Platform) {
			continue
		}
		la, err := g.layer(plan, p.Member, l, id, dir)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(acts, func(a *pack.PlannedAction) bool { return a.ID == la.ID }) {
			return nil, fmt.Errorf("two layers of its image are named %s", l.Name)
		}
		acts = append(acts, la)
		n := fmt.Sprintf("layer-%d", len(built))
		built = append(built, n)
		final.Inputs = append(final.Inputs, protocol.Input{Role: "layer", Name: n, Action: la.ID, Output: "layer"})
	}
	s := image.Settings{Entrypoint: p.Entrypoint, WorkingDir: p.WorkingDir, User: firstOf(set.User, p.User), Ports: p.Ports, Labels: set.Labels,
		Env: map[string]string{}}
	if set.Ports != nil {
		s.Ports = set.Ports
	}
	for _, env := range []map[string]string{p.Env, set.Env} {
		for k, v := range env {
			s.Env[k] = v
		}
	}
	config, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	deliver, err := g.delivery(plan, p, ref, set, platforms, dir, &final)
	if err != nil {
		return nil, err
	}
	final.Key = material(packsdk.Value("config", string(config)), packsdk.Value("layers", strings.Join(built, " ")), packsdk.Value("ref", ref.Name()))
	fa := plan.CoreAction(p.Member, g.mgr, final)
	rootSaid := s.User != ""
	fa.Core = func(ctx context.Context, r *pack.CoreRun) error {
		bs, err := readBases(r)
		if err != nil {
			return err
		}
		var ls []image.Built
		for _, n := range built {
			d := r.Inputs(n)[0]
			l, err := image.ReadLayer(d)
			if err != nil {
				return err
			}
			ls = append(ls, image.Built{Layer: l, Dir: d})
		}
		img, err := image.Build(bs, ls, s)
		if err != nil {
			return err
		}
		if img.Root() && !rootSaid {
			r.Diagnostic(protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: ImageCode, ManifestKey: "image",
				Message: fmt.Sprintf("the image runs as root, its base's user: set [image] user (%s)", base)})
		}
		res, err := deliver(ctx, r, img, bs)
		if err != nil {
			return err
		}
		b, err := json.Marshal(res)
		if err != nil {
			return err
		}
		return os.WriteFile(r.Output("result"), append(b, '\n'), 0o644)
	}
	return append(acts, fa), nil
}

// baseFiles is the step that lays the base out for the pack's actions that read it. What it writes is
// kept by its digest alone: the base's layers are in the store already.
func (g *images) baseFiles(plan *pack.Plan, member, id, base, platform, dir string) *pack.PlannedAction {
	here := "elsewhere"
	if image.RunsHere(platform) {
		here = "here"
	}
	a := plan.CoreAction(member, g.mgr, protocol.Action{ID: id, Kind: kindImageFiles, Label: "base files for " + platform, Stage: string(sched.StagePackage),
		Inputs:  []protocol.Input{{Role: "base", Name: "base", Action: base, Output: "base"}},
		Outputs: []protocol.OutputDecl{{Name: "files", Path: dir + "/base-" + strings.ReplaceAll(platform, "/", "-"), Kind: "dir", Store: protocol.StoreDigest}},
		Key:     protocol.KeyMaterial{Version: image.Version, Material: []protocol.KeyItem{packsdk.Value("platform", platform), packsdk.Value("runs", here)}}})
	a.Core = func(ctx context.Context, r *pack.CoreRun) error {
		bs, err := readBases(r)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(bs, func(b image.Base) bool { return b.Platform == platform })
		return g.bases.Lay(ctx, bs[i], r.Output("files"))
	}
	return a
}

// readBases are the bases a step's input holds, one for each platform.
func readBases(r *pack.CoreRun) (bs []image.Base, err error) {
	b, err := os.ReadFile(r.Inputs("base")[0])
	if err == nil {
		err = json.Unmarshal(b, &bs)
	}
	return bs, err
}

// layer is the step that packs one layer.
func (g *images) layer(plan *pack.Plan, member string, l protocol.ImageLayer, id, dir string) (*pack.PlannedAction, error) {
	name := l.Name
	if l.Platform != "" {
		name += "-" + strings.ReplaceAll(l.Platform, "/", "-")
	}
	a := protocol.Action{ID: id + ":" + name, Kind: kindImageLayer, Label: "layer " + name, Stage: string(sched.StagePackage),
		Outputs: []protocol.OutputDecl{{Name: "layer", Path: dir + "/" + name, Kind: "dir"}}}
	type made struct {
		image.Entry
		input string
	}
	var entries []made
	var spec []string // what the key holds of the entries beside their inputs
	for i, e := range l.Entries {
		m := made{Entry: image.Entry{To: e.To, Served: e.Served}}
		if len(e.Exclude) > 0 {
			m.Skip = pack.Excludes(e.Exclude)
		}
		if e.Input == nil {
			m.Text = &e.Text
		} else {
			in, sub, root := plan.Source(member, *e.Input)
			m.input = fmt.Sprintf("e%d", i)
			in.Role, in.Name = "file", m.input
			m.Sub, m.Root = path.Join(sub, e.Sub), root
			a.Inputs = append(a.Inputs, in)
		}
		b, err := json.Marshal(struct {
			protocol.ImageEntry
			Sub string `json:"in"`
		}{e, m.Sub})
		if err != nil {
			return nil, err
		}
		spec = append(spec, string(b))
		entries = append(entries, m)
	}
	a.Key = protocol.KeyMaterial{Version: image.Version, Material: []protocol.KeyItem{packsdk.Value("entries", strings.Join(spec, "\n"))}}
	la := plan.CoreAction(member, g.mgr, a)
	la.Core = func(ctx context.Context, r *pack.CoreRun) error {
		var es []image.Entry
		for _, m := range entries {
			if m.input != "" {
				m.Paths = r.Inputs(m.input)
				if len(m.Paths) == 0 && m.Root != "" {
					continue // a glob nothing matches: an optional directory
				}
			}
			es = append(es, m.Entry)
		}
		_, err := image.BuildLayer(ctx, l.Name, l.Platform, es, r.Output("layer"))
		return err
	}
	return la, nil
}

// deliverer sends an image built over bases where it goes.
type deliverer func(ctx context.Context, r *pack.CoreRun, img *image.Image, bases []image.Base) (imageResult, error)

// delivery is where the image goes, an archive, a registry or the local engine, written into its step.
func (g *images) delivery(plan *pack.Plan, p protocol.ImagePlan, ref name.Tag, set workspace.Image, platforms []string, dir string, a *protocol.Action) (deliverer, error) {
	never := new(bool)
	short := image.Familiar(ref)
	switch {
	case g.req.Archive || g.req.Tarball != "":
		file := path.Base(ref.Context().RepositoryStr()) + ".tar"
		if out := g.req.Tarball; out != "" {
			if isDir(out) {
				out = filepath.Join(out, file)
			}
			a.Label, a.Cacheable = "image "+short+" to "+out, never // a file outside jk's outputs: always written
			return func(ctx context.Context, _ *pack.CoreRun, img *image.Image, _ []image.Base) (imageResult, error) {
				return imageResult{Image: short, Digest: img.Digest.String(), Did: "wrote", To: out}, img.WriteArchive(ctx, g.bases, ref, out)
			}, nil
		}
		a.Label = "image " + short
		a.Outputs = append(a.Outputs, protocol.OutputDecl{Name: "archive", Path: dir + "/" + file, Kind: "file"})
		return func(ctx context.Context, r *pack.CoreRun, img *image.Image, _ []image.Base) (imageResult, error) {
			to := r.Output("archive")
			return imageResult{Image: short, Digest: img.Digest.String(), Did: "wrote"}, img.WriteArchive(ctx, g.bases, ref, to)
		}, nil
	case firstOf(g.req.Registry, set.Registry) != "":
		if g.bases.Offline {
			return nil, fmt.Errorf("pushing %s needs the network and this run is offline: --tarball writes the image to a file", short)
		}
		a.Label, a.Stage, a.Cacheable = "push "+ref.Name(), string(sched.StagePublish), never
		attach := set.Referrers == nil || *set.Referrers
		if attach {
			for i, d := range p.Attach {
				in := d.Input
				in.Role, in.Name = "document", fmt.Sprintf("document-%d", i)
				a.Inputs = append(a.Inputs, in)
			}
		}
		m := plan.Members[p.Member]
		from := image.Origin{Member: g.label(p.Member), Version: firstOf(m.Version, m.Read.Version), Jk: g.version}
		return func(ctx context.Context, r *pack.CoreRun, img *image.Image, bases []image.Base) (imageResult, error) {
			sent, err := img.Push(ctx, g.bases, ref, r.Label)
			res := imageResult{Image: ref.Name(), Digest: img.Digest.String(), Did: "pushed", Sent: sent}
			if err != nil || !attach {
				return res, err
			}
			from.Bases = bases
			if err := g.attach(ctx, r, img, ref, p.Attach, from); err != nil {
				if ctx.Err() != nil {
					return res, ctx.Err()
				}
				// The image is there, and is what was asked for.
				r.Diagnostic(protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: ImageCode, ManifestKey: "image.referrers",
					Message: fmt.Sprintf("%s is pushed, without the documents that say what it holds and how it was built: %v ([image] referrers = false pushes none)", ref.Name(), err)})
			}
			return res, nil
		}, nil
	}
	engine := firstOf(g.req.Engine, set.Engine)
	exe := ""
	if engine != "" {
		if exe = engine; !filepath.IsAbs(engine) {
			exe = g.engine(engine)
		}
		if exe == "" {
			return nil, fmt.Errorf("the container engine %s is not on PATH", engine)
		}
	} else {
		for _, n := range image.Engines {
			if exe = g.engine(n); exe != "" {
				break
			}
		}
		if exe == "" {
			return nil, errors.New("there is nowhere for its image to go: no container engine is on PATH (" + strings.Join(image.Engines, ", ") +
				"); --tarball writes it to a file, --registry pushes it")
		}
	}
	by := strings.TrimSuffix(filepath.Base(exe), ".exe")
	a.Label, a.Cacheable = "load "+short+" into "+by, never
	return func(ctx context.Context, r *pack.CoreRun, img *image.Image, _ []image.Base) (imageResult, error) {
		// An engine holds one platform's image under a name: this machine's, where the image has it.
		if len(platforms) > 1 {
			one, ok := img.For("linux/" + runtime.GOARCH)
			if !ok {
				one, _ = img.For(platforms[0])
			}
			img = one
		}
		return imageResult{Image: short, Digest: img.Digest.String(), Did: "loaded", To: by},
			img.Load(ctx, g.bases, ref, exe, g.env, filepath.Dir(r.Output("result")))
	}, nil
}

// attach puts what the pack says the pushed image holds, and jk's statement of how it was built,
// beside it in its registry.
func (g *images) attach(ctx context.Context, r *pack.CoreRun, img *image.Image, ref name.Tag, docs []protocol.ImageDocument, from image.Origin) error {
	r.Label("saying what it holds")
	for i, d := range docs {
		b, err := os.ReadFile(r.Inputs(fmt.Sprintf("document-%d", i))[0])
		if err != nil {
			return err
		}
		from.Holds = append(from.Holds, image.Document{Type: d.Type, Content: b})
	}
	how, err := img.Provenance(ref, from)
	if err != nil {
		return err
	}
	return img.Attach(ctx, g.bases.Client, ref.Context(), append(slices.Clone(from.Holds), how))
}

// say tells what the job made, after it: the answer of the verb, a line an image for a person, and with
// its whole digest for the agents' channels.
func (g *images) say(outputs func(id string) map[string]pack.OutputInfo, r *run) {
	for _, m := range g.made {
		outs := outputs(m.id)
		b, err := os.ReadFile(outs["result"].Path)
		var res imageResult
		if err != nil || json.Unmarshal(b, &res) != nil {
			continue
		}
		if a := outs["archive"].Path; a != "" { // where it is in this checkout, the cache's too
			res.To = a
			b, _ = json.Marshal(res)
		}
		r.emit(&protocol.Note{Text: res.line(g.w.Root), Kind: protocol.NoteResult})
		r.diagnostic(m.member, m.id, protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: ImageCode,
			Message: res.line(g.w.Root) + ", " + res.Digest, Data: b})
	}
}

// newImages is the images of a jk image job over w, whose members picked were asked for.
func (p *Pipeline) newImages(ctx context.Context, w *workspace.Workspace, mgr *pack.Manager, req protocol.BuildRequest, picked []string, env map[string]string) *images {
	g := &images{w: w, mgr: mgr, picked: picked, named: len(req.Members) > 0, release: req.Release, version: p.cfg.Version, env: env}
	g.user = sync.OnceValues(func() (workspace.Image, error) {
		return workspace.UserImage(filepath.Join(p.cfg.Home, "config.toml"))
	})
	if req.Image != nil {
		g.req = *req.Image
	}
	logins := image.Logins{Store: creds.Store{Dir: filepath.Join(p.cfg.Home, "creds")}, Env: env, Held: pack.SecretsOf(ctx)}
	g.bases = &image.Bases{Dir: p.imageBases(), Store: p.store, Offline: req.Offline, Client: &image.Client{Login: logins.For}}
	g.engine = func(name string) string { return image.LookPath(env, name) }
	g.suffix = func(pack string) string {
		for _, d := range p.disk {
			if d.Pack == pack && d.SnapshotSuffix != "" {
				return d.SnapshotSuffix
			}
		}
		return "-snapshot"
	}
	return g
}

// imageBases is where the base images' names are kept.
func (p *Pipeline) imageBases() string { return filepath.Join(p.cfg.Home, "cache", "images") }

// imageEntries are the base images held, for the cache's housekeeping: each an entry of its layers; one
// no image used within image.Window goes now. It returns the entries and how many the window took.
func (p *Pipeline) imageEntries(ctx context.Context, dryRun bool) (es []action.HeldEntry, removed int, err error) {
	list, err := image.List(p.imageBases())
	if err != nil {
		return nil, 0, err
	}
	for _, h := range list {
		if err := ctx.Err(); err != nil {
			return es, removed, err
		}
		if time.Since(h.Used) > image.Window {
			if dryRun || os.Remove(h.Path) == nil {
				removed++
				continue
			}
		}
		es = append(es, action.HeldEntry{Used: h.Used, Blobs: h.Blobs, Evict: func() bool {
			if fi, err := os.Lstat(h.Path); err != nil || fi.ModTime().After(h.Used) {
				return errors.Is(err, fs.ErrNotExist)
			}
			return os.Remove(h.Path) == nil
		}})
	}
	return es, removed, nil
}
