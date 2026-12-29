package action

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
)

// Policy is the retention of the store and the action cache: records plus the CAS blobs they
// name, in two tiers that fail differently when they go, and the store's other users (Holders).
//
// Action records name blobs; losing one costs a re-run. They go after ActionWindow without use.
//
// Memo records name no blob (a green test stamp, a verdict): the record is the result. They are a
// few hundred bytes each, so evicting one for space buys a rounding error and costs a whole run:
// they are never taken for bytes, only after MemoWindow or past MemoMaxEntries.
//
// Every window runs unconditionally, so a cache that never nears its target still sheds work
// nobody will ask for again, and only then does Target act: heavy records first, then action
// records, then each holder's entries in the order given, least recently used first in each.
// Nothing younger than Grace is taken: another process sharing the cache holds none of this one's
// locks and may be mid-restore, so the target is soft.
type Policy struct {
	ActionWindow time.Duration // <= 0: no window
	// Target is what everything the pass measures (every blob in the store once, however many
	// users hold it; the records, pointers, read sets and last runs; the holders' own bytes) must
	// come down to; <= 0: none. The cache limit, less what lies outside the store and its users.
	Target         int64
	MemoWindow     time.Duration // <= 0: no window
	MemoMaxEntries int           // <= 0: no cap
	// ForeignWindow is for the records of another jk version that shares the home, which this one
	// does not read: they go, and the blobs only they hold, after so long without use. That version
	// refreshes a record's time as it uses it. <= 0: no window.
	ForeignWindow time.Duration
	// Heavy, when set, holds heavy outputs (a large binary, an image) to their own short window
	// and budget: expensive to keep and rarely asked for again after a day.
	Heavy *HeavyPolicy
	// Grace protects anything written or used this recently. Defaults to cas.MinAgeForSweep.
	Grace time.Duration
	// Live names the blobs other users of the store hold and only they may free (a graph's
	// fragments): each is called with retain before the sweep, and a blob it retains is never
	// swept or evicted here. The store is shared, so a user missing here and from Holders loses
	// every blob past the grace. Its blobs count against Target.
	Live []func(ctx context.Context, retain func(cas.Digest)) error
	// Holders are the other users whose entries Target may take, in this order after the action
	// records: each lists its entries before the sweep, and the blobs an entry holds stay until
	// the entry goes; a blob goes with the last entry or record holding it.
	Holders []Holder
	DryRun  bool
}

// Holder is one other user of the store whose entries the target may evict: a cache index whose
// entries each name a blob, a tree laid down from one.
type Holder struct {
	Name    string
	Entries func(ctx context.Context) ([]HeldEntry, error)
}

// HeldEntry is one entry of a Holder.
type HeldEntry struct {
	// Used is the entry's last use; it is not taken within the grace of it.
	Used time.Time
	// Bytes are the entry's own, outside the store (a file a blob was copied to; not a hard link
	// to the blob, which is the blob's bytes).
	Bytes int64
	Blobs []cas.Digest
	// Evict removes the entry's own files, and reports false when it did not: used since the
	// listing, or a file in use (Windows), which the next pass tries again.
	Evict func() bool
}

// HeavyPolicy is the heavy pass of a Policy.
type HeavyPolicy struct {
	// Bytes: a record naming a blob of this size or more is heavy.
	Bytes int64
	// IsHeavy marks further records heavy whatever their size (a pack's word for a fat
	// archive); nil marks none.
	IsHeavy func(task, kind string) bool
	// Light marks records never heavy whatever their size (a report kept apart from its action,
	// which the action's next incremental run reads); nil marks none. It outranks IsHeavy.
	Light func(task, kind string) bool
	// Window after the last use; zero takes every heavy record past the grace.
	Window time.Duration
	// Budget for heavy blobs together, least recently used going first; <= 0: no budget.
	Budget int64
}

// DefaultPolicy is the reference engine's policy: actions 30 days, memos 90 days and 20,000 records,
// another version's records 3 days, heavy outputs (32 MiB or more) 12 hours and 2 GiB, no target
// (the daemon sets one from the cache limit).
func DefaultPolicy() Policy {
	return Policy{
		ActionWindow:   30 * 24 * time.Hour,
		MemoWindow:     90 * 24 * time.Hour,
		MemoMaxEntries: 20_000,
		ForeignWindow:  3 * 24 * time.Hour,
		Heavy:          &HeavyPolicy{Bytes: 32 << 20, Window: 12 * time.Hour, Budget: 2 << 30},
		Grace:          cas.MinAgeForSweep,
	}
}

