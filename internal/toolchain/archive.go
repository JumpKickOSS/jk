package toolchain

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"jumpkick.build/jk/internal/osfile"
)

// Decoder unwraps a compressed stream. The standard library decodes gzip; a caller that has an xz
// (or other) decoder registers it under the format's compression name ("xz") in Config.Decoders.
type Decoder func(io.Reader) (io.Reader, error)

// extractOptions says how to unpack one archive.
type extractOptions struct {
	format   string
	strip    int
	fileName string // for ArchiveNone
	maxBytes int64  // total bytes written; 0 = default
	decoders map[string]Decoder
}

const defaultMaxUnpacked = 32 << 30

// extract unpacks archive into dest, an empty directory, refusing anything that could write
// outside dest: absolute or ".." names, links whose targets leave dest (judged physically, through
// links planted earlier), entries written through a link, names that collide when case is folded,
// duplicate entries, device files. File modes keep their permission bits less group/other write;
// set-id and sticky bits are dropped.
func extract(ctx context.Context, archive, dest string, o extractOptions) error {
	if o.maxBytes <= 0 {
		o.maxBytes = defaultMaxUnpacked
	}
	x := &extractor{ctx: ctx, dest: dest, strip: o.strip, max: o.maxBytes, seen: map[string]seenEntry{}}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	switch o.format {
	case ArchiveZip:
		st, err := f.Stat()
		if err != nil {
			return err
		}
		zr, err := zip.NewReader(f, st.Size())
		if err != nil {
			return fmt.Errorf("toolchain: zip: %w", err)
		}
		err = x.zip(zr)
		if err != nil {
			return err
		}
	case ArchiveTarGz:
		gz, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("toolchain: gzip: %w", err)
		}
		defer gz.Close()
		if err := x.tar(tar.NewReader(gz)); err != nil {
			return err
		}
	case ArchiveTarXz:
		dec := o.decoders["xz"]
		if dec == nil {
			return fmt.Errorf("toolchain: tar.xz: %w (register Config.Decoders[\"xz\"])", ErrNeedDecoder)
		}
		r, err := dec(f)
		if err != nil {
			return fmt.Errorf("toolchain: xz: %w", err)
		}
		if err := x.tar(tar.NewReader(r)); err != nil {
			return err
		}
	case ArchiveTar:
		if err := x.tar(tar.NewReader(f)); err != nil {
			return err
		}
	case ArchiveNone:
		name := o.fileName
		if ValidIdentity(name) != nil {
			return fmt.Errorf("toolchain: file name %q: %w", name, ErrUnsafeArchive)
		}
		if err := x.file(name, 0o755, f); err != nil {
			return err
		}
	default:
		return fmt.Errorf("toolchain: archive format %q is not supported", o.format)
	}
	return checkLinksInside(dest)
}

type seenEntry struct {
	name string
	dir  bool
}

type extractor struct {
	ctx     context.Context
	dest    string
	strip   int
	max     int64
	written int64
	seen    map[string]seenEntry
}

func unsafeErr(format string, a ...any) error {
	return fmt.Errorf("toolchain: %s: %w", fmt.Sprintf(format, a...), ErrUnsafeArchive)
}

// clean judges an archive name and returns it relative to dest after stripping, '/'-separated; ""
// when stripping consumed it.
func (x *extractor) clean(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, "\x00\\:") {
		return "", unsafeErr("entry name %q", name)
	}
	if strings.HasPrefix(name, "/") {
		return "", unsafeErr("absolute entry %q", name)
	}
	var parts []string
	for seg := range strings.SplitSeq(name, "/") {
		switch seg {
		case "", ".":
			continue
		case "..":
			return "", unsafeErr("entry %q leaves the archive", name)
		}
		parts = append(parts, seg)
	}
	if len(parts) <= x.strip {
		return "", nil
	}
	return strings.Join(parts[x.strip:], "/"), nil
}

// claim records rel, refusing a duplicate or a case-folded collision.
func (x *extractor) claim(rel string, dir bool) error {
	key := strings.ToLower(rel)
	if prev, ok := x.seen[key]; ok {
		if prev.name != rel {
			return unsafeErr("%q and %q collide on a case-insensitive file system", prev.name, rel)
		}
		if !(prev.dir && dir) {
			return unsafeErr("duplicate entry %q", rel)
		}
		return nil
	}
	x.seen[key] = seenEntry{name: rel, dir: dir}
	return nil
}

