// Package filesum is jkd's one memo of file digests: a file's SHA-256 by its path, while the file's
// stamp (size, modification and change times, identity) holds, so a check of an unchanged file
// costs one stat. What an action reads and writes (internal/pack) and the trees tests are keyed by
// (internal/treekey) take their digests from it, so a file both name is read once. internal/pack
// keeps it across daemons in the digest files.
//
// Files are read as streams, never whole into memory.
package filesum

import (
	"io/fs"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/fstamp"
)

// Entry is a remembered digest: lower-case SHA-256 hex, and the stamp it holds for.
type Entry struct {
	Stamp  fstamp.Stamp
	Digest string
}

var memo sync.Map // string (path) -> Entry

// maxHeld bounds the memo: past it every remembered digest is forgotten at once (the next check of
// each file re-reads it), so the memo cannot grow with every path ever hashed over a daemon's
// life. Each entry costs about 200 bytes; jk's own tree with its outputs is ~60,000. Atomic: a
// test lowers it while an earlier test's background settle pass may still remember.
var maxHeld = func() *atomic.Int64 { var m atomic.Int64; m.Store(1 << 18); return &m }()

var held atomic.Int64

// onChange is told of each change of the memo (OnChange).
var onChange atomic.Pointer[func()]

// OnChange has f called after each change of the memo; one caller's, the last given.
func OnChange(f func()) { onChange.Store(&f) }

func changed() {
	if f := onChange.Load(); f != nil {
		(*f)()
	}
}

// Held is how many digests are remembered.
func Held() int64 { return held.Load() }

// Load is what is remembered of the file at p, whatever its stamp is now.
func Load(p string) (Entry, bool) {
	v, ok := memo.Load(p)
	if !ok {
		return Entry{}, false
	}
	return v.(Entry), true
}

// Add remembers e for p when nothing is remembered of it and the memo is not full: what an earlier
// daemon kept, which one this daemon hashed outranks. It reports whether e was taken.
func Add(p string, e Entry) bool {
	if held.Load() >= maxHeld.Load() {
		return false
	}
	if _, had := memo.LoadOrStore(p, e); had {
		return false
	}
	held.Add(1)
	return true
}

// Range calls f with each remembered digest until it returns false.
func Range(f func(p string, e Entry) bool) {
	memo.Range(func(k, v any) bool { return f(k.(string), v.(Entry)) })
}

// Reset forgets everything (tests: a daemon's start).
func Reset() {
	memo.Clear()
	held.Store(0)
}

func remember(p string, e Entry) {
	if old, loaded := memo.Swap(p, e); loaded {
		if old != e {
			changed()
		}
		return
	}
	if held.Add(1) > maxHeld.Load() {
		Reset()
	}
	changed()
}

func forget(p string) {
	if _, loaded := memo.LoadAndDelete(p); loaded {
		held.Add(-1)
		changed()
	}
}

// racyWindow, when not negative, is the racy window of every file (tests); negative, each file's
// is its file system's (fstamp.WindowFor: a probed tick, else 2 s). A file written within the
// window of when it was hashed could change again in the same timestamp tick without its stamp
// moving (git's racy-clean rule), so such a digest is used once and not kept.
var racyWindow = func() *atomic.Int64 { v := new(atomic.Int64); v.Store(-1); return v }()

// RacyWindow is the window SetRacyWindow set, negative when each file's is its file system's.
func RacyWindow() time.Duration { return time.Duration(racyWindow.Load()) }

// SetRacyWindow sets every file's racy window (negative: its file system's again) and returns the
// call that puts the old value back; for tests. The value is atomic because a settle pass of an
// earlier build may still be reading it.
func SetRacyWindow(d time.Duration) func() {
	old := racyWindow.Swap(int64(d))
	return func() { racyWindow.Store(old) }
}

// WindowOf is the racy window of a file of stamp st.
func WindowOf(st fstamp.Stamp) time.Duration {
	if w := RacyWindow(); w >= 0 {
		return w
	}
	return fstamp.WindowFor(st)
}

