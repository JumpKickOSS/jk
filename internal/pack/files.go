package pack

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/osfile"
)

// Digests here are lower-case SHA-256 hex. A file's digest is the hash of its bytes; a
// directory's is the hash of its regular files' lines "<relative path>\x00<file digest>\n",
// sorted by path, so it names the tree's content and layout and nothing else (no mtimes, no
// modes, no empty directories).

func pdigest(h string) string { return "sha256:" + h }

// treeDigest hashes the files (relative paths and digests) of a tree.
func treeDigest(files map[string]string) string {
	rels := sortedKeys(files)
	h := sha256.New()
	for _, r := range rels {
		fmt.Fprintf(h, "%s\x00%s\n", r, files[r])
	}
	return hex.EncodeToString(h.Sum(nil))
}

type stampedDigest struct {
	stamp  fstamp.Stamp
	digest string
}

// digests remembers file digests by path while the file's stamp (size, modification and change
// times, identity) holds, so a no-op build re-reads no input or output it already hashed: a check
// costs one stat per file. It is kept across daemons in the digest files (digestkeep.go).
var digests sync.Map // string -> stampedDigest

// maxRemembered bounds the memo: past it every remembered digest is forgotten at once (the next
// check of each file re-reads it), so the memo cannot grow with every path ever hashed over a
// daemon's life. Each entry costs about 200 bytes; jk's own tree with its outputs is ~60,000.
// Atomic: a test lowers it while an earlier test's background settle pass may still remember.
var maxRemembered = func() *atomic.Int64 { var m atomic.Int64; m.Store(1 << 18); return &m }()

var remembered atomic.Int64

func remember(p string, sd stampedDigest) {
	if old, loaded := digests.Swap(p, sd); loaded {
		if old != sd {
			digestsChanged()
		}
		return
	}
	if remembered.Add(1) > maxRemembered.Load() {
		digests.Clear()
		remembered.Store(0)
	}
	digestsChanged()
}

func forget(p string) {
	if _, loaded := digests.LoadAndDelete(p); loaded {
		remembered.Add(-1)
		digestsChanged()
	}
}

// racyWindow, when not negative, is the racy window of every file (tests); negative, each file's
// is its file system's (fstamp.WindowFor: a probed tick, else 2 s). A file written within the
// window of when it was hashed could change again in the same timestamp tick without its stamp
// moving (git's racy-clean rule), so such a digest is used once and not kept.
var racyWindow = func() *atomic.Int64 { v := new(atomic.Int64); v.Store(-1); return v }()

// racyWin is racyWindow's value now.
func racyWin() time.Duration { return time.Duration(racyWindow.Load()) }

// setRacyWindow sets racyWindow and returns the call that puts the old value back (tests). The
// value is atomic because a settle pass of an earlier build may still be reading it.
func setRacyWindow(d time.Duration) func() {
	old := racyWindow.Swap(int64(d))
	return func() { racyWindow.Store(old) }
}

// windowOf is the racy window of a file of stamp st.
func windowOf(st fstamp.Stamp) time.Duration {
	if w := racyWin(); w >= 0 {
		return w
	}
	return fstamp.WindowFor(st)
}

// sumFile is the digest of the regular file p, whose stat is fi.
func sumFile(p string, fi fs.FileInfo) (string, error) {
	return sumFileIn(p, fi, true)
}

