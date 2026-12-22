package action

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
)

// ReadRefresh is how old a record's mtime may grow before a hit refreshes it: the window a
// reused blob is refreshed in, so a record in use always looks younger than the prune's grace.
const ReadRefresh = cas.ReuseRefresh

var (
	// ErrNoOutputs refuses to record an action that produced no file: a hit would restore an
	// empty tree. A check whose whole result is "clean" records a verdict instead.
	ErrNoOutputs = errors.New("action cache: no outputs to record")
	// ErrNotAdmitted: the admission hook refused the store (the cache volume is nearly full).
	ErrNotAdmitted = errors.New("action cache: store not admitted")
	// ErrOutputChanged: an output's bytes changed while it was being stored.
	ErrOutputChanged = errors.New("action cache: output changed while it was stored")
)

// Cache is the action cache: key to record to outputs in the CAS, plus a task to key pointer.
// It is safe for concurrent use, and several processes may share one root.
type Cache struct {
	local   *LocalBackend
	remote  Backend
	host    string
	now     func() time.Time
	admit   func(bytes int64) bool
	logf    func(format string, args ...any)
	mode    cas.Mode
	extra   []*cas.Store
	lanes   int
	remMiss sync.Map // Key -> struct{}: remote misses already asked this Cache's lifetime
	slots   sync.Map // stable Key -> map[Key][]byte: read-set slots a remote miss answered, until taken
	nslots  atomic.Int64
	up      *uploader // WithUploads; nil uploads nothing
	seed    seedState

	hits, misses, refused, torn, remoteHits, remoteErrors, stored, restored atomic.Int64
}

// Option configures a Cache.
type Option func(*Cache)

// WithRemote adds a second tier, asked after the local disk misses.
func WithRemote(b Backend) Option { return func(c *Cache) { c.remote = b } }

// WithExtraStores adds stores a blob may also be found in (an artifact store blobs were promoted
// to). Restores read from them; stores always write to the cache's own CAS.
func WithExtraStores(s ...*cas.Store) Option {
	return func(c *Cache) { c.extra = append(c.extra, s...) }
}

// WithClock sets the clock records are dated and aged by.
func WithClock(now func() time.Time) Option { return func(c *Cache) { c.now = now } }

// WithHost sets the platform records name as their HOST (HostPlatform by default).
func WithHost(platform string) Option { return func(c *Cache) { c.host = platform } }

// WithAdmit sets a hook asked with the bytes a store would add; false refuses the store with
// ErrNotAdmitted.
func WithAdmit(admit func(bytes int64) bool) Option { return func(c *Cache) { c.admit = admit } }

// WithLogger receives the cache's warnings (a refused record, an unreachable remote).
func WithLogger(logf func(format string, args ...any)) Option {
	return func(c *Cache) { c.logf = logf }
}

// WithMaterializeMode sets how restores lay blobs down (cas.CloneOrCopy by default).
func WithMaterializeMode(m cas.Mode) Option { return func(c *Cache) { c.mode = m } }

// New opens the action cache whose records live under root and whose blobs live in store.
func New(root string, store *cas.Store, opts ...Option) (*Cache, error) {
	c := &Cache{
		host:  HostPlatform(),
		now:   time.Now,
		logf:  func(string, ...any) {},
		lanes: 16,
	}
	for _, o := range opts {
		o(c)
	}
	local, err := NewLocalBackend(root, store, c.extra...)
	if err != nil {
		return nil, err
	}
	c.local = local
	return c, nil
}

// Local is the cache's local backend.
func (c *Cache) Local() *LocalBackend { return c.local }

// Stats counts what a cache has done since it was opened.
type Stats struct {
	Hits, Misses, Refused, Torn, RemoteHits, RemoteErrors, Stored, Restored int64
}

// Stats returns the counters.
func (c *Cache) Stats() Stats {
	return Stats{
		Hits: c.hits.Load(), Misses: c.misses.Load(), Refused: c.refused.Load(), Torn: c.torn.Load(),
		RemoteHits: c.remoteHits.Load(), RemoteErrors: c.remoteErrors.Load(),
		Stored: c.stored.Load(), Restored: c.restored.Load(),
	}
}

// Want says which records a reader takes.
type Want struct {
	// Accept decides whether a record serves this reader (its toolchains, its producer); nil
	// takes any. Applied to local and remote records alike.
	Accept func(*Record) bool
	// Toolchains the reader runs: when the latest record under a key is not accepted, the
	// record made by exactly these is tried next, then every other the key holds.
	Toolchains []Toolchain
	// Platform the outputs will run on. A remote record whose TARGET names another is a miss.
	// Empty means this host.
	Platform string
	// LocalOnly leaves the remote tier out: the key leads nowhere but this host (a key over a
	// read set, WithReads, whose record is never shared).
	LocalOnly bool
}

func (w Want) accepts(r *Record) bool { return w.Accept == nil || w.Accept(r) }

func (c *Cache) platform(w Want) string {
	if w.Platform != "" {
		return w.Platform
	}
	return c.host
}

