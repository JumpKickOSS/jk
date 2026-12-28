package release

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/proc"
)

// Owned is a home this process may change: the one its own executable is installed in. Only Own
// makes one, and every function that writes under a home's bin, packs or versions (but a version's
// last-used mark) or runs a home's binary again takes one, so a jk whose JK_HOME names another home
// cannot reach them by mistake. The activation lock checks it again once held (lockHome).
type Owned struct {
	dir string // the home's real path
	exe string // the executable installed in it that this process runs as
}

// errNotOwned is an Owned that Own did not make.
var errNotOwned = errors.New("this jk may not change that home: it is not the home this jk is installed in")

// Own is home, when the real path of exe (this process's executable) is <home>/bin/jk (or jkx, or
// <home>/versions/<v>/bin/jk) and home's bin, versions, packs and pack-payloads are its own
// directories (SameHome); otherwise an error saying why. home may be relative, or a link to the home.
func Own(home, exe string) (Owned, error) {
	if why := SameHome(home, exe); why != "" {
		return Owned{}, errors.New(why)
	}
	return Owned{dir: InstalledHome(exe), exe: exe}, nil
}

// Dir is the home's real path. Every message about an owned home names its files under it,
// whatever spelling the home was given (relative, through a link, or by Windows' 8.3 short name,
// as a runner's TEMP is): one path for one directory, the one an activation writes.
func (o Owned) Dir() string { return o.dir }

// IsZero reports whether o is no home (Own failed, or was not asked).
func (o Owned) IsZero() bool { return o.dir == "" }

// homeFS is a home's files opened once at its real path (os.Root): every path below is relative to
// it, in slash form, and a directory swapped for a link after the layout was checked cannot carry
// a read or a write out of the home.
type homeFS struct {
	dir  string
	root *os.Root
}

func openHome(dir string) (*homeFS, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &homeFS{dir: dir, root: r}, nil
}

// ownFS opens o's home for a write outside an activation (a refusal, the last check), checked as
// lockHome checks it (checkOwned) through the root it writes through.
func ownFS(o Owned) (*homeFS, error) {
	if o.IsZero() {
		return nil, errNotOwned
	}
	h, err := openHome(o.dir)
	if err != nil {
		return nil, err
	}
	if err := h.checkOwned(o); err != nil {
		h.close()
		return nil, err
	}
	return h, nil
}

// checkOwned is the one check before a home is changed: it is still the home o's binary is
// installed in, and its directories are its own (checkLayout).
func (h *homeFS) checkOwned(o Owned) error {
	if !SameDir(InstalledHome(o.exe), o.dir) {
		return fmt.Errorf("%s is no longer the home %s is installed in: nothing changed", o.dir, o.exe)
	}
	return h.checkLayout()
}

func (h *homeFS) close() { _ = h.root.Close() }

func fromSlash(rel string) string { return filepath.FromSlash(rel) }

// abs is rel's path, for messages.
func (h *homeFS) abs(rel string) string { return filepath.Join(h.dir, fromSlash(rel)) }

func tempSuffix() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return proc.CurrentOwner().FileName() + "-" + strconv.FormatInt(time.Now().UnixNano(), 36) + hex.EncodeToString(b[:])
}

// tempLeft reports whether the file name of home, a temporary named by tempSuffix after its
// prefix's ".tmp-" and last written at mod, was left by a process no longer running (killed while
// it wrote).
func tempLeft(home, name string, mod time.Time) bool {
	_, rest, ok := strings.Cut(path.Base(filepath.ToSlash(name)), ".tmp-")
	i := strings.LastIndexByte(rest, '-')
	if !ok || i < 0 {
		return false
	}
	o, ok := proc.ParseOwnerName(rest[:i])
	return ok && ownerLeft(home, o, mod)
}

// ownerLeft reports whether o, whose file of home was last written at mod, no longer runs. One
// in another container is known only by the lock a daemon holds, and a client holds none: its file
// stays for a day.
func ownerLeft(home string, o proc.Owner, mod time.Time) bool {
	if o.Here() {
		return !o.Alive()
	}
	return !o.AliveIn(proc.LivesDir(home)) && staleAside(mod, time.Now())
}

