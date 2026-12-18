package pack

import (
	"encoding/gob"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/fstamp"
)

// The digest memo's files (keep.go): one per workspace and output root, holding the remembered
// digests of the paths under them, and one shared by every other path. A workspace's file is read
// when its manager first plans (the shared one with it), and every file read is written again
// once the memo has stood still for keepDelay, and at a manager's shutdown, after the files waiting to be settled are (settleNow). An entry is kept only
// as the memo holds it: hashed outside its racy window (sumFileIn), under the window its device
// had then, and trusted again only while its stamp holds.

// digestShard is one digest file.
type digestShard struct {
	path   string
	header keepHeader // Root and Out: the paths it holds are under them; both "" for the shared one
	once   sync.Once
	loaded atomic.Bool
	users  int // managers holding it (digestKeep.mu): the last one's shutdown writes it a last time
}

type keptDigest struct {
	Path   string
	Stamp  fstamp.Stamp
	Digest string
}

var digestKeep struct {
	mu     sync.Mutex
	shards map[string]*digestShard // by file
	write  sync.Mutex
	on     atomic.Bool  // a shard was read: changes are written
	dirty  atomic.Bool  // the memo changed since the last write
	armed  atomic.Bool  // a write is waiting for the memo to stand still
	last   atomic.Int64 // the last change, Unix ns
	// loaded and written count entries read and files written (tests, the log).
	loaded, written atomic.Int64
	delay           time.Duration
}

// DigestMemoStats is what the digest memo holds and what its files gave since jkd started.
type DigestMemoStats struct {
	Remembered int64 // digests held
	Loaded     int64 // read from files an earlier daemon kept
	Written    int64 // files written
}

// DigestMemo reports the digest memo's counters.
func DigestMemo() DigestMemoStats {
	return DigestMemoStats{Remembered: remembered.Load(), Loaded: digestKeep.loaded.Load(), Written: digestKeep.written.Load()}
}

// shardFor is the shard of file path (one value per file in the process).
func shardFor(path string, h keepHeader) *digestShard {
	digestKeep.mu.Lock()
	defer digestKeep.mu.Unlock()
	if digestKeep.shards == nil {
		digestKeep.shards = map[string]*digestShard{}
	}
	if s := digestKeep.shards[path]; s != nil && s.header == h {
		s.users++
		return s
	}
	s := &digestShard{path: path, header: h, users: 1}
	digestKeep.shards[path] = s
	return s
}

// releaseDigests writes the memo's changes and lets go of the manager's shards: one no manager
// holds any more is not written again (its workspace's manager is gone).
func (m *Manager) releaseDigests() error {
	if len(m.digestShards) == 0 {
		return nil
	}
	settleNow()
	err := flushDigests()
	digestKeep.mu.Lock()
	defer digestKeep.mu.Unlock()
	for _, s := range m.digestShards {
		if s.users--; s.users <= 0 && digestKeep.shards[s.path] == s {
			delete(digestKeep.shards, s.path)
		}
	}
	m.digestShards = nil
	return err
}

// keepDigests gives the manager its digest shards, when the configuration names a directory.
func (m *Manager) keepDigests() {
	if m.cfg.DigestDir == "" || m.cfg.WorkspaceRoot == "" {
		return
	}
	h, ok := m.keepHeader()
	if !ok {
		return
	}
	shared := h
	shared.Root, shared.Out = "", ""
	m.digestShards = []*digestShard{
		shardFor(filepath.Join(m.cfg.DigestDir, keepName(h.Version, h.Root, h.Out)), h),
		shardFor(filepath.Join(m.cfg.DigestDir, keepName(h.Version, "", "")), shared),
	}
}

// loadDigests reads the manager's digest files, once each per daemon.
func (m *Manager) loadDigests() {
	for _, s := range m.digestShards {
		s.load()
	}
}

