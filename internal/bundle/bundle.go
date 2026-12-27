// Package bundle keeps many small files as few blobs. A run of files in path order, their bytes one
// after another, is one blob, a bundle; the index says which files each bundle holds. A small file
// costs a store a file made, named and later found again, which on NTFS is most of what storing it
// takes, and more where a scanner reads every new file (e2e/BENCH.md, "What a first web install
// costs"). It knows nothing of who the files belong to.
//
// Each file is read once: its bytes are hashed for its own digest and go into the bundle, whose own
// digest names the blob, so what is stored is what was hashed whatever the tree does meanwhile.
//
// Where a bundle ends is decided by the names and sizes of its files alone (Cut), mostly by a
// name's own hash: files added to or taken from one place of a tree move the ends near them and no
// others, so two trees share the bundles of what they have in common.
//
// The index is text, a line per bundle followed by a line per file of it, in the tree's order:
//
//	<files> <bytes>
//	<bytes> <x or -> <path>       x: executable; the path is relative to the tree's root
//
// A file of Alone and over is a bundle of its own, so its blob is its bytes: it is cloned where the
// file system can.
package bundle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/phases"
)

const (
	Min      = 128 << 10 // a bundle may end from here on
	Max      = 1 << 20   // and does before it would pass this
	MaxFiles = 1024
	Alone    = 256 << 10 // a file of this size and over is a bundle of its own
	// lanes is how many bundles are read, written or laid down at once; each holds at most one
	// bundle's bytes. Eight save a tree 0.2 s sooner on a quiet NTFS, lay it down no sooner, hold
	// half as much again, and queue behind a scanner that reads what is written.
	lanes = 4
)

// File is one regular file of a tree.
type File struct {
	Rel  string // "/"-separated, relative to the tree's root
	Size int64
	Exec bool
}

// Cut is the bundles of files (sorted by path): the end index of each. A bundle ends before
// it would pass Max or MaxFiles, and, once it holds Min, before a file whose name's
// hash says so (one in 128).
func Cut(files []File) []int {
	var ends []int
	var size int64
	start := 0
	end := func(i int) {
		if i > start {
			ends = append(ends, i)
		}
		start, size = i, 0
	}
	for i, f := range files {
		if f.Size >= Alone {
			end(i)
			end(i + 1)
			continue
		}
		if size+f.Size > Max || i-start >= MaxFiles || (size >= Min && endsBundle(f.Rel)) {
			end(i)
		}
		size += f.Size
	}
	end(len(files))
	return ends
}

func endsBundle(rel string) bool {
	h := fnv.New64a()
	_, _ = io.WriteString(h, rel)
	return h.Sum64()*0x9e3779b97f4a7c15>>57 == 0
}

// Saved is a tree as the cache holds it: its bundles in order and their index.
type Saved struct {
	Blobs []cas.Digest
	Index []byte
}

// ErrNotKept marks the cache's failure to take a file (a full disk): the tree is whole all the same.
var ErrNotKept = errors.New("not kept")

func notKept(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrNotKept, err)
}

var bundleBufs = sync.Pool{New: func() any { return new([]byte) }}

// Read reads the files (sorted by path) at root once and returns their digests; with c it also puts
// them there in bundles. A file that changes meanwhile is kept, and digested, as it was read.
func Read(ctx context.Context, root string, files []File, c *action.Cache) ([]string, Saved, error) {
	ends := Cut(files)
	sums := make([]string, len(files))
	blobs := make([]cas.Digest, len(ends))
	err := inLanes(ctx, len(ends), func(i int) error {
		start := 0
		if i > 0 {
			start = ends[i-1]
		}
		d, err := readOne(root, files[start:ends[i]], sums[start:ends[i]], c)
		blobs[i] = d
		return err
	})
	if err != nil || c == nil {
		return sums, Saved{}, err
	}
	return sums, Saved{Blobs: blobs, Index: Index(files, ends)}, nil
}

