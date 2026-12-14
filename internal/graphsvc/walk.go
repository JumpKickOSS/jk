package graphsvc

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/graph"
)

// entry is one file found by a walk.
type entry struct {
	size  int64
	mod   int64 // the file's stamp folded (fstamp.Stamp.Fold)
	write int64 // its last write (fstamp.Stamp.Changed), Unix nanoseconds, for the racy rule
}

// OutputDir is the workspace root's directory jkd writes build outputs under
// (<root>/target/<member>/): never walked.
const OutputDir = "target"

// skipped is a file a walk left out that it reports: one over MaxFileBytes. The caller decides
// which could hold facts.
type skipped struct {
	path   string // workspace-relative, slash-separated
	reason string
}

const reasonTooBig = "over the size bound"

// forgeDirs are the hidden directories a walk enters: a forge's workflows, templates and owners
// live there, and the outline tier reads them.
var forgeDirs = map[string]bool{".github": true, ".gitlab": true}

// hidden reports whether a walk leaves the directory named name out: a dot directory but a
// forge's.
func hidden(name string) bool { return strings.HasPrefix(name, ".") && !forgeDirs[name] }

// walkOpts are what a walk leaves out besides hidden directories and ignored paths.
type walkOpts struct {
	// state is an absolute directory never walked (the state directory when it lies inside the
	// workspace).
	state string
	// packSkip reports whether a directory (workspace-relative, its base name) is one a pack
	// building it says holds no member sources (vendored dependencies, say). Nil skips none.
	packSkip func(rel, name string) bool
}

// walk lists the regular files under root (workspace-relative slash paths) that are the
// project's sources: no hidden directory (but a forge's, forgeDirs), not the root's OutputDir, no
// directory a pack names (o.packSkip), no path the project's ignore files name, no symbolic link,
// nothing over MaxFileBytes, nothing under o.state. It also returns the files over MaxFileBytes
// (answers count those as unread rather than pretend they are not there) and the ignore rules it
// read.
//
// The ignore files are the project's .gitignore files (the root's, .git/info/exclude, and every
// nested one, each relative to its directory, deeper files and later lines deciding, negations
// included), read as git reads them, whether or not the workspace is a git repository. A path
// they name is not a source: not walked, not read, and no answer counts it as a file that could
// hold a use, as no search that honours them (git grep, ripgrep, an agent's Grep) looks in it. A
// file a build compiles though the project ignores it is counted again on the build's word
// (compiledUnwalked).
func walk(root string, o walkOpts) (map[string]entry, []skipped, ignores, error) {
	ign := ignores{}
	if g := readGitignore(filepath.Join(root, ".git", "info", "exclude")); len(g) > 0 {
		ign["."] = g
	}
	out := map[string]entry{}
	var left []skipped
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root {
				return err
			}
			return nil // unreadable below the root: skip it
		}
		rel := "."
		if p != root {
			r, err := filepath.Rel(root, p)
			if err != nil {
				return nil
			}
			rel = filepath.ToSlash(r)
		}
		name := d.Name()
		if d.IsDir() {
			if p == root {
				if g := readGitignore(filepath.Join(p, ".gitignore")); len(g) > 0 {
					ign[rel] = append(ign[rel], g...)
				}
				return nil
			}
			if hidden(name) || p == o.state || rel == OutputDir || o.packSkip != nil && o.packSkip(rel, name) {
				return filepath.SkipDir
			}
			if ign.match(rel, true) {
				return filepath.SkipDir
			}
			g := readGitignore(filepath.Join(p, ".gitignore"))
			if len(g) == 0 && ign.emptied(rel) {
				return filepath.SkipDir // every path inside is ignored (dir/**), and none is taken back
			}
			if len(g) > 0 {
				ign[rel] = append(ign[rel], g...)
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if ign.match(rel, false) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if info.Size() > MaxFileBytes {
			left = append(left, skipped{path: rel, reason: reasonTooBig})
			return nil
		}
		st := fstamp.Of(p, info)
		out[rel] = entry{size: info.Size(), mod: st.Fold(), write: st.Changed().UnixNano()}
		return nil
	})
	return out, left, ign, err
}

