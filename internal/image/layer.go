package image

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"

	"jumpkick.build/jk/internal/osfile"
)

// Entry is files that go into a layer. Exactly one of Paths and Text is their source.
type Entry struct {
	// Paths are the files or directories; Root, when set, is the directory each keeps its path below
	// (a glob's matches), else there is one and it lands at To.
	Paths []string
	Root  string
	Text  *string
	// To is an absolute path in the image; a file whose To ends in "/" keeps its name below it.
	To string
	// Sub takes this part of a directory; Skip leaves out paths relative to what is taken.
	Sub  string
	Skip func(rel string, dir bool) bool
	// Served gives each file a time of its content's.
	Served bool
}

// Layer is a built layer's description, beside its file.
type Layer struct {
	Name     string  `json:"name"`
	Platform string  `json:"platform,omitempty"`
	Digest   v1.Hash `json:"digest"`
	DiffID   v1.Hash `json:"diffId"`
	Size     int64   `json:"size"`
	Files    int     `json:"files"`
}

// The files of a built layer in its directory.
const (
	layerFile = "layer.tar.gz"
	layerInfo = "layer.json"
)

// fixedTime is every file's time, but a served one's.
var fixedTime = time.Unix(1, 0).UTC()

// item is one member of the archive.
type item struct {
	path   string // the file on disk; "" for a directory or text
	text   []byte
	link   string
	dir    bool
	served bool
}

// BuildLayer writes the layer of entries into dir, a later entry's file taking the place of an
// earlier one's.
func BuildLayer(ctx context.Context, name, platform string, entries []Entry, dir string) (Layer, error) {
	items := map[string]item{}
	for _, e := range entries {
		if err := e.collect(ctx, items); err != nil {
			return Layer{}, err
		}
	}
	// A file where another entry has a directory: the engine's extraction would drop one of them.
	names := slices.Sorted(maps.Keys(items))
	files := 0
	for _, n := range names {
		if !items[n].dir {
			files++
		}
		for p := path.Dir(n); p != "."; p = path.Dir(p) {
			if it, ok := items[p]; ok && !it.dir {
				return Layer{}, fmt.Errorf("/%s is a file, and /%s goes below it", p, n)
			}
		}
	}
	if files == 0 && slices.ContainsFunc(entries, func(e Entry) bool { return e.Served }) {
		return Layer{}, errors.New("there are no files to serve")
	}
	out, err := osfile.Create(filepath.Join(dir, layerFile))
	if err != nil {
		return Layer{}, err
	}
	defer out.Close()
	compressed := &counted{w: out, h: sha256.New()}
	buf := bufio.NewWriterSize(compressed, 256<<10)
	zw, _ := gzip.NewWriterLevel(buf, gzip.DefaultCompression)
	diff := sha256.New()
	tw := tar.NewWriter(io.MultiWriter(zw, diff))
	for _, n := range names {
		if err := ctx.Err(); err != nil {
			return Layer{}, err
		}
		if err := write(tw, n, items[n]); err != nil {
			return Layer{}, err
		}
	}
	if err := errors.Join(tw.Close(), zw.Close(), buf.Flush(), out.Close()); err != nil {
		return Layer{}, err
	}
	l := Layer{Name: name, Platform: platform, Digest: hashOf(compressed.h), DiffID: hashOf(diff), Size: compressed.n, Files: files}
	b, err := json.Marshal(l)
	if err != nil {
		return Layer{}, err
	}
	return l, os.WriteFile(filepath.Join(dir, layerInfo), append(b, '\n'), 0o644)
}

// ReadLayer is the layer BuildLayer wrote into dir.
func ReadLayer(dir string) (Layer, error) {
	var l Layer
	b, err := os.ReadFile(filepath.Join(dir, layerInfo))
	if err == nil {
		err = json.Unmarshal(b, &l)
	}
	return l, err
}

type counted struct {
	w io.Writer
	h hash.Hash
	n int64
}

func (c *counted) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.h.Write(p[:n])
	c.n += int64(n)
	return n, err
}

func hashOf(h hash.Hash) v1.Hash {
	return v1.Hash{Algorithm: "sha256", Hex: hex.EncodeToString(h.Sum(nil))}
}

