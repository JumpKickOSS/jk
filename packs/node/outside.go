package nodepack

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/treekey"
	"jumpkick.build/jk/protocol"
)

// What a member's build, type-check and tests read outside its own directory. They are its inputs
// as its own files are, and a change of one runs its whole suite (relatedFiles), since no import
// graph a runner keeps reaches past the change jk was told of.
type outsideReads struct {
	inputs []protocol.Input
	trees  []sourceTree // the source trees of the workspace packages used, built or not
	files  []string     // the shared configuration files, absolute
}

// sourceTree is a directory whose files are read, but the excluded ones (relative to it).
type sourceTree struct {
	dir     string
	exclude []string
}

// sharedConfig are the files tools look for in the directories above a package: TypeScript's, any
// tool's *.config.*, Babel's, PostCSS's, SWC's and browserslist's own names, the environment files, and
// package.json (browserslist, babel, postcss and jest settings live there too).
var sharedConfig = []string{"tsconfig*.json", "jsconfig*.json", "*.config.*", ".babelrc*", ".postcssrc*", ".swcrc*",
	".browserslistrc", ".env*", filePackageJSON}

// outsideReads finds what m reads outside its directory, under the workspace's root:
//
//   - the workspace packages it uses, and those they use, whatever they are: a package that is
//     built is read by its output and its package.json, and by its sources too when an entry of
//     its package.json is not in the output; one that builds nothing by its sources;
//   - the shared configuration in each directory above it (sharedConfig);
//   - the files its tsconfig.json files extend or reference, and the referenced projects' sources.
func (p *Pack) outsideReads(m *member, pc *planCtx, w want) outsideReads {
	var r outsideReads
	seen := map[string]bool{}
	file := func(role, f string) {
		if seen[f] {
			return
		}
		seen[f] = true
		r.files = append(r.files, f)
		if rel, ok := relIn(pc.root, f); ok {
			r.inputs = append(r.inputs, protocol.Input{Role: role, Path: rel, Base: protocol.BaseWorkspace})
		} else {
			r.inputs = append(r.inputs, protocol.Input{Role: role, Name: filepath.ToSlash(f), Digest: "sha256:" + treekey.FileSum(f)})
		}
	}
	tree := func(t sourceTree) {
		if rel, ok := relIn(pc.root, t.dir); ok {
			in := protocol.Input{Role: "source", Glob: path.Join(rel, "**"), Base: protocol.BaseWorkspace}
			for _, e := range t.exclude {
				in.Exclude = append(in.Exclude, path.Join(rel, e))
			}
			r.inputs = append(r.inputs, in)
		} else {
			s := snapshot{}
			s.add(t, "")
			r.inputs = append(r.inputs, protocol.Input{Role: "source", Name: filepath.ToSlash(t.dir), Digest: s.digest()})
		}
	}
	queued := map[*member]bool{m: true}
	var queue []*member
	use := func(u *member) {
		if u != nil && !queued[u] {
			queued[u] = true
			queue = append(queue, u)
		}
	}
	// settings adds the configuration that applies to the sources of u, and the packages its
	// tsconfig files lead to.
	settings := func(u *member) {
		for _, f := range pc.sharedConfig(u.dir) {
			file("config", f)
		}
		files, dirs, names := followTSConfigs(u.dir)
		for _, f := range files {
			if !within(f, m.dir) {
				file("config", f)
			}
		}
		for _, n := range names {
			use(p.memberNamed(pc.root, n))
		}
		for _, d := range dirs {
			if within(d, m.dir) {
				continue
			}
			// A project of the member that holds this one (the workspace's root) is read alone, not with
			// all that member has.
			if o := p.memberAt(pc.root, d); o != nil && !within(m.dir, o.dir) {
				use(o)
			} else if !seen[d] {
				seen[d] = true
				t := sourceTree{dir: d, exclude: neverSources()}
				r.trees = append(r.trees, t)
				tree(t)
			}
		}
	}
	uses := func(u *member) {
		for _, id := range u.uses {
			use(p.member(pc.root, id))
		}
	}
	settings(m)
	uses(m)
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		uses(u)
		t := sourceTree{dir: u.dir, exclude: sourceExcludes(u)}
		r.trees = append(r.trees, t)
		if u.builds(w) {
			// Its build comes first, and its output is what node_modules links to.
			r.inputs = append(r.inputs, protocol.Input{Role: "upstream", Name: "upstream-" + u.id, Action: u.id + ":node:build", Output: u.out.Name()})
			file("manifest", filepath.Join(u.dir, filePackageJSON))
			if !u.entersSources() {
				continue
			}
		}
		tree(t)
		settings(u)
	}
	return r
}