// Lookup returns the record for key that want accepts, or nil on a miss: the local disk's, else
// the remote tier's. A record that does not parse, or names another key, or holds an unsafe path,
// is a miss, and a local one is deleted so the next real run's store is what the key names. A
// hit marks the record read, so the prune ranks it by last use. Lookup does not check that the
// blobs are present; Restorable does.
func (c *Cache) Lookup(ctx context.Context, key Key, want Want) (*Record, error) {
	r, err := c.lookupLocal(key, want)
	if err != nil || r != nil {
		if r != nil {
			c.hits.Add(1)
		}
		return r, err
	}
	if want.LocalOnly {
		c.misses.Add(1)
		return nil, nil
	}
	if r := c.lookupRemote(ctx, key, want); r != nil {
		c.hits.Add(1)
		return r, nil
	}
	c.misses.Add(1)
	return nil, nil
}

// Restorable returns the record for key when a restore of it would succeed: every blob it names
// is on this disk, or the remote tier holds the record whole. A record whose payload was pruned
// is a miss. The forecast and every step's check ask this one question, so a prediction never
// calls a hit the restore then refuses.
func (c *Cache) Restorable(ctx context.Context, key Key, want Want) (*Record, bool) {
	r, ok := c.restorable(ctx, key, want)
	if ok {
		c.hits.Add(1)
	} else {
		c.misses.Add(1)
	}
	return r, ok
}

// Fetch returns the record for key with every blob it names on this disk, fetched from the remote
// tier when want allows: for a reader that is not a build step, so it counts no hit or miss.
func (c *Cache) Fetch(ctx context.Context, key Key, want Want) (*Record, bool) {
	r, ok := c.restorable(ctx, key, want)
	if !ok || !c.fetchMissing(ctx, r) {
		return nil, false
	}
	return r, true
}

func (c *Cache) restorable(ctx context.Context, key Key, want Want) (*Record, bool) {
	r, err := c.lookupLocal(key, want)
	if err == nil && r != nil && len(c.local.missing(r)) == 0 {
		return r, true
	}
	if want.LocalOnly {
		return nil, false
	}
	if r := c.lookupRemote(ctx, key, want); r != nil {
		return r, true
	}
	return nil, false
}

func (c *Cache) lookupLocal(key Key, want Want) (*Record, error) {
	latest := c.local.RecordPath(key)
	r, err := c.readLocal(latest, key)
	if err != nil || r == nil {
		return nil, err
	}
	if want.accepts(r) {
		c.markRead(latest)
		return r, nil
	}
	tried := map[string]bool{}
	if len(want.Toolchains) > 0 {
		p := c.local.VariantPath(key, want.Toolchains)
		tried[p] = true
		if v, err := c.readLocal(p, key); err == nil && v != nil && want.accepts(v) {
			c.markRead(p)
			return v, nil
		}
	}
	for _, p := range c.local.variants(key) {
		if tried[p] {
			continue
		}
		if v, err := c.readLocal(p, key); err == nil && v != nil && want.accepts(v) {
			c.markRead(p)
			return v, nil
		}
	}
	return nil, nil
}

// readLocal reads and parses one local record file; a torn or refused one is discarded.
func (c *Cache) readLocal(path string, key Key) (*Record, error) {
	data, err := readFile(path)
	if err != nil || data == nil {
		return nil, err
	}
	r, err := Parse(data, key)
	if err != nil {
		if errors.Is(err, ErrRefused) {
			c.refused.Add(1)
			c.logf("jk: action record refused; rebuilding: key=%s cause=%v", key, err)
		} else {
			c.torn.Add(1)
		}
		c.local.discard(path)
		return nil, nil
	}
	return r, nil
}

func (c *Cache) markRead(path string) {
	fi, err := os.Stat(path)
	if err != nil {
		return
	}
	if now := c.now(); now.Sub(fi.ModTime()) >= ReadRefresh {
		os.Chtimes(path, now, now) // a ranking hint, never correctness
	}
}

// lookupRemote asks the remote tier. A record refused here is a miss for this cache and stays
// where it is. One whose blobs are all on this disk already (a verdict, a marker) is kept here
// at once, so the next lookup finds it locally. The same lookup asks for the key's shared read
// sets (ReadSetSlot): a miss here is followed by a read-set lookup (RemoteReadSets), which then
// costs no round trip of its own.
func (c *Cache) lookupRemote(ctx context.Context, key Key, want Want) *Record {
	if c.remote == nil {
		return nil
	}
	if _, missed := c.remMiss.Load(key); missed {
		return nil
	}
	lookup := Lookup{Keys: append([]Key{key}, slotKeys(key)...), Platform: c.platform(want)}
	if len(want.Toolchains) > 0 {
		lookup.Accept = map[Key]Accept{key: {Toolchains: want.Toolchains}}
	}
	texts, err := c.remote.Records(ctx, lookup)
	if err != nil {
		c.remoteErrors.Add(1)
		c.logf("jk: remote cache %s unreachable: %v", c.remote.Name(), err)
		return nil
	}
	r := c.takeRemote(key, texts, want)
	if r == nil {
		c.stashSlots(key, texts)
	}
	return r
}

