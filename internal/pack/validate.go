package pack

import (
	"fmt"
	"maps"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/webreq"
	"jumpkick.build/jk/protocol"
)

// validator checks one plan/actions answer against what the pack described and what is
// already planned.
type validator struct {
	pack     string
	desc     protocol.Descriptor
	members  map[string]bool           // members this answer plans
	known    map[string]*PlannedAction // actions of earlier answers
	packages map[string]protocol.ResolvedPackage
	problems []string
}

var outputName = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`) })

var execRef = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\$\{([a-zA-Z]+)(?::([^}]*))?\}`) })

func (v *validator) bad(id, format string, args ...any) {
	v.problems = append(v.problems, fmt.Sprintf("pack %s: action %q: %s", v.pack, id, fmt.Sprintf(format, args...)))
}

// ValidateActions checks actions as the planner does, for packs' own tests: the descriptor's
// pools and step kinds, members, inputs, outputs, run, key material. It returns every problem.
func ValidateActions(d protocol.Descriptor, members []string, packages []protocol.ResolvedPackage, actions []protocol.Action) []string {
	v := validator{pack: d.Pack, desc: d, members: map[string]bool{}, known: map[string]*PlannedAction{}, packages: map[string]protocol.ResolvedPackage{}}
	for _, m := range members {
		v.members[m] = true
	}
	for _, p := range packages {
		v.packages[p.Package] = p
		v.packages[p.Package+"@"+p.Version] = p
	}
	v.check(actions)
	return v.problems
}

// check validates the answer and returns its actions that passed.
func (v *validator) check(actions []protocol.Action) []protocol.Action {
	mine := map[string]*protocol.Action{}
	for i := range actions {
		a := &actions[i]
		if a.ID == "" {
			v.bad("", "no id")
			continue
		}
		if _, dup := mine[a.ID]; dup || v.known[a.ID] != nil {
			v.bad(a.ID, "id is not unique in the plan")
			continue
		}
		mine[a.ID] = a
	}
	outputsOf := func(id string) []protocol.OutputDecl {
		if a := mine[id]; a != nil {
			return a.Outputs
		}
		if pa := v.known[id]; pa != nil {
			return pa.Outputs
		}
		return nil
	}
	kinds := map[string]bool{}
	for _, k := range v.desc.StepKinds {
		kinds[k.Kind] = true
	}
	pools := map[string]bool{}
	for _, w := range v.desc.Workers {
		pools[w.Pool] = true
	}
	var ok []protocol.Action
	for i := range actions {
		a := &actions[i]
		if a.ID == "" || mine[a.ID] != a {
			continue
		}
		before := len(v.problems)
		v.one(a, mine, outputsOf, kinds, pools)
		if len(v.problems) == before {
			ok = append(ok, *a)
		}
	}
	return ok
}

