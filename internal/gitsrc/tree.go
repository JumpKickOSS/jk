package gitsrc

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/proc"
)

// entry is one entry of a commit's tree, as git ls-tree -r lists it.
type entry struct {
	Mode string // 100644, 100755 (a file), 120000 (a symbolic link), 160000 (a submodule)
	ID   string // the blob's id (the commit's, for a submodule)
	Path string // slash-separated, relative to the tree's root
	Size int64  // the blob's bytes (0 for a submodule)
}

const (
	maxName = 255  // bytes of one path element: what every common file system takes
	maxPath = 4096 // bytes of a path below the tree
	maxLink = 4096 // bytes of a symbolic link's target
)

// The bounds of one laid-down tree, generous for any source repository (the Linux kernel's tree
// holds about 90,000 files and 1.5 GB): past them the tree is refused before anything is written.
// Variables, so the tests can lower them.
var (
	maxEntries       = 1_000_000
	maxDepth         = 128      // elements of one path
	maxBytes   int64 = 16 << 30 // bytes of every file and link together
)

// laidTime is every laid-down file's modification time: an edit moves it, and no write within
// the racy window of laying down can pass for the original.
var laidTime = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// listTree is commit's tree, every entry, read from git ls-tree -r -l -z as git writes it: past
// maxEntries entries or maxBytes bytes the read stops, git is stopped, and the tree is refused.
func (s *Store) listTree(ctx context.Context, env []string, db, commit string) ([]entry, error) {
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := s.command(run, env, db, "ls-tree", "-r", "-l", "-z", "--full-tree", "--end-of-options", commit)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	wait, err := proc.StartGroup(cmd)
	if err != nil {
		return nil, err
	}
	es, perr := parseLsTree(bufio.NewReader(out))
	if perr != nil {
		cancel() // git is stopped, not read to its end
	}
	werr := wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if perr != nil {
		return nil, perr
	}
	if werr != nil {
		return nil, fmt.Errorf("git ls-tree: %v: %s", werr, strings.TrimSpace(stderr.String()))
	}
	return es, nil
}

// parseLsTree reads git ls-tree -r -l -z's records from r, within the bounds of one tree.
func parseLsTree(r *bufio.Reader) ([]entry, error) {
	var es []entry
	var bytes int64
	for {
		rec, err := r.ReadString(0)
		if err == io.EOF && rec == "" {
			return es, nil
		}
		if err != nil && err != io.EOF {
			return nil, err
		}
		rec = strings.TrimSuffix(rec, "\x00")
		meta, p, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 4 {
			return nil, fmt.Errorf("git ls-tree: unreadable line %q", rec[:min(len(rec), 80)])
		}
		e := entry{Mode: f[0], ID: f[2], Path: p}
		if f[3] != "-" {
			if e.Size, err = strconv.ParseInt(f[3], 10, 64); err != nil || e.Size < 0 {
				return nil, fmt.Errorf("git ls-tree: unreadable size in %q", rec[:min(len(rec), 80)])
			}
		}
		if bytes += e.Size; bytes > maxBytes {
			return nil, fmt.Errorf("a tree of more than %d bytes; jk lays down at most %d", maxBytes, maxBytes)
		}
		if es = append(es, e); len(es) > maxEntries {
			return nil, fmt.Errorf("a tree of more than %d entries; jk lays down at most %d", maxEntries, maxEntries)
		}
	}
}

// checkEntries refuses a tree jk does not lay down: a path that is empty, absolute, holds an
// empty, "." or ".." element, a backslash, a NUL or a ".git" (in any case, or as Windows and macOS
// spell it again); an element or a path too long; two entries whose paths are equal when case is
// ignored, or one of which is a folder of the other (a file or link "a" beside "a/x"); a mode git
// writes for no file (a device, a FIFO, anything but a file, an executable, a link or a
// submodule). links are each link's target, by path: absolute, or leaving the tree by its text,
// is refused here too.
func checkEntries(es []entry, links map[string]string) error {
	if len(es) > maxEntries {
		return fmt.Errorf("a tree of more than %d entries; jk lays down at most %d", len(es), maxEntries)
	}
	folded := map[string]string{} // case-folded path → the entry's path
	for _, e := range es {
		if err := checkPath(e.Path); err != nil {
			return err
		}
		switch e.Mode {
		case "100644", "100755", "120000", "160000":
		default:
			return fmt.Errorf("%s: mode %s is no file git writes (a file, an executable, a link or a submodule); jk lays down no such entry", e.Path, e.Mode)
		}
		k := fold(e.Path)
		if prev, ok := folded[k]; ok {
			return fmt.Errorf("%s and %s are one path on a file system that ignores case (or one entry twice); jk lays down neither", prev, e.Path)
		}
		folded[k] = e.Path
	}
	for _, e := range es {
		for d := path.Dir(e.Path); d != "."; d = path.Dir(d) {
			if prev, ok := folded[fold(d)]; ok {
				return fmt.Errorf("%s is a file or link, and %s is below it as below a folder; jk lays down neither", prev, e.Path)
			}
		}
	}
	for p, target := range links {
		if err := checkLink(p, target); err != nil {
			return err
		}
	}
	return nil
}