func (e Entry) collect(ctx context.Context, items map[string]item) error {
	to := path.Clean(e.To)
	into := strings.HasSuffix(e.To, "/")
	at := func(rel string) string { return strings.TrimPrefix(path.Join(to, rel), "/") }
	if e.Text != nil {
		if into || at("") == "" {
			return fmt.Errorf("%s names no file", e.To)
		}
		items[at("")] = item{text: []byte(*e.Text), served: e.Served}
		return nil
	}
	if len(e.Paths) == 0 {
		return fmt.Errorf("nothing was found for %s", e.To)
	}
	for _, p := range e.Paths {
		rel := ""
		if e.Root != "" {
			r, err := filepath.Rel(e.Root, p)
			if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
				return fmt.Errorf("%s is not below %s", p, e.Root)
			}
			rel = filepath.ToSlash(r)
		}
		src := p
		if e.Sub != "" {
			src = filepath.Join(p, filepath.FromSlash(e.Sub))
		}
		stat := os.Stat
		if e.Root != "" {
			stat = os.Lstat // a glob's match may be a link, kept as one
		}
		fi, err := stat(src)
		if errors.Is(err, fs.ErrNotExist) {
			what := e.Sub
			if what == "" {
				what = filepath.Base(src)
			}
			return fmt.Errorf("the build made no %s, which goes to %s", what, e.To)
		}
		if err != nil {
			return err
		}
		switch {
		case fi.IsDir():
			if err := e.tree(ctx, src, at, items); err != nil {
				return err
			}
		case fi.Mode()&fs.ModeSymlink != 0:
			l, err := linkInside(e.Root, src)
			if err != nil {
				return err
			}
			items[at(rel)] = item{link: l}
		default:
			if rel == "" && into {
				rel = filepath.Base(src)
			}
			if at(rel) == "" {
				return fmt.Errorf("%s names no file", e.To)
			}
			items[at(rel)] = item{path: src, served: e.Served}
		}
	}
	return nil
}

func (e Entry) tree(ctx context.Context, src string, at func(string) string, items map[string]item) error {
	real := osfile.FollowDir(src)
	return filepath.WalkDir(real, func(f string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		r, _ := filepath.Rel(real, f)
		rel := filepath.ToSlash(r)
		if rel == "." {
			return nil // the directory itself is the base's, or made by who unpacks the image
		}
		if e.Skip != nil && e.Skip(rel, de.IsDir()) {
			if de.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		n := at(rel)
		switch t := de.Type(); {
		case t&(fs.ModeSymlink|fs.ModeIrregular) != 0: // a link, or on Windows a junction
			l, err := linkInside(real, f)
			if err != nil {
				return err
			}
			items[n] = item{link: l}
			if de.IsDir() {
				return filepath.SkipDir
			}
		case de.IsDir():
			if _, ok := items[n]; !ok {
				items[n] = item{dir: true}
			}
		case t.IsRegular():
			items[n] = item{path: f, served: e.Served}
		}
		return nil
	})
}

// linkInside is the target of the link f relative to its directory, refused when it leads out of root.
func linkInside(root, f string) (string, error) {
	fi, err := os.Lstat(f)
	if err != nil {
		return "", err
	}
	t, _, ok, err := osfile.ReadTreeLink(f, fi.Mode())
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%s is neither a file, a directory nor a link", f)
	}
	abs := t
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(filepath.Dir(f), abs)
	}
	r, err := filepath.Rel(root, abs)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s is a link to %s, outside what goes in the image", f, t)
	}
	rel, err := filepath.Rel(filepath.Dir(f), abs)
	return filepath.ToSlash(rel), err
}

func write(tw *tar.Writer, name string, it item) error {
	h := &tar.Header{Name: name, ModTime: fixedTime, Mode: 0o644, Typeflag: tar.TypeReg}
	switch {
	case it.dir:
		h.Name, h.Mode, h.Typeflag = name+"/", 0o755, tar.TypeDir
		return tw.WriteHeader(h)
	case it.link != "":
		h.Mode, h.Typeflag, h.Linkname = 0o777, tar.TypeSymlink, it.link
		return tw.WriteHeader(h)
	case it.path == "":
		h.Size = int64(len(it.text))
		if it.served {
			h.ModTime = timeOf(sha256.Sum256(it.text))
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		_, err := tw.Write(it.text)
		return err
	}
	f, err := osfile.Open(it.path)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	h.Size = fi.Size()
	if it.served {
		d := sha256.New()
		if _, err := io.Copy(d, f); err != nil {
			return err
		}
		h.ModTime = timeOf([32]byte(d.Sum(nil)))
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
	}
	r := bufio.NewReaderSize(f, 64<<10)
	if head, err := r.Peek(4); (err == nil || errors.Is(err, io.EOF)) && runs(head) {
		h.Mode = 0o755
	}
	if err := tw.WriteHeader(h); err != nil {
		return err
	}
	n, err := io.Copy(tw, io.LimitReader(r, h.Size))
	if err == nil && n != h.Size {
		err = errors.New("it became shorter while it was read")
	}
	if err != nil {
		return fmt.Errorf("%s: %w", it.path, err)
	}
	return nil
}

// runs says whether a file that starts so is a program: an ELF file (a program or library), or a
// script.
func runs(head []byte) bool {
	return bytes.HasPrefix(head, []byte("\x7fELF")) || bytes.HasPrefix(head, []byte("#!"))
}

// timeOf is a time between 1980 and 2010 that content of this digest has.
func timeOf(d [32]byte) time.Time {
	const from, span = 315532800, 30 * 365 * 24 * 3600
	return time.Unix(from+int64(binary.BigEndian.Uint64(d[:8])%span), 0).UTC()
}

// open is the layer's archive in dir.
func open(dir string) func() (io.ReadCloser, error) {
	return func() (io.ReadCloser, error) { return osfile.Open(filepath.Join(dir, layerFile)) }
}
