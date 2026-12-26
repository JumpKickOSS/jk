package cas

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"jumpkick.build/jk/internal/phases"
)

// Digest is the SHA-256 of a blob's bytes. Its text form is 64 lowercase hex digits.
type Digest [sha256.Size]byte

// ErrBadDigest is wrapped by every error ParseDigest returns.
var ErrBadDigest = errors.New("not a sha256 digest")

// Sum returns the digest of b.
func Sum(b []byte) Digest { return sha256.Sum256(b) }

// SumReader returns the digest of everything r yields and the number of bytes read.
func SumReader(r io.Reader) (Digest, int64, error) {
	h := sha256.New()
	n, err := copyPooled(h, r)
	if err != nil {
		return Digest{}, n, err
	}
	var d Digest
	h.Sum(d[:0])
	return d, n, nil
}

// SumFile returns the digest and size of the file at path.
func SumFile(path string) (Digest, int64, error) {
	t := phases.Clock()
	f, err := os.Open(path)
	phases.Kept.Read.Since(t)
	if err != nil {
		return Digest{}, 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := copyTraced(h, f, &phases.Kept.Hash)
	var d Digest
	h.Sum(d[:0])
	phases.Hashed.Files.Add(1)
	phases.Hashed.Bytes.Add(n)
	return d, n, err
}

// ParseDigest reads 64 hex digits, in either case, as a digest.
func ParseDigest(s string) (Digest, error) {
	var d Digest
	if len(s) != 2*len(d) {
		return d, fmt.Errorf("%w: %q has %d characters", ErrBadDigest, s, len(s))
	}
	if _, err := hex.Decode(d[:], []byte(s)); err != nil {
		return Digest{}, fmt.Errorf("%w: %q", ErrBadDigest, s)
	}
	return d, nil
}

// IsDigest reports whether s is 64 hex digits.
func IsDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isHex(s[i]) {
			return false
		}
	}
	return true
}

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// String is the digest as 64 lowercase hex digits.
func (d Digest) String() string { return hex.EncodeToString(d[:]) }

// IsZero reports whether d is the zero value, which names no blob anyone stored.
func (d Digest) IsZero() bool { return d == Digest{} }

// MarshalText implements encoding.TextMarshaler.
func (d Digest) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

// UnmarshalText implements encoding.TextUnmarshaler.
func (d *Digest) UnmarshalText(b []byte) error {
	p, err := ParseDigest(string(b))
	if err != nil {
		return err
	}
	*d = p
	return nil
}
