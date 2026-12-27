package cas

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/phases"
)

const (
	// MinAgeForSweep is how long a freshly written or refreshed blob is protected from every
	// sweep and prune, whether or not anything references it yet. It closes the window between
	// one writer putting a blob and another writing the record that names it.
	MinAgeForSweep = time.Hour

	// ReuseRefresh is how old a blob's mtime may grow before a put or a reuse that finds it
	// refreshes it: half of MinAgeForSweep, so a blob reused since a prune scanned looks younger
	// than the grace and survives the key it was first stored under. One stat per hit, at most
	// one write per blob per window.
	ReuseRefresh = MinAgeForSweep / 2

	// CloneMinBytes is the size below which a clone saves too little to be worth the second
	// read that verifies it: smaller blobs are copied and hashed in one pass.
	CloneMinBytes = 1 << 20

	// stagingPrefix starts the name of every file a writer stages. It is the one shape the
	// sweeps recognise as a writer's temp, never as a blob.
	stagingPrefix = ".put-"

	shaDir = "sha256"
)

var (
	// ErrNotFound is returned for a blob the store does not hold. It wraps fs.ErrNotExist.
	ErrNotFound = fmt.Errorf("cas: blob not found: %w", fs.ErrNotExist)

	// ErrCorrupt is returned when a stored blob's bytes do not hash to its name.
	ErrCorrupt = errors.New("cas: blob corrupt")
)

// MismatchError refuses bytes sent under a digest they do not hash to. Nothing is stored.
type MismatchError struct {
	Want, Got Digest
	Size      int64
}

func (e *MismatchError) Error() string {
	return fmt.Sprintf("cas: blob refused: %d bytes sent as %s hash to %s", e.Size, e.Want, e.Got)
}

// Info describes one stored blob.
type Info struct {
	Digest  Digest
	Size    int64
	ModTime time.Time
}

// Store is a SHA-256 content-addressed blob store rooted at one directory:
// <root>/sha256/<aa>/<bb>/<remaining 60 hex>. It is safe for concurrent use by goroutines and by
// several processes sharing the root: every write is staged under a unique name and renamed into
// place, and a blob, once there, is never rewritten.
type Store struct {
	root    string
	shaRoot string
	now     func() time.Time
	// written counts the bytes of the blobs this Store placed (a blob already there adds none).
	written atomic.Int64
}

// Option configures a Store.
type Option func(*Store)

// WithClock sets the clock that ages blobs for the reuse refresh and the sweep. Tests use it.
func WithClock(now func() time.Time) Option { return func(s *Store) { s.now = now } }

// Open opens the store at root, creating it owner-only (0700 on Unix) if needed and tightening
// an existing root that lets group or others in.
func Open(root string, opts ...Option) (*Store, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	s := &Store{root: abs, shaRoot: filepath.Join(abs, shaDir), now: time.Now}
	for _, o := range opts {
		o(s)
	}
	if err := mkdirOwnerOnly(abs); err != nil {
		return nil, err
	}
	if err := mkdirOwnerOnly(s.shaRoot); err != nil {
		return nil, err
	}
	return s, nil
}

// Written is the bytes of the blobs this Store has placed since it was opened, a blob found
// already stored adding none: what the cache grew by through it, for a retention pass's running
// estimate. Other processes sharing the root count their own.
func (s *Store) Written() int64 { return s.written.Load() }

// Root is the store's absolute root directory.
func (s *Store) Root() string { return s.root }

// Path is where blob d lives, present or not.
func (s *Store) Path(d Digest) string {
	h := d.String()
	return filepath.Join(s.shaRoot, h[0:2], h[2:4], h[4:])
}

// DigestOf is the inverse of Path: the digest a path under this store names, if it fits the
// layout.
func (s *Store) DigestOf(path string) (Digest, bool) {
	rel, err := filepath.Rel(s.shaRoot, path)
	if err != nil {
		return Digest{}, false
	}
	return digestOfRel(rel)
}

func digestOfRel(rel string) (Digest, bool) {
	aa, rest := splitFirst(rel)
	bb, tail := splitFirst(rest)
	if len(aa) != 2 || len(bb) != 2 || len(tail) != 60 || filepath.Base(tail) != tail {
		return Digest{}, false
	}
	d, err := ParseDigest(aa + bb + tail)
	return d, err == nil
}

func splitFirst(p string) (string, string) {
	for i := 0; i < len(p); i++ {
		if os.IsPathSeparator(p[i]) {
			return p[:i], p[i+1:]
		}
	}
	return p, ""
}

