package srctree

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// The bounds of what a Tree reads.
const (
	MaxTextBytes = 2 << 20  // a file read as text
	MaxRawBytes  = 32 << 20 // a file read as bytes
	MaxEntries   = 5000     // one directory's listing
	maxPathBytes = 4096
	maxLinks     = 40 // symbolic links followed on the way to one file
)

// Tree reads the source files of one project directory, for the web UI. It never writes, and
// serves neither what lies outside the directory nor what a reader of the source has no business
// with: hidden files (.env, .git, .npmrc), jkd's output, what the ignore files name, private keys
// and keystores ([secretName]).
//
// A path is walked from the root one name at a time ([Tree.resolve]), and every name on the way
// is held to those rules, those of a symbolic link's target like the link's own: a link notes.txt
// to .env is as refused as .env. A name must be spelled as its directory lists it, so none of a
// file system's aliases (another case, a Windows short name, a trailing dot, a stream) slips past
// a rule. All of it goes through an [os.Root], which refuses to leave the directory whatever is
// swapped in meanwhile. (Whoever can swap a file inside the project can as well copy a hidden one:
// that race is not defended against.)
type Tree struct {
	root  *os.Root
	above Ignores // the rules from above the root, which no path adds to
}

// Open opens the tree at dir. Close it after use.
func Open(dir string) (*Tree, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Tree{r, Above(dir)}, nil
}

// Close releases the directory; a file [Tree.Raw] opened stays open.
func (t *Tree) Close() error { return t.root.Close() }

// Reason is why a Tree did not answer.
type Reason string

// Reasons.
const (
	ReasonPath         Reason = "bad-path"        // not a relative, slash-separated path inside the project
	ReasonNotFound     Reason = "not-found"       // no such file, or one the tree leaves out: which, it does not say
	ReasonNotFile      Reason = "not-a-file"      // a directory, or a device, pipe or socket
	ReasonNotDirectory Reason = "not-a-directory" // a listing of a file
	ReasonTooLarge     Reason = "too-large"
	ReasonBinary       Reason = "binary"
)

// Error is a Tree's refusal.
type Error struct {
	Reason Reason
	Path   string // as asked
	Size   int64  // the file's, for ReasonTooLarge and ReasonBinary
	Max    int64  // the bound, for ReasonTooLarge
}

func (e *Error) Error() string {
	switch e.Reason {
	case ReasonPath:
		return fmt.Sprintf("%q is not a path inside the project: give one relative to its root, with forward slashes and no \"..\"", e.Path)
	case ReasonNotFile:
		return e.Path + " is not a regular file"
	case ReasonNotDirectory:
		return e.Path + " is not a directory"
	case ReasonTooLarge:
		return fmt.Sprintf("%s is too large to show: %d bytes, over the %d shown", e.Path, e.Size, e.Max)
	case ReasonBinary:
		return e.Path + " is a binary file, not text"
	}
	return "no file " + e.Path + " to show: it does not exist, or is hidden, ignored, a key or outside the project"
}

// Entry is one name of a directory's listing.
type Entry struct {
	Name string `json:"name"`
	Dir  bool   `json:"dir,omitempty"`  // a directory, or a link to one
	Size int64  `json:"size,omitempty"` // a file's
}

// Listing is one directory, its entries sorted by name.
type Listing struct {
	Path      string  `json:"path"` // the directory's own path, links resolved; "." is the root
	Entries   []Entry `json:"entries"`
	Truncated bool    `json:"truncated,omitempty"` // more than MaxEntries: the rest is not listed
}

// List is the directory rel ("" or "." is the root), one level of it: the files and directories
// [Tree.Text] and List would answer for.
func (t *Tree) List(rel string) (Listing, error) {
	at, err := t.resolve(rel, true)
	if err != nil {
		return Listing{}, err
	}
	if !at.info.IsDir() {
		return Listing{}, &Error{Reason: ReasonNotDirectory, Path: rel}
	}
	des, err := t.readDir(at.path)
	if err != nil {
		return Listing{}, &Error{Reason: ReasonNotFound, Path: rel}
	}
	at.enter(t, at.path)
	out := Listing{Path: at.path, Entries: []Entry{}}
	slices.SortFunc(des, func(a, b fs.DirEntry) int { return cmp.Compare(a.Name(), b.Name()) })
	for _, de := range des {
		p := path.Join(at.path, de.Name())
		fi, err := t.root.Lstat(p)
		if err != nil || at.leftOut(p, fi.IsDir()) {
			continue
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			to, err := t.resolve(p, false)
			if err != nil {
				continue
			}
			fi = to.info
		}
		if !fi.IsDir() && !fi.Mode().IsRegular() {
			continue
		}
		if len(out.Entries) == MaxEntries {
			out.Truncated = true
			break
		}
		e := Entry{Name: de.Name(), Dir: fi.IsDir()}
		if !e.Dir {
			e.Size = fi.Size()
		}
		out.Entries = append(out.Entries, e)
	}
	return out, nil
}

