package action

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// A test action is answered from the cache only by its newest run. Each stable key keeps one
// last-run record: when the newest run under it ended, whether it went red, whether its result
// was kept, and, when it was, the key it was kept under with what the run read and how each read
// was valued then. A lookup answers only when that run was green and kept and what it read still
// holds: a red run, a result not kept, or a read that moved, and the tests run. No older record
// stands in for it. The record lives beside the records (last/<aa>/<key>.json), so a new checkout
// of the same inputs, a removed output directory or a new daemon sees it.

// LastRun is the newest run of a test action under one stable key.
type LastRun struct {
	At  time.Time `json:"at"`
	Red bool      `json:"red,omitempty"`
	// Fresh says a red run ran its tests whatever the tool's own result cache held (jk test
	// --rerun, -F, or a run after such a red one): the next run under the key does so too.
	Fresh bool `json:"fresh,omitempty"`
	Kept  bool `json:"kept,omitempty"`
	// Why says why a green run's result was not kept.
	Why string `json:"why,omitempty"`
	// Key is the key a kept result was stored under: the stable key, or the one its reads gave.
	Key Key `json:"key,omitzero"`
	// Reads is the read set the kept result was keyed over, its paths under the workspace
	// relative to it (slash-separated), the others absolute; nil when it read nothing beyond its
	// stable key. Two checkouts of the same inputs share the record.
	Reads json.RawMessage `json:"reads,omitempty"`
	// Values is how each read was valued when the result was kept (Spec.Inputs and Spec.Env of
	// its key past the stable key's): what a lookup that misses names as moved.
	Values map[string]string `json:"values,omitempty"`
	// OutReads are the files under the output directory the run read, as Reads holds paths: the
	// next run takes their content before it starts, so one the run rewrites with what was there
	// is still an input.
	OutReads []string `json:"outReads,omitempty"`
}

// lastRunPath is where stable key k's last run is kept.
func (l *LocalBackend) lastRunPath(k Key) string {
	h := k.String()
	return filepath.Join(l.root, "last", h[:2], h+".json")
}

// LastRun is the newest run kept under stable key k; ok is false when none is.
func (c *Cache) LastRun(k Key) (LastRun, bool) {
	var r LastRun
	b, err := os.ReadFile(c.local.lastRunPath(k))
	if err != nil || json.Unmarshal(b, &r) != nil {
		return LastRun{}, false
	}
	return r, true
}

// UsedLastRun marks stable key k's last run as answering now, so the age policy keeps it while
// its result is in use (Prune); at most once an hour.
func (c *Cache) UsedLastRun(k Key) {
	p := c.local.lastRunPath(k)
	if fi, err := os.Stat(p); err == nil && time.Since(fi.ModTime()) > time.Hour {
		now := time.Now()
		_ = os.Chtimes(p, now, now)
	}
}

// SetLastRun records r as the newest run under stable key k.
func (c *Cache) SetLastRun(k Key, r LastRun) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return replaceFile(c.local.lastRunPath(k), b)
}

// SuiteRun is what a workspace's test action last ran (or was answered) under as a whole suite:
// its stable key; Rest, a digest of its inputs but the names inputs; Names, each names input's
// token; and Listed, the token of each names input whose listing is kept (SuiteFile "names"), so a
// run under other inputs can say which names moved.
type SuiteRun struct {
	Key    Key               `json:"key"`
	Rest   string            `json:"rest,omitempty"`
	Names  map[string]string `json:"names,omitempty"`
	Listed map[string]string `json:"listed,omitempty"`
}

// suitePath is where the whole-suite run of suite (a workspace's test action, named by its
// caller) is kept.
func (l *LocalBackend) suitePath(suite string) string {
	sum := sha256.Sum256([]byte(suite))
	h := hex.EncodeToString(sum[:])
	return filepath.Join(l.root, "suites", h[:2], h+".json")
}

// Suite is the stable key and inputs suite last ran (or was answered) under as a whole.
func (c *Cache) Suite(suite string) (SuiteRun, bool) {
	var r SuiteRun
	b, err := os.ReadFile(c.local.suitePath(suite))
	if err != nil || json.Unmarshal(b, &r) != nil {
		return SuiteRun{}, false
	}
	return r, true
}

// SetSuite records r as suite's whole-suite stable key.
func (c *Cache) SetSuite(suite string, r SuiteRun) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return replaceFile(c.local.suitePath(suite), b)
}

// SuiteFile is the path of a file kept with suite's record (a listing its next lookup compares
// with), by name.
func (c *Cache) SuiteFile(suite, name string) string {
	return filepath.Join(filepath.Dir(c.local.suitePath(suite)), filepath.Base(c.local.suitePath(suite))+"."+name)
}

// WriteSuiteFile replaces suite's file name with b.
func (c *Cache) WriteSuiteFile(suite, name string, b []byte) error {
	return replaceFile(c.SuiteFile(suite, name), b)
}

// replaceFile writes b to p whole and durably, through a temporary file beside it synced before
// the rename, and the directory synced after it: a crash leaves the old file or the new one, never
// an empty one. Concurrent writers each replace the file whole: the last one wins.
func replaceFile(p string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), filepath.Base(p)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, werr := f.Write(b)
	if werr == nil {
		werr = f.Sync()
	}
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
	return syncDir(filepath.Dir(p))
}
