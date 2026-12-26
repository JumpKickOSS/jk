package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"slices"
	"sort"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/fstamp"
)

// Fingerprint stamps the files and directories that defined a workspace's shape: every manifest
// read (and every one looked for and absent), the lock, and every directory listed to expand a
// glob or to find a member's native files (a directory's stamp moves when an entry is added or
// removed). Stamps are fstamp's: size, modification and change times, identity. Changed answers with
// one stat per entry, re-hashing a file only when its stat moved or is too close to the stamp to
// trust, and listing a directory again only when its stamp is that close.
type Fingerprint struct {
	entries []fpEntry
	taken   time.Time
	sum     string
}

type fpEntry struct {
	path   string
	dir    bool
	exists bool
	stamp  fstamp.Stamp
	digest cas.Digest // a file's content, a directory's listing (listingDigest)
}

// Stamp fingerprints files (hashed) and dirs (by their stamps and names) now.
func Stamp(files, dirs []string) (*Fingerprint, error) {
	return stamp(time.Now(), nil, files, dirs)
}

// stamp fingerprints known (files already read and hashed), then files and dirs.
func stamp(taken time.Time, known []fpEntry, files, dirs []string) (*Fingerprint, error) {
	f := &Fingerprint{taken: taken}
	seen := map[string]bool{}
	for _, e := range known {
		if !seen[e.path] {
			seen[e.path] = true
			f.entries = append(f.entries, e)
		}
	}
	for _, p := range files {
		if seen[p] {
			continue
		}
		seen[p] = true
		e, err := stampFile(p)
		if err != nil {
			return nil, err
		}
		f.entries = append(f.entries, e)
	}
	for _, p := range dirs {
		if seen[p] {
			continue
		}
		seen[p] = true
		_, e := readDirStamped(p)
		f.entries = append(f.entries, e)
	}
	sort.Slice(f.entries, func(i, j int) bool { return f.entries[i].path < f.entries[j].path })
	h := sha256.New()
	var buf [48]byte
	for _, e := range f.entries {
		h.Write([]byte(e.path))
		h.Write([]byte{0})
		switch {
		case !e.exists:
			h.Write([]byte{'-'})
		case e.dir:
			h.Write([]byte{'d'})
			h.Write(e.stamp.Append(buf[:0]))
		default:
			h.Write([]byte{'f'})
			h.Write(e.digest[:])
		}
	}
	f.sum = "sha256:" + hex.EncodeToString(h.Sum(nil))
	return f, nil
}

// readDirStamped lists a directory, sorted by name, and stamps it; the stat comes first, as
// readStamped's does, so an entry made while the directory is read moves the stamp. One that cannot
// be read lists nothing.
func readDirStamped(p string) ([]os.DirEntry, fpEntry) {
	e := fpEntry{path: p, dir: true}
	if st, _, err := fstamp.Stat(p); err == nil {
		e.exists, e.stamp = true, st
	}
	es, _ := os.ReadDir(p)
	e.digest = listingDigest(es)
	return es, e
}

// listingDigest is a directory's entries by name and kind.
func listingDigest(es []os.DirEntry) cas.Digest {
	var b []byte
	for _, e := range es {
		b = append(append(b, e.Name()...), 0)
		b = append(append(b, e.Type().String()...), '\n')
	}
	return cas.Sum(b)
}

// readStamped reads a file and stamps it from the bytes read; the stat comes first, so a write
// racing the read shows as a changed stat later rather than as a stale digest.
func readStamped(p string) ([]byte, fpEntry, error) {
	e := fpEntry{path: p}
	st, _, err := fstamp.Stat(p)
	if err != nil {
		return nil, e, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, e, err
	}
	e.exists, e.stamp, e.digest = true, st, cas.Sum(data)
	return data, e, nil
}

func stampFile(p string) (fpEntry, error) {
	e := fpEntry{path: p}
	st, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return e, nil
	}
	if err != nil {
		return e, err
	}
	d, _, err := cas.SumFile(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return e, nil
		}
		return e, err
	}
	e.exists, e.stamp, e.digest = true, fstamp.Of(p, st), d
	return e, nil
}

// Paths is what f stamps: the files (each manifest read or looked for, the lock) and the
// directories listed.
func (f *Fingerprint) Paths() (files, dirs []string) {
	for _, e := range f.entries {
		if e.dir {
			dirs = append(dirs, e.path)
		} else {
			files = append(files, e.path)
		}
	}
	return files, dirs
}

// String is a digest of the stamped state: equal strings mean an equal shape. A directory's stamp
// is part of it, so a touched directory gives a new string though Changed may say false.
func (f *Fingerprint) String() string { return f.sum }

// Len is the number of files and directories stamped.
func (f *Fingerprint) Len() int { return len(f.entries) }

// Changed reports whether anything stamped is different now: a file's content, a file appearing
// or disappearing, a directory's entries (by its stamp: an entry added or removed moves its
// modification and change times).
func (f *Fingerprint) Changed() (bool, error) {
	for _, e := range f.entries {
		st, _, err := fstamp.Stat(e.path)
		if errors.Is(err, fs.ErrNotExist) {
			if e.exists {
				return true, nil
			}
			continue
		}
		if err != nil {
			return false, err
		}
		if !e.exists {
			return true, nil
		}
		if e.dir {
			if !st.Dir || st != e.stamp {
				return true, nil
			}
			// An entry made in the same clock tick as the stamp leaves it as it was.
			if st.RacyNow(f.taken) {
				es, _ := os.ReadDir(e.path)
				if listingDigest(es) != e.digest {
					return true, nil
				}
			}
			continue
		}
		// A file written within its file system's racy window of the stamp is re-read: a write in
		// the same clock tick can leave its stat unchanged (Git's racy-clean case).
		if st == e.stamp && !st.RacyNow(f.taken) {
			continue
		}
		d, _, err := cas.SumFile(e.path)
		if errors.Is(err, fs.ErrNotExist) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		if d != e.digest {
			return true, nil
		}
	}
	return false, nil
}

// mergePrints is one fingerprint of what a and b stamped (a workspace and a project it
// included), taken at the earlier of their times.
func mergePrints(a, b *Fingerprint) (*Fingerprint, error) {
	if a == nil {
		return b, nil
	}
	if b == nil {
		return a, nil
	}
	taken := a.taken
	if b.taken.Before(taken) {
		taken = b.taken
	}
	return stamp(taken, append(slices.Clone(a.entries), b.entries...), nil, nil)
}
