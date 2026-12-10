package outline

import (
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// jsonFormat reads JSON (and JSON with comments, as tsconfig.json and devcontainer.json are
// written) into the trees YAML gives, read the same way (tree.go): a Kubernetes manifest or an
// OpenAPI document in JSON is read as one, any other file outlined by its keys. A syntax error
// ends the reading there, as a gap.
var jsonFormat = format{
	name:  "json",
	kind:  treeKind,
	rules: []graph.Rule{{Glob: "*.json", Fold: true}},
	read: func(d *doc) {
		readTree(d, parseJSON(d), false)
	},
}

// jsonScan is a tolerant JSON reader over a doc's lines.
type jsonScan struct {
	d    *doc
	n, i int // the current line (0-based) and byte in it
	bad  bool
}

func parseJSON(d *doc) []*node {
	s := &jsonScan{d: d}
	root := &node{indent: -1}
	if !s.skip() {
		return nil
	}
	switch s.peek() {
	case '{', '[':
		s.value(root, nil)
	default:
		return nil
	}
	if s.bad {
		d.gaps = append(d.gaps, graph.Gap{Line: s.n + 1, Text: cutText(s.rest(), 40), Why: "a syntax error: the rest is not outlined"})
	}
	if len(root.kids) == 0 {
		return nil
	}
	return []*node{root}
}

func (s *jsonScan) rest() string {
	if s.n >= len(s.d.lines) {
		return ""
	}
	return s.d.lines[s.n][min(s.i, len(s.d.lines[s.n])):]
}

// skip moves past white space and comments; false at the end.
func (s *jsonScan) skip() bool {
	for s.n < len(s.d.lines) {
		l := s.d.lines[s.n]
		for s.i < len(l) && (l[s.i] == ' ' || l[s.i] == '\t') {
			s.i++
		}
		switch {
		case s.i >= len(l):
			s.n, s.i = s.n+1, 0
		case strings.HasPrefix(l[s.i:], "//"):
			s.n, s.i = s.n+1, 0
		case strings.HasPrefix(l[s.i:], "/*"):
			s.i += 2
			for s.n < len(s.d.lines) {
				if j := strings.Index(s.d.lines[s.n][s.i:], "*/"); j >= 0 {
					s.i += j + 2
					break
				}
				s.n, s.i = s.n+1, 0
			}
		default:
			return true
		}
	}
	return false
}

func (s *jsonScan) peek() byte { return s.d.lines[s.n][s.i] }

// value reads one value into parent: an object's members become key nodes under it (or under
// into, for an object that is a list item), an array's elements item nodes; a scalar is returned.
func (s *jsonScan) value(parent, into *node) string {
	if s.bad || !s.skip() {
		s.bad = true
		return ""
	}
	switch c := s.peek(); c {
	case '{':
		s.i++
		holder := parent
		if into != nil {
			holder = into
		}
		for !s.bad {
			if !s.skip() {
				s.bad = true
				return ""
			}
			if s.peek() == '}' {
				s.i++
				holder.end = max(holder.end, s.n+1)
				return ""
			}
			if s.peek() == ',' {
				s.i++
				continue
			}
			if s.peek() != '"' {
				s.bad = true
				return ""
			}
			line, col := s.n+1, s.i+1
			key := s.str()
			if !s.skip() || s.peek() != ':' {
				s.bad = true
				return ""
			}
			s.i++
			kn := &node{key: key, line: line, col: col + 1, end: line}
			holder.kids = append(holder.kids, kn)
			kn.vcol = s.i + 1
			if s.skip() {
				kn.vcol = s.i + 1
				if s.peek() == '"' {
					kn.vcol++
				}
			}
			kn.val = s.value(kn, nil)
			kn.end = max(kn.end, s.n+1)
			holder.end = max(holder.end, kn.end)
			s.after('}')
		}
	case '[':
		s.i++
		for !s.bad {
			if !s.skip() {
				s.bad = true
				return ""
			}
			if s.peek() == ']' {
				s.i++
				parent.end = max(parent.end, s.n+1)
				return ""
			}
			if s.peek() == ',' {
				s.i++
				continue
			}
			it := &node{item: true, line: s.n + 1, col: s.i + 1, end: s.n + 1, vcol: s.i + 1}
			if s.peek() == '"' {
				it.vcol++
			}
			parent.kids = append(parent.kids, it)
			it.val = s.value(it, it)
			it.end = max(it.end, s.n+1)
			s.after(']')
		}
	case '"':
		return s.str()
	default:
		l := s.d.lines[s.n]
		j := s.i
		for j < len(l) && !strings.ContainsRune(",}] \t", rune(l[j])) {
			j++
		}
		if j == s.i {
			s.bad = true
			return ""
		}
		v := l[s.i:j]
		s.i = j
		return v
	}
	return ""
}

// after checks what follows a member or element: a comma (taken) or the closing bracket.
func (s *jsonScan) after(closing byte) {
	if s.bad {
		return
	}
	if !s.skip() {
		s.bad = true
		return
	}
	switch s.peek() {
	case ',':
		s.i++
	case closing:
	default:
		s.bad = true
	}
}

// str reads a string at the cursor (no escapes decoded but \" and \\); a string cut by the end of
// its line ends there.
func (s *jsonScan) str() string {
	l := s.d.lines[s.n]
	s.i++
	var b strings.Builder
	for s.i < len(l) {
		c := l[s.i]
		switch c {
		case '\\':
			if s.i+1 < len(l) {
				b.WriteByte(l[s.i+1])
			}
			s.i += 2
			continue
		case '"':
			s.i++
			return b.String()
		}
		b.WriteByte(c)
		s.i++
	}
	s.bad = true
	return b.String()
}