// parent makes rel's parent directories, refusing any existing component that is not a real
// directory (a link planted by an earlier entry, or a file).
func (x *extractor) parent(rel string) error {
	dir := path.Dir(rel)
	if dir == "." {
		return nil
	}
	cur := x.dest
	prefix := ""
	for seg := range strings.SplitSeq(dir, "/") {
		cur = filepath.Join(cur, seg)
		prefix = path.Join(prefix, seg)
		if err := x.claim(prefix, true); err != nil {
			return err
		}
		st, err := os.Lstat(cur)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if err := os.Mkdir(cur, 0o755); err != nil {
				return err
			}
		case err != nil:
			return err
		case st.Mode()&fs.ModeSymlink != 0:
			return unsafeErr("entry %q is written through the link %q", rel, seg)
		case !st.IsDir():
			return unsafeErr("entry %q is written below the file %q", rel, seg)
		}
	}
	return nil
}

// fileMode keeps an entry's permission bits less group/other write and set-id/sticky, and makes
// the file owner-readable and -writable (so the store can remove it).
func fileMode(m int64) os.FileMode {
	return os.FileMode(m)&0o755 | 0o600
}

func (x *extractor) dir(rel string) error {
	if err := x.claim(rel, true); err != nil {
		return err
	}
	if err := x.parent(rel); err != nil {
		return err
	}
	p := filepath.Join(x.dest, filepath.FromSlash(rel))
	st, err := os.Lstat(p)
	if err == nil {
		if !st.IsDir() || st.Mode()&fs.ModeSymlink != 0 {
			return unsafeErr("directory %q replaces a link or file", rel)
		}
		return nil
	}
	return os.Mkdir(p, 0o755)
}

func (x *extractor) file(rel string, mode int64, r io.Reader) error {
	if err := x.ctx.Err(); err != nil {
		return err
	}
	if err := x.claim(rel, false); err != nil {
		return err
	}
	if err := x.parent(rel); err != nil {
		return err
	}
	p := filepath.Join(x.dest, filepath.FromSlash(rel))
	out, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(r, x.max-x.written+1))
	x.written += n
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if x.written > x.max {
		return unsafeErr("archive unpacks to more than %d bytes", x.max)
	}
	perm := fileMode(mode)
	if err := os.Chmod(p, perm); err != nil {
		return err
	}
	if perm&0o111 != 0 {
		osfile.Released(p)
	}
	return nil
}

func (x *extractor) symlink(rel, target string) error {
	if err := x.claim(rel, false); err != nil {
		return err
	}
	if target == "" || strings.HasPrefix(target, "/") || strings.ContainsAny(target, "\x00\\:") {
		return unsafeErr("link %q -> %q is absolute or malformed", rel, target)
	}
	if err := x.parent(rel); err != nil {
		return err
	}
	if escapes(x.dest, path.Dir(rel)+"/"+target) {
		return unsafeErr("link %q -> %q leaves the tree", rel, target)
	}
	p := filepath.Join(x.dest, filepath.FromSlash(rel))
	err := os.Symlink(filepath.FromSlash(target), p)
	if err != nil && runtime.GOOS == "windows" {
		// Without the symlink privilege, a link to a file already unpacked becomes a copy.
		src := filepath.Join(x.dest, filepath.FromSlash(path.Join(path.Dir(rel), target)))
		if st, serr := os.Stat(src); serr == nil && st.Mode().IsRegular() {
			return copyFile(src, p, st.Mode())
		}
	}
	return err
}