func checkPath(p string) error {
	if p == "" || len(p) > maxPath {
		return fmt.Errorf("an entry's path of %d bytes: jk lays down paths of 1 to %d", len(p), maxPath)
	}
	if strings.ContainsAny(p, "\\\x00") || strings.HasPrefix(p, "/") {
		return fmt.Errorf("%q: an entry's path is relative, '/'-separated, with no backslash", p)
	}
	if n := strings.Count(p, "/") + 1; n > maxDepth {
		return fmt.Errorf("%s…: a path %d folders deep (at most %d)", p[:min(len(p), 40)], n, maxDepth)
	}
	for el := range strings.SplitSeq(p, "/") {
		if el == "" || el == "." || el == ".." {
			return fmt.Errorf("%q: an empty, '.' or '..' element", p)
		}
		if len(el) > maxName {
			return fmt.Errorf("%s…: an element of %d bytes (at most %d)", p[:min(len(p), 40)], len(el), maxName)
		}
		if isDotGit(el) {
			return fmt.Errorf("%s: an entry named .git; jk lays down no repository's own files", p)
		}
		if why := badName(el); why != "" {
			return fmt.Errorf("%q: %s; jk lays down no such name", p, why)
		}
	}
	return nil
}

// badName says why el is a name some file system jk runs on would not hold as written, or would
// hold as another name, or "": a control character; ':' (a drive, or an NTFS alternate data
// stream: "ab:c" writes a stream of "ab"); a character Windows refuses; a trailing dot or space
// (Windows drops them); a device name (CON, aux.java); a short name's form (PROGRA~1, which NTFS
// may give another entry); a combining mark (the same name decomposed, as macOS may store it); a
// character macOS ignores in a name.
func badName(el string) string {
	if !utf8.ValidString(el) {
		return "a name that is not UTF-8"
	}
	for _, r := range el {
		switch {
		case r < 0x20 || r == 0x7f:
			return "a control character in a name"
		case r == ':':
			return "a ':' in a name (a drive, or an alternate data stream on Windows)"
		case strings.ContainsRune(`<>"|?*`, r):
			return fmt.Sprintf("a %q in a name, which Windows refuses", r)
		case combining(r):
			return "a combining mark in a name (a decomposed name, another name's on macOS)"
		case macIgnores(r):
			return "a character macOS ignores in a name"
		}
	}
	if strings.HasSuffix(el, ".") || strings.HasSuffix(el, " ") {
		return "a name that ends in a dot or space, which Windows drops"
	}
	base, ext, _ := strings.Cut(el, ".")
	switch b := strings.ToUpper(strings.TrimRight(base, " ")); b {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return "a device's name on Windows"
	default:
		if len(b) >= 4 && (strings.HasPrefix(b, "COM") || strings.HasPrefix(b, "LPT")) {
			if d := strings.TrimPrefix(strings.TrimPrefix(b, "COM"), "LPT"); len([]rune(d)) == 1 && strings.ContainsAny(d, "0123456789\u00b9\u00b2\u00b3") {
				return "a device's name on Windows"
			}
		}
	}
	if i := strings.LastIndexByte(el, '.'); i >= 0 {
		base, ext = el[:i], el[i+1:]
	} else {
		base, ext = el, ""
	}
	if t := strings.LastIndexByte(base, '~'); t > 0 && t < len(base)-1 && len(base) <= 8 && len(ext) <= 3 {
		if strings.Trim(base[t+1:], "0123456789") == "" {
			return "a short name's form (" + el + "), which Windows may give another entry"
		}
	}
	return ""
}

