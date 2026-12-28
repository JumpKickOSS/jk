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
	"jumpkick.build/jk/internal/srctree"
)

// entry is one file found by a walk.
type entry struct {
	size  int64
	mod   int64 // the file's stamp folded (fstamp.Stamp.Fold)
	write int64 // its last write (fstamp.Stamp.Changed), Unix nanoseconds, for the racy rule
}

// skipped is a file a walk left out that it reports: one over MaxFileBytes. The caller decides
// which could hold facts.
type skipped struct {
	path   string // workspace-relative, slash-separated
	reason string // "" for a directory of walkOpts.aside
}

const reasonTooBig = "over the size bound"

// walkOpts are what a walk leaves out besides hidden directories and ignored paths.
type walkOpts struct {
	// state is an absolute directory never walked (the state directory when it lies inside the
	// workspace).
	state string
	// packSkip reports whether a directory (workspace-relative, its base name) is one a pack
	// building it says holds no member sources (vendored dependencies, say). Nil skips none.
	packSkip func(rel, name string) bool
	// aside reports whether a directory is one a pack's builds pass over (Workspace.AsideDirs):
	// left out too, and returned with what was left out. Nil: none is.
	aside func(rel, name string) bool
}

// walk lists the regular files under root (workspace-relative slash paths) that are the
// project's sources: no hidden directory (but a forge's, srctree.Hidden), not the root's srctree.OutputDir, no
// directory a pack names (o.packSkip), no path the project's ignore files name, no symbolic link,
// nothing over MaxFileBytes, nothing under o.state. It also returns the files over MaxFileBytes
// (answers count those as unread rather than pretend they are not there), the directories of
// o.aside, and the ignore rules it read.
//
// The ignore files are the project's .gitignore files (the root's, .git/info/exclude, and every
// nested one, each relative to its directory, deeper files and later lines deciding, negations
// included), read as git reads them, whether or not the workspace is a git repository. A path
// they name is not a source: not walked, not read, and no answer counts it as a file that could
// hold a use, as no search that honours them (git grep, ripgrep, an agent's Grep) looks in it. A
// file a build compiles though the project ignores it is read or counted on the pack's word
// (outside.go, compiledIgnored).
//
// The directories of one depth are read at once, on every core: a graph question walks the
// workspace before it is answered, and the stat of every file is most of that. The rules that
// decide a path are its ancestors', all of them read a depth before it.
func walk(root string, o walkOpts) (map[string]entry, []skipped, srctree.Ignores, error) {
	ign := srctree.Ignores{}
	ign.Add(".", readText(filepath.Join(root, ".git", "info", "exclude")))
	ign.Add(".", readText(filepath.Join(root, srctree.IgnoreFile)))
	type sub struct{ path, rules string } // rules: its own ignore file's text
	type found struct {
		path string
		e    entry
	}
	// listing is what one directory holds.
	type listing struct {
		files []found
		left  []skipped
		dirs  []sub
		err   error
	}
	out := map[string]entry{}
	var left []skipped
	for depth := []string{"."}; len(depth) > 0; {
		lists := make([]listing, len(depth))
		forEachOnCores(len(depth), func(i int) {
			l, dir := &lists[i], depth[i]
			abs := filepath.Join(root, filepath.FromSlash(dir))
			ents, err := os.ReadDir(abs)
			if err != nil {
				l.err = err // what it read of the directory stands
			}
			for _, d := range ents {
				name := d.Name()
				rel, p := name, filepath.Join(abs, name)
				if dir != "." {
					rel = dir + "/" + name
				}
				if d.IsDir() {
					if srctree.Hidden(name) || p == o.state || rel == srctree.OutputDir || o.packSkip != nil && o.packSkip(rel, name) || ign.Match(rel, true) {
						continue
					}
					if o.aside != nil && o.aside(rel, name) {
						l.left = append(l.left, skipped{path: rel})
						continue
					}
					l.dirs = append(l.dirs, sub{rel, readText(filepath.Join(p, srctree.IgnoreFile))})
					continue
				}
				if !d.Type().IsRegular() || ign.Match(rel, false) {
					continue
				}
				info, err := d.Info()
				if err != nil {
					continue
				}
				if info.Size() > MaxFileBytes {
					l.left = append(l.left, skipped{path: rel, reason: reasonTooBig})
					continue
				}
				l.files = append(l.files, found{rel, entryOf(p, info)})
			}
		})
		if err := lists[0].err; err != nil && depth[0] == "." {
			return out, left, ign, err // unreadable below the root: skipped
		}
		depth = nil
		for _, l := range lists {
			for _, f := range l.files {
				out[f.path] = f.e
			}
			left = append(left, l.left...)
			for _, d := range l.dirs {
				if !ign.Add(d.path, d.rules) && ign.Emptied(d.path) {
					continue // every path inside is ignored (dir/**), and none is taken back
				}
				depth = append(depth, d.path)
			}
		}
	}
	return out, left, ign, nil
}

// entryOf is the file at p as a walk records it, info its stat.
func entryOf(p string, info fs.FileInfo) entry {
	st := fstamp.Of(p, info)
	return entry{size: info.Size(), mod: st.Fold(), write: st.Changed().UnixNano()}
}

// readText is the file at p; "" when it cannot be read.
func readText(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

// unreadOf is what answers must count as unread of the files the walk left out: the claimed ones
// over the size bound (an extractor of code would read them) and every other text file over it
// (unsearched: no answer about code rests on it, but none searched it). Sorted by path.
func unreadOf(root string, left []skipped, claimed func(string) bool) []graph.UnreadFile {
	var out []graph.UnreadFile
	for _, sk := range left {
		switch {
		case sk.reason == "": // a directory
		case claimed(sk.path):
			out = append(out, graph.UnreadFile{Path: sk.path, Reason: sk.reason})
		case !binaryFile(filepath.Join(root, filepath.FromSlash(sk.path))):
			out = append(out, graph.UnreadFile{Path: sk.path, Reason: sk.reason, Unsearched: true})
		}
	}
	slices.SortFunc(out, func(a, b graph.UnreadFile) int { return strings.Compare(a.Path, b.Path) })
	return out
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
		m, ok := w.memberAt(path.Dir(p))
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