// Has reports whether the store holds blob d.
func (s *Store) Has(d Digest) bool {
	fi, err := os.Lstat(s.Path(d))
	return err == nil && fi.Mode().IsRegular()
}

// Stat describes blob d, or returns ErrNotFound.
func (s *Store) Stat(d Digest) (Info, error) {
	fi, err := os.Lstat(s.Path(d))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Info{}, ErrNotFound
		}
		return Info{}, err
	}
	if !fi.Mode().IsRegular() {
		return Info{}, ErrNotFound
	}
	return Info{Digest: d, Size: fi.Size(), ModTime: fi.ModTime()}, nil
}

// Reuse reports whether blob d is stored, refreshing its mtime when it is ReuseRefresh or more
// old, exactly as a put that finds it does. A writer that already knows a blob's digest asks
// this before paying for a copy.
func (s *Store) Reuse(d Digest) (Info, bool) {
	return s.reuse(d, s.Path(d), -1)
}

// ReuseSize is Reuse for a caller that knows the blob's size: a stored blob of another size is
// torn (blobs are not synced, so a power loss may leave a durable name over short bytes) and is
// not reused; it is removed so the next put lays the right bytes down.
func (s *Store) ReuseSize(d Digest, size int64) (Info, bool) {
	return s.reuse(d, s.Path(d), size)
}

// reuse reports whether blob d is stored at target (of size bytes, when size >= 0).
func (s *Store) reuse(d Digest, target string, size int64) (Info, bool) {
	fi, err := os.Lstat(target)
	if err != nil || !fi.Mode().IsRegular() {
		return Info{}, false
	}
	if size >= 0 && fi.Size() != size {
		_ = removeFile(target)
		return Info{}, false
	}
	info := Info{Digest: d, Size: fi.Size(), ModTime: fi.ModTime()}
	now := s.now()
	if now.Sub(fi.ModTime()) >= ReuseRefresh {
		// A ranking hint for the prune, never correctness: a read-only root keeps its mtime.
		if os.Chtimes(target, now, now) == nil {
			info.ModTime = now
		}
	}
	return info, true
}

// Put stores everything r yields under its digest, hashing as the bytes stream through so the
// payload is never resident in memory. Idempotent: a blob already present is kept and the
// staged copy discarded. The caller owns closing r.
func (s *Store) Put(r io.Reader) (Info, error) { return s.stream(r, nil) }

// PutVerified is Put for bytes that another machine sent under want: they are stored only when
// they hash to it. Anything else is discarded and refused with a *MismatchError.
func (s *Store) PutVerified(r io.Reader, want Digest) (Info, error) { return s.stream(r, &want) }

// PutBytes stores b.
func (s *Store) PutBytes(b []byte) (Info, error) {
	d := Sum(b)
	target := s.Path(d)
	if info, ok := s.reuse(d, target, int64(len(b))); ok {
		return info, nil
	}
	t := phases.Clock()
	shard := filepath.Dir(target)
	if err := ensureShard(shard); err != nil {
		return Info{}, err
	}
	f, tmp, err := createStaging(shard, d.String())
	if err != nil {
		return Info{}, err
	}
	_, werr := f.Write(b)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(tmp)
		return Info{}, werr
	}
	phases.Kept.Write.Since(t)
	return s.place(tmp, d, int64(len(b)))
}

func (s *Store) stream(r io.Reader, want *Digest) (Info, error) {
	f, tmp, err := createStaging(s.shaRoot, "stream")
	if err != nil {
		return Info{}, err
	}
	h := sha256.New()
	n, err := copyPooled(io.MultiWriter(f, h), r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return Info{}, err
	}
	var d Digest
	h.Sum(d[:0])
	if want != nil && *want != d {
		os.Remove(tmp)
		return Info{}, &MismatchError{Want: *want, Got: d, Size: n}
	}
	return s.place(tmp, d, n)
}