// combining reports whether r is a combining mark of the blocks a precomposed letter decomposes
// into (Latin, Greek and Cyrillic diacritics, Hangul's conjoining jamo): a name holding one has a
// composed twin that macOS takes for the same name.
func combining(r rune) bool {
	return r >= 0x0300 && r <= 0x036f || r >= 0x1ab0 && r <= 0x1aff || r >= 0x1dc0 && r <= 0x1dff ||
		r >= 0x20d0 && r <= 0x20ff || r >= 0xfe20 && r <= 0xfe2f || r >= 0x1100 && r <= 0x11ff ||
		r >= 0x3099 && r <= 0x309a
}

// macIgnores reports whether HFS+ ignores r in a name (zero-width and direction marks).
func macIgnores(r rune) bool {
	switch r {
	case 0x200c, 0x200d, 0x200e, 0x200f, 0x202a, 0x202b, 0x202c, 0x202d, 0x202e, 0x206a, 0x206b, 0x206c, 0x206d, 0x206e, 0x206f, 0xfeff:
		return true
	}
	return false
}

// fold is p as a file system that ignores case compares it: each character as the least of its
// case-folding orbit (K, k and the Kelvin sign alike).
func fold(p string) string {
	return strings.Map(func(r rune) rune {
		least := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			least = min(least, f)
		}
		return least
	}, p)
}

// isDotGit reports whether el names ".git" on some file system: in any case, with trailing dots or
// spaces (Windows drops them), as its short name (git~1), or with characters macOS ignores.
func isDotGit(el string) bool {
	e := strings.ToLower(strings.TrimRight(el, ". "))
	e = strings.Map(func(r rune) rune {
		if macIgnores(r) {
			return -1
		}
		return r
	}, e)
	return e == ".git" || e == "git~1"
}

// checkLink refuses a link at p whose target is absolute or, read as text, leaves the tree.
// Whether one that stays inside by its text leaves it when followed through other links is
// checked once every link exists (verifyLinks).
func checkLink(p, target string) error {
	if target == "" || len(target) > maxLink || strings.ContainsAny(target, "\\\x00") {
		return fmt.Errorf("%s: a link's target is relative and '/'-separated", p)
	}
	if strings.HasPrefix(target, "/") || len(target) >= 2 && target[1] == ':' {
		return fmt.Errorf("%s: a link to %s, outside the tree; jk lays down no absolute link", p, target)
	}
	j := path.Join(path.Dir(p), target)
	if j == ".." || strings.HasPrefix(j, "../") {
		return fmt.Errorf("%s: a link to %s leaves the tree", p, target)
	}
	return nil
}

// manifest is a laid-down tree as it was laid down: what verify checks the directory against.
type manifest struct {
	Tree    string        `json:"tree"`
	Entries []manifestRow `json:"entries"`
}

// fetched is commit's tree, laid down at dir as m says.
func (m *manifest) fetched(commit, dir string) Fetched {
	f := Fetched{Commit: commit, Tree: m.Tree, Dir: dir}
	for _, r := range m.Entries {
		if r.Kind == "dir" {
			f.Submodules = append(f.Submodules, r.Path)
		}
	}
	return f
}

type manifestRow struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"` // file, link, dir (a submodule's empty folder)
	ID     string `json:"id,omitempty"`
	Target string `json:"target,omitempty"`
	// Stamp is the file's fstamp as laid down (0: hash it on the next use).
	Stamp int64 `json:"stamp,omitempty"`
}

// lay writes commit's tree into dir, which no one uses yet: the entries checked first; every file
// written new (O_EXCL) below folders made here, while no link exists; the links made last and each
// followed to prove it stays inside; then renamed into place. On Windows a link is a file holding
// its target, as git writes one there without the privilege to make links.
func (s *Store) lay(ctx context.Context, env []string, db, commit, dir string) (*manifest, error) {
	es, err := s.listTree(ctx, env, db, commit)
	if err != nil {
		return nil, err
	}
	if err := checkEntries(es, nil); err != nil {
		return nil, err
	}
	tmp := dir + ".partial"
	if err := os.RemoveAll(tmp); err != nil {
		return nil, err
	}
	_ = os.RemoveAll(dir) // a directory with no record was never handed out: a crash's leftover
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return nil, err
	}
	m, err := s.layInto(ctx, env, db, tmp, es)
	if err != nil {
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	if err := os.Rename(tmp, dir); err != nil {
		_ = os.RemoveAll(tmp)
		return nil, err
	}
	return m, nil
}

