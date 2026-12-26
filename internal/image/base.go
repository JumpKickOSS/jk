package image

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"

	"jumpkick.build/jk/internal/cas"
)

// Bases keeps base images: their manifests, configurations and layers in the content store, and by
// name which digest each was last (refs under Dir). A base named by a tag is asked for on every
// Resolve online; one named by a digest, or one held offline, needs no network.
type Bases struct {
	Dir     string // <home>/cache/images
	Store   *cas.Store
	Client  *Client
	Offline bool
}

// Base is an image to build on, for one platform.
type Base struct {
	// Ref is how the project names it; Digest what that is now (an index's where there is one).
	Ref    string `json:"ref"`
	Digest string `json:"digest"`
	// Platform is "os/arch".
	Platform string          `json:"platform"`
	Manifest json.RawMessage `json:"manifest"`
	Config   json.RawMessage `json:"config"`
}

// held is a refs entry: one base of one platform.
type held struct {
	Base Base     `json:"base"`
	Blob []string `json:"blobs"` // the layers in the store
}

// Window is how long a base nobody builds on is kept.
const Window = 30 * 24 * time.Hour

func (b *Bases) refPath(ref, platform string) string {
	h := sha256.Sum256([]byte(ref + "\x00" + platform))
	return filepath.Join(b.Dir, "refs", hex.EncodeToString(h[:])+".json")
}

func (b *Bases) held(ref, platform string) (held, bool) {
	f := b.refPath(ref, platform)
	raw, err := cas.ReadFile(f)
	if err != nil {
		return held{}, false
	}
	var h held
	if json.Unmarshal(raw, &h) != nil || h.Base.Ref != ref || h.Base.Platform != platform {
		return held{}, false
	}
	now := time.Now()
	_ = os.Chtimes(f, now, now) // used: it stays another Window
	return h, true
}

func (b *Bases) keep(h held) error {
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	f := b.refPath(h.Base.Ref, h.Base.Platform)
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		return err
	}
	return cas.WriteFileAtomic(f, raw, 0o644)
}

// Resolve is ref for a platform, as its registry has it now, or, for a digest or offline, as held.
func (b *Bases) Resolve(ctx context.Context, ref, platform string) (Base, error) {
	r, err := name.ParseReference(ref)
	if err != nil {
		return Base{}, fmt.Errorf("base %q is not an image's name", ref)
	}
	h, ok := b.held(ref, platform)
	if _, pinned := r.(name.Digest); ok && (pinned || b.Offline) {
		return h.Base, nil
	}
	if b.Offline {
		return Base{}, fmt.Errorf("the base image %s (%s) is not held and this run is offline: run once online, or name a base jk has", ref, platform)
	}
	why := func(err error) error { return fmt.Errorf("the base image %s: %w", ref, err) }
	if ok {
		d, err := b.Client.Digest(ctx, r)
		if err != nil {
			return Base{}, fmt.Errorf("the base image %s: %w (it is held: --offline builds on it as it was)", ref, err)
		}
		if d.String() == h.Base.Digest {
			return h.Base, nil
		}
	}
	raw, digest, err := b.Client.Manifest(ctx, r)
	if err != nil {
		return Base{}, why(err)
	}
	mt := mediaType(raw)
	if mt.IsIndex() {
		var idx v1.IndexManifest
		if err := json.Unmarshal(raw, &idx); err != nil {
			return Base{}, why(errors.New("its index is not one"))
		}
		d, err := forPlatform(idx, platform)
		if err != nil {
			return Base{}, why(err)
		}
		if raw, _, err = b.Client.Manifest(ctx, r.Context().Digest(d.String())); err != nil {
			return Base{}, why(err)
		}
		mt = mediaType(raw)
	}
	if !mt.IsImage() {
		return Base{}, why(fmt.Errorf("it is a %s, not an image", mt))
	}
	var m v1.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Base{}, why(errors.New("its manifest is not one"))
	}
	cfg, err := b.fetch(ctx, r.Context(), m.Config)
	if err != nil {
		return Base{}, why(err)
	}
	var c v1.ConfigFile
	if err := json.Unmarshal(cfg, &c); err != nil {
		return Base{}, why(errors.New("its configuration is not one"))
	}
	if got := c.OS + "/" + c.Architecture; got != platform {
		return Base{}, why(fmt.Errorf("it is for %s, and the image is for %s: name another base, or set [image] platforms", got, platform))
	}
	if len(c.RootFS.DiffIDs) != len(m.Layers) {
		return Base{}, why(errors.New("its configuration and manifest name different layers"))
	}
	h = held{Base: Base{Ref: ref, Digest: digest.String(), Platform: platform, Manifest: raw, Config: cfg}}
	for _, l := range m.Layers {
		h.Blob = append(h.Blob, l.Digest.Hex)
	}
	return h.Base, b.keep(h)
}

