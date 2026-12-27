package pack

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/filesum"
	"jumpkick.build/jk/internal/osfile"
)

// Digests here are lower-case SHA-256 hex. A file's digest is the hash of its bytes; a
// directory's is the hash of its regular files' lines "<relative path>\x00<file digest>\n",
// sorted by path, so it names the tree's content and layout and nothing else (no mtimes, no
// modes, no empty directories).

func pdigest(h string) string { return "sha256:" + h }

// treeDigest hashes the files (relative paths and digests) of a tree.
func treeDigest(files map[string]string) string {
	rels := slices.Sorted(maps.Keys(files))
	h := sha256.New()
	for _, r := range rels {
		fmt.Fprintf(h, "%s\x00%s\n", r, files[r])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// digestPath digests a file or directory. For a directory files holds every regular file under
// it, absolute; for a file, the file.
func digestPath(p string) (digest string, files []string, err error) {
	digest, summed, _, err := digestTree(p)
	for _, f := range summed {
		files = append(files, f.Path)
	}
	return digest, files, err
}

// digestTree is digestPath, each file with its size and digest, and the tree's symbolic links ("<relative path>\x00<target>", sorted).
// A link under a directory is not followed: it is the line "<relative path>\x00link:<target>" in
// the tree's digest, so a tree of regular files digests as it always did and a link's target is
// part of the content. p itself is followed when it is a link to a directory: an action that reads
// through it reads what is behind it.
func digestTree(p string) (digest string, files []action.File, links []string, err error) {
	fi, err := os.Stat(p)
	if err != nil {
		return "", nil, nil, err
	}
	if !fi.IsDir() {
		d, err := filesum.Sum(p, fi)
		if err != nil {
			return "", nil, nil, err
		}
		f, err := summedFile(p, fi, d)
		return d, []action.File{f}, nil, err
	}
	sums := map[string]string{}
	real := osfile.FollowDir(p)
	err = filepath.WalkDir(real, func(f string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(real, f)
		if real != p {
			f = filepath.Join(p, rel) // as the caller spells it
		}
		if de.Type()&fs.ModeSymlink != 0 {
			t, err := os.Readlink(f)
			if err != nil {
				return err
			}
			sums[filepath.ToSlash(rel)] = "link:" + filepath.ToSlash(t)
			links = append(links, filepath.ToSlash(rel)+"\x00"+filepath.ToSlash(t))
			return nil
		}
		if !de.Type().IsRegular() {
			return nil
		}
		info, err := de.Info()
		if err != nil {
			return err
		}
		d, err := filesum.Sum(f, info)
		if err != nil {
			return err
		}
		sums[filepath.ToSlash(rel)] = d
		sf, err := summedFile(f, info, d)
		files = append(files, sf)
		return err
	})
	if err != nil {
		return "", nil, nil, err
	}
	sortFiles(files)
	sort.Strings(links)
	return treeDigest(sums), files, links, nil
}

// summedFile is the file p, whose stat was fi when it was found to have the digest d.
func summedFile(p string, fi fs.FileInfo, d string) (action.File, error) {
	sum, err := cas.ParseDigest(d)
	return action.File{Path: p, Sum: sum, Size: fi.Size()}, err
}

func sortFiles(files []action.File) {
	slices.SortFunc(files, func(a, b action.File) int { return strings.Compare(a.Path, b.Path) })
}

// entryDigest is the key token of one glob match, and the content digest to hand a worker ("" for
// a link to a directory). A link is "link:<target>", followed by "@<digest>" when it resolves to a
// regular file (so an edit through the link moves the key); a link to a directory is not
// followed: what it names is its own member's or action's input.
func entryDigest(p string) (token, digest string, err error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return "", "", err
	}
	if fi.Mode()&fs.ModeSymlink == 0 {
		d, _, err := digestPath(p)
		return d, d, err
	}
	t, err := os.Readlink(p)
	if err != nil {
		return "", "", err
	}
	token = "link:" + filepath.ToSlash(t)
	if ti, err := os.Stat(p); err == nil && ti.Mode().IsRegular() {
		d, err := filesum.Sum(p, ti)
		if err != nil {
			return "", "", err
		}
		return token + "@" + d, d, nil
	}
	return token, "", nil
}

// namesSkip is what a Names input under base leaves out: the plan's in-tree outputs and jkd's
// output root (pa.skip), and what an exclude pattern (relative to base, as a glob's) matches.
func namesSkip(pa *PlannedAction, base string, exclude []string) func(abs, rel string, dir bool) bool {
	excluded := excludeMatcher(exclude)
	return func(abs, _ string, dir bool) bool {
		if pa.skip[abs] {
			return true
		}
		rel, err := filepath.Rel(base, abs)
		return err == nil && excluded(filepath.ToSlash(rel), dir)
	}
}

// namesFilter names what namesSkip leaves out, for treekey.Names to remember a directory's part
// under: the exclude patterns and the skipped paths.
func namesFilter(pa *PlannedAction, exclude []string) string {
	skipped := slices.Sorted(maps.Keys(pa.skip))
	h := sha256.New()
	for _, s := range append(slices.Clone(exclude), "\x00") {
		h.Write([]byte(s + "\n"))
	}
	for _, s := range skipped {
		h.Write([]byte(s + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// excludeMatcher reports whether a /-separated relative path matches one of exclude's patterns:
// the pattern itself, or for a directory, a pattern ending in "/**" without that ending.
func excludeMatcher(exclude []string) func(rel string, dir bool) bool {
	var ex [][]string
	for _, e := range exclude {
		ex = append(ex, strings.Split(e, "/"))
	}
	return func(rel string, dir bool) bool {
		name := strings.Split(rel, "/")
		for _, e := range ex {
			if matchSegs(e, name) {
				return true
			}
			if dir && len(e) > 1 && e[len(e)-1] == "**" && matchSegs(e[:len(e)-1], name) {
				return true
			}
		}
		return false
	}
}

// Excludes is whether a path relative to a tree (/-separated; dir, a directory) matches one of the
// exclude patterns, as an input's do.
func Excludes(patterns []string) func(rel string, dir bool) bool { return excludeMatcher(patterns) }

// globBase is the directories a pattern names before its first wildcard.
func globBase(pattern string) string {
	segs := strings.Split(pattern, "/")
	fixed := 0
	for fixed < len(segs)-1 && !strings.ContainsAny(segs[fixed], "*?[") {
		fixed++
	}
	return path.Join(segs[:fixed]...)
}

// globFiles returns the regular files and symbolic links under root matching pattern (relative,
// /-separated, with path.Match segments and ** for any number of segments), as sorted relative
// paths. A match of an exclude pattern is dropped, and a directory one names (the pattern, or the
// pattern without a trailing "/**") is not walked; nor is any directory in skip (absolute paths:
// the plan's in-tree outputs), nor one no file of which the pattern can match. The directory the
// pattern's fixed part names is followed when it is a link; a link below it is not.
func globFiles(root, pattern string, exclude []string, skip map[string]bool) ([]string, error) {
	segs := strings.Split(pattern, "/")
	excluded := excludeMatcher(exclude)
	start := filepath.Join(root, filepath.FromSlash(globBase(pattern)))
	var out []string
	real := osfile.FollowDir(start)
	err := filepath.WalkDir(real, func(f string, de fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && f == real {
				return filepath.SkipAll
			}
			return err
		}
		if real != start {
			below, _ := filepath.Rel(real, f)
			f = filepath.Join(start, below) // as the caller spells it
		}
		rel, _ := filepath.Rel(root, f)
		rel = filepath.ToSlash(rel)
		if de.IsDir() {
			if f != start && (skip[f] || excluded(rel, true) || !reaches(segs, strings.Split(rel, "/"))) {
				return filepath.SkipDir
			}
			return nil
		}
		if !de.Type().IsRegular() && de.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		if skip[f] || excluded(rel, false) {
			return nil
		}
		if matchSegs(segs, strings.Split(rel, "/")) {
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// reaches reports whether pat can match a path below the directory dir.
func reaches(pat, dir []string) bool {
	for i, d := range dir {
		if i == len(pat) {
			return false
		}
		if pat[i] == "**" {
			return true
		}
		if ok, _ := path.Match(pat[i], d); !ok {
			return false
		}
	}
	return len(pat) > len(dir)
}

func matchSegs(pat, name []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for i := 0; i <= len(name); i++ {
				if matchSegs(pat[1:], name[i:]) {
					return true
				}
			}
			return false
		}
		if len(name) == 0 {
			return false
		}
		if ok, _ := path.Match(pat[0], name[0]); !ok {
			return false
		}
		pat, name = pat[1:], name[1:]
	}
	return len(name) == 0
}