// sumFileIn is sumFile. A digest too close to the file's write is used once and, when settle is
// set, the file queued to be hashed again once its window has passed (settleLater), so the next
// build finds it remembered: an action's outputs are hashed the moment they are written, and
// without that every output of a build was hashed again by the build after it.
func sumFileIn(p string, fi fs.FileInfo, settle bool) (string, error) {
	st := fstamp.Of(p, fi)
	if v, ok := digests.Load(p); ok && v.(stampedDigest).stamp == st {
		return v.(stampedDigest).digest, nil
	}
	d, _, err := cas.SumFile(p)
	if err != nil {
		return "", err
	}
	if !st.Racy(time.Now(), windowOf(st)) {
		remember(p, stampedDigest{stamp: st, digest: d.String()})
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
	w := windowOf(st)
	time.AfterFunc(w+w/8+10*time.Millisecond, settlePass)
}

// settlePass hashes again, and so remembers, each queued file still as it was when it was
// queued; one written again since is left to whoever reads it next, and one still inside its own
// window (a file system with a longer one than the file that armed the pass) waits for the next.
func settlePass() { settleBatch(true) }

// settleNow settles at once every queued file whose window has passed, and waits for a pass
// already under way, so the memo about to be written holds them: at a daemon's drain the timer's
// pass would come after the last write, and the next daemon read those files again (the outputs
// of the last build, hashed as they were written). One still inside its window is dropped: no
// digest can vouch for it yet, and its next reader hashes it.
func settleNow() {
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

// maxSettleWait bounds how long settleNow waits for a pass under way.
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
		if now := time.Now(); st.Racy(now, windowOf(st)) {
			// Queued just before this pass: the next one. A write time in the future never
			// leaves the window and is dropped.
			if requeue && !st.Changed().After(now) {
				settleLater(p, st)
			}
			continue
		}
		_, _ = sumFileIn(p, fi, false)
	}
	settling.mu.Lock()
	settling.running--
	settling.passes++
	settling.mu.Unlock()
}

// digestPath digests a file or directory. For a directory files holds every regular file under
// it, absolute; for a file, the file.
func digestPath(p string) (digest string, files []string, err error) {
	digest, files, _, err = digestTree(p)
	return digest, files, err
}

// digestTree is digestPath, and the tree's symbolic links ("<relative path>\x00<target>", sorted).
// A link under a directory is not followed: it is the line "<relative path>\x00link:<target>" in
// the tree's digest, so a tree of regular files digests as it always did and a link's target is
// part of the content. p itself is followed when it is a link to a directory: an action that reads
// through it reads what is behind it.
func digestTree(p string) (digest string, files []string, links []string, err error) {
	fi, err := os.Stat(p)
	if err != nil {
		return "", nil, nil, err
	}
	if !fi.IsDir() {
		d, err := sumFile(p, fi)
		if err != nil {
			return "", nil, nil, err
		}
		return d, []string{p}, nil, nil
	}
	sums := map[string]string{}
	real := osfile.FollowDir(p)
	err = filepath.WalkDir(real, func(f string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(real, f)
		if real != p {
			f = filepath.Join(p, rel) // as the caller spells it
		}
		if de.Type()&fs.ModeSymlink != 0 {
			t, err := os.Readlink(f)
			if err != nil {
				return err
			}
			sums[filepath.ToSlash(rel)] = "link:" + filepath.ToSlash(t)
			links = append(links, filepath.ToSlash(rel)+"\x00"+filepath.ToSlash(t))
			return nil
		}
		if !de.Type().IsRegular() {
			return nil
		}
		info, err := de.Info()
		if err != nil {
			return err
		}
		d, err := sumFile(f, info)
		if err != nil {
			return err
		}
		sums[filepath.ToSlash(rel)] = d
		files = append(files, f)
		return nil
	})
	if err != nil {
		return "", nil, nil, err
	}
	sort.Strings(files)
	sort.Strings(links)
	return treeDigest(sums), files, links, nil
}

// entryDigest is the key token of one glob match, and the content digest to hand a worker ("" for
// a link to a directory). A link is "link:<target>", followed by "@<digest>" when it resolves to a
// regular file (so an edit through the link moves the key); a link to a directory is not
// followed: what it names is its own member's or action's input.
func entryDigest(p string) (token, digest string, err error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return "", "", err
	}
	if fi.Mode()&fs.ModeSymlink == 0 {
		d, _, err := digestPath(p)
		return d, d, err
	}
	t, err := os.Readlink(p)
	if err != nil {
		return "", "", err
	}
	token = "link:" + filepath.ToSlash(t)
	if ti, err := os.Stat(p); err == nil && ti.Mode().IsRegular() {
		d, err := sumFile(p, ti)
		if err != nil {
			return "", "", err
		}
		return token + "@" + d, d, nil
	}
	return token, "", nil
}

// namesSkip is what a Names input under base leaves out: the plan's in-tree outputs and jkd's
// output root (pa.skip), and what an exclude pattern (relative to base, as a glob's) matches.
func namesSkip(pa *PlannedAction, base string, exclude []string) func(abs, rel string, dir bool) bool {
	excluded := excludeMatcher(exclude)
	return func(abs, _ string, dir bool) bool {
		if pa.skip[abs] {
			return true
		}
		rel, err := filepath.Rel(base, abs)
		return err == nil && excluded(filepath.ToSlash(rel), dir)
	}
}

