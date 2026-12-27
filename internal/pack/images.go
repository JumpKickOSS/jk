package pack

import (
	"context"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/protocol"
)

// ImagePlanner is the caller's part in a plan that makes container images (docs/design/images.md): a
// pack says what goes into an image, the caller knows the project's settings, the bases and the
// registries.
type ImagePlanner interface {
	// Settings are the member's merged [image] settings, for its pack.
	Settings(m PlannedMember) (*protocol.ImageSettings, error)
	// Actions are the steps that make plan's images, and why the plan is refused.
	Actions(ctx context.Context, plan *Plan) (acts []*PlannedAction, refused []string)
}

// CoreRun is what a step of jkd's own (PlannedAction.Core) runs with.
type CoreRun struct {
	p    *prepared
	outs map[string]OutputInfo
	ev   *stepEvents
}

// Inputs are the paths of the input of this name: one, or a glob's matches.
func (r *CoreRun) Inputs(name string) []string { return r.p.inputPaths(name) }

// Output is where the output of this name goes.
func (r *CoreRun) Output(name string) string { return r.outs[name].Path }

// Label says what the step is doing.
func (r *CoreRun) Label(text string) {
	r.ev.sink.Event(&protocol.StepLabel{StepRef: r.ev.ref, Text: text})
}

// Diagnostic reports one of the step's.
func (r *CoreRun) Diagnostic(d protocol.Diagnostic) {
	r.ev.sink.Event(&protocol.DiagnosticEvent{Member: r.ev.ref.Member, Step: r.ev.ref.Step, Diagnostic: d})
}

// CoreAction is a step of jkd's own for the member: a planned action whose fields the caller fills.
func (p *Plan) CoreAction(member string, m *Manager, a protocol.Action) *PlannedAction {
	mem := p.Members[member]
	a.Member = member
	pa := &PlannedAction{Action: a, Pack: mem.Pack, Dir: mem.Dir, OutDir: m.outDir(member), Root: m.cfg.WorkspaceRoot,
		packages: map[string]protocol.ResolvedPackage{}}
	for _, pkg := range p.Packages[mem.Pack] {
		pa.packages[pkg.Package+"@"+pkg.Version] = pkg
		pa.packages[pkg.Package] = pkg
	}
	return pa
}

// Prune takes the actions ids out of the plan that nothing in it, and none of more, reads.
func (p *Plan) Prune(ids []string, more []*PlannedAction) {
	reads := func(pa *PlannedAction, id string) bool {
		return slices.Contains(pa.Deps, id) || slices.ContainsFunc(pa.Inputs, func(in protocol.Input) bool { return in.Action == id })
	}
	for again := true; again; {
		again = false
		for _, id := range ids {
			if p.Actions[id] == nil || slices.ContainsFunc(more, func(pa *PlannedAction) bool { return reads(pa, id) }) {
				continue
			}
			read := false
			for _, pa := range p.Actions {
				read = read || reads(pa, id)
			}
			if !read {
				delete(p.Actions, id)
				again = true
			}
		}
	}
}

// Source is input in of the member as a step may take it: a path another action writes into the
// source tree becomes that action's output, and sub the part of it the path names. A glob's
// directory is answered as root, absolute, for the matches to be placed below.
func (p *Plan) Source(member string, in protocol.Input) (out protocol.Input, sub, root string) {
	mem := p.Members[member]
	dir := mem.Dir
	if in.Base == protocol.BaseWorkspace {
		dir = p.root
	}
	if in.Glob != "" {
		return in, "", filepath.Join(dir, filepath.FromSlash(globBase(in.Glob)))
	}
	if in.Path == "" {
		return in, "", ""
	}
	abs := filepath.Join(dir, filepath.FromSlash(in.Path))
	for _, id := range slices.Sorted(maps.Keys(p.Actions)) {
		pa := p.Actions[id]
		for _, o := range pa.Outputs {
			if o.Base != protocol.BaseMember && o.Base != protocol.BaseWorkspace {
				continue
			}
			at := filepath.Clean(pa.outputPath(o))
			if rest, ok := strings.CutPrefix(abs, at); ok && (rest == "" || rest[0] == filepath.Separator) {
				return protocol.Input{Role: in.Role, Name: in.Name, Action: id, Output: o.Name}, strings.TrimPrefix(filepath.ToSlash(rest), "/"), ""
			}
		}
	}
	return in, "", ""
}