// checkLayout fails unless bin, versions, packs and pack-payloads are each the home's own
// directory, or absent (CheckLayout, through the root).
func (h *homeFS) checkLayout() error {
	for _, d := range []string{"bin", "versions", "packs", payloadsDir} {
		fi, err := h.root.Lstat(d)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			what := "not a directory"
			if t, err := h.root.Readlink(d); err == nil {
				what = "a link to " + t
			}
			return fmt.Errorf("%s is %s: jk changes only a home whose bin, versions, packs and pack-payloads are its own directories; make it one (or install again into a home of its own)", h.abs(d), what)
		}
	}
	return nil
}

func (h *homeFS) readFile(rel string) ([]byte, error) { return h.root.ReadFile(fromSlash(rel)) }

func (h *homeFS) mkdirAll(rel string) error {
	return h.refused(rel, h.root.MkdirAll(fromSlash(rel), 0o755))
}

// refused is err, met at rel, with the path a person finds it at.
func (h *homeFS) refused(rel string, err error) error { return osfile.Refused(h.abs(rel), err) }

func (h *homeFS) remove(rel string) error {
	if err := h.root.Remove(fromSlash(rel)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return h.refused(rel, err)
	}
	return nil
}

func (h *homeFS) removeAll(rel string) error {
	return h.refused(rel, h.root.RemoveAll(fromSlash(rel)))
}

func (h *homeFS) exists(rel string) bool {
	_, err := h.root.Lstat(fromSlash(rel))
	return err == nil
}

func (h *homeFS) isDir(rel string) bool {
	fi, err := h.root.Stat(fromSlash(rel))
	return err == nil && fi.IsDir()
}

// readDir lists rel in the home (nothing when it cannot be read).
func (h *homeFS) readDir(rel string) []fs.DirEntry {
	ents, _ := fs.ReadDir(h.root.FS(), path.Clean("./"+rel))
	return ents
}

// glob is filepath.Glob of a pattern whose last element only has wildcards, in the home.
func (h *homeFS) glob(pattern string) []string {
	dir, pat := path.Split(pattern)
	ents, err := fs.ReadDir(h.root.FS(), path.Clean("./"+dir))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if ok, _ := path.Match(pat, e.Name()); ok {
			out = append(out, path.Join(dir, e.Name()))
		}
	}
	return out
}

// createTemp makes a new file in the home's dir named prefix and a suffix of its own.
func (h *homeFS) createTemp(dir, prefix string) (*os.File, string, error) {
	for range 100 {
		rel := path.Join(dir, prefix+tempSuffix())
		f, err := h.root.OpenFile(fromSlash(rel), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		return f, rel, h.refused(rel, err)
	}
	return nil, "", fmt.Errorf("no temporary name free in %s", h.abs(dir))
}

// renameHeld renames src to dst, trying again for up to two seconds while another process holds
// the file open ([heldOpen]). file is the one of the two its error names.
func (h *homeFS) renameHeld(src, dst, file string) error {
	delay := 10 * time.Millisecond
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := h.root.Rename(fromSlash(src), fromSlash(dst))
		if err == nil || !heldOpen(err) || time.Now().After(deadline) {
			return h.refused(file, err)
		}
		time.Sleep(delay)
		if delay < 160*time.Millisecond {
			delay *= 2
		}
	}
}

// writeSynced writes b to rel durably: a temporary file of its own, synced, renamed over rel, and
// the directory synced.
func (h *homeFS) writeSynced(rel string, b []byte) error {
	f, tmp, err := h.createTemp(path.Dir(rel), "."+path.Base(rel)+".tmp-")
	if err != nil {
		return err
	}
	return h.writeSyncedTo(f, tmp, rel, b)
}

// writeSyncedTo is writeSynced through the temporary file f (at tmp), already open.
func (h *homeFS) writeSyncedTo(f *os.File, tmp, rel string, b []byte) error {
	_, err := f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = h.root.Chmod(fromSlash(tmp), 0o644)
	}
	if err == nil {
		err = h.renameHeld(tmp, rel, rel)
	}
	if err != nil {
		_ = h.root.Remove(fromSlash(tmp))
		return err
	}
	return h.syncDir(path.Dir(rel))
}

