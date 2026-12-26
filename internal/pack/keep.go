package pack

import (
	"bufio"
	"crypto/sha256"
	"encoding/gob"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/filesum"
	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// What the plan cache and the digest memo keep on disk, so that a daemon started after another
// (an idle-out, a stop, a crash) plans and checks a workspace as the one before it would have:
// without the pack's host, and by one stat per file.
//
// The plan cache of one workspace and output root is one file, <PlanCacheDir>/<hash>: its
// entries (the request's key, the answer, the stamps it depends on, when it was last used) and
// the descriptor each of its packs' host processes last gave, under the key of that process
// (descriptorKey). The digest memo is one file per workspace (<DigestDir>/<hash>: the paths under
// its root and output root) and one for every other path (<DigestDir>/shared).
//
// A file is read once per daemon, when its workspace first plans, and only whole: it starts with
// a word naming its kind and ends with the SHA-256 of what comes before, so one cut short, damaged
// or of another kind is ignored (and replaced at the next write). Its header names the daemon
// that wrote it (the binary's path and stamp, so two development builds of one version differ;
// the version; the platform; the environment hosts start in) and the workspace: a file any of
// them differs from is ignored too. An entry read from it is trusted as far as it was in memory: its stamps are checked
// as before every reuse, under the racy window its device had when it was written.
//
// Writes are behind the builds: a change arms a write keepDelay after the last change (a build
// that keeps changing entries is never written under), and a manager's shutdown (the daemon's
// drain) writes what is left. A write goes to a temporary file renamed over the old one, owner
// only, without a sync: a crash loses at most the changes since the last write, never leaves a
// file read as whole that is not.

const (
	planKeepMagic   = "jk plan cache\n"
	digestKeepMagic = "jk digest memo\n"
	// keepDelay is how long the entries must have stood still before they are written.
	keepDelay = 2 * time.Second
	// keepMaxBytes bounds the answers one plan cache file holds, the most recently used kept.
	keepMaxBytes = 64 << 20
	// sharedDigestMax bounds the shared digest file's entries.
	sharedDigestMax = 1 << 16
)

// daemonBuild names the binary that runs: its path and the stamp of its file, which a rebuild or
// an update moves. "" when it cannot be taken: nothing is then kept.
var daemonBuild = sync.OnceValue(func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := osfile.EvalLinks(exe); err == nil {
		exe = r
	}
	st, _, err := fstamp.Stat(exe)
	if err != nil {
		return ""
	}
	hs := sha256.New()
	hs.Write([]byte(exe))
	hs.Write(st.Append(nil))
	return hex.EncodeToString(hs.Sum(nil))
})

// PackBuild names the build of the code that answers for the registered pack name, by content: the
// digest of jkd's binary for one it hosts, else of the names and bytes of the files that identify
// the pack (a pack built again to the same files, or the same release on another machine, is the
// same build). While a host runs whose files moved since it started, it names the build the host
// runs, not the one on disk. "" when it cannot be taken. The digests come from jkd's memo
// (internal/filesum): a pack that did not change costs a stat per file.
func (m *Manager) PackBuild(name string) string {
	h, err := m.Host(name)
	if err != nil {
		return ""
	}
	if h.inproc != nil {
		return daemonSum()
	}
	if h.disk == nil {
		return ""
	}
	p := h.live()
	if p == nil {
		return packSum(h.dir(), h.disk)
	}
	p.mu.Lock()
	files, build := p.files, p.build
	p.mu.Unlock()
	if files != packStamp(p.dir, p.disk) {
		if build == "" && files != "" {
			return "moved:" + files // never named while its files stood: by what they were
		}
		return build
	}
	if build == "" {
		build = packSum(p.dir, p.disk)
		p.mu.Lock()
		if p.files == files {
			p.build = build
		}
		p.mu.Unlock()
	}
	return build
}

// daemonSum is the digest of the binary that runs, "" when it cannot be taken.
var daemonSum = sync.OnceValue(func() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := osfile.EvalLinks(exe); err == nil {
		exe = r
	}
	fi, err := os.Stat(exe)
	if err != nil {
		return ""
	}
	d, err := filesum.Sum(exe, fi)
	if err != nil {
		return ""
	}
	return d
})

