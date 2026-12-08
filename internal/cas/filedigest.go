package cas

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash"
	"os"
	"strings"
)

// FileDigest is a package file's declared digest: its algorithm and raw bytes, and for sha256 the
// CAS digest itself.
type FileDigest struct {
	Alg    string // sha1, sha256, sha384, sha512
	Sum    []byte
	SHA256 Digest // set when Alg is sha256
}

// Key names the digest in one path-safe word: "<alg>-<hex>".
func (d FileDigest) Key() string { return d.Alg + "-" + hex.EncodeToString(d.Sum) }

// Hash is a new hash of the digest's algorithm.
func (d FileDigest) Hash() hash.Hash {
	switch d.Alg {
	case "sha1":
		return sha1.New()
	case "sha384":
		return sha512.New384()
	case "sha512":
		return sha512.New()
	}
	return sha256.New()
}

// Holds reports whether the file at path has this digest.
func (d FileDigest) Holds(path string) bool {
	if d.Alg == "sha256" {
		got, _, err := SumFile(path)
		return err == nil && got == d.SHA256
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := d.Hash()
	if _, err := copyPooled(h, f); err != nil {
		return false
	}
	return bytes.Equal(h.Sum(nil), d.Sum)
}

// ParseFileDigest reads "<alg>:<hex>" (sha256, sha384, sha512, sha1) or a Subresource Integrity
// string "<alg>-<base64>" (npm's integrity; the first of several space-separated ones).
func ParseFileDigest(s string) (FileDigest, error) {
	sizes := map[string]int{"sha1": 20, "sha256": 32, "sha384": 48, "sha512": 64}
	var d FileDigest
	if alg, h, ok := strings.Cut(s, ":"); ok {
		b, err := hex.DecodeString(h)
		if err != nil || sizes[alg] == 0 || len(b) != sizes[alg] || strings.ToLower(h) != h {
			return d, fmt.Errorf("digest %q is not <sha1|sha256|sha384|sha512>:<lower-case hex>", s)
		}
		d.Alg, d.Sum = alg, b
	} else {
		first, _, _ := strings.Cut(strings.TrimSpace(s), " ")
		alg, b64, ok := strings.Cut(first, "-")
		b, err := base64.StdEncoding.DecodeString(b64)
		if !ok || err != nil || sizes[alg] == 0 || len(b) != sizes[alg] {
			return d, fmt.Errorf("digest %q is neither <alg>:<hex> nor an integrity string <alg>-<base64>", s)
		}
		d.Alg, d.Sum = alg, b
	}
	if d.Alg == "sha256" {
		copy(d.SHA256[:], d.Sum)
	}
	return d, nil
}