// inputs checks what an action, or an image's layer, reads, and answers the names it gives them.
func (v *validator) inputs(id string, ins []protocol.Input, mine map[string]*protocol.Action, outputsOf func(string) []protocol.OutputDecl) map[string]bool {
	names := map[string]bool{}
	for i, in := range ins {
		where := fmt.Sprintf("input %d (%s)", i, in.Role)
		if in.Role == "" {
			v.bad(id, "%s: no role", where)
		}
		if in.Name != "" {
			names[in.Name] = true
		}
		sources := 0
		for _, s := range []string{in.Path, in.Glob, in.Action, in.Package, in.Env, in.Digest} {
			if s != "" {
				sources++
			}
		}
		if sources != 1 {
			v.bad(id, "%s: want exactly one of path, glob, action, package, env, digest", where)
			continue
		}
		if (in.Output != "" || in.Interface || in.State) && in.Action == "" {
			v.bad(id, "%s: output, interface and state go with action", where)
		}
		switch in.Base {
		case "", protocol.BaseMember:
		case protocol.BaseWorkspace:
			if in.Path == "" && in.Glob == "" {
				v.bad(id, "%s: base goes with path or glob", where)
			}
		default:
			v.bad(id, "%s: base %q (member or workspace)", where, in.Base)
		}
		if len(in.Exclude) > 0 && in.Glob == "" && !in.Names {
			v.bad(id, "%s: exclude goes with glob or names", where)
		}
		for _, e := range in.Exclude {
			if !safeGlob(e) {
				v.bad(id, "%s: exclude %q must be a relative glob, without . or ..", where, e)
			}
		}
		if in.Version != "" && in.Package == "" {
			v.bad(id, "%s: version goes with package", where)
		}
		if in.Tree && in.Path == "" {
			v.bad(id, "%s: tree goes with path", where)
		}
		if in.Names && (in.Path == "" || in.Tree) {
			v.bad(id, "%s: names goes with path, and not with tree", where)
		}
		switch {
		case in.Path != "":
			// A tree may be its base itself.
			if !action.IsSafeRelative(in.Path) && !((in.Tree || in.Names) && in.Path == ".") {
				v.bad(id, "%s: path %q must be relative to its base, without . or ..", where, in.Path)
			}
		case in.Glob != "":
			if !safeGlob(in.Glob) {
				v.bad(id, "%s: glob %q must be relative to its base, without . or ..", where, in.Glob)
			}
		case in.Action != "":
			if in.Action == id {
				v.bad(id, "%s: names its own action", where)
				break
			}
			decls := outputsOf(in.Action)
			if decls == nil && mine[in.Action] == nil && v.known[in.Action] == nil {
				v.bad(id, "%s: action %q is not planned", where, in.Action)
				break
			}
			if in.State {
				if in.Output != "" || in.Interface {
					v.bad(id, "%s: state names an action's state directory, not an output", where)
				} else if up := v.planned(in.Action, mine); up != nil && !up.State {
					v.bad(id, "%s: action %s asks for no state", where, in.Action)
				}
				break
			}
			var found *protocol.OutputDecl
			for j := range decls {
				if decls[j].Name == in.Output {
					found = &decls[j]
				}
			}
			if found == nil {
				v.bad(id, "%s: action %s has no output %q", where, in.Action, in.Output)
			} else if in.Interface && found.Interface == nil {
				v.bad(id, "%s: asks for the interface of %s/%s, which declares none", where, in.Action, in.Output)
			}
		case in.Package != "":
			key := in.Package
			if in.Version != "" {
				key += "@" + in.Version
			}
			if _, ok := v.packages[key]; !ok {
				v.bad(id, "%s: package %s is not in the pack's resolution", where, key)
			}
		case in.Env != "":
			if !action.IsEnvName(in.Env) {
				v.bad(id, "%s: env %q is not a variable name", where, in.Env)
			}
		case in.Digest != "":
			if !isDigest(in.Digest) {
				v.bad(id, "%s: digest %q is not <algorithm>:<hex>", where, in.Digest)
			}
		}
	}
	return names
}

