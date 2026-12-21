package toolchain

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
)

// Store layout names.
const (
	markerName   = ".jk-toolchain.json"
	usedSuffix   = ".used"
	acceptSuffix = ".accepted.sha256"
	locksDir     = ".locks"
	downloadsDir = ".downloads"
	stageDir     = ".stage"
	trashDir     = ".trash"
	stateDirName = ".state"
)

// Marker is written at the top of every tree the store installs, inside the tree before it is
// renamed into place: a directory with a readable marker is a complete install.
type Marker struct {
	Kind        string   `json:"kind"`
	Identity    string   `json:"identity"`
	Vendor      string   `json:"vendor,omitempty"`
	Version     string   `json:"version"`
	Platform    Platform `json:"platform"`
	HomeSubdir  string   `json:"homeSubdir,omitempty"`
	URL         string   `json:"url,omitempty"`
	SHA256      string   `json:"sha256,omitempty"`
	Unverified  bool     `json:"unverified,omitempty"` // installed on consent, no publisher checksum
	Channels    []string `json:"channels,omitempty"`
	Features    []string `json:"features,omitempty"`
	InstalledMs int64    `json:"installedMs"`
}

// store is the on-disk layout under the root; see the package doc.
type store struct {
	root string
	now  func() time.Time
	sync func(dir string) error
	// waiting, when set, is called as a caller of lock starts to wait for another holder
	// (Config.Waiting).
	waiting func()
}

func (st *store) dir(kind, id string) string      { return filepath.Join(st.root, kind, id) }
func (st *store) stateDir() string                { return filepath.Join(st.root, stateDirName) }
func (st *store) usedPath(kind, id string) string { return st.dir(kind, id) + usedSuffix }
func (st *store) acceptedPath(kind, id string) string {
	return st.dir(kind, id) + acceptSuffix
}

func (st *store) ensureRoot() error {
	if err := os.MkdirAll(st.root, 0o700); err != nil {
		return err
	}
	return os.Chmod(st.root, 0o700)
}

func (st *store) mkdir(parts ...string) (string, error) {
	p := filepath.Join(append([]string{st.root}, parts...)...)
	return p, os.MkdirAll(p, 0o700)
}

