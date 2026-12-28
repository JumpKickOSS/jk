package cas

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"jumpkick.build/jk/internal/osfile"
)

// Mode says which ways Materialize may lay a blob down.
type Mode int

const (
	// CloneOrCopy clones where the filesystem can and copies otherwise. The result never shares
	// storage a write could reach with the blob, so it is safe for outputs a tool rewrites in
	// place. The default.
	CloneOrCopy Mode = iota

	// CloneLinkOrCopy also hard-links when a clone is not possible, before falling back to a
	// copy. A hard link is the blob itself: it is only for consumers that never write the file.
	// Blobs are stored read-only (0400) on Unix so an in-place write fails rather than corrupting
	// the store, but a tool that changes the mode first would still reach the blob. A link also
	// shares the blob's mtime, which a reuse refresh moves. Executables are never linked (the
	// mode is per inode), and Windows never links (blobs there carry no read-only guard).
	CloneLinkOrCopy
)

// Method says how Materialize laid a blob down.
type Method int

const (
	Copied Method = iota
	Cloned
	Linked
)

func (m Method) String() string {
	switch m {
	case Cloned:
		return "cloned"
	case Linked:
		return "linked"
	default:
		return "copied"
	}
}

// MaterializeOptions tune one Materialize.
type MaterializeOptions struct {
	Mode Mode
	// Executable gives the file mode 0755 rather than 0644. Blobs carry no mode; records do.
	Executable bool
	// Verify re-reads a clone or a link to check it hashes to the digest. A copy is always
	// verified, in the same pass that writes it.
	Verify bool
}

// Materialize lays blob d down at dst, replacing whatever is there. The bytes are staged beside
// dst and renamed over it, so a reader of dst sees the old file or the whole new one. It returns
// ErrNotFound when the blob is absent (or vanishes mid-copy: another process pruned it), and an
// error wrapping ErrCorrupt when the bytes do not hash to d; a corrupt blob is deleted so the
// next put stores it again.
func (s *Store) Materialize(d Digest, dst string, opt MaterializeOptions) (Method, error) {
	info, err := s.Stat(d)
	if err != nil {
		return Copied, err
	}
	blob := s.Path(d)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return Copied, err
	}
	perm := os.FileMode(0o644)
	if opt.Executable {
		perm = 0o755
	}
	tmp := siblingTemp(dst)
	method, err := s.layDown(d, blob, info.Size, tmp, perm, opt)
	if err != nil {
		os.Remove(tmp)
		if errors.Is(err, ErrCorrupt) {
			s.Delete(d)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return method, ErrNotFound
		}
		return method, err
	}
	if err := replaceFile(tmp, dst); err != nil {
		os.Remove(tmp)
		return method, err
	}
	return method, nil
}

// MaterializeNew lays blob d down at dst, which must not exist (its directory must), without
// staging it beside dst: for a tree laid down where nothing is, which nobody reads until it is
// whole (a marker laid last says when). It saves Materialize's staging file and rename, most of
// the cost of a small file. The file is a copy, or a clone at CloneMinBytes and over, never a
// hard link whatever opt.Mode says: the tree's tools may write it in place. On an error nothing
// is left at dst; a corrupt blob is deleted, as Materialize does.
func (s *Store) MaterializeNew(d Digest, dst string, opt MaterializeOptions) (Method, error) {
	info, err := s.Stat(d)
	if err != nil {
		return Copied, err
	}
	perm := os.FileMode(0o644)
	if opt.Executable {
		perm = 0o755
	}
	opt.Mode = CloneOrCopy
	method, err := s.layDown(d, s.Path(d), info.Size, dst, perm, opt)
	if err != nil {
		if !errors.Is(err, fs.ErrExist) {
			os.Remove(dst)
		}
		if errors.Is(err, ErrCorrupt) {
			s.Delete(d)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return method, ErrNotFound
		}
	}
	return method, err
}

// WriteNew writes b to the file dst, which must not exist (its directory must), with the mode a blob
// is laid down with. On an error nothing is left at dst.
func WriteNew(dst string, b []byte, exec bool) error {
	perm := os.FileMode(0o644)
	if exec {
		perm = 0o755
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = chmodCreated(dst, perm) // the umask may have narrowed the create
	}
	if err == nil && exec {
		osfile.Released(dst)
	}
	if err != nil {
		os.Remove(dst)
	}
	return err
}

func (s *Store) layDown(d Digest, blob string, size int64, tmp string, perm os.FileMode, opt MaterializeOptions) (Method, error) {
	method, err := s.layDownAs(d, blob, size, tmp, perm, opt)
	if err == nil && opt.Executable {
		osfile.Released(tmp)
	}
	return method, err
}

func (s *Store) layDownAs(d Digest, blob string, size int64, tmp string, perm os.FileMode, opt MaterializeOptions) (Method, error) {
	if opt.Mode == CloneLinkOrCopy && !opt.Executable && linksAllowed {
		if err := os.Link(blob, tmp); err == nil {
			if opt.Verify {
				if err := s.Verify(d); err != nil {
					return Linked, err
				}
			}
			return Linked, nil
		}
	}
	if size >= CloneMinBytes {
		if err := cloneFile(blob, tmp); err == nil {
			if err := os.Chmod(tmp, perm); err != nil {
				return Cloned, err
			}
			if opt.Verify {
				got, _, err := SumFile(tmp)
				if err != nil {
					return Cloned, err
				}
				if got != d {
					return Cloned, fmt.Errorf("%w: %s laid down as %s", ErrCorrupt, d, got)
				}
			}
			return Cloned, nil
		}
	}
	got, err := copyHashed(blob, tmp, perm)
	if err != nil {
		return Copied, err
	}
	if got != d {
		return Copied, fmt.Errorf("%w: %s laid down as %s", ErrCorrupt, d, got)
	}
	return Copied, nil
}

func copyHashed(src, dst string, perm os.FileMode) (Digest, error) {
	in, err := os.Open(src)
	if err != nil {
		return Digest{}, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return Digest{}, err
	}
	h := sha256.New()
	_, err = copyPooled(io.MultiWriter(out, h), in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Digest{}, err
	}
	// The umask may have narrowed the create; the record decides the mode.
	if err := chmodCreated(dst, perm); err != nil {
		return Digest{}, err
	}
	var d Digest
	h.Sum(d[:0])
	return d, nil
}

func siblingTemp(dst string) string {
	return stagingName(filepath.Dir(dst), "mat")
}
