package action

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/cas"
)

// LocalBackend is the action cache on this machine's disk: records under keys/ beside the CAS
// that holds their blobs, with optional further stores a blob may also be found in (an artifact
// store that blobs are promoted to). Beyond the Backend interface it answers what only a local
// store can: where a blob is on disk, and discard, the one way a record leaves.
type LocalBackend struct {
	root     string
	keysDir  string
	tasksDir string
	store    *cas.Store
	extra    []*cas.Store
}

const variantSep = "~"

// NewLocalBackend opens the records under root (created owner-only) beside store. Blobs are
// looked up in store first, then in each of extra.
func NewLocalBackend(root string, store *cas.Store, extra ...*cas.Store) (*LocalBackend, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	l := &LocalBackend{
		root:     abs,
		keysDir:  filepath.Join(abs, "keys"),
		tasksDir: filepath.Join(abs, "tasks"),
		store:    store,
		extra:    extra,
	}
	for _, d := range []string{abs, l.keysDir, l.tasksDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// Name implements Backend.
func (l *LocalBackend) Name() string { return "local" }

// Root is the records' root directory.
func (l *LocalBackend) Root() string { return l.root }

// Store is the CAS the cache writes blobs to.
func (l *LocalBackend) Store() *cas.Store { return l.store }

// RecordPath is where key's latest record lives, present or not.
func (l *LocalBackend) RecordPath(k Key) string {
	h := k.String()
	return filepath.Join(l.keysDir, h[:2], h)
}

// VariantPath is where the record of key made by exactly toolchains is kept beside the latest:
// keys/<aa>/<key>~<first 16 hex of sha256(toolchains)>.
func (l *LocalBackend) VariantPath(k Key, toolchains []Toolchain) string {
	return l.RecordPath(k) + variantSep + toolchainsTag(toolchains)
}

func toolchainsTag(ts []Toolchain) string {
	s := slices.Clone(ts)
	sortToolchains(s)
	h := sha256.New()
	for _, t := range s {
		h.Write([]byte(t.String()))
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// variants lists the variant files of key, in name order.
func (l *LocalBackend) variants(k Key) []string {
	dir := filepath.Dir(l.RecordPath(k))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	prefix := k.String() + variantSep
	var out []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

// TaskPath is where task's pointer lives.
func (l *LocalBackend) TaskPath(task string) string {
	return filepath.Join(l.tasksDir, escapeTask(task))
}

// escapeTask makes a task id one portable file name: every byte outside [A-Za-z0-9._@-] is
// %XX, so ':' (refused on Windows) and '/' cannot reach the filesystem.
func escapeTask(task string) string {
	var sb strings.Builder
	for i := 0; i < len(task); i++ {
		c := task[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '.' && i > 0 || c == '_' || c == '@' || c == '-' {
			sb.WriteByte(c)
		} else {
			fmt.Fprintf(&sb, "%%%02X", c)
		}
	}
	return sb.String()
}

// readFile reads a record or pointer. Absent is (nil, nil): another process's prune may unlink
// it between any check and the read, and a vanished entry is a miss. On Windows a read refused
// because a writer is replacing the name is a miss too.
func readFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || runtime.GOOS == "windows" && errors.Is(err, fs.ErrPermission) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxRecordBytes+1))
	if err != nil {
		return nil, err
	}
	return data, nil
}

// blobInfo finds blob d in the cache's store, else an extra store.
func (l *LocalBackend) blobInfo(d cas.Digest) (*cas.Store, cas.Info, bool) {
	if info, err := l.store.Stat(d); err == nil {
		return l.store, info, true
	}
	for _, s := range l.extra {
		if info, err := s.Stat(d); err == nil {
			return s, info, true
		}
	}
	return nil, cas.Info{}, false
}

// BlobPath is where blob d is on disk: the cache store's path when it holds it, else the first
// extra store's that does, else the cache store's.
func (l *LocalBackend) BlobPath(d cas.Digest) string {
	if s, _, ok := l.blobInfo(d); ok {
		return s.Path(d)
	}
	return l.store.Path(d)
}

func (l *LocalBackend) missing(r *Record) []cas.Digest {
	var out []cas.Digest
	for d := range r.Blobs() {
		if _, _, ok := l.blobInfo(d); !ok {
			out = append(out, d)
		}
	}
	slices.SortFunc(out, func(a, b cas.Digest) int { return strings.Compare(a.String(), b.String()) })
	return out
}

// Records implements Backend: the keys whose record parses and whose every blob is on this disk.
func (l *LocalBackend) Records(_ context.Context, lookup Lookup) (map[Key][]byte, error) {
	out := map[Key][]byte{}
	for _, k := range lookup.Keys {
		data, err := readFile(l.RecordPath(k))
		if err != nil {
			return out, err
		}
		if data == nil {
			continue
		}
		r, err := Parse(data, k)
		if err != nil || len(l.missing(r)) > 0 {
			continue
		}
		out[k] = data
	}
	return out, nil
}

// Missing implements Backend.
func (l *LocalBackend) Missing(_ context.Context, blobs map[cas.Digest]int64) ([]cas.Digest, error) {
	var out []cas.Digest
	for d, size := range blobs {
		_, info, ok := l.blobInfo(d)
		if !ok || size >= 0 && info.Size != size {
			out = append(out, d)
		}
	}
	return out, nil
}

// Fetch implements Backend, handing each blob's verified bytes to sink.
func (l *LocalBackend) Fetch(_ context.Context, blobs map[cas.Digest]int64, sink BlobSink) error {
	for d := range blobs {
		s, _, ok := l.blobInfo(d)
		if !ok {
			return fmt.Errorf("%w: %s", cas.ErrNotFound, d)
		}
		r, err := s.OpenVerified(d)
		if err != nil {
			return err
		}
		err = sink(d, r)
		r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// PutBlobs implements Backend. Copies, never links; the digest is trusted.
func (l *LocalBackend) PutBlobs(_ context.Context, blobs map[cas.Digest]string) error {
	for d, path := range blobs {
		if _, err := l.store.PutFileTrusted(path, d); err != nil {
			return err
		}
	}
	return nil
}

// PutRecord implements Backend: an atomic replace, so a concurrent reader never sees a partial
// record.
func (l *LocalBackend) PutRecord(_ context.Context, k Key, text []byte) error {
	return l.writeAt(l.RecordPath(k), text)
}

func (l *LocalBackend) writeAt(path string, text []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return cas.WriteFileAtomic(path, text, 0o600)
}

// Writable implements Backend.
func (l *LocalBackend) Writable() bool { return true }

// discard takes one record file off this disk: one this machine refused to trust or found torn.
func (l *LocalBackend) discard(path string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) && runtime.GOOS == "windows" {
		os.Chmod(path, 0o600)
		os.Remove(path)
	}
}