func (v *validator) one(a *protocol.Action, mine map[string]*protocol.Action, outputsOf func(string) []protocol.OutputDecl, kinds, pools map[string]bool) {
	if !v.members[a.Member] {
		v.bad(a.ID, "member %q is not one this request planned", a.Member)
	}
	if !action.ValidKind(a.Kind) {
		v.bad(a.ID, "kind %q is not <namespace>:<step>", a.Kind)
	} else if len(kinds) > 0 && !kinds[a.Kind] {
		v.bad(a.ID, "kind %s is not among the pack's step kinds", a.Kind)
	}
	// logins: a registry's realm and the http(s) URL its client opens, never a user on the URL
	for _, l := range a.Logins {
		u, err := url.Parse(l.URL)
		switch {
		case l.Realm == "":
			v.bad(a.ID, "a login names no realm")
		case err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "":
			v.bad(a.ID, "login %s: %s is not an http(s) URL", l.Realm, webreq.Redact(l.URL))
		case u.User != nil:
			v.bad(a.ID, "login %s: the URL carries user information, which a plan never holds", l.Realm)
		}
		if a.Run.Worker == nil {
			v.bad(a.ID, "login %s: only a worker execution asks for logins", l.Realm)
		}
	}
	// outputs
	outs := map[string]protocol.OutputDecl{}
	for _, o := range a.Outputs {
		if !outputName().MatchString(o.Name) {
			v.bad(a.ID, "output name %q: want a word", o.Name)
		}
		if _, dup := outs[o.Name]; dup {
			v.bad(a.ID, "output %s declared twice", o.Name)
		}
		outs[o.Name] = o
		if !action.IsSafeRelative(o.Path) {
			v.bad(a.ID, "output %s: path %q must be relative, /-separated, without . or ..", o.Name, o.Path)
		}
		if o.Kind != "file" && o.Kind != "dir" {
			v.bad(a.ID, "output %s: kind %q (file or dir)", o.Name, o.Kind)
		}
		switch o.Base {
		case "", protocol.BaseOut:
			if strings.HasPrefix(o.Path, recReserved) {
				v.bad(a.ID, "output %s: a path under the output directory may not start with %q", o.Name, recReserved)
			}
		case protocol.BaseMember, protocol.BaseWorkspace:
			if v.desc.Depth == protocol.DepthOwn {
				v.bad(a.ID, "output %s: base %s puts it in the source tree, which a pack at depth own may not (its outputs live under jkd's output directory)", o.Name, o.Base)
			}
		default:
			v.bad(a.ID, "output %s: base %q (out, member or workspace)", o.Name, o.Base)
		}
		switch o.Store {
		case "", protocol.StoreFiles, protocol.StorePacked:
			if v.desc.Depth == protocol.DepthObserve {
				v.bad(a.ID, "output %s: a pack at depth observe keeps only digests (store digest)", o.Name)
			}
		case protocol.StoreDigest:
			if o.Marker != "" && (o.Kind != "dir" || (o.Base != protocol.BaseMember && o.Base != protocol.BaseWorkspace) ||
				!action.IsSafeRelative(o.Marker) || !markerInside(a.Outputs, o)) {
				v.bad(a.ID, "output %s: a store digest output judged by a marker is a directory in the source tree (kind dir, base member or workspace) holding it, or one beside such a directory of the action", o.Name)
			}
		case protocol.StoreMarked:
			switch {
			case v.desc.Depth == protocol.DepthObserve:
				v.bad(a.ID, "output %s: a pack at depth observe keeps only digests (store digest)", o.Name)
			case o.Kind != "dir" || (o.Base != protocol.BaseMember && o.Base != protocol.BaseWorkspace):
				v.bad(a.ID, "output %s: store marked keeps a directory in the source tree (kind dir, base member or workspace)", o.Name)
			case !action.IsSafeRelative(o.Marker) || !markerInside(a.Outputs, o):
				v.bad(a.ID, "output %s: store marked needs a marker, a file inside one marked output of the action (its path relative to the same base)", o.Name)
			}
		default:
			v.bad(a.ID, "output %s: store %q (files, packed, digest or marked)", o.Name, o.Store)
		}
		if o.Marker != "" && o.Store != protocol.StoreMarked && o.Store != protocol.StoreDigest {
			v.bad(a.ID, "output %s: a marker is store marked's or store digest's", o.Name)
		}
		for _, s := range o.Scratch {
			if o.Kind != "dir" || inPlace(o) || !action.IsSafeRelative(s) {
				v.bad(a.ID, "output %s: scratch %q is a relative path below a directory output that jkd clears (store files or packed)", o.Name, s)
			}
		}
		if o.KeepTimes && o.Store != protocol.StorePacked {
			v.bad(a.ID, "output %s: keepTimes needs store packed (the archive holds the times)", o.Name)
		}
	}
	for _, r := range a.Reports {
		if o, ok := outs[r.Output]; ok && inPlace(o) {
			v.bad(a.ID, "report %s: a report output is kept and replayed, so its store cannot be %s", r.Output, o.Store)
		}
	}
	for _, o := range a.Outputs {
		if o.Interface == nil {
			continue
		}
		switch o.Interface.From {
		case "self", "reported":
		case "output":
			t, ok := outs[o.Interface.Output]
			if !ok || t.Name == o.Name {
				v.bad(a.ID, "output %s: interface names output %q, not another output of the action", o.Name, o.Interface.Output)
			}
		default:
			v.bad(a.ID, "output %s: interface from %q", o.Name, o.Interface.From)
		}
	}
	names := v.inputs(a.ID, a.Inputs, mine, outputsOf)
	for _, d := range a.Deps {
		if mine[d] == nil && v.known[d] == nil {
			v.bad(a.ID, "dep %q is not planned", d)
		}
	}
	// run
	switch {
	case a.Run.Worker != nil && a.Run.Exec == nil:
		if !pools[a.Run.Worker.Pool] {
			v.bad(a.ID, "worker pool %q is not in the pack's descriptor", a.Run.Worker.Pool)
		}
	case a.Run.Exec != nil && a.Run.Worker == nil:
		if len(a.Run.Exec.Argv) == 0 || a.Run.Exec.Argv[0] == "" {
			v.bad(a.ID, "exec argv is empty")
		}
		for _, pp := range a.Run.Exec.Problems {
			if _, err := regexp.Compile(pp.Regexp); err != nil || pp.Regexp == "" {
				v.bad(a.ID, "problem pattern %q: %v", pp.Regexp, err)
			}
		}
		for _, c := range a.Run.Exec.Chatter {
			if _, err := regexp.Compile(c); err != nil || c == "" {
				v.bad(a.ID, "chatter pattern %q: %v", c, err)
			}
		}
		if a.Run.Exec.Cwd != "" && !action.IsSafeRelative(a.Run.Exec.Cwd) {
			v.bad(a.ID, "exec cwd %q must be relative to the member", a.Run.Exec.Cwd)
		}
		for _, s := range append(append([]string{}, a.Run.Exec.Argv...), mapValues(a.Run.Exec.Env)...) {
			for _, m := range execRef().FindAllStringSubmatch(s, -1) {
				switch m[1] {
				case "toolchain":
					if a.Toolchain == "" {
						v.bad(a.ID, "exec uses ${toolchain} but the action names no toolchain")
					}
				case "memoryBytes", "memoryMiB", "pack", "exe", "os", "arch", "pathListSep":
				case "testTimes":
					if a.Tests == nil {
						v.bad(a.ID, "exec uses ${testTimes} but the action runs no tests")
					}
				case "state":
					if !a.State {
						v.bad(a.ID, "exec uses ${state} but the action asks for no state")
					}
				case "input":
					if !names[m[2]] && !hasRole(a.Inputs, m[2]) {
						v.bad(a.ID, "exec uses ${input:%s}, which names no input", m[2])
					}
				case "env":
					if !slices.ContainsFunc(a.Inputs, func(in protocol.Input) bool { return in.Env != "" && in.Env == m[2] }) {
						v.bad(a.ID, "exec uses ${env:%s}, which is no input of the action", m[2])
					}
				case "output":
					if _, ok := outs[m[2]]; !ok {
						v.bad(a.ID, "exec uses ${output:%s}, which names no output", m[2])
					}
				default:
					v.bad(a.ID, "exec: unknown substitution %s", m[0])
				}
			}
		}
	default:
		v.bad(a.ID, "run needs exactly one of worker and exec")
	}
	if e := a.Run.Exec; e != nil {
		for _, s := range []struct{ field, name string }{{"stdout", e.Stdout}, {"stderr", e.Stderr}} {
			if s.name == "" {
				continue
			}
			if o, ok := outs[s.name]; !ok || o.Kind != "file" {
				v.bad(a.ID, "exec %s names %q, which is not a declared file output", s.field, s.name)
			}
		}
	}
	for _, r := range a.Reports {
		if _, ok := outs[r.Output]; !ok {
			v.bad(a.ID, "report %q is not a declared output", r.Output)
		}
		if r.Format == "" {
			v.bad(a.ID, "report %s has no format", r.Output)
		}
		if r.Kept == nil {
			continue
		}
		switch {
		case a.Run.Exec == nil:
			v.bad(a.ID, "report %s: kept needs an exec action (its output lines say what the tool found current)", r.Output)
		case r.Format == protocol.ReportGraph:
			v.bad(a.ID, "report %s: a %s report is kept apart from the outputs, not in place", r.Output, protocol.ReportGraph)
		}
		if r.Kept.Current != "" {
			if _, err := regexp.Compile(r.Kept.Current); err != nil {
				v.bad(a.ID, "report %s: kept current pattern %q: %v", r.Output, r.Kept.Current, err)
			}
		}
	}
	// toolchain, target, key
	if a.Toolchain != "" {
		if _, err := action.ParseToolchain(a.Toolchain); err != nil {
			v.bad(a.ID, "toolchain: %v", err)
		}
	} else if a.ToolchainSoft {
		v.bad(a.ID, "toolchainSoft without a toolchain")
	}
	kindsSeen := map[string]bool{}
	if tc, err := action.ParseToolchain(a.Toolchain); err == nil {
		kindsSeen[tc.Kind] = true
	}
	for _, t := range a.Tools {
		tc, err := action.ParseToolchain(t)
		if err != nil {
			v.bad(a.ID, "tool %q: %v", t, err)
			continue
		}
		if kindsSeen[tc.Kind] {
			v.bad(a.ID, "tool %s: the action already names a toolchain of kind %s", t, tc.Kind)
		}
		kindsSeen[tc.Kind] = true
	}
	if a.Target != nil && (a.Target.OS == "" || a.Target.Arch == "") {
		v.bad(a.ID, "target needs os and arch")
	}
	if a.Key.Version == "" {
		v.bad(a.ID, "key.version is empty")
	}
	seen := map[string]bool{}
	for _, k := range a.Key.Material {
		if k.Name == "" || seen[k.Name] {
			v.bad(a.ID, "key material %q empty or repeated", k.Name)
		}
		seen[k.Name] = true
		if (k.Value == nil) == (k.Digest == "") {
			v.bad(a.ID, "key material %s: want exactly one of value and digest", k.Name)
		}
		if k.Digest != "" && !isDigest(k.Digest) {
			v.bad(a.ID, "key material %s: digest %q is not <algorithm>:<hex>", k.Name, k.Digest)
		}
	}
	if c := a.Cost; c != nil && (c.Weight < 0 || c.MemoryBytes < 0 || c.Threads < 0) {
		v.bad(a.ID, "cost must not be negative")
	}
	if t := a.Tests; t != nil {
		switch t.Results {
		case "neutral":
		case "native":
			if len(a.Reports) == 0 {
				v.bad(a.ID, "tests.results native, and the action declares no reports")
			}
		default:
			v.bad(a.ID, "tests.results %q (neutral or native)", t.Results)
		}
		if w := t.Whole; w != nil {
			switch {
			case w.ID != a.ID || w.Member != a.Member || w.Kind != a.Kind:
				v.bad(a.ID, "tests.whole is another action (%s, member %s, kind %s): it must be this one over the whole suite", w.ID, w.Member, w.Kind)
			case w.Tests == nil || w.Tests.Whole != nil:
				v.bad(a.ID, "tests.whole must run tests, and select none")
			default:
				v.one(w, mine, outputsOf, kinds, pools)
			}
		}
	}
}

