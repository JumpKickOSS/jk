package pack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/protocol"
)

// The two-level key of an action whose run reads what its key does not hold
// (protocol.ExecuteResult.Reads; the store side is internal/action's read sets). The planned key
// is the stable one: it leads to the read sets earlier runs reported, and each set's names valued
// as they are now give the key a record was stored under. A run that read more than its key held
// is stored under the key its own reads give, so it replays on the next request of the same tree
// and environment; a read whose value moved misses, and a name never read never enters a key.

// readsWith is spec keyed again over what rs names, valued now: each variable from the job's
// environment, each file by content (absent as absent), each listing by its names, each readable
// key item by what the plan gave it. since, when set, is when the run started: a file changed
// after it is not keyed, and why says so. why is also set for a name the plan cannot value.
func (x *Executor) readsWith(pa *PlannedAction, spec action.Spec, rs *protocol.ExecReads, since time.Time) (out action.Spec, why string) {
	return x.readsWithMemo(pa, spec, rs, since, nil)
}

// readMemo holds what one lookup valued (file and listing tokens by path): the read sets of a
// key mostly name the same files, and within one lookup each is valued once. It is never kept
// past the lookup: a file an earlier action of the job writes is valued again by a later one.
type readMemo map[string]string

// readsWithMemo is readsWith, valuing each file and listing once through memo (nil: no memo).
func (x *Executor) readsWithMemo(pa *PlannedAction, spec action.Spec, rs *protocol.ExecReads, since time.Time, memo readMemo) (out action.Spec, why string) {
	inputs := map[string]string{}
	env := map[string]string{}
	for _, n := range rs.Env {
		if v, ok := x.opts.LookupEnv(n); ok {
			env[n] = action.EnvDigest(v)
		} else {
			env[n] = action.EnvUnset
		}
	}
	for _, f := range rs.Files {
		abs := filepath.Clean(f)
		tok, seen := memo["f\x00"+abs]
		if !seen {
			var mod time.Time
			tok, mod = readToken(abs)
			if !since.IsZero() && mod.After(since) {
				return action.Spec{}, keySpelling(pa, abs) + " changed while " + pa.ID + " ran"
			}
			if memo != nil {
				memo["f\x00"+abs] = tok
			}
		}
		inputs["read:"+keySpelling(pa, abs)] = tok
	}
	for _, d := range rs.Dirs {
		abs := filepath.Clean(d.Path)
		k := "d\x00" + abs + "\x00" + strings.Join(d.Except, "\x00")
		tok, seen := memo[k]
		if !seen {
			tok = listingToken(abs, d.Except)
			if memo != nil {
				memo[k] = tok
			}
		}
		inputs["listing:"+keySpelling(pa, abs)] = tok
	}
	for _, m := range rs.Material {
		i := slices.IndexFunc(pa.Key.Readable, func(k protocol.KeyItem) bool { return k.Name == m })
		if i < 0 {
			return action.Spec{}, "its run read key material " + m + " its plan did not give"
		}
		k := pa.Key.Readable[i]
		tok := k.Digest
		if k.Value != nil {
			tok = "value:" + *k.Value
		}
		inputs["readable:"+m] = tok
	}
	return spec.WithReads(inputs, env), ""
}

// readToken is a read file's token, its content's digest (absent, or unreadable), and when it
// was last modified (zero when it is not there).
func readToken(abs string) (string, time.Time) {
	readsValued.Add(1)
	fi, err := os.Stat(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return "absent", time.Time{}
	}
	if err != nil {
		return "unreadable", time.Time{}
	}
	d, _, err := digestPath(abs)
	if err != nil {
		return "unreadable", fi.ModTime()
	}
	return d, fi.ModTime()
}

// readsValued counts the read files valued (tests).
var readsValued atomic.Int64

// listings remembers listing tokens by directory and exception list while the directory's stamp
// holds and is past its racy window: an entry added or removed moves the stamp, so a lookup of an
// unchanged directory costs a stat.
var listings sync.Map // string -> stampedDigest

// listingsRead counts the directories listing tokens were read from (tests).
var listingsRead atomic.Int64

// listingToken is a directory's names, less except, as one digest; absent when it is not there.
func listingToken(abs string, except []string) string {
	key := abs + "\x00" + strings.Join(except, "\x00")
	st, fi, err := fstamp.Stat(abs)
	if err == nil && fi.IsDir() {
		if v, ok := listings.Load(key); ok && v.(stampedDigest).stamp == st {
			return v.(stampedDigest).digest
		}
	}
	tok := readListing(abs, except)
	if err == nil && fi.IsDir() && !st.Racy(time.Now(), windowOf(st)) {
		if after, _, err := fstamp.Stat(abs); err == nil && after == st {
			listings.Store(key, stampedDigest{stamp: st, digest: tok})
		}
	}
	return tok
}

