package image

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"

	"jumpkick.build/jk/protocol"
)

// RunsHere says whether this machine runs programs of a platform's images outside a container.
func RunsHere(platform string) bool {
	return runtime.GOOS == "linux" && platform == "linux/"+runtime.GOARCH
}

// Pinned is the base by its digest, host included, as any container engine takes it.
func (b Base) Pinned() (string, error) {
	r, err := name.ParseReference(b.Ref)
	if err != nil {
		return "", err
	}
	// The library's name of Docker Hub is its old one, which Podman's short-name rules do not know.
	return strings.Replace(r.Context().Name(), name.DefaultRegistry+"/", "docker.io/", 1) + "@" + b.Digest, nil
}

// Lay writes a base into dir, for an action that reads it (protocol.RoleImageBase): which image it
// is, and its files where this machine runs its programs. What dir held goes.
func (b *Bases) Lay(ctx context.Context, base Base, dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	root := filepath.Join(dir, protocol.ImageBaseRoot)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	pinned, err := base.Pinned()
	if err != nil {
		return err
	}
	said, err := json.Marshal(struct {
		Image    string `json:"image"`
		Platform string `json:"platform"`
	}{pinned, base.Platform})
	if err != nil {
		return err
	}
	if RunsHere(base.Platform) {
		if err := os.Mkdir(root, 0o755); err != nil {
			return err
		}
		if err := b.unpack(ctx, base, root); errors.Is(err, errZstd) {
			err = os.RemoveAll(root) // a container engine runs it
			if err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, protocol.ImageBaseFile), append(said, '\n'), 0o644)
}

var errZstd = errors.New("a layer is compressed with zstd")

// unpack applies the base's layers to the empty directory dir, in order, as a container engine does.
func (b *Bases) unpack(ctx context.Context, base Base, dir string) error {
	var m v1.Manifest
	if err := json.Unmarshal(base.Manifest, &m); err != nil {
		return err
	}
	for _, l := range m.Layers {
		mt, err := layerType(l.MediaType)
		if err != nil {
			return err
		}
		if mt == types.OCILayerZStd {
			return errZstd
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, l := range m.Layers {
		if err := b.unpackLayer(ctx, base, l, root); err != nil {
			return fmt.Errorf("the base image %s: layer %s: %w", base.Ref, l.Digest, err)
		}
	}
	return nil
}

func (b *Bases) unpackLayer(ctx context.Context, base Base, l v1.Descriptor, root *os.Root) error {
	rc, err := b.Layer(ctx, base, l.Digest)
	if err != nil {
		return err
	}
	defer rc.Close()
	var r io.Reader = bufio.NewReaderSize(contextReader{ctx, rc}, 256<<10)
	if mt, _ := layerType(l.MediaType); mt == types.OCILayer {
		if r, err = gzip.NewReader(r); err != nil {
			return err
		}
	}
	return applyLayer(r, root)
}

// applyLayer lays one layer's entries over what root holds. root keeps every write inside it: a
// registry's archive may name anything. A link is kept when it stays inside, an absolute one made
// relative to where it lies, since the tree is read where it lies and not as "/".
func applyLayer(r io.Reader, root *os.Root) error {
	// own is what this layer wrote, with the directories above it: a whiteout is of the layers below.
	own := map[string]bool{}
	claim := func(p string) {
		for ; p != "." && !own[p]; p = path.Dir(p) {
			own[p] = true
		}
	}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		n := path.Clean(strings.TrimLeft(h.Name, "/"))
		if n == "." || n == ".." || strings.HasPrefix(n, "../") {
			continue
		}
		parent, err := physical(root, path.Dir(n))
		if err != nil {
			continue // below a link that leads out
		}
		at, name := path.Join(parent, path.Base(n)), path.Base(n)
		if name == ".wh..wh..opq" {
			if err := below(root, parent, own); err != nil {
				return err
			}
			continue
		}
		if gone, ok := strings.CutPrefix(name, ".wh."); ok {
			if gone != "" && gone != "." && gone != ".." {
				if err := whiteout(root, path.Join(parent, gone), own); err != nil {
					return err
				}
			}
			continue
		}
		var link string
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeDir:
		case tar.TypeSymlink:
			if link = inside(parent, h.Linkname); link == "" {
				continue
			}
		case tar.TypeLink:
			src := path.Clean(strings.TrimLeft(h.Linkname, "/"))
			dir, err := physical(root, path.Dir(src))
			if err != nil {
				continue
			}
			link = path.Join(dir, path.Base(src))
			if fi, err := root.Lstat(link); err != nil || !fi.Mode().IsRegular() || link == at {
				continue
			}
		default:
			continue // devices and pipes
		}
		if err := makeDir(root, parent, own); err != nil {
			return err
		}
		if fi, err := root.Lstat(at); err == nil && !(fi.IsDir() && h.Typeflag == tar.TypeDir) {
			if own[at] && fi.IsDir() {
				return fmt.Errorf("%s is a directory and a file", n)
			}
			if err := root.RemoveAll(at); err != nil {
				return err
			}
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = root.Mkdir(at, 0o755)
			if errors.Is(err, fs.ErrExist) {
				err = nil
			}
		case tar.TypeSymlink:
			err = root.Symlink(link, at)
		case tar.TypeLink:
			err = root.Link(link, at)
		default:
			err = writeFile(root, at, h, tr)
		}
		if err != nil {
			return err
		}
		claim(at)
	}
}