// takeRemote is the record texts holds for key, parsed as untrusted and checked against want, or
// nil. A key absent from texts, or whose record is refused, is remembered as a remote miss.
func (c *Cache) takeRemote(key Key, texts map[Key][]byte, want Want) *Record {
	text, ok := texts[key]
	if !ok {
		c.remMiss.Store(key, struct{}{})
		return nil
	}
	r, err := Parse(text, key)
	if err == nil && r.Writes == WritesReadSet {
		err = refused("a read set is not a result")
	}
	if err != nil {
		c.refused.Add(1)
		c.logf("jk: remote action record refused: key=%s cause=%v", key, err)
		c.remMiss.Store(key, struct{}{})
		return nil
	}
	if !want.accepts(r) || !forPlatform(r.Target, c.platform(want)) {
		// Made by toolchains or for a platform this reader does not take: the store keeps it for
		// readers it suits.
		return nil
	}
	if len(c.local.missing(r)) == 0 {
		if err := c.adopt(r); err != nil {
			c.logf("jk: remote record not kept locally: key=%s cause=%v", key, err)
		}
	}
	c.remoteHits.Add(1)
	return r
}

// RestorableAmong is Restorable over candidate keys in order (the keys a stable key's read sets
// give): the first this disk holds whole, else the first the remote tier holds, all asked in one
// lookup. i is the key's index, -1 on a miss.
func (c *Cache) RestorableAmong(ctx context.Context, keys []Key, want Want) (*Record, int) {
	for i, k := range keys {
		if r, err := c.lookupLocal(k, want); err == nil && r != nil && len(c.local.missing(r)) == 0 {
			c.hits.Add(1)
			return r, i
		}
	}
	if want.LocalOnly || c.remote == nil {
		c.misses.Add(1)
		return nil, -1
	}
	var ask []Key
	for _, k := range keys {
		if _, missed := c.remMiss.Load(k); !missed {
			ask = append(ask, k)
		}
	}
	if len(ask) == 0 {
		c.misses.Add(1)
		return nil, -1
	}
	lookup := Lookup{Keys: ask, Platform: c.platform(want)}
	if len(want.Toolchains) > 0 {
		lookup.Accept = map[Key]Accept{}
		for _, k := range ask {
			lookup.Accept[k] = Accept{Toolchains: want.Toolchains}
		}
	}
	texts, err := c.remote.Records(ctx, lookup)
	if err != nil {
		c.remoteErrors.Add(1)
		c.logf("jk: remote cache %s unreachable: %v", c.remote.Name(), err)
		c.misses.Add(1)
		return nil, -1
	}
	for i, k := range keys {
		if !slices.Contains(ask, k) {
			continue
		}
		if r := c.takeRemote(k, texts, want); r != nil {
			c.hits.Add(1)
			return r, i
		}
	}
	c.misses.Add(1)
	return nil, -1
}

// forPlatform: outputs for target may be used on platform when the record names no target, or
// names this one exactly. A target this jk cannot compare is never taken, so the rule errs
// towards a rebuild.
func forPlatform(target, platform string) bool { return target == "" || target == platform }

// adopt keeps a remote record on this disk, its blobs already here, and points its task at it
// when no record made here does yet.
func (c *Cache) adopt(r *Record) error {
	text, err := r.MarshalText()
	if err != nil {
		return err
	}
	if err := c.putLatest(r, text); err != nil {
		return err
	}
	if _, err := os.Stat(c.local.TaskPath(r.Task)); errors.Is(err, fs.ErrNotExist) {
		return c.PointAt(r)
	}
	return nil
}

// fetchMissing fetches, verified, the blobs of r this disk lacks from the remote tier and keeps
// the record here. False when there is no tier or a blob did not arrive.
func (c *Cache) fetchMissing(ctx context.Context, r *Record) bool {
	missing := c.local.missing(r)
	if len(missing) == 0 {
		return true
	}
	if c.remote == nil {
		return false
	}
	want := map[cas.Digest]int64{}
	sizes := r.Blobs()
	for _, d := range missing {
		want[d] = sizes[d]
	}
	err := c.remote.Fetch(ctx, want, func(d cas.Digest, rd io.Reader) error {
		_, err := c.local.store.PutVerified(rd, d)
		return err
	})
	if err != nil {
		c.remoteErrors.Add(1)
		c.logf("jk: remote blobs not fetched: key=%s cause=%v", r.Key, err)
		return false
	}
	if len(c.local.missing(r)) > 0 {
		return false
	}
	if err := c.adopt(r); err != nil {
		c.logf("jk: remote record not kept locally: key=%s cause=%v", r.Key, err)
	}
	return true
}

// LastFor returns the record task's pointer names, or nil.
func (c *Cache) LastFor(ctx context.Context, task string) (*Record, error) {
	key, ok, err := c.PointerOf(task)
	if err != nil || !ok {
		return nil, err
	}
	return c.Lookup(ctx, key, Want{})
}