func readOne(root string, files []File, sums []string, c *action.Cache) (cas.Digest, error) {
	if len(files) == 1 && files[0].Size >= Alone {
		return readAlone(filepath.Join(root, filepath.FromSlash(files[0].Rel)), &files[0], sums, c)
	}
	bp := bundleBufs.Get().(*[]byte)
	defer bundleBufs.Put(bp)
	var size int64
	for _, f := range files {
		size += f.Size
	}
	buf := slices.Grow((*bp)[:0], int(size)+1) // the +1 lets the last read find the end
	defer func() { *bp = buf }()
	for i := range files {
		f := &files[i]
		from := len(buf)
		var err error
		t := phases.Clock()
		if buf, err = appendFile(buf, filepath.Join(root, filepath.FromSlash(f.Rel)), f); err != nil {
			return cas.Digest{}, err
		}
		phases.Kept.Read.Since(t)
		t = phases.Clock()
		sum := sha256.Sum256(buf[from:])
		phases.Kept.Hash.Since(t)
		f.Size, sums[i] = int64(len(buf)-from), cas.Digest(sum).String()
	}
	if c == nil {
		return cas.Digest{}, nil
	}
	defer phases.Kept.Write.Since(phases.Clock())
	d, err := c.PutBytes(buf)
	return d, notKept(err)
}

// readAlone is readOne for the one large file at p, which is hashed as a stream and copied, or
// cloned, only when the cache lacks it.
func readAlone(p string, f *File, sums []string, c *action.Cache) (cas.Digest, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return cas.Digest{}, err
	}
	d, n, err := cas.SumFile(p)
	if err != nil {
		return cas.Digest{}, err
	}
	f.Size, f.Exec, sums[0] = n, executable(fi.Mode()), d.String()
	if c == nil {
		return d, nil
	}
	defer phases.Kept.Write.Since(phases.Clock())
	return d, notKept(c.PutFile(p, d, n))
}

func executable(m os.FileMode) bool { return runtime.GOOS != "windows" && m.Perm()&0o111 != 0 }

// appendFile appends the bytes of the file at p to buf and notes whether it is executable.
func appendFile(buf []byte, p string, f *File) ([]byte, error) {
	in, err := os.Open(p)
	if err != nil {
		return buf, err
	}
	defer in.Close()
	if runtime.GOOS != "windows" {
		fi, err := in.Stat()
		if err != nil {
			return buf, err
		}
		f.Exec = executable(fi.Mode())
	}
	buf = slices.Grow(buf, int(f.Size)+1)
	for {
		if len(buf) == cap(buf) {
			buf = slices.Grow(buf, 4096)
		}
		n, err := in.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if err == io.EOF {
			return buf, nil
		}
		if err != nil {
			return buf, err
		}
	}
}

func Index(files []File, ends []int) []byte {
	var b bytes.Buffer
	start := 0
	for _, end := range ends {
		var size int64
		for _, f := range files[start:end] {
			size += f.Size
		}
		fmt.Fprintf(&b, "%d %d\n", end-start, size)
		for _, f := range files[start:end] {
			mode := "-"
			if f.Exec {
				mode = "x"
			}
			b.WriteString(strconv.FormatInt(f.Size, 10) + " " + mode + " " + f.Rel + "\n")
		}
		start = end
	}
	return b.Bytes()
}

// Bundle is a bundle as an index says it is.
type Bundle struct {
	Files []File
	Size  int64
}

var ErrBadIndex = errors.New("bad index")