// packSum digests the names (below dir) and contents of the files that identify the pack in dir;
// "" when they cannot be taken.
func packSum(dir string, disk *Descriptor) string {
	hs := sha256.New()
	ok := eachPackFile(dir, disk, func(root string) {
		hs.Write([]byte(packRel(dir, root) + "\x00absent\x00"))
	}, func(p string) error {
		fi, err := os.Stat(p)
		if err != nil {
			return err
		}
		d, err := filesum.Sum(p, fi)
		if err != nil {
			return err
		}
		hs.Write([]byte(packRel(dir, p) + "\x00" + d + "\x00"))
		return nil
	})
	if !ok {
		return ""
	}
	return hex.EncodeToString(hs.Sum(nil))
}

func packRel(dir, p string) string {
	rel, err := filepath.Rel(dir, p)
	if err != nil {
		return filepath.ToSlash(p)
	}
	return filepath.ToSlash(rel)
}

// packStamp digests the stamps of the files that identify the pack in dir; "" when they cannot be
// taken.
func packStamp(dir string, disk *Descriptor) string {
	hs := sha256.New()
	if disk == nil || !stampPackFiles(hs, dir, disk) {
		return ""
	}
	return hex.EncodeToString(hs.Sum(nil))
}

// keepHeader is what a kept file must say to be read.
type keepHeader struct {
	Build, Version, Platform string
	// Env digests the environment pack hosts start in (Config.Env), which their answers may read.
	Env string
	// Root and Out are the workspace and output root (a digest file: the paths it holds are under
	// them; "" for the shared one).
	Root, Out string
}

func (m *Manager) keepHeader() (keepHeader, bool) {
	b := daemonBuild()
	if b == "" {
		return keepHeader{}, false
	}
	env := slices.Sorted(slices.Values(m.baseEnv()))
	hs := sha256.Sum256([]byte(strings.Join(env, "\x00")))
	return keepHeader{Build: b, Version: m.cfg.JkdVersion, Platform: m.cfg.Platform.OS + "/" + m.cfg.Platform.Arch,
		Env: hex.EncodeToString(hs[:]), Root: m.cfg.WorkspaceRoot, Out: m.cfg.OutputRoot}, true
}

// keepName is the file name of a workspace's kept file for jk version: two versions sharing a home
// (a CI running the release a project's form chose beside the installed one) keep a file each,
// rather than each ignoring and overwriting the other's (the header refuses another version's). A
// version's file left behind ages out of the cache directory (pipeline's pruneKept). root and out
// "" name the shared digest file.
func keepName(version, root, out string) string {
	hs := sha256.Sum256([]byte(version + "\x00" + root + "\x00" + out))
	if root == "" && out == "" {
		return "shared-" + hex.EncodeToString(hs[:8])
	}
	return hex.EncodeToString(hs[:16])
}

// A kept file is its magic word, a body of gob values, and the SHA-256 of the magic and the body.
// The body is written and read a value at a time, the plan cache's entries one by one and the
// digest memo's in chunks: a write holds neither the file nor a copy of every entry in the file's
// form in memory (for jk's own Java tree that was three times the file's 4 MiB in garbage, made
// while the build the write ran behind was at its peak). A file is read twice, for its sum and
// then, when that holds, for its values: nothing is decoded from a file cut short or damaged.

// keepChunk is how many digests the digest memo's file holds in one gob value.
const keepChunk = 512

// writeKept writes the file at path (owner only, through a rename, not synced): magic, the values
// body encodes, and the sum. An error from body leaves the old file in place.
func writeKept(path, magic string, body func(*gob.Encoder) error) error {
	return transport.WriteOwnerOnlyFunc(path, func(w io.Writer) error {
		hs := sha256.New()
		bw := bufio.NewWriterSize(io.MultiWriter(w, hs), 32<<10)
		if _, err := bw.WriteString(magic); err != nil {
			return err
		}
		if err := body(gob.NewEncoder(bw)); err != nil {
			return err
		}
		if err := bw.Flush(); err != nil {
			return err
		}
		_, err := w.Write(hs.Sum(nil))
		return err
	})
}