// PointerOf returns the key task's pointer names, reading no record; ok false when it names none.
func (c *Cache) PointerOf(task string) (key Key, ok bool, err error) {
	data, err := readFile(c.local.TaskPath(task))
	if err != nil || data == nil {
		return Key{}, false, err
	}
	key, err = ParseKey(strings.TrimSpace(string(data)))
	if err != nil {
		return Key{}, false, nil // a torn or blank pointer is a miss
	}
	return key, true, nil
}

// PointAt points r's task at r: after a restore laid its outputs down, LastFor names what is on
// disk rather than the last record a run stored. A pointer that already names r is left as it is:
// every hit of a no-op build points its task again, and reading the pointer costs one open where
// replacing it costs a staged write and a rename (five opens on Windows).
func (c *Cache) PointAt(r *Record) error {
	if k, ok, err := c.PointerOf(r.Task); err == nil && ok && k == r.Key {
		return nil
	}
	return c.local.writeAt(c.local.TaskPath(r.Task), []byte(r.Key.String()+"\n"))
}

// --- storing ---------------------------------------------------------------------------------

// StoreOptions tune StoreTree.
type StoreOptions struct {
	// Exclude names files under the output directory (relative, /-separated) that are not
	// outputs: freshness stamps, a tool's scratch directory.
	Exclude func(rel string) bool
}

// StoreTree records every regular file under outDir as the outputs of spec's action: each is put
// in the CAS, then the record, then the task pointer. An action that produced no file is refused
// with ErrNoOutputs. Symbolic links are not outputs.
func (c *Cache) StoreTree(ctx context.Context, spec Spec, outDir string, opt StoreOptions) (*Record, error) {
	if real, err := osfile.EvalLinks(outDir); err == nil {
		outDir = real // a linked output directory is walked as the tree it names
	}
	var files []string
	err := filepath.WalkDir(outDir, func(path string, de fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && path == outDir {
				return filepath.SkipAll
			}
			return err
		}
		if !de.Type().IsRegular() || cas.IsStagingName(de.Name()) {
			return nil
		}
		rel, err := filepath.Rel(outDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if opt.Exclude != nil && opt.Exclude(rel) {
			return nil
		}
		files = append(files, rel)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, ErrNoOutputs
	}
	outputs, execs, err := c.deposit(ctx, outDir, files)
	if err != nil {
		return nil, err
	}
	return c.storeRecord(ctx, WritesOutputs, spec, outputs, execs, true)
}

// StoreFiles records files (paths under baseDir) as the outputs of spec's action, each named by
// its path relative to baseDir. Every file must exist: a record of fewer would restore a short
// set under a key that promises all of it.
func (c *Cache) StoreFiles(ctx context.Context, spec Spec, baseDir string, files []string) (*Record, error) {
	if len(files) == 0 {
		return nil, ErrNoOutputs
	}
	rels := make([]string, 0, len(files))
	for _, f := range files {
		fi, err := os.Lstat(f)
		if err != nil || !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("action cache: not recording an action whose output was not written: %s", f)
		}
		rel, err := filepath.Rel(baseDir, f)
		if err != nil || !IsSafeRelative(filepath.ToSlash(rel)) {
			return nil, fmt.Errorf("action cache: output %s is not under %s", f, baseDir)
		}
		rels = append(rels, filepath.ToSlash(rel))
	}
	outputs, execs, err := c.deposit(ctx, baseDir, rels)
	if err != nil {
		return nil, err
	}
	return c.storeRecord(ctx, WritesOutputs, spec, outputs, execs, true)
}

// StoreMixed records outputs that live in several places: files (record name to path on disk,
// each hashed and put in the CAS as StoreFiles does) and blobs already in the CAS (record name to
// digest: an archive the caller stored). Names are the record's, safe relative paths; a file's
// executable bit is kept. Nothing given is ErrNoOutputs.
func (c *Cache) StoreMixed(ctx context.Context, spec Spec, files map[string]string, blobs map[string]cas.Digest) (*Record, error) {
	if len(files)+len(blobs) == 0 {
		return nil, ErrNoOutputs
	}
	rels := make([]string, 0, len(files))
	for rel, p := range files {
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() {
			return nil, fmt.Errorf("action cache: not recording an action whose output was not written: %s", p)
		}
		if !IsSafeRelative(rel) {
			return nil, fmt.Errorf("action cache: output name %q is not a safe relative path", rel)
		}
		rels = append(rels, rel)
	}
	slices.Sort(rels)
	paths := make([]string, len(rels))
	for i, rel := range rels {
		paths[i] = files[rel]
	}
	outputs, execs, err := c.depositPaths(ctx, rels, paths)
	if err != nil {
		return nil, err
	}
	for rel, d := range blobs {
		if !IsSafeRelative(rel) {
			return nil, fmt.Errorf("action cache: output name %q is not a safe relative path", rel)
		}
		_, info, ok := c.local.blobInfo(d)
		if !ok {
			return nil, fmt.Errorf("%w: output %s names %s", cas.ErrNotFound, rel, d)
		}
		outputs[rel] = BlobOutput(d, info.Size)
	}
	return c.storeRecord(ctx, WritesOutputs, spec, outputs, execs, true)
}

