package gopack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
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
	paths []string // stamped, in order
	stamp string
	pkgs  []*golist.Package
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
	if ok && stamp(e.paths) == e.stamp {
		return e.pkgs, nil
	}
	pkgs, err := golist.List(ctx, r, goBin, dir, env, tests)
	if err != nil {
		return nil, err
	}
	paths := stampPaths(dir, pkgs)
	e = listEntry{paths: paths, stamp: stamp(paths), pkgs: pkgs}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = map[string]listEntry{}
	}
	c.entries[key] = e
	c.mu.Unlock()
	return pkgs, nil
}

// stampPaths are the paths whose stat says whether a go list answer still holds.
func stampPaths(dir string, pkgs []*golist.Package) []string {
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
			}
		}
		for _, f := range slices.Concat(pk.EmbedFiles, pk.TestEmbedFiles, pk.XTestEmbedFiles) {
			if !filepath.IsAbs(f) {
				f = filepath.Join(pk.Dir, f)
			}
			for d := filepath.Dir(f); strings.HasPrefix(d, pk.Dir) && d != pk.Dir; d = filepath.Dir(d) {
				add(d)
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
	return out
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
