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

	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/gopack/golist"
)

// listCache keeps the last go list answer per member, so a plan of an unchanged tree does not pay
// a go process (about 0.1 s on a module of thirty packages). An answer is reused only while its
// stamp holds: the size and modification time of go.mod, go.sum, every file of every local
// package go list named, and every package directory with its ancestors up to the module root (a
// file or package added or removed moves a directory's time). Packages from the module cache are
// pinned by go.sum. The go binary and the effective go environment (goEnv.listKey: GOFLAGS and the
// build tags, the target, cgo, the module cache) are part of the key.
type listCache struct {
	mu      sync.Mutex
	entries map[string]listEntry // by member dir + go binary + env
}

type listEntry struct {
	paths  []string // stamped, in order
	stamp  string
	stamps []string          // each path's own stamp, as paths
	heads  map[string]string // the listing-relevant head of each local Go file (goHead)
	dirs   map[string]string // what go list reads of each stamped directory (dirListing)
	embeds map[string]bool   // directories an embed pattern reaches: any change re-lists
	pkgs   []*golist.Package
}

// list answers from the answer with tests when it holds, since it names every package the one
// without them does (and more: the test variants, which a plan without tests never reads).
func (c *listCache) list(ctx context.Context, r golist.Runner, goBin, dir, envKey string, env []string, tests bool) ([]*golist.Package, error) {
	base := dir + "\x00" + goBin + "\x00" + envKey + "\x00"
	key := base + fmt.Sprint(tests)
	c.mu.Lock()
	e, ok := c.entries[key]
	if !ok && !tests {
		e, ok = c.entries[base+"true"]
	}
	c.mu.Unlock()
	if ok {
		stamps := pathStamps(e.paths)
		if stampOf(e.paths, stamps) == e.stamp {
			return e.pkgs, nil
		}
		if heads, same := e.sameListing(stamps); same {
			// Only file contents moved, and none in what go list reads of them: the answer
			// holds (a body edit plans without a go process; helm's go list -deps -test is
			// 0.6 s).
			e = listEntry{paths: e.paths, stamps: stamps, stamp: stampOf(e.paths, stamps), heads: heads, dirs: e.dirs, embeds: e.embeds, pkgs: e.pkgs}
			c.mu.Lock()
			c.entries[key] = e
			c.mu.Unlock()
			return e.pkgs, nil
		}
	}
	pkgs, err := golist.List(ctx, r, goBin, dir, env, tests)
	if err != nil {
		return nil, err
	}
	paths, embeds := stampPaths(dir, pkgs)
	stamps := pathStamps(paths)
	e = listEntry{paths: paths, stamps: stamps, stamp: stampOf(paths, stamps), heads: goHeads(paths), dirs: dirListings(paths, embeds), embeds: embeds, pkgs: pkgs}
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
func stampPaths(dir string, pkgs []*golist.Package) ([]string, map[string]bool) {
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
	add(filepath.Join(dir, "go.work"))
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
	slices.Sort(out)
	return out, embeds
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
// directory, which is stamped, so it is never a file alone. It returns the heads updated.
func (e listEntry) sameListing(stamps []string) (map[string]string, bool) {
	if len(stamps) != len(e.stamps) || e.heads == nil {
		return nil, false
	}
	heads := e.heads
	copied := false
	for i, p := range e.paths {
		if stamps[i] == e.stamps[i] {
			continue
		}
		if stamps[i] == "-" || e.stamps[i] == "-" {
			return nil, false
		}
		switch filepath.Base(p) {
		case "go.mod", "go.sum", "go.work", "go.work.sum":
			return nil, false
		}
		fi, err := os.Stat(p)
		if err != nil {
			return nil, false
		}
		if fi.IsDir() {
			// A test's temporary file came and went, or a test wrote into testdata: the
			// directory moved, what go list reads of it did not.
			was, ok := e.dirs[p]
			if !ok || e.embeds[p] {
				return nil, false
			}
			now, ok := dirListing(p, was)
			if !ok || now != was {
				return nil, false
			}
			continue
		}
		if !strings.HasSuffix(p, ".go") {
			continue // a C file's, an embedded file's content: go list names them, never reads them
		}
		was, ok := e.heads[p]
		now, err := goHead(p)
		if !ok || err != nil || now != was {
			return nil, false
		}
		if !copied {
			heads, copied = maps.Clone(e.heads), true
		}
		heads[p] = now
	}
	return heads, true
}

// dirListings are dirListing of each directory among paths, the embedded ones left out.
func dirListings(paths []string, embeds map[string]bool) map[string]string {
	out := map[string]string{}
	for _, p := range paths {
		if embeds[p] {
			continue
		}
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			if l, ok := dirListing(p, ""); ok {
				out[p] = l
			}
		}
	}
	return out
}

// dirListing is what go list reads of a directory: the names of the files a package can be made
// of (sourceExt), and of its subdirectories that hold a Go file or a go.mod anywhere below (a
// package, or a nested module that takes packages out of ./...). A subdirectory the previous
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

// goHeads are the heads of the Go files among paths ("" for one that cannot be read).
func goHeads(paths []string) map[string]string {
	out := map[string]string{}
	for _, p := range paths {
		if strings.HasSuffix(p, ".go") {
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

// pathStamps are each path's stat stamp as a string ("-" for a path that is missing).
func pathStamps(paths []string) []string {
	out := make([]string, len(paths))
	var buf [48]byte
	for i, p := range paths {
		if st, _, err := fstamp.Stat(p); err == nil {
			out[i] = string(st.Append(buf[:0]))
		} else {
			out[i] = "-"
		}
	}
	return out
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