// StoreOutputs records outputs already in the CAS (a writer that stored them while the action
// ran). Every blob must be in the cache's store or an extra store.
func (c *Cache) StoreOutputs(ctx context.Context, spec Spec, outputs map[string]cas.Digest, exec []string) (*Record, error) {
	if len(outputs) == 0 {
		return nil, ErrNoOutputs
	}
	outs := map[string]Output{}
	for rel, d := range outputs {
		_, info, ok := c.local.blobInfo(d)
		if !ok {
			return nil, fmt.Errorf("%w: output %s names %s", cas.ErrNotFound, rel, d)
		}
		outs[rel] = BlobOutput(d, info.Size)
	}
	return c.storeRecord(ctx, WritesOutputs, spec, outs, exec, false)
}

// StoreVerdict records that an action succeeded and produced nothing: a check whose whole result
// is that these inputs are clean. A separate call rather than an empty StoreTree, so the caller
// asserts there is nothing to restore.
func (c *Cache) StoreVerdict(ctx context.Context, spec Spec) (*Record, error) {
	return c.storeRecord(ctx, WritesVerdict, spec, map[string]Output{}, nil, false)
}

// StoreMarkers records a suite's outcome as marker scalars: a WritesTestMarker of counts or a
// WritesLedger of per-container outcomes. The writes word is what keeps a red one on this
// machine.
func (c *Cache) StoreMarkers(ctx context.Context, writes Writes, spec Spec, markers map[string]string) (*Record, error) {
	if writes != WritesTestMarker && writes != WritesLedger {
		return nil, fmt.Errorf("action cache: %q is not a marker kind", writes)
	}
	outs := map[string]Output{}
	for k, v := range markers {
		outs[k] = MarkerOutput(v)
	}
	return c.storeRecord(ctx, writes, spec, outs, nil, false)
}

// StoreAlias stores the record held under from again under spec's key: the same outputs,
// executables and words. Nothing is stored (nil, nil) when from holds no record, so an alias
// never names outputs the cache does not have.
func (c *Cache) StoreAlias(ctx context.Context, from Key, spec Spec) (*Record, error) {
	r, err := c.lookupLocal(from, Want{})
	if err != nil || r == nil {
		return nil, err
	}
	if spec.Said == nil {
		spec.Said = r.Said
	}
	return c.storeRecord(ctx, WritesAlias, spec, r.Outputs, r.Exec, false)
}

// deposit hashes and stores every file, in parallel lanes for a wide tree, and joins them all
// before the caller writes the record: a record naming a blob that is not on disk would not be
// recoverable by re-running.
func (c *Cache) deposit(ctx context.Context, dir string, rels []string) (map[string]Output, []string, error) {
	paths := make([]string, len(rels))
	for i, rel := range rels {
		paths[i] = filepath.Join(dir, filepath.FromSlash(rel))
	}
	return c.depositPaths(ctx, rels, paths)
}

// depositPaths is deposit with each output's path given: rels[i] is stored from paths[i].
func (c *Cache) depositPaths(ctx context.Context, rels, paths []string) (map[string]Output, []string, error) {
	type result struct {
		out  Output
		exec bool
	}
	results := make([]result, len(rels))
	var total atomic.Int64
	if c.admit != nil {
		for _, path := range paths {
			if fi, err := os.Stat(path); err == nil {
				total.Add(fi.Size())
			}
		}
		if !c.admit(total.Load()) {
			return nil, nil, ErrNotAdmitted
		}
	}
	err := parallel(ctx, len(rels), c.lanes, func(i int) error {
		path := paths[i]
		fi, err := os.Stat(path)
		if err != nil {
			return err
		}
		d, size, err := cas.SumFile(path)
		if err != nil {
			return err
		}
		// Hash first: on a warm rebuild most outputs are already stored and cost no copy.
		if _, ok := c.local.store.ReuseSize(d, size); !ok {
			info, err := c.local.store.PutFile(path)
			if err != nil {
				return err
			}
			if info.Digest != d {
				return fmt.Errorf("%w: %s", ErrOutputChanged, rels[i])
			}
		}
		results[i] = result{out: BlobOutput(d, size), exec: runtime.GOOS != "windows" && fi.Mode().Perm()&0o111 != 0}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	outputs := make(map[string]Output, len(rels))
	var execs []string
	for i, rel := range rels {
		outputs[rel] = results[i].out
		if results[i].exec {
			execs = append(execs, rel)
		}
	}
	return outputs, execs, nil
}

// storeRecord is the store every path funnels through: the record, its toolchain variant, then
// the task pointer.
func (c *Cache) storeRecord(ctx context.Context, writes Writes, spec Spec, outputs map[string]Output, exec []string, admitted bool) (*Record, error) {
	if spec.Key.IsZero() {
		return nil, errors.New("action cache: spec has no key")
	}
	if c.admit != nil && !admitted {
		var n int64
		for _, o := range outputs {
			if o.IsBlob() && o.Size > 0 {
				n += o.Size
			}
		}
		if n > 0 && !c.admit(n) {
			return nil, ErrNotAdmitted
		}
	}
	r := &Record{
		Task:       spec.Task,
		Key:        spec.Key,
		Kind:       spec.Kind,
		Writes:     writes,
		Created:    c.now().UTC().Truncate(time.Second),
		Producer:   spec.Producer,
		Host:       c.host,
		Toolchains: slices.Clone(spec.Toolchains),
		Target:     spec.Target,
		Wall:       spec.Wall,
		HostOnly:   spec.HostOnly,
		ReadsOf:    spec.ReadsOf,
		Derived:    derived(spec.Derived, outputs),
		Inputs:     cloneMap(spec.Inputs),
		Env:        cloneMap(spec.Env),
		Outputs:    outputs,
		Exec:       slices.Clone(exec),
		Said:       slices.Clone(spec.Said),
	}
	slices.Sort(r.Exec)
	r.Exec = slices.Compact(r.Exec)
	text, err := r.MarshalText()
	if err != nil {
		return nil, err
	}
	// Key before pointer, each an atomic replace: a concurrent reader never sees a torn file,
	// and either half landing alone is a miss, never a wrong hit.
	if err := c.publish(r, text); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, fs.ErrPermission) {
			// A reader held a name for longer than the replace retried. The step already
			// succeeded and its outputs are stored; failing it now would cost this build a step
			// for a race it did not cause. The next build misses and stores again.
			c.logf("jk: action-cache record not published, a reader held the name: key=%s task=%s", r.Key, r.Task)
			return r, nil
		}
		return nil, err
	}
	c.stored.Add(1)
	c.up.offer(ctx, r)
	return r, nil
}