// relIn is f relative to root, slashed; ok is false when it is not below it.
func relIn(root, f string) (string, bool) {
	rel, err := filepath.Rel(root, f)
	if root == "" || err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func (p *Pack) member(root, id string) *member {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.members[memberKey(root, id)]
}

// memberNamed is the workspace's member whose package a module specifier names ("@w/tsconfig" or
// "@w/tsconfig/base.json").
func (p *Pack) memberNamed(root, spec string) *member {
	return p.findMember(root, func(m *member) bool {
		return m.pj.Name != "" && (spec == m.pj.Name || strings.HasPrefix(spec, m.pj.Name+"/"))
	})
}

// memberAt is the workspace's innermost member holding dir.
func (p *Pack) memberAt(root, dir string) *member {
	return p.findMember(root, func(m *member) bool { return within(dir, m.dir) })
}

// findMember is the member of root's workspace match takes, the one of the longest directory.
func (p *Pack) findMember(root string, match func(*member) bool) *member {
	p.mu.Lock()
	defer p.mu.Unlock()
	var best *member
	for k, m := range p.members {
		if strings.HasPrefix(k, memberKey(root, "")) && match(m) && (best == nil || len(m.dir) > len(best.dir)) {
			best = m
		}
	}
	return best
}

// sharedConfig are the shared configuration files in the directories above dir, up to the root.
func (pc *planCtx) sharedConfig(dir string) []string {
	var out []string
	for d := filepath.Clean(dir); pc.root != "" && d != filepath.Clean(pc.root) && within(d, pc.root); {
		d = filepath.Dir(d)
		fs, ok := pc.configs[d]
		if !ok {
			fs = filesMatching(d, sharedConfig)
			pc.configs[d] = fs
		}
		out = append(out, fs...)
	}
	return out
}

// filesMatching are the files in dir whose name matches one of the patterns.
func filesMatching(dir string, patterns []string) []string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !slices.ContainsFunc(patterns, func(p string) bool { ok, _ := path.Match(p, n); return ok }) {
			continue
		}
		if f := filepath.Join(dir, n); isFile(f) {
			out = append(out, f)
		}
	}
	return out
}

// followTSConfigs reads the tsconfig and jsconfig files in dir and what they extend and reference,
// at any depth: the files read, the directories of the projects referenced (tsc -b reads their
// sources), and the packages extended by name.
func followTSConfigs(dir string) (files, projects, packages []string) {
	queue := filesMatching(dir, []string{"tsconfig*.json", "jsconfig*.json"})
	seen := map[string]bool{}
	for len(queue) > 0 {
		f := queue[0]
		queue = queue[1:]
		if seen[f] {
			continue
		}
		seen[f] = true
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		files = append(files, f)
		var tc struct {
			Extends    json.RawMessage `json:"extends"`
			References []struct {
				Path string `json:"path"`
			} `json:"references"`
		}
		if json.Unmarshal(stripJSONC(b), &tc) != nil {
			continue
		}
		for _, e := range jsonStrings(tc.Extends) {
			if !strings.HasPrefix(e, "./") && !strings.HasPrefix(e, "../") && e != ".." && e != "." && !filepath.IsAbs(e) {
				packages = append(packages, e)
				continue
			}
			at := fromDir(filepath.Dir(f), e)
			if !isFile(at) {
				at += ".json"
			}
			queue = append(queue, at)
		}
		for _, r := range tc.References {
			if r.Path == "" {
				continue
			}
			at := fromDir(filepath.Dir(f), r.Path)
			if !isFile(at) {
				at = filepath.Join(at, "tsconfig.json")
			}
			queue = append(queue, at)
			projects = append(projects, filepath.Dir(at))
		}
	}
	return files, projects, packages
}

func fromDir(dir, p string) string {
	p = filepath.FromSlash(p)
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(dir, p)
}

// jsonStrings are the strings a JSON value holds: itself, an array's, an object's values', at any
// depth.
func jsonStrings(raw json.RawMessage) []string {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return nil
	}
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			out = append(out, x)
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			for _, k := range sortedKeys(x) {
				walk(x[k])
			}
		}
	}
	walk(v)
	return out
}

// entersSources reports whether an importer of the built package may read files of it that its
// build does not write: an entry of its package.json outside the output, or none (Node then takes
// index.js in the package's own directory).
func (m *member) entersSources() bool {
	top := outputTop(m.out.Dir)
	entries := 0
	for _, raw := range []json.RawMessage{m.pj.Main, m.pj.Module, m.pj.Types, m.pj.Typings, m.pj.Browser, m.pj.Exports} {
		for _, e := range jsonStrings(raw) {
			e = path.Clean(e)
			if e == filePackageJSON {
				continue
			}
			entries++
			if e != top && !strings.HasPrefix(e, top+"/") {
				return true
			}
		}
	}
	return entries == 0
}
