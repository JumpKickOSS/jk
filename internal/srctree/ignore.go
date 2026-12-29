package srctree

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// IgnoreFile is the name of an ignore file: the root's and every nested one apply.
const IgnoreFile = ".gitignore"

// Ignores are the .gitignore rules found so far, by the slash directory they apply under ("."
// for the root).
type Ignores map[string]gitignore

// Add adds the rules of an ignore file's text to those that apply under the slash directory dir, and
// reports whether it held any.
func (ig Ignores) Add(dir, text string) bool {
	g := parseGitignore(text)
	if len(g) == 0 {
		return false
	}
	ig[dir] = append(ig[dir], g...)
	return true
}

// Match reports whether rel (a directory when dir) is ignored: the rules of every directory
// above it, from the root down, the last matching rule deciding. Directories are pruned as the
// walk meets them, so a path's own rules are enough.
func (ig Ignores) Match(rel string, dir bool) bool {
	if len(ig) == 0 {
		return false
	}
	ignored := false
	try := func(base, sub string) {
		if g := ig[base]; len(g) > 0 {
			if m, neg := g.decide(sub, dir); m {
				ignored = !neg
			}
		}
	}
	try(".", rel)
	for i := 0; i < len(rel); i++ {
		if rel[i] == '/' {
			try(rel[:i], rel[i+1:])
		}
	}
	return ignored
}

// Ignored reports whether the workspace path p (a file) is one the rules a walk read leave out:
// it, or a directory above it, is ignored. Those rules are every ignore file of a directory the
// walk entered, which are all a path's ancestors up to the first ignored one.
func (ig Ignores) Ignored(p string) bool {
	for i := 0; i < len(p); i++ {
		if p[i] == '/' && (ig.Match(p[:i], true) || ig.Emptied(p[:i]) && len(ig[p[:i]]) == 0) {
			return true
		}
	}
	return ig.Match(p, false)
}

// Emptied reports whether every path inside the directory rel is ignored by the rules found so
// far and none of them takes a path back (no negation applies there): "dir/**" or "dir/*", which
// leave the directory itself unignored. The directory's own .gitignore is not among them: the
// walk asks only when it has none.
func (ig Ignores) Emptied(rel string) bool {
	if len(ig) == 0 {
		return false
	}
	neg := func(base string) bool {
		return slices.ContainsFunc(ig[base], func(r ignoreRule) bool { return r.neg })
	}
	if neg(".") {
		return false
	}
	for i := 0; i < len(rel); i++ {
		if rel[i] == '/' && neg(rel[:i]) {
			return false
		}
	}
	// A name no rule can spell but a wildcard: matched only by a rule for every path inside.
	return ig.Match(rel+"/\x00", false)
}

// gitignore is one .gitignore file's rules, as git reads them: name and path globs (a [!…] class
// negated), a pattern with a slash before its end anchored to the file's directory, ** across
// directories (zero or more of them, but one or more at the end: "dir/**" is everything inside
// dir, not dir), a trailing / for directories only, a leading ! negating, a leading \ escaping
// # or !, trailing blanks dropped but an escaped one, lines ending CRLF.
type gitignore []ignoreRule

type ignoreRule struct {
	segs    Glob
	dirOnly bool
	neg     bool
	// above is the path to the root from the rule's directory, by its names, where that is a directory
	// above the root (Above); nil for the others.
	above []string
}