func mediaType(raw []byte) types.MediaType {
	var m struct {
		MediaType types.MediaType `json:"mediaType"`
		Manifests json.RawMessage `json:"manifests"`
		Layers    json.RawMessage `json:"layers"`
	}
	_ = json.Unmarshal(raw, &m)
	switch {
	case m.MediaType != "":
		return m.MediaType
	case m.Manifests != nil:
		return types.OCIImageIndex
	case m.Layers != nil:
		return types.OCIManifestSchema1
	}
	return "file of an unknown kind"
}

func forPlatform(idx v1.IndexManifest, platform string) (v1.Hash, error) {
	var have []string
	for _, m := range idx.Manifests {
		if m.Platform == nil || m.Platform.OS == "unknown" {
			continue
		}
		p := m.Platform.OS + "/" + m.Platform.Architecture
		if p == platform {
			return m.Digest, nil
		}
		have = append(have, p)
	}
	return v1.Hash{}, fmt.Errorf("it is not for %s (it has %v)", platform, have)
}

// fetch reads a small blob whole, checked.
func (b *Bases) fetch(ctx context.Context, repo name.Repository, d v1.Descriptor) ([]byte, error) {
	rc, err := b.Client.Blob(ctx, repo, d.Digest)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, maxManifest+1))
	if err != nil {
		return nil, bare(err)
	}
	if sum(raw) != d.Digest {
		return nil, fmt.Errorf("%s: the registry answered other content", d.Digest)
	}
	return raw, nil
}

// Layer opens a layer of a base, fetching it into the store when it is not there.
func (b *Bases) Layer(ctx context.Context, base Base, h v1.Hash) (io.ReadCloser, error) {
	d, err := cas.ParseDigest(h.Hex)
	if err != nil || h.Algorithm != "sha256" {
		return nil, fmt.Errorf("the base image %s: layer %s is not named by a SHA-256", base.Ref, h)
	}
	if f, err := b.Store.Open(d); err == nil {
		return f, nil
	}
	if b.Offline {
		return nil, fmt.Errorf("the base image %s: its layer %s is not held and this run is offline: run once online", base.Ref, h)
	}
	r, err := name.ParseReference(base.Ref)
	if err != nil {
		return nil, err
	}
	var last error
	for try := 0; try < tries; try++ {
		if try > 0 {
			if err := b.Client.wait(ctx, time.Duration(1<<try)*500*time.Millisecond); err != nil {
				return nil, err
			}
		}
		rc, err := b.Client.Blob(ctx, r.Context(), h)
		if err != nil {
			return nil, fmt.Errorf("the base image %s: %w", base.Ref, err) // tried again already
		}
		_, err = b.Store.PutVerified(rc, d)
		_ = rc.Close()
		if err == nil {
			f, err := b.Store.Open(d)
			return f, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		last = fmt.Errorf("the base image %s: layer %s: %w", base.Ref, h, bare(err))
	}
	return nil, last
}

// Held is one base jk keeps, for the cache's housekeeping.
type Held struct {
	Path  string
	Used  time.Time
	Blobs []cas.Digest
}

// List is every held base; it changes nothing.
func List(dir string) ([]Held, error) {
	es, err := os.ReadDir(filepath.Join(dir, "refs"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Held
	for _, e := range es {
		f := filepath.Join(dir, "refs", e.Name())
		fi, err := e.Info()
		if err != nil || !fi.Mode().IsRegular() || cas.IsStagingName(e.Name()) {
			continue
		}
		raw, err := cas.ReadFile(f)
		var h held
		if err != nil || json.Unmarshal(raw, &h) != nil {
			continue
		}
		it := Held{Path: f, Used: fi.ModTime()}
		for _, b := range h.Blob {
			if d, err := cas.ParseDigest(b); err == nil {
				it.Blobs = append(it.Blobs, d)
			}
		}
		out = append(out, it)
	}
	return out, nil
}

func sum(b []byte) v1.Hash {
	h := sha256.Sum256(b)
	return v1.Hash{Algorithm: "sha256", Hex: hex.EncodeToString(h[:])}
}

func bytesBody(b []byte) func() (io.ReadCloser, int64, error) {
	return func() (io.ReadCloser, int64, error) { return io.NopCloser(bytes.NewReader(b)), int64(len(b)), nil }
}
