package nodepack

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// The build script of a workspace's root, which [node] build names, reads the workspace and writes in it
// as it likes. What of that jk knows and what it does not decides when it is run again:
//
//   - its inputs are every file of the workspace but what other builds write and caches (rootReads). A
//     folder it writes that nothing declares is among them: a result whose inputs it moved is not kept
//     (protocol.Input.Written), and a later one is good only while the folder is as it was;
//   - its outputs are, beside its own, those of the packages no script of their own builds
//     (builtByRoot), kept by digest alone: they are never emptied (a tool that notes what it wrote, as
//     tsc -b does, would leave them so) and never laid down in the script's stead. Where one is
//     missing or another (a second checkout, an edit), the script runs;
//   - beside a package with a build of its own, whose output it may add to (declarations, a licence
//     copied to each dist), it is not replayed at all, unless what it writes is told (tellsWrites);
//   - its packages' tests come after it and are keyed on what it wrote, or, beside such a package, on all
//     that it read. So are the builds and type-checks that use a package it builds; it comes after the
//     other packages' builds, whose output it may read or add to.

// hasBuild reports whether jk runs a build script of the member.
func (m *member) hasBuild() bool { return m.builds(want{build: true}) }

// rootBuilder is the install root whose build script, run because [node] build names it, stands for the
// one u has not; nil when u has its own or there is none.
func (p *Pack) rootBuilder(root string, u *member) *member {
	if u.hasBuild() {
		return nil
	}
	return p.builtRoot(root, u)
}

// builtRoot is the install root around u whose build script [node] build names, nil for none.
func (p *Pack) builtRoot(root string, u *member) *member {
	return p.findMember(root, func(m *member) bool { return m.id != u.id && m.root && m.hasBuild() && osfile.Holds(m.dir, u.dir) })
}

// entries are the paths the package's package.json gives those who import or run it.
func (m *member) entries() []string {
	var out []string
	for _, raw := range []json.RawMessage{m.pj.Main, m.pj.Module, m.pj.Types, m.pj.Typings, m.pj.Browser, m.pj.Exports, m.pj.Bin} {
		for _, e := range jsonStrings(raw) {
			if e = path.Clean(filepath.ToSlash(e)); e != filePackageJSON {
				out = append(out, e)
			}
		}
	}
	return out
}

// entryOutput is the directory, an output by its name, that an entry of the package lies in; "" for none.
func entryOutput(pj *PackageJSON) string {
	for _, e := range (&member{pj: pj}).entries() {
		if first, _, below := strings.Cut(e, "/"); below && slices.Contains(outputNames, first) {
			return first
		}
	}
	return ""
}

// tellsOutput reports whether the member's files say that a build writes m.out.Dir: [node] out, a
// framework, TypeScript's outDir, or an entry of its package.json. It asks nothing of what a build
// left, so it answers alike before the first and after.
func (m *member) tellsOutput() bool {
	return m.cfg.Out != "" || m.out.Framework != "plain" || slices.ContainsFunc(m.entries(), func(e string) bool {
		return e == m.out.Dir || strings.HasPrefix(e, m.out.Dir+"/")
	})
}

// waitsForBuild reports whether u, which has no build script, is of use only once another built it:
// its files say so, or its sources lie in src and no entry leads there.
func (m *member) waitsForBuild() bool {
	if m.tellsOutput() {
		return true
	}
	if fi, err := os.Stat(filepath.Join(m.dir, "src")); err != nil || !fi.IsDir() {
		return false
	}
	return !slices.ContainsFunc(m.entries(), func(e string) bool { return strings.HasPrefix(e, "src/") })
}

// written is the directory below u that a build jk runs writes, u's own or its root's; "" for none: what
// lies in a dist that no build writes is a source like any other.
func (p *Pack) written(root string, u *member) string {
	if u.out.Dir != "" && (u.hasBuild() || u.tellsOutput() && p.rootBuilder(root, u) != nil) {
		return u.out.Dir
	}
	return ""
}

