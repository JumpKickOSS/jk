package manifest

import (
	"fmt"
	"strconv"
	"strings"
)

// A document is a TOML file cut into the pieces a rewrite moves: sections (a table header and the
// statements under it, the root section first, with no header) and statements (one key/value,
// however many lines its value takes). Each piece keeps its exact text, with the blank and
// comment lines above it as its leading trivia.
type document struct {
	sections []*section
	// tail is the trivia after the last statement or header.
	tail string
	eol  string
	// mapper is where a path goes (Map, or MapFrontEnd for a front end, whose [node] stays).
	mapper   func([]string) []string
	frontEnd bool
}

type section struct {
	trivia string // blank and comment lines above the header
	header string // the header line without its line ending ("" for the root section)
	path   []string
	keys   []rawKey // the header's key segments as written
	array  bool     // [[array of tables]]
	stmts  []*stmt
	// open and close are the header line's text around its key: "[" / "[[" with spaces, and
	// "]" … to the end of the line (a trailing comment included).
	open, close string
}

type stmt struct {
	trivia string
	indent string
	keys   []rawKey
	// keyText is the key exactly as written.
	keyText string
	// rest is the text after the key up to and including the end of its last line, without the
	// line ending: " = value  # comment".
	rest string
	// value is the value's own text (inside rest).
	value string
}

// rawKey is one key segment: its value and how it was written (bare, "quoted", 'literal').
type rawKey struct {
	name string
	raw  string
}

func names(ks []rawKey) []string {
	out := make([]string, len(ks))
	for i, k := range ks {
		out[i] = k.name
	}
	return out
}

// scanner walks the source.
type scanner struct {
	src string
	i   int
}

func (s *scanner) errorf(format string, a ...any) error {
	return fmt.Errorf("line %d: %s", 1+strings.Count(s.src[:min(s.i, len(s.src))], "\n"), fmt.Sprintf(format, a...))
}

// parse cuts src into a document.
func parse(src string) (*document, error) {
	d := &document{eol: "\n"}
	if strings.Contains(src, "\r\n") {
		d.eol = "\r\n"
	}
	s := &scanner{src: src}
	cur := &section{}
	d.sections = append(d.sections, cur)
	var trivia strings.Builder
	for s.i < len(src) {
		start := s.i
		end := strings.IndexByte(src[s.i:], '\n')
		lineEnd := len(src)
		if end >= 0 {
			lineEnd = s.i + end + 1
		}
		line := src[s.i:lineEnd]
		body := strings.TrimLeft(line, " \t")
		if t := strings.TrimRight(body, "\r\n"); t == "" || t[0] == '#' {
			trivia.WriteString(line)
			s.i = lineEnd
			continue
		}
		indent := line[:len(line)-len(body)]
		if body[0] == '[' {
			sec, err := s.header(start, indent)
			if err != nil {
				return nil, err
			}
			sec.trivia = trivia.String()
			trivia.Reset()
			d.sections = append(d.sections, sec)
			cur = sec
			continue
		}
		st, err := s.statement(start + len(indent))
		if err != nil {
			return nil, err
		}
		st.indent = indent
		st.trivia = trivia.String()
		trivia.Reset()
		cur.stmts = append(cur.stmts, st)
	}
	d.tail = trivia.String()
	return d, nil
}

// header reads a [table] or [[array]] line at s.i (after its indent).
func (s *scanner) header(lineStart int, indent string) (*section, error) {
	s.i = lineStart + len(indent)
	sec := &section{}
	open := "["
	if strings.HasPrefix(s.src[s.i:], "[[") {
		open, sec.array = "[[", true
	}
	s.i += len(open)
	s.ws()
	sec.open = indent + s.src[lineStart+len(indent):s.i]
	keys, err := s.key()
	if err != nil {
		return nil, err
	}
	sec.keys, sec.path = keys, names(keys)
	closeStart := s.i
	s.ws()
	want := "]"
	if sec.array {
		want = "]]"
	}
	if !strings.HasPrefix(s.src[s.i:], want) {
		return nil, s.errorf("a table header must end with %s", want)
	}
	s.i += len(want)
	if err := s.lineEnd(); err != nil {
		return nil, err
	}
	sec.close = strings.TrimRight(s.src[closeStart:s.i], "\r\n")
	sec.header = strings.TrimRight(s.src[lineStart:s.i], "\r\n")
	return sec, nil
}