// TakenBy are the members other than member whose actions take in what action makes, sorted.
func (p *Plan) TakenBy(member, action string) []string {
	var out []string
	for _, pa := range p.Actions {
		if pa.Member != member && !slices.Contains(out, pa.Member) &&
			slices.ContainsFunc(pa.Inputs, func(in protocol.Input) bool { return in.Action == action }) {
			out = append(out, pa.Member)
		}
	}
	slices.Sort(out)
	return out
}

var layerName = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`) })

// images checks the images of an answer whose actions are known already, and returns those that are
// sound.
func (v *validator) images(plans []protocol.ImagePlan) []protocol.ImagePlan {
	seen := map[string]bool{}
	outputsOf := func(id string) []protocol.OutputDecl {
		if pa := v.known[id]; pa != nil {
			return pa.Outputs
		}
		return nil
	}
	var ok []protocol.ImagePlan
	for _, p := range plans {
		before := len(v.problems)
		id := ImageID(p)
		if !v.members[p.Member] {
			v.bad(id, "member %q is not one this request planned", p.Member)
		}
		if seen[id] {
			v.bad(id, "the image is planned twice")
		}
		seen[id] = true
		if p.WorkingDir != "" && !absInImage(p.WorkingDir) {
			v.bad(id, "working directory %q: want an absolute path in the image", p.WorkingDir)
		}
		if p.Output != nil {
			v.inputs(id, []protocol.Input{*p.Output}, nil, outputsOf)
		}
		if (len(p.Layers) == 0) != (p.Base == "") || len(p.Layers) == 0 && p.Output == nil {
			v.bad(id, "an image has a base and layers, and a member without one an output it offers")
		}
		for _, u := range p.OnBase {
			if pa := v.known[u.Action]; pa == nil || pa.Member != p.Member {
				v.bad(id, "action %q, which reads its base, is not one planned for the member", u.Action)
			}
			if len(p.Layers) == 0 {
				v.bad(id, "action %s reads a base the image does not have", u.Action)
			}
		}
		for _, d := range p.Attach {
			if major, minor, ok := strings.Cut(d.Type, "/"); !ok || major == "" || minor == "" {
				v.bad(id, "a document of the type %q: want a media type", d.Type)
			}
			if d.Input.Action == "" {
				v.bad(id, "document %s: its source is an action's output", d.Type)
				continue
			}
			v.inputs(id, []protocol.Input{d.Input}, nil, outputsOf)
		}
		layers := map[string]bool{}
		for _, l := range p.Layers {
			if !layerName().MatchString(l.Name) {
				v.bad(id, "layer %q: want a word", l.Name)
			}
			if k := l.Name + "\x00" + l.Platform; layers[k] {
				v.bad(id, "layer %s twice", l.Name)
			} else {
				layers[k] = true
			}
			if len(l.Entries) == 0 {
				v.bad(id, "layer %s: no entries", l.Name)
			}
			for _, e := range l.Entries {
				if !absInImage(e.To) {
					v.bad(id, "layer %s: %q: want an absolute path in the image", l.Name, e.To)
				}
				if e.Sub != "" && !action.IsSafeRelative(e.Sub) {
					v.bad(id, "layer %s: sub %q must be relative, without . or ..", l.Name, e.Sub)
				}
				for _, x := range e.Exclude {
					if !safeGlob(x) {
						v.bad(id, "layer %s: exclude %q must be a relative glob, without . or ..", l.Name, x)
					}
				}
				switch {
				case e.Input == nil:
					if e.Text == "" {
						v.bad(id, "layer %s: %s has no source", l.Name, e.To)
					}
				case e.Text != "":
					v.bad(id, "layer %s: %s has two sources", l.Name, e.To)
				case e.Input.Env != "" || e.Input.Digest != "" || e.Input.Tree || e.Input.Names || e.Input.State || e.Input.Interface:
					v.bad(id, "layer %s: %s: a source is a path, a glob, an action's output or a package", l.Name, e.To)
				default:
					v.inputs(id, []protocol.Input{*e.Input}, nil, outputsOf)
				}
			}
		}
		if len(v.problems) == before {
			ok = append(ok, p)
		}
	}
	return ok
}

// absInImage says whether p is an absolute path in an image that does not climb.
func absInImage(p string) bool {
	clean := path.Clean(p)
	return strings.HasPrefix(p, "/") && !strings.ContainsAny(p, "\\\x00") && !slices.Contains(strings.Split(p, "/"), "..") && clean != "/"
}

// ImageID is the id of the step that makes an image, which the ids of its other steps begin with.
func ImageID(p protocol.ImagePlan) string {
	if p.Program == "" {
		return p.Member + ":image"
	}
	return fmt.Sprintf("%s:image:%s", p.Member, p.Program)
}
