// Package templates reads template files (server-side HTML templates, Go's text/template and
// html/template files, mustache-style pages) for the members their expressions read: each field,
// property or method a path names after its first value, as a name mention the linker matches to
// the declarations of that name, inferred (ambiguous when several declare it). Nothing compiles a
// template, so a rename that misses one fails only when the page renders; these mentions make it a
// use the rename lists, and its tests can ask for.
//
// Read:
//   - expression-language paths, ${a.b.c} anywhere in the file and *{b.c} in an attribute or an
//     inline expression ([[*{b}]]): the first segment of ${…} is a value the page was given (no
//     mention), each later one a property; under th:object="${x}" the first segment of *{…} is a
//     property of x. A property p mentions p (a field or property) and its accessors getP and isP
//     (methods); a segment called (b.size()) mentions the method alone. #{…} (a message key) and
//     @{…} (a link) are not paths; utility objects (#strings.x) and bean references (@b.x) are
//     skipped.
//   - actions {{…}}: a chain from the dot ({{.Order.Total}}, {{range .Items}}) names a field or
//     method of each value in turn, of a Go declaration (the template packages' rule); a chain
//     from a variable ({{$o.Total}}) the same past the variable; a dotted path without a leading
//     dot ({{ account.owner }}) a property past its first value, as ${…}.
//
// Each mention's context is "template", and "template <q>" when the segment follows another,
// q: the value or property it is read off (account in ${account.owner}), which a rename compares
// with the declaring type's name.
//
// Not read: a template file of another extension, expressions built at run time, a page's script.
package templates

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/ids"
)

// Version is the extractor's version.
const Version = "1"

// Context is the context of every mention this package makes; a mention read off a named value
// has Context + " " + the value's name.
const Context = "template"

// maxMentions bounds the mentions of one file.
const maxMentions = 4000

// suffixes are the template files read, by extension.
var suffixes = []string{
	".html", ".htm", ".xhtml", ".jsp", ".jspx", ".ftl", ".ftlh", ".vm",
	".tmpl", ".gotmpl", ".gohtml", ".mustache", ".hbs", ".handlebars",
}

// Extractor reads template files.
var Extractor graph.Extractor = extractor{}

type extractor struct{}

func (extractor) Name() string     { return "templates" }
func (extractor) Version() string  { return Version }
func (extractor) Tier() graph.Tier { return graph.Outline }

// Register adds the extractor for every template file.
func Register(r *graph.Registry) error {
	rules := make([]graph.Rule, 0, len(suffixes))
	for _, s := range suffixes {
		rules = append(rules, graph.Rule{Glob: "*" + s, Fold: true})
	}
	return r.Register(Extractor, rules...)
}

func (x extractor) Extract(p string, src []byte) (*graph.Fragment, error) {
	b := graph.NewBuilder(x, p, src, "template")
	s := &scan{b: b, text: string(src)}
	s.lineStarts()
	s.run()
	return b.Build(), nil
}

// scan is one file being read.
type scan struct {
	b      *graph.Builder
	text   string
	starts []int // byte offset of each line
	object string
	n      int
}

func (s *scan) lineStarts() {
	s.starts = append(s.starts, 0)
	for i := 0; i < len(s.text); i++ {
		if s.text[i] == '\n' {
			s.starts = append(s.starts, i+1)
		}
	}
}

