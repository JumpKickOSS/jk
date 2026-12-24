package action

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"time"
)

// Key seeds. A result keyed on what a run read of the environment holds each value's token in its
// key, and the key and the read set's names reach the remote tier: a plain digest of a short
// value could be found again by anyone who reads the store, by trying values. So a variable's
// value enters a key that may leave the machine only under a key seed its team shares: the team's
// own (JK_CACHE_KEY_SEED, or the file [cache] key-seed-file names, at least MinSeedChars) or, when
// it sets none, the one the remote cache issues its authenticated clients (GET /v0/key-seed). The
// seed is derived per cache (HMAC-SHA256(seed, "jk cache key seed 1\0" + scope)), and a value
// enters a key as "hmac:" and the HMAC-SHA256 of its name and value under that. Machines of one
// team key alike; a reader of the store without the seed cannot test guesses. With no seed a
// result keyed on a set variable's value stays on its host (its key takes the value's plain
// digest, as without a remote tier). The seed is never printed, logged or sent.

// MinSeedChars is the fewest characters a team seed is taken with.
const MinSeedChars = 16

// KeySeeder is a remote tier that may issue a key seed: id and seed (at least 32 bytes), or a nil
// seed when it issues none.
type KeySeeder interface {
	KeySeed(ctx context.Context) (id string, seed []byte, err error)
}

// EnvSeal is how a variable's value enters a key under a seed. The nil *EnvSeal is no seed:
// values enter as their plain digest (EnvDigest), and such keys never leave the machine.
type EnvSeal struct {
	key []byte
}

// DeriveEnvSeal is the seal seed gives under scope.
func DeriveEnvSeal(seed []byte, scope string) *EnvSeal {
	m := hmac.New(sha256.New, seed)
	m.Write([]byte("jk cache key seed 1\x00" + scope))
	return &EnvSeal{key: m.Sum(nil)}
}

// sealed starts a token made under a seed.
const sealed = "hmac:"

// Seal is value's token in a key: "hmac:<hex>" under the seed, else its plain digest.
func (s *EnvSeal) Seal(name, value string) string {
	if s == nil {
		return EnvDigest(value)
	}
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(name))
	m.Write([]byte{0})
	m.Write([]byte(value))
	return sealed + hex.EncodeToString(m.Sum(nil))
}

// String never shows the key.
func (s *EnvSeal) String() string { return "EnvSeal[withheld]" }

// seedState is the cache's key seed, as WithKeySeed set it or the remote tier issued it.
type seedState struct {
	mu      sync.Mutex
	team    []byte // the team's seed (WithKeySeed); nil: ask the tier
	off     bool   // WithKeySeed off: no seed at all
	seal    *EnvSeal
	askedAt time.Time
	asked   bool
}

// issuedKeep is how long an issued seed, or the answer that there is none, or a failure to ask,
// is kept before the tier is asked again.
var issuedKeep = time.Hour

// WithKeySeed sets the team's key seed (see EnvSeal); off true takes none, not even an issued one.
// A seed shorter than MinSeedChars is not taken (the caller says why).
func WithKeySeed(seed []byte, off bool) Option {
	return func(c *Cache) {
		c.seed.off = off
		if len(seed) >= MinSeedChars {
			c.seed.team = append([]byte(nil), seed...)
		}
	}
}

// EnvSeal is the seal values take in keys that may leave this machine: nil without a remote tier
// or a seed. An issued seed is asked of the tier once per issuedKeep.
func (c *Cache) EnvSeal(ctx context.Context) *EnvSeal {
	if c.remote == nil || c.seed.off {
		return nil
	}
	s := &c.seed
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.team != nil {
		if s.seal == nil {
			s.seal = DeriveEnvSeal(s.team, "team\x00"+c.remote.Name())
		}
		return s.seal
	}
	if s.asked && c.now().Sub(s.askedAt) < issuedKeep {
		return s.seal
	}
	s.asked, s.askedAt = true, c.now()
	ks, ok := c.remote.(KeySeeder)
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	id, seed, err := ks.KeySeed(ctx)
	if err != nil {
		s.askedAt = c.now().Add(time.Minute - issuedKeep) // asked again in a minute
		if errors.Is(err, ErrSeedRefused) {
			s.seal = nil // no longer this client's to use
		}
		if s.seal != nil {
			// The one it issued before still holds: without it every key over a value would move
			// each time the service is out of reach.
			return s.seal
		}
		c.logf("jk: remote cache %s: no key seed (%v): results keyed on variables' values stay on this host", c.remote.Name(), err)
		return nil
	}
	s.seal = nil
	if len(seed) >= 32 {
		s.seal = DeriveEnvSeal(seed, "issued\x00"+c.remote.Name()+"\x00"+id)
	}
	return s.seal
}
