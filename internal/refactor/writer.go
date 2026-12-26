package refactor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
)

// The one way a refactoring changes a file. A write takes every change at once: the bytes the plan
// read, the bytes to put there, and where. It
//
//  1. checks every file (still the bytes the plan read, a regular file, writable, no other file at
//     a new path), so what it refuses changed nothing;
//  2. keeps the text of each before the write under the state directory, with a manifest naming
//     them and every name the write will use, on disk before the first source is touched;
//  3. writes every new text beside its place, so a full disk is met before any file changed;
//  4. puts each in place by one rename, the file compared once more right before it.
//
// A failure on the way undoes it. A kill leaves the manifest, which the next refactoring of the
// workspace reads (recoverUndone). Undoing never writes over text the write did not put there: such
// a file is left, named, and the texts before the write are kept.

// fileChange is one file's part of a write.
type fileChange struct {
	path string // the file as it is, root-relative; "" for a new file
	to   string // where the new text goes, path itself for an edit in place; "" deletes the file
	old  []byte // what the plan read at path
	text []byte // the new text
}

// name is the path a change is spoken of by.
func (c fileChange) name() string {
	if c.path != "" {
		return c.path
	}
	return c.to
}

// writer writes changes. step, when set, is asked before each step ("backup", "manifest", "stage",
// "commit", "moved": a moved file's new text in place and its old path not yet gone, "restore"),
// for tests: an error is that step failing.
type writer struct {
	step func(step, p string) error
}

func (w writer) at(step, p string) error {
	if w.step == nil {
		return nil
	}
	return w.step(step, p)
}

// undoRec is what a write left to undo it, on disk (manifest.json and one file per text before the
// write) before the first source is touched.
type undoRec struct {
	Root string    `json:"root"`
	At   time.Time `json:"at"`
	// Files are the changed files, Made the directories the write makes, outermost first.
	Files []undoFile `json:"files"`
	Made  []string   `json:"made,omitempty"`
	dir   string
	w     writer
}

// undoFile is one change as recorded: Path and To as in fileChange, Blob the file under the record's
// directory holding the text before the write, Was and Wrote the digests of that text and the one
// written ("" for none), Staged and Back the names the new text is written under before it is
// renamed to To, and the old one before it is put back to Path. Case: Path and To are one file
// on this file system, which ignores case.
type undoFile struct {
	Path    string      `json:"path,omitempty"`
	To      string      `json:"to,omitempty"`
	Blob    string      `json:"blob,omitempty"`
	Was     string      `json:"was,omitempty"`
	Wrote   string      `json:"wrote,omitempty"`
	Mode    os.FileMode `json:"mode"`
	Staged  string      `json:"staged,omitempty"`
	Back    string      `json:"back,omitempty"`
	Case    bool        `json:"case,omitempty"`
	touched bool        // the write reached it: only then has undo something to look at
	back    bool        // undone
}

func (f undoFile) name() string {
	if f.Path != "" {
		return f.Path
	}
	return f.To
}

const (
	undoPrefix = "undo-"
	keptPrefix = "kept-"
	manifest   = "manifest.json"
)

// write makes the changes cs under root, all or none, its undo record under state.
func (w writer) write(root, state string, cs []fileChange) (*undoRec, error) {
	cs = slices.DeleteFunc(slices.Clone(cs), func(c fileChange) bool { return c.path == c.to && string(c.old) == string(c.text) })
	slices.SortStableFunc(cs, func(a, b fileChange) int { return strings.Compare(a.name(), b.name()) })
	now := time.Now()
	u := &undoRec{Root: root, At: now, w: w, dir: filepath.Join(state, undoPrefix+strconv.FormatInt(now.UnixNano(), 36))}
	if err := u.check(cs); err != nil {
		return nil, err
	}
	if err := u.backUp(cs); err != nil {
		os.RemoveAll(u.dir)
		return nil, refuse("Nothing was edited: keeping the text of the files before the edits failed (%s).", why(err))
	}
	if p, err := u.stage(cs); err != nil {
		u.undo() // nothing is in place yet: it removes what was staged
		return nil, refuse("Nothing was edited: writing %s failed (%s).", p, why(err))
	}
	for i := range u.Files {
		if err := u.commit(&u.Files[i]); err != nil {
			p := u.Files[i].name()
			r := u.undo()
			if errors.Is(err, errChanged) {
				return nil, refuse("Nothing was kept: %s changed since its facts were read, so %s; build and ask again.", p, r.said())
			}
			return nil, refuse("Nothing was kept: writing %s failed (%s), so %s.", p, why(err), r.said())
		}
	}
	return u, nil
}

