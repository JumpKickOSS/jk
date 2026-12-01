package action

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// FoldName is rel as a case-insensitive, normalization-insensitive file system (Windows' NTFS,
// macOS's APFS and HFS+) compares it: NFC-normalized, each letter case-folded (the smallest rune
// of its simple-folding orbit, so K, k and the Kelvin sign, or s, S and the long s, are one), and
// each segment without the trailing dots and spaces Windows drops. Two names that fold equal are
// one file there (or may be: a false clash only costs a cache miss).
func FoldName(rel string) string {
	ascii := true
	for i := 0; i < len(rel); i++ {
		if rel[i] >= 0x80 {
			ascii = false
			break
		}
	}
	var f string
	if ascii {
		f = strings.ToLower(rel)
	} else {
		f = strings.Map(foldRune, norm.NFC.String(rel))
	}
	if !strings.Contains(f, ". ") && !strings.Contains(f, "./") && !strings.Contains(f, " /") && !strings.HasSuffix(f, ".") && !strings.HasSuffix(f, " ") {
		return f
	}
	segs := strings.Split(f, "/")
	for i, s := range segs {
		segs[i] = strings.TrimRight(s, ". ")
	}
	return strings.Join(segs, "/")
}

// foldRune is the smallest rune of r's simple case-folding orbit, lower-cased when that is ASCII
// (so an ASCII-only name folds as strings.ToLower does).
func foldRune(r rune) rune {
	m := r
	for c := unicode.SimpleFold(r); c != r; c = unicode.SimpleFold(c) {
		if c < m {
			m = c
		}
	}
	if m < 0x80 {
		return unicode.ToLower(m)
	}
	return m
}

// FoldCollision is a pair of the "/"-separated relative names that would be one path on such a
// file system, ("", "") when there is none. A name ending in "/" is a directory; any other is a
// file or a link. See [FoldSet.Add] for what collides. A restore refuses such a set on every
// platform, so a cache entry means the same tree everywhere and never writes one entry over
// another by case.
func FoldCollision(names []string) (string, string) {
	var s FoldSet
	for _, n := range names {
		dir := strings.HasSuffix(n, "/")
		n = strings.TrimSuffix(n, "/")
		if prev, ok := s.Add(n, dir); !ok {
			return prev, n
		}
	}
	return "", ""
}

// FoldSet is the names of a tree as they are laid down, folded ([FoldName]).
type FoldSet struct {
	seen map[string]foldEntry // folded name -> as first written
}

type foldEntry struct {
	as  string
	dir bool
}

// Add records name (a directory when dir) and the directories on its way. It is refused (ok
// false, with the name it meets) when name folds equal to one already there (but a directory
// named twice exactly), when a directory on its way folds equal to a name written otherwise or
// to a file or link (an entry under a link is laid down through it), and when name is a file or
// link and a name already lies under it.
func (s *FoldSet) Add(name string, dir bool) (prev string, ok bool) {
	if s.seen == nil {
		s.seen = map[string]foldEntry{}
	}
	for d := name; ; {
		i := strings.LastIndexByte(d, '/')
		if i < 0 {
			break
		}
		d = d[:i]
		f := FoldName(d)
		e, had := s.seen[f]
		if had {
			if !e.dir || e.as != d {
				return e.as, false
			}
			break // its own way was judged when it was added
		}
		s.seen[f] = foldEntry{d, true}
	}
	f := FoldName(name)
	if e, had := s.seen[f]; had {
		if !(e.dir && dir && e.as == name) {
			return e.as, false
		}
		return "", true
	}
	s.seen[f] = foldEntry{name, dir}
	return "", true
}
