package pack

import (
	"archive/tar"
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"jumpkick.build/jk/internal/action"
)

// A packed output is one tar archive (uncompressed: the CAS keeps blobs as they are, and a tree
// of small text files restores fastest without a decompressor in the way) of the output's tree:
// directories, regular files with their executable bit, and symbolic links as links. Entries are
// sorted by path, carry no owner, time or other mode bits, so one tree always packs to the same
// bytes. See e2e/BENCH.md ("Big trees") for the measurement that chose it.

// treeEntry is one entry under a tree's root.
type treeEntry struct {
	rel  string // "/"-separated, relative to the root
	kind byte   // 'd' directory, 'f' file, 'l' link
	exec bool
	link string // a link's target, as written
}

// walkTree lists root's entries sorted by path without following links. A root that is a file
// is the one entry "".
func walkTree(root string) ([]treeEntry, error) {
	fi, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		e, ok, err := entryOf(root, "", fi)
		if err != nil || !ok {
			return nil, err
		}
		return []treeEntry{e}, nil
	}
	var out []treeEntry
	err = filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		info, err := de.Info()
		if err != nil {
			return err
		}
		e, ok, err := entryOf(p, filepath.ToSlash(rel), info)
		if err != nil {
			return err
		}
		if ok {
			out = append(out, e)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].rel < out[j].rel })
	return out, nil
}

func entryOf(p, rel string, fi fs.FileInfo) (treeEntry, bool, error) {
	switch {
	case fi.Mode()&fs.ModeSymlink != 0:
		t, err := os.Readlink(p)
		if err != nil {
			return treeEntry{}, false, err
		}
		return treeEntry{rel: rel, kind: 'l', link: filepath.ToSlash(t)}, true, nil
	case fi.IsDir():
		return treeEntry{rel: rel, kind: 'd'}, true, nil
	case fi.Mode().IsRegular():
		return treeEntry{rel: rel, kind: 'f', exec: runtime.GOOS != "windows" && fi.Mode().Perm()&0o111 != 0}, true, nil
	}
	return treeEntry{}, false, nil // sockets, devices: not outputs
}

