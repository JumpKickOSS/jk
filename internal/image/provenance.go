package image

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
)

// The names jk goes by in a statement of how something was built.
const (
	builderID = "https://github.com/JumpKickOSS/jk"
	buildType = "https://jumpkick.build/jk-build/v1"
)

// Origin is what an image was built from, for its statement.
type Origin struct {
	Bases []Base
	// Member and Version are the project's; Jk is this jk's version.
	Member, Version, Jk string
	// Holds are the documents that say what is in the image: the components of a CycloneDX bill of
	// materials are named in the statement.
	Holds []Document
}

type material struct {
	URI    string            `json:"uri"`
	Digest map[string]string `json:"digest,omitempty"`
}

// Provenance is the SLSA statement, unsigned, of the image pushed as ref: a function of what it says,
// with no time and no random number, so the same image pushed again has the same one.
func (img *Image) Provenance(ref name.Tag, o Origin) (Document, error) {
	var from []material
	add := func(m material) {
		if !slices.ContainsFunc(from, func(h material) bool { return h.URI == m.URI && h.Digest["sha256"] == m.Digest["sha256"] }) {
			from = append(from, m)
		}
	}
	for _, b := range o.Bases {
		at, err := b.Pinned()
		if err != nil {
			return Document{}, err
		}
		repo, digest, _ := strings.Cut(at, "@sha256:")
		add(material{URI: "pkg:docker/" + repo, Digest: map[string]string{"sha256": digest}})
	}
	for _, d := range o.Holds {
		if d.Type != CycloneDX {
			continue
		}
		var bom struct {
			Components []struct {
				Purl   string `json:"purl"`
				Hashes []struct {
					Alg     string `json:"alg"`
					Content string `json:"content"`
				} `json:"hashes"`
			} `json:"components"`
		}
		if err := json.Unmarshal(d.Content, &bom); err != nil {
			return Document{}, fmt.Errorf("the bill of materials: %w", err)
		}
		for _, c := range bom.Components {
			if c.Purl == "" {
				continue
			}
			m := material{URI: c.Purl}
			for _, h := range c.Hashes {
				if h.Alg == "SHA-256" {
					m.Digest = map[string]string{"sha256": h.Content}
				}
			}
			add(m)
		}
	}
	slices.SortFunc(from, func(a, b material) int {
		return cmp.Or(cmp.Compare(a.URI, b.URI), cmp.Compare(a.Digest["sha256"], b.Digest["sha256"]))
	})
	type object = map[string]any
	b, err := json.Marshal(object{
		"_type":         "https://in-toto.io/Statement/v1",
		"subject":       []object{{"name": ref.Context().Name(), "digest": object{"sha256": img.Digest.Hex}}},
		"predicateType": "https://slsa.dev/provenance/v1",
		"predicate": object{
			"buildDefinition": object{
				"buildType":            buildType,
				"externalParameters":   object{"command": "jk image", "image": ref.Name()},
				"internalParameters":   object{"member": o.Member, "version": o.Version, "jkVersion": o.Jk},
				"resolvedDependencies": from,
			},
			"runDetails": object{"builder": object{"id": builderID}},
		},
	})
	return Document{Type: InToto, Content: b}, err
}