func writeFile(root *os.Root, at string, h *tar.Header, r io.Reader) error {
	f, err := root.OpenFile(at, os.O_CREATE|os.O_EXCL|os.O_WRONLY, h.FileInfo().Mode().Perm()&0o755|0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = root.Chtimes(at, h.ModTime, h.ModTime)
	}
	return err
}

// makeDir makes dir and those above it; what a lower layer has there that is no directory goes.
func makeDir(root *os.Root, dir string, own map[string]bool) error {
	if dir == "." {
		return nil
	}
	if fi, err := root.Lstat(dir); err == nil && fi.IsDir() {
		return nil
	}
	if err := makeDir(root, path.Dir(dir), own); err != nil {
		return err
	}
	if _, err := root.Lstat(dir); err == nil {
		if own[dir] {
			return fmt.Errorf("%s is a file and a directory", dir)
		}
		if err := root.Remove(dir); err != nil {
			return err
		}
	}
	return root.Mkdir(dir, 0o755)
}

// whiteout removes p as the layers below left it: what this layer wrote there stays.
func whiteout(root *os.Root, p string, own map[string]bool) error {
	if !own[p] {
		return root.RemoveAll(p)
	}
	if fi, err := root.Lstat(p); err != nil || !fi.IsDir() {
		return nil
	}
	return below(root, p, own)
}

// below whites out everything in the directory dir.
func below(root *os.Root, dir string, own map[string]bool) error {
	f, err := root.Open(dir)
	if err != nil {
		return nil // nothing is there
	}
	names, err := f.Readdirnames(-1)
	_ = f.Close()
	if err != nil {
		return nil // no directory
	}
	for _, n := range names {
		if err := whiteout(root, path.Join(dir, n), own); err != nil {
			return err
		}
	}
	return nil
}

// physical is where the directory dir lies in root with the links on its way followed; what is not
// there yet lies where its name says.
func physical(root *os.Root, dir string) (string, error) {
	at, rest := ".", strings.Split(path.Clean(dir), "/")
	for links := 0; len(rest) > 0; {
		p := path.Join(at, rest[0])
		rest = rest[1:]
		if p == ".." || strings.HasPrefix(p, "../") {
			return "", fs.ErrInvalid
		}
		fi, err := root.Lstat(p)
		if err != nil || fi.Mode()&fs.ModeSymlink == 0 {
			at = p
			continue
		}
		if links++; links > 40 {
			return "", fs.ErrInvalid
		}
		t, err := root.Readlink(p)
		if err != nil {
			return "", err
		}
		rest = append(strings.Split(path.Clean(t), "/"), rest...) // relative: inside makes no other
	}
	return at, nil
}

// inside is the target of a link that lies in dir, relative to dir, or "" for one that leads out of
// the image or climbs after a name, which a link on its way could turn into one that does.
func inside(dir, target string) string {
	abs := strings.HasPrefix(target, "/")
	named, depth := false, 0
	for _, s := range strings.Split(target, "/") {
		switch s {
		case "", ".":
		case "..":
			if abs || named {
				return ""
			}
			depth++
		default:
			named = true
		}
	}
	if target == "" {
		return ""
	}
	up := 0
	if dir != "." {
		up = strings.Count(dir, "/") + 1
	}
	if abs {
		rel := path.Join(strings.Repeat("../", up)+".", path.Clean(target)[1:])
		return rel
	}
	if depth > up {
		return ""
	}
	return path.Clean(target)
}
