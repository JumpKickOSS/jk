package secrets

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// How a secret is found in text, however it was written there.
//
// A text is not decoded and searched: which escapes made it, and in what order, is not known, and a
// secret may itself read as one (`a\nb`, `a%20b`). Instead the secret's characters are matched one after
// the other, each in any of its spellings (spellings): as it is, as JSON, XML, a URL, Java, Go, JavaScript
// or a shell escapes it, a space as Go names a subtest with it, and each of those escaped again, maxNested deep. A match is made of whole
// spellings, so what is left of a document around one still reads.
//
// Looking for that at every character would cost too much. No format escapes a letter or a digit, so the
// longest run of them in a secret (its anchor) stands in the text wherever the secret does, and only
// around an anchor is anything matched.

// Cut is the mark at a place where jk shortened or split a text before its secrets were masked: a secret
// that the cut goes through is one of which only a part is there, and beside a Cut a part is masked too.
// Whatever must bound a text it cannot mask yet marks the place with it (Shorten; the Java pack's Cuts,
// which carries the same mark: a test in packs/java holds it to this one).
const Cut = "...[cut]"

// Shorten is text, or when it is longer than n bytes its first n or so and a Cut.
func Shorten(text string, n int) string {
	if len(text) <= n {
		return text
	}
	for n = WholeEscape(text, n); n > 0 && !utf8.RuneStart(text[n]); {
		n--
	}
	return text[:n] + Cut
}

// ShortenHead is Shorten keeping the end of text.
func ShortenHead(text string, n int) string {
	if len(text) <= n {
		return text
	}
	from := WholeEscape(text, len(text)-n)
	for from < len(text) && !utf8.RuneStart(text[from]) {
		from++
	}
	return Cut + text[from:]
}

// maxNested is how many times over a character may be escaped: JSON in JSON in a report is three.
const maxNested = 4

// longestSpelling bounds the spelling of one character.
const longestSpelling = 32

// value is one secret, and what finds it.
type value struct {
	text   string
	anchor []byte // its longest run of ASCII letters and digits; empty when it has none
	at     int    // where the anchor starts in text
}

func newValue(text string) value {
	v := value{text: text}
	for i := 0; i < len(text); i++ {
		from := i
		for i < len(text) && plain(text[i]) {
			i++
		}
		if i-from > len(v.anchor) {
			v.anchor, v.at = []byte(text[from:i]), from
		}
	}
	return v
}