// errChanged is a file that no longer holds what it must hold to be written over.
var errChanged = errors.New("it changed since")

// why is an error's reason without the path the answer names itself.
func why(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Err.Error()
	}
	return err.Error()
}

func (u *undoRec) full(p string) string { return filepath.Join(u.Root, filepath.FromSlash(p)) }

// check refuses the changes when a file is not the one planned or cannot be written, or a new path
// is taken, and starts the record. Nothing is written.
func (u *undoRec) check(cs []fileChange) error {
	seen, dirs := map[string]bool{}, map[string]bool{}
	take := func(p string) error {
		if seen[p] {
			return refuse("Nothing was edited: %s would be changed twice.", p)
		}
		seen[p] = true
		return nil
	}
	for _, c := range cs {
		f := undoFile{Path: c.path, To: c.to, Mode: 0o644}
		if c.path != "" {
			if err := take(c.path); err != nil {
				return err
			}
			info, err := os.Lstat(u.full(c.path))
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return refuse("Nothing was edited: %s is gone since its facts were read; build and ask again.", c.path)
			case err != nil:
				return refuse("Nothing was edited: %s cannot be read (%s).", c.path, why(err))
			case info.Mode()&fs.ModeSymlink != 0:
				return refuse("Nothing was edited: %s is a symbolic link; name the file it leads to, or edit it by hand.", c.path)
			case !info.Mode().IsRegular():
				return refuse("Nothing was edited: %s is not a regular file.", c.path)
			case info.Mode().Perm()&0o200 == 0:
				return refuse("Nothing was edited: %s is read-only; make it writable and ask again.", c.path)
			}
			f.Mode, f.Was = info.Mode().Perm(), sum(c.old)
			got, _, err := digestAt(u.full(c.path))
			if err != nil {
				return refuse("Nothing was edited: %s cannot be read (%s).", c.path, why(err))
			}
			if got != f.Was {
				return refuse("Nothing was edited: %s changed since its facts were read; build and ask again.", c.path)
			}
		}
		if c.to != "" {
			f.Wrote = sum(c.text)
			if c.to != c.path {
				if err := take(c.to); err != nil {
					return err
				}
				if exists(u.Root, c.to) {
					if f.Case = c.path != "" && oneFile(u.Root, c.path, c.to); !f.Case {
						return refuse("Nothing was edited: %s exists already.", c.to)
					}
				}
			}
			for d := path.Dir(c.to); d != "." && d != "/" && !dirs[d] && !exists(u.Root, d); d = path.Dir(d) {
				dirs[d] = true
			}
		}
		u.Files = append(u.Files, f)
	}
	u.Made = slices.Sorted(maps.Keys(dirs))
	return u.checkCase(seen)
}