// below are the members in m's directory, m left out.
func (p *Pack) below(root string, m *member) []*member {
	var out []*member
	for _, u := range p.members.In(root) {
		if u != m && u.id != m.id && osfile.Holds(m.dir, u.dir) {
			out = append(out, u)
		}
	}
	slices.SortFunc(out, func(a, b *member) int { return strings.Compare(a.id, b.id) })
	return out
}

// frameworkState are directories a framework's build or its dev server writes: of a package that no script of
// its own builds, the root's build may be what writes them, and one that is there is an input.
var frameworkState = []string{".svelte-kit", ".next", ".nuxt", ".output"}

// ownInputs are the files the member's own scripts read: its own, and those of the members in its
// directory, for a script reads what it likes there.
func (p *Pack) ownInputs(root string, m *member) []protocol.Input {
	ex := p.sourceExcludes(root, m)
	if len(m.nested) > 0 {
		ex = p.excludesBelow(root, m.dir)
		for _, n := range m.nested { // another pack's among them
			for _, e := range neverSources() {
				ex = append(ex, path.Join(n, e))
			}
		}
		slices.Sort(ex)
		ex = slices.Compact(ex)
		if m.root && m.hasBuild() {
			for _, u := range p.below(root, m) {
				if rel, ok := relIn(m.dir, u.dir); ok && !u.hasBuild() {
					ex = slices.DeleteFunc(ex, func(e string) bool {
						return slices.ContainsFunc(frameworkState, func(d string) bool { return e == rel+"/"+d+"/**" })
					})
				}
			}
		}
	}
	return []protocol.Input{{Role: "source", Glob: "**", Exclude: slices.Clip(ex)}}
}

// rootOutputs adds to build, the root m's, what it writes in the packages it builds, and says when
// it may not be replayed.
func (p *Pack) rootOutputs(root string, m *member, build *protocol.Action) {
	build.Cost = dirLock(m)
	n := 0
	for _, u := range p.below(root, m) {
		rel, _ := relIn(m.dir, u.dir)
		build.Cost.Locks = append(build.Cost.Locks, dirLock(u).Locks...)
		if u.hasBuild() {
			if !m.tellsWrites(u) {
				no := false
				build.Cacheable = &no
			}
			continue
		}
		at := path.Join(rel, u.out.Dir)
		if p.rootBuilder(root, u) != m || p.written(root, u) == "" || slices.ContainsFunc(build.Outputs, func(o protocol.OutputDecl) bool {
			return o.Path == at || strings.HasPrefix(o.Path, at+"/") || strings.HasPrefix(at, o.Path+"/")
		}) {
			continue
		}
		n++
		build.Outputs = append(build.Outputs, protocol.OutputDecl{Name: fmt.Sprintf("package-%d", n), Path: at, Kind: "dir", Base: protocol.BaseMember, Store: protocol.StoreDigest, Optional: true})
		if es, err := os.ReadDir(filepath.Join(u.dir, filepath.FromSlash(u.out.Dir))); err == nil && len(es) > 0 {
			continue
		}
		// Removed, but for the compiler's notes of what it wrote there: with them it would write nothing.
		for i, f := range buildInfos(u) {
			build.Outputs = append(build.Outputs, protocol.OutputDecl{Name: fmt.Sprintf("package-%d-info-%d", n, i+1), Path: path.Join(rel, f), Kind: "file", Base: protocol.BaseMember, Optional: true})
		}
	}
}