// Parse reads an index as untrusted input (a record may come from another machine): every
// path a plain relative one, no two of them one path on a case-insensitive file system, the sizes
// and counts agreeing.
func Parse(b []byte) ([]Bundle, error) {
	var out []Bundle
	var names []string
	lines := strings.Split(string(b), "\n")
	if lines[len(lines)-1] != "" {
		return nil, fmt.Errorf("%w: cut short", ErrBadIndex)
	}
	lines = lines[:len(lines)-1]
	number := func(s string) (int64, bool) {
		n, err := strconv.ParseInt(s, 10, 64)
		return n, err == nil && n >= 0 && n < 1<<50
	}
	for len(lines) > 0 {
		count, size, _ := strings.Cut(lines[0], " ")
		n, ok1 := number(count)
		total, ok2 := number(size)
		if !ok1 || !ok2 || n == 0 || n > int64(len(lines)-1) {
			return nil, fmt.Errorf("%w: bundle line %q", ErrBadIndex, lines[0])
		}
		bundle := Bundle{Size: total, Files: make([]File, 0, n)}
		var sum int64
		for _, line := range lines[1 : 1+n] {
			size, rest, _ := strings.Cut(line, " ")
			mode, rel, _ := strings.Cut(rest, " ")
			n, ok := number(size)
			if !ok || (mode != "x" && mode != "-") || !action.IsSafeRelative(rel) {
				return nil, fmt.Errorf("%w: file line %q", ErrBadIndex, line)
			}
			sum += n
			bundle.Files = append(bundle.Files, File{Rel: rel, Size: n, Exec: mode == "x"})
			names = append(names, rel)
		}
		if sum != total || (n > 1 && total > Max) {
			return nil, fmt.Errorf("%w: a bundle of %d bytes holds files of %d", ErrBadIndex, total, sum)
		}
		out = append(out, bundle)
		lines = lines[1+n:]
	}
	if a, b := action.FoldCollision(names); a != "" || b != "" {
		return nil, fmt.Errorf("%w: %s and %s are one path on a case-insensitive file system", ErrBadIndex, a, b)
	}
	return out, nil
}

func layOne(c *action.Cache, d cas.Digest, b Bundle, root string, at func(string) string) error {
	place := func(f File) string { return at(filepath.Join(root, filepath.FromSlash(f.Rel))) }
	if len(b.Files) == 1 {
		return c.LayNew(d, place(b.Files[0]), b.Files[0].Exec)
	}
	data, err := c.ReadBlob(d)
	if err != nil {
		return err
	}
	if int64(len(data)) != b.Size {
		return fmt.Errorf("%w: bundle %s is %d bytes, not %d", ErrBadIndex, d, len(data), b.Size)
	}
	for _, f := range b.Files {
		if err := cas.WriteNew(place(f), data[:f.Size], f.Exec); err != nil {
			return err
		}
		data = data[f.Size:]
	}
	return nil
}

// Lay lays the files of bundles, whose blobs are given in the same order, down at root, where none of
// them is: each directory made once, each file created in its place, a copy or a clone and never a
// hard link (the tree's owner writes in it). A bundle's bytes are checked before a file of it is
// written. at says where a file goes; laid is told how many files each bundle put there. On an error
// some of the tree is there.
func Lay(ctx context.Context, c *action.Cache, blobs []cas.Digest, bundles []Bundle, root string, at func(p string) string, laid func(files int)) error {
	dirs := map[string]bool{}
	for _, b := range bundles {
		for _, f := range b.Files {
			dirs[filepath.Dir(filepath.Join(root, filepath.FromSlash(f.Rel)))] = true
		}
	}
	for _, d := range slices.Sorted(maps.Keys(dirs)) {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return inLanes(ctx, len(bundles), func(i int) error {
		if err := layOne(c, blobs[i], bundles[i], root, at); err != nil {
			return err
		}
		laid(len(bundles[i].Files))
		return nil
	})
}

// inLanes runs fn(0..n-1), up to lanes at a time (no more than there are processors), and
// returns the first error once every call that started has ended.
func inLanes(ctx context.Context, n int, fn func(i int) error) error {
	var (
		next atomic.Int64
		stop atomic.Bool
		once sync.Once
		err  error
		wg   sync.WaitGroup
	)
	for range min(n, lanes, runtime.GOMAXPROCS(0)) {
		wg.Go(func() {
			for {
				i := int(next.Add(1) - 1)
				if i >= n || stop.Load() {
					return
				}
				e := ctx.Err()
				if e == nil {
					e = fn(i)
				}
				if e != nil {
					once.Do(func() { err = e })
					stop.Store(true)
					return
				}
			}
		})
	}
	wg.Wait()
	return err
}
