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

// What a process prints or reports is masked where jk takes it in, before anything shortens, quotes,
// splits or stores it: a line as it is read off the process (internal/proc), an event as a worker says it,
// a report file when its run ends (internal/pack). Every form a secret may have there is known
// (find.go).
//
// What is not known: a secret a program changed first (base64, a hash, a letter a line) or shortened
// itself, one shorter than MinLength, and one in a file that is not text.

// Line is line, one of a text file, with every secret in it masked; line itself when it holds none.
// Of a line that is a JSON document only what stands inside strings is touched, so it stays one.
func (s *Set) Line(line []byte) []byte { return s.now().masked(line, true) }

// masked is text, masked: a JSON document string by string, and its keys only when keys says so; anything
// else as one text.
func (h *held) masked(text []byte, keys bool) []byte {
	if !h.mayHold(text) {
		return text
	}
	var spans [][2]int
	if t := bytes.TrimSpace(text); len(t) > 0 && (t[0] == '{' || t[0] == '[' || t[0] == '"') && json.Valid(t) {
		eachString(text, func(from, to int, key bool) {
			if key && !keys {
				return
			}
			raw := text[from:to]
			if bytes.IndexByte(raw, '\\') < 0 {
				for _, sp := range h.spans(string(raw)) {
					spans = append(spans, [2]int{from + sp[0], from + sp[1]})
				}
				return
			}
			plain, at := unescapeJSON(raw)
			for _, sp := range source(h.spans(plain), at) {
				spans = append(spans, [2]int{from + sp[0], from + sp[1]})
			}
		})
	} else {
		spans = h.spans(string(text))
	}
	if len(spans) == 0 {
		return text
	}
	return []byte(replaced(string(text), spans))
}

// Writer is w, each write masked line by line before it reaches it, the logins in its URLs too: for a
// writer whose every write is whole lines (a log's).
func (s *Set) Writer(w io.Writer) io.Writer { return &maskingWriter{w: w, s: s} }

type maskingWriter struct {
	w io.Writer
	s *Set
}

func (m *maskingWriter) Write(p []byte) (int, error) {
	out := p
	if m.s.now().mayHold(p) {
		out = nil
		for l := range bytes.Lines(p) {
			out = append(out, m.s.Line(l)...)
		}
	}
	if bytes.Contains(out, []byte("://")) {
		out = []byte(WithoutLogins(string(out)))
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
	if err != nil {
		return v, err
	}
	masked := s.JSON(raw)
	if bytes.Equal(masked, raw) {
		return v, nil
	}
	var out T
	err = json.Unmarshal(masked, &out)
	return out, err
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
// quotes left out, and whether it is an object's key.
func eachString(doc []byte, each func(from, to int, key bool)) {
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
		next := i + 1
		for next < len(doc) && (doc[next] == ' ' || doc[next] == '\t' || doc[next] == '\n' || doc[next] == '\r') {
			next++
		}
		each(from, i, next < len(doc) && doc[next] == ':')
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