// readKept reads the file at path written with magic under want: body decodes the values after
// the header. ok is false for a file absent, of another kind or header, damaged or cut short, or
// whose values body could not decode; present says whether a file was there.
func readKept[H comparable](path, magic string, want H, body func(*gob.Decoder) error) (ok, present bool) {
	f, err := os.Open(path)
	if err != nil {
		return false, !errors.Is(err, fs.ErrNotExist)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return false, true
	}
	size := fi.Size() - sha256.Size
	if size < int64(len(magic)) {
		return false, true
	}
	head := make([]byte, len(magic))
	if _, err := io.ReadFull(f, head); err != nil || string(head) != magic {
		return false, true
	}
	hs := sha256.New()
	hs.Write(head)
	if _, err := io.CopyN(hs, f, size-int64(len(magic))); err != nil {
		return false, true
	}
	var sum [sha256.Size]byte
	if _, err := io.ReadFull(f, sum[:]); err != nil || [sha256.Size]byte(hs.Sum(nil)) != sum {
		return false, true
	}
	if _, err := f.Seek(int64(len(magic)), io.SeekStart); err != nil {
		return false, true
	}
	dec := gob.NewDecoder(bufio.NewReaderSize(io.LimitReader(f, size-int64(len(magic))), 32<<10))
	var h H
	if dec.Decode(&h) != nil || h != want {
		return false, true
	}
	return body(dec) == nil, true
}

// DaemonBuild names the running binary (its path and the stamp of its file): what a file kept
// across daemons says of the one that wrote it. "" when it cannot be taken; keep nothing then.
func DaemonBuild() string { return daemonBuild() }

// WriteKept writes body to path as a file kept across daemons (owner only, through a rename, not
// synced), under header: the magic word names its kind.
func WriteKept(path, magic, header string, body any) error {
	return writeKept(path, magic, func(enc *gob.Encoder) error {
		if err := enc.Encode(header); err != nil {
			return err
		}
		return enc.Encode(body)
	})
}

// ReadKept reads into body the file WriteKept wrote to path with magic under header; ok is false
// for a file absent, of another kind or header, damaged or cut short (present: a file was there).
func ReadKept(path, magic, header string, body any) (ok, present bool) {
	return readKept(path, magic, header, func(dec *gob.Decoder) error { return dec.Decode(body) })
}

// ---- the plan cache's file ----

// memoKeep is a plan memo's file. Its fields but path, header and the write lock are guarded by
// the memo's mu.
type memoKeep struct {
	path   string
	header keepHeader
	once   sync.Once
	loaded bool
	dirty  bool
	armed  bool
	closed bool                // the manager shut down: nothing more is written
	last   time.Time           // the last change
	descs  map[string]keptDesc // pack -> its host's descriptor, as read or as last described
	live   func() []keptDesc   // the descriptors the manager's hosts gave this daemon
	after  func(time.Duration, func()) *time.Timer
	delay  time.Duration
	write  sync.Mutex
	writes int // files written (tests)
}

type keptDesc struct {
	Pack, Key string
	Desc      []byte // JSON
}

// keptHome is an install a job chose (planMemo.homes).
type keptHome struct{ Kind, Request, Home string }

type keptEntry struct {
	Key    string
	Result []byte
	Used   int64
	Stamps *keptStamps // nil: a test/collect answer
}

type keptStamps struct {
	Taken, Window int64
	DevWin        map[uint64]int64
	Skip          string
	Files         []keptFile
	Dirs          []keptDir
	Copies        []keptCopy
	Holders       []keptHolders
}

type keptHolders struct {
	Dir, Entry string
	Held       cas.Digest
}

type keptFile struct {
	Path   string
	Exists bool
	Stamp  fstamp.Stamp
	Digest cas.Digest
	// Untrusted is fileStamp.untrusted.
	Untrusted string
}

type keptDir struct {
	Path           string
	Exists, Listed bool
	Exact, Refused bool
	Stamp          fstamp.Stamp
	Listing        cas.Digest
}

type keptCopy struct {
	Path   string
	Stamp  fstamp.Stamp
	Alg    string
	Sum    []byte
	SHA256 cas.Digest
}

// keepPlans gives the manager's plan memo its file, when the configuration names a directory.
func (m *Manager) keepPlans() {
	if m.cfg.PlanCacheDir == "" || m.cfg.WorkspaceRoot == "" || m.cfg.NoPlanCache {
		return
	}
	h, ok := m.keepHeader()
	if !ok {
		return
	}
	m.memo.keep = &memoKeep{path: filepath.Join(m.cfg.PlanCacheDir, keepName(h.Version, h.Root, h.Out)), header: h,
		live: m.liveDescs, after: time.AfterFunc, delay: keepDelay}
}

