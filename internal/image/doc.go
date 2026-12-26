// Package image makes container images and moves them: layers from files (BuildLayer), a base from a
// registry or jk's store (Bases), the image of the two (Build), an archive, a push, or a load into
// the local container engine. The same inputs give the same digest on any machine. It knows no
// language and no manifest: docs/design/images.md says who decides what goes in.
//
// References, manifests and configurations are go-containerregistry's types; the registry client is
// this package's own (registry.go), since that library's brings the Docker CLI's configuration
// packages with it.
package image

// Version is the builder's: a change of the bytes it makes from the same inputs bumps it, and it is in
// the key of every step that runs it.
const Version = "image-1"