// hasLinks reports whether a tree holds a symbolic link (stopping at the first).
func hasLinks(root string) bool {
	found := false
	_ = filepath.WalkDir(root, func(_ string, de fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if de.Type()&fs.ModeSymlink != 0 {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// packTree writes root's tree to w as a tar archive (see above).
func packTree(root string, w io.Writer, keepTimes bool) error {
	entries, err := walkTree(root)
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(w, 256<<10)
	tw := tar.NewWriter(bw)
	for _, e := range entries {
		h := &tar.Header{Name: e.rel, Format: tar.FormatPAX}
		switch e.kind {
		case 'd':
			h.Typeflag, h.Name, h.Mode = tar.TypeDir, e.rel+"/", 0o755
		case 'l':
			h.Typeflag, h.Linkname, h.Mode = tar.TypeSymlink, e.link, 0o777
		case 'f':
			p := filepath.Join(root, filepath.FromSlash(e.rel))
			if e.rel == "" {
				p = root
				h.Name = "."
			}
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			fi, err := f.Stat()
			if err != nil {
				f.Close()
				return err
			}
			h.Typeflag, h.Size, h.Mode = tar.TypeReg, fi.Size(), 0o644
			if keepTimes {
				h.ModTime = fi.ModTime()
			}
			if e.exec {
				h.Mode = 0o755
			}
			if err := tw.WriteHeader(h); err != nil {
				f.Close()
				return err
			}
			_, err = io.CopyN(tw, f, fi.Size())
			f.Close()
			if err != nil {
				return fmt.Errorf("%s changed while it was packed: %w", p, err)
			}
			continue
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return bw.Flush()
}

// unpackTree lays a packTree archive down at dst, which must not exist (a file archive, "." its
// one entry, becomes the file dst). A packed tree never holds what it refuses, so an archive that
// does was not written by packTree (a crafted or corrupt cache entry): an entry that would leave
// dst or lie under a link; two entries that are one path on a case-insensitive file system
// (action.FoldSet, on every platform); a link whose target is absolute or, resolved inside the
// tree as the kernel would, climbs out of it (checked once all links are known: a later link can
// change where an earlier one leads); hard links, devices and other special files. The caller
// removes dst on an error.
func unpackTree(r io.Reader, dst string) error {
	if _, err := os.Lstat(dst); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("packed tree: %s already exists; a tree is unpacked only where nothing is", dst)
	}
	tr := tar.NewReader(bufio.NewReaderSize(r, 256<<10))
	var names action.FoldSet
	links := map[string]string{}
	made := false
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(h.Name, "/")
		if name == "." && h.Typeflag == tar.TypeReg && !made {
			if err := writeEntry(dst, tr, h); err != nil {
				return err
			}
			made = true
			continue
		}
		if !made {
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			if err := os.Mkdir(dst, 0o755); err != nil {
				return err
			}
			made = true
		}
		if name == "" || path.IsAbs(name) || strings.Contains(name, `\`) || path.Clean(name) != name || strings.HasPrefix(name, "../") || name == ".." || !action.IsSafeRelative(name) {
			return fmt.Errorf("packed tree: entry %q is not a plain relative path", h.Name)
		}
		if prev, ok := names.Add(name, h.Typeflag == tar.TypeDir); !ok {
			return fmt.Errorf("packed tree: entry %q and %q are one path on a case-insensitive file system, or one lies under a link or file", h.Name, prev)
		}
		target := filepath.Join(dst, filepath.FromSlash(name))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := linkTargetSafe(name, h.Linkname); err != nil {
				return fmt.Errorf("packed tree: %w", err)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(filepath.FromSlash(h.Linkname), target); err != nil {
				return err
			}
			links[name] = h.Linkname
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := writeEntry(target, tr, h); err != nil {
				return err
			}
		default:
			return fmt.Errorf("packed tree: entry %q of type %q (only directories, files and links are restored)", h.Name, h.Typeflag)
		}
	}
	if !made {
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return os.Mkdir(dst, 0o755)
	}
	if err := linksStayInside(links); err != nil {
		return fmt.Errorf("packed tree: %w", err)
	}
	return nil
}

// linkTargetSafe refuses a link target that is empty, absolute (a leading / or \, a drive or UNC
// name) or holds a backslash, which Windows would read as a separator.
func linkTargetSafe(name, target string) error {
	if target == "" || path.IsAbs(target) || strings.ContainsAny(target, `\`+"\x00") || filepath.IsAbs(filepath.FromSlash(target)) ||
		len(target) >= 2 && target[1] == ':' {
		return fmt.Errorf("link %q -> %q: a restored link must be relative and stay in its tree", name, target)
	}
	return nil
}

// linksStayInside resolves every link of a tree (name -> target, "/"-separated, relative to the
// tree's root) as the kernel would, links inside the tree followed, and refuses one whose way
// climbs above the root at any point. A target that names nothing in the tree is a dangling link
// inside it, which is fine.
func linksStayInside(links map[string]string) error {
	folded := make(map[string]string, len(links)) // a case-insensitive file system follows "a" into the link "A"
	for name, target := range links {
		folded[action.FoldName(name)] = target
	}
	for name, target := range links {
		if err := linkTargetSafe(name, target); err != nil {
			return err
		}
		if !resolvesInside(folded, name, target) {
			return fmt.Errorf("link %q -> %q leads out of its tree", name, target)
		}
	}
	return nil
}

// resolvesInside walks target, link name's, from the link's directory, expanding every link it
// meets on the way (folded: links by action.FoldName; at most 64 expansions: a loop is refused),
// and reports whether it stays at or below the root throughout.
func resolvesInside(folded map[string]string, name, target string) bool {
	dir := path.Dir(name)
	var cur []string
	if dir != "." {
		cur = strings.Split(dir, "/")
	}
	todo := strings.Split(target, "/")
	for hops := 0; len(todo) > 0; {
		seg := todo[0]
		todo = todo[1:]
		switch seg {
		case "", ".":
			continue
		case "..":
			if len(cur) == 0 {
				return false
			}
			cur = cur[:len(cur)-1]
			continue
		}
		cur = append(cur, seg)
		t, isLink := folded[action.FoldName(strings.Join(cur, "/"))]
		if !isLink {
			continue
		}
		if hops++; hops > 64 {
			return false
		}
		cur = cur[:len(cur)-1]
		todo = append(strings.Split(t, "/"), todo...)
	}
	return true
}

func writeEntry(target string, r io.Reader, h *tar.Header) error {
	perm := os.FileMode(0o644)
	if h.Mode&0o111 != 0 {
		perm = 0o755
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	if _, err := io.CopyN(f, r, h.Size); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// An archive packed with keepTimes holds each file's time; one without holds none.
	if !h.ModTime.IsZero() && h.ModTime.Unix() > 0 {
		return os.Chtimes(target, h.ModTime, h.ModTime)
	}
	return nil
}
