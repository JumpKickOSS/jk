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
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/filesum"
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
// key item by what the plan gave it, each interface input by its content. since, when set, is
// when the run started: a file changed after it is not keyed, and why says so. why is also set
// for a name the plan cannot value.
func (x *Executor) readsWith(pa *PlannedAction, spec action.Spec, rs *protocol.ExecReads, since time.Time) (out action.Spec, why string) {
	return x.readsValued(pa, spec, rs, since, nil, nil)
}

// readMemo holds what one lookup valued (file and listing tokens by path): the read sets of a
// key mostly name the same files, and within one lookup each is valued once. It is never kept
// past the lookup: a file an earlier action of the job writes is valued again by a later one.
type readMemo map[string]string

// readsWithMemo is readsWith, valuing each file and listing once through memo (nil: no memo).
func (x *Executor) readsWithMemo(pa *PlannedAction, spec action.Spec, rs *protocol.ExecReads, since time.Time, memo readMemo) (out action.Spec, why string) {
	return x.readsValued(pa, spec, rs, since, memo, nil)
}

// readsValued is readsWithMemo, a file in exempt keyed whenever it changed (its content is known
// to be what it was before the run).
func (x *Executor) readsValued(pa *PlannedAction, spec action.Spec, rs *protocol.ExecReads, since time.Time, memo readMemo, exempt map[string]bool) (out action.Spec, why string) {
	inputs := map[string]string{}
	env := map[string]string{}
	seal := x.envSeal()
	for _, n := range rs.Env {
		if v, ok := x.opts.LookupEnv(n); ok {
			env[n] = seal.Seal(n, v)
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
			if !since.IsZero() && mod.After(since) && !exempt[abs] {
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
		tok := itemText(k)
		if sealed(k) {
			tok = seal.Seal("readable:"+k.Name, tok)
		}
		inputs["readable:"+m] = tok
	}
	for _, n := range rs.Inputs {
		tok, ok := x.interfaceContent(pa, n)
		if !ok {
			return action.Spec{}, "its run read the content of input " + n + ", which its plan does not take by interface"
		}
		inputs["content:"+n] = tok
	}
	return spec.WithReads(inputs, env), ""
}

// interfaceContent is the content digest of the input pa takes by interface under name.
func (x *Executor) interfaceContent(pa *PlannedAction, name string) (string, bool) {
	for _, in := range pa.Inputs {
		if in.Interface && in.Name == name {
			x.mu.Lock()
			o, ok := x.results[in.Action][in.Output]
			x.mu.Unlock()
			return o.Content, ok
		}
	}
	return "", false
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
var listings sync.Map // string -> filesum.Entry

// listingsRead counts the directories listing tokens were read from (tests).
var listingsRead atomic.Int64

// listingToken is a directory's names, less except, as one digest; absent when it is not there.
func listingToken(abs string, except []string) string {
	key := abs + "\x00" + strings.Join(except, "\x00")
	taken := time.Now() // before the stat: a slow listing is no reason to trust its stamp
	st, fi, err := fstamp.Stat(abs)
	if err == nil && fi.IsDir() {
		if v, ok := listings.Load(key); ok && v.(filesum.Entry).Stamp == st {
			return v.(filesum.Entry).Digest
		}
	}
	tok := readListing(abs, except)
	if err == nil && fi.IsDir() && !st.Racy(taken, filesum.WindowOf(st)) {
		if after, _, err := fstamp.Stat(abs); err == nil && after == st {
			listings.Store(key, filesum.Entry{Stamp: st, Digest: tok})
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
// now: the record and the spec it was stored under, or nil. remoteOnly skips this disk's sets
// (a test action, whose newest run here answers alone: lookupNewest). This disk's sets are tried on this
// disk first; then, with a remote tier, every candidate key at once (this disk's sets and the
// ones the tier keeps for the stable key, valued here) in one remote lookup. A set the tier gave
// that matched is kept here.
func (x *Executor) lookupReads(ctx context.Context, pa *PlannedAction, stable action.Spec, want action.Want, remoteOnly bool) (*action.Record, action.Spec) {
	c := x.m.cfg.Cache
	local := want
	local.LocalOnly = true
	var sets []json.RawMessage
	if !remoteOnly {
		sets = c.ReadSets(stable.Key)
	}
	// The set that matched last is tried first: the shell a developer is in now.
	if v, ok := x.m.lastReads.Load(stable.Key); ok {
		for i, raw := range sets {
			if i > 0 && bytes.Equal(raw, v.([]byte)) {
				sets = append([]json.RawMessage{raw}, append(sets[:i:i], sets[i+1:]...)...)
				break
			}
		}
	}
	type candidate struct {
		spec   action.Spec
		raw    []byte
		remote bool
	}
	var cands []candidate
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
		if r, ok := c.Restorable(ctx, spec.Key, local); ok {
			x.m.lastReads.Store(stable.Key, []byte(raw))
			return r, spec
		}
		if _, ok := x.toShared(pa, &rs); ok { // else its key says a value of this machine's
			cands = append(cands, candidate{spec: spec, raw: raw})
		}
	}
	if !c.HasRemote() || want.LocalOnly {
		return nil, action.Spec{}
	}
	for _, shared := range c.RemoteReadSets(ctx, stable.Key) {
		rs, why := x.fromShared(pa, shared)
		if why != "" {
			x.m.logf("action %s: a remote read set refused: %s", pa.ID, why)
			continue
		}
		raw, err := json.Marshal(normalReads(rs))
		if err != nil || slices.ContainsFunc(sets, func(s json.RawMessage) bool { return bytes.Equal(s, raw) }) {
			continue
		}
		spec, why := x.readsWithMemo(pa, stable, rs, time.Time{}, memo)
		if _, ok := x.toShared(pa, rs); why != "" || !ok {
			continue
		}
		cands = append(cands, candidate{spec: spec, raw: raw, remote: true})
	}
	if len(cands) == 0 {
		return nil, action.Spec{}
	}
	keys := make([]action.Key, len(cands))
	for i, cd := range cands {
		keys[i] = cd.spec.Key
	}
	r, i := c.RestorableAmong(ctx, keys, want)
	if r == nil {
		return nil, action.Spec{}
	}
	if cands[i].remote {
		if err := c.AddReadSet(stable.Key, cands[i].raw); err != nil {
			x.m.logf("action %s: a remote read set not kept: %v", pa.ID, err)
		}
	}
	x.m.lastReads.Store(stable.Key, cands[i].raw)
	return r, cands[i].spec
}

// readsBase is the directory a shared read set's paths are relative to: the workspace root, or
// the member's directory without one.
func readsBase(pa *PlannedAction) string {
	if pa.Root != "" {
		return pa.Root
	}
	return pa.Dir
}

// toShared is rs (as a run reported it, paths absolute) as it may leave the machine: paths
// relative to readsBase, as JSON. ok is false when it may not: a path outside the workspace
// (it names this machine, and keys alike nowhere else), a variable that is a credential
// (secrets.Set.Credential), a variable set in the job with no key seed in force (its value would enter the shared key as a plain digest, which a reader of the store could
// search for a short value: action.EnvSeal), or a set over action.MaxSharedReadSet.
func (x *Executor) toShared(pa *PlannedAction, rs *protocol.ExecReads) ([]byte, bool) {
	base := readsBase(pa)
	if base == "" {
		return nil, false
	}
	rel := func(abs string) (string, bool) {
		r, err := filepath.Rel(base, filepath.Clean(abs))
		if err != nil || !filepath.IsLocal(r) && r != "." {
			return "", false
		}
		return filepath.ToSlash(r), true
	}
	for _, k := range pa.Key.Readable {
		if sealed(k) && slices.Contains(rs.Material, k.Name) {
			return nil, false // the plan knows whose values it holds, a read set names no variable for it
		}
	}
	out := protocol.ExecReads{Material: rs.Material, Inputs: rs.Inputs}
	seal := x.envSeal()
	for _, n := range rs.Env {
		if x.opts.Secrets.Credential(n) {
			return nil, false
		}
		if _, set := x.opts.LookupEnv(n); set && seal == nil {
			return nil, false
		}
		out.Env = append(out.Env, n)
	}
	for _, f := range rs.Files {
		r, ok := rel(f)
		if !ok {
			return nil, false
		}
		out.Files = append(out.Files, r)
	}
	for _, d := range rs.Dirs {
		r, ok := rel(d.Path)
		if !ok {
			return nil, false
		}
		out.Dirs = append(out.Dirs, protocol.ReadDir{Path: r, Except: d.Except})
	}
	b, err := json.Marshal(normalReads(&out))
	if err != nil || len(b) > action.MaxSharedReadSet {
		return nil, false
	}
	return b, true
}

// fromShared is a read set the remote tier gave, checked as untrusted and with its paths made
// absolute under readsBase; why says why it is refused. Its names are what toShared lets leave a
// machine: a path that leaves the workspace, or a variable toShared keeps home, is refused, so a
// set the store altered cannot make this machine key a lookup on a secret or a file outside it.
func (x *Executor) fromShared(pa *PlannedAction, shared []byte) (*protocol.ExecReads, string) {
	var rs protocol.ExecReads
	if err := json.Unmarshal(shared, &rs); err != nil {
		return nil, "not a read set: " + err.Error()
	}
	if rs.Empty() {
		return nil, "an empty read set"
	}
	base := readsBase(pa)
	if base == "" {
		return nil, "no workspace to read it in"
	}
	abs := func(p string) (string, bool) {
		if p == "" || strings.Contains(p, "\\") || path.Clean(p) != p || p != "." && !filepath.IsLocal(filepath.FromSlash(p)) {
			return "", false
		}
		return filepath.Join(base, filepath.FromSlash(p)), true
	}
	out := protocol.ExecReads{Material: rs.Material, Inputs: rs.Inputs}
	for _, n := range rs.Env {
		if n == "" || strings.ContainsAny(n, "=\x00") || x.opts.Secrets.Credential(n) {
			return nil, "it names the variable " + strconv.Quote(n)
		}
		out.Env = append(out.Env, n)
	}
	for _, f := range rs.Files {
		a, ok := abs(f)
		if !ok {
			return nil, "it names the path " + strconv.Quote(f)
		}
		out.Files = append(out.Files, a)
	}
	for _, d := range rs.Dirs {
		a, ok := abs(d.Path)
		if !ok {
			return nil, "it names the path " + strconv.Quote(d.Path)
		}
		out.Dirs = append(out.Dirs, protocol.ReadDir{Path: a, Except: d.Except})
	}
	return &out, ""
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
func (x *Executor) settleReads(ctx context.Context, pa *PlannedAction, stable action.Spec, rs *protocol.ExecReads, since time.Time, exempt map[string]bool) (action.Spec, string) {
	if rs.Empty() {
		return stable, ""
	}
	spec, why := x.readsValued(pa, stable, rs, since, nil, exempt)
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
		// A set fit to leave the machine goes to the remote tier, and the result with it.
		if shared, ok := x.toShared(pa, rs); ok && !stable.HostOnly {
			spec.HostOnly = false
			c.ShareReadSet(ctx, stable.Key, shared)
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
	out := protocol.ExecReads{Env: uniq(rs.Env), Files: uniq(rs.Files), Material: uniq(rs.Material), Inputs: uniq(rs.Inputs)}
	for _, d := range rs.Dirs {
		out.Dirs = append(out.Dirs, protocol.ReadDir{Path: d.Path, Except: uniq(d.Except)})
	}
	slices.SortFunc(out.Dirs, func(a, b protocol.ReadDir) int { return strings.Compare(a.Path, b.Path) })
	out.Dirs = slices.CompactFunc(out.Dirs, func(a, b protocol.ReadDir) bool { return a.Path == b.Path })
	return out
}
