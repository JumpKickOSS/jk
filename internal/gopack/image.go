package gopack

import (
	"context"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/gopack/golist"
	"jumpkick.build/jk/protocol"
)

// imageBase is what a Go program's image is built on: certificates, time zones and a user, no C
// library and no shell (docs/design/images.md, "Bases").
const imageBase = "gcr.io/distroless/static-debian13:nonroot"

// imageUser is distroless's nonroot user, by number so that a cluster can tell it is not root.
const imageUser = "65532"

// ImageConfig is [go.image].
type ImageConfig struct {
	// Programs are the directories of the main packages that get an image ("cmd/server"); all of
	// them when none is named.
	Programs []string `json:"programs,omitempty"`
}

// image answers a member's part of a plan for jk image: a static executable of each program for each
// platform of the image, and the image that holds it. base is the member's context as any verb's.
func (p *Pack) image(ctx context.Context, base *planCtx, in protocol.PlanParams, set protocol.ImageSettings, goBin string) ([]protocol.Action, []protocol.ImagePlan, []protocol.Diagnostic, error) {
	fail := func(key, format string, args ...any) ([]protocol.Action, []protocol.ImagePlan, []protocol.Diagnostic, error) {
		return nil, nil, []protocol.Diagnostic{{Severity: protocol.SeverityError, Code: "go:image", ManifestKey: key, Message: base.member + ": " + fmt.Sprintf(format, args...)}}, nil
	}
	if base.config.Cgo != nil && *base.config.Cgo {
		return fail("go.cgo", "[go] cgo = true: jk builds an image's programs without cgo (a Linux C toolchain for each platform is not jk's to manage); cgo = false if they work without it")
	}
	only, key := base.config.Image.Programs, "go.image.programs"
	if in.Request != nil && in.Request.Image != nil && in.Request.Image.Main != "" {
		only, key = []string{in.Request.Image.Main}, ""
	}
	var acts []protocol.Action
	images := map[string]*protocol.ImagePlan{}
	named := map[string]bool{}
	for _, platform := range set.Platforms {
		target, ok := parseTarget(platform)
		if !ok {
			return fail("image.platforms", "[image] platforms: Go builds nothing for %s", platform)
		}
		pc := *base
		pc.config.Cgo, pc.config.Trimpath, pc.config.Targets = new(bool), true, nil
		pc.jobEnv = maps.Clone(in.Env)
		if pc.jobEnv == nil {
			pc.jobEnv = map[string]string{}
		}
		pc.jobEnv["GOOS"], pc.jobEnv["GOARCH"], pc.jobEnv["CGO_ENABLED"] = target.OS, target.Arch, "0"
		diags, err := p.load(ctx, &pc, goBin, false)
		if err != nil || len(diags) > 0 {
			return nil, nil, diags, err
		}
		mains := pc.mainPackages()
		if len(only) > 0 {
			mains = slices.DeleteFunc(slices.Clone(mains), func(pk *golist.Package) bool {
				rel := pc.relDir(pk.Dir)
				i := slices.IndexFunc(only, func(o string) bool { return path.Clean(o) == rel || key == "" && o == programName(&pc, pk) })
				if i >= 0 {
					named[only[i]] = true
				}
				return i < 0
			})
		}
		if base.config.Cgo == nil && in.Env["CGO_ENABLED"] != "0" {
			if d, err := p.cgoUsers(ctx, &pc, mains, goBin); err != nil || d != nil {
				return nil, nil, d, err
			}
		}
		for _, pk := range mains {
			a := pc.imageLink(pk, target)
			acts = append(acts, a)
			rel := pc.relDir(pk.Dir)
			img := images[rel]
			if img == nil {
				name := programName(&pc, pk)
				img = &protocol.ImagePlan{Member: pc.member, Program: name, Base: imageBase, User: imageUser, WorkingDir: "/app", Entrypoint: []string{"/app/" + name}}
				images[rel] = img
			}
			img.Layers = append(img.Layers, protocol.ImageLayer{Name: "app", Platform: platform, Entries: []protocol.ImageEntry{
				{Input: &protocol.Input{Role: "app", Action: a.ID, Output: "bin"}, To: img.Entrypoint[0]}}})
		}
	}
	for _, o := range only {
		if !named[o] && key != "" {
			return fail(key, "[go.image] programs: %q is no main package's directory", o)
		}
	}
	var out []protocol.ImagePlan
	names := map[string]string{}
	for _, rel := range slices.Sorted(maps.Keys(images)) {
		img := images[rel]
		if other, twice := names[img.Program]; twice {
			return fail("go.image.programs", "%s and %s are both named %s, and so would their images be: [go.image] programs says which to ship", other, rel, img.Program)
		}
		names[img.Program] = rel
		out = append(out, *img)
	}
	return acts, out, nil, nil
}

var majorVersion = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^v[0-9]+$`) })

// programName is what go install names a main package's executable: its directory's name, and the
// module's for one at the module's root, a major version left off.
func programName(pc *planCtx, pk *golist.Package) string {
	name := pc.binName(pk)
	if up := path.Base(path.Dir(pk.ImportPath)); majorVersion().MatchString(name) && up != "." && up != "/" {
		return up
	}
	return name
}

// imageLink links pk for an image: apart from the links of a build, whose settings are the
// project's, and with nothing of this machine or checkout in it.
func (pc *planCtx) imageLink(pk *golist.Package, t protocol.Platform) protocol.Action {
	a := pc.linkAction(pk, t, "", false)
	rel, on := pc.relDir(pk.Dir), t.OS+"-"+t.Arch
	a.ID = pc.id("go:link", rel+":image-"+on)
	a.Label += " for " + t.OS + "/" + t.Arch
	a.Outputs[0].Path = "image/bin/" + on + "/" + rel + "/" + programName(pc, pk)
	if rel == "." {
		a.Outputs[0].Path = "image/bin/" + on + "/" + programName(pc, pk)
	}
	argv := slices.DeleteFunc(a.Run.Exec.Argv, func(s string) bool { return s == "-buildvcs=false" })
	a.Run.Exec.Argv = slices.Insert(argv, 2, "-buildvcs=false")
	a.Cacheable = nil
	return a
}

// cgoUsers refuses programs that use cgo: built without it they would lack what it does, often only
// once they run (a database driver that answers every call with an error).
func (p *Pack) cgoUsers(ctx context.Context, pc *planCtx, mains []*golist.Package, goBin string) ([]protocol.Diagnostic, error) {
	on := *pc
	on.jobEnv = maps.Clone(pc.jobEnv)
	on.jobEnv["CGO_ENABLED"] = "1"
	yes := true
	on.config.Cgo = &yes
	if diags, err := p.load(ctx, &on, goBin, false); err != nil || len(diags) > 0 {
		return diags, err
	}
	for _, m := range mains {
		pk := on.byID[m.ImportPath]
		if pk == nil {
			continue
		}
		for _, id := range append([]string{pk.ImportPath}, pk.Deps...) {
			d := on.byID[id]
			if d == nil || d.Standard || len(d.CgoFiles) == 0 {
				continue
			}
			return []protocol.Diagnostic{{Severity: protocol.SeverityError, Code: "go:image", ManifestKey: "go.cgo",
				Message: fmt.Sprintf("%s: no image of %s: %s uses cgo, and jk builds an image's programs without it (a Linux C toolchain for each platform is not jk's to manage); "+
					"[go] cgo = false says the program works without", pc.member, strings.TrimPrefix(pc.relDir(m.Dir), "./"), d.ImportPath)}}, nil
		}
	}
	return nil, nil
}
