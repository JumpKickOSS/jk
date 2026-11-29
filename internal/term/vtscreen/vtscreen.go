// Package vtscreen is a small virtual terminal for tests: bytes written to a Screen move its
// cursor and paint its cells as a terminal would, so a test asserts on what a person would see
// rather than on escape sequences.
//
// It understands CR, LF (with or without ONLCR), the cursor moves CUU, CUD, CUF, CUB and CHA,
// EL and ED from the cursor, SGR, OSC 8 hyperlinks, the pending wrap at the right edge, wide
// glyphs, combining marks, and scrolling at the bottom. Private-mode CSI (cursor show/hide) and
// other OSC strings are accepted and ignored. Any other CSI is an error, so a test learns when
// output does something the screen cannot show. Writes may split a sequence or a UTF-8 character.
package vtscreen

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"jumpkick.build/jk/internal/term"
)

// Shown is what one column shows. The second column of a wide glyph has Cont set and no glyph.
type Shown struct {
	Glyph string
	Cont  bool
	Pen   term.Pen
	Link  string
}

// Blank is an empty cell in the default pen.
var Blank = Shown{Glyph: " "}

// Screen is the viewport. Row and Col are the cursor.
type Screen struct {
	Rows, Cols int
	Row, Col   int
	// Scrolled counts the lines scrolled off the top.
	Scrolled int
	// ONLCR makes LF also return the carriage, as a tty's output mode does. On by default.
	ONLCR bool

	cells       [][]Shown
	pendingWrap bool
	pen         term.Pen
	link        string
	partial     []byte // an escape sequence or UTF-8 character cut off by the end of a write
}

// New returns a blank screen rows by cols with the cursor at the top left.
func New(rows, cols int) *Screen {
	s := &Screen{Rows: rows, Cols: cols, ONLCR: true, cells: make([][]Shown, rows)}
	for r := range s.cells {
		s.cells[r] = blankRow(cols)
	}
	return s
}

func blankRow(cols int) []Shown {
	row := make([]Shown, cols)
	for i := range row {
		row[i] = Blank
	}
	return row
}