// Text is a file read as text.
type Text struct {
	Path       string `json:"path"` // the file's own path, links resolved: its name says the language
	Size       int64  `json:"size"`
	ModifiedAt int64  `json:"modifiedAt"` // Unix ms
	// Encoding is "utf-8", or "iso-8859-1" for bytes that are not valid UTF-8 (each is then the
	// character of its value).
	Encoding string `json:"encoding"`
	Content  string `json:"content"`
}

// Text reads the file rel, of at most MaxTextBytes; one holding a NUL is binary.
func (t *Tree) Text(rel string) (Text, error) {
	f, err := t.open(rel, MaxTextBytes)
	if err != nil {
		return Text{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxTextBytes+1))
	if err != nil {
		return Text{}, &Error{Reason: ReasonNotFound, Path: rel}
	}
	size := int64(len(b)) // what was read: a file being written may have moved since its stat
	if size > MaxTextBytes {
		return Text{}, &Error{Reason: ReasonTooLarge, Path: rel, Size: size, Max: MaxTextBytes}
	}
	if slices.Contains(b, 0) {
		return Text{}, &Error{Reason: ReasonBinary, Path: rel, Size: size}
	}
	out := Text{Path: f.Path, Size: size, ModifiedAt: f.ModTime.UnixMilli(), Encoding: "utf-8"}
	if utf8.Valid(b) {
		out.Content = string(b)
		return out, nil
	}
	out.Encoding = "iso-8859-1"
	var sb strings.Builder
	for _, c := range b {
		sb.WriteRune(rune(c))
	}
	out.Content = sb.String()
	return out, nil
}

// Raw is an open file: its bytes, whatever they are.
type Raw struct {
	*os.File
	Path    string // the file's own path, links resolved
	Size    int64
	ModTime time.Time
}

// Raw opens the file rel, of at most MaxRawBytes. The caller closes it.
func (t *Tree) Raw(rel string) (*Raw, error) { return t.open(rel, MaxRawBytes) }

func (t *Tree) open(rel string, max int64) (*Raw, error) {
	at, err := t.resolve(rel, true)
	if err != nil {
		return nil, err
	}
	// Judged before it is opened: opening a device may act on it.
	if !at.info.Mode().IsRegular() {
		return nil, &Error{Reason: ReasonNotFile, Path: rel}
	}
	f, err := t.root.OpenFile(at.path, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return nil, &Error{Reason: ReasonNotFound, Path: rel}
	}
	fi, err := f.Stat()
	if err != nil || !os.SameFile(fi, at.info) || !fi.Mode().IsRegular() {
		f.Close()
		return nil, &Error{Reason: ReasonNotFound, Path: rel} // replaced since it was judged
	}
	if fi.Size() > max {
		f.Close()
		return nil, &Error{Reason: ReasonTooLarge, Path: rel, Size: fi.Size(), Max: max}
	}
	return &Raw{File: f, Path: at.path, Size: fi.Size(), ModTime: fi.ModTime()}, nil
}

// place is where a path led: a path of real names only, and what is there.
type place struct {
	path   string
	info   fs.FileInfo
	ign    Ignores
	loaded map[string]bool // directories whose ignore file ign holds
}

// enter reads the ignore file of the directory dir, once.
func (p *place) enter(t *Tree, dir string) {
	if p.loaded[dir] {
		return
	}
	p.loaded[dir] = true
	if dir == "." {
		p.ign.Add(dir, t.small(".git/info/exclude"))
	}
	p.ign.Add(dir, t.small(path.Join(dir, IgnoreFile)))
}

// leftOut reports whether the entry at rel, whose directory was entered, is none of the source.
func (p *place) leftOut(rel string, dir bool) bool {
	name := path.Base(rel)
	return Hidden(name) || rel == OutputDir && dir || !dir && secretName(name) || p.ign.Match(rel, dir)
}