func parseGitignore(text string) gitignore {
	var out gitignore
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		if t := strings.TrimRight(line, " \t"); strings.HasSuffix(t, `\`) && len(t) < len(line) {
			line = t[:len(t)-1] + line[len(t):len(t)+1] // "a\ " keeps its escaped blank
		} else {
			line = t
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		r := ignoreRule{}
		if strings.HasPrefix(line, "!") {
			r.neg = true
			line = line[1:]
		} else if strings.HasPrefix(line, `\`) {
			line = line[1:]
		}
		if strings.HasSuffix(line, "/") {
			r.dirOnly = true
			line = strings.TrimRight(line, "/")
		}
		anchored := strings.Contains(line, "/")
		line = strings.TrimPrefix(line, "/")
		if line == "" {
			continue
		}
		parts := strings.Split(line, "/")
		bad := false
		for _, s := range parts {
			if _, err := path.Match(strings.ReplaceAll(s, "[!", "[^"), ""); err != nil {
				bad = true
			}
		}
		if bad {
			continue
		}
		if !anchored {
			r.segs = append(r.segs, pathSeg{kind: segAny})
		}
		for _, s := range parts {
			c := compileSeg(s)
			if c.kind == segAny && len(r.segs) > 0 && r.segs[len(r.segs)-1].kind == segAny {
				continue // a/**/**/b is a/**/b
			}
			r.segs = append(r.segs, c)
		}
		if n := len(r.segs); r.segs[n-1].kind == segAny {
			// At the end it is one or more: "dir/**" is what is inside dir, not dir.
			r.segs = append(r.segs[:n-1], pathSeg{kind: segStar}, pathSeg{kind: segAny})
		}
		out = append(out, r)
	}
	return out
}

// match reports whether the slash path rel (relative to the file's directory; a directory when
// dir) is ignored by these rules alone.
func (g gitignore) match(rel string, dir bool) bool {
	m, neg := g.decide(rel, dir)
	return m && !neg
}

// decide is the last rule matching rel: matched, and whether it negates.
func (g gitignore) decide(rel string, dir bool) (matched, neg bool) {
	own := strings.Split(rel, "/")
	parts := own
	var above []string // what parts begins with
	for _, r := range g {
		if r.dirOnly && !dir {
			continue
		}
		if len(r.above) != len(above) {
			above = r.above
			parts = append(slices.Clone(above), own...)
		}
		if r.segs.Match(parts) {
			matched, neg = true, r.neg
		}
	}
	return matched, neg
}

// checkout is the top of the git checkout the directory root is in, root itself in none.
func checkout(root string) string {
	for top := root; ; {
		if _, err := os.Lstat(filepath.Join(top, ".git")); err == nil {
			return top
		}
		up := filepath.Dir(top)
		if up == top {
			return root
		}
		top = up
	}
}

// Above are the rules that the ignore files above root, up to the top of its git checkout, have for
// what is below it: git applies them to a project in a directory of a repository too. None where they
// leave out the root itself, as a scratch directory's do: who works in it asks about its files.
func Above(root string) Ignores {
	out := Ignores{}
	top := checkout(root)
	if top == root {
		return out
	}
	ign, rel := IgnoresAt(root, filepath.Dir(root))
	base, err := filepath.Rel(top, root)
	if err != nil {
		return out
	}
	base = filepath.ToSlash(base)
	if ign.Match(base, true) || ign.Holds(base) {
		return out
	}
	names := strings.Split(base, "/")
	add := func(dir string, above []string) {
		for _, r := range ign[dir] {
			r.above = above
			out["."] = append(out["."], r)
		}
	}
	add(".", names)
	for i := 1; rel != "." && i < len(names); i++ {
		add(strings.Join(names[:i], "/"), names[i:])
	}
	return out
}

// IgnoresAt reads the ignore files that decide about what is in the directory dir: those from the
// top of the git checkout the project at root is in (from root in none) down to it. rel is dir's
// path under the directory the rules are relative to; dir is root or below it.
func IgnoresAt(root, dir string) (ign Ignores, rel string) {
	top := checkout(root)
	if r, err := filepath.Rel(top, dir); err == nil {
		rel = filepath.ToSlash(r)
	} else {
		top, rel = dir, "."
	}
	read := func(p string) string {
		b, _ := os.ReadFile(filepath.Join(top, filepath.FromSlash(p)))
		return string(b)
	}
	ign = Ignores{}
	ign.Add(".", read(".git/info/exclude"))
	ign.Add(".", read(IgnoreFile))
	if rel == "." {
		return ign, rel
	}
	for i := range len(rel) + 1 {
		if i == len(rel) || rel[i] == '/' {
			ign.Add(rel[:i], read(path.Join(rel[:i], IgnoreFile)))
		}
	}
	return ign, rel
}

// Holds reports whether the rules leave out whatever is made in the directory rel: they name every
// path inside, but for ones they take back by name (web/dist/* with !web/dist/.gitkeep).
func (ig Ignores) Holds(rel string) bool { return ig.Ignored(rel + "/\x00") }