func (c *Cache) publish(r *Record, text []byte) error {
	if err := c.putLatest(r, text); err != nil {
		return err
	}
	return c.PointAt(r)
}

// putLatest makes text the latest record of r's key. A latest record made by other toolchains is
// kept first as their variant, with its last-use time, so one key holds one record per toolchain
// set; r's own variant, which the new latest supersedes, goes.
func (c *Cache) putLatest(r *Record, text []byte) error {
	latest := c.local.RecordPath(r.Key)
	mine := slices.Clone(r.Toolchains)
	sortToolchains(mine)
	if fi, err := os.Stat(latest); err == nil {
		if old, err := readFile(latest); err == nil && old != nil {
			if prev, err := Parse(old, r.Key); err == nil && len(prev.Toolchains) > 0 && !slices.Equal(prev.Toolchains, mine) {
				vp := c.local.VariantPath(r.Key, prev.Toolchains)
				if err := c.local.writeAt(vp, old); err != nil {
					return err
				}
				os.Chtimes(vp, fi.ModTime(), fi.ModTime())
			}
		}
	}
	if err := c.local.PutRecord(context.Background(), r.Key, text); err != nil {
		return err
	}
	if len(mine) > 0 {
		c.local.discard(c.local.VariantPath(r.Key, mine))
	}
	return nil
}

// derived merges the caller's derived tokens (a pack's interface token) with the two this
// package can compute from the outputs alone: content, over every blob output by path, and
// payload, for a record of exactly one blob.
func derived(given map[string]string, outputs map[string]Output) map[string]string {
	out := cloneMap(given)
	var blobs []string
	for _, k := range sortedKeys(outputs) {
		if o := outputs[k]; o.IsBlob() {
			blobs = append(blobs, k)
		}
	}
	if len(blobs) == 0 {
		return out
	}
	if _, ok := out[RoleContent]; !ok {
		h := sha256.New()
		for _, k := range blobs {
			fmt.Fprintf(h, "%s\x00%s\n", k, outputs[k].Blob)
		}
		out[RoleContent] = hex.EncodeToString(h.Sum(nil))
	}
	if _, ok := out[RolePayload]; !ok && len(outputs) == 1 {
		out[RolePayload] = outputs[blobs[0]].Blob.String()
	}
	return out
}

// Upload offers r to the remote tier when it may leave the machine (Record.Shareable under
// known): the blobs the store lacks first, then the shared form of the record. The daemon runs
// this behind the build; errors are returned for it to count, never to fail a step.
func (c *Cache) Upload(ctx context.Context, r *Record, known Namespaces) error {
	if c.remote == nil || !c.remote.Writable() {
		return nil
	}
	shared, err := r.Shared(known)
	if err != nil {
		return err
	}
	blobs := r.Blobs()
	missing, err := c.remote.Missing(ctx, blobs)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		paths := map[cas.Digest]string{}
		for _, d := range missing {
			paths[d] = c.local.BlobPath(d)
		}
		if err := c.remote.PutBlobs(ctx, paths); err != nil {
			return err
		}
	}
	text, err := shared.MarshalText()
	if err != nil {
		return err
	}
	return c.remote.PutRecord(ctx, r.Key, text)
}

// --- restoring -------------------------------------------------------------------------------

// RestoreOptions tune RestoreTree.
type RestoreOptions struct {
	// Keep names files under the directory (relative, /-separated) that the restore leaves
	// alone although the record does not name them: freshness stamps, files another step lays
	// into the same tree.
	Keep func(rel string) bool
}

