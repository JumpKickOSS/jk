package image

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

// Document is something said of an image, stored beside it in its registry.
type Document struct {
	Type    string // its media type
	Content []byte
}

// The media types jk itself reads or writes.
const (
	CycloneDX  = "application/vnd.cyclonedx+json"
	InToto     = "application/vnd.in-toto+json"
	emptyType  = "application/vnd.oci.empty.v1+json"
	emptyValue = "{}"
)

// descriptor is an entry of an artifact's manifest, or of the index that lists artifacts. The
// library's manifest has no artifact type.
type descriptor struct {
	MediaType    types.MediaType `json:"mediaType"`
	Digest       v1.Hash         `json:"digest"`
	Size         int64           `json:"size"`
	ArtifactType string          `json:"artifactType,omitempty"`
}

func describe(mt types.MediaType, b []byte) descriptor {
	return descriptor{MediaType: mt, Digest: sum(b), Size: int64(len(b))}
}

// Attach stores documents as artifacts whose subject is the image, pushed to repo already (OCI 1.1
// referrers): `oras discover`, `cosign tree` and a registry's own page list them. The same documents
// again change nothing. A registry that does not list them itself is given the index the
// distribution specification names for that.
func (img *Image) Attach(ctx context.Context, c *Client, repo name.Repository, docs []Document) error {
	subject := describe(types.OCIImageIndex, img.index)
	if img.index == nil {
		subject = describe(types.OCIManifestSchema1, img.platforms[0].manifest)
	}
	put := func(b []byte) error {
		has, err := c.has(ctx, repo, sum(b))
		if err != nil || has {
			return err
		}
		_, err = c.upload(ctx, repo, sum(b), int64(len(b)), func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil }, nil)
		return err
	}
	if err := put([]byte(emptyValue)); err != nil {
		return err
	}
	var unlisted []descriptor
	for _, d := range docs {
		if err := put(d.Content); err != nil {
			return err
		}
		m, err := json.Marshal(struct {
			SchemaVersion int             `json:"schemaVersion"`
			MediaType     types.MediaType `json:"mediaType"`
			ArtifactType  string          `json:"artifactType"`
			Config        descriptor      `json:"config"`
			Layers        []descriptor    `json:"layers"`
			Subject       descriptor      `json:"subject"`
		}{2, types.OCIManifestSchema1, d.Type, describe(emptyType, []byte(emptyValue)), []descriptor{describe(types.MediaType(d.Type), d.Content)}, subject})
		if err != nil {
			return err
		}
		h, err := c.putManifest(ctx, repo, sum(m).String(), types.OCIManifestSchema1, m)
		if err != nil {
			return err
		}
		if h.Get("OCI-Subject") != subject.Digest.String() {
			e := describe(types.OCIManifestSchema1, m)
			e.ArtifactType = d.Type
			unlisted = append(unlisted, e)
		}
	}
	if len(unlisted) == 0 {
		return nil
	}
	return c.list(ctx, repo, strings.Replace(subject.Digest.String(), ":", "-", 1), unlisted)
}

// list adds entries to the index at tag, made when there is none; what it says already stays.
func (c *Client) list(ctx context.Context, repo name.Repository, tag string, entries []descriptor) error {
	index := map[string]json.RawMessage{"schemaVersion": json.RawMessage("2"), "mediaType": json.RawMessage(`"` + string(types.OCIImageIndex) + `"`)}
	var have []json.RawMessage
	switch held, _, err := c.Manifest(ctx, repo.Tag(tag)); {
	case status(err) == http.StatusNotFound:
	case err != nil:
		return err
	default:
		if json.Unmarshal(held, &index) != nil || len(index["manifests"]) > 0 && json.Unmarshal(index["manifests"], &have) != nil {
			return fmt.Errorf("%s:%s, where the image's documents are listed, holds something else", repo, tag)
		}
	}
	n := len(have)
	for _, e := range entries {
		if slices.ContainsFunc(have, func(b json.RawMessage) bool {
			var d descriptor
			return json.Unmarshal(b, &d) == nil && d.Digest == e.Digest
		}) {
			continue
		}
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		have = append(have, b)
	}
	if len(have) == n {
		return nil
	}
	b, err := json.Marshal(have)
	if err != nil {
		return err
	}
	index["manifests"] = b
	if b, err = json.Marshal(index); err != nil {
		return err
	}
	_, err = c.putManifest(ctx, repo, tag, types.OCIImageIndex, b)
	return err
}