// copyIn puts a copy of the home's src at dst through a temporary file of its own beside dst,
// written and synced before placeFile moves it in: two activations never share a temporary name.
// When want is set, the bytes copied must have that sha256 (the version's record), or nothing is
// placed: what is checked is what is copied.
func (h *homeFS) copyIn(src, dst, want string) error {
	in, err := h.root.Open(fromSlash(src))
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, tmp, err := h.createTemp(path.Dir(dst), "."+path.Base(dst)+".new-")
	if err != nil {
		return err
	}
	sum := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, sum), in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if got := hex.EncodeToString(sum.Sum(nil)); err == nil && want != "" && got != want {
		err = fmt.Errorf("%s changed since it was verified (sha256 %s, installed as %s)", h.abs(src), got, want)
	}
	if err == nil {
		err = h.root.Chmod(fromSlash(tmp), fi.Mode().Perm()|0o700)
	}
	if err == nil {
		osfile.ReleasedIn(h.root, fromSlash(tmp))
		err = h.placeFile(tmp, dst)
	}
	if err != nil {
		_ = h.root.Remove(fromSlash(tmp))
	}
	return err
}

// copyTree copies the home's directory src to dst (made), each file checked against want by its
// path relative to base when want is set.
func (h *homeFS) copyTree(src, dst, base string, want map[string]string) error {
	if err := h.mkdirAll(dst); err != nil {
		return err
	}
	return fs.WalkDir(h.root.FS(), src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := path.Join(dst, p[len(src):])
		switch {
		case d.IsDir():
			return h.mkdirAll(rel)
		case !d.Type().IsRegular():
			return nil
		}
		sum := ""
		if want != nil {
			if sum = want[p[len(base)+1:]]; sum == "" {
				return fmt.Errorf("%s is not one of the files it was installed with", h.abs(p))
			}
		}
		return h.copyIn(p, rel, sum)
	})
}

// lockHome takes o's activation lock: tried once when w is nil (a busy lock is a BusyError), else
// waited for as Wait says. Once held it checks again that o is still this executable's home and
// that its layout is its own: every later path of the activation is relative to the root it
// returns.
func lockHome(o Owned, w *Wait) (*homeFS, func(), error) {
	h, err := ownFS(o)
	if err != nil {
		return nil, nil, err
	}
	unlock, err := h.lock(w)
	if err != nil {
		h.close()
		return nil, nil, err
	}
	done := func() { unlock(); h.close() }
	if err := h.checkOwned(o); err != nil { // again, now that nothing else changes it
		done()
		return nil, nil, err
	}
	return h, done, nil
}

func (h *homeFS) lock(w *Wait) (func(), error) {
	if err := h.mkdirAll("versions"); err != nil {
		return nil, err
	}
	rel := path.Join("versions", activationLockFile)
	f, err := openLockFile(h.root, fromSlash(rel), 0o644)
	if err != nil {
		return nil, err
	}
	unlock, ok, err := cas.TryLockOpen(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	if !ok && w == nil {
		f.Close()
		hd, _ := holder(h.dir)
		return nil, &BusyError{Holder: hd}
	}
	start, said := time.Now(), false
	for !ok {
		if time.Since(start) >= lockWaitLimit {
			f.Close()
			hd, pid := holder(h.dir)
			return nil, fmt.Errorf("%s has held %s for more than %s: wait for it to finish, or end it%s, and run this again",
				hd, h.abs(rel), lockWaitLimit, endHint(pid))
		}
		if !said && w.Say != nil && time.Since(start) >= lockNoticeAfter {
			hd, _ := holder(h.dir)
			w.Say("waiting for " + hd + ", which is changing the installed jk (" + h.abs(rel) + ")")
			said = true
		}
		time.Sleep(lockPoll)
		if unlock, ok, err = cas.TryLockOpen(f); err != nil {
			f.Close()
			return nil, err
		}
	}
	hp := path.Join("versions", holderFile)
	_ = h.root.WriteFile(fromSlash(hp), fmt.Appendf(nil, "%d %d %s\n", os.Getpid(), time.Now().Unix(), Doing), 0o644)
	return func() {
		_ = h.root.Remove(fromSlash(hp))
		unlock()
		f.Close()
	}, nil
}

// readLine is the trimmed content of versions/name ("" absent).
func (h *homeFS) readLine(name string) string {
	b, _ := h.readFile(path.Join("versions", name))
	return strings.TrimSpace(string(b))
}

// writeLine writes versions/name durably.
func (h *homeFS) writeLine(name, line string) error {
	if err := h.mkdirAll("versions"); err != nil {
		return err
	}
	return h.writeSynced(path.Join("versions", name), []byte(line+"\n"))
}

// writeFile writes rel in o's home durably, through its root.
func writeFile(o Owned, rel string, b []byte) error {
	h, err := ownFS(o)
	if err != nil {
		return err
	}
	defer h.close()
	if err := h.mkdirAll(path.Dir(rel)); err != nil {
		return err
	}
	return h.writeSynced(rel, b)
}