// RestoreTree makes outDir hold exactly r's outputs, plus whatever opt.Keep spares: stale files
// go, each output is laid down from the CAS (verified), and an output already byte-identical on
// disk is left alone so its mtime does not move. It returns false, with outDir holding only the
// kept files, when a blob is missing or corrupt (a corrupt blob is dropped so the next store puts
// it again) or an output cannot be written: the caller runs the action instead of building on a
// short or wrong tree.
func (c *Cache) RestoreTree(ctx context.Context, r *Record, outDir string, opt RestoreOptions) (bool, error) {
	if !c.restorableShape(r) {
		return false, nil
	}
	if !c.fetchMissing(ctx, r) {
		return false, nil
	}
	keep := func(rel string) bool {
		_, own := r.Outputs[rel]
		return own || opt.Keep != nil && opt.Keep(rel)
	}
	if err := c.pruneUnowned(outDir, keep); err != nil {
		return false, err
	}
	if err := c.layDownAll(ctx, r, outDir); err != nil {
		c.logf("jk: action-cache restore cut short: key=%s cause=%v", r.Key, err)
		c.pruneUnowned(outDir, func(rel string) bool { return opt.Keep != nil && opt.Keep(rel) })
		return false, nil
	}
	c.restored.Add(1)
	return true, nil
}

// RestoreFiles lays r's outputs down under baseDir without clearing it, for outputs that sit
// among files the action does not own (a package in a shared output directory, a generated file
// among sources). With pruneRoots, each top-level directory the record's outputs live under is
// cleared of files the record does not name, so a multi-file layout restored over a dirty tree
// keeps no stale extras. A restore cut short leaves none of the record's outputs behind.
func (c *Cache) RestoreFiles(ctx context.Context, r *Record, baseDir string, pruneRoots bool) (bool, error) {
	if len(r.Outputs) == 0 || !c.restorableShape(r) {
		return false, nil
	}
	if !c.fetchMissing(ctx, r) {
		return false, nil
	}
	if pruneRoots {
		roots := map[string]bool{}
		for rel := range r.Outputs {
			if root, _, ok := strings.Cut(rel, "/"); ok {
				roots[root] = true
			}
		}
		for root := range roots {
			prefix := root + "/"
			err := c.pruneUnowned(filepath.Join(baseDir, root), func(rel string) bool {
				_, own := r.Outputs[prefix+rel]
				return own
			})
			if err != nil {
				return false, err
			}
		}
	}
	if err := c.layDownAll(ctx, r, baseDir); err != nil {
		c.logf("jk: action-cache restore cut short: key=%s cause=%v", r.Key, err)
		for rel := range r.Outputs {
			os.Remove(filepath.Join(baseDir, filepath.FromSlash(rel)))
		}
		return false, nil
	}
	c.restored.Add(1)
	return true, nil
}

// RestoreMapped lays each of r's outputs down at the path place gives its record name ("" leaves
// it to the caller, who reads it with OpenBlob), clearing nothing: for a record whose outputs live
// under several roots. Missing blobs are fetched first. It returns false, with none of the
// outputs it laid left behind, when a blob is missing or corrupt or an output cannot be written.
func (c *Cache) RestoreMapped(ctx context.Context, r *Record, place func(rel string) string) (bool, error) {
	if !c.restorableShape(r) {
		return false, nil
	}
	if !c.fetchMissing(ctx, r) {
		return false, nil
	}
	var rels, targets []string
	for _, rel := range sortedKeys(r.Outputs) {
		if t := place(rel); t != "" {
			rels, targets = append(rels, rel), append(targets, t)
		}
	}
	err := parallel(ctx, len(rels), c.lanes, func(i int) error {
		if err := os.MkdirAll(filepath.Dir(targets[i]), 0o755); err != nil {
			return err
		}
		return c.layDown(r.Outputs[rels[i]].Blob, targets[i], r.IsExec(rels[i]))
	})
	if err != nil {
		c.logf("jk: action-cache restore cut short: key=%s cause=%v", r.Key, err)
		for _, t := range targets {
			os.Remove(t)
		}
		return false, nil
	}
	c.restored.Add(1)
	return true, nil
}

// RestoreNew is RestoreMapped for a tree laid down where nothing is: every path place gives must
// not exist. Each directory is made once, then each file is created in place (cas.MaterializeNew:
// no staging file, no rename), copied or cloned and never hard-linked, whatever the cache's
// materialize mode: a tree its tools write in place must not share bytes with the cache. It
// returns false, with none of the files it laid left behind, when a blob is missing or corrupt
// or a file cannot be written.
func (c *Cache) RestoreNew(ctx context.Context, r *Record, place func(rel string) string) (bool, error) {
	if !c.restorableShape(r) {
		return false, nil
	}
	if !c.fetchMissing(ctx, r) {
		return false, nil
	}
	var rels, targets []string
	dirs := map[string]bool{}
	for _, rel := range sortedKeys(r.Outputs) {
		if t := place(rel); t != "" {
			rels, targets = append(rels, rel), append(targets, t)
			dirs[filepath.Dir(t)] = true
		}
	}
	for _, d := range sortedKeys(dirs) {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return false, err
		}
	}
	err := parallel(ctx, len(rels), c.lanes, func(i int) error {
		d := r.Outputs[rels[i]].Blob
		s, _, ok := c.local.blobInfo(d)
		if !ok {
			return fmt.Errorf("%w: %s", cas.ErrNotFound, d)
		}
		_, err := s.MaterializeNew(d, targets[i], cas.MaterializeOptions{Executable: r.IsExec(rels[i]), Verify: true})
		return err
	})
	if err != nil {
		c.logf("jk: action-cache restore cut short: key=%s cause=%v", r.Key, err)
		for _, t := range targets {
			os.Remove(t)
		}
		return false, nil
	}
	c.restored.Add(1)
	return true, nil
}