// tellsWrites reports whether the member's build script, tsc -b alone, says by its configurations what it
// writes, and none of that lies in the output of u.
func (m *member) tellsWrites(u *member) bool {
	words := shellWords(m.pj.Scripts[m.buildScript()])
	if len(words) < 2 || words[0] != "tsc" || words[1] != "-b" && words[1] != "--build" {
		return false
	}
	for _, w := range words[2:] {
		if !strings.HasPrefix(w, "-") {
			return false // projects of its own choice
		}
	}
	out := filepath.Join(u.dir, filepath.FromSlash(u.out.Dir))
	for _, f := range followTSConfigs(m.dir).files {
		b, err := os.ReadFile(f)
		if err != nil || strings.Contains(string(b), "declarationDir") || strings.Contains(string(b), "outFile") {
			return false
		}
		if at := settingsOf(f, nil).outDir; at != "" && (osfile.Holds(out, at) || osfile.Holds(at, out)) {
			return false
		}
	}
	return true
}

// afterRoot reports whether what x does waits for the build of the workspace's root r: x is a package that
// it builds, or uses one.
func (p *Pack) afterRoot(pc *planCtx, r, x *member, seen map[*member]bool) bool {
	if seen[x] {
		return false
	}
	seen[x] = true
	if p.rootBuilder(pc.root, x) == r && x.waitsForBuild() {
		return true
	}
	return slices.ContainsFunc(pc.outside[x.id].members, func(u *member) bool { return p.afterRoot(pc, r, u, seen) })
}

// followRootBuilds puts the builds of workspaces' roots in their place among the plan's actions.
func (p *Pack) followRootBuilds(pc *planCtx, acts []protocol.Action) {
	of := func(a *protocol.Action) *member { return p.members.Get(pc.root, a.Member) }
	needed := neededOf(acts)
	for i := range acts {
		r := &acts[i]
		m := of(r)
		if r.Kind != KindBuild || !m.root {
			continue
		}
		var wrote []protocol.Input
		for _, o := range r.Outputs {
			if o.Kind == "dir" {
				wrote = append(wrote, protocol.Input{Role: "upstream", Name: "upstream-" + r.ID + "-" + o.Name, Action: r.ID, Output: o.Name})
			}
		}
		if rel, ok := osfile.Below(pc.root, m.dir); ok && r.Cacheable != nil {
			rel = filepath.ToSlash(rel)
			in := protocol.Input{Role: "source", Glob: path.Join(rel, "**"), Base: protocol.BaseWorkspace, Written: true}
			for _, e := range r.Inputs[0].Exclude {
				in.Exclude = append(in.Exclude, path.Join(rel, e))
			}
			wrote = append(wrote, in)
		}
		for j := range acts {
			a := &acts[j]
			x := of(a)
			if i == j || a.Kind != KindBuild && a.Kind != KindCheck && a.Kind != KindTest {
				continue
			}
			inside := x == m || osfile.Holds(m.dir, x.dir)
			after := x != m && p.afterRoot(pc, m, x, map[*member]bool{})
			switch {
			case after || a.Kind == KindTest && inside:
				a.Inputs = append(slices.Clip(a.Inputs), wrote...)
				if a.Tests != nil && a.Tests.Whole != nil {
					a.Tests.Whole.Inputs = append(slices.Clip(a.Tests.Whole.Inputs), wrote...)
				}
				// What the root itself uses of them is not built yet.
				r.Inputs = slices.DeleteFunc(slices.Clone(r.Inputs), func(in protocol.Input) bool { return in.Action == a.ID })
			case a.Kind == KindBuild && inside && needed[a.ID]:
				r.Deps = append(slices.Clip(r.Deps), a.ID)
			}
		}
	}
}

// neededOf are the actions that run: those not on demand, and what they name.
func neededOf(acts []protocol.Action) map[string]bool {
	byID := map[string]*protocol.Action{}
	for i := range acts {
		byID[acts[i].ID] = &acts[i]
	}
	needed := map[string]bool{}
	var need func(id string)
	need = func(id string) {
		a := byID[id]
		if a == nil || needed[id] {
			return
		}
		needed[id] = true
		for _, d := range a.Deps {
			need(d)
		}
		for _, in := range a.Inputs {
			need(in.Action)
		}
	}
	for i := range acts {
		if !acts[i].OnDemand {
			need(acts[i].ID)
		}
	}
	return needed
}
