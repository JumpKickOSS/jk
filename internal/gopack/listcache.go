package gopack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/gopack/golist"
	"jumpkick.build/jk/internal/treekey"
)

// listCache keeps the last go list answer per member, so a plan of an unchanged tree does not pay
// a go process (about 0.1 s on a module of thirty packages). An answer is reused only while its
// stamp holds: the size and modification time of go.mod, go.sum, the go.work and the other modules'
// files that decide the build list (moduleFiles), every file of every local
// package go list named, and every directory of the member that ./... walks, package or not, with
// the root of each nested module (a file or package added or removed moves only its own
// directory's time: the first Go file in a directory that held none, docs/ or a suite's output,
// moves no package directory). Packages from the module cache are pinned by go.sum. The go binary
// and the effective go environment (goEnv.listKey: GOFLAGS and the build tags, the target, cgo,
// the module cache) are part of the key.
type listCache struct {
	mu      sync.Mutex
	entries map[string]listEntry // by member dir + go binary + env
}

type listEntry struct {
	paths  []string // stamped, in order
	stamp  string
	stamps []string          // each path's own stamp, as paths
	racy   []bool            // each path's stamp could not vouch for it when taken (fstamp.Racy)
	heads  map[string]string // the listing-relevant head of each local Go file (goHead)
	dirs   map[string]string // what go list reads of each stamped directory (dirListing, embedListing)
	embeds map[string]bool   // directories an embed pattern reaches: a name added or removed re-lists
	sums   map[string]string // the content digest of each module and workspace file (treekey.FileSum)
	pkgs   []*golist.Package
}

// list answers from the answer with tests when it holds, since it names every package the one
// without them does (and more: the test variants, which a plan without tests never reads). modules
// are the member's moduleFiles as they are now: they follow from files the answer stamps, so they
// are the same while it holds.
func (c *listCache) list(ctx context.Context, r golist.Runner, goBin, dir, envKey string, env, modules []string, tests bool) ([]*golist.Package, error) {
	base := dir + "\x00" + goBin + "\x00" + envKey + "\x00"
	key := base + fmt.Sprint(tests)
	c.mu.Lock()
	e, ok := c.entries[key]
	if !ok && !tests {
		e, ok = c.entries[base+"true"]
	}
	c.mu.Unlock()
	if ok {
		taken := time.Now()
		stamps, racy := pathStamps(e.paths, taken)
		if stampOf(e.paths, stamps) == e.stamp && !slices.Contains(e.racy, true) {
			return e.pkgs, nil
		}
		if heads, gone, added, same := e.sameListing(stamps); same {
			// Only file contents moved, and none in what go list reads of them: the answer
			// holds (a body edit plans without a go process; helm's go list -deps -test is
			// 0.6 s).
			paths, dirs, ok := e.paths, e.dirs, true
			if len(gone) > 0 || len(added) > 0 {
				// Go-less directories came or went: stamp the new ones too, or a Go file put
				// in one later would move nothing stamped.
				paths, stamps, racy, dirs, ok = e.reshape(gone, added, taken)
			}
			if ok {
				e = listEntry{paths: paths, stamps: stamps, racy: racy, stamp: stampOf(paths, stamps), heads: heads, dirs: dirs, embeds: e.embeds, sums: e.sums, pkgs: e.pkgs}
				c.mu.Lock()
				c.entries[key] = e
				c.mu.Unlock()
				return e.pkgs, nil
			}
		}
	}
	// A path written since go list started may have been read before the write: its stamp is
	// racy from the start.
	started := time.Now()
	pkgs, err := golist.List(ctx, r, goBin, dir, env, tests)
	if err != nil {
		return nil, err
	}
	paths, embeds := stampPaths(dir, modules, pkgs)
	stamps, racy := pathStamps(paths, started)
	e = listEntry{paths: paths, stamps: stamps, racy: racy, stamp: stampOf(paths, stamps), heads: goHeads(paths), dirs: dirListings(paths, embeds), embeds: embeds, sums: moduleSums(paths, modules), pkgs: pkgs}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = map[string]listEntry{}
	}
	c.entries[key] = e
	c.mu.Unlock()
	return pkgs, nil
}

