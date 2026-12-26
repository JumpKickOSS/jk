package srctree

import (
	"path"
	"strings"
)

// Glob is a compiled pattern of slash-separated segments: a build's source filters (CompileGlob) and
// an ignore file's rules (ignore.go) match by it.
type Glob []pathSeg

// pathSeg is one slash-separated part of a pattern, compiled: most are a literal name, "**", or
// "*" followed by a literal (a suffix), which need no glob matcher (path.Match was most of a
// refresh's walk on jk's tree, which runs before every graph question).
type pathSeg struct {
	kind segKind
	s    string // the literal, the suffix, or the glob
}

type segKind uint8

const (
	segGlob segKind = iota
	segLit
	segAny    // **: any number of segments, none included
	segSuffix // *<literal>
	segStar   // *
)

func compileSeg(s string) pathSeg {
	const meta = `*?[\`
	switch {
	case s == "**":
		return pathSeg{kind: segAny}
	case s == "*":
		return pathSeg{kind: segStar}
	case !strings.ContainsAny(s, meta):
		return pathSeg{kind: segLit, s: s}
	case s[0] == '*' && !strings.ContainsAny(s[1:], meta):
		return pathSeg{kind: segSuffix, s: s[1:]}
	}
	return pathSeg{kind: segGlob, s: strings.ReplaceAll(s, "[!", "[^")}
}

// CompileGlob is a build's glob: "*" and "?" within a segment (path.Match), a "**" segment any
// number of segments, none included, wherever it stands.
func CompileGlob(glob string) Glob {
	var out Glob
	for _, s := range strings.Split(strings.TrimPrefix(glob, "/"), "/") {
		out = append(out, compileSeg(s))
	}
	return out
}

func (g pathSeg) match(name string) bool {
	switch g.kind {
	case segLit:
		return g.s == name
	case segStar:
		return true
	case segSuffix:
		return strings.HasSuffix(name, g.s)
	}
	ok, _ := path.Match(g.s, name)
	return ok
}

// Match reports whether pat matches the whole of the path p, split at its slashes. Only the last "**" met is ever
// taken back (a longer match of an earlier one leaves less for the rest, never more), so the
// work is at most len(pat) times len(p), however many "**" there are.
func (pat Glob) Match(p []string) bool {
	i, j := 0, 0
	star, from := -1, 0 // the last "**" met, and where the segments after it are tried from
	for j < len(p) {
		switch {
		case i < len(pat) && pat[i].kind == segAny:
			star, from = i, j
			i++
		case i < len(pat) && pat[i].match(p[j]):
			i++
			j++
		case star >= 0:
			from++
			i, j = star+1, from
		default:
			return false
		}
	}
	for i < len(pat) && pat[i].kind == segAny {
		i++
	}
	return i == len(pat)
}