// PruneReport is what one Prune did (or, for a dry run, would do).
type PruneReport struct {
	DeletedRecords int   // records evicted by a window, cap or budget
	DeletedBlobs   int   // blobs unlinked with their last record
	FreedBytes     int64 // record plus blob bytes evicted
	SweptBlobs     int   // blobs no record named
	SweptBytes     int64
	JunkRecords    int   // records of this format that no longer parse, past the grace
	ForeignRecords int   // records of another format unused for ForeignWindow
	SweptTemps     int   // staging files a killed writer left
	FinalBytes     int64 // records, pointers and blobs left; may exceed the budget under the grace
	ReadSets       int   // read-set files no record leads to any more (reads/), past the grace
	LastRuns       int   // last-run and suite files unused for the action window (last/, suites/)
	// Tiers is what Target took, tier by tier in its order ("heavy", "actions", then each
	// holder's name); the windows' evictions are not in it.
	Tiers []TierTally
}

// TierTally is what Target took from one tier: entries (records or a holder's) and the bytes
// that went with them, blobs only they held included.
type TierTally struct {
	Name    string
	Entries int
	Bytes   int64
}

type pruneBlob struct {
	size  int64 // -1: not in the cache's store (an extra store's, or swept)
	mtime time.Time
	refs  int // records and live sets naming it; a live set's ref is never dropped
	held  int // of refs, live sets
}

type pruneEntry struct {
	path       string
	key        Key
	variant    bool
	task, kind string
	bytes      int64
	mtime      time.Time
	blobs      []cas.Digest
	readsOf    Key // the stable key whose read set keyed the record; zero for none
	superseded bool
	deleted    bool
}

func (e *pruneEntry) memo() bool { return len(e.blobs) == 0 }