// resolve walks rel from the root and answers where it leads, every name on the way in its
// directory's listing and none left out. asked: rel is a request's path, not one the tree made.
func (t *Tree) resolve(rel string, asked bool) (*place, error) {
	if rel == "" {
		rel = "."
	}
	if asked && !wellFormed(rel) {
		return nil, &Error{Reason: ReasonPath, Path: rel}
	}
	missing := &Error{Reason: ReasonNotFound, Path: rel}
	at := &place{path: ".", ign: maps.Clone(t.above), loaded: map[string]bool{}}
	links := 0
	var names []string
	if rel != "." {
		names = strings.Split(rel, "/")
	}
	for len(names) > 0 {
		name := names[0]
		names = names[1:]
		switch name { // a link's target may hold these
		case "", ".":
			continue
		case "..":
			if at.path == "." {
				return nil, missing // out of the project
			}
			at.path = path.Dir(at.path)
			continue
		}
		at.enter(t, at.path)
		if !t.listed(at.path, name) {
			return nil, missing
		}
		next := path.Join(at.path, name)
		fi, err := t.root.Lstat(next)
		if err != nil || at.leftOut(next, fi.IsDir()) {
			return nil, missing
		}
		switch {
		case fi.Mode()&fs.ModeSymlink != 0:
			to, err := t.root.Readlink(next)
			if links++; err != nil || links > maxLinks || filepath.IsAbs(to) || filepath.VolumeName(to) != "" {
				return nil, missing
			}
			to = filepath.ToSlash(to)
			if strings.HasPrefix(to, "/") {
				return nil, missing // Windows: the current drive's root
			}
			names = append(strings.Split(to, "/"), names...)
		case fi.IsDir():
			at.path = next
		case len(names) > 0:
			return nil, missing // a name below a file
		default:
			at.path, at.info = next, fi
			return at, nil
		}
	}
	fi, err := t.root.Lstat(at.path)
	if err != nil {
		return nil, missing
	}
	at.info = fi
	return at, nil
}

// wellFormed reports whether rel is a clean relative path in slashes: no "..", no root or drive,
// no empty name, no control character.
func wellFormed(rel string) bool {
	return len(rel) <= maxPathBytes && fs.ValidPath(rel) && filepath.IsLocal(filepath.FromSlash(rel)) &&
		!strings.ContainsFunc(rel, func(c rune) bool { return c < 0x20 || c == 0x7f })
}

// listed reports whether the directory dir holds an entry spelled exactly name.
func (t *Tree) listed(dir, name string) bool {
	f, err := t.root.OpenFile(dir, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	for {
		names, err := f.Readdirnames(1024)
		if slices.Contains(names, name) {
			return true
		}
		if err != nil || len(names) == 0 {
			return false
		}
	}
}

func (t *Tree) readDir(dir string) ([]fs.DirEntry, error) {
	f, err := t.root.OpenFile(dir, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	des, err := f.ReadDir(-1)
	if len(des) > 0 || errors.Is(err, io.EOF) {
		err = nil
	}
	return des, err
}

// small is the text of an ignore file; "" when there is none that is a regular file in the tree.
func (t *Tree) small(rel string) string {
	fi, err := t.root.Stat(rel)
	if err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	f, err := t.root.OpenFile(rel, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, MaxTextBytes))
	return string(b)
}

// secretExts are the extensions of private keys, keystores and environment files, which hold
// secrets whatever the project calls them; secretKeys start the names of SSH's private keys, which
// have none, or keptExts' for a copy.
var (
	secretExts = []string{".pem", ".key", ".p8", ".p12", ".pfx", ".jks", ".keystore", ".kdbx", ".ppk", ".env"}
	secretKeys = []string{"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519"}
	keptExts   = []string{"", ".bak", ".old", ".orig"}
)

// secretName reports whether a file of this name is a private key, a keystore or an environment
// file, in any case. A public key (id_rsa.pub) is not, nor a source file about one (id_rsa_test.go).
func secretName(name string) bool {
	name = strings.ToLower(name)
	ext := path.Ext(name)
	return slices.Contains(secretExts, ext) || slices.Contains(keptExts, ext) &&
		slices.ContainsFunc(secretKeys, func(k string) bool { return strings.HasPrefix(name, k) })
}
