package action

import (
	"context"
	"errors"
	"fmt"
	"io"

	"jumpkick.build/jk/internal/cas"
)

// Backend is a place action records and the blobs they name are kept: the local disk, or a
// shared store behind it. The cache reads and writes records and blobs through this, so a remote
// tier attaches as another implementation, consulted after the local one.
//
// Records travel as their text; the reader parses every one as untrusted input, so a backend never
// vouches for a record. What a reader refuses is a miss for that reader alone: there is no delete
// here, so no client can take a record from a store it shares with others.
//
// A blob is named by its digest and its byte count: a store across a network may key blobs by
// both, so a blob held at another size is one it does not hold.
//
// Every method may fail for a store it cannot reach. The cache treats that as a miss, never as a
// failed build.
type Backend interface {
	// Name is a short name for messages: "local", or the store's host.
	Name() string

	// Records returns the record text the backend holds for each key of the lookup that it can
	// serve whole: the record and every blob it names. A key it lacks, or whose blobs it does
	// not all hold, is absent. One call answers many keys, so a network store costs one round
	// trip per batch.
	Records(ctx context.Context, lookup Lookup) (map[Key][]byte, error)

	// Missing returns which of blobs (digest to byte count) the backend does not hold at that
	// size.
	Missing(ctx context.Context, blobs map[cas.Digest]int64) ([]cas.Digest, error)

	// Fetch hands sink the bytes of every blob of blobs. The sink verifies them against the
	// digest before it keeps them (cas.Store.PutVerified). A blob the backend lacks fails the
	// call with an error wrapping cas.ErrNotFound.
	Fetch(ctx context.Context, blobs map[cas.Digest]int64, sink BlobSink) error

	// PutBlobs keeps the bytes of each file (blob digest to local path) as that blob.
	PutBlobs(ctx context.Context, blobs map[cas.Digest]string) error

	// PutRecord keeps text under key. The caller puts every blob the record names first, so a
	// store never holds a record whose payload it lacks; a store that finds blobs missing
	// refuses with a *BlobsMissingError.
	PutRecord(ctx context.Context, key Key, text []byte) error

	// Writable reports whether this client may write here at all (a read-only token is not).
	Writable() bool
}

// BlobSink receives one fetched blob's bytes.
type BlobSink func(d cas.Digest, r io.Reader) error

// Lookup is one batched question: the keys, the platform asking, and for some keys which
// toolchains' records the reader takes. Platform and toolchain are dimensions of the lookup, not
// of the key: an action whose outputs do not depend on them has one key everywhere, and a store
// holding records from several may prefer the asker's.
type Lookup struct {
	Keys     []Key
	Platform string
	Accept   map[Key]Accept
}

// Accept says which toolchains' records a reader takes for a key: the toolchains it runs and a
// pack-defined match word (an exact build, a major version). The reader checks every record it
// gets against its own policy regardless; a store that applies this only saves the bytes.
type Accept struct {
	Toolchains []Toolchain
	Match      string
}

var (
	// ErrSkipped: the store refused one record or blob batch (not one it shares, not one it
	// reads, too large); uploads go on with the next.
	ErrSkipped = errors.New("action backend: skipped")
	// ErrUnavailable: the store could not take a put now; the writer may retry it later.
	ErrUnavailable = errors.New("action backend: unavailable")
	// ErrSeedRefused: the store does not give this client a key seed (KeySeeder), or no longer does.
	ErrSeedRefused = errors.New("action backend: no key seed for this client")
	// ErrWritesRefused: the store takes no write from this caller for the rest of the build
	// (forbidden, read-only, unauthenticated); reads go on.
	ErrWritesRefused = errors.New("action backend: writes refused")
)

// BlobsMissingError refuses a record put because the store lacks blobs it names: upload them
// and put the record again.
type BlobsMissingError struct {
	Missing []cas.Digest
}

func (e *BlobsMissingError) Error() string {
	return fmt.Sprintf("action backend: record names %d blobs the store lacks", len(e.Missing))
}