// Prune applies p: first the sweep (blobs no record names, leaked temps, records that no longer
// parse), then each tier's window, the memo cap, the heavy pass and the action budget. A blob is
// unlinked only with the last record that names it, and both a record and a blob are stat'ed
// again just before they go, so one another process used or stored since the scan stays.
func (c *Cache) Prune(ctx context.Context, p Policy) (PruneReport, error) {
	if p.Grace <= 0 {
		p.Grace = cas.MinAgeForSweep
	}
	var rep PruneReport
	now := c.now()
	store := c.local.store

	blobs := map[cas.Digest]*pruneBlob{}
	var used int64
	err := store.Walk(func(i cas.Info) error {
		blobs[i.Digest] = &pruneBlob{size: i.Size, mtime: i.ModTime}
		used += i.Size
		return ctx.Err()
	})
	if err != nil {
		return rep, err
	}
	retain := func(d cas.Digest) {
		b, ok := blobs[d]
		if !ok {
			b = &pruneBlob{size: -1}
			blobs[d] = b
		}
		b.refs++
	}

	for _, live := range p.Live {
		err := live(ctx, func(d cas.Digest) {
			retain(d)
			blobs[d].held++
		})
		if err != nil {
			return rep, err
		}
	}
	held := make([][]*heldState, len(p.Holders))
	for i, h := range p.Holders {
		es, err := h.Entries(ctx)
		if err != nil {
			return rep, fmt.Errorf("%s: %w", h.Name, err)
		}
		for j := range es {
			for _, d := range es[j].Blobs {
				retain(d)
				blobs[d].held++
			}
			used += es[j].Bytes
			held[i] = append(held[i], &heldState{HeldEntry: es[j]})
		}
	}

	// Digests spelled by records of another format: their blobs and read sets stay.
	foreign := map[cas.Digest]bool{}

	pointers, pointerBytes := readPointers(c.local.tasksDir)
	used += pointerBytes
	used += auxBytes(c.local.root)

	var entries []*pruneEntry
	err = filepath.WalkDir(c.local.keysDir, func(path string, de fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if de.IsDir() {
			return nil
		}
		fi, err := de.Info()
		if err != nil {
			return nil // vanished
		}
		old := now.Sub(fi.ModTime()) >= p.Grace
		if cas.IsStagingName(de.Name()) {
			if old {
				if !p.DryRun {
					os.Remove(path)
				}
				rep.SweptTemps++
			}
			return nil
		}
		used += fi.Size()
		keyText, _, variant := strings.Cut(de.Name(), variantSep)
		key, kerr := ParseKey(keyText)
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			if errors.Is(rerr, fs.ErrNotExist) {
				return nil
			}
			// Without the record we cannot tell which blobs it roots; guessing none would let
			// another entry's eviction unlink them.
			return rerr
		}
		var r *Record
		if kerr == nil {
			r, _ = Parse(data, key)
		}
		if failedMark(data) {
			// It holds off an older result of the remote tier, which a shorter life would let back in.
			if p.ForeignWindow > 0 && now.Sub(fi.ModTime()) >= max(p.ForeignWindow, p.Grace) {
				if !p.DryRun {
					os.Remove(path)
				}
				used -= fi.Size()
			}
			return nil
		}
		if r == nil && otherFormat(data) {
			// Another version's record (two versions share a home: CI runs the release a
			// project's form chooses). It is neither read nor taken as junk: it goes only once
			// unused for ForeignWindow, by its mtime, which its own version's hits refresh, and
			// until then every digest it spells stays rooted, blobs and read sets alike.
			if p.ForeignWindow > 0 && now.Sub(fi.ModTime()) >= max(p.ForeignWindow, p.Grace) {
				if !p.DryRun {
					os.Remove(path)
				}
				rep.ForeignRecords++
				used -= fi.Size()
				return nil
			}
			for _, d := range spelledDigests(data) {
				retain(d)
				blobs[d].held++
				foreign[d] = true
			}
			return nil
		}
		if r == nil {
			// Not a record this cache reads: a miss for every reader, and gone once past the
			// grace. Until then the blobs it seems to name stay rooted.
			for _, d := range outputDigests(data) {
				retain(d)
			}
			if old {
				if !p.DryRun {
					os.Remove(path)
				}
				rep.JunkRecords++
				used -= fi.Size()
			}
			return nil
		}
		e := &pruneEntry{
			path: path, key: key, variant: variant, task: r.Task, kind: r.Kind,
			bytes: fi.Size(), mtime: fi.ModTime(), readsOf: r.ReadsOf,
		}
		for d := range r.Blobs() {
			e.blobs = append(e.blobs, d)
			retain(d)
		}
		if cur, ok := pointers[r.Task]; ok && !variant {
			e.superseded = cur != key.String()
		}
		entries = append(entries, e)
		return nil
	})
	if err != nil {
		return rep, err
	}

	// The sweep: blobs no record names, past the grace and not written since the scan began.
	for d, b := range blobs {
		if b.refs > 0 || b.size < 0 || b.mtime.After(now) || now.Sub(b.mtime) < p.Grace {
			continue
		}
		if fi, err := os.Lstat(store.Path(d)); err != nil || now.Sub(fi.ModTime()) < p.Grace {
			continue
		}
		if !p.DryRun && store.Delete(d) != nil {
			continue // held open (Windows): the next pass tries again
		}
		rep.SweptBlobs++
		rep.SweptBytes += b.size
		used -= b.size
		b.size = -1
	}
	n, _, err := store.SweepTemps(p.DryRun)
	if err != nil {
		return rep, err
	}
	rep.SweptTemps += n

	ev := &evictor{c: c, p: p, now: now, blobs: blobs, rep: &rep}
	var actions, memos []*pruneEntry
	for _, e := range entries {
		if e.memo() {
			memos = append(memos, e)
		} else {
			actions = append(actions, e)
		}
	}
	// Oldest last use first, and nothing else: a record's mtime is its last use (every hit marks
	// it), while a blob's is its first store, so blob mtimes are not consulted.
	byUse := func(a, b *pruneEntry) int { return a.mtime.Compare(b.mtime) }
	slices.SortStableFunc(actions, byUse)
	slices.SortStableFunc(memos, byUse)

	used -= ev.expire(actions, p.ActionWindow)
	used -= ev.expire(memos, p.MemoWindow)
	if p.MemoMaxEntries > 0 {
		alive := 0
		for _, e := range memos {
			if !e.deleted {
				alive++
			}
		}
		for _, e := range memos {
			if alive <= p.MemoMaxEntries {
				break
			}
			if e.deleted {
				continue
			}
			used -= ev.evict(e)
			if e.deleted {
				alive--
			}
		}
	}
	var heavy []*pruneEntry
	if h := p.Heavy; h != nil {
		for _, e := range actions {
			if !e.deleted && ev.heavy(e, h) {
				heavy = append(heavy, e)
			}
		}
		used -= ev.expireHeavy(heavy, h)
	}
	n, freed := ev.sweepLastRuns()
	rep.LastRuns, used = n, used-freed
	if p.Target > 0 {
		// The target's tiers, cheapest to lose per byte first: heavy outputs, action records, then
		// the holders in their order.
		evictTier := func(name string, n int, evict func(i int) (int64, bool)) {
			t := TierTally{Name: name}
			for i := 0; i < n && used > p.Target; i++ {
				if freed, gone := evict(i); gone {
					t.Entries++
					t.Bytes += freed
					used -= freed
				}
			}
			rep.Tiers = append(rep.Tiers, t)
		}
		record := func(es []*pruneEntry) func(int) (int64, bool) {
			return func(i int) (int64, bool) {
				if es[i].deleted {
					return 0, false
				}
				n := ev.evict(es[i])
				return n, es[i].deleted
			}
		}
		evictTier("heavy", len(heavy), record(heavy))
		evictTier("actions", len(actions), record(actions))
		for i, h := range p.Holders {
			es := held[i]
			slices.SortStableFunc(es, func(a, b *heldState) int { return a.Used.Compare(b.Used) })
			evictTier(h.Name, len(es), func(j int) (int64, bool) {
				n := ev.evictHeld(es[j])
				return n, es[j].deleted
			})
		}
	}
	n, freed = ev.sweepReadSets(entries, foreign)
	rep.ReadSets, used = n, used-freed
	rep.FinalBytes = used
	return rep, nil
}