// unreadOf is what answers must count as unread of the files the walk left out: the claimed ones
// over the size bound (an extractor of code would read them) and every other text file over it
// (unsearched: no answer about code rests on it, but none searched it). Sorted by path.
func unreadOf(root string, left []skipped, claimed func(string) bool) []graph.UnreadFile {
	var out []graph.UnreadFile
	for _, sk := range left {
		switch {
		case claimed(sk.path):
			out = append(out, graph.UnreadFile{Path: sk.path, Reason: sk.reason})
		case !binaryFile(filepath.Join(root, filepath.FromSlash(sk.path))):
			out = append(out, graph.UnreadFile{Path: sk.path, Reason: sk.reason, Unsearched: true})
		}
	}
	slices.SortFunc(out, func(a, b graph.UnreadFile) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// ignores are the .gitignore rules found so far, by the slash directory they apply under ("."
// for the root).
type ignores map[string]gitignore

// match reports whether rel (a directory when dir) is ignored: the rules of every directory
// above it, from the root down, the last matching rule deciding. Directories are pruned as the
// walk meets them, so a path's own rules are enough.
func (ig ignores) match(rel string, dir bool) bool {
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

// ignored reports whether the workspace path p (a file) is one the rules a walk read leave out:
// it, or a directory above it, is ignored. Those rules are every ignore file of a directory the
// walk entered, which are all a path's ancestors up to the first ignored one.
func (ig ignores) ignored(p string) bool {
	for i := 0; i < len(p); i++ {
		if p[i] == '/' && (ig.match(p[:i], true) || ig.emptied(p[:i]) && len(ig[p[:i]]) == 0) {
			return true
		}
	}
	return ig.match(p, false)
}

// emptied reports whether every path inside the directory rel is ignored by the rules found so
// far and none of them takes a path back (no negation applies there): "dir/**" or "dir/*", which
// leave the directory itself unignored. The directory's own .gitignore is not among them: the
// walk asks only when it has none.
func (ig ignores) emptied(rel string) bool {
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
	return ig.match(rel+"/\x00", false)
}

// gitignore is one .gitignore file's rules, as git reads them: name and path globs (a [!…] class
// negated), a pattern with a slash before its end anchored to the file's directory, ** across
// directories (zero or more of them, but one or more at the end: "dir/**" is everything inside
// dir, not dir), a trailing / for directories only, a leading ! negating, a leading \ escaping
// # or !, trailing blanks dropped but an escaped one, lines ending CRLF.
type gitignore []ignoreRule

type ignoreRule struct {
	segs    []ignoreSeg
	dirOnly bool
	neg     bool
}

// ignoreSeg is one slash-separated part of a rule, compiled: most are a literal name, "**", or
// "*" followed by a literal (a suffix), which need no glob matcher (path.Match was most of a
// refresh's walk on jk's tree, which runs before every graph question).
type ignoreSeg struct {
	kind segKind
	s    string // the literal, the suffix, or the glob
}

type segKind uint8

const (
	segGlob segKind = iota
	segLit
	segAny    // **
	segSuffix // *<literal>
	segStar   // *
)

func compileSeg(s string) ignoreSeg {
	const meta = `*?[\`
	switch {
	case s == "**":
		return ignoreSeg{kind: segAny}
	case s == "*":
		return ignoreSeg{kind: segStar}
	case !strings.ContainsAny(s, meta):
		return ignoreSeg{kind: segLit, s: s}
	case s[0] == '*' && !strings.ContainsAny(s[1:], meta):
		return ignoreSeg{kind: segSuffix, s: s[1:]}
	}
	return ignoreSeg{kind: segGlob, s: strings.ReplaceAll(s, "[!", "[^")}
}

func (g ignoreSeg) match(name string) bool {
	switch g.kind {
	case segLit:
		return g.s == name
	case segStar:
		return true
	case segSuffix:
		return strings.HasSuffix(name, g.s)
	}
	ok, _ := path.Match(g.s, name)
	return ok
}

func readGitignore(p string) gitignore {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	return parseGitignore(string(b))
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
			r.segs = append(r.segs, ignoreSeg{kind: segAny})
		}
		for _, s := range parts {
			c := compileSeg(s)
			if c.kind == segAny && len(r.segs) > 0 && r.segs[len(r.segs)-1].kind == segAny {
				continue // a/**/**/b is a/**/b
			}
			r.segs = append(r.segs, c)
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
	parts := strings.Split(rel, "/")
	for _, r := range g {
		if r.dirOnly && !dir {
			continue
		}
		if segsMatch(r.segs, parts) {
			matched, neg = true, r.neg
		}
	}
	return matched, neg
}

func segsMatch(pat []ignoreSeg, p []string) bool {
	for len(pat) > 0 && pat[0].kind != segAny {
		if len(p) == 0 || !pat[0].match(p[0]) {
			return false
		}
		pat, p = pat[1:], p[1:]
	}
	if len(pat) == 0 {
		return len(p) == 0
	}
	// pat[0] is **.
	rest := pat[1:]
	if len(rest) == 0 {
		return len(p) > 0 // at the end, one or more
	}
	if !slices.ContainsFunc(rest, func(s ignoreSeg) bool { return s.kind == segAny }) {
		// No ** after this one: the rest matches the path's last len(rest) parts or nothing.
		if len(p) < len(rest) {
			return false
		}
		return segsMatch(rest, p[len(p)-len(rest):])
	}
	for i := 0; i <= len(p); i++ {
		if segsMatch(rest, p[i:]) {
			return true
		}
	}
	return false
}

// reasonUnextracted is why a source a pack compiles, that no extractor reads, is unread.
const reasonUnextracted = "compiled, but no facts for its current content: its language has no syntactic tier, and no build has reported it as it is"

// unextractedOf is what answers must count as unread besides the walk's skips: the walked files of
// a member whose pack says it compiles them (Workspace.Unextracted: a suffix, beneath one of its
// roots when it names any) that no extractor reads (claimed false), each naming the schemes it can
// use. Sorted by path.
func unextractedOf(w Workspace, all map[string]entry, claimed func(string) bool) []graph.UnreadFile {
	if len(w.Unextracted) == 0 {
		return nil
	}
	var out []graph.UnreadFile
	for p := range all {
		if claimed(p) {
			continue
		}
		m, ok := memberAt(w.Members, path.Dir(p))
		if !ok {
			continue
		}
		rel := p
		if d := cleanDir(m.Dir); d != "." {
			rel = strings.TrimPrefix(p, d+"/")
		}
		var schemes []string
		hit := false
		for _, pk := range m.Packs {
			u, ok := w.Unextracted[pk]
			if !ok || !slices.ContainsFunc(u.Suffixes, func(sfx string) bool { return strings.HasSuffix(p, sfx) }) {
				continue
			}
			if len(u.Roots) > 0 && !slices.ContainsFunc(u.Roots, func(r string) bool { return strings.HasPrefix(rel, r+"/") }) {
				continue
			}
			hit = true
			for _, sc := range u.Schemes {
				if !slices.Contains(schemes, sc) {
					schemes = append(schemes, sc)
				}
			}
		}
		if hit {
			out = append(out, graph.UnreadFile{Path: p, Reason: reasonUnextracted, Schemes: schemes})
		}
	}
	slices.SortFunc(out, func(a, b graph.UnreadFile) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// reasonNoExtractor is why a walked file of a kind no extractor reads is unread.
const reasonNoExtractor = "no graph extractor reads its kind"

// sniffed is whether a walked file read as binary, as of its stat.
type sniffed struct {
	e      entry
	binary bool
}

// binaryFile reports whether the file at p reads as binary: a NUL in its first 512 bytes (an
// image, an archive). A file that cannot be read is not.
func binaryFile(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	var buf [512]byte
	n, _ := f.Read(buf[:])
	return slices.Contains(buf[:n], 0)
}

// noExtractorOf is every walked text file that no extractor claims and that no pack named as
// compiled (named): no answer searches them, and every answer counts them
// ([graph.UnreadFile.Unsearched]). A file whose first 512 bytes hold a NUL is binary (an image,
// an archive) and not counted. cache keeps each file's verdict by its stat, so a refresh reads
// only files that are new or changed; it is pruned to the walk. Sorted by path.
func noExtractorOf(root string, all map[string]entry, claimed func(string) bool, named map[string]bool, cache map[string]sniffed) []graph.UnreadFile {
	for p := range cache {
		if _, ok := all[p]; !ok {
			delete(cache, p)
		}
	}
	var out []graph.UnreadFile
	for p, e := range all {
		if named[p] || claimed(p) {
			delete(cache, p)
			continue
		}
		s, ok := cache[p]
		if !ok || s.e != e {
			s = sniffed{e: e, binary: binaryFile(filepath.Join(root, filepath.FromSlash(p)))}
			cache[p] = s
		}
		if !s.binary {
			out = append(out, graph.UnreadFile{Path: p, Reason: reasonNoExtractor, Unsearched: true})
		}
	}
	slices.SortFunc(out, func(a, b graph.UnreadFile) int { return strings.Compare(a.Path, b.Path) })
	return out
}