// stampPaths are the paths whose stat says whether a go list answer still holds, and the
// directories among them an embed pattern reaches.
func stampPaths(dir string, modules []string, pkgs []*golist.Package) ([]string, map[string]bool) {
	embeds := map[string]bool{}
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	add(filepath.Join(dir, "go.mod"))
	add(filepath.Join(dir, "go.sum"))
	for _, f := range modules {
		add(f)
	}
	for _, pk := range pkgs {
		if !local(pk) || pk.Dir == "" {
			continue
		}
		root := dir
		if pk.Module != nil && pk.Module.Dir != "" {
			root = pk.Module.Dir
			add(filepath.Join(root, "go.mod"))
		}
		for d := pk.Dir; ; d = filepath.Dir(d) {
			add(d)
			if d == root || d == filepath.Dir(d) || !strings.HasPrefix(d, root) {
				break
			}
		}
		// Embedded directories: a file added anywhere under one changes what is embedded and moves
		// no directory stamped above, so every directory an embed pattern reaches is stamped, and
		// each embedded file's parents up to the package.
		for _, pat := range slices.Concat(pk.EmbedPatterns, pk.TestEmbedPatterns, pk.XTestEmbedPatterns) {
			for _, d := range embedDirs(pk.Dir, pat) {
				add(d)
				embeds[d] = true
			}
		}
		for _, f := range slices.Concat(pk.EmbedFiles, pk.TestEmbedFiles, pk.XTestEmbedFiles) {
			if !filepath.IsAbs(f) {
				f = filepath.Join(pk.Dir, f)
			}
			for d := filepath.Dir(f); strings.HasPrefix(d, pk.Dir) && d != pk.Dir; d = filepath.Dir(d) {
				add(d)
				embeds[d] = true
			}
		}
		for _, l := range [][]string{pk.GoFiles, pk.CgoFiles, pk.TestGoFiles, pk.XTestGoFiles, pk.IgnoredGoFiles,
			pk.EmbedFiles, pk.TestEmbedFiles, pk.XTestEmbedFiles, pk.CFiles, pk.CXXFiles, pk.HFiles, pk.SFiles, pk.SysoFiles} {
			for _, f := range l {
				if !filepath.IsAbs(f) {
					f = filepath.Join(pk.Dir, f)
				}
				add(f)
			}
		}
	}
	// Every directory ./... walks, the ones without a Go file too: the first Go file written in
	// one moves that directory alone.
	walkGoDirs(dir, true, embeds, add)
	slices.Sort(out)
	return out, embeds
}

// walkGoDirs adds root (when withRoot) and every directory below it that go list's ./... walks:
// not testdata, vendor, or a dot or underscore directory, nor a symbolic link; a nested module's
// root is added (its go.mod going away brings its packages in) but not walked, nor is a
// directory an embed pattern reaches (stamped whole already).
func walkGoDirs(root string, withRoot bool, embeds map[string]bool, add func(string)) {
	_ = filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if err != nil || !de.IsDir() {
			if err != nil && de != nil && de.IsDir() && p != root {
				return filepath.SkipDir
			}
			return nil
		}
		if p == root {
			if withRoot {
				add(p)
			}
			return nil
		}
		if walkSkips(de.Name()) {
			return filepath.SkipDir
		}
		add(p)
		if embeds[p] {
			return filepath.SkipDir
		}
		if _, err := os.Lstat(filepath.Join(p, "go.mod")); err == nil {
			return filepath.SkipDir
		}
		return nil
	})
}

// walkSkips reports whether ./... leaves a directory of this name out, with everything below it.
func walkSkips(name string) bool {
	return name == "testdata" || name == "vendor" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
}

