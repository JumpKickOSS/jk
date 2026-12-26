package image

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/proc"
)

// Archive writes the image to w as one tar: an OCI layout, which every current tool reads, and for an
// image of one platform also the manifest.json `docker load` and `podman load` read, over the same
// blobs (what docker save writes).
func (img *Image) Archive(ctx context.Context, bases *Bases, ref name.Tag, w io.Writer) error {
	tw := tar.NewWriter(w)
	small := func(n string, b []byte) error {
		return errorsFirst(tw.WriteHeader(&tar.Header{Name: n, Size: int64(len(b)), Mode: 0o644, ModTime: epoch, Typeflag: tar.TypeReg}),
			func() error { _, err := tw.Write(b); return err })
	}
	blobName := func(h v1.Hash) string { return path.Join("blobs", h.Algorithm, h.Hex) }
	done := map[v1.Hash]bool{}
	first := func(h v1.Hash) bool { was := done[h]; done[h] = true; return !was }
	for _, d := range []string{"blobs/", "blobs/sha256/"} {
		if err := tw.WriteHeader(&tar.Header{Name: d, Mode: 0o755, ModTime: epoch, Typeflag: tar.TypeDir}); err != nil {
			return err
		}
	}
	for _, o := range img.platforms {
		for _, l := range o.m.Layers {
			if !first(l.Digest) {
				continue
			}
			rc, err := o.openBlob(ctx, bases, l.Digest)
			if err != nil {
				return err
			}
			err = tw.WriteHeader(&tar.Header{Name: blobName(l.Digest), Size: l.Size, Mode: 0o644, ModTime: epoch, Typeflag: tar.TypeReg})
			if err == nil {
				_, err = io.Copy(tw, contextReader{ctx, rc})
			}
			_ = rc.Close()
			if err != nil {
				return err
			}
		}
		for _, b := range [][]byte{o.config, o.manifest} {
			if h := sum(b); first(h) {
				if err := small(blobName(h), b); err != nil {
					return err
				}
			}
		}
	}
	top := v1.Descriptor{MediaType: types.OCIManifestSchema1, Digest: img.Digest, Size: int64(len(img.platforms[0].manifest)),
		Annotations: map[string]string{"io.containerd.image.name": ref.Name(), "org.opencontainers.image.ref.name": ref.TagStr()}}
	if img.index != nil {
		top.MediaType, top.Size = types.OCIImageIndex, int64(len(img.index))
		if err := small(blobName(img.Digest), img.index); err != nil {
			return err
		}
	}
	idx, err := json.Marshal(v1.IndexManifest{SchemaVersion: 2, MediaType: types.OCIImageIndex, Manifests: []v1.Descriptor{top}})
	if err != nil {
		return err
	}
	if err := small("index.json", idx); err != nil {
		return err
	}
	if img.index == nil {
		o := img.platforms[0]
		m := []struct {
			Config   string
			RepoTags []string
			Layers   []string
		}{{Config: blobName(o.m.Config.Digest), RepoTags: []string{Familiar(ref)}}}
		for _, l := range o.m.Layers {
			m[0].Layers = append(m[0].Layers, blobName(l.Digest))
		}
		b, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if err := small("manifest.json", b); err != nil {
			return err
		}
	}
	if err := small("oci-layout", []byte(`{"imageLayoutVersion":"1.0.0"}`)); err != nil {
		return err
	}
	return tw.Close()
}

func errorsFirst(err error, then func() error) error {
	if err != nil {
		return err
	}
	return then()
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// Familiar is ref as docker prints it: Docker Hub's own names without its host.
func Familiar(ref name.Tag) string {
	s := ref.Context().Name() + ":" + ref.TagStr()
	s = strings.TrimPrefix(s, "index.docker.io/")
	return strings.TrimPrefix(s, "library/")
}

// WriteArchive writes the archive at file, whole or not at all.
func (img *Image) WriteArchive(ctx context.Context, bases *Bases, ref name.Tag, file string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(file), ".jk-image-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = img.Archive(ctx, bases, ref, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o644)
	}
	if err == nil {
		err = osfile.Rename(f.Name(), file)
	}
	return err
}

// Engines are the container engines looked for on PATH, in this order.
var Engines = []string{"docker", "podman", "nerdctl"}

// Load hands the image to a container engine (exe, a program) by its load command.
func (img *Image) Load(ctx context.Context, bases *Bases, ref name.Tag, exe string, env map[string]string, scratch string) error {
	file := filepath.Join(scratch, "load.tar")
	defer os.Remove(file)
	if err := img.WriteArchive(ctx, bases, ref, file); err != nil {
		return err
	}
	cmd := proc.CommandContext(ctx, exe, "load", "-i", file)
	cmd.Env = environ(env)
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		said := strings.TrimSpace(string(bytes.ToValidUTF8(out, nil)))
		if len(said) > 600 {
			said = said[len(said)-600:]
		}
		return fmt.Errorf("%s load: %w: %s", filepath.Base(exe), err, said)
	}
	return nil
}