// PutFile stores a copy of the file at src under the digest of the bytes the copy took: what is
// hashed is what is stored, never the source again, so a source rewritten during the put is stored
// under the hash of what was copied, never under another. Never links: tools rewrite their outputs
// in place and must not reach a blob. A small file is read into memory and put from there, which
// stages it in its blob's own folder; staging every one in a folder they share, from every lane at
// once, was most of a small blob's cost on NTFS, and a file whose blob is there already writes
// nothing. A large one is staged first, since its folder is known only once it is hashed, and is
// cloned where the filesystem can (the clone shares extents with the source until either side is
// written, and is as safe as a copy from an in-place rewrite).
func (s *Store) PutFile(src string) (Info, error) {
	fi, err := os.Stat(src)
	if err != nil {
		return Info{}, err
	}
	if !fi.Mode().IsRegular() {
		return Info{}, fmt.Errorf("cas: %s is not a regular file", src)
	}
	if fi.Size() < CloneMinBytes {
		buf := smallFiles.Get().(*[]byte)
		defer smallFiles.Put(buf)
		*buf = slices.Grow((*buf)[:0], int(fi.Size())+1)
		b, whole, err := readSmall(src, (*buf)[:fi.Size()+1])
		if testHookStaged != nil {
			testHookStaged()
		}
		if err != nil {
			return Info{}, err
		}
		if whole {
			return s.PutBytes(b)
		}
	}
	tmp := stagingName(s.shaRoot, "file")
	var d Digest
	var n int64
	if fi.Size() >= CloneMinBytes && cloneFile(src, tmp) == nil {
		d, n, err = SumFile(tmp)
	} else {
		d, n, err = copyFile(src, tmp, true)
	}
	if testHookStaged != nil {
		testHookStaged()
	}
	if err != nil {
		os.Remove(tmp)
		return Info{}, err
	}
	return s.place(tmp, d, n)
}

var smallFiles = sync.Pool{New: func() any { return new([]byte) }}

// readSmall reads the file at p into buf, which is longer than the file was; whole is false when it is
// not now.
func readSmall(p string, buf []byte) (b []byte, whole bool, err error) {
	defer phases.Kept.Read.Since(phases.Clock())
	f, err := os.Open(p)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	n, err := io.ReadFull(f, buf)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return buf[:n], true, nil
	}
	return nil, false, err
}

// testHookStaged, when set, runs in PutFile between the copy and its hash.
var testHookStaged func()

// PutFileTrusted stores a copy of src under d, which the caller has already computed and which is
// trusted, not checked. Only for a source nothing writes between that hash and this put. Skips
// the copy when d is already stored.
func (s *Store) PutFileTrusted(src string, d Digest) (Info, error) {
	fi, err := os.Stat(src)
	if err != nil {
		return Info{}, err
	}
	target := s.Path(d)
	if info, ok := s.reuse(d, target, fi.Size()); ok {
		return info, nil
	}
	shard := filepath.Dir(target)
	if err := ensureShard(shard); err != nil {
		return Info{}, err
	}
	tmp := stagingName(shard, d.String())
	if fi.Size() < CloneMinBytes || cloneFile(src, tmp) != nil {
		if _, _, err := copyFile(src, tmp, false); err != nil {
			os.Remove(tmp)
			return Info{}, err
		}
	}
	return s.place(tmp, d, fi.Size())
}

// place moves the staged tmp, whose bytes hash to d, to d's path; it drops tmp when the blob is
// already there, which is also how two writers racing to store one blob both succeed. A blob
// there of another size is torn and is replaced.
//
// Blobs are not synced: an fsync costs about 2 ms a file, and a cold build stores thousands. What
// a power loss can leave (a durable name over short bytes) is caught by size wherever a reader
// trusts a blob it does not hash (ReuseSize), and by the hash wherever outputs are restored.
func (s *Store) place(tmp string, d Digest, size int64) (Info, error) {
	target := s.Path(d)
	defer phases.Kept.Write.Since(phases.Clock())
	if info, ok := s.reuse(d, target, size); ok {
		os.Remove(tmp)
		return info, nil
	}
	if err := ensureShard(filepath.Dir(target)); err != nil {
		os.Remove(tmp)
		return Info{}, err
	}
	if err := chmodCreated(tmp, blobMode); err != nil {
		os.Remove(tmp)
		return Info{}, err
	}
	if err := os.Rename(tmp, target); err != nil {
		// Another process may have placed the same blob first (Windows refuses a rename over a
		// file someone holds open): the blob is there, which is all the caller asked for.
		if info, ok := s.reuse(d, target, size); ok {
			os.Remove(tmp)
			return info, nil
		}
		os.Remove(tmp)
		return Info{}, err
	}
	s.written.Add(size)
	return Info{Digest: d, Size: size, ModTime: s.now()}, nil
}

// Open opens blob d for reading. The bytes are not verified; see OpenVerified.
func (s *Store) Open(d Digest) (*os.File, error) {
	f, err := os.Open(s.Path(d))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNotFound
	}
	return f, err
}

// OpenVerified opens blob d for reading through a reader that hashes what it yields and, at the
// end, returns an error wrapping ErrCorrupt in place of io.EOF if the bytes were not d's.
func (s *Store) OpenVerified(d Digest) (io.ReadCloser, error) {
	f, err := s.Open(d)
	if err != nil {
		return nil, err
	}
	return &verifyingReader{f: f, want: d, h: sha256.New()}, nil
}

