package pack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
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

// The files of a marked tree are kept in bundles: a run of files in path order, their bytes one
// after another, is one blob ("@tree/<output>/<number>"), and the "@index/<output>" blob says which
// files each holds. An installer's tree is tens of thousands of files of a few hundred bytes, and a
// blob each cost a file made, renamed and later found again per file: on NTFS most of the time of a
// first install (e2e/BENCH.md, "What a first web install costs").
//
// Each file is read once: its bytes are hashed for the tree's digest and go into the bundle, whose
// own digest names the blob, so what is stored is what was hashed whatever the tree does meanwhile.
//
// Where a bundle ends is decided by the names and sizes of its files alone (cutBundles), mostly by
// a name's own hash: files added to or taken from one place of a tree move the ends near them
// and no others, so two locks' trees share the bundles of what they have in common.
//
// The index is text, a line per bundle followed by a line per file of it, in the tree's order:
//
//	<files> <bytes>
//	<bytes> <x or -> <path>       x: executable; the path is relative to the output
//
// A file of aloneMin and over is a bundle of its own, so its blob is its bytes: it is cloned where
// the file system can.
const (
	bundleMin   = 512 << 10
	bundleMax   = 4 << 20
	bundleFiles = 1024
	aloneMin    = 512 << 10
	// bundleLanes is how many bundles are read, written or laid down at once; each holds at most
	// one bundle's bytes.
	bundleLanes = 8

	recTree  = "@tree/"
	recIndex = "@index/"
)

// treeFile is one regular file of a marked tree.
type treeFile struct {
	rel  string // "/"-separated, relative to the output
	size int64
	exec bool
}

// cutBundles is the bundles of files (sorted by path): the end index of each. A bundle ends before
// it would pass bundleMax or bundleFiles, and, once it holds bundleMin, before a file whose name's
// hash says so (one in 128).
func cutBundles(files []treeFile) []int {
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
		if f.size >= aloneMin {
			end(i)
			end(i + 1)
			continue
		}
		if size+f.size > bundleMax || i-start >= bundleFiles || (size >= bundleMin && endsBundle(f.rel)) {
			end(i)
		}
		size += f.size
	}
	end(len(files))
	return ends
}

func endsBundle(rel string) bool {
	h := fnv.New64a()
	_, _ = io.WriteString(h, rel)
	return h.Sum64()*0x9e3779b97f4a7c15>>57 == 0
}

// savedTree is a marked tree as the cache holds it: its bundles in order and their index.
type savedTree struct {
	bundles []cas.Digest
	index   []byte
}

// errNotKept marks the cache's failure to take a file (a full disk): the tree is whole all the same.
var errNotKept = errors.New("not kept")

func notKept(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", errNotKept, err)
}

var bundleBufs = sync.Pool{New: func() any { return new([]byte) }}

// readTree reads the files at root once and returns their digests; with c it also puts them there
// in bundles. A file that changes meanwhile is kept, and digested, as it was read.
func readTree(ctx context.Context, root string, files []treeFile, c *action.Cache) ([]string, savedTree, error) {
	ends := cutBundles(files)
	sums := make([]string, len(files))
	blobs := make([]cas.Digest, len(ends))
	err := inLanes(ctx, len(ends), func(i int) error {
		start := 0
		if i > 0 {
			start = ends[i-1]
		}
		d, err := readBundle(root, files[start:ends[i]], sums[start:ends[i]], c)
		blobs[i] = d
		return err
	})
	if err != nil || c == nil {
		return sums, savedTree{}, err
	}
	return sums, savedTree{bundles: blobs, index: indexText(files, ends)}, nil
}

func readBundle(root string, files []treeFile, sums []string, c *action.Cache) (cas.Digest, error) {
	if len(files) == 1 && files[0].size >= aloneMin {
		return readAlone(filepath.Join(root, filepath.FromSlash(files[0].rel)), &files[0], sums, c)
	}
	bp := bundleBufs.Get().(*[]byte)
	defer bundleBufs.Put(bp)
	size := countFiles(files).bytes
	buf := slices.Grow((*bp)[:0], int(size)+1) // the +1 lets the last read find the end
	defer func() { *bp = buf }()
	for i := range files {
		f := &files[i]
		from := len(buf)
		var err error
		t := phases.Clock()
		if buf, err = appendFile(buf, filepath.Join(root, filepath.FromSlash(f.rel)), f); err != nil {
			return cas.Digest{}, err
		}
		phases.Kept.Read.Since(t)
		t = phases.Clock()
		sum := sha256.Sum256(buf[from:])
		phases.Kept.Hash.Since(t)
		f.size, sums[i] = int64(len(buf)-from), cas.Digest(sum).String()
	}
	if c == nil {
		return cas.Digest{}, nil
	}
	defer phases.Kept.Write.Since(phases.Clock())
	d, err := c.PutBytes(buf)
	return d, notKept(err)
}

// readAlone is readBundle for the one large file at p, which is hashed as a stream and copied, or
// cloned, only when the cache lacks it.
func readAlone(p string, f *treeFile, sums []string, c *action.Cache) (cas.Digest, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return cas.Digest{}, err
	}
	d, n, err := cas.SumFile(p)
	if err != nil {
		return cas.Digest{}, err
	}
	f.size, f.exec, sums[0] = n, executable(fi.Mode()), d.String()
	if c == nil {
		return d, nil
	}
	defer phases.Kept.Write.Since(phases.Clock())
	return d, notKept(c.PutFile(p, d, n))
}

func executable(m os.FileMode) bool { return runtime.GOOS != "windows" && m.Perm()&0o111 != 0 }