func (s *Store) layInto(ctx context.Context, env []string, db, root string, es []entry) (*manifest, error) {
	var blobs []entry
	for _, e := range es {
		if e.Mode != "160000" {
			blobs = append(blobs, e)
		}
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := s.command(run, env, db, "cat-file", "--batch")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	wait, err := proc.StartGroup(cmd)
	if err != nil {
		return nil, err
	}
	go func() {
		w := bufio.NewWriter(in)
		for _, e := range blobs {
			_, _ = w.WriteString(e.ID + "\n")
		}
		_ = w.Flush()
		_ = in.Close()
	}()
	r := bufio.NewReader(out)
	read := func(e entry, w io.Writer) error {
		head, err := r.ReadString('\n')
		if err != nil {
			return err
		}
		f := strings.Fields(head)
		if len(f) != 3 || f[0] != e.ID || f[1] != "blob" {
			return fmt.Errorf("%s: object %s is no blob (%s)", e.Path, e.ID, strings.TrimSpace(head))
		}
		n, err := strconv.ParseInt(f[2], 10, 64)
		if err != nil {
			return err
		}
		if n != e.Size {
			return fmt.Errorf("%s: object %s is %d bytes, not the %d its tree lists", e.Path, e.ID, n, e.Size)
		}
		if _, err := io.CopyN(w, r, n); err != nil {
			return err
		}
		_, err = r.Discard(1)
		return err
	}
	m, lerr := layEntries(root, es, read)
	if lerr != nil {
		cancel() // git is stopped, not read to its end
	}
	werr := wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if lerr != nil {
		return nil, lerr
	}
	if werr != nil {
		return nil, fmt.Errorf("git cat-file: %v: %s", werr, strings.TrimSpace(stderr.String()))
	}
	return m, nil
}

// layEntries writes es under root (an empty folder of jk's own), each blob's bytes from read in
// es's order. It is lay's half that knows no git, so a hostile list can be handed to it directly.
func layEntries(root string, es []entry, read func(entry, io.Writer) error) (*manifest, error) {
	if err := checkEntries(es, nil); err != nil {
		return nil, err
	}
	m := &manifest{}
	links := map[string]string{}
	var order []string
	for _, e := range es {
		p := filepath.Join(root, filepath.FromSlash(e.Path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, err
		}
		switch e.Mode {
		case "160000":
			// A submodule: its folder, empty (jk fetches no submodule).
			if err := os.Mkdir(p, 0o755); err != nil {
				return nil, err
			}
			m.Entries = append(m.Entries, manifestRow{Path: e.Path, Kind: "dir"})
		case "120000":
			var b bytes.Buffer
			if err := read(e, &limited{w: &b, n: maxLink}); err != nil {
				return nil, fmt.Errorf("%s: %w", e.Path, err)
			}
			links[e.Path] = b.String()
			order = append(order, e.Path)
			m.Entries = append(m.Entries, manifestRow{Path: e.Path, Kind: "link", ID: e.ID, Target: b.String()})
		default:
			mode := os.FileMode(0o644)
			if e.Mode == "100755" {
				mode = 0o755
			}
			f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
			if err != nil {
				return nil, err
			}
			rerr := read(e, f)
			if err := f.Close(); rerr == nil {
				rerr = err
			}
			if rerr != nil {
				return nil, fmt.Errorf("%s: %w", e.Path, rerr)
			}
			if err := os.Chtimes(p, laidTime, laidTime); err != nil {
				return nil, err
			}
			m.Entries = append(m.Entries, manifestRow{Path: e.Path, Kind: "file", ID: e.ID})
		}
	}
	if err := checkEntries(es, links); err != nil {
		return nil, err
	}
	for _, p := range order {
		if err := makeLink(links[p], filepath.Join(root, filepath.FromSlash(p))); err != nil {
			return nil, err
		}
	}
	if err := verifyLinks(root, order); err != nil {
		return nil, err
	}
	return m, nil
}

// verifyLinks follows each link under root and refuses one that leads outside it. A link that
// leads nowhere (a missing target) is kept when its target only descends; one that climbs
// ("..") and dangles is refused, since what it would reach is not known.
func verifyLinks(root string, links []string) error {
	if !linksAreLinks {
		return nil
	}
	real, err := osfile.EvalLinks(root)
	if err != nil {
		return err
	}
	for _, p := range links {
		at := filepath.Join(root, filepath.FromSlash(p))
		got, err := osfile.EvalLinks(at)
		if err != nil {
			target, _ := os.Readlink(at)
			if slices.Contains(strings.Split(filepath.ToSlash(target), "/"), "..") {
				return fmt.Errorf("%s: a link that climbs to nothing (%s); jk lays down no such link", p, target)
			}
			continue
		}
		rel, err := filepath.Rel(real, got)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return fmt.Errorf("%s: a link that leads outside the tree when followed; jk lays down no such link", p)
		}
	}
	return nil
}

// limited is a writer that refuses more than n bytes.
type limited struct {
	w io.Writer
	n int
}

func (l *limited) Write(b []byte) (int, error) {
	if len(b) > l.n {
		return 0, errors.New("a link's target is too long")
	}
	l.n -= len(b)
	return l.w.Write(b)
}

func recordPath(dir string) string { return dir + ".complete" }

func readManifest(dir string) (*manifest, error) {
	b, err := os.ReadFile(recordPath(dir))
	if err != nil {
		return nil, err
	}
	var m manifest
	if err := json.Unmarshal(b, &m); err != nil || m.Tree == "" {
		return nil, fmt.Errorf("%s: unreadable", recordPath(dir))
	}
	return &m, nil
}

// write records m for dir, with each file's stamp as it is now when that stamp can vouch for the
// file (vouches): a file whose stamp cannot is hashed on its every use instead.
func (m *manifest) write(dir string) error {
	now := time.Now()
	window := fstamp.Probe(filepath.Dir(dir))
	for i, r := range m.Entries {
		if r.Kind != "file" {
			continue
		}
		st, _, err := fstamp.Stat(filepath.Join(dir, filepath.FromSlash(r.Path)))
		if err == nil && vouches(st, window, now) {
			m.Entries[i].Stamp = st.Fold()
		} else {
			m.Entries[i].Stamp = 0
		}
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := recordPath(dir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, recordPath(dir))
}

// verify checks dir against m: every file and link there, nothing missing, nothing added; a file
// whose stamp moved (or was never recorded) is hashed as git hashes a blob and compared with its
// id. Stamps that a hash confirmed are recorded, so the next use stats only.
func (m *manifest) verify(dir string) error {
	byPath := make(map[string]int, len(m.Entries))
	for i, r := range m.Entries {
		byPath[r.Path] = i
	}
	seen := make([]bool, len(m.Entries))
	restamp := false
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil || rel == "." {
			return err
		}
		rel = filepath.ToSlash(rel)
		i, ok := byPath[rel]
		if d.IsDir() {
			if ok {
				seen[i] = true
			}
			return nil
		}
		if !ok {
			return fmt.Errorf("%s is not in the commit", rel)
		}
		seen[i] = true
		r := m.Entries[i]
		if r.Kind == "link" && linksAreLinks {
			target, err := os.Readlink(p)
			if err != nil || target != r.Target {
				return fmt.Errorf("%s is not the link committed", rel)
			}
			return nil
		}
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() {
			return fmt.Errorf("%s is no longer the file committed", rel)
		}
		if r.Stamp != 0 {
			if st, _, err := fstamp.Stat(p); err == nil && st.Fold() == r.Stamp {
				return nil
			}
		}
		id, err := blobID(p, len(r.ID))
		if err != nil || id != r.ID {
			return fmt.Errorf("%s differs from the commit's", rel)
		}
		restamp = true
		return nil
	})
	if err != nil {
		return err
	}
	for i, ok := range seen {
		if !ok {
			return fmt.Errorf("%s is missing", m.Entries[i].Path)
		}
	}
	if restamp {
		_ = m.write(dir)
	}
	return nil
}

// vouches reports whether st, taken at now on a file system of this racy window, can stand for
// the file's content on a later use: the file system's timestamps are a second or finer (FAT's
// and exFAT's are coarser), it keeps a change time apart from the modification time (laying down
// sets the modification time back, so an honest change time is later; FAT has none, and a
// hand that sets the modification time back with the content changed would pass), and the stamp
// is not racy (a write in the same tick would leave it as it was).
func vouches(st fstamp.Stamp, window time.Duration, now time.Time) bool {
	return window <= time.Second && st.Ctime != 0 && st.Ctime > st.Mtime && !st.Racy(now, max(window, fstamp.DefaultRacyWindow))
}

// blobID is the file's id as a git blob of an id this long (40: SHA-1, 64: SHA-256).
func blobID(p string, length int) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	var h hash.Hash = sha1.New()
	if length == 64 {
		h = sha256.New()
	}
	fmt.Fprintf(h, "blob %d\x00", fi.Size())
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
