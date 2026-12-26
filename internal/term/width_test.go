package term

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestWcwidthGoldenGlyphs(t *testing.T) {
	// The glyphs jk paints; truncation and the painter must never drift on them.
	tests := []struct {
		r    rune
		want int
	}{
		{'─', 1}, {'│', 1}, {'┌', 1}, {'╰', 1}, {'█', 1}, {'●', 1}, {'✓', 1}, {'…', 1},
		{0xE0B0, 1}, {0xE0B2, 1}, {0xE0B4, 1}, {0xE0B6, 1}, // powerline caps (private use)
		{0x2800, 1}, {0x2812, 1}, // braille
		{'a', 1}, {'é', 1},
		{'中', 2}, {'漢', 2}, {'한', 2}, {0xFF01, 2}, // CJK, Hangul, fullwidth
		{0x1F600, 2}, {0x1F680, 2}, // emoji
		{0xFE0F, 0}, {0xFE0E, 0}, {0x200D, 0}, {0x0301, 0}, {0x20DD, 0}, // VS16, VS15, ZWJ, combining, enclosing
		{0, 0}, {'\t', -1}, {'\n', -1}, {0x1b, -1}, {0x7F, -1}, {0x9B, -1},
		{0x303F, 1}, // the half-width ideographic space is the exception in the CJK block
	}
	for _, tt := range tests {
		if got := Wcwidth(tt.r); got != tt.want {
			t.Errorf("Wcwidth(%U) = %d, want %d", tt.r, got, tt.want)
		}
	}
}

func TestColumns(t *testing.T) {
	tests := []struct {
		s    string
		want int
	}{
		{"", 0},
		{"plain", 5},
		{"\x1b[31mred\x1b[0m", 3},
		{"😀\uFE0F", 2},
		{"cafe\u0301", 4},
		{"漢漢漢", 6},
		// ZWJ sequences are not shaped: the parts are summed.
		{"👨\u200d👩\u200d👧", 6},
		{"\x1b]8;;https://example.com/very/long/url\atext\x1b]8;;\a", 4},
		{"\x1b]8;;https://example.com\x1b\\text\x1b]8;;\x1b\\", 4},
		{"before \x1b]8;;https://example.com/clipped", 7}, // unterminated OSC consumes to the end
		{"a\tb", 2},
	}
	for _, tt := range tests {
		if got := Columns(tt.s); got != tt.want {
			t.Errorf("Columns(%q) = %d, want %d", tt.s, got, tt.want)
		}
	}
}