// appendFile appends the bytes of the file at p to buf and notes whether it is executable.
func appendFile(buf []byte, p string, f *treeFile) ([]byte, error) {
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
		f.exec = executable(fi.Mode())
	}
	buf = slices.Grow(buf, int(f.size)+1)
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

func indexText(files []treeFile, ends []int) []byte {
	var b bytes.Buffer
	start := 0
	for _, end := range ends {
		var size int64
		for _, f := range files[start:end] {
			size += f.size
		}
		fmt.Fprintf(&b, "%d %d\n", end-start, size)
		for _, f := range files[start:end] {
			mode := "-"
			if f.exec {
				mode = "x"
			}
			b.WriteString(strconv.FormatInt(f.size, 10) + " " + mode + " " + f.rel + "\n")
		}
		start = end
	}
	return b.Bytes()
}

// indexedBundle is a bundle as an index says it is.
type indexedBundle struct {
	files []treeFile
	size  int64
}

var errBadIndex = errors.New("bad index")

// parseIndex reads an index as untrusted input (a record may come from another machine): every
// path a plain relative one, no two of them one path on a case-insensitive file system, the sizes
// and counts agreeing.
func parseIndex(b []byte) ([]indexedBundle, error) {
	var out []indexedBundle
	var names []string
	lines := strings.Split(string(b), "\n")
	if lines[len(lines)-1] != "" {
		return nil, fmt.Errorf("%w: cut short", errBadIndex)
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
			return nil, fmt.Errorf("%w: bundle line %q", errBadIndex, lines[0])
		}
		bundle := indexedBundle{size: total, files: make([]treeFile, 0, n)}
		var sum int64
		for _, line := range lines[1 : 1+n] {
			size, rest, _ := strings.Cut(line, " ")
			mode, rel, _ := strings.Cut(rest, " ")
			n, ok := number(size)
			if !ok || (mode != "x" && mode != "-") || !action.IsSafeRelative(rel) {
				return nil, fmt.Errorf("%w: file line %q", errBadIndex, line)
			}
			sum += n
			bundle.files = append(bundle.files, treeFile{rel: rel, size: n, exec: mode == "x"})
			names = append(names, rel)
		}
		if sum != total || (n > 1 && total > bundleMax) {
			return nil, fmt.Errorf("%w: a bundle of %d bytes holds files of %d", errBadIndex, total, sum)
		}
		out = append(out, bundle)
		lines = lines[1+n:]
	}
	if a, b := action.FoldCollision(names); a != "" || b != "" {
		return nil, fmt.Errorf("%w: %s and %s are one path on a case-insensitive file system", errBadIndex, a, b)
	}
	return out, nil
}

// bundleName is the record name of bundle i of output name.
func bundleName(name string, i int) string { return fmt.Sprintf("%s%s/%05d", recTree, name, i) }

// layTree lays the tree r holds of output name down at root, where nothing is: each directory made
// once, each file created in its place, a copy or a clone and never a hard link (its tools write in
// it). A bundle's bytes are checked before a file of it is written. at says where a file goes
// (a marker beside its place); begin is told what the tree holds before any of it is laid down. On an error some of the tree is there.
func layTree(ctx context.Context, c *action.Cache, r *action.Record, name, root string, at func(p string) string, begin func(treeCount)) error {
	out, ok := r.Outputs[recIndex+name]
	if !ok {
		return fmt.Errorf("%w: none", errBadIndex)
	}
	text, err := c.ReadBlob(out.Blob)
	if err != nil {
		return fmt.Errorf("index: %w", err)
	}
	bundles, err := parseIndex(text)
	if err != nil {
		return err
	}
	blobs := make([]cas.Digest, len(bundles))
	dirs := map[string]bool{}
	var n treeCount
	for i, b := range bundles {
		out, ok := r.Outputs[bundleName(name, i)]
		if !ok || !out.IsBlob() {
			return fmt.Errorf("%w: bundle %d is not in the record", errBadIndex, i)
		}
		blobs[i] = out.Blob
		for _, f := range b.files {
			dirs[filepath.Dir(filepath.Join(root, filepath.FromSlash(f.rel)))] = true
		}
		n.add(treeCount{int64(len(b.files)), b.size})
	}
	begin(n)
	for _, d := range sortedKeys(dirs) {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return inLanes(ctx, len(bundles), func(i int) error {
		return layBundle(c, blobs[i], bundles[i], root, at)
	})
}

func layBundle(c *action.Cache, d cas.Digest, b indexedBundle, root string, at func(string) string) error {
	place := func(f treeFile) string { return at(filepath.Join(root, filepath.FromSlash(f.rel))) }
	if len(b.files) == 1 {
		return c.LayNew(d, place(b.files[0]), b.files[0].exec)
	}
	data, err := c.ReadBlob(d)
	if err != nil {
		return err
	}
	if int64(len(data)) != b.size {
		return fmt.Errorf("%w: bundle %s is %d bytes, not %d", errBadIndex, d, len(data), b.size)
	}
	for _, f := range b.files {
		if err := cas.WriteNew(place(f), data[:f.size], f.exec); err != nil {
			return err
		}
		data = data[f.size:]
	}
	return nil
}

// inLanes runs fn(0..n-1), up to bundleLanes at a time (no more than there are processors), and
// returns the first error once every call that started has ended.
func inLanes(ctx context.Context, n int, fn func(i int) error) error {
	var (
		next atomic.Int64
		stop atomic.Bool
		once sync.Once
		err  error
		wg   sync.WaitGroup
	)
	for range min(n, bundleLanes, runtime.GOMAXPROCS(0)) {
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
