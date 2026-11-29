package term

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Wcwidth is the columns a code point takes: -1 for a control character, 0 for NUL, combining
// marks, zero-width joiner and variation selectors, 2 for East Asian wide and emoji, else 1.
// Sequences are not shaped: a ZWJ emoji sequence costs the sum of its parts.
func Wcwidth(r rune) int {
	switch {
	case r == 0:
		return 0
	case r < 32 || (r >= 0x7F && r < 0xA0):
		return -1
	case r == 0x200D || r == 0xFE0F || r == 0xFE0E:
		return 0
	case unicode.In(r, unicode.Mn, unicode.Me, unicode.Mc):
		return 0
	case isWide(r):
		return 2
	}
	return 1
}

func isWide(r rune) bool {
	return (r >= 0x1100 && r <= 0x115F) ||
		r == 0x2329 || r == 0x232A ||
		(r >= 0x2E80 && r <= 0xA4CF && r != 0x303F) ||
		(r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE10 && r <= 0xFE19) ||
		(r >= 0xFE30 && r <= 0xFE6F) ||
		(r >= 0xFF00 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6) ||
		(r >= 0x1F300 && r <= 0x1FAFF) ||
		(r >= 0x20000 && r <= 0x3FFFD)
}

// SkipEscape returns the byte index just past the escape sequence starting with ESC at s[i]: a
// CSI sequence through its final byte, an OSC string through BEL or ST (an unterminated one runs
// to the end), or ESC and one more byte.
func SkipEscape(s string, i int) int {
	if i+1 >= len(s) {
		return len(s)
	}
	switch s[i+1] {
	case '[':
		j := i + 2
		for j < len(s) {
			c := s[j]
			j++
			if c >= '@' && c <= '~' {
				break
			}
		}
		return j
	case ']':
		for j := i + 2; j < len(s); j++ {
			switch s[j] {
			case '\a':
				return j + 1
			case '\x1b':
				if j+1 < len(s) && s[j+1] == '\\' {
					return j + 2
				}
				return j
			}
		}
		return len(s)
	}
	return i + 2
}

// StripANSI removes CSI and OSC sequences (and two-byte escapes).
func StripANSI(s string) string {
	if strings.IndexByte(s, 0x1b) < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			i = SkipEscape(s, i)
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// Columns is the visible width of s: escapes stripped, then the sum of Wcwidth (controls count 0).
func Columns(s string) int {
	cols := 0
	for _, r := range StripANSI(s) {
		if w := Wcwidth(r); w > 0 {
			cols += w
		}
	}
	return cols
}

// RowColumnBudget is the columns safe to paint on one row of a terminal cols wide: the last column
// is left free so a full-width write does not trip auto-wrap.
func RowColumnBudget(cols int) int {
	if cols <= 1 {
		return max(1, cols)
	}
	return cols - 1
}

// Truncate cuts s to at most maxCols visible columns, never wrapping. When it cuts, it ends with
// ellipsis (which must be one column wide) and a reset, closing an open OSC 8 link before the
// ellipsis. SGR and complete OSC sequences are copied through; cursor-moving CSI, unterminated OSC
// and control characters are dropped, since any of them would move the real cursor away from the
// columns a live region counted. A zero-width tail costs nothing, so it never forces the cut.
func Truncate(s string, maxCols int, ellipsis string) string {
	if maxCols <= 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	visible := 0
	truncated := false
	linkOpen := false
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			j := SkipEscape(s, i)
			unterminatedOSC := i+1 < len(s) && s[i+1] == ']' &&
				!(j-1 > i && (s[j-1] == '\a' || (j-2 > i && s[j-2] == 0x1b && s[j-1] == '\\')))
			motionCSI := i+1 < len(s) && s[i+1] == '[' && j > i+1 && s[j-1] != 'm'
			if !unterminatedOSC && !motionCSI {
				b.WriteString(s[i:j])
				if state := osc8LinkState(s, i, j); state != 0 {
					linkOpen = state > 0
				}
			}
			i = j
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		w := Wcwidth(r)
		if w < 0 {
			i += size
			continue
		}
		need := 0
		if hasVisibleFrom(s, i+size) {
			need = 1
		}
		if visible+w+need > maxCols {
			truncated = true
			break
		}
		b.WriteString(s[i : i+size])
		visible += w
		i += size
	}
	if truncated {
		if linkOpen {
			b.WriteString(OSC + "8;;" + BEL)
		}
		b.WriteString(ellipsis)
		b.WriteString(Reset)
	}
	return b.String()
}