// embedDirs are the directories an embed pattern can reach: below its fixed leading segments
// (the part before any glob), every directory, hidden ones included (an "all:" pattern embeds
// them, and a hidden one cannot hold a file a plain pattern embeds without changing its parent).
func embedDirs(pkgDir, pattern string) []string {
	pattern = strings.TrimPrefix(pattern, "all:")
	segs := strings.Split(pattern, "/")
	fixed := 0
	for fixed < len(segs) && !strings.ContainsAny(segs[fixed], "*?[\\") {
		fixed++
	}
	base := filepath.Join(append([]string{pkgDir}, segs[:fixed]...)...)
	if fi, err := os.Stat(base); err != nil || !fi.IsDir() {
		return nil // a file: stamped with the embed files
	}
	var out []string
	_ = filepath.WalkDir(base, func(p string, de fs.DirEntry, err error) error {
		if err == nil && de.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

// sameListing reports whether go list would answer as it did although stamps (now) differ from
// the entry's: every path that moved is a file still there, not a module or workspace file, and
// each moved Go file's head (goHead) is the one listed. A file added or removed moves its
// directory, which is stamped, so it is never a file alone. It returns the heads updated, the
// stamped directories gone that held nothing go list reads (goless), and the directories below a
// moved one that ./... walks and nothing stamps yet (a suite's new output directory).
func (e listEntry) sameListing(stamps []string) (map[string]string, []string, []string, bool) {
	if len(stamps) != len(e.stamps) || e.heads == nil {
		return nil, nil, nil, false
	}
	heads := e.heads
	copied := false
	var gone, added []string
	var stamped map[string]bool
	for i, p := range e.paths {
		if stamps[i] == e.stamps[i] && (e.racy == nil || !e.racy[i]) {
			continue
		}
		// Moved, or the same stamp that could not vouch when taken (a write in the same clock
		// tick leaves it as it was: Windows' times move in steps of up to 16 ms): what go list
		// reads is checked again.
		if stamps[i] == "-" && e.stamps[i] != "-" && !e.embeds[p] {
			// A directory that held no Go file went away: its parent moved too, and is checked.
			if was, ok := e.dirs[p]; ok && goless(was) {
				gone = append(gone, p)
				continue
			}
		}
		if stamps[i] == "-" || e.stamps[i] == "-" {
			return nil, nil, nil, false
		}
		if _, module := e.sums[p]; module || isModuleFile(p) {
			// Moved: listed again. Racy, its stamp unchanged: its content says.
			if stamps[i] != e.stamps[i] || e.sums == nil || treekey.FileSum(p) != e.sums[p] {
				return nil, nil, nil, false
			}
			continue
		}
		fi, err := os.Stat(p)
		if err != nil {
			return nil, nil, nil, false
		}
		if fi.IsDir() {
			// A test's temporary file came and went, or a test wrote into testdata: the
			// directory moved, what go list reads of it did not.
			was, ok := e.dirs[p]
			if !ok {
				return nil, nil, nil, false
			}
			if e.embeds[p] {
				// Every name in it is what an embed pattern may match.
				if now, ok := embedListing(p); !ok || now != was {
					return nil, nil, nil, false
				}
				continue
			}
			now, ok := dirListing(p, was)
			if !ok || now != was {
				return nil, nil, nil, false
			}
			// What go list reads did not move; a new directory without a Go file may have come.
			if stamped == nil {
				stamped = make(map[string]bool, len(e.paths))
				for _, q := range e.paths {
					stamped[q] = true
				}
			}
			ents, _ := os.ReadDir(p)
			for _, de := range ents {
				if q := filepath.Join(p, de.Name()); de.IsDir() && !walkSkips(de.Name()) && !stamped[q] {
					walkGoDirs(q, true, nil, func(d string) {
						if !stamped[d] {
							stamped[d] = true
							added = append(added, d)
						}
					})
				}
			}
			continue
		}
		if !strings.HasSuffix(p, ".go") {
			continue // a C file's, an embedded file's content: go list names them, never reads them
		}
		was, ok := e.heads[p]
		now, err := goHead(p)
		if !ok || err != nil || now != was {
			return nil, nil, nil, false
		}
		if !copied {
			heads, copied = maps.Clone(e.heads), true
		}
		heads[p] = now
	}
	return heads, gone, added, true
}

// reshape is the entry's stamped paths without the directories gone and with the ones added, their
// stamps and the directory listings. ok is false when an added directory holds a Go file by the
// time it is stamped (written after its parent was read): the answer no longer holds.
func (e listEntry) reshape(gone, added []string, taken time.Time) ([]string, []string, []bool, map[string]string, bool) {
	drop := map[string]bool{}
	for _, p := range gone {
		drop[p] = true
	}
	paths := make([]string, 0, len(e.paths)-len(gone)+len(added))
	for _, p := range e.paths {
		if !drop[p] {
			paths = append(paths, p)
		}
	}
	paths = append(paths, added...)
	slices.Sort(paths)
	stamps, racy := pathStamps(paths, taken) // before the listings: a Go file written after it moves a stamp
	dirs := maps.Clone(e.dirs)
	for _, p := range gone {
		delete(dirs, p)
	}
	for _, p := range added {
		l, ok := dirListing(p, "")
		if !ok || !goless(l) {
			return nil, nil, nil, nil, false
		}
		dirs[p] = l
	}
	return paths, stamps, racy, dirs, true
}

// goless reports whether a directory listing (dirListing) names nothing a package is made of: no
// Go file, no go.mod, no subdirectory holding either.
func goless(listing string) bool {
	for _, l := range strings.Split(listing, "\n") {
		if strings.HasPrefix(l, "d:") || l == "f:go.mod" || strings.HasSuffix(l, ".go") {
			return false
		}
	}
	return true
}

// dirListings are dirListing of each directory among paths, embedListing of the embedded ones.
func dirListings(paths []string, embeds map[string]bool) map[string]string {
	out := map[string]string{}
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			l, ok := "", false
			if embeds[p] {
				l, ok = embedListing(p)
			} else {
				l, ok = dirListing(p, "")
			}
			if ok {
				out[p] = l
			}
		}
	}
	return out
}

// embedListing is every name in a directory an embed pattern reaches, with its kind.
func embedListing(dir string) (string, bool) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	names := make([]string, 0, len(ents))
	for _, de := range ents {
		names = append(names, fmt.Sprintf("%v:%s", de.Type(), de.Name()))
	}
	slices.Sort(names)
	return strings.Join(names, "\n"), true
}