func (x *extractor) hardlink(rel, target string) error {
	if err := x.claim(rel, false); err != nil {
		return err
	}
	t, err := x.clean(target)
	if err != nil {
		return err
	}
	if t == "" {
		return unsafeErr("hard link %q -> %q points at a stripped entry", rel, target)
	}
	if prev, ok := x.seen[strings.ToLower(t)]; !ok || prev.dir || prev.name != t {
		return unsafeErr("hard link %q -> %q names no earlier file", rel, target)
	}
	if err := x.parent(rel); err != nil {
		return err
	}
	src := filepath.Join(x.dest, filepath.FromSlash(t))
	st, err := os.Lstat(src)
	if err != nil || !st.Mode().IsRegular() || escapes(x.dest, t) {
		return unsafeErr("hard link %q -> %q is not a file inside the tree", rel, target)
	}
	p := filepath.Join(x.dest, filepath.FromSlash(rel))
	if err := os.Link(src, p); err != nil {
		return copyFile(src, p, st.Mode())
	}
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode.Perm()|0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

func isAppleDouble(name string) bool {
	return strings.HasPrefix(path.Base(strings.TrimSuffix(name, "/")), "._")
}

func (x *extractor) tar(tr *tar.Reader) error {
	for {
		if err := x.ctx.Err(); err != nil {
			return err
		}
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("toolchain: tar: %w", err)
		}
		if h.Typeflag == tar.TypeXGlobalHeader || isAppleDouble(h.Name) {
			continue
		}
		rel, err := x.clean(h.Name)
		if err != nil {
			return err
		}
		if rel == "" {
			continue
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = x.dir(rel)
		case tar.TypeReg: // archive/tar reports the old '\x00' type as TypeReg
			err = x.file(rel, h.Mode, tr)
		case tar.TypeSymlink:
			err = x.symlink(rel, h.Linkname)
		case tar.TypeLink:
			err = x.hardlink(rel, h.Linkname)
		default:
			err = unsafeErr("entry %q has type %q", h.Name, h.Typeflag)
		}
		if err != nil {
			return err
		}
	}
}

func (x *extractor) zip(zr *zip.Reader) error {
	for _, f := range zr.File {
		if err := x.ctx.Err(); err != nil {
			return err
		}
		if isAppleDouble(f.Name) || strings.HasPrefix(f.Name, "__MACOSX/") {
			continue
		}
		rel, err := x.clean(f.Name)
		if err != nil {
			return err
		}
		if rel == "" {
			continue
		}
		m := f.Mode()
		switch {
		case strings.HasSuffix(f.Name, "/") || m.IsDir():
			err = x.dir(rel)
		case m&fs.ModeSymlink != 0:
			var target []byte
			target, err = readZipSmall(f, 4096)
			if err == nil {
				err = x.symlink(rel, string(target))
			}
		case m.IsRegular():
			var rc io.ReadCloser
			rc, err = f.Open()
			if err == nil {
				perm := int64(m.Perm())
				if perm == 0 {
					perm = 0o644
				}
				err = x.file(rel, perm, rc)
				rc.Close()
			}
		default:
			err = unsafeErr("entry %q has mode %s", f.Name, m)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func readZipSmall(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = unsafeErr("link entry %q is too long", f.Name)
	}
	return b, err
}

// escapes reports whether rel ('/'-separated, relative to root) resolves outside root, following
// the links already under root component by component. A component that does not exist is taken
// as written.
func escapes(root, rel string) bool {
	var stack []string // resolved components below root
	pending := strings.Split(rel, "/")
	hops := 0
	for len(pending) > 0 {
		seg := pending[0]
		pending = pending[1:]
		switch seg {
		case "", ".":
			continue
		case "..":
			if len(stack) == 0 {
				return true
			}
			stack = stack[:len(stack)-1]
			continue
		}
		cur := filepath.Join(append([]string{root}, append(stack, seg)...)...)
		st, err := os.Lstat(cur)
		if err != nil || st.Mode()&fs.ModeSymlink == 0 {
			stack = append(stack, seg)
			continue
		}
		hops++
		if hops > 64 {
			return true
		}
		target, err := os.Readlink(cur)
		if err != nil {
			return true
		}
		target = filepath.ToSlash(target)
		if strings.HasPrefix(target, "/") || filepath.IsAbs(target) || filepath.VolumeName(target) != "" {
			return true
		}
		pending = append(strings.Split(target, "/"), pending...)
	}
	return false
}

// checkLinksInside judges every link under root once the whole tree is written: a later entry can
// change what an earlier link resolves through.
func checkLinksInside(root string) error {
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		target, err := os.Readlink(p)
		if err != nil {
			return err
		}
		if escapes(root, path.Dir(rel)+"/"+filepath.ToSlash(target)) {
			return unsafeErr("link %q -> %q leaves the tree", rel, target)
		}
		return nil
	})
}
