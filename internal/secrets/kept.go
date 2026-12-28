package secrets

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// What a process prints or reports reaches the disk a line at a time: a captured stream, a tool's
// report file, jkd's log. Line is the one place where such text is masked, whatever wrote it, so a
// secret is known in the forms those files give it: as it is, and as JSON and XML escape it.
//
// What is not known: a secret a program changed first (base64, a hash, a URL's escapes, a letter a
// line), one shorter than MinLength, and one in a file that is not text.

// Line is line, one of a text file, with every secret in it masked; line itself when it holds none.
// Of a line that is a JSON document only what stands inside strings is touched, so it stays one.
func (s *Set) Line(line []byte) []byte {
	h := s.now()
	if !h.mayHold(line) {
		return line
	}
	var spans [][2]int
	if t := bytes.TrimSpace(line); len(t) > 0 && (t[0] == '{' || t[0] == '[') && json.Valid(t) {
		eachString(line, func(from, to int) {
			text, at := unescapeJSON(line[from:to])
			for _, sp := range source(h.spans(text), at) {
				spans = append(spans, [2]int{from + sp[0], from + sp[1]})
			}
		})
	} else {
		spans = h.spans(string(line))
		for esc, unescape := range map[byte]func([]byte) (string, []int){'\\': unescapeJSON, '&': unescapeXML} {
			if bytes.IndexByte(line, esc) >= 0 {
				text, at := unescape(line)
				spans = append(spans, source(h.spans(text), at)...)
			}
		}
	}
	if len(spans) == 0 {
		return line
	}
	return []byte(replaced(string(line), spans))
}

// Writer is w, each write masked line by line before it reaches it: for a writer whose every write is
// whole lines (a log's).
func (s *Set) Writer(w io.Writer) io.Writer { return &maskingWriter{w: w, s: s} }

type maskingWriter struct {
	w io.Writer
	s *Set
}

func (m *maskingWriter) Write(p []byte) (int, error) {
	out := p
	if h := m.s.now(); h.mayHold(p) {
		out = nil
		for l := range bytes.Lines(p) {
			out = append(out, m.s.Line(l)...)
		}
	}
	if _, err := m.w.Write(out); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Masked is v with every secret in its strings masked: v itself when it holds none.
func Masked[T any](s *Set, v T) (T, error) {
	if s.Len() == 0 {
		return v, nil
	}
	raw, err := json.Marshal(v)
	if err != nil || !s.InJSON(raw) {
		return v, err
	}
	var out T
	err = json.Unmarshal(s.JSON(raw), &out)
	return out, err
}

// mayHold is a quick no for most lines: a secret stands in none of them as it is, nor has one that some
// format escapes a chance to stand there escaped.
func (h *held) mayHold(line []byte) bool {
	escapes := bytes.IndexByte(line, '\\') >= 0 || bytes.IndexByte(line, '&') >= 0
	for i := range h.values {
		if escapes && h.special[i] || bytes.Contains(line, h.raw[i]) {
			return true
		}
	}
	return false
}

// special reports whether a format may write v another way: it has more than letters, digits and the
// punctuation none escapes.
func special(v string) bool {
	return strings.ContainsFunc(v, func(r rune) bool {
		return r >= utf8.RuneSelf || r < ' ' || strings.ContainsRune("\"'\\/<>&=+`", r)
	})
}

// source are spans of an unescaped text as spans of what it was read from, at[i] being where the
// unit byte i came of starts there.
func source(spans [][2]int, at []int) [][2]int {
	out := make([][2]int, 0, len(spans))
	for _, sp := range spans {
		end := sp[1]
		for end < len(at)-1 && at[end] == at[sp[1]-1] {
			end++ // a character of several bytes is one unit
		}
		out = append(out, [2]int{at[sp[0]], at[end]})
	}
	return out
}

// eachString calls each with where every string of the valid JSON document doc starts and ends, its
// quotes left out.
func eachString(doc []byte, each func(from, to int)) {
	for i := 0; i < len(doc); i++ {
		if doc[i] != '"' {
			continue
		}
		from := i + 1
		for i = from; doc[i] != '"'; i++ {
			if doc[i] == '\\' {
				i++
			}
		}
		each(from, i)
	}
}

// plainText builds a text and, for each of its bytes, where the unit it came of starts.
type plainText struct {
	text []byte
	at   []int
}

func (u *plainText) add(at int, b ...byte) {
	for range b {
		u.at = append(u.at, at)
	}
	u.text = append(u.text, b...)
}

func (u *plainText) end(n int) (string, []int) { return string(u.text), append(u.at, n) }

func unescapeJSON(src []byte) (string, []int) {
	u := plainText{text: make([]byte, 0, len(src)), at: make([]int, 0, len(src)+1)}
	hex := func(i int) rune {
		if i+6 > len(src) || src[i] != '\\' || src[i+1] != 'u' {
			return -1
		}
		n, err := strconv.ParseUint(string(src[i+2:i+6]), 16, 16)
		if err != nil {
			return -1
		}
		return rune(n)
	}
	for i := 0; i < len(src); {
		if src[i] != '\\' || i+1 == len(src) {
			u.add(i, src[i])
			i++
			continue
		}
		if r := hex(i); r >= 0 {
			n := 6
			if utf16.IsSurrogate(r) {
				if both := utf16.DecodeRune(r, hex(i+6)); both != utf8.RuneError {
					r, n = both, 12
				}
			}
			u.add(i, utf8.AppendRune(nil, r)...)
			i += n
			continue
		}
		if j := strings.IndexByte(`"\/bfnrt`, src[i+1]); j >= 0 {
			u.add(i, "\"\\/\b\f\n\r\t"[j])
			i += 2
			continue
		}
		u.add(i, src[i])
		i++
	}
	return u.end(len(src))
}

func unescapeXML(src []byte) (string, []int) {
	u := plainText{text: make([]byte, 0, len(src)), at: make([]int, 0, len(src)+1)}
	for i := 0; i < len(src); {
		if src[i] == '&' {
			if n := bytes.IndexByte(src[i:min(len(src), i+12)], ';'); n > 0 {
				if r := entity(string(src[i+1 : i+n])); r > 0 {
					u.add(i, utf8.AppendRune(nil, r)...)
					i += n + 1
					continue
				}
			}
		}
		u.add(i, src[i])
		i++
	}
	return u.end(len(src))
}

// entity is the character an XML reference names, without its & and ;, or 0.
func entity(name string) rune {
	switch name {
	case "amp":
		return '&'
	case "lt":
		return '<'
	case "gt":
		return '>'
	case "quot":
		return '"'
	case "apos":
		return '\''
	}
	digits, base := "", 10
	if d, ok := strings.CutPrefix(name, "#x"); ok {
		digits, base = d, 16
	} else if d, ok := strings.CutPrefix(name, "#"); ok {
		digits = d
	}
	n, err := strconv.ParseUint(digits, base, 21)
	if err != nil {
		return 0
	}
	return rune(n)
}

// replaced is text with each of spans, in any order, as Mask; those that touch or overlap as one.
func replaced(text string, spans [][2]int) string {
	slices.SortFunc(spans, func(a, b [2]int) int { return a[0] - b[0] })
	var b strings.Builder
	at := 0
	for i := 0; i < len(spans); {
		start, end := spans[i][0], spans[i][1]
		for i++; i < len(spans) && spans[i][0] <= end; i++ {
			end = max(end, spans[i][1])
		}
		b.WriteString(text[at:start])
		b.WriteString(Mask)
		at = end
	}
	b.WriteString(text[at:])
	return b.String()
}