// span is the span of text[a:b] (on one line).
func (s *scan) span(a, b int) graph.Span {
	lo, hi := 0, len(s.starts)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if s.starts[mid] <= a {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	col := a - s.starts[lo] + 1
	return graph.SpanOn(lo+1, col, col+b-a)
}

// run reads every expression in the file, in order: a th:object before a *{…} sets its value.
func (s *scan) run() {
	t := s.text
	for i := 0; i+1 < len(t) && s.n < maxMentions; i++ {
		switch {
		case t[i] == '$' && t[i+1] == '{':
			end := closing(t, i+2)
			s.object = objectOf(t, i, end, s.object)
			s.path(i+2, end, el, "")
			i = end
		case t[i] == '*' && t[i+1] == '{' && i > 0 && strings.IndexByte(`"'[(,= `, t[i-1]) >= 0:
			end := closing(t, i+2)
			s.path(i+2, end, el, s.object)
			i = end
		case t[i] == '{' && t[i+1] == '{':
			end := strings.Index(t[i+2:], "}}")
			if end < 0 {
				return
			}
			s.path(i+2, i+2+end, action, "")
			i = i + 2 + end + 1
		}
	}
}

// objectOf is the value *{…} reads after the ${…} at t[at:end]: the last segment of its path when
// the expression is a th:object's value, else the value before it.
func objectOf(t string, at, end int, was string) string {
	head := strings.TrimRight(t[max(0, at-24):at], `"' =`)
	if !strings.HasSuffix(head, "th:object") && !strings.HasSuffix(head, "data-th-object") {
		return was
	}
	expr := strings.TrimSpace(t[at+2 : end])
	if i := strings.LastIndexByte(expr, '.'); i >= 0 {
		expr = expr[i+1:]
	}
	if !isName(expr) {
		return ""
	}
	return expr
}

// closing is the offset of the brace that closes an expression opened before i (or len(t)).
func closing(t string, i int) int {
	depth := 0
	for j := i; j < len(t); j++ {
		switch t[j] {
		case '{':
			depth++
		case '}':
			if depth == 0 {
				return j
			}
			depth--
		case '\'', '"':
			k := strings.IndexByte(t[j+1:], t[j])
			if k < 0 {
				return len(t)
			}
			j += k + 1
		case '\n':
			if j-i > 400 {
				return j
			}
		}
	}
	return len(t)
}

// dialect is which kind of expression a path is in.
type dialect int

const (
	el     dialect = iota // ${…}, *{…}
	action                // {{…}}
)

// keywords are the words of either dialect that are no value.
var keywords = map[string]bool{
	"and": true, "or": true, "not": true, "eq": true, "ne": true, "lt": true, "gt": true, "le": true,
	"ge": true, "true": true, "false": true, "null": true, "nil": true, "div": true, "mod": true,
	"instanceof": true, "new": true, "empty": true,
}

// path reads the expression t[a:b] of dialect d: every path in it, a path from the dot of an
// action or a selection's object reading a property from its first segment.
func (s *scan) path(a, b int, d dialect, object string) {
	t := s.text
	for i := a; i < b; {
		c := t[i]
		switch {
		case c == '\'' || c == '"' || c == '`':
			k := strings.IndexByte(t[i+1:b], c)
			if k < 0 {
				return
			}
			i += k + 2
		case c == '#' || c == '@':
			// A utility object or a bean reference: skip its whole path.
			i++
			for i < b && (nameByte(t[i]) || t[i] == '.') {
				i++
			}
		case c == '.' && d == action && (i == a || !nameByte(t[i-1]) && t[i-1] != ')' && t[i-1] != ']'):
			// A chain from the dot: every segment is a member.
			i = s.chain(i, b, d, "")
		case c == '$' && d == action:
			// A variable: $x.A.B, or $.A from the root.
			j := i + 1
			for j < b && nameByte(t[j]) {
				j++
			}
			i = s.chain(j, b, d, t[i+1:j])
		case nameStart(c):
			j := i
			for j < b && nameByte(t[j]) {
				j++
			}
			w := t[i:j]
			first := object != "" && i == firstWord(t, a)
			switch {
			case first:
				s.member(i, j, d, object, called(t, j, b))
				i = s.chain(j, b, d, w)
			case keywords[w] || j < b && t[j] == '(' && d == el:
				i = j
			default:
				i = s.chain(j, b, d, w)
			}
		case c >= '0' && c <= '9':
			for i < b && (nameByte(t[i]) || t[i] == '.') {
				i++
			}
		default:
			i++
		}
	}
}

// firstWord is the offset of the first name in t[a:], past spaces.
func firstWord(t string, a int) int {
	for a < len(t) && (t[a] == ' ' || t[a] == '\t') {
		a++
	}
	return a
}

// chain reads the segments after offset i ('.' or "?." then a name, an index or a call between
// them) as members, each read off the segment before it (q to start). It returns the offset past
// the chain.
func (s *scan) chain(i, b int, d dialect, q string) int {
	t := s.text
	for i < b {
		switch {
		case t[i] == '[':
			k := strings.IndexByte(t[i:b], ']')
			if k < 0 {
				return b
			}
			i += k + 1
			continue
		case t[i] == '(' && d == el:
			k := strings.IndexByte(t[i:b], ')')
			if k < 0 {
				return b
			}
			i += k + 1
			continue
		case t[i] == '?' && i+1 < b && t[i+1] == '.':
			i++
		}
		if i >= b || t[i] != '.' {
			return i
		}
		j := i + 1
		for j < b && nameByte(t[j]) {
			j++
		}
		if j == i+1 || !nameStart(t[i+1]) {
			return j
		}
		s.member(i+1, j, d, q, called(t, j, b))
		q = t[i+1 : j]
		i = j
	}
	return i
}

// called reports whether the segment ending at j is called (b.size()).
func called(t string, j, b int) bool { return j < b && t[j] == '(' }

// member records the segment t[a:b], read off q, as a mention of what declares it.
func (s *scan) member(a, b int, d dialect, q string, call bool) {
	name := s.text[a:b]
	if keywords[name] {
		return
	}
	ctx := Context
	if q != "" && q != "." {
		ctx += " " + q
	}
	sp := s.span(a, b)
	add := func(text string, rel string, kinds ...graph.DeclKind) {
		s.n++
		m := graph.Mention{Kind: graph.MentionName, Text: text, Rel: rel, Span: sp, Context: ctx, DeclKinds: kinds, Hidden: true}
		if d == action && s.goChain(a) {
			m.Scheme = ids.SchemeGo
		}
		s.b.Mention(m)
	}
	switch {
	case call:
		add(name, graph.RelCall, graph.KindMethod, graph.KindFunction)
	case d == action && s.goChain(a):
		add(name, graph.RelRead, graph.KindField, graph.KindMethod)
	default:
		add(name, graph.RelRead, graph.KindField, graph.KindProperty)
		if d == el {
			up := upper(name)
			add("get"+up, graph.RelCall, graph.KindMethod)
			add("is"+up, graph.RelCall, graph.KindMethod)
		}
	}
}

// goChain reports whether the segment at a is in a chain from the dot or a variable ($x.A): the
// template packages' field-or-method chain, never a dotted path of another engine.
func (s *scan) goChain(a int) bool {
	t := s.text
	i := a - 1 // the '.'
	for i > 0 {
		c := t[i-1]
		switch {
		case nameByte(c) || c == '.' || c == ']' || c == ')':
			i--
			continue
		case c == '$':
			return true
		}
		break
	}
	return i < len(t) && t[i] == '.'
}

func upper(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

func nameStart(c byte) bool { return c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' }

func nameByte(c byte) bool { return nameStart(c) || c >= '0' && c <= '9' }

func isName(s string) bool {
	if s == "" || !nameStart(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !nameByte(s[i]) {
			return false
		}
	}
	return true
}