func TestStripANSI(t *testing.T) {
	tests := []struct{ in, want string }{
		{"\x1b]8;;https://example.com/path\ahi\x1b]8;;\a", "hi"},
		{"before \x1b]8;;https://example.com/clipped", "before "},
		{"\x1b[1;38;2;1;2;3mx\x1b[0m", "x"},
		{"no escapes", "no escapes"},
		{"\x1b(Bx", "Bx"}, // a two-byte escape is ESC and one byte
	}
	for _, tt := range tests {
		if got := StripANSI(tt.in); got != tt.want {
			t.Errorf("StripANSI(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestSkipEscape(t *testing.T) {
	tests := []struct {
		s    string
		want int
	}{
		{"\x1b[31mX", 5},
		{"\x1b]8;;\aX", 6},
		{"\x1b]8;;\x1b\\X", 7},
		{"\x1b]8;;clip", 9},
		{"\x1b(BX", 2},
		{"\x1b", 1},
	}
	for _, tt := range tests {
		if got := SkipEscape(tt.s, 0); got != tt.want {
			t.Errorf("SkipEscape(%q) = %d, want %d", tt.s, got, tt.want)
		}
	}
}

func TestRowColumnBudget(t *testing.T) {
	for cols, want := range map[int]int{80: 79, 2: 1, 1: 1, 0: 1} {
		if got := RowColumnBudget(cols); got != want {
			t.Errorf("RowColumnBudget(%d) = %d, want %d", cols, got, want)
		}
	}
}

const (
	linkOpen  = "\x1b]8;;https://example.com/very/long/url\a"
	linkClose = "\x1b]8;;\a"
)

func TestTruncate(t *testing.T) {
	green := Plain.Foreground(0, 179, 104).Render("abcdef")
	tests := []struct {
		name string
		in   string
		cols int
		want string
	}{
		{"fits verbatim", green, 6, green},
		{"plain fits", "plain", 10, "plain"},
		{"cut keeps escapes and resets", green, 3, SGR("38;2;0;179;104") + "ab…" + Reset},
		{"controls are dropped", "ab\tcd\re", 10, "abcde"},
		{"backspace is dropped", "a\bb", 2, "ab"},
		{"zero-width tail fits", "cafe\u0301", 4, "cafe\u0301"},
		{"emoji and vs16 at exact width", "☀\uFE0F", 1, "☀\uFE0F"},
		{"dropped control tail", "abc\t", 3, "abc"},
		{"a tail that costs columns keeps the reserve", "cafe\u0301s", 4, "caf…" + Reset},
		{"empty", "", 1, ""},
		{"one fitting char", "a", 1, "a"},
		{"one column too many", "ab", 1, "…" + Reset},
		{"zero columns", "abc", 0, ""},
		{"wide glyphs fit", "漢漢漢", 6, "漢漢漢"},
		{"wide glyphs cut", "漢漢漢", 4, "漢…" + Reset},
		{"wide glyphs cut at five", "漢漢漢", 5, "漢漢…" + Reset},
		{"a link that fits passes through", linkOpen + "label" + linkClose + " tail", 40, linkOpen + "label" + linkClose + " tail"},
		{"a cut inside a link closes it before the ellipsis", "go " + linkOpen + "clickable label text" + linkClose + " tail", 8,
			"go " + linkOpen + "clic" + linkClose + "…" + Reset},
		{"a closed link gets no second close", linkOpen + "ok" + linkClose + " a very long tail that overflows", 12,
			linkOpen + "ok" + linkClose + " a very l…" + Reset},
		{"cursor motion is dropped, sgr kept", "\x1b[1Aup\x1b[2K \x1b[31mred\x1b[0m", 40, "up \x1b[31mred\x1b[0m"},
		{"an unterminated osc is dropped", "ok \x1b]8;;https://x", 10, "ok "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Truncate(tt.in, tt.cols, "…")
			if got != tt.want {
				t.Errorf("Truncate(%q, %d) = %q, want %q", tt.in, tt.cols, got, tt.want)
			}
			if Columns(got) > max(tt.cols, 0) {
				t.Errorf("Truncate(%q, %d) is %d columns", tt.in, tt.cols, Columns(got))
			}
		})
	}
}

func TestTruncateOverflowByOneStillShowsTheEllipsis(t *testing.T) {
	for n := 2; n <= 40; n++ {
		cut := Truncate(strings.Repeat("x", n+1), n, "…")
		if StripANSI(cut) != strings.Repeat("x", n-1)+"…" || Columns(cut) != n {
			t.Fatalf("n=%d: %q", n, cut)
		}
	}
}

func TestTruncateNeverSplitsACharacter(t *testing.T) {
	s := strings.Repeat("😀", 6)
	for cols := 1; cols <= 12; cols++ {
		if cut := Truncate(s, cols, "…"); !utf8.ValidString(cut) {
			t.Errorf("cols %d: invalid UTF-8 %q", cols, cut)
		}
	}
}

func TestWrap(t *testing.T) {
	bold := SGR("1")
	tests := []struct {
		name string
		in   string
		cols int
		want []string
	}{
		{"fits", "hello world", 20, []string{"hello world"}},
		{"breaks at spaces", "the quick brown fox", 10, []string{"the quick", "brown fox"}},
		{"keeps the indent of the first line", "  indented text here", 10, []string{"  indented", "text here"}},
		{"a long word is cut at the width", "abcdefghij kl", 4, []string{"abcd", "efgh", "ij", "kl"}},
		{"wide glyphs count two", "漢漢漢 x", 4, []string{"漢漢", "漢 x"}},
		{"newlines are kept", "a\nb c", 10, []string{"a", "b c"}},
		{"empty", "", 10, []string{""}},
		{"sgr carries across a break", bold + "aaa bbb" + Reset, 4,
			[]string{bold + "aaa" + Reset, bold + "bbb" + Reset}},
		{"a link carries across a break", linkOpen + "aaa bbb" + linkClose, 4,
			[]string{linkOpen + "aaa" + linkClose, linkOpen + "bbb" + linkClose}},
		{"cursor motion is dropped", "a\x1b[2Ab", 10, []string{"ab"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Wrap(tt.in, tt.cols)
			if !slices.Equal(got, tt.want) {
				t.Errorf("Wrap(%q, %d) = %q, want %q", tt.in, tt.cols, got, tt.want)
			}
			for _, line := range got {
				if Columns(line) > tt.cols {
					t.Errorf("line %q is %d columns, more than %d", line, Columns(line), tt.cols)
				}
			}
		})
	}
}