// statement reads key = value at s.i.
func (s *scanner) statement(at int) (*stmt, error) {
	s.i = at
	keys, err := s.key()
	if err != nil {
		return nil, err
	}
	keyText := s.src[at:s.i]
	restStart := s.i
	s.ws()
	if s.i >= len(s.src) || s.src[s.i] != '=' {
		return nil, s.errorf("expected = after the key %q", strings.Join(names(keys), "."))
	}
	s.i++
	s.ws()
	vstart := s.i
	if err := s.value(); err != nil {
		return nil, err
	}
	value := s.src[vstart:s.i]
	if err := s.lineEnd(); err != nil {
		return nil, err
	}
	return &stmt{keys: keys, keyText: keyText, rest: strings.TrimRight(s.src[restStart:s.i], "\r\n"), value: value}, nil
}

func (s *scanner) ws() {
	for s.i < len(s.src) && (s.src[s.i] == ' ' || s.src[s.i] == '\t') {
		s.i++
	}
}

// wsnl skips spaces, line breaks and comments (inside an array or an inline table).
func (s *scanner) wsnl() {
	for s.i < len(s.src) {
		switch c := s.src[s.i]; {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			s.i++
		case c == '#':
			for s.i < len(s.src) && s.src[s.i] != '\n' {
				s.i++
			}
		default:
			return
		}
	}
}

// lineEnd accepts spaces and an optional comment, then the line break (or the end of the file).
func (s *scanner) lineEnd() error {
	s.ws()
	if s.i < len(s.src) && s.src[s.i] == '#' {
		for s.i < len(s.src) && s.src[s.i] != '\n' {
			s.i++
		}
	}
	switch {
	case s.i >= len(s.src):
		return nil
	case s.src[s.i] == '\n':
		s.i++
		return nil
	case strings.HasPrefix(s.src[s.i:], "\r\n"):
		s.i += 2
		return nil
	}
	return s.errorf("unexpected %q after a value", s.src[s.i])
}