// dirListing is what go list reads of a directory: the names of the files a package can be made
// of (sourceExt), and of its subdirectories that hold a Go file or a go.mod anywhere below (a
// package, or a nested module that takes packages out of ./...; not testdata, dot or underscore
// directories, which ./... skips). A subdirectory the previous
// listing (was) named is not walked again; one that holds no Go file is left out, so a test's
// scratch directory changes nothing.
func dirListing(dir, was string) (string, bool) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	known := map[string]bool{}
	for _, l := range strings.Split(was, "\n") {
		if n, ok := strings.CutPrefix(l, "d:"); ok {
			known[n] = true
		}
	}
	var names []string
	for _, de := range ents {
		n := de.Name()
		switch {
		case de.IsDir():
			if n == "testdata" || strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_") {
				continue // ./... never looks in: what it holds is no package
			}
			if known[n] || holdsGo(filepath.Join(dir, n)) {
				names = append(names, "d:"+n)
			}
		case sourceExt[filepath.Ext(n)] || n == "go.mod":
			names = append(names, "f:"+n)
		}
	}
	slices.Sort(names)
	return strings.Join(names, "\n"), true
}

// sourceExt are the extensions of the files go list names in a package.
var sourceExt = map[string]bool{".go": true, ".c": true, ".h": true, ".s": true, ".S": true, ".sx": true,
	".cc": true, ".cpp": true, ".cxx": true, ".hh": true, ".hpp": true, ".hxx": true, ".m": true,
	".f": true, ".F": true, ".for": true, ".f90": true, ".syso": true, ".swig": true, ".swigcxx": true}