// load puts the shard's entries into the memo, where it holds none for the path (one this daemon
// hashed wins), up to its bound.
func (s *digestShard) load() {
	s.once.Do(func() {
		n := int64(0)
		// Each chunk goes into the memo as it is read: an entry is trusted only while its stamp
		// holds, so one taken from a file whose later chunks do not read is as good as any.
		ok, present := readKept(s.path, digestKeepMagic, s.header, func(dec *gob.Decoder) error {
			for {
				// A new slice each time: gob leaves a zero field of an element it decodes into
				// as it was, so a reused one would keep the last chunk's values.
				var chunk []keptDigest
				if err := dec.Decode(&chunk); err != nil {
					return err
				}
				if len(chunk) == 0 {
					return nil
				}
				for _, e := range chunk {
					if remembered.Load() >= maxRemembered.Load() {
						break
					}
					if _, had := digests.LoadOrStore(e.Path, stampedDigest{stamp: e.Stamp, digest: e.Digest}); !had {
						remembered.Add(1)
						n++
					}
				}
			}
		})
		digestKeep.loaded.Add(n)
		s.loaded.Store(true)
		digestKeep.on.Store(true)
		if !ok && present {
			digestsChanged() // replaced at the next write
		}
	})
}

// digestsChanged notes a change of the memo to write, once it stands still.
func digestsChanged() {
	if !digestKeep.on.Load() {
		return
	}
	digestKeep.last.Store(time.Now().UnixNano())
	digestKeep.dirty.Store(true)
	if digestKeep.armed.CompareAndSwap(false, true) {
		time.AfterFunc(digestDelay(), flushDigestsQuiet)
	}
}

func digestDelay() time.Duration {
	if d := digestKeep.delay; d > 0 {
		return d
	}
	return keepDelay
}

func flushDigestsQuiet() {
	if wait := digestDelay() - time.Since(time.Unix(0, digestKeep.last.Load())); wait > 0 {
		time.AfterFunc(wait, flushDigestsQuiet)
		return
	}
	digestKeep.armed.Store(false)
	_ = flushDigests()
}

// flushDigests writes every shard read in this daemon, when the memo changed: each path goes to
// the workspace shard whose root or output root holds it (the deepest), else to the shared one.
func flushDigests() error {
	digestKeep.write.Lock()
	defer digestKeep.write.Unlock()
	if !digestKeep.dirty.Swap(false) {
		return nil
	}
	digestKeep.mu.Lock()
	var shards []*digestShard
	var shared *digestShard
	for _, s := range digestKeep.shards {
		switch {
		case !s.loaded.Load():
		case s.header.Root == "":
			shared = s
		default:
			shards = append(shards, s)
		}
	}
	digestKeep.mu.Unlock()
	// shardOf is the shard that keeps path p: the workspace shard whose root or output root
	// holds it (the deepest), else the shared one (nil without one).
	shardOf := func(p string) *digestShard {
		var best *digestShard
		depth := -1
		for _, s := range shards {
			for _, r := range []string{s.header.Root, s.header.Out} {
				if r != "" && len(r) > depth && under(r, p) {
					best, depth = s, len(r)
				}
			}
		}
		if best == nil {
			return shared
		}
		return best
	}
	var first error
	if shared != nil {
		shards = append(shards, shared)
	}
	for _, s := range shards {
		// One pass over the memo per file, its entries encoded a chunk at a time.
		err := writeKept(s.path, digestKeepMagic, func(enc *gob.Encoder) error {
			if err := enc.Encode(s.header); err != nil {
				return err
			}
			chunk := make([]keptDigest, 0, keepChunk)
			var err error
			n := 0
			digests.Range(func(k, v any) bool {
				p, sd := k.(string), v.(stampedDigest)
				if shardOf(p) != s || (s == shared && n >= sharedDigestMax) {
					return true
				}
				n++
				if chunk = append(chunk, keptDigest{Path: p, Stamp: sd.stamp, Digest: sd.digest}); len(chunk) == keepChunk {
					err = enc.Encode(chunk)
					chunk = chunk[:0]
				}
				return err == nil
			})
			if err != nil {
				return err
			}
			if len(chunk) > 0 {
				if err := enc.Encode(chunk); err != nil {
					return err
				}
			}
			return enc.Encode([]keptDigest{}) // the end
		})
		if err != nil {
			digestKeep.dirty.Store(true)
			if first == nil {
				first = err
			}
			continue
		}
		digestKeep.written.Add(1)
	}
	return first
}

// under reports whether p is root or below it, by their spelling (both absolute and clean).
func under(root, p string) bool {
	if !strings.HasPrefix(p, root) {
		return false
	}
	return len(p) == len(root) || p[len(root)] == os.PathSeparator || strings.HasSuffix(root, string(os.PathSeparator))
}