func isBare(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

// key reads a dotted key.
func (s *scanner) key() ([]rawKey, error) {
	var out []rawKey
	for {
		s.ws()
		start := s.i
		var name string
		switch {
		case s.i < len(s.src) && s.src[s.i] == '"':
			end, err := s.basicString()
			if err != nil {
				return nil, err
			}
			u, err := unquoteBasic(s.src[start:end])
			if err != nil {
				return nil, s.errorf("%v", err)
			}
			name, s.i = u, end
		case s.i < len(s.src) && s.src[s.i] == '\'':
			end := strings.IndexByte(s.src[s.i+1:], '\'')
			if end < 0 {
				return nil, s.errorf("unterminated literal key")
			}
			name, s.i = s.src[s.i+1:s.i+1+end], s.i+end+2
		default:
			for s.i < len(s.src) && isBare(s.src[s.i]) {
				s.i++
			}
			if s.i == start {
				return nil, s.errorf("expected a key")
			}
			name = s.src[start:s.i]
		}
		out = append(out, rawKey{name: name, raw: s.src[start:s.i]})
		save := s.i
		s.ws()
		if s.i < len(s.src) && s.src[s.i] == '.' {
			s.i++
			continue
		}
		s.i = save
		return out, nil
	}
}

// basicString returns the end of the "…" string at s.i (one past the closing quote).
func (s *scanner) basicString() (int, error) {
	for j := s.i + 1; j < len(s.src); j++ {
		switch s.src[j] {
		case '\\':
			j++
		case '"':
			return j + 1, nil
		case '\n':
			return 0, s.errorf("unterminated string")
		}
	}
	return 0, s.errorf("unterminated string")
}

// value skips one value at s.i.
func (s *scanner) value() error {
	if s.i >= len(s.src) {
		return s.errorf("expected a value")
	}
	rest := s.src[s.i:]
	switch {
	case strings.HasPrefix(rest, `"""`), strings.HasPrefix(rest, "'''"):
		q := rest[:3]
		j := s.i + 3
		for {
			k := strings.Index(s.src[j:], q)
			if k < 0 {
				return s.errorf("unterminated multi-line string")
			}
			j += k
			if q == `"""` && escaped(s.src, j) {
				j++
				continue
			}
			j += 3
			for n := 0; n < 2 && j < len(s.src) && s.src[j] == q[0]; n++ {
				j++
			}
			s.i = j
			return nil
		}
	case rest[0] == '"':
		end, err := s.basicString()
		if err != nil {
			return err
		}
		s.i = end
		return nil
	case rest[0] == '\'':
		end := strings.IndexAny(rest[1:], "'\n")
		if end < 0 || rest[1+end] != '\'' {
			return s.errorf("unterminated literal string")
		}
		s.i += end + 2
		return nil
	case rest[0] == '[':
		s.i++
		for {
			s.wsnl()
			if s.i < len(s.src) && s.src[s.i] == ']' {
				s.i++
				return nil
			}
			if err := s.value(); err != nil {
				return err
			}
			s.wsnl()
			if s.i < len(s.src) && s.src[s.i] == ',' {
				s.i++
				continue
			}
			if s.i < len(s.src) && s.src[s.i] == ']' {
				s.i++
				return nil
			}
			return s.errorf("expected , or ] in an array")
		}
	case rest[0] == '{':
		_, err := s.inlineTable()
		return err
	}
	start := s.i
	for s.i < len(s.src) && !strings.ContainsRune(" \t\r\n,]}#", rune(s.src[s.i])) {
		s.i++
	}
	// A date and a time may be separated by one space (1979-05-27 07:32:00Z).
	if tok := s.src[start:s.i]; len(tok) == 10 && tok[4] == '-' && tok[7] == '-' &&
		s.i+1 < len(s.src) && s.src[s.i] == ' ' && s.src[s.i+1] >= '0' && s.src[s.i+1] <= '9' {
		s.i++
		for s.i < len(s.src) && !strings.ContainsRune(" \t\r\n,]}#", rune(s.src[s.i])) {
			s.i++
		}
	}
	if s.i == start {
		return s.errorf("expected a value")
	}
	return nil
}

// escaped reports whether the quote at j is preceded by an odd number of backslashes.
func escaped(src string, j int) bool {
	n := 0
	for k := j - 1; k >= 0 && src[k] == '\\'; k-- {
		n++
	}
	return n%2 == 1
}

// entry is one key = value of an inline table, as written.
type entry struct {
	keys  []rawKey
	value string
}

// inlineTable skips the { … } at s.i and returns its entries.
func (s *scanner) inlineTable() ([]entry, error) {
	s.i++
	var out []entry
	for {
		s.wsnl()
		if s.i < len(s.src) && s.src[s.i] == '}' {
			s.i++
			return out, nil
		}
		keys, err := s.key()
		if err != nil {
			return nil, err
		}
		s.ws()
		if s.i >= len(s.src) || s.src[s.i] != '=' {
			return nil, s.errorf("expected = in an inline table")
		}
		s.i++
		s.ws()
		vs := s.i
		if err := s.value(); err != nil {
			return nil, err
		}
		out = append(out, entry{keys: keys, value: s.src[vs:s.i]})
		s.wsnl()
		if s.i < len(s.src) && s.src[s.i] == ',' {
			s.i++
			continue
		}
		if s.i < len(s.src) && s.src[s.i] == '}' {
			s.i++
			return out, nil
		}
		return nil, s.errorf("expected , or } in an inline table")
	}
}

// inlineEntries is the entries of an inline table's text, or false when v is not one.
func inlineEntries(v string) ([]entry, bool) {
	if !strings.HasPrefix(v, "{") {
		return nil, false
	}
	s := &scanner{src: v}
	es, err := s.inlineTable()
	if err != nil || s.i != len(v) {
		return nil, false
	}
	return es, true
}

func unquoteBasic(q string) (string, error) {
	// TOML basic strings use JSON-like escapes; \U is eight hex digits, which strconv also reads.
	return strconv.Unquote(strings.ReplaceAll(q, `\e`, `\x1b`))
}

// renderKey writes a key path, reusing how each segment was written where the name matches.
func renderKey(path []string, written []rawKey) string {
	parts := make([]string, len(path))
	for i, n := range path {
		parts[i] = quoteKey(n)
		for _, w := range written {
			if w.name == n {
				parts[i] = w.raw
				break
			}
		}
	}
	return strings.Join(parts, ".")
}

func quoteKey(n string) string {
	if n == "" {
		return `""`
	}
	for i := 0; i < len(n); i++ {
		if !isBare(n[i]) {
			return strconv.Quote(n)
		}
	}
	return n
}
