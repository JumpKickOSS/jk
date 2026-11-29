package graphsvc

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/graph"
)

// blobStore holds fragments in their binary form, by the SHA-256 of those bytes (hex).
type blobStore interface {
	put(b []byte) (string, error)
	get(digest string) ([]byte, error)
	has(digest string) bool
}

// casBlobs keeps blobs in the daemon's content-addressed store, and marks each one it stored
// with an empty file under owned (named like the key index), so Sweep deletes only its own.
type casBlobs struct {
	s     *cas.Store
	owned string
}

func (c casBlobs) put(b []byte) (string, error) {
	info, err := c.s.PutBytes(b)
	if err != nil {
		return "", err
	}
	h := info.Digest.String()
	if c.owned != "" && cas.IsDigest(h) {
		p := filepath.Join(c.owned, h[:2], h[2:])
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err == nil {
			if os.WriteFile(p, nil, 0o600) == nil {
				now := time.Now()
				_ = os.Chtimes(p, now, now) // a marker already there is as young as the put
			}
		}
	}
	return h, nil
}

func (c casBlobs) get(h string) ([]byte, error) {
	d, err := cas.ParseDigest(h)
	if err != nil {
		return nil, err
	}
	return c.s.ReadAll(d)
}

func (c casBlobs) has(h string) bool {
	d, err := cas.ParseDigest(h)
	return err == nil && c.s.Has(d)
}

// dirBlobs keeps blobs as files named by digest under dir (dir/ab/cdef…).
type dirBlobs struct{ dir string }

func (d dirBlobs) path(h string) string { return filepath.Join(d.dir, h[:2], h[2:]) }

func (d dirBlobs) has(h string) bool {
	if !cas.IsDigest(h) {
		return false
	}
	_, err := os.Stat(d.path(h))
	return err == nil
}

func (d dirBlobs) put(b []byte) (string, error) {
	h := cas.Sum(b).String()
	p := d.path(h)
	if _, err := os.Stat(p); err == nil {
		return h, nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return "", err
	}
	return h, cas.WriteFileAtomic(p, b, 0o600)
}

func (d dirBlobs) get(h string) ([]byte, error) {
	if !cas.IsDigest(h) {
		return nil, fmt.Errorf("blob %q: not a digest", h)
	}
	b, err := os.ReadFile(d.path(h))
	if err != nil {
		return nil, err
	}
	if cas.Sum(b).String() != h {
		return nil, fmt.Errorf("blob %s: content does not match", h)
	}
	return b, nil
}

// keyIndex maps a syntactic fragment's cache key to its blob: one small file per key holding
// the blob's digest. Keys are pure (extractor, version, path, content), so entries are shared by
// every workspace and survive restarts.
type keyIndex struct{ dir string }

func (k keyIndex) path(key string) string {
	h := strings.TrimPrefix(key, "sha256:")
	return filepath.Join(k.dir, h[:2], h[2:])
}

func (k keyIndex) get(key string) (string, bool) {
	b, err := os.ReadFile(k.path(key))
	if err != nil {
		return "", false
	}
	h := strings.TrimSpace(string(b))
	return h, cas.IsDigest(h)
}

func (k keyIndex) put(key, blob string) error {
	p := k.path(key)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return cas.WriteFileAtomic(p, []byte(blob), 0o600)
}

// encode stores f's binary form and returns its blob digest.
func encode(b blobStore, f *graph.Fragment) (string, error) {
	data, err := f.MarshalBinary()
	if err != nil {
		return "", err
	}
	return b.put(data)
}

// decode reads the fragment in blob h.
func decode(b blobStore, h string) (*graph.Fragment, error) {
	if h == "" {
		return nil, errors.New("no blob")
	}
	data, err := b.get(h)
	if err != nil {
		return nil, err
	}
	f := &graph.Fragment{}
	if err := f.UnmarshalBinary(data); err != nil {
		return nil, err
	}
	return f, nil
}