// lock takes the cross-process lock of one install, blocking while another process or goroutine
// holds it. The blocking call cannot be interrupted, so it runs on its own goroutine: when ctx
// ends first, lock returns and that goroutine lets go of the lock as soon as it gets it.
func (st *store) lock(ctx context.Context, kind, id string) (func(), error) {
	dir, err := st.mkdir(locksDir, kind)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, id+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	release := func() { unlock(f); f.Close() }
	ok, err := tryLock(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	if ok {
		return release, nil
	}
	if st.waiting != nil {
		st.waiting()
	}
	done := make(chan error, 1)
	go func() { done <- lockWait(f) }()
	select {
	case err := <-done:
		if err != nil {
			f.Close()
			return nil, err
		}
		return release, nil
	case <-ctx.Done():
		go func() {
			if <-done == nil {
				unlock(f)
			}
			f.Close()
		}()
		return nil, ctx.Err()
	}
}

// tryLockNow takes the lock only if it is free.
func (st *store) tryLockNow(kind, id string) (func(), bool) {
	dir, err := st.mkdir(locksDir, kind)
	if err != nil {
		return nil, false
	}
	f, err := os.OpenFile(filepath.Join(dir, id+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false
	}
	if ok, err := tryLock(f); err != nil || !ok {
		f.Close()
		return nil, false
	}
	return func() { unlock(f); f.Close() }, true
}

func readMarker(treeRoot string) (*Marker, error) {
	b, err := os.ReadFile(filepath.Join(treeRoot, markerName))
	if err != nil {
		return nil, err
	}
	var m Marker
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// marker returns the marker of an install, nil when there is no complete install.
func (st *store) marker(kind, id string) *Marker {
	m, err := readMarker(st.dir(kind, id))
	if err != nil || m.Kind != kind || m.Identity != id {
		return nil
	}
	return m
}

// list returns the markers of every complete install of kind, by identity.
func (st *store) list(kind string) []Marker {
	entries, err := os.ReadDir(filepath.Join(st.root, kind))
	if err != nil {
		return nil
	}
	var out []Marker
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if m := st.marker(kind, e.Name()); m != nil {
			out = append(out, *m)
		}
	}
	return out
}

// kinds lists the kind directories present.
func (st *store) kinds() []string {
	entries, err := os.ReadDir(st.root)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() && ValidKind(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out
}

// touch records that an install was used, at most once in UseStampEvery.
func (st *store) touch(kind, id string) {
	p := st.usedPath(kind, id)
	now := st.now()
	if fi, err := os.Stat(p); err == nil {
		if d := now.Sub(fi.ModTime()); d >= 0 && d < UseStampEvery {
			return
		}
		_ = os.Chtimes(p, now, now)
		return
	}
	if f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		f.Close()
		_ = os.Chtimes(p, now, now)
	}
}

// lastUsed is the last recorded use, else the install time. A stamp in the future (a clock set
// back, another machine's clock on a shared home) is a use now.
func (st *store) lastUsed(m Marker) time.Time {
	if fi, err := os.Stat(st.usedPath(m.Kind, m.Identity)); err == nil {
		if now := st.now(); fi.ModTime().After(now) {
			return now
		}
		return fi.ModTime()
	}
	return time.UnixMilli(m.InstalledMs)
}

func randomTag() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// newStage makes a fresh staging directory for one install.
func (st *store) newStage(kind, id string) (string, error) {
	dir, err := st.mkdir(stageDir)
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, kind+"-"+id+"-"+randomTag())
	return p, os.Mkdir(p, 0o700)
}

// place renames a finished tree into its install name. When the name is taken by a complete
// install (another process won), that install stands and the tree is discarded; an empty directory
// in the way is removed first, and a tree whose marker this jk does not read (another jk's format,
// or damaged: no install to it) is taken out of the way as an install is removed.
func (st *store) place(tree, kind, id string) error {
	if _, err := st.mkdir(kind); err != nil {
		return err
	}
	target := st.dir(kind, id)
	if fi, err := os.Lstat(target); err == nil && fi.IsDir() {
		_ = os.Remove(target) // only succeeds when empty
	}
	if _, err := os.Lstat(target); err == nil && st.marker(kind, id) == nil {
		if err := st.remove(kind, id); err != nil {
			removeTree(tree)
			return fmt.Errorf("toolchain: install %s: a tree this jk does not read is in the way: %w", target, err)
		}
	}
	// The marker makes the tree believed after the rename: its bytes must be durable first.
	if err := st.sync(tree); err != nil {
		return fmt.Errorf("toolchain: install %s: %w", target, err)
	}
	if err := os.Rename(tree, target); err != nil {
		if st.marker(kind, id) != nil {
			removeTree(tree)
			return nil
		}
		return fmt.Errorf("toolchain: install %s: %w", target, err)
	}
	return nil
}

// remove takes an install out of its name in one rename, then deletes it, so a half-deleted tree
// never reads as an install. A tool still running from it holds its files: on Windows the rename
// waits that out for a moment, then names the holder.
func (st *store) remove(kind, id string) error {
	dir, err := st.mkdir(trashDir)
	if err != nil {
		return err
	}
	dst, err := st.moveAside(dir, kind, id)
	if err != nil {
		return err
	}
	removeTree(dst)
	return nil
}

// moveAside moves an install's tree into the trash directory dir and drops its use stamp: from
// then on it is not an install. The caller deletes the tree it returns.
func (st *store) moveAside(dir, kind, id string) (string, error) {
	src := st.dir(kind, id)
	dst := filepath.Join(dir, kind+"-"+id+"-"+randomTag())
	if err := osfile.MoveAside(src, dst, osfile.HeldWait); err != nil {
		return "", err
	}
	_ = os.Remove(st.usedPath(kind, id))
	return dst, nil
}

// removeTree deletes a tree, making read-only directories writable first.
func removeTree(p string) {
	if err := os.RemoveAll(p); err == nil {
		return
	}
	_ = filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(q, 0o700)
		}
		return nil
	})
	_ = os.RemoveAll(p)
}

// sweep deletes entries of a scratch directory older than age.
func (st *store) sweep(name string, age time.Duration) (removed []string) {
	dir := filepath.Join(st.root, name)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	now := st.now()
	for _, e := range entries {
		fi, err := e.Info()
		if err != nil || now.Sub(fi.ModTime()) < age {
			continue
		}
		p := filepath.Join(dir, e.Name())
		removeTree(p)
		removed = append(removed, p)
	}
	sort.Strings(removed)
	return removed
}

// recordAccepted writes the digest an unverified install was accepted with.
func (st *store) recordAccepted(kind, id, digest string) error {
	if _, err := st.mkdir(kind); err != nil {
		return err
	}
	return cas.WriteFileAtomic(st.acceptedPath(kind, id), []byte(digest+"\n"), 0o600)
}

func (st *store) accepted(kind, id string) string {
	b, err := os.ReadFile(st.acceptedPath(kind, id))
	if err != nil {
		return ""
	}
	d := strings.TrimSpace(string(b))
	if !validHex(d) {
		return ""
	}
	return d
}

var errNoMarker = errors.New("no install marker")
