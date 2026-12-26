package image

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

// Settings are what an image's configuration says over its base's. An empty field keeps the base's;
// variables and labels are added to it.
type Settings struct {
	Entrypoint []string          `json:"entrypoint,omitempty"`
	WorkingDir string            `json:"workingDir,omitempty"`
	User       string            `json:"user,omitempty"`
	Ports      []int             `json:"ports,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	Labels     map[string]string `json:"labels,omitempty"`
}

// Image is a built image: one manifest a platform, and an index of them where there are several.
type Image struct {
	// Digest names it: its manifest's, or its index's.
	Digest    v1.Hash
	platforms []one
	index     []byte
}

// one is the image of one platform.
type one struct {
	platform         string
	config, manifest []byte
	m                v1.Manifest
	blobs            map[v1.Hash]blob
	base             Base
}

// blob is a layer: where its bytes are, and whether the base brought it.
type blob struct {
	size int64
	base bool
	open func() (io.ReadCloser, error)
}

// Built is a layer in its directory.
type Built struct {
	Layer
	Dir string
}

// Build is the image of layers over bases, one a platform, in their order.
func Build(bases []Base, layers []Built, s Settings) (*Image, error) {
	img := &Image{}
	for _, b := range bases {
		o, err := s.over(b, layers)
		if err != nil {
			return nil, err
		}
		img.platforms = append(img.platforms, o)
	}
	switch len(img.platforms) {
	case 0:
		return nil, errors.New("an image is for at least one platform")
	case 1:
		img.Digest = sum(img.platforms[0].manifest)
		return img, nil
	}
	idx := v1.IndexManifest{SchemaVersion: 2, MediaType: types.OCIImageIndex}
	for _, o := range img.platforms {
		os, arch, _ := strings.Cut(o.platform, "/")
		idx.Manifests = append(idx.Manifests, v1.Descriptor{MediaType: types.OCIManifestSchema1, Size: int64(len(o.manifest)),
			Digest: sum(o.manifest), Platform: &v1.Platform{OS: os, Architecture: arch}})
	}
	raw, err := json.Marshal(idx)
	img.index, img.Digest = raw, sum(raw)
	return img, err
}

func (s Settings) over(b Base, layers []Built) (one, error) {
	o := one{platform: b.Platform, base: b, blobs: map[v1.Hash]blob{}}
	var bm v1.Manifest
	var c v1.ConfigFile
	if err := errors.Join(json.Unmarshal(b.Manifest, &bm), json.Unmarshal(b.Config, &c)); err != nil {
		return o, fmt.Errorf("the base image %s: %w", b.Ref, err)
	}
	o.m = v1.Manifest{SchemaVersion: 2, MediaType: types.OCIManifestSchema1}
	for _, l := range bm.Layers {
		mt, err := layerType(l.MediaType)
		if err != nil {
			return o, fmt.Errorf("the base image %s: %w", b.Ref, err)
		}
		o.m.Layers = append(o.m.Layers, v1.Descriptor{MediaType: mt, Size: l.Size, Digest: l.Digest})
		o.blobs[l.Digest] = blob{size: l.Size, base: true}
	}
	// A base's history that does not fit its layers would name ours wrongly: it is left out.
	n := 0
	for _, h := range c.History {
		if !h.EmptyLayer {
			n++
		}
	}
	if n != len(bm.Layers) {
		c.History = nil
	}
	for _, l := range layers {
		if l.Platform != "" && l.Platform != b.Platform {
			continue
		}
		o.m.Layers = append(o.m.Layers, v1.Descriptor{MediaType: types.OCILayer, Size: l.Size, Digest: l.Digest})
		if _, dup := o.blobs[l.Digest]; !dup {
			o.blobs[l.Digest] = blob{size: l.Size, open: open(l.Dir)}
		}
		c.RootFS.DiffIDs = append(c.RootFS.DiffIDs, l.DiffID)
		if c.History != nil || len(bm.Layers) == 0 {
			c.History = append(c.History, v1.History{Created: v1.Time{Time: epoch}, CreatedBy: "jk image: " + l.Name})
		}
	}
	c.Created, c.Container, c.DockerVersion, c.Author = v1.Time{Time: epoch}, "", "", ""
	c.Config.Hostname, c.Config.Domainname, c.Config.Image = "", "", ""
	s.apply(&c.Config)
	var err error
	if o.config, err = json.Marshal(c); err != nil {
		return o, err
	}
	o.m.Config = v1.Descriptor{MediaType: types.OCIConfigJSON, Size: int64(len(o.config)), Digest: sum(o.config)}
	o.manifest, err = json.Marshal(o.m)
	return o, err
}

var epoch = fixedTime.Add(-1e9)

// layerType is a base layer's media type as OCI spells it: the bytes are the same.
func layerType(t types.MediaType) (types.MediaType, error) {
	switch t {
	case types.DockerLayer, types.OCILayer:
		return types.OCILayer, nil
	case types.OCILayerZStd:
		return t, nil
	case types.DockerUncompressedLayer, types.OCIUncompressedLayer:
		return types.OCIUncompressedLayer, nil
	}
	return "", fmt.Errorf("a layer is a %s, which jk does not carry", t)
}

func (s Settings) apply(c *v1.Config) {
	if len(s.Entrypoint) > 0 {
		c.Entrypoint, c.Cmd = s.Entrypoint, nil
	}
	if s.WorkingDir != "" {
		c.WorkingDir = s.WorkingDir
	}
	if s.User != "" {
		c.User = s.User
	}
	if len(s.Ports) > 0 {
		c.ExposedPorts = map[string]struct{}{}
		for _, p := range s.Ports {
			c.ExposedPorts[strconv.Itoa(p)+"/tcp"] = struct{}{}
		}
	}
	for _, k := range slices.Sorted(maps.Keys(s.Env)) {
		line := k + "=" + s.Env[k]
		if i := slices.IndexFunc(c.Env, func(l string) bool { return strings.HasPrefix(l, k+"=") }); i >= 0 {
			c.Env[i] = line
		} else {
			c.Env = append(c.Env, line)
		}
	}
	if len(s.Labels) > 0 && c.Labels == nil {
		c.Labels = map[string]string{}
	}
	maps.Copy(c.Labels, s.Labels)
}

// Root says whether the image runs as root, and so does all that breaks out of what it serves.
func (img *Image) Root() bool {
	for _, o := range img.platforms {
		var c v1.ConfigFile
		if json.Unmarshal(o.config, &c) == nil {
			switch u, _, _ := strings.Cut(c.Config.User, ":"); u {
			case "", "0", "root":
				return true
			}
		}
	}
	return false
}

// openBlob is a layer's bytes, a base's from the store or its registry.
func (o one) openBlob(ctx context.Context, bases *Bases, h v1.Hash) (io.ReadCloser, error) {
	b := o.blobs[h]
	if b.base {
		return bases.Layer(ctx, o.base, h)
	}
	return b.open()
}

// Push sends the image to repo under tag: only the layers the registry lacks, a base's mounted from
// its repository when it is of the same registry. It answers how many blobs it sent.
func (img *Image) Push(ctx context.Context, bases *Bases, to name.Tag, note func(string)) (sent int, err error) {
	c, repo := bases.Client, to.Context()
	fail := func(err error) (int, error) { return sent, fmt.Errorf("pushing %s: %w", to, err) }
	done := map[v1.Hash]bool{}
	for _, o := range img.platforms {
		var from *name.Repository
		if r, err := name.ParseReference(o.base.Ref); err == nil && host(r.Context()) == host(repo) && r.Context().RepositoryStr() != repo.RepositoryStr() {
			ctx := r.Context()
			from = &ctx
		}
		for _, l := range o.m.Layers {
			if done[l.Digest] {
				continue
			}
			done[l.Digest] = true
			has, err := c.has(ctx, repo, l.Digest)
			if err != nil {
				return fail(err)
			}
			if has {
				continue
			}
			b := o.blobs[l.Digest]
			mount := from
			if !b.base {
				mount = nil
			}
			note(fmt.Sprintf("sending %s (%d MB)", shortHex(l.Digest), (l.Size+999_999)/1_000_000))
			ok, err := c.upload(ctx, repo, l.Digest, l.Size, func() (io.ReadCloser, error) { return o.openBlob(ctx, bases, l.Digest) }, mount)
			if err != nil {
				return fail(err)
			}
			if ok {
				sent++
			}
		}
		has, err := c.has(ctx, repo, o.m.Config.Digest)
		if err != nil {
			return fail(err)
		}
		if !has {
			body := bytesBody(o.config)
			if _, err := c.upload(ctx, repo, o.m.Config.Digest, o.m.Config.Size, func() (io.ReadCloser, error) { r, _, err := body(); return r, err }, nil); err != nil {
				return fail(err)
			}
			sent++
		}
		id := to.TagStr()
		if img.index != nil {
			id = sum(o.manifest).String()
		}
		if _, err := c.putManifest(ctx, repo, id, types.OCIManifestSchema1, o.manifest); err != nil {
			return fail(err)
		}
	}
	if img.index != nil {
		if _, err := c.putManifest(ctx, repo, to.TagStr(), types.OCIImageIndex, img.index); err != nil {
			return fail(err)
		}
	}
	return sent, nil
}

func shortHex(h v1.Hash) string { return h.Hex[:min(12, len(h.Hex))] }

// For is the image of one platform alone.
func (img *Image) For(platform string) (*Image, bool) {
	for _, o := range img.platforms {
		if o.platform == platform {
			return &Image{Digest: sum(o.manifest), platforms: []one{o}}, true
		}
	}
	return nil, false
}