// load reads the memo's file once; an entry already in memory wins over the file's. A file that
// cannot be read is replaced at the next write.
func (pm *planMemo) load() {
	k := pm.keep
	if k == nil {
		return
	}
	k.once.Do(func() {
		descs := map[string]keptDesc{}
		var homes []keptHome
		var kept []keptEntry // whole or not at all
		ok, present := readPlans(k.path, k.header, func(d keptDesc) { descs[d.Pack] = d }, func(h keptHome) { homes = append(homes, h) }, func(e keptEntry) { kept = append(kept, e) })
		pm.mu.Lock()
		defer pm.mu.Unlock()
		k.loaded = true
		if !ok {
			if present {
				pm.changed()
			}
			return
		}
		k.descs = descs
		for _, h := range homes {
			if q := (hostRequest{h.Kind, h.Request}); pm.homes[q] == "" {
				pm.homes[q] = h.Home
			}
		}
		for _, ke := range kept {
			if _, have := pm.entries[ke.Key]; have || len(pm.entries) >= planMemoMax {
				continue
			}
			pm.entries[ke.Key] = &memoEntry{result: ke.Result, stamps: ke.Stamps.set(), used: time.Unix(0, ke.Used)}
			pm.stats.Loaded++
		}
	})
}

// writePlans writes the plan cache's file at path: the header, the descriptors, the homes, the
// number of entries, then each entry (entry(i), made as it is written).
func writePlans(path string, h keepHeader, descs []keptDesc, homes []keptHome, n int, entry func(i int) keptEntry) error {
	return writeKept(path, planKeepMagic, func(enc *gob.Encoder) error {
		if err := enc.Encode(h); err != nil {
			return err
		}
		if err := enc.Encode(descs); err != nil {
			return err
		}
		if err := enc.Encode(homes); err != nil {
			return err
		}
		if err := enc.Encode(n); err != nil {
			return err
		}
		for i := range n {
			if err := enc.Encode(entry(i)); err != nil {
				return err
			}
		}
		return nil
	})
}

// readPlans reads the plan cache's file writePlans wrote at path under h, giving each descriptor,
// home and entry in turn.
func readPlans(path string, h keepHeader, desc func(keptDesc), home func(keptHome), entry func(keptEntry)) (ok, present bool) {
	return readKept(path, planKeepMagic, h, func(dec *gob.Decoder) error {
		var descs []keptDesc
		if err := dec.Decode(&descs); err != nil {
			return err
		}
		for _, d := range descs {
			desc(d)
		}
		var homes []keptHome
		if err := dec.Decode(&homes); err != nil {
			return err
		}
		for _, h := range homes {
			home(h)
		}
		var n int
		if err := dec.Decode(&n); err != nil {
			return err
		}
		for range n {
			var e keptEntry
			if err := dec.Decode(&e); err != nil {
				return err
			}
			entry(e)
		}
		return nil
	})
}

// changed notes a change to write; the caller holds pm.mu.
func (pm *planMemo) changed() {
	k := pm.keep
	if k == nil || !k.loaded || k.closed {
		return
	}
	k.dirty = true
	k.last = time.Now()
	if k.armed {
		return
	}
	k.armed = true
	k.after(k.delay, pm.flushQuiet)
}

// flushQuiet writes the memo once its entries have stood still for the delay, else waits again.
func (pm *planMemo) flushQuiet() {
	k := pm.keep
	pm.mu.Lock()
	if wait := k.delay - time.Since(k.last); wait > 0 {
		k.after(wait, pm.flushQuiet)
		pm.mu.Unlock()
		return
	}
	pm.mu.Unlock()
	_ = pm.flush()
}

// flush writes the memo's entries (not the private ones), the most recently used first up to
// keepMaxBytes, the descriptors of its packs' hosts and the homes jobs chose, when something changed.
func (pm *planMemo) flush() error {
	k := pm.keep
	if k == nil {
		return nil
	}
	k.write.Lock()
	defer k.write.Unlock()
	pm.mu.Lock()
	k.armed = false
	if !k.loaded || !k.dirty || k.closed {
		pm.mu.Unlock()
		return nil
	}
	k.dirty = false
	type snap struct {
		key string
		e   memoEntry
	}
	all := make([]snap, 0, len(pm.entries))
	for key, e := range pm.entries {
		if !e.private {
			all = append(all, snap{key, *e}) // the entry's fields are replaced, never changed in place
		}
	}
	descs := maps.Clone(k.descs)
	homes := make([]keptHome, 0, len(pm.homes))
	for q, home := range pm.homes {
		homes = append(homes, keptHome{Kind: q.kind, Request: q.request, Home: home})
	}
	pm.mu.Unlock()
	if descs == nil {
		descs = map[string]keptDesc{}
	}
	for _, d := range k.live() {
		descs[d.Pack] = d
	}
	sort.Slice(all, func(i, j int) bool { return all[i].e.used.After(all[j].e.used) })
	kd := make([]keptDesc, 0, len(descs))
	for _, p := range slices.Sorted(maps.Keys(descs)) {
		kd = append(kd, descs[p])
	}
	n, size := 0, 0
	for _, s := range all {
		if size += len(s.e.result); size > keepMaxBytes {
			break
		}
		n++
	}
	// Each entry's stamps take the file's form only as it is written.
	err := writePlans(k.path, k.header, kd, homes, n, func(i int) keptEntry {
		s := all[i]
		return keptEntry{Key: s.key, Result: s.e.result, Used: s.e.used.UnixNano(), Stamps: keptStampsOf(s.e.stamps)}
	})
	if err != nil {
		pm.mu.Lock()
		k.dirty = true
		pm.mu.Unlock()
		return err
	}
	pm.mu.Lock()
	k.writes++
	k.descs = descs
	pm.mu.Unlock()
	return nil
}

