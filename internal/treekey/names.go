package treekey

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"jumpkick.build/jk/internal/fstamp"
)

// NamesLimit bounds the entries a names digest walks: a larger tree is not keyed (ErrTooLarge).
const NamesLimit = 1_000_000

// namesMax is NamesLimit, lowered by tests.
var namesMax = NamesLimit

// Names is "names:" + a digest of every entry under root by its relative path and kind: a
// directory, a regular file, a symbolic link (or a Windows junction) with its target, anything
// else. No size, time, mode
// or content enters it, so it moves only when an entry is made, removed, renamed or changes kind
// (or a link its target). .git directories below the root are left out, and so is every entry skip
// reports (a directory with all below it; rel is /-separated). A root that is not there digests as
// "names:absent".
//
// Each directory's part is remembered while its stamp holds (an entry made, removed or renamed in
// it moves the stamp) under filter, which names skip (two callers that leave out different entries
// pass different filters): an unchanged tree costs a stat per directory.
func Names(root, filter string, skip func(abs, rel string, dir bool) bool) (string, error) {
	if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
		return "names:absent", nil
	}
	n := 0
	d, err := dirNames(root, "", filter, skip, &n)
	if err != nil {
		return "", err
	}
	return "names:" + d, nil
}

// dirNames is the digest of dir (rel to the root): its own entries' names and kinds, then each
// subdirectory's name and digest, in name order. n counts the entries walked.
func dirNames(dir, rel, filter string, skip func(abs, rel string, dir bool) bool, n *int) (string, error) {
	taken := time.Now() // before the stat: a slow listing is no reason to trust its stamp
	st, _, serr := fstamp.Stat(dir)
	key := dir + "\x00" + filter
	var own string
	var subs []string
	var count int
	if m, ok := loadNames(key); ok && serr == nil && m.stamp == st {
		own, subs, count = m.own, m.subs, m.count
	} else {
		es, err := os.ReadDir(dir)
		if err != nil {
			return "", err
		}
		h := sha256.New()
		for _, e := range es { // ReadDir sorts by name
			r := e.Name()
			if rel != "" {
				r = rel + "/" + e.Name()
			}
			abs := filepath.Join(dir, e.Name())
			t := e.Type()
			if t.IsDir() && e.Name() == ".git" || skip != nil && skip(abs, r, t.IsDir()) {
				continue
			}
			count++
			if t.IsDir() {
				subs = append(subs, e.Name())
				continue
			}
			h.Write([]byte(e.Name() + "\x00" + entryKind(abs, t) + "\n"))
		}
		own = hex.EncodeToString(h.Sum(nil))
		if serr == nil && !st.RacyNow(taken) {
			if after, _, err := fstamp.Stat(dir); err == nil && after == st {
				storeNames(key, namesMemo{stamp: st, own: own, subs: subs, count: count})
			}
		}
	}
	if *n += count; *n > namesMax {
		return "", ErrTooLarge
	}
	h := sha256.New()
	h.Write([]byte(own + "\n"))
	for _, s := range subs {
		r := s
		if rel != "" {
			r = rel + "/" + s
		}
		d, err := dirNames(filepath.Join(dir, s), r, filter, skip, n)
		if err != nil {
			return "", err
		}
		h.Write([]byte(s + "\x00dir " + d + "\n"))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// namesMemo is one directory's part of a names digest, while its stamp holds: the digest of its
// entries that are not directories, its subdirectories' names, and how many entries it holds.
type namesMemo struct {
	stamp fstamp.Stamp
	own   string
	subs  []string
	count int
}

// names remembers each directory's part, bounded at namesMemoDirs directories, past which it
// starts again.
var names struct {
	sync.Mutex
	m map[string]namesMemo
}

const namesMemoDirs = 200_000

func loadNames(key string) (namesMemo, bool) {
	names.Lock()
	defer names.Unlock()
	m, ok := names.m[key]
	return m, ok
}

func storeNames(key string, m namesMemo) {
	names.Lock()
	defer names.Unlock()
	if names.m == nil || len(names.m) > namesMemoDirs {
		names.m = map[string]namesMemo{}
	}
	names.m[key] = m
}

// NamesListLimit bounds the entries NamesList returns: a larger tree is listed as ErrTooLarge.
const NamesListLimit = 200_000

// NamesList is every entry Names digests under root, sorted: "<rel>\x00<kind>", kind being dir,
// file, link:<target> or other. A root that is not there lists nothing.
func NamesList(root string, skip func(abs, rel string, dir bool) bool) ([]string, error) {
	if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var out []string
	var walk func(dir, rel string) error
	walk = func(dir, rel string) error {
		es, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range es {
			r := e.Name()
			if rel != "" {
				r = rel + "/" + e.Name()
			}
			abs := filepath.Join(dir, e.Name())
			t := e.Type()
			if t.IsDir() && e.Name() == ".git" || skip != nil && skip(abs, r, t.IsDir()) {
				continue
			}
			if len(out) >= NamesListLimit {
				return ErrTooLarge
			}
			out = append(out, r+"\x00"+entryKind(abs, t))
			if t.IsDir() {
				if err := walk(abs, r); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(root, ""); err != nil {
		return nil, err
	}
	slices.Sort(out)
	return out, nil
}

// entryKind is how Names spells an entry's kind: dir, file, link:<target> (a symbolic link, or
// a reparse point that reads as one, as a Windows junction does), or other.
func entryKind(abs string, t fs.FileMode) string {
	switch {
	case t.IsDir():
		return "dir"
	case t.IsRegular():
		return "file"
	case t&(fs.ModeSymlink|fs.ModeIrregular) != 0:
		if target, err := os.Readlink(abs); err == nil {
			return "link:" + filepath.ToSlash(target)
		}
	}
	return "other"
}