// heldState is a holder's entry during one pass.
type heldState struct {
	HeldEntry
	deleted bool
}

// auxBytes is the size of the action cache's files beside its records and pointers: read sets,
// last runs, suites.
func auxBytes(root string) int64 {
	var n int64
	for _, dir := range []string{"reads", "last", "suites"} {
		_ = filepath.WalkDir(filepath.Join(root, dir), func(_ string, de fs.DirEntry, err error) error {
			if err == nil && de.Type().IsRegular() {
				if fi, err := de.Info(); err == nil {
					n += fi.Size()
				}
			}
			return nil
		})
	}
	return n
}

// sweepReadSets removes the read-set files (reads/<aa>/<key>.json) of stable keys no record left
// names (Record.ReadsOf), and leaked staging files, each once past the grace: a read set leads
// only to records stored over it, so it goes with the last of them. A record of another format
// keeps every read set its digests name. A run keeps its read set before it stores its record,
// which the grace covers.
func (ev *evictor) sweepReadSets(entries []*pruneEntry, foreign map[cas.Digest]bool) (n int, freed int64) {
	alive := map[string]bool{}
	for d := range foreign {
		alive[d.String()+".json"] = true
	}
	for _, e := range entries {
		if !e.deleted && !e.readsOf.IsZero() {
			alive[e.readsOf.String()+".json"] = true
		}
	}
	root := filepath.Join(ev.c.local.root, "reads")
	_ = filepath.WalkDir(root, func(path string, de fs.DirEntry, err error) error {
		if err != nil || de.IsDir() || alive[de.Name()] {
			return nil
		}
		fi, err := de.Info()
		if err != nil || ev.now.Sub(fi.ModTime()) < ev.p.Grace {
			return nil
		}
		if !ev.p.DryRun {
			if err := os.Remove(path); err != nil {
				return nil
			}
		}
		n++
		freed += fi.Size()
		return nil
	})
	if !ev.p.DryRun {
		pruneEmptyDirs(root)
	}
	return n, freed
}

