package action

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

// An action whose run reads what its key does not hold (a test suite looking up a variable of the
// caller's environment, or opening a data file) is kept under a two-level key. Its own key, the
// stable one, leads to the read sets its runs reported: what each read, by name. A read set's
// names valued as they are now key the record (Spec.WithReads), so a lookup takes the stable key,
// then each read set's current values, and replays when one of them was stored. A first run stores
// under the key its reads give, so the second request of an unchanged tree replays it; values
// that move miss, and names never read never enter the key.

// EnvDigest is how an environment value enters a key: the hex SHA-256 of its bytes (KeyBuilder.Env
// without a sealer).
func EnvDigest(value string) string { return plainEnvDigest("", value) }

// MaxReadSets is how many read sets one stable key keeps, newest first: enough for the shells a
// developer alternates between, few enough that a lookup values them all cheaply.
const MaxReadSets = 8

// WithReads is s keyed again over what a run of it read beyond its key: the stable key's material,
// then one line per read input ("read=<role>:<name>=<token>") and per variable
// ("read-env=<name>=<digest>|unset"), each sorted. The inputs and variables join the spec's own
// for explain; a variable the spec already keys is left as it is. The spec is host-only (never
// shared) until its caller finds the read set fit to leave the machine (Cache.ShareReadSet) and
// clears HostOnly; ReadsOf names the stable key, so the prune keeps its read sets with it.
func (s Spec) WithReads(inputs, env map[string]string) Spec {
	out := s
	out.Inputs = make(map[string]string, len(s.Inputs)+len(inputs))
	for k, v := range s.Inputs {
		out.Inputs[k] = v
	}
	out.Env = make(map[string]string, len(s.Env)+len(env))
	for k, v := range s.Env {
		out.Env[k] = v
	}
	lines := slices.Clone(s.Material)
	for _, k := range slices.Sorted(maps.Keys(inputs)) {
		role, name, _ := cutPair(k)
		lines = append(lines, "read="+escape(role)+":"+escape(name)+"="+escape(inputs[k]))
		out.Inputs[k] = inputs[k]
	}
	for _, k := range slices.Sorted(maps.Keys(env)) {
		if _, keyed := s.Env[k]; keyed {
			continue
		}
		lines = append(lines, "read-env="+escape(k)+"="+escape(env[k]))
		out.Env[k] = env[k]
	}
	h := sha256.New()
	for _, l := range lines {
		h.Write([]byte(l))
		h.Write([]byte{'\n'})
	}
	h.Sum(out.Key[:0])
	out.Material = lines
	out.HostOnly = true
	out.ReadsOf = s.Key
	return out
}

func cutPair(k string) (string, string, bool) {
	for i := 0; i < len(k); i++ {
		if k[i] == ':' {
			return k[:i], k[i+1:], true
		}
	}
	return "read", k, false
}

// readSetsPath is where the read sets of stable key k are kept: reads/<aa>/<key>.json beside the
// records (the prune walks keys/ alone; a read set without its records leads nowhere).
func (l *LocalBackend) readSetsPath(k Key) string {
	h := k.String()
	return filepath.Join(l.root, "reads", h[:2], h+".json")
}

// ReadSets are the read sets kept under stable key k, newest first: each as its writer encoded it.
func (c *Cache) ReadSets(k Key) []json.RawMessage {
	b, err := os.ReadFile(c.local.readSetsPath(k))
	if err != nil {
		return nil
	}
	var sets []json.RawMessage
	if json.Unmarshal(b, &sets) != nil {
		return nil
	}
	return sets
}

// AddReadSet puts set first among stable key k's read sets (an equal one moves up), keeping
// MaxReadSets. Concurrent writers each replace the file whole; one's set may be lost, which costs
// a run, never a wrong replay.
func (c *Cache) AddReadSet(k Key, set []byte) error {
	var compact bytes.Buffer
	if err := json.Compact(&compact, set); err != nil {
		return err
	}
	sets := []json.RawMessage{compact.Bytes()}
	for _, s := range c.ReadSets(k) {
		if !bytes.Equal(s, compact.Bytes()) && len(sets) < MaxReadSets {
			sets = append(sets, s)
		}
	}
	b, err := json.Marshal(sets)
	if err != nil {
		return err
	}
	p := c.local.readSetsPath(k)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), filepath.Base(p)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(b)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(tmp)
		return werr
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return nil
}