// holdsGo reports whether a Go file or a go.mod is anywhere under dir (testdata and dot and
// underscore directories, which go list skips, are not looked into).
func holdsGo(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err != nil || found {
			return filepath.SkipDir
		}
		n := de.Name()
		if de.IsDir() {
			if p != dir && (n == "testdata" || strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_")) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(n, ".go") || n == "go.mod" {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// moduleSums are treekey.FileSum (read again while racy) of the module and workspace files among
// paths that can be read, the ones of modules whatever their names.
func moduleSums(paths, modules []string) map[string]string {
	out := map[string]string{}
	for _, p := range paths {
		if isModuleFile(p) || slices.Contains(modules, p) {
			if s := treekey.FileSum(p); s != "unreadable" {
				out[p] = s
			}
		}
	}
	return out
}

// goHeads are the heads of the Go files among paths, without the vendored ones: there are many, a
// person edits none, and a moved file without a head is listed again.
func goHeads(paths []string) map[string]string {
	out := map[string]string{}
	for _, p := range paths {
		if strings.HasSuffix(p, ".go") && !strings.Contains(filepath.ToSlash(p), "/vendor/") {
			h, err := goHead(p)
			if err == nil {
				out[p] = h
			}
		}
	}
	return out
}

// goHead is a digest of what go list reads of a Go file: everything up to the end of its import
// declarations (build constraints, the package clause, the imports, cgo's preamble and its #cgo
// lines) and every //go:embed line. A body below the imports changes nothing go list answers:
// it parses a file no further than its imports, and finds embed patterns by scanning for the
// directive.
func goHead(path string) (string, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	end := len(src)
	f, perr := parser.ParseFile(token.NewFileSet(), path, src, parser.ImportsOnly|parser.ParseComments)
	if perr == nil && f != nil {
		end = int(f.Name.End()) - 1
		for _, d := range f.Decls {
			if gd, ok := d.(*ast.GenDecl); ok && gd.Tok == token.IMPORT {
				end = int(gd.End()) - 1
			}
		}
		end = min(max(end, 0), len(src))
	}
	h := sha256.New()
	h.Write(src[:end])
	for _, line := range bytes.Split(src[end:], []byte("\n")) {
		if bytes.Contains(line, []byte("go:embed")) {
			h.Write([]byte("\x00"))
			h.Write(bytes.TrimSpace(line))
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// pathStamps are each path's stat stamp as a string ("-" for a path that is missing), and
// whether each is racy: last written within its file system's racy window before since (or
// after it), so that a write in the same clock tick could leave it as it is.
func pathStamps(paths []string, since time.Time) ([]string, []bool) {
	out := make([]string, len(paths))
	racy := make([]bool, len(paths))
	var buf [48]byte
	for i, p := range paths {
		if st, _, err := fstamp.Stat(p); err == nil {
			out[i] = string(st.Append(buf[:0]))
			racy[i] = st.RacyNow(since)
		} else {
			out[i] = "-"
		}
	}
	return out, racy
}

// stampOf hashes paths with their stamps (pathStamps).
func stampOf(paths, stamps []string) string {
	h := sha256.New()
	for i, p := range paths {
		fmt.Fprintf(h, "%s\x00", p)
		h.Write([]byte(stamps[i]))
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// stamp hashes each path's stat stamp (fstamp: size, modification and change times, identity;
// "-" for a path that is missing).
func stamp(paths []string) string {
	h := sha256.New()
	var buf [48]byte
	for _, p := range paths {
		if st, _, err := fstamp.Stat(p); err == nil {
			fmt.Fprintf(h, "%s\x00", p)
			h.Write(st.Append(buf[:0]))
			h.Write([]byte{'\n'})
		} else {
			fmt.Fprintf(h, "%s\x00-\n", p)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