// sweepLastRuns removes the last-run files (last/<aa>/<key>.json) and the suite files (suites/)
// unused for the action window, as the age policy takes records: a red last run is not forgotten
// sooner than a green one, nor kept by its record alone. A last run that answers is used
// (Cache.UsedLastRun); one whose record went first makes its next lookup run the tests and say so.
func (ev *evictor) sweepLastRuns() (n int, freed int64) {
	window := ev.p.ActionWindow
	if window <= 0 {
		return 0, 0
	}
	window = max(window, ev.p.Grace)
	for _, dir := range []string{"last", "suites"} {
		root := filepath.Join(ev.c.local.root, dir)
		_ = filepath.WalkDir(root, func(path string, de fs.DirEntry, err error) error {
			if err != nil || de.IsDir() {
				return nil
			}
			fi, err := de.Info()
			if err != nil || ev.now.Sub(fi.ModTime()) < window {
				return nil
			}
			if !ev.p.DryRun {
				if err := os.Remove(path); err != nil {
					return nil
				}
			}
			n++
			freed += fi.Size()
			return nil
		})
		if !ev.p.DryRun {
			pruneEmptyDirs(root)
		}
	}
	return n, freed
}

type evictor struct {
	c     *Cache
	p     Policy
	now   time.Time
	blobs map[cas.Digest]*pruneBlob
	rep   *PruneReport
}

func (ev *evictor) expire(entries []*pruneEntry, window time.Duration) int64 {
	if window <= 0 {
		return 0
	}
	var freed int64
	for _, e := range entries {
		if ev.now.Sub(e.mtime) >= window {
			freed += ev.evict(e)
		}
	}
	return freed
}

func (ev *evictor) heavy(e *pruneEntry, h *HeavyPolicy) bool {
	if h.Light != nil && h.Light(e.task, e.kind) {
		return false
	}
	if h.IsHeavy != nil && h.IsHeavy(e.task, e.kind) {
		return true
	}
	for _, d := range e.blobs {
		if b := ev.blobs[d]; h.Bytes > 0 && b.size >= h.Bytes {
			return true
		}
	}
	return false
}

func (ev *evictor) blobBytes(e *pruneEntry) int64 {
	var n int64
	for _, d := range e.blobs {
		n += max(ev.blobs[d].size, 0)
	}
	return n
}

func (ev *evictor) expireHeavy(heavy []*pruneEntry, h *HeavyPolicy) int64 {
	var freed int64
	for _, e := range heavy {
		if h.Window > 0 && ev.now.Sub(e.mtime) < h.Window {
			continue
		}
		freed += ev.evict(e)
	}
	if h.Budget <= 0 {
		return freed
	}
	var held int64
	for _, e := range heavy {
		if !e.deleted {
			held += ev.blobBytes(e)
		}
	}
	for _, e := range heavy {
		if held <= h.Budget {
			break
		}
		if e.deleted {
			continue
		}
		n := ev.blobBytes(e)
		freed += ev.evict(e)
		if e.deleted {
			held -= n
		}
	}
	return freed
}

// evict takes one record and the blobs only it named, after re-reading both; it returns the
// bytes freed, 0 when the grace protects the record or a concurrent store won.
func (ev *evictor) evict(e *pruneEntry) int64 {
	if e.deleted {
		return 0
	}
	if testHookBeforeEvict != nil {
		testHookBeforeEvict(e.path)
	}
	if fi, err := os.Stat(e.path); err == nil && ev.now.Sub(fi.ModTime()) < ev.p.Grace {
		return 0
	}
	if ev.now.Sub(e.mtime) < ev.p.Grace {
		return 0
	}
	pointer := ev.c.local.TaskPath(e.task)
	named := false
	if !e.variant {
		if data, err := os.ReadFile(pointer); err == nil {
			named = strings.TrimSpace(string(data)) == e.key.String()
		}
	}
	// The scan saw a record no pointer named; a store that has since aimed the pointer at it
	// republished it.
	if e.superseded && named {
		return 0
	}
	if !ev.p.DryRun {
		if err := os.Remove(e.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return 0
		}
	}
	e.deleted = true
	ev.rep.DeletedRecords++
	freed := e.bytes
	if named {
		if fi, err := os.Stat(pointer); err == nil {
			freed += fi.Size()
		}
		if !ev.p.DryRun {
			os.Remove(pointer)
		}
	}
	for _, d := range e.blobs {
		freed += ev.release(d)
	}
	ev.rep.FreedBytes += freed
	return freed
}