// osc8LinkState classifies the complete escape s[i:j]: 1 when it opens an OSC 8 link (non-empty
// URI), -1 when it closes one, 0 for anything else.
func osc8LinkState(s string, i, j int) int {
	if j-i < 5 || s[i+1] != ']' || s[i+2] != '8' || s[i+3] != ';' {
		return 0
	}
	end := j
	if s[end-1] == '\a' {
		end--
	} else if end-2 >= i && s[end-2] == 0x1b && s[end-1] == '\\' {
		end -= 2
	}
	semi := strings.IndexByte(s[i+4:], ';')
	if semi < 0 || i+4+semi >= end {
		return 0
	}
	if i+4+semi+1 < end {
		return 1
	}
	return -1
}

// hasVisibleFrom reports whether s[from:] still costs at least one column.
func hasVisibleFrom(s string, from int) bool {
	for i := from; i < len(s); {
		if s[i] == 0x1b {
			i = SkipEscape(s, i)
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if Wcwidth(r) > 0 {
			return true
		}
		i += size
	}
	return false
}

// Wrap breaks s into lines of at most cols visible columns, at spaces where it can and inside a
// word only when the word alone is wider than cols. SGR state and an open OSC 8 link carry across
// a break: each line ends with what closes them and the next starts with what reopens them, so
// every line can be printed on its own. Line breaks in s are kept; other control characters and
// cursor-moving CSI are dropped. Spaces at a break are dropped.
func Wrap(s string, cols int) []string {
	if cols <= 0 {
		cols = 1
	}
	var lines []string
	for _, para := range strings.Split(s, "\n") {
		lines = append(lines, wrapLine(para, cols)...)
	}
	return lines
}

type wrapToken struct {
	text  string // escapes and glyphs, verbatim
	cols  int
	space bool
}

func wrapLine(s string, cols int) []string {
	// Tokenise into words and single spaces; escapes stick to the token they precede.
	var toks []wrapToken
	var cur wrapToken
	flush := func() {
		if cur.text != "" {
			toks = append(toks, cur)
		}
		cur = wrapToken{}
	}
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			j := SkipEscape(s, i)
			motionCSI := i+1 < len(s) && s[i+1] == '[' && j > i+1 && s[j-1] != 'm'
			if !motionCSI {
				cur.text += s[i:j]
			}
			i = j
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		w := Wcwidth(r)
		if w < 0 {
			continue
		}
		if r == ' ' {
			flush()
			toks = append(toks, wrapToken{text: " ", cols: 1, space: true})
			continue
		}
		cur.text += string(r)
		cur.cols += w
	}
	flush()

	var lines []string
	var line strings.Builder
	width := 0
	st := wrapState{}
	pending := 0 // spaces seen since the last word
	emit := func() {
		line.WriteString(st.closing())
		lines = append(lines, line.String())
		line.Reset()
		width = 0
		line.WriteString(st.opening())
	}
	for _, t := range toks {
		if t.space {
			pending++
			continue
		}
		if width > 0 && width+pending+t.cols > cols {
			emit()
			pending = 0
		}
		// Spaces between words, and the paragraph's own indent; never the spaces at a break.
		if pending > 0 && (width > 0 || len(lines) == 0) {
			n := min(pending, cols-width)
			line.WriteString(strings.Repeat(" ", n))
			width += n
		}
		pending = 0
		if width+t.cols <= cols {
			line.WriteString(t.text)
			width += t.cols
			st.scan(t.text)
			continue
		}
		// A word wider than the line: cut it at column boundaries.
		for i := 0; i < len(t.text); {
			if t.text[i] == 0x1b {
				j := SkipEscape(t.text, i)
				line.WriteString(t.text[i:j])
				st.scan(t.text[i:j])
				i = j
				continue
			}
			r, size := utf8.DecodeRuneInString(t.text[i:])
			w := max(Wcwidth(r), 0)
			if width > 0 && width+w > cols {
				emit()
			}
			line.WriteString(t.text[i : i+size])
			width += w
			i += size
		}
	}
	line.WriteString(st.closing())
	return append(lines, line.String())
}

// wrapState tracks the SGR pen and OSC 8 link a wrapped line leaves open.
type wrapState struct {
	pen  Pen
	link string // the opening sequence of the open link, empty when none
}

func (w *wrapState) scan(s string) {
	for i := 0; i < len(s); {
		if s[i] != 0x1b {
			i++
			continue
		}
		j := SkipEscape(s, i)
		switch {
		case i+1 < len(s) && s[i+1] == '[' && s[j-1] == 'm':
			w.pen = w.pen.Apply(s[i+2 : j-1])
		case osc8LinkState(s, i, j) > 0:
			w.link = s[i:j]
		case osc8LinkState(s, i, j) < 0:
			w.link = ""
		}
		i = j
	}
}

func (w *wrapState) closing() string {
	out := ""
	if w.link != "" {
		out += OSC + "8;;" + BEL
	}
	if w.pen != DefaultPen {
		out += Reset
	}
	return out
}

func (w *wrapState) opening() string {
	out := ""
	if w.pen != DefaultPen {
		out += SGR(w.pen.Body())
	}
	return out + w.link
}