// WriteString writes s. It fails on a CSI sequence the screen does not implement; the bytes
// before it have been applied.
func (s *Screen) WriteString(text string) (int, error) {
	if len(s.partial) > 0 {
		text = string(s.partial) + text
		s.partial = nil
	}
	for i := 0; i < len(text); {
		c := text[i]
		if c == 0x1b {
			end, complete := sequenceEnd(text, i)
			if !complete {
				s.partial = []byte(text[i:])
				return len(text), nil
			}
			if err := s.escape(text[i:end]); err != nil {
				return i, err
			}
			i = end
			continue
		}
		switch c {
		case '\r':
			s.Col = 0
			s.pendingWrap = false
			i++
			continue
		case '\n':
			s.lineFeed()
			if s.ONLCR {
				s.Col = 0
			}
			i++
			continue
		}
		if !utf8.FullRuneInString(text[i:]) {
			s.partial = []byte(text[i:])
			return len(text), nil
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		i += size
		s.put(r)
	}
	return len(text), nil
}

// Write is WriteString for an io.Writer.
func (s *Screen) Write(p []byte) (int, error) {
	n, err := s.WriteString(string(p))
	return min(n, len(p)), err
}

// MustWrite writes text and panics on an unsupported sequence.
func (s *Screen) MustWrite(text string) {
	if _, err := s.WriteString(text); err != nil {
		panic(err)
	}
}

// Cells returns a copy of row r.
func (s *Screen) Cells(r int) []Shown { return append([]Shown(nil), s.cells[r]...) }

// Text is row r's glyphs with trailing blanks dropped.
func (s *Screen) Text(r int) string {
	var b strings.Builder
	for _, c := range s.cells[r] {
		b.WriteString(c.Glyph)
	}
	return strings.TrimRight(b.String(), " ")
}

// String is every row's text, one per line.
func (s *Screen) String() string {
	var b strings.Builder
	for r := range s.Rows {
		b.WriteString(s.Text(r))
		b.WriteByte('\n')
	}
	return b.String()
}

func (s *Screen) put(r rune) {
	w := term.Wcwidth(r)
	if w < 0 {
		return
	}
	if w == 0 {
		// A combining mark joins the glyph before the cursor (or under it, waiting to wrap).
		c := s.Col - 1
		if s.pendingWrap {
			c = s.Col
		}
		for c > 0 && s.cells[s.Row][c].Cont {
			c--
		}
		if c >= 0 {
			s.cells[s.Row][c].Glyph += string(r)
		}
		return
	}
	if s.pendingWrap || s.Col+w > s.Cols {
		s.lineFeed()
		s.Col = 0
	}
	s.clearWideAt(s.Col)
	if w == 2 {
		s.clearWideAt(s.Col + 1)
	}
	s.cells[s.Row][s.Col] = Shown{Glyph: string(r), Pen: s.pen, Link: s.link}
	if w == 2 && s.Col+1 < s.Cols {
		s.cells[s.Row][s.Col+1] = Shown{Cont: true, Pen: s.pen, Link: s.link}
	}
	s.Col += w
	if s.Col >= s.Cols {
		s.Col = s.Cols - 1
		s.pendingWrap = true
	}
}

// clearWideAt blanks the other half of a wide glyph when either half is overwritten, as xterm does.
func (s *Screen) clearWideAt(c int) {
	if c >= s.Cols {
		return
	}
	if s.cells[s.Row][c].Cont && c > 0 {
		s.cells[s.Row][c-1] = Blank
	}
	if c+1 < s.Cols && s.cells[s.Row][c+1].Cont {
		s.cells[s.Row][c+1] = Blank
	}
}

func (s *Screen) lineFeed() {
	s.pendingWrap = false
	if s.Row == s.Rows-1 {
		copy(s.cells, s.cells[1:])
		s.cells[s.Rows-1] = blankRow(s.Cols)
		s.Scrolled++
		return
	}
	s.Row++
}

// sequenceEnd is the end of the escape sequence at text[i], and whether it is all there.
func sequenceEnd(text string, i int) (int, bool) {
	if i+1 >= len(text) {
		return len(text), false
	}
	switch text[i+1] {
	case '[':
		for j := i + 2; j < len(text); j++ {
			if c := text[j]; c >= '@' && c <= '~' {
				return j + 1, true
			}
		}
		return len(text), false
	case ']':
		for j := i + 2; j < len(text); j++ {
			switch text[j] {
			case '\a':
				return j + 1, true
			case 0x1b:
				if j+1 >= len(text) {
					return len(text), false
				}
				if text[j+1] == '\\' {
					return j + 2, true
				}
				return j, true // a new sequence ends an unterminated one
			}
		}
		return len(text), false
	}
	return i + 2, true
}

func (s *Screen) escape(seq string) error {
	switch seq[1] {
	case ']':
		if strings.HasPrefix(seq, "\x1b]8;") {
			body := strings.TrimSuffix(strings.TrimSuffix(seq[4:], "\a"), "\x1b\\")
			if sep := strings.IndexByte(body, ';'); sep >= 0 {
				s.link = body[sep+1:]
			}
		}
		return nil
	case '[':
	default:
		return nil // two-byte escapes (charset selection and the like) change nothing shown
	}
	params, cmd := seq[2:len(seq)-1], seq[len(seq)-1]
	if cmd == 'm' {
		s.pen = s.pen.Apply(params)
		return nil
	}
	if strings.HasPrefix(params, "?") {
		return nil
	}
	n := -1
	if params != "" {
		v, err := strconv.Atoi(params)
		if err != nil {
			return fmt.Errorf("vtscreen: unsupported CSI %q", seq[1:])
		}
		n = v
	}
	count := max(1, n)
	if cmd >= 'A' && cmd <= 'G' {
		s.pendingWrap = false // a cursor move cancels the wait to wrap; an erase does not
	}
	switch cmd {
	case 'A':
		s.Row = max(0, s.Row-count)
	case 'B':
		s.Row = min(s.Rows-1, s.Row+count)
	case 'C':
		s.Col = min(s.Cols-1, s.Col+count)
	case 'D':
		s.Col = max(0, s.Col-count)
	case 'G':
		s.Col = min(s.Cols-1, count-1)
	case 'K':
		if n > 0 {
			return fmt.Errorf("vtscreen: EL %d unsupported", n)
		}
		s.eraseFrom(s.Row, s.Col)
	case 'J':
		if n > 0 {
			return fmt.Errorf("vtscreen: ED %d unsupported", n)
		}
		s.eraseFrom(s.Row, s.Col)
		for r := s.Row + 1; r < s.Rows; r++ {
			s.eraseFrom(r, 0)
		}
	default:
		return fmt.Errorf("vtscreen: unsupported CSI %q", seq[1:])
	}
	return nil
}

// eraseFrom blanks row r from column c, in the current background, as EL and ED do.
func (s *Screen) eraseFrom(r, c int) {
	blank := Shown{Glyph: " ", Pen: term.Pen{Bg: s.pen.Bg}}
	if c > 0 && s.cells[r][c].Cont {
		s.cells[r][c-1] = blank
	}
	for x := c; x < s.Cols; x++ {
		s.cells[r][x] = blank
	}
}