// close writes what changed and stops the writes behind: a settle or a timer that fires after
// the manager's shutdown writes nothing.
func (pm *planMemo) close() error {
	err := pm.flush()
	if k := pm.keep; k != nil {
		k.write.Lock()
		pm.mu.Lock()
		k.closed = true
		pm.mu.Unlock()
		k.write.Unlock()
	}
	return err
}

// keptStampsOf is s as the file keeps it, each device's racy window as it is now.
func keptStampsOf(s *stampSet) *keptStamps {
	if s == nil {
		return nil
	}
	ks := &keptStamps{Taken: s.taken.UnixNano(), Window: int64(s.window), Skip: s.skip}
	win := func(st fstamp.Stamp) {
		if s.window >= 0 || st.Dev == 0 {
			return
		}
		if ks.DevWin == nil {
			ks.DevWin = map[uint64]int64{}
		}
		if _, ok := ks.DevWin[st.Dev]; !ok {
			ks.DevWin[st.Dev] = int64(s.win(st))
		}
	}
	for _, p := range slices.Sorted(maps.Keys(s.files)) {
		f := s.files[p]
		ks.Files = append(ks.Files, keptFile{Path: p, Exists: f.exists, Stamp: f.stamp, Digest: f.digest, Untrusted: f.untrusted})
		win(f.stamp)
	}
	for _, p := range slices.Sorted(maps.Keys(s.dirs)) {
		d := s.dirs[p]
		ks.Dirs = append(ks.Dirs, keptDir{Path: p, Exists: d.exists, Listed: d.listed, Exact: d.exact, Refused: d.refused, Stamp: d.stamp, Listing: d.listing})
		win(d.stamp)
	}
	for _, p := range slices.Sorted(maps.Keys(s.copies)) {
		c := s.copies[p]
		ks.Copies = append(ks.Copies, keptCopy{Path: p, Stamp: c.stamp, Alg: c.want.Alg, Sum: c.want.Sum, SHA256: c.want.SHA256})
		win(c.stamp)
	}
	for h, held := range s.holders {
		ks.Holders = append(ks.Holders, keptHolders{Dir: h.dir, Entry: h.entry, Held: held})
	}
	return ks
}

// set is the stamp set ks keeps.
func (ks *keptStamps) set() *stampSet {
	if ks == nil {
		return nil
	}
	s := &stampSet{taken: time.Unix(0, ks.Taken), window: time.Duration(ks.Window), skip: ks.Skip,
		files: make(map[string]fileStamp, len(ks.Files)), dirs: make(map[string]dirStamp, len(ks.Dirs)),
		copies: make(map[string]copyStamp, len(ks.Copies)), holders: make(map[search]cas.Digest, len(ks.Holders)),
		listed: map[string]bool{}, now: time.Now}
	if len(ks.DevWin) > 0 {
		s.devWin = make(map[uint64]time.Duration, len(ks.DevWin))
		for d, w := range ks.DevWin {
			s.devWin[d] = time.Duration(w)
		}
	}
	for _, f := range ks.Files {
		s.files[f.Path] = fileStamp{exists: f.Exists, stamp: f.Stamp, digest: f.Digest, untrusted: f.Untrusted}
	}
	for _, d := range ks.Dirs {
		s.dirs[d.Path] = dirStamp{exists: d.Exists, listed: d.Listed, exact: d.Exact, refused: d.Refused, stamp: d.Stamp, listing: d.Listing}
	}
	for _, c := range ks.Copies {
		s.copies[c.Path] = copyStamp{stamp: c.Stamp, want: cas.FileDigest{Alg: c.Alg, Sum: c.Sum, SHA256: c.SHA256}}
	}
	for _, h := range ks.Holders {
		s.holders[search{dir: h.Dir, entry: h.Entry}] = h.Held
	}
	return s
}

