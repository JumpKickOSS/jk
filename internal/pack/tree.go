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
// one entry, becomes the file dst). It refuses an entry that would leave dst or pass through a
// link: a packed tree never holds one, so an archive that does was not written by packTree.
func unpackTree(r io.Reader, dst string) error {
	tr := tar.NewReader(bufio.NewReaderSize(r, 256<<10))
	links := map[string]bool{}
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
		if name == "." && h.Typeflag == tar.TypeReg {
			if err := writeEntry(dst, tr, h); err != nil {
				return err
			}
			made = true
			continue
		}
		if !made {
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return err
			}
			made = true
		}
		if name == "" || path.IsAbs(name) || strings.Contains(name, `\`) || path.Clean(name) != name || strings.HasPrefix(name, "../") || name == ".." {
			return fmt.Errorf("packed tree: entry %q is not a plain relative path", h.Name)
		}
		for d := path.Dir(name); d != "."; d = path.Dir(d) {
			if links[d] {
				return fmt.Errorf("packed tree: entry %q lies under the link %q", h.Name, d)
			}
		}
		target := filepath.Join(dst, filepath.FromSlash(name))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(filepath.FromSlash(h.Linkname), target); err != nil {
				return err
			}
			links[name] = true
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := writeEntry(target, tr, h); err != nil {
				return err
			}
		default:
			return fmt.Errorf("packed tree: entry %q of type %q", h.Name, h.Typeflag)
		}
	}
	if !made {
		return os.MkdirAll(dst, 0o755)
	}
	return nil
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
