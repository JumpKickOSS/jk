package workspace

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
)

// DefaultPrune is the directory names a wildcard never enters or selects: build outputs and
// installed packages. Hidden directories (a name starting with ".") and nested checkouts (a
// directory holding a .git entry) are never entered either. A literal path still reaches any of
// them.
var DefaultPrune = []string{"target", "node_modules", "build", "out", "dist"}

// isGlob reports whether a pattern or segment has wildcards.
func isGlob(s string) bool { return strings.ContainsAny(s, "*?[") }

// dirLister lists directories once per load and remembers what it looked at, each directory
// stamped before it was read, for the fingerprint.
type dirLister struct {
	mu   sync.Mutex
	dirs map[string]listedDir
}

type listedDir struct {
	entries []os.DirEntry
	print   fpEntry
}

func newDirLister() *dirLister {
	return &dirLister{dirs: map[string]listedDir{}}
}

// list is dir's entries sorted by name; nil when it cannot be read.
func (l *dirLister) list(dir string) []os.DirEntry {
	l.mu.Lock()
	d, ok := l.dirs[dir]
	l.mu.Unlock()
	if ok {
		return d.entries
	}
	d.entries, d.print = readDirStamped(dir)
	l.mu.Lock()
	defer l.mu.Unlock()
	if first, ok := l.dirs[dir]; ok {
		return first.entries // listed at once by two: one listing decides, with its own stamp
	}
	l.dirs[dir] = d
	return d.entries
}

// names is dir's entry names.
func (l *dirLister) names(dir string) []string {
	es := l.list(dir)
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.Name()
	}
	return out
}

// has reports whether dir holds an entry called name.
func (l *dirLister) has(dir, name string) bool {
	es := l.list(dir)
	i := sort.Search(len(es), func(i int) bool { return es[i].Name() >= name })
	return i < len(es) && es[i].Name() == name
}

// listed is the stamp of every directory read, as it was before the read.
func (l *dirLister) listed() []fpEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]fpEntry, 0, len(l.dirs))
	for _, d := range l.dirs {
		out = append(out, d.print)
	}
	return out
}

// expander expands member globs below a root.
type expander struct {
	root    string
	lister  *dirLister
	prune   []string
	project func(dir string) bool
}