// OpenBlob opens blob d from the cache's store or an extra store, verifying it as it is read
// (the reader's last Read fails on a mismatch).
func (c *Cache) OpenBlob(d cas.Digest) (io.ReadCloser, error) {
	s, _, ok := c.local.blobInfo(d)
	if !ok {
		return nil, fmt.Errorf("%w: %s", cas.ErrNotFound, d)
	}
	return s.OpenVerified(d)
}

// PutBlob streams r into the cache's store, for an output the caller assembles (an archive).
func (c *Cache) PutBlob(r io.Reader) (cas.Digest, int64, error) {
	info, err := c.local.store.Put(r)
	return info.Digest, info.Size, err
}

// restorableShape: every output is a blob at a plain relative path, and no two outputs are one
// path on a case-insensitive file system (FoldCollision: a record from a case-sensitive machine
// must not lay one file over another, or a file into another's place, elsewhere). A parsed
// record already holds only plain paths; this also holds a record built in memory to it before
// anything is written.
func (c *Cache) restorableShape(r *Record) bool {
	names := make([]string, 0, len(r.Outputs))
	for rel, o := range r.Outputs {
		if !o.IsBlob() || !IsSafeRelative(rel) {
			return false
		}
		names = append(names, rel)
	}
	if a, b := FoldCollision(names); a != "" || b != "" {
		c.logf("jk: action-cache record %s not restored: %s and %s are one path on a case-insensitive file system", r.Key, a, b)
		return false
	}
	for _, e := range r.Exec {
		if !IsSafeRelative(e) {
			return false
		}
	}
	return true
}

func (c *Cache) layDownAll(ctx context.Context, r *Record, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	rels := sortedKeys(r.Outputs)
	return parallel(ctx, len(rels), c.lanes, func(i int) error {
		rel := rels[i]
		return c.layDown(r.Outputs[rel].Blob, filepath.Join(dir, filepath.FromSlash(rel)), r.IsExec(rel))
	})
}

// layDown puts blob d at target unless a byte-identical file is already there.
func (c *Cache) layDown(d cas.Digest, target string, exec bool) error {
	store, info, ok := c.local.blobInfo(d)
	if !ok {
		return fmt.Errorf("%w: %s", cas.ErrNotFound, d)
	}
	if fi, err := os.Lstat(target); err == nil && fi.Mode().IsRegular() && fi.Size() == info.Size {
		if got, _, err := cas.SumFile(target); err == nil && got == d {
			if exec && runtime.GOOS != "windows" && fi.Mode().Perm()&0o111 == 0 {
				return os.Chmod(target, fi.Mode().Perm()|0o111)
			}
			return nil
		}
	}
	_, err := store.Materialize(d, target, cas.MaterializeOptions{Mode: c.mode, Executable: exec, Verify: true})
	return err
}

// pruneUnowned deletes every file under dir that keep does not name, then every directory left
// empty, in one walk. A writer's staging file younger than the sweep grace is spared: a stamp
// another step is writing this moment keeps its temp until its rename.
func (c *Cache) pruneUnowned(dir string, keep func(rel string) bool) error {
	if real, err := osfile.EvalLinks(dir); err == nil {
		dir = real
	}
	var dirs []string
	now := c.now()
	err := filepath.WalkDir(dir, func(path string, de fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if path == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if de.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		if keep(rel) {
			return nil
		}
		if cas.IsStagingName(de.Name()) {
			if fi, err := de.Info(); err == nil && now.Sub(fi.ModTime()) < cas.MinAgeForSweep {
				return nil
			}
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		os.Remove(dirs[i]) // only succeeds when empty
	}
	return nil
}

// parallel runs fn(0..n-1) on up to lanes goroutines, sized so each lane has at least 32 items;
// below that it runs on the caller. It returns the first error after every started call ends.
func parallel(ctx context.Context, n, lanes int, fn func(i int) error) error {
	const perLane = 32
	l := min(max(n/perLane, 1), lanes)
	if l <= 1 {
		for i := 0; i < n; i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := fn(i); err != nil {
				return err
			}
		}
		return nil
	}
	var (
		next    atomic.Int64
		stop    atomic.Bool
		wg      sync.WaitGroup
		errOnce sync.Once
		first   error
	)
	for w := 0; w < l; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1) - 1)
				if i >= n || stop.Load() {
					return
				}
				err := ctx.Err()
				if err == nil {
					err = fn(i)
				}
				if err != nil {
					errOnce.Do(func() { first = err })
					stop.Store(true)
					return
				}
			}
		}()
	}
	wg.Wait()
	return first
}