type verifyingReader struct {
	f    *os.File
	want Digest
	h    interface {
		io.Writer
		Sum([]byte) []byte
	}
	n int64
}

func (v *verifyingReader) Read(p []byte) (int, error) {
	n, err := v.f.Read(p)
	v.h.Write(p[:n])
	v.n += int64(n)
	if err == io.EOF {
		var got Digest
		v.h.Sum(got[:0])
		if got != v.want {
			return n, fmt.Errorf("%w: %s holds %d bytes hashing to %s", ErrCorrupt, v.want, v.n, got)
		}
	}
	return n, err
}

func (v *verifyingReader) Close() error { return v.f.Close() }

// ReadAll returns blob d's bytes, verified.
func (s *Store) ReadAll(d Digest) ([]byte, error) {
	b, err := os.ReadFile(s.Path(d))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if got := Sum(b); got != d {
		return nil, fmt.Errorf("%w: %s hashes to %s", ErrCorrupt, d, got)
	}
	return b, nil
}

// Verify re-hashes blob d. It returns an error wrapping ErrCorrupt when the bytes are not d's,
// and ErrNotFound when the blob is absent. A corrupt blob is left in place; Delete it.
func (s *Store) Verify(d Digest) error {
	got, _, err := SumFile(s.Path(d))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}
	if got != d {
		return fmt.Errorf("%w: %s hashes to %s", ErrCorrupt, d, got)
	}
	return nil
}

// Delete removes blob d. Removing an absent blob is not an error.
func (s *Store) Delete(d Digest) error {
	p := s.Path(d)
	err := removeFile(p)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Walk calls fn for every blob in the store, in no particular order. Staging files and anything
// that does not fit the layout are skipped. A blob that vanishes during the walk is skipped. If
// fn returns an error the walk stops and returns it.
func (s *Store) Walk(fn func(Info) error) error {
	err := filepath.WalkDir(s.shaRoot, func(path string, de fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if de.IsDir() || !de.Type().IsRegular() || isStaging(de.Name()) {
			return nil
		}
		rel, rerr := filepath.Rel(s.shaRoot, path)
		if rerr != nil {
			return nil
		}
		d, ok := digestOfRel(rel)
		if !ok {
			return nil
		}
		fi, ierr := de.Info()
		if ierr != nil {
			return nil // vanished
		}
		return fn(Info{Digest: d, Size: fi.Size(), ModTime: fi.ModTime()})
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// Usage totals the blobs the store holds.
type Usage struct {
	Blobs int64
	Bytes int64
}

// Usage counts the store's blobs and their bytes.
func (s *Store) Usage() (Usage, error) {
	var u Usage
	err := s.Walk(func(i Info) error {
		u.Blobs++
		u.Bytes += i.Size
		return nil
	})
	return u, err
}

// SweepTemps removes staging files older than MinAgeForSweep that a writer killed mid-put left
// behind. It returns how many it removed and their bytes.
func (s *Store) SweepTemps(dryRun bool) (int, int64, error) {
	now := s.now()
	count, bytes := 0, int64(0)
	err := filepath.WalkDir(s.shaRoot, func(path string, de fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if de.IsDir() || !isStaging(de.Name()) {
			return nil
		}
		fi, ierr := de.Info()
		if ierr != nil || now.Sub(fi.ModTime()) < MinAgeForSweep {
			return nil
		}
		if !dryRun {
			if rerr := removeFile(path); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
				return rerr
			}
		}
		count++
		bytes += fi.Size()
		return nil
	})
	return count, bytes, err
}

// SweepStagedIn removes the staging files in dir (not below it) that are older than MinAgeForSweep at
// now, which a WriteFileAtomic killed before its rename left behind: for the owner of a directory
// outside the store.
func SweepStagedIn(dir string, now time.Time) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if !isStaging(e.Name()) {
			continue
		}
		if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) >= MinAgeForSweep {
			_ = removeFile(filepath.Join(dir, e.Name()))
		}
	}
}

// SweepReport is what one Sweep found.
type SweepReport struct {
	Deleted    int
	FreedBytes int64
	Kept       int
	// DeletedDigests lets a same-pass evictor skip blobs the sweep already claimed.
	DeletedDigests map[Digest]struct{}
}

