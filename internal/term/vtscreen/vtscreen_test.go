package vtscreen

import (
	"strings"
	"testing"

	"jumpkick.build/jk/internal/term"
)

func TestScreen(t *testing.T) {
	tests := []struct {
		name     string
		rows     int
		cols     int
		onlcr    bool
		write    []string // written in separate calls
		text     []string // expected row texts
		row, col int
	}{
		{"plain text", 3, 10, true, []string{"hello"}, []string{"hello", "", ""}, 0, 5},
		{"crlf", 3, 10, true, []string{"a\r\nb"}, []string{"a", "b", ""}, 1, 1},
		{"lf without onlcr keeps the column", 3, 10, false, []string{"ab\ncd"}, []string{"ab", "  cd", ""}, 1, 4},
		{"pending wrap at the edge", 3, 4, true, []string{"abcd"}, []string{"abcd", "", ""}, 0, 3},
		{"the next glyph wraps", 3, 4, true, []string{"abcde"}, []string{"abcd", "e", ""}, 1, 1},
		{"cr cancels the pending wrap", 3, 4, true, []string{"abcd\rX"}, []string{"Xbcd", "", ""}, 0, 1},
		{"scrolls at the bottom", 2, 10, true, []string{"1\r\n2\r\n3"}, []string{"2", "3"}, 1, 1},
		{"cursor moves", 3, 10, true, []string{"abc\x1b[2D\x1b[1CX\x1b[GY"}, []string{"YbX", "", ""}, 0, 1},
		{"erase to end of line", 2, 10, true, []string{"abcdef\x1b[3D\x1b[K"}, []string{"abc", ""}, 0, 3},
		{"erase display from the cursor", 3, 10, true, []string{"aaa\r\nbbb\r\nccc\x1b[2A\r\x1b[1C\x1b[0J"}, []string{"a", "", ""}, 0, 1},
		{"up and down", 3, 10, true, []string{"x\r\n\r\n\x1b[2Ay\x1b[By"}, []string{"y", " y", ""}, 1, 2},
		{"wide glyphs take two columns", 2, 10, true, []string{"中a"}, []string{"中a", ""}, 0, 3},
		{"overwriting half a wide glyph blanks the other half", 2, 10, true, []string{"中\rx"}, []string{"x", ""}, 0, 1},
		{"combining marks join their glyph", 2, 10, true, []string{"e\u0301x"}, []string{"e\u0301x", ""}, 0, 2},
		{"a sequence split across writes", 2, 10, true, []string{"a\x1b[", "31mb\x1b", "[0mc"}, []string{"abc", ""}, 0, 3},
		{"utf-8 split across writes", 2, 10, true, []string{"a\xe4\xb8", "\xadb"}, []string{"a中b", ""}, 0, 4},
		{"cursor show and hide are ignored", 2, 10, true, []string{term.HideCursor + "a" + term.ShowCursor}, []string{"a", ""}, 0, 1},
		{"other OSC is ignored", 2, 10, true, []string{term.TaskbarProgress(3) + term.WindowTitle("t") + "a"}, []string{"a", ""}, 0, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := New(tt.rows, tt.cols)
			s.ONLCR = tt.onlcr
			for _, w := range tt.write {
				if _, err := s.WriteString(w); err != nil {
					t.Fatal(err)
				}
			}
			for r, want := range tt.text {
				if got := s.Text(r); got != want {
					t.Errorf("row %d = %q, want %q", r, got, want)
				}
			}
			if s.Row != tt.row || s.Col != tt.col {
				t.Errorf("cursor %d,%d, want %d,%d", s.Row, s.Col, tt.row, tt.col)
			}
		})
	}
}

func TestUnsupportedSequencesAreErrors(t *testing.T) {
	for _, seq := range []string{"\x1b[2;3H", "\x1b[2K", "\x1b[1J", "\x1b[5S"} {
		if _, err := New(2, 10).WriteString("a" + seq); err == nil {
			t.Errorf("%q accepted", seq)
		}
	}
}

func TestCellsKeepPenAndLink(t *testing.T) {
	s := New(1, 20)
	s.MustWrite(term.Plain.Bold().Foreground(1, 2, 3).Render("B") + term.Hyperlink("https://x", "L") + "p")
	cells := s.Cells(0)
	if cells[0].Pen != (term.Pen{Attrs: 1, Fg: "38;2;1;2;3"}) || cells[0].Link != "" {
		t.Errorf("cell 0 = %+v", cells[0])
	}
	if cells[1].Link != "https://x" || cells[1].Pen != term.DefaultPen {
		t.Errorf("cell 1 = %+v", cells[1])
	}
	if cells[2].Link != "" {
		t.Errorf("the link did not close: %+v", cells[2])
	}
}

func TestEraseTakesTheBackground(t *testing.T) {
	s := New(1, 6)
	s.MustWrite("abc" + term.SGR("48;2;1;1;1") + "\r" + term.EraseLineToEnd)
	for _, c := range s.Cells(0) {
		if c.Pen.Bg != "48;2;1;1;1" || c.Glyph != " " {
			t.Fatalf("erased cell %+v", c)
		}
	}
}

func TestString(t *testing.T) {
	s := New(2, 5)
	s.MustWrite("ab\r\ncd")
	if got := s.String(); got != "ab\ncd\n" {
		t.Errorf("String() = %q", got)
	}
	if !strings.Contains(s.String(), "cd") {
		t.Fail()
	}
}