// readListing is listingToken read from the directory.
func readListing(abs string, except []string) string {
	listingsRead.Add(1)
	es, err := os.ReadDir(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return "absent"
	}
	if err != nil {
		return "unreadable"
	}
	h := sha256.New()
	for _, e := range es { // ReadDir sorts by name
		if slices.Contains(except, e.Name()) {
			continue
		}
		h.Write([]byte(e.Name()))
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// keySpelling is a path as a read's name in a key: relative to the workspace root (or the member's
// directory) when under it, so a moved checkout keys alike; else absolute. Slashes either way.
func keySpelling(pa *PlannedAction, abs string) string {
	for _, base := range []string{pa.Root, pa.Dir} {
		if base == "" {
			continue
		}
		if rel, err := filepath.Rel(base, abs); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(abs)
}

// lookupReads looks the action up under each read set its stable key holds, newest first, valued
// now: the record and the spec it was stored under, or nil.
func (x *Executor) lookupReads(ctx context.Context, pa *PlannedAction, stable action.Spec, want action.Want) (*action.Record, action.Spec) {
	c := x.m.cfg.Cache
	want.LocalOnly = true // a read set's key is this host's alone
	sets := c.ReadSets(stable.Key)
	// The set that matched last is tried first: the shell a developer is in now.
	if v, ok := x.m.lastReads.Load(stable.Key); ok {
		for i, raw := range sets {
			if i > 0 && bytes.Equal(raw, v.([]byte)) {
				sets = append([]json.RawMessage{raw}, append(sets[:i:i], sets[i+1:]...)...)
				break
			}
		}
	}
	memo := readMemo{}
	for _, raw := range sets {
		var rs protocol.ExecReads
		if json.Unmarshal(raw, &rs) != nil || rs.Empty() {
			continue
		}
		spec, why := x.readsWithMemo(pa, stable, &rs, time.Time{}, memo)
		if why != "" {
			continue
		}
		if r, ok := c.Restorable(ctx, spec.Key, want); ok {
			x.m.lastReads.Store(stable.Key, []byte(raw))
			return r, spec
		}
	}
	return nil, action.Spec{}
}

// newestReadsKey is the key the newest read set of the stable key gives now, or the stable key
// itself when it holds none: what a test action's ledger is kept under before a run.
func (x *Executor) newestReadsKey(pa *PlannedAction, stable action.Spec) action.Spec {
	c := x.m.cfg.Cache
	if c == nil {
		return stable
	}
	for _, raw := range c.ReadSets(stable.Key) {
		var rs protocol.ExecReads
		if json.Unmarshal(raw, &rs) != nil || rs.Empty() {
			continue
		}
		if spec, why := x.readsWith(pa, stable, &rs, time.Time{}); why == "" {
			return spec
		}
	}
	return stable
}

// settleReads is the spec a run's result is stored under: the stable one when the run read
// nothing beyond it, else the key its reads give (valued now, the run having started at since),
// with the read set kept under the stable key. why says why the result may not be stored.
func (x *Executor) settleReads(pa *PlannedAction, stable action.Spec, rs *protocol.ExecReads, since time.Time) (action.Spec, string) {
	if rs.Empty() {
		return stable, ""
	}
	spec, why := x.readsWith(pa, stable, rs, since)
	if why != "" {
		return action.Spec{}, why
	}
	if c := x.m.cfg.Cache; c != nil {
		b, err := json.Marshal(normalReads(rs))
		if err == nil {
			err = c.AddReadSet(stable.Key, b)
		}
		if err != nil {
			return action.Spec{}, "its read set could not be kept: " + err.Error()
		}
	}
	return spec, ""
}

// normalReads is rs sorted and without repeats, so equal sets encode alike.
func normalReads(rs *protocol.ExecReads) protocol.ExecReads {
	uniq := func(s []string) []string {
		s = slices.Clone(s)
		slices.Sort(s)
		return slices.Compact(s)
	}
	out := protocol.ExecReads{Env: uniq(rs.Env), Files: uniq(rs.Files), Material: uniq(rs.Material)}
	for _, d := range rs.Dirs {
		out.Dirs = append(out.Dirs, protocol.ReadDir{Path: d.Path, Except: uniq(d.Except)})
	}
	slices.SortFunc(out.Dirs, func(a, b protocol.ReadDir) int { return strings.Compare(a.Path, b.Path) })
	out.Dirs = slices.CompactFunc(out.Dirs, func(a, b protocol.ReadDir) bool { return a.Path == b.Path })
	return out
}