func hasRole(ins []protocol.Input, role string) bool {
	for _, in := range ins {
		if in.Role == role {
			return true
		}
	}
	return false
}

func safeGlob(g string) bool {
	if g == "" || strings.HasPrefix(g, "/") || strings.Contains(g, `\`) {
		return false
	}
	for _, seg := range strings.Split(g, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		if _, err := path.Match(seg, ""); err != nil {
			return false
		}
	}
	return true
}

var digestRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z0-9]+:[0-9a-f]{16,}$`) })

func isDigest(s string) bool { return digestRE().MatchString(s) }

// checkTreeOutputs refuses two in-tree outputs of a plan (base member or workspace) where one
// path is, or lies under, the other, whichever members declare them, and an in-tree output under
// jkd's output root. It returns the outputs' absolute paths, which no glob walks.
func checkTreeOutputs(actions map[string]*PlannedAction, outputRoot string) (map[string]bool, []string) {
	type owner struct{ action, output, path string }
	var all []owner
	for _, id := range slices.Sorted(maps.Keys(actions)) {
		pa := actions[id]
		for _, o := range pa.Outputs {
			if o.Base != protocol.BaseMember && o.Base != protocol.BaseWorkspace {
				continue
			}
			all = append(all, owner{pa.ID, o.Name, filepath.Clean(pa.outputPath(o))})
		}
	}
	var problems []string
	paths := map[string]bool{}
	for i, a := range all {
		paths[a.path] = true
		if outputRoot != "" && (osfile.Holds(outputRoot, a.path) || osfile.Holds(a.path, outputRoot)) {
			problems = append(problems, fmt.Sprintf("output %s/%s (%s) overlaps jkd's output directory %s", a.action, a.output, a.path, outputRoot))
		}
		for _, b := range all[i+1:] {
			if osfile.Holds(b.path, a.path) || osfile.Holds(a.path, b.path) {
				problems = append(problems, fmt.Sprintf("output %s/%s (%s) overlaps %s/%s (%s)", a.action, a.output, a.path, b.action, b.output, b.path))
			}
		}
	}
	return paths, problems
}

