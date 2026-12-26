// Package textuse finds a declaration's name where text writes it as a use: in the strings of the
// workspace's code, which reflection, configuration and messages read and no compiler checks. A
// rename lists those places (internal/refactor); a usages answer about a type no code uses names
// them (Usages).
package textuse

import (
	"bytes"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"jumpkick.build/jk/internal/graph/extract/syntactic"
)

// MaxFile is the largest file whose text is read for names.
const MaxFile = 4 << 20

// Read is workspace file p's text (under root) when it is read for names: a regular
// file of at most MaxFile bytes, not binary; nil otherwise.
func Read(root, p string) []byte {
	fn := filepath.Join(root, filepath.FromSlash(p))
	if st, err := os.Stat(fn); err != nil || !st.Mode().IsRegular() || st.Size() > MaxFile {
		return nil
	}
	b, err := os.ReadFile(fn)
	if err != nil || bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 {
		return nil
	}
	return b
}

// NameByte reports whether c is a byte of a name.
func NameByte(c byte) bool {
	return c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

// InRanges reports whether [s, e) lies inside one of rs (sorted by start, not overlapping).
func InRanges(rs []syntactic.Range, s, e int) bool {
	i, _ := slices.BinarySearchFunc(rs, s, func(r syntactic.Range, at int) int {
		if r.End <= at {
			return -1
		}
		if r.Start > at {
			return 1
		}
		return 0
	})
	return i < len(rs) && rs[i].Start <= s && e <= rs[i].End
}

// Use is a place text writes a name as a use: its byte offset, whether it is
// qualified by its own type or package (QualifiedBy), and whether it is a type's name as a word
// alone (listed after the others).
type Use struct {
	At              int
	Qualified, Bare bool
}

// InStrings is every place in b, read as text, where name is written as a use the way a string
// would write it: qualified as comments write it (Owner.name, owner.name, Owner#name, Owner::name;
// #name in the declaring file, own; QualifiedBy), or as a call (name(…)); for a type, its name as a
// word. Never within a longer name or as a segment of a longer token (Segment) unless that token is
// a path to a file the rename moves (moved, MovedPath), and never qualified
// by another name (Journal.post when Ledger.post is renamed). qual is what qualifies it (its type, a
// function's package; "" for none). Which of these are inside a string literal, and which
// unqualified ones may mean another declaration of the name (nameScopes), is the caller's to say:
// this reads no syntax.
func InStrings(b []byte, name, qual string, isType, own bool, moved []string) []Use {
	if !bytes.Contains(b, []byte(name)) {
		return nil
	}
	var out []Use
	for off := 0; ; {
		j := bytes.Index(b[off:], []byte(name))
		if j < 0 {
			break
		}
		s, e := off+j, off+j+len(name)
		off = e
		if s > 0 && (NameByte(b[s-1]) || b[s-1] >= 0x80) || e < len(b) && (NameByte(b[e]) || b[e] >= 0x80) {
			continue
		}
		if Segment(b, s, e, qual, !isType) && !MovedPath(b, s, e, moved) {
			continue
		}
		dotted := s > 0 && (b[s-1] == '.' || b[s-1] == '#' || s > 1 && b[s-1] == ':' && b[s-2] == ':')
		call := e < len(b) && b[e] == '('
		switch {
		case QualifiedBy(b[:s], qual, own):
			out = append(out, Use{At: s, Qualified: true})
		case isType:
			// A type's name as a word, or qualified by its package (shop.Inventory).
			out = append(out, Use{At: s, Bare: !dotted && !call})
		case dotted:
			// Another name's member: Journal.post, inv.post.
		case call:
			out = append(out, Use{At: s})
		}
	}
	return out
}

// QualifiedBy reports whether before (the line up to a use) ends with owner and ".", "#" or "::"
// (owner's first letter in either case), or, in the declaring file (own), with a "#" after no name.
func QualifiedBy(before []byte, owner string, own bool) bool {
	w, ok := qualifier(before)
	if !ok {
		return false
	}
	if w == "" {
		return own && before[len(before)-1] == '#'
	}
	return w == owner || w == lowerFirst(owner)
}

// qualifier is the name before (the line up to a use) ends with ahead of its ".", "#" or "::" ("" for
// none: "#name"); false when before ends with none of them.
func qualifier(before []byte) (string, bool) {
	n := len(before)
	switch {
	case n >= 2 && before[n-1] == ':' && before[n-2] == ':':
		n -= 2
	case n >= 1 && (before[n-1] == '.' || before[n-1] == '#'):
		n--
	default:
		return "", false
	}
	k := n
	for k > 0 && NameByte(before[k-1]) {
		k--
	}
	return string(before[k:n]), true
}

// Segment reports whether the name at [s, e) of l is one segment of a longer token rather than a
// name of its own, so no mention of the declaration: joined by "-" or "/" to a name on either side
// (reserve-timeout, path/reserve/x); for a member (a type's or a package's), also followed by ".",
// "#" or "::" and a name (inventory.reserve.max), or qualified by owner's lower-cased spelling that
// a longer token's segments lead to (app.inventory.reserve). A qualifier spelled as declared may
// follow its own package's path (com.shop.Inventory#reserve, example.com/shop.Reserve), and a
// type's name may stand in a dotted path either side (com.shop.Inventory, Inventory.reserve):
// that is its qualified name.
func Segment(l []byte, s, e int, owner string, member bool) bool {
	joined := func(at int, seps string) bool { // l[at] is one of seps between two names
		return at > 0 && at+1 < len(l) && strings.IndexByte(seps, l[at]) >= 0 && NameByte(l[at-1]) && NameByte(l[at+1])
	}
	if joined(s-1, "-/") || joined(e, "-/") {
		return true
	}
	if !member {
		return false
	}
	if joined(e, ".#") || e+2 < len(l) && l[e] == ':' && l[e+1] == ':' && NameByte(l[e+2]) {
		return true
	}
	w, ok := qualifier(l[:s])
	if !ok || w == "" || w == owner {
		return false
	}
	k := s - 1 - len(w)
	if l[s-1] == ':' {
		k--
	}
	return k > 0 && strings.IndexByte(".#:-/", l[k-1]) >= 0 && k > 1 && NameByte(l[k-2])
}

// MovedPath reports whether the name at [s, e) of l is the base name of a path to a file the
// rename moves (one of moved, workspace-relative): the path token around it (names joined by ".",
// "-" or "/", a leading "./" and a closing "." aside) is that file's path or a tail of it holding
// its whole base name, with or without its extension, and the name is the base name's start. Such
// a path is the file's, and renaming the name in it writes the file's new path.
func MovedPath(l []byte, s, e int, moved []string) bool {
	if len(moved) == 0 {
		return false
	}
	inPath := func(c byte) bool { return NameByte(c) || c == '.' || c == '-' || c == '/' }
	a, z := s, e
	for a > 0 && inPath(l[a-1]) {
		a--
	}
	for z < len(l) && inPath(l[z]) {
		z++
	}
	for z > e && l[z-1] == '.' {
		z--
	}
	tok := string(l[a:z])
	for strings.HasPrefix(tok, "./") {
		tok, a = tok[2:], a+2
	}
	for _, m := range moved {
		base := path.Base(m)
		ext := path.Ext(base)
		for _, f := range [][2]string{{m, base}, {strings.TrimSuffix(m, ext), strings.TrimSuffix(base, ext)}} {
			full, b := f[0], f[1]
			if (tok == full || strings.HasSuffix(full, "/"+tok)) && len(tok) >= len(b) && s-a == len(tok)-len(b) {
				return true
			}
		}
	}
	return false
}

func lowerFirst(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToLower(r)) + s[n:]
}