func plain(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// starts reports whether text, whose next byte is c, may start with a spelling of secret's next
// character.
func starts(c byte, secret string) bool {
	return c == secret[0] || startsEscape(c) || c == '_' && space(secret) > 0
}

// space is how many bytes of secret, at its start, are a white space character: Go's test runner writes
// one as `_` in a subtest's name.
func space(secret string) int {
	if r, n := utf8.DecodeRuneInString(secret); unicode.IsSpace(r) {
		return n
	}
	return 0
}

// startsEscape reports whether a spelling of more than the character itself may start with c.
func startsEscape(c byte) bool {
	switch c {
	case '\\', '&', '%', '+', '"', '\'', ']':
		return true
	}
	return false
}

// mayHold is a quick no for most text.
func (h *held) mayHold(text []byte) bool {
	for i := range h.values {
		if v := &h.values[i]; len(v.anchor) == 0 || bytes.Contains(text, v.anchor) {
			return true
		}
	}
	return len(h.values) > 0 && bytes.Contains(text, []byte(Cut))
}

// spans are where text holds a secret, or beside a Cut a part of one, in no order; they may overlap.
func (h *held) spans(text string) [][2]int {
	var spans [][2]int
	r := read(text)
	for i := range h.values {
		spans = h.values[i].spans(r, spans)
	}
	for from := 0; ; {
		i := strings.Index(text[from:], Cut)
		if i < 0 {
			return spans
		}
		at := from + i
		from = at + len(Cut)
		if start := h.partBefore(text[:at]); start < at {
			spans = append(spans, [2]int{start, at})
		}
		if end := h.partAfter(r, from); end > from {
			spans = append(spans, [2]int{from, end})
		}
	}
}

// spans adds where a text holds v.
func (v *value) spans(r *reading, spans [][2]int) [][2]int {
	text := r.string
	try := func(from, to int) {
		for at := from; at < to; at++ {
			if !starts(text[at], v.text) {
				continue
			}
			if end := r.match(at, v.text); end > at {
				spans = append(spans, [2]int{at, end})
			}
		}
	}
	if len(v.anchor) == 0 {
		try(0, len(text))
		return spans
	}
	tried := 0
	for from := 0; ; {
		i := strings.Index(text[from:], string(v.anchor))
		if i < 0 {
			return spans
		}
		hit := from + i
		try(max(tried, hit-v.at*longestSpelling), hit+1)
		tried = hit + 1
		from = hit + 1
	}
}

// partBefore is where the longest beginning of a secret that text ends with starts; len(text) for none.
// A spelling the end goes through belongs to it.
func (h *held) partBefore(text string) int {
	first, r := len(text), read(text)
	for i := range h.values {
		v := h.values[i].text
		for at := max(0, len(text)-len(v)*longestSpelling); at < first; at++ {
			if starts(text[at], v) && r.endsWithin(at, v) {
				first = at
			}
		}
	}
	return first
}

// partAfter is where the longest end of a secret that text goes on with at from ends; from for none.
func (h *held) partAfter(r *reading, from int) int {
	text, last := r.string, from
	if from == len(text) {
		return last
	}
	for i := range h.values {
		v := h.values[i].text
		for k := 1; k < len(v); k++ {
			if starts(text[from], v[k:]) {
				last = max(last, r.match(from, v[k:]))
			}
		}
	}
	return last
}

// CutBefore is where to cut text, at bound at most, so that no secret in it, or that may go on after it,
// is cut through; bound itself when the secret starts text.
func (s *Set) CutBefore(text []byte, bound int) int {
	h := s.now()
	if len(h.values) == 0 {
		return bound
	}
	all := string(text)
	spans := h.spans(all)
	if at := h.partBefore(all); at < len(all) {
		spans = append(spans, [2]int{at, len(all) + 1})
	}
	cut := WholeEscape(text, bound)
	for moved := true; moved; {
		moved = false
		for _, sp := range spans {
			if sp[0] < cut && cut < sp[1] {
				cut, moved = sp[0], true
			}
		}
	}
	if cut == 0 {
		return bound
	}
	return cut
}

// WholeEscape is at, or before it where the escape starts that a cut at at would go through.
func WholeEscape[T string | []byte](text T, at int) int {
	for i := at - 1; i >= 0 && i >= at-12; i-- {
		if c := text[i]; c == '\\' || c == '%' || c == '&' {
			at = i
		} else if !plain(c) && c != '#' {
			break
		}
	}
	return at
}

// state is how far a match has come: so many bytes of the secret, up to a place in the text.
type state struct{ done, at int }

// match is where secret, spelled at at in text, ends: the farthest end, -1 when it is not there.
func (r *reading) match(at int, secret string) int {
	end := -1
	r.walk(at, secret, func(s state) bool {
		if s.done == len(secret) {
			end = max(end, s.at)
		}
		return false
	})
	return end
}

// endsWithin reports whether the text ends within secret, spelled at at.
func (r *reading) endsWithin(at int, secret string) bool {
	return r.walk(at, secret, func(s state) bool {
		rest := r.string[s.at:]
		return s.done > 0 && (rest == "" || s.done < len(secret) && len(rest) < 12 && strings.IndexByte(`\&%`, rest[0]) >= 0 && unfinished(rest))
	})
}

// unfinished reports whether escape, which starts as one, has only what may stand within it.
func unfinished(escape string) bool {
	return !strings.ContainsFunc(escape, func(r rune) bool {
		return r >= utf8.RuneSelf || !plain(byte(r)) && !strings.ContainsRune(`\&%#`, r)
	})
}

// walk calls reached with every state of a match of secret at at, until it says to stop.
func (r *reading) walk(at int, secret string, reached func(state) bool) bool {
	text := r.string
	todo := []state{{0, at}}
	var seen map[state]bool
	for len(todo) > 0 {
		s := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if reached(s) {
			return true
		}
		if s.done == len(secret) || s.at >= len(text) {
			continue
		}
		if !startsEscape(text[s.at]) {
			if text[s.at] == secret[s.done] {
				todo = append(todo, state{s.done + 1, s.at + 1})
			} else if n := space(secret[s.done:]); n > 0 && text[s.at] == '_' {
				todo = append(todo, state{s.done + n, s.at + 1})
			}
			continue
		}
		for _, sp := range r.spellings(s.at, maxNested) {
			if !strings.HasPrefix(secret[s.done:], sp.char) {
				continue
			}
			next := state{s.done + len(sp.char), sp.end}
			if seen[next] {
				continue
			}
			if seen == nil {
				seen = map[state]bool{}
			}
			seen[next] = true
			todo = append(todo, next)
		}
	}
	return false
}

// reading is a text being searched, and what its characters were found to spell: a long run of
// backslashes is asked about over and over.
type reading struct {
	string
	spelled map[[2]int][]spelling // by place and nesting
}

func read(text string) *reading { return &reading{string: text} }

// spelling is a character (one of several bytes, or a byte) as a text spells it, up to end.
type spelling struct {
	char string
	end  int
}

// spellings are what text may spell at at, escaped at most nested times: one escape is made of
// characters that may each be spelled themselves.
func (r *reading) spellings(at, nested int) []spelling {
	text := r.string
	if at >= len(text) {
		return nil
	}
	if nested == 0 || !startsEscape(text[at]) {
		return []spelling{{text[at : at+1], at + 1}}
	}
	if known, ok := r.spelled[[2]int{at, nested}]; ok {
		return known
	}
	inner := r.spellings(at, nested-1)
	out := slices.Clone(inner)
	add := func(char string, end int) {
		if s := (spelling{char, end}); !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	for _, first := range inner {
		switch first.char {
		case `\`:
			for _, second := range r.spellings(first.end, nested-1) {
				// Whatever escaped a backslash escaped the one beside it the same way. (Without this a
				// long run of them has more readings than there is time for.)
				if second.char == `\` && text[at:first.end] != text[first.end:second.end] {
					continue
				}
				r.backslash(second, nested, add)
			}
		case "&":
			r.reference(first.end, nested, add)
		case "%":
			if n, ok := number(text, first.end, 2, 16); ok {
				add(string([]byte{byte(n)}), first.end+2)
			}
		case "+":
			add(" ", first.end)
		case `"`, "'":
			r.follow(first.end, first.char, nested, func(end int) { add(first.char, end) }) // CSV, SQL and YAML double a quote
			if first.char == "'" {
				r.follow(first.end, `\''`, nested, func(end int) { add("'", end) }) // a shell's 'it'\''s'
			}
		case "]":
			// A ]]> inside CDATA ends one section and starts the next: ]]]]><![CDATA[>.
			r.follow(first.end, "]]><![CDATA[", nested, func(end int) { add("]", end) })
		}
	}
	if r.spelled == nil {
		r.spelled = map[[2]int][]spelling{}
	}
	r.spelled[[2]int{at, nested}] = out
	return out
}

// follow calls each with where rest ends that text goes on with at at, its characters escaped fewer than
// nested times.
func (r *reading) follow(at int, rest string, nested int, each func(end int)) {
	if rest == "" {
		each(at)
		return
	}
	for _, s := range r.spellings(at, nested-1) {
		if s.char == rest[:1] {
			r.follow(s.end, rest[1:], nested, each)
		}
	}
}

// backslash adds what a backslash and second, the character after it, spell.
func (r *reading) backslash(second spelling, nested int, add func(string, int)) {
	text, c, end := r.string, second.char, second.end
	if len(c) != 1 {
		return
	}
	// A code may be a character's or, in a language whose strings are bytes, a byte's.
	code := func(n uint64, end int) {
		add(string(rune(n)), end)
		if n < 256 {
			add(string([]byte{byte(n)}), end)
		}
	}
	if i := strings.Index("n\nr\rt\tb\bf\fa\av\ve\x1bs ", c); i >= 0 && i%2 == 0 {
		add("\n\r\t\b\f\a\v\x1b "[i/2:i/2+1], end)
	}
	switch b := c[0]; {
	case b == 'x':
		if n, ok := number(text, end, 2, 16); ok {
			code(n, end+2)
		}
	case b == 'U':
		if n, ok := number(text, end, 8, 16); ok {
			add(string(rune(n)), end+8)
		}
	case b == 'u':
		if strings.HasPrefix(text[end:], "{") {
			if i := strings.IndexByte(text[end:min(len(text), end+9)], '}'); i > 1 {
				if n, ok := number(text, end+1, i-1, 16); ok {
					add(string(rune(n)), end+i+1)
				}
			}
			return
		}
		n, ok := number(text, end, 4, 16)
		if !ok {
			return
		}
		if !utf16.IsSurrogate(rune(n)) {
			add(string(rune(n)), end+4)
			return
		}
		for _, bs := range r.spellings(end+4, nested-1) {
			if bs.char != `\` || !strings.HasPrefix(text[bs.end:], "u") {
				continue
			}
			if low, ok := number(text, bs.end+1, 4, 16); ok {
				if both := utf16.DecodeRune(rune(n), rune(low)); both != utf8.RuneError {
					add(string(both), bs.end+5)
				}
			}
		}
	case b >= '0' && b <= '7':
		for digits := 1; digits <= 3; digits++ {
			if n, ok := number(text, end-1, digits, 8); ok && n < 256 {
				code(n, end-1+digits)
			}
		}
	case !plain(b) && b < utf8.RuneSelf:
		add(c, end)
	}
}

// reference adds what an XML reference spells, its & before at.
func (r *reading) reference(at, nested int, add func(string, int)) {
	text := r.string
	named := func(prefix string, from int) {
		end := from
		for end < len(text) && end < from+10 && plain(text[end]) {
			end++
		}
		if char := entity(prefix + text[from:end]); char > 0 {
			r.follow(end, ";", nested, func(end int) { add(string(char), end) })
		}
	}
	named("", at)
	r.follow(at, "#", nested, func(end int) { named("#", end) })
}

// number reads n digits of base at at.
func number(text string, at, n, base int) (uint64, bool) {
	if at+n > len(text) {
		return 0, false
	}
	v, err := strconv.ParseUint(text[at:at+n], base, 32)
	return v, err == nil
}