// checkOverlaps refuses two outputs of one member where one path is, or lies under, the other:
// a restore of one would clobber the other.
func checkOverlaps(byMember map[string][]*PlannedAction) []string {
	var out []string
	for _, member := range slices.Sorted(maps.Keys(byMember)) {
		type owner struct{ action, output, path string }
		var all []owner
		for _, a := range byMember[member] {
			for _, o := range a.Outputs {
				if o.Base == protocol.BaseMember || o.Base == protocol.BaseWorkspace {
					continue // checkTreeOutputs compares those across the plan
				}
				all = append(all, owner{a.ID, o.Name, o.Path})
			}
		}
		for i := range all {
			for j := i + 1; j < len(all); j++ {
				p, q := all[i].path, all[j].path
				if p == q || strings.HasPrefix(q, p+"/") || strings.HasPrefix(p, q+"/") {
					out = append(out, fmt.Sprintf("member %s: output %s/%s (%s) overlaps %s/%s (%s)",
						member, all[i].action, all[i].output, p, all[j].action, all[j].output, q))
				}
			}
		}
	}
	return out
}

// planned is the action id names, from this answer or an earlier one (nil when neither has it).
func (v *validator) planned(id string, mine map[string]*protocol.Action) *protocol.Action {
	if a := mine[id]; a != nil {
		return a
	}
	if pa := v.known[id]; pa != nil {
		return &pa.Action
	}
	return nil
}

// markerInside reports whether output o's marker lies strictly inside one output of outs with o's
// store and base.
func markerInside(outs []protocol.OutputDecl, o protocol.OutputDecl) bool {
	for _, m := range outs {
		if m.Store == o.Store && m.Base == o.Base && strings.HasPrefix(o.Marker, m.Path+"/") {
			return true
		}
	}
	return false
}