// Sum is the digest of the regular file p, whose stat is fi. A digest too close to the file's
// write is used once, and the file queued to be hashed again once its window has passed (settle),
// so the next build finds it remembered: an action's outputs are hashed the moment they are
// written, and without that every output of a build was hashed again by the build after it.
func Sum(p string, fi fs.FileInfo) (string, error) { return sum(p, fi, true) }

// sumFile reads and hashes a file; a test makes it slow.
var sumFile = func(p string) (cas.Digest, error) {
	d, _, err := cas.SumFile(p)
	return d, err
}

func sum(p string, fi fs.FileInfo, settle bool) (string, error) {
	st := fstamp.Of(p, fi)
	if e, ok := Load(p); ok && e.Stamp == st {
		return e.Digest, nil
	}
	// Judged when the read begins, not when it ends: a slow read of a file written just before would
	// carry it out of its window, and a write in the same tick, made while it was read, be missed.
	taken := time.Now()
	d, err := sumFile(p)
	if err != nil {
		return "", err
	}
	if !st.Racy(taken, WindowOf(st)) {
		remember(p, Entry{Stamp: st, Digest: d.String()})
	} else {
		forget(p)
		if settle {
			settleLater(p, st)
		}
	}
	return d.String(), nil
}

// settling holds the files hashed inside the racy window, to hash again in the background once
// it has passed: a pass is armed when the first is queued and takes every file queued by then.
var settling struct {
	mu      sync.Mutex
	pending map[string]fstamp.Stamp
	armed   bool
	running int   // passes that have taken their batch and not finished it, for tests
	passes  int64 // passes run, for tests
}

// maxSettling bounds the files one pass holds; past it a racy file is simply not settled.
const maxSettling = 1 << 16

func settleLater(p string, st fstamp.Stamp) {
	settling.mu.Lock()
	defer settling.mu.Unlock()
	if settling.pending == nil {
		settling.pending = map[string]fstamp.Stamp{}
	}
	if len(settling.pending) >= maxSettling {
		return
	}
	settling.pending[p] = st
	if settling.armed {
		return
	}
	settling.armed = true
	w := WindowOf(st)
	time.AfterFunc(w+w/8+10*time.Millisecond, settlePass)
}

// settlePass hashes again, and so remembers, each queued file still as it was when it was
// queued; one written again since is left to whoever reads it next, and one still inside its own
// window (a file system with a longer one than the file that armed the pass) waits for the next.
func settlePass() { settleBatch(true) }

// SettleNow settles at once every queued file whose window has passed, and waits for a pass
// already under way, so the memo about to be written holds them: at a daemon's drain the timer's
// pass would come after the last write, and the next daemon read those files again (the outputs
// of the last build, hashed as they were written). One still inside its window is dropped: no
// digest can vouch for it yet, and its next reader hashes it.
func SettleNow() {
	settleBatch(false)
	for deadline := time.Now().Add(maxSettleWait); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		settling.mu.Lock()
		running := settling.running
		settling.mu.Unlock()
		if running == 0 {
			return
		}
	}
}

// maxSettleWait bounds how long SettleNow waits for a pass under way.
const maxSettleWait = 5 * time.Second

// settleBatch takes the queued files and hashes again each one out of its window; one still
// inside it is queued for the next pass when requeue is set (a timer's pass), else dropped.
func settleBatch(requeue bool) {
	settling.mu.Lock()
	batch := settling.pending
	settling.pending, settling.armed = nil, false
	settling.running++
	settling.mu.Unlock()
	for p, st := range batch {
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() || fstamp.Of(p, fi) != st {
			continue
		}
		if now := time.Now(); st.Racy(now, WindowOf(st)) {
			// Queued just before this pass: the next one. A write time in the future never
			// leaves the window and is dropped.
			if requeue && !st.Changed().After(now) {
				settleLater(p, st)
			}
			continue
		}
		_, _ = sum(p, fi, false)
	}
	settling.mu.Lock()
	settling.running--
	settling.passes++
	settling.mu.Unlock()
}