// ---- descriptors ----

// descriptorKey is what a host process's descriptor depends on: the process's identity (the
// pack, its directory, the runtime home, its launch), what pack/describe tells it, and the stamps
// of the pack's files. "" when it cannot be taken.
func (m *Manager) descriptorKey(p *hostProc) string {
	if p.disk == nil {
		return ""
	}
	hs := sha256.New()
	params, _ := json.Marshal(m.describeParams(p.name))
	hs.Write([]byte(p.key))
	hs.Write([]byte{0})
	hs.Write(params)
	hs.Write([]byte{0})
	if !stampPackFiles(hs, p.dir, p.disk) {
		return ""
	}
	return hex.EncodeToString(hs.Sum(nil))
}

// describeParams is what pack/describe tells the host of pack.
func (m *Manager) describeParams(pack string) protocol.DescribeParams {
	cache := m.packCache(pack)
	return protocol.DescribeParams{
		Contract:          protocol.ContractVersion,
		JkdVersion:        m.cfg.JkdVersion,
		MemoryBudgetBytes: m.cfg.MemoryBudget,
		Offline:           m.cfg.Offline,
		Platform:          m.cfg.Platform,
		Cache:             cache,
		Fetch:             m.cfg.Fetch != nil && cache != nil,
	}
}

// rememberedDescriptor is the descriptor the plan cache's file keeps for pack's host when it was
// given by a process of p's key, now p's own (known); nil otherwise.
func (m *Manager) rememberedDescriptor(h *Host, p *hostProc) *protocol.Descriptor {
	m.memo.load()
	k := m.memo.keep
	if k == nil {
		return nil
	}
	m.memo.mu.Lock()
	rec, ok := k.descs[h.name]
	m.memo.mu.Unlock()
	if !ok {
		return nil
	}
	key := m.descriptorKey(p)
	var d protocol.Descriptor
	if key == "" || key != rec.Key || json.Unmarshal(rec.Desc, &d) != nil || validateDescriptor(h.name, d) != nil {
		m.memo.mu.Lock()
		if k.descs[h.name].Key == rec.Key {
			delete(k.descs, h.name) // not asked again; the file loses it at its next write
		}
		m.memo.mu.Unlock()
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.known == nil {
		p.known, p.descKey = &d, key
	}
	return p.known
}

// liveDescs are the descriptors the manager's out-of-process hosts gave (or took from a file)
// under a key.
func (m *Manager) liveDescs() []keptDesc {
	m.mu.Lock()
	hosts := slices.Collect(maps.Values(m.hosts))
	m.mu.Unlock()
	var out []keptDesc
	for _, h := range hosts {
		if h.inproc != nil {
			continue
		}
		p := h.current()
		if p == nil {
			continue
		}
		p.mu.Lock()
		d, key := p.known, p.descKey
		p.mu.Unlock()
		if d == nil || key == "" {
			continue
		}
		if b, err := json.Marshal(d); err == nil {
			out = append(out, keptDesc{Pack: h.name, Key: key, Desc: b})
		}
	}
	return out
}

// ---- secrets ----

// secretIn reports whether answer holds the value of a secret of the request's environment (its
// env, as plan/actions and deps/resolve receive it under the descriptor's planEnv): a variable
// whose name reads as a credential, one of jk's own, or one a .env file of dirs declares. Such an
// answer is kept in memory only (secrets.MinLength bounds what counts, as for masking).
func secretIn(params any, answer []byte, dirs []string) bool {
	b, err := json.Marshal(params)
	if err != nil {
		return true
	}
	var req struct {
		Env map[string]string `json:"env"`
	}
	if json.Unmarshal(b, &req) != nil || len(req.Env) == 0 {
		return false
	}
	var vals []string
	for k, v := range req.Env {
		if secrets.LooksSecret(k) || secrets.Own(k) {
			vals = append(vals, v)
		}
	}
	vals = append(vals, secrets.Declared(dirs, nil, func(k string) (string, bool) { v, ok := req.Env[k]; return v, ok })...)
	return secrets.New(vals...).InJSON(answer)
}