// checkCase refuses a move to a directory that differs by case only from the one it leaves, where
// both are one directory holding a file the write does not move: that file would move with it.
func (u *undoRec) checkCase(moving map[string]bool) error {
	for _, f := range u.Files {
		from, to := path.Dir(f.Path), path.Dir(f.To)
		if !f.Case || from == to {
			continue
		}
		err := filepath.WalkDir(u.full(from), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			r, err := filepath.Rel(u.Root, p)
			if err != nil {
				return err
			}
			if r = filepath.ToSlash(r); !moving[r] {
				return refuse("Nothing was moved: %s and %s are one directory on this file system, and %s would move too; move the directory.", from, to, r)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// oneFile reports whether a and b, spelled alike but for case, are one file on disk: a move
// between them changes only the name's case.
func oneFile(root, a, b string) bool { return strings.EqualFold(a, b) && sameFile(root, a, b) }

// taken reports whether a move of from to to would land on another file.
func taken(root, from, to string) bool { return exists(root, to) && !oneFile(root, from, to) }

// backUp keeps each file's text before the write, then the manifest, all synced.
func (u *undoRec) backUp(cs []fileChange) error {
	if err := os.MkdirAll(u.dir, 0o700); err != nil {
		return err
	}
	for i := range u.Files {
		f := &u.Files[i]
		if f.To != "" {
			f.Staged = u.staging(f.To)
			if f.Case {
				f.Staged = u.staging(f.Path)
			}
		}
		if f.Path == "" {
			continue
		}
		f.Back, f.Blob = u.staging(f.Path), blobName("f", i, f.Path)
		if err := u.w.at("backup", f.Path); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(u.dir, f.Blob), cs[i].old, 0o600); err != nil {
			return err
		}
	}
	if err := cas.SyncTree(u.dir); err != nil {
		return err
	}
	if err := u.w.at("manifest", ""); err != nil {
		return err
	}
	b, err := json.MarshalIndent(u, "", " ")
	if err != nil {
		return err
	}
	if err := cas.WriteFileDurable(filepath.Join(u.dir, manifest), append(b, '\n'), 0o600); err != nil {
		return err
	}
	return cas.SyncWritten(u.dir)
}

// blobName is the name file i's text is kept under, ending in the file's own so a person finds it.
func blobName(kind string, i int, p string) string {
	base := path.Base(p)
	if len(base) > 100 {
		base = base[len(base)-100:]
	}
	return kind + strconv.Itoa(i) + "-" + base
}

// staging is a staging name beside p, root-relative.
func (u *undoRec) staging(p string) string {
	return path.Join(path.Dir(p), filepath.Base(cas.StagingPath(u.full(p))))
}

// stage writes every new text beside its place, synced; p is the file that failed.
func (u *undoRec) stage(cs []fileChange) (p string, err error) {
	var staged []string
	for i, f := range u.Files {
		if f.To == "" {
			continue
		}
		if err := u.w.at("stage", f.To); err != nil {
			return f.To, err
		}
		tmp := u.full(f.Staged)
		if err := os.MkdirAll(filepath.Dir(tmp), 0o755); err != nil {
			return f.To, err
		}
		if err := cas.StageFile(tmp, cs[i].text, f.Mode); err != nil {
			return f.To, err
		}
		staged = append(staged, tmp)
	}
	if err := cas.SyncFiles(u.Root, staged); err != nil {
		return "the new text", err
	}
	return "", nil
}

// commit puts f in place.
func (u *undoRec) commit(f *undoFile) error {
	if err := u.w.at("commit", f.name()); err != nil {
		return err
	}
	if f.Path != "" {
		if err := holds(u.full(f.Path), f.Was); err != nil {
			return err
		}
	}
	switch {
	case f.To == "":
		f.touched = true
		return os.Remove(u.full(f.Path))
	case f.To == f.Path || f.Case:
		f.touched = true
		if err := cas.CommitStaged(u.full(f.Staged), u.full(f.Path)); err != nil || !f.Case {
			return err
		}
		if err := u.w.at("moved", f.Path); err != nil {
			return err
		}
		return recase(u.Root, f.Path, f.To)
	}
	if err := placeNew(u.full(f.Staged), u.full(f.To)); errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s exists already", f.To)
	} else if err != nil {
		return err
	}
	f.touched = true
	if f.Path == "" {
		return nil
	}
	if err := u.w.at("moved", f.Path); err != nil {
		return err
	}
	if err := holds(u.full(f.Path), f.Was); err != nil {
		return err
	}
	return os.Remove(u.full(f.Path))
}

// holds is nil while the file at fn holds the text of digest want.
func holds(fn, want string) error {
	got, ok, err := digestAt(fn)
	switch {
	case err != nil:
		return err
	case !ok || got != want:
		return errChanged
	}
	return nil
}

// placeNew gives the staged file tmp the name fn, which must be free: by a link, which fails where
// a file appeared meanwhile, or where there are no links by a look and a rename.
func placeNew(tmp, fn string) error {
	err := os.Link(tmp, fn)
	if err == nil {
		os.Remove(tmp) // a second name of fn's file: one left over is an undo's or a recovery's to sweep
		return nil
	}
	if _, serr := os.Lstat(fn); serr == nil || errors.Is(err, fs.ErrExist) {
		return fs.ErrExist
	}
	return cas.CommitStaged(tmp, fn)
}

// recase renames from to to, one file on a file system that ignores case: each directory on the
// way whose name changes, then the file.
func recase(root, from, to string) error {
	a, b := strings.Split(from, "/"), strings.Split(to, "/")
	full := func(ps []string) string { return filepath.Join(append([]string{root}, ps...)...) }
	for i := 1; i < len(a) && i < len(b); i++ {
		if a[i-1] == b[i-1] {
			continue
		}
		was, now := full(append(slices.Clone(b[:i-1]), a[i-1])), full(b[:i])
		x, err1 := os.Lstat(was)
		y, err2 := os.Lstat(now)
		if err1 == nil && err2 == nil && os.SameFile(x, y) {
			if err := os.Rename(was, now); err != nil {
				return err
			}
		}
	}
	return os.Rename(full(a), full(b))
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// digestAt is the digest of the regular file at fn; ok is false where there is none.
func digestAt(fn string) (d string, ok bool, err error) {
	info, err := os.Lstat(fn)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() {
		return "", true, nil // no digest: what took the file's place
	}
	b, err := cas.ReadFile(fn)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return sum(b), true, nil
}

// fileState is how a changed file stands against its record.
type fileState int

const (
	asItWas   fileState = iota // as before the write
	asWritten                  // as the write left it, or part of the way there
	otherwise                  // neither: someone else wrote it since
)

// look is how f stands; other is why, for a file that is neither.
func (u *undoRec) look(f undoFile) (st fileState, other error) {
	at := func(p string) (string, bool, error) {
		if p == "" {
			return "", false, nil
		}
		return digestAt(u.full(p))
	}
	was, haveWas, err := at(f.Path)
	if err != nil {
		return otherwise, err
	}
	if f.To == f.Path || f.Case {
		if !haveWas && f.Case {
			if was, haveWas, err = at(f.To); err != nil {
				return otherwise, err
			}
		}
		switch {
		case !haveWas:
			return otherwise, errors.New("it was deleted since")
		case was == f.Was && (f.To == f.Path || u.spelled(f)):
			return asItWas, nil
		case was == f.Was || was == f.Wrote:
			return asWritten, nil
		}
		return otherwise, errChanged
	}
	now, haveNow, err := at(f.To)
	if err != nil {
		return otherwise, err
	}
	switch {
	case haveNow && now != f.Wrote && f.Path == "":
		return otherwise, errChanged
	case haveNow && now != f.Wrote:
		return otherwise, fmt.Errorf("%s changed since", f.To)
	case haveWas && was != f.Was:
		return otherwise, errChanged
	case haveNow:
		return asWritten, nil
	case haveWas || f.Path == "":
		return asItWas, nil
	case f.To == "":
		return asWritten, nil
	}
	return otherwise, errors.New("it was deleted since")
}

// spelled reports whether f's file, one with To, is in its directory under its name before the
// write.
func (u *undoRec) spelled(f undoFile) bool {
	ents, err := os.ReadDir(u.full(path.Dir(f.Path)))
	if err != nil {
		return false
	}
	return slices.ContainsFunc(ents, func(e fs.DirEntry) bool { return e.Name() == path.Base(f.Path) })
}

// intact reports whether every file still reads as the write left it; changed names those that
// do not.
func (u *undoRec) intact() (changed []string, ok bool) {
	for _, f := range u.Files {
		if st, _ := u.look(f); st != asWritten {
			changed = append(changed, f.name())
		}
	}
	return changed, len(changed) == 0
}

// restored is how an undo ended: the files it left, each with why, and the directory keeping the
// texts before the write. The zero value is a whole undo.
type restored struct {
	left []string
	dir  string
}

func (r restored) whole() bool { return len(r.left) == 0 }

// said is the clause of an answer that says what an undo did, after "so".
func (r restored) said() string {
	if r.whole() {
		return "every file was restored"
	}
	it := "it was"
	if len(r.left) > 1 {
		it = "they were"
	}
	return fmt.Sprintf("every file was restored but %s, left as %s found; the text of each file before the edits is in %s (%s names them)",
		strings.Join(r.left, ", "), it, r.dir, manifest)
}

// undo puts back every file that still reads as the write left it, and removes what the write
// made. A file someone wrote since is left as it is. When every file is back the record goes;
// else it is kept, for a person, and the answer names it.
func (u *undoRec) undo() restored {
	var r restored
	for i := len(u.Files) - 1; i >= 0; i-- {
		f := &u.Files[i]
		if !f.touched || f.back {
			continue
		}
		if err := u.restore(*f); err != nil {
			r.left = append(r.left, fmt.Sprintf("%s (%s)", f.name(), why(err)))
			continue
		}
		f.back = true
	}
	slices.Sort(r.left)
	u.sweep()
	if r.whole() {
		u.forget()
		return r
	}
	r.dir = u.setAside()
	return r
}

// sweep removes the staging files the record names and the directories the write made, once empty.
func (u *undoRec) sweep() {
	for _, f := range u.Files {
		for _, p := range []string{f.Staged, f.Back} {
			if p != "" {
				os.Remove(u.full(p))
			}
		}
	}
	for _, d := range slices.Backward(u.Made) {
		os.Remove(u.full(d)) // fails, as it should, on one that holds something
	}
}

// restore puts f back as it was before the write, or says why not.
func (u *undoRec) restore(f undoFile) error {
	if err := u.w.at("restore", f.name()); err != nil {
		return err
	}
	st, other := u.look(f)
	switch {
	case st == asItWas:
		return nil
	case st == otherwise:
		if f.Path != "" && f.To != "" && f.To != f.Path && !f.Case && errors.Is(other, errChanged) {
			// Written at its old path while it moved: that text stays, the copy moved goes.
			if err := removeHeld(u.full(f.To), f.Wrote); err != nil {
				return err
			}
		}
		return other
	case f.Path == "":
		return removeHeld(u.full(f.To), f.Wrote)
	}
	if f.Case {
		if exists(u.Root, f.To) && !taken(u.Root, f.To, f.Path) {
			if err := recase(u.Root, f.To, f.Path); err != nil {
				return err
			}
		}
	}
	text, err := os.ReadFile(filepath.Join(u.dir, f.Blob))
	if err != nil {
		return err
	}
	if sum(text) != f.Was {
		return fmt.Errorf("its copy in %s is damaged", u.dir)
	}
	fn, tmp := u.full(f.Path), u.full(f.Back)
	if got, ok, err := digestAt(fn); err != nil {
		return err
	} else if !ok || got != f.Was {
		if err := os.MkdirAll(filepath.Dir(fn), 0o755); err != nil {
			return err
		}
		os.Remove(tmp) // an undo cut short left it
		if err := cas.StageFile(tmp, text, f.Mode); err != nil {
			return err
		}
		if err := cas.SyncFiles(u.Root, []string{tmp}); err != nil {
			return err
		}
		if ok {
			if err := holds(fn, f.Wrote); err != nil {
				return err
			}
			err = cas.CommitStaged(tmp, fn)
		} else {
			err = placeNew(tmp, fn)
		}
		if err != nil {
			return err
		}
	}
	if f.To == "" || f.To == f.Path || f.Case {
		return nil
	}
	return removeHeld(u.full(f.To), f.Wrote)
}

// removeHeld removes the file at fn while it holds the text of digest want; a missing one is gone.
func removeHeld(fn, want string) error {
	got, ok, err := digestAt(fn)
	switch {
	case err != nil:
		return err
	case !ok:
		return nil
	case got != want:
		return errChanged
	}
	return os.Remove(fn)
}

// forget drops the record: its manifest first, so a kill meanwhile leaves nothing to act on.
func (u *undoRec) forget() {
	if err := os.Remove(filepath.Join(u.dir, manifest)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return
	}
	os.RemoveAll(u.dir)
}

// keptUndos is how many set-aside records a workspace keeps: each one more deletes the oldest.
const keptUndos = 20

// setAside keeps the record for a person, out of what the next refactoring recovers, and answers
// its directory.
func (u *undoRec) setAside() string {
	state, name := filepath.Dir(u.dir), filepath.Base(u.dir)
	kept := filepath.Join(state, keptPrefix+strings.TrimPrefix(name, undoPrefix))
	if err := os.Rename(u.dir, kept); err != nil {
		return u.dir
	}
	u.dir = kept
	var names []string
	ents, _ := os.ReadDir(state)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), keptPrefix) {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	for _, n := range names[:max(0, len(names)-keptUndos)] {
		os.RemoveAll(filepath.Join(state, n))
	}
	return kept
}

// written is the files the write left on disk, root-relative, each under its new path when it
// moved; none once undone.
func (u *undoRec) written() []string {
	var out []string
	for _, f := range u.Files {
		if !f.back && f.To != "" && exists(u.Root, f.To) {
			out = append(out, f.To)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// recoverUndone settles the writes under state that no refactoring finished: jk was killed between
// the first file and the end of the proof. Where every file is as it was or as written, they are
// put back; where one changed since, none is touched. Either way the texts are kept and the
// answer says so, one paragraph each.
func recoverUndone(root, state string) []string {
	ents, _ := os.ReadDir(state)
	var said []string
	for _, e := range slices.Backward(ents) { // the last write first
		if !e.IsDir() || !strings.HasPrefix(e.Name(), undoPrefix) {
			continue
		}
		dir := filepath.Join(state, e.Name())
		b, err := os.ReadFile(filepath.Join(dir, manifest))
		if errors.Is(err, fs.ErrNotExist) {
			os.RemoveAll(dir) // killed before it touched a source, or after it was done
			continue
		}
		u := &undoRec{}
		if err == nil {
			err = json.Unmarshal(b, u)
		}
		u.Root, u.dir = root, dir
		if err != nil {
			said = append(said, fmt.Sprintf("An earlier refactoring was cut short, and its record cannot be read (%s): look at the workspace's changes. The text of its files before it is in %s.", why(err), u.setAside()))
			continue
		}
		if s := u.recover(); s != "" {
			said = append(said, s)
		}
	}
	return said
}

func (u *undoRec) recover() string {
	var wrote, other []string
	for i := range u.Files {
		f := &u.Files[i]
		f.touched = true
		switch st, err := u.look(*f); st {
		case asWritten:
			wrote = append(wrote, f.name())
		case otherwise:
			other = append(other, fmt.Sprintf("%s (%s)", f.name(), why(err)))
		}
	}
	head := "An earlier refactoring, started " + u.At.UTC().Format(time.RFC3339) + ", was cut short before it was proven (the daemon stopped)"
	switch {
	case len(wrote)+len(other) == 0:
		u.sweep()
		u.forget()
		return ""
	case len(other) > 0:
		u.sweep()
		still := ""
		if len(wrote) > 0 {
			still = "; still as it wrote: " + strings.Join(firstN(wrote, 10), ", ")
		}
		return fmt.Sprintf("%s. Nothing was put back, as someone changed %s%s. The text of each file before it is in %s (%s names them).",
			head, strings.Join(firstN(other, 5), ", "), still, u.setAside(), manifest)
	}
	// What it wrote is kept too: a person may have taken it for done.
	for i, f := range u.Files {
		if f.To == "" {
			continue
		}
		for _, p := range []string{f.To, f.Path} {
			if b, err := os.ReadFile(u.full(p)); err == nil && sum(b) == f.Wrote {
				if err := os.WriteFile(filepath.Join(u.dir, blobName("w", i, f.To)), b, 0o600); err != nil {
					return fmt.Sprintf("%s. Nothing was put back, as its text could not be kept (%s); still as it wrote: %s. The text of each file before it is in %s (%s names them).",
						head, why(err), strings.Join(firstN(wrote, 10), ", "), u.setAside(), manifest)
				}
				break
			}
		}
	}
	var left []string
	for i := len(u.Files) - 1; i >= 0; i-- {
		if err := u.restore(u.Files[i]); err != nil {
			left = append(left, fmt.Sprintf("%s (%s)", u.Files[i].name(), why(err)))
		}
	}
	u.sweep()
	dir := u.setAside()
	if len(left) > 0 {
		return fmt.Sprintf("%s. Its files were put back but %s. The text of each file before it is in %s (%s names them).", head, strings.Join(left, ", "), dir, manifest)
	}
	return fmt.Sprintf("%s, so its %d file%s put back as before it: %s. What it had written is in %s (w…).",
		head, len(wrote), map[bool]string{true: " was", false: "s were"}[len(wrote) == 1], strings.Join(firstN(wrote, 10), ", "), dir)
}