// evictHeld takes one holder's entry and the blobs only it held; it returns the bytes freed, 0
// when the grace protects the entry or it could not be removed.
func (ev *evictor) evictHeld(e *heldState) int64 {
	if e.deleted || ev.now.Sub(e.Used) < ev.p.Grace {
		return 0
	}
	if !ev.p.DryRun && !e.Evict() {
		return 0
	}
	e.deleted = true
	freed := e.Bytes
	for _, d := range e.Blobs {
		ev.blobs[d].held--
		freed += ev.release(d)
	}
	ev.rep.FreedBytes += freed
	return freed
}

// release drops one reference to blob d and deletes the blob when none is left; it returns the
// bytes freed.
func (ev *evictor) release(d cas.Digest) int64 {
	store := ev.c.local.store
	b := ev.blobs[d]
	b.refs--
	if b.refs > 0 || b.size < 0 {
		return 0
	}
	// Read again: another process that stored a record over this blob since the scan
	// refreshed it, and its new record names it.
	if fi, err := os.Lstat(store.Path(d)); err == nil && ev.now.Sub(fi.ModTime()) < ev.p.Grace {
		return 0
	}
	if !ev.p.DryRun && store.Delete(d) != nil {
		return 0 // held open (Windows): the next pass tries again
	}
	ev.rep.DeletedBlobs++
	size := b.size
	b.size = -1
	return size
}

// testHookBeforeEvict, when set, runs before each eviction re-reads its record.
var testHookBeforeEvict func(recordPath string)

// readPointers maps each task (by its pointer file name) to the key it names.
func readPointers(dir string) (map[string]string, int64) {
	out := map[string]string{}
	var total int64
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out, 0
	}
	byFile := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || cas.IsStagingName(e.Name()) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		total += int64(len(data))
		byFile[e.Name()] = strings.TrimSpace(string(data))
	}
	// Records name tasks unescaped; index by the escaped file name too.
	for file, key := range byFile {
		out[unescapeTask(file)] = key
	}
	return out, total
}

func unescapeTask(name string) string { return unescapeField(name) }

// otherFormat reports whether data declares a record format other than Format on a FORMAT line:
// another version's record, which this one neither reads nor takes for junk.
func otherFormat(data []byte) bool {
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		body, ok := bytes.CutPrefix(bytes.TrimSuffix(line, []byte{'\r'}), []byte("FORMAT "))
		if !ok {
			continue
		}
		n, err := strconv.Atoi(string(body))
		return err == nil && n != Format
	}
	return false
}

// spelledDigests is every word of 64 hex digits in data: whatever another format's record names
// (blobs, keys, read sets), found without reading the format, so its prune roots too much rather
// than too little.
func spelledDigests(data []byte) []cas.Digest {
	var out []cas.Digest
	isHex := func(c byte) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' }
	for i := 0; i < len(data); {
		if !isHex(data[i]) {
			i++
			continue
		}
		j := i
		for j < len(data) && isHex(data[j]) {
			j++
		}
		if j-i == 64 {
			if d, err := cas.ParseDigest(string(data[i:j])); err == nil {
				out = append(out, d)
			}
		}
		i = j
	}
	return out
}

// outputDigests finds the digests on OUTPUT lines of a file that does not parse.
func outputDigests(data []byte) []cas.Digest {
	var out []cas.Digest
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		rest, ok := bytes.CutPrefix(line, []byte("OUTPUT "))
		if !ok || len(rest) < 64 {
			continue
		}
		if d, err := cas.ParseDigest(string(rest[:64])); err == nil {
			out = append(out, d)
		}
	}
	return out
}

// pruneEmptyDirs removes directories under root left empty, deepest first; root stays.
func pruneEmptyDirs(root string) {
	var dirs []string
	filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		if err == nil && de.IsDir() && p != root {
			dirs = append(dirs, p)
		}
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		os.Remove(dirs[i])
	}
}