// expand is the member paths (relative, "/"-separated, "." for the root) an entry selects. A
// literal is returned as written (cleaned), whether or not it is a project; the caller checks.
// A glob returns the matching project directories, sorted.
func (x *expander) expand(entry string) ([]string, error) {
	p := path.Clean(strings.ReplaceAll(entry, `\`, "/"))
	if !isGlob(p) {
		return []string{p}, nil
	}
	segs := strings.Split(p, "/")
	for _, s := range segs {
		if strings.Contains(s, "**") && s != "**" {
			return nil, errBadDoubleStar
		}
		if _, err := path.Match(s, ""); err != nil {
			return nil, err
		}
	}
	found := map[string]bool{}
	x.walk(x.root, nil, segs, found)
	out := make([]string, 0, len(found))
	for rel := range found {
		if rel != "." { // a wildcard never selects the root; only a literal "." does
			out = append(out, rel)
		}
	}
	sort.Strings(out)
	return out, nil
}

type expandError string

func (e expandError) Error() string { return string(e) }

const errBadDoubleStar = expandError("`**` must be a whole segment (a/**/b)")

func (x *expander) walk(dir string, rel []string, segs []string, found map[string]bool) {
	if len(segs) == 0 {
		if x.project(dir) {
			r := strings.Join(rel, "/")
			if r == "" {
				r = "."
			}
			found[r] = true
		}
		return
	}
	seg := segs[0]
	switch {
	case seg == "**":
		x.walk(dir, rel, segs[1:], found)
		for _, e := range x.lister.list(dir) {
			if x.enterable(dir, e) {
				x.walk(filepath.Join(dir, e.Name()), append(slices.Clone(rel), e.Name()), segs, found)
			}
		}
	case isGlob(seg):
		for _, e := range x.lister.list(dir) {
			if !x.enterable(dir, e) {
				continue
			}
			if ok, _ := path.Match(seg, e.Name()); ok {
				x.walk(filepath.Join(dir, e.Name()), append(slices.Clone(rel), e.Name()), segs[1:], found)
			}
		}
	default:
		x.walk(filepath.Join(dir, seg), append(slices.Clone(rel), seg), segs[1:], found)
	}
}

// enterable reports whether a wildcard may select or enter e.
func (x *expander) enterable(dir string, e os.DirEntry) bool {
	name := e.Name()
	if !e.IsDir() || strings.HasPrefix(name, ".") || slices.Contains(x.prune, name) {
		return false
	}
	return !x.lister.has(filepath.Join(dir, name), ".git")
}

// globMatches reports whether a member-list glob selects rel lexically, segment by segment, by the
// rules expand walks by (no hidden or pruned names under a wildcard).
func globMatches(pattern, rel string, prune []string) bool {
	return segMatch(strings.Split(path.Clean(pattern), "/"), strings.Split(rel, "/"), prune)
}

func segMatch(pat, p []string, prune []string) bool {
	if len(pat) == 0 {
		return len(p) == 0
	}
	if pat[0] == "**" {
		if segMatch(pat[1:], p, prune) {
			return true
		}
		if len(p) > 0 && wildOK(p[0], prune) {
			return segMatch(pat, p[1:], prune)
		}
		return false
	}
	if len(p) == 0 {
		return false
	}
	if isGlob(pat[0]) {
		if !wildOK(p[0], prune) {
			return false
		}
		if ok, _ := path.Match(pat[0], p[0]); !ok {
			return false
		}
	} else if pat[0] != p[0] {
		return false
	}
	return segMatch(pat[1:], p[1:], prune)
}

func wildOK(name string, prune []string) bool {
	return !strings.HasPrefix(name, ".") && !slices.Contains(prune, name)
}

// ignoreRule is one .gitignore-style pattern.
type ignoreRule struct {
	text   string
	negate bool
	segs   []string // anchored at the root; an unanchored pattern starts with **
}

// parseIgnore reads .gitignore-style patterns: a leading ! re-includes, a leading / or an inner
// / anchors at the root, a trailing / is allowed (members are directories), ** spans directories,
// and a pattern without a slash matches a name at any depth. A match on a directory covers
// everything below it.
func parseIgnore(patterns []string) ([]ignoreRule, error) {
	var out []ignoreRule
	for _, raw := range patterns {
		p := strings.TrimSpace(strings.ReplaceAll(raw, `\`, "/"))
		r := ignoreRule{text: raw}
		if strings.HasPrefix(p, "!") {
			r.negate = true
			p = p[1:]
		}
		p = strings.TrimSuffix(p, "/")
		anchored := strings.Contains(p, "/")
		p = strings.TrimPrefix(p, "/")
		if p == "" {
			return nil, expandError("an empty pattern")
		}
		segs := strings.Split(p, "/")
		for _, s := range segs {
			if strings.Contains(s, "**") && s != "**" {
				return nil, errBadDoubleStar
			}
			if _, err := path.Match(s, ""); err != nil {
				return nil, err
			}
		}
		if !anchored {
			segs = append([]string{"**"}, segs...)
		}
		r.segs = segs
		out = append(out, r)
	}
	return out, nil
}

// ignored reports whether rel (a member path) is excluded: the last rule that matches it or one of
// its ancestors decides.
func ignored(rules []ignoreRule, rel string) bool {
	if rel == "." {
		return false
	}
	parts := strings.Split(rel, "/")
	out := false
	for _, r := range rules {
		for i := 1; i <= len(parts); i++ {
			if ignoreMatch(r.segs, parts[:i]) {
				out = !r.negate
				break
			}
		}
	}
	return out
}

// ignoreMatch is segMatch without the wildcard restrictions: an exclude pattern may name any
// directory.
func ignoreMatch(pat, p []string) bool {
	if len(pat) == 0 {
		return len(p) == 0
	}
	if pat[0] == "**" {
		return ignoreMatch(pat[1:], p) || len(p) > 0 && ignoreMatch(pat, p[1:])
	}
	if len(p) == 0 {
		return false
	}
	if ok, _ := path.Match(pat[0], p[0]); !ok {
		return false
	}
	return ignoreMatch(pat[1:], p[1:])
}