// namesFilter names what namesSkip leaves out, for treekey.Names to remember a directory's part
// under: the exclude patterns and the skipped paths.
func namesFilter(pa *PlannedAction, exclude []string) string {
	skipped := slices.Sorted(maps.Keys(pa.skip))
	h := sha256.New()
	for _, s := range append(slices.Clone(exclude), "\x00") {
		h.Write([]byte(s + "\n"))
	}
	for _, s := range skipped {
		h.Write([]byte(s + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// excludeMatcher reports whether a /-separated relative path matches one of exclude's patterns:
// the pattern itself, or for a directory, a pattern ending in "/**" without that ending.
func excludeMatcher(exclude []string) func(rel string, dir bool) bool {
	var ex [][]string
	for _, e := range exclude {
		ex = append(ex, strings.Split(e, "/"))
	}
	return func(rel string, dir bool) bool {
		name := strings.Split(rel, "/")
		for _, e := range ex {
			if matchSegs(e, name) {
				return true
			}
			if dir && len(e) > 1 && e[len(e)-1] == "**" && matchSegs(e[:len(e)-1], name) {
				return true
			}
		}
		return false
	}
}

// Excludes is whether a path relative to a tree (/-separated; dir, a directory) matches one of the
// exclude patterns, as an input's do.
func Excludes(patterns []string) func(rel string, dir bool) bool { return excludeMatcher(patterns) }

// globBase is the directories a pattern names before its first wildcard.
func globBase(pattern string) string {
	segs := strings.Split(pattern, "/")
	fixed := 0
	for fixed < len(segs)-1 && !strings.ContainsAny(segs[fixed], "*?[") {
		fixed++
	}
	return path.Join(segs[:fixed]...)
}

// globFiles returns the regular files and symbolic links under root matching pattern (relative,
// /-separated, with path.Match segments and ** for any number of segments), as sorted relative
// paths. A match of an exclude pattern is dropped, and a directory one names (the pattern, or the
// pattern without a trailing "/**") is not walked; nor is any directory in skip (absolute paths:
// the plan's in-tree outputs), nor one no file of which the pattern can match. The directory the
// pattern's fixed part names is followed when it is a link; a link below it is not.
func globFiles(root, pattern string, exclude []string, skip map[string]bool) ([]string, error) {
	segs := strings.Split(pattern, "/")
	excluded := excludeMatcher(exclude)
	start := filepath.Join(root, filepath.FromSlash(globBase(pattern)))
	var out []string
	real := osfile.FollowDir(start)
	err := filepath.WalkDir(real, func(f string, de fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && f == real {
				return filepath.SkipAll
			}
			return err
		}
		if real != start {
			below, _ := filepath.Rel(real, f)
			f = filepath.Join(start, below) // as the caller spells it
		}
		rel, _ := filepath.Rel(root, f)
		rel = filepath.ToSlash(rel)
		if de.IsDir() {
			if f != start && (skip[f] || excluded(rel, true) || !reaches(segs, strings.Split(rel, "/"))) {
				return filepath.SkipDir
			}
			return nil
		}
		if !de.Type().IsRegular() && de.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		if skip[f] || excluded(rel, false) {
			return nil
		}
		if matchSegs(segs, strings.Split(rel, "/")) {
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// reaches reports whether pat can match a path below the directory dir.
func reaches(pat, dir []string) bool {
	for i, d := range dir {
		if i == len(pat) {
			return false
		}
		if pat[i] == "**" {
			return true
		}
		if ok, _ := path.Match(pat[i], d); !ok {
			return false
		}
	}
	return len(pat) > len(dir)
}

func matchSegs(pat, name []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for i := 0; i <= len(name); i++ {
				if matchSegs(pat[1:], name[i:]) {
					return true
				}
			}
			return false
		}
		if len(name) == 0 {
			return false
		}
		if ok, _ := path.Match(pat[0], name[0]); !ok {
			return false
		}
		pat, name = pat[1:], name[1:]
	}
	return len(name) == 0
}