// Sweep deletes every blob live does not claim, except blobs younger than MinAgeForSweep or
// written after the sweep began (a concurrent writer). A victim is stat'ed again just before it
// goes: a put that reused it since the walk refreshed its mtime, and the record it wrote names
// it. dryRun reports without deleting.
func (s *Store) Sweep(live func(Digest) bool, dryRun bool) (SweepReport, error) {
	start := s.now()
	rep := SweepReport{DeletedDigests: map[Digest]struct{}{}}
	var victims []Info
	err := s.Walk(func(i Info) error {
		if live(i.Digest) {
			rep.Kept++
			return nil
		}
		if i.ModTime.After(start) || start.Sub(i.ModTime) < MinAgeForSweep {
			return nil
		}
		victims = append(victims, i)
		return nil
	})
	if err != nil {
		return rep, err
	}
	for _, v := range victims {
		fi, err := os.Lstat(s.Path(v.Digest))
		if err != nil {
			continue // gone already: not ours
		}
		if start.Sub(fi.ModTime()) < MinAgeForSweep {
			continue
		}
		if !dryRun {
			if err := s.Delete(v.Digest); err != nil {
				return rep, err
			}
		}
		rep.Deleted++
		rep.FreedBytes += v.Size
		rep.DeletedDigests[v.Digest] = struct{}{}
	}
	return rep, nil
}

// --- staging ---------------------------------------------------------------------------------

var (
	stagingSeq   atomic.Uint64
	pid          = strconv.Itoa(os.Getpid())
	processNonce = func() string {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "0"
		}
		return strconv.FormatUint(uint64(binary.LittleEndian.Uint32(b[:])), 36)
	}()
)

// stagingName is a name in dir no other writer uses: the pid keeps processes apart, the nonce
// keeps apart processes in different pid namespaces sharing one volume, the sequence keeps apart
// goroutines.
func stagingName(dir, tag string) string {
	return filepath.Join(dir, stagingPrefix+tag+"-"+pid+"-"+processNonce+"-"+
		strconv.FormatUint(stagingSeq.Add(1), 36)+".tmp")
}

// IsStaging reports whether a file name is a writer's staging temp (WriteFileAtomic's, a blob's):
// never a file of its own, only a write in flight.
func IsStaging(name string) bool { return isStaging(name) }

func isStaging(name string) bool {
	return len(name) > len(stagingPrefix) && name[:len(stagingPrefix)] == stagingPrefix
}

func createStaging(dir, tag string) (*os.File, string, error) {
	return createStagingIn(dir, tag, true)
}

// createStagingIn is createStaging; mkdir false leaves a missing dir missing (the error says so).
// The file shares delete (osfile), so its directory can be removed on Windows while it is written.
func createStagingIn(dir, tag string, mkdir bool) (*os.File, string, error) {
	for attempt := 0; ; attempt++ {
		name := stagingName(dir, tag)
		f, err := osfile.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			return f, name, nil
		}
		if mkdir && attempt < 3 && errors.Is(err, fs.ErrNotExist) {
			if merr := mkdirOwnerOnly(dir); merr != nil {
				return nil, "", merr
			}
			continue
		}
		if attempt < 3 && errors.Is(err, fs.ErrExist) {
			continue
		}
		return nil, "", err
	}
}

// ensureShard creates a blob's shard directory. One Mkdir answers the common case; with 65,536
// shards a walk of every ancestor would be paid per blob.
func ensureShard(shard string) error {
	err := os.Mkdir(shard, 0o700)
	if err == nil || errors.Is(err, fs.ErrExist) {
		return nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return os.MkdirAll(shard, 0o700)
	}
	return err
}

// copyFile copies src to dst, which must not exist, created 0600. With hash it hashes the bytes
// it writes in the same pass; without, the copy may use the kernel's own copy path.
func copyFile(src, dst string, hash bool) (Digest, int64, error) {
	t := phases.Clock()
	in, err := os.Open(src)
	phases.Kept.Read.Since(t)
	if err != nil {
		return Digest{}, 0, err
	}
	defer in.Close()
	t = phases.Clock()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	phases.Kept.Write.Since(t)
	if err != nil {
		return Digest{}, 0, err
	}
	var d Digest
	var n int64
	if hash {
		h := sha256.New()
		var dst io.Writer = io.MultiWriter(out, h)
		if phases.On() {
			dst = io.MultiWriter(tracedWriter{out, &phases.Kept.Write}, tracedWriter{h, &phases.Kept.Hash})
			n, err = copyPooled(dst, tracedReader{in})
		} else {
			n, err = copyPooled(dst, in)
		}
		h.Sum(d[:0])
	} else {
		n, err = io.Copy(out, in)
	}
	t = phases.Clock()
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	phases.Kept.Write.Since(t)
	return d, n, err
}

// mkdirOwnerOnly creates dir (and missing parents) 0700, and tightens an existing dir that lets
// group or others in. Parents that already exist are left as they are.
func mkdirOwnerOnly(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return tightenDir(dir)
}
