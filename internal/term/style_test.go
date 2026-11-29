package term

import (
	"strings"
	"testing"
)

func TestSGRBodyIsAttributeLeading(t *testing.T) {
	tests := []struct {
		name  string
		style Style
		want  string
	}{
		{"bold then fg", Plain.Bold().Foreground(0, 188, 212), "1;38;2;0;188;212"},
		{"dim crossed out", Plain.Dim().CrossedOut(), "2;9"},
		{"italic alone", Plain.Italic(), "3"},
		{"every attribute in order", Plain.CrossedOut().Underline().Italic().Faint().Bold(), "1;2;3;4;9"},
		{"fg then bg", Plain.Background(1, 2, 3).Foreground(4, 5, 6), "38;2;4;5;6;48;2;1;2;3"},
		{"empty", Plain, ""},
	}
	for _, tt := range tests {
		if got := tt.style.SGRBody(); got != tt.want {
			t.Errorf("%s: SGRBody() = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestMergeOrsFlagsAndPrefersOverColour(t *testing.T) {
	m := Plain.Bold().Foreground(1, 2, 3).Merge(Plain.Italic().Foreground(9, 9, 9))
	if !m.IsBold() || !m.IsItalic() || !strings.Contains(m.SGRBody(), "38;2;9;9;9") {
		t.Errorf("merge = %v", m)
	}
	keep := Plain.Foreground(1, 2, 3).Merge(Plain.Underline())
	if fg, ok := keep.Fg(); !ok || fg != (RGB{1, 2, 3}) {
		t.Errorf("merge with no colour lost the base colour: %v", keep)
	}
}

func TestRenderNeverRewritesGlyphs(t *testing.T) {
	box := "┌─┐"
	if got := Plain.Render(box); got != box {
		t.Errorf("empty style changed text: %q", got)
	}
	if got := Plain.Bold().Render(box); got != SGR("1")+box+Reset {
		t.Errorf("Render = %q", got)
	}
}

func TestStyledStampsEveryCell(t *testing.T) {
	s := StyledOf("A", Plain.Bold().Foreground(1, 2, 3)).Append("B", Plain.Bold().Foreground(4, 5, 6))
	ansi := s.ANSI()
	first, second := strings.Index(ansi, "1;38;2;1;2;3"), strings.Index(ansi, "1;38;2;4;5;6")
	if first < 0 || second <= first {
		t.Errorf("ANSI() = %q", ansi)
	}
	if s.PlainText() != "AB" || s.Columns() != 2 {
		t.Errorf("PlainText %q Columns %d", s.PlainText(), s.Columns())
	}
	base := StyledOf("x", Plain)
	_ = base.Append("y", Plain)
	if base.PlainText() != "x" {
		t.Errorf("Append changed its receiver: %q", base.PlainText())
	}
}

func TestRenderRuns(t *testing.T) {
	a := Plain.Underline().Foreground(1, 2, 3)
	b := Plain.Underline().Foreground(4, 5, 6)
	bold := Plain.Bold().Foreground(1, 2, 3)
	plainFg := Plain.Foreground(1, 2, 3)
	tests := []struct {
		name   string
		glyphs string
		styles []Style
		want   string
	}{
		{"one open per style and one reset", "xxyy", []Style{a, a, b, b},
			SGR("4;38;2;1;2;3") + "xx" + SGR("4;38;2;4;5;6") + "yy" + Reset},
		{"reset before a style that drops an attribute", "ab", []Style{bold, plainFg},
			SGR("1;38;2;1;2;3") + "a" + Reset + SGR("38;2;1;2;3") + "b" + Reset},
		{"reset into the empty style", "ab", []Style{bold, Plain}, SGR("1;38;2;1;2;3") + "a" + Reset + "b"},
	}
	for _, tt := range tests {
		if got := RenderRuns([]rune(tt.glyphs), tt.styles); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestColourDepthDowngrade(t *testing.T) {
	s := Plain.Bold().Foreground(255, 0, 0).Background(0, 0, 0)
	tests := []struct {
		depth ColorDepth
		want  string
	}{
		{DepthTrue, "1;38;2;255;0;0;48;2;0;0;0"},
		{Depth256, "1;38;5;196;48;5;16"},
		{Depth16, "1;91;40"},
		{DepthNone, "1"},
	}
	for _, tt := range tests {
		if got := s.SGRBodyAt(tt.depth); got != tt.want {
			t.Errorf("%v: %q, want %q", tt.depth, got, tt.want)
		}
	}
	if got := Plain.Foreground(1, 2, 3).RenderAt("x", DepthNone); got != "x" {
		t.Errorf("colour only at DepthNone = %q, want the bare text", got)
	}
}

func TestNearest256(t *testing.T) {
	tests := []struct {
		c    RGB
		want int
	}{
		{RGB{0, 0, 0}, 16},
		{RGB{255, 255, 255}, 231},
		{RGB{0x3D, 0x9B, 0xFF}, 69}, // jk's primary blue; 155 ties 135 and 175, the first wins
		{RGB{128, 128, 128}, 244},
		{RGB{0, 135, 175}, 31},
	}
	for _, tt := range tests {
		if got := Nearest256(tt.c); got != tt.want {
			t.Errorf("Nearest256(%v) = %d, want %d", tt.c, got, tt.want)
		}
	}
}

func TestDetectColorDepth(t *testing.T) {
	tests := []struct {
		env     map[string]string
		windows bool
		want    ColorDepth
	}{
		{map[string]string{"TERM": "dumb", "COLORTERM": "truecolor"}, false, DepthNone},
		{map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor"}, false, DepthTrue},
		{map[string]string{"TERM": "xterm-256color", "COLORTERM": "24bit"}, false, DepthTrue},
		{map[string]string{"TERM": "xterm-direct"}, false, DepthTrue},
		{map[string]string{"TERM": "xterm-256color"}, false, Depth256},
		{map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "Apple_Terminal"}, false, Depth256},
		{map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "iTerm.app"}, false, DepthTrue},
		{map[string]string{"TERM": "xterm-kitty", "KITTY_WINDOW_ID": "1"}, false, DepthTrue},
		{map[string]string{"TERM": "linux"}, false, Depth16},
		{map[string]string{"TERM": "xterm"}, false, Depth256},
		{map[string]string{}, false, DepthNone},
		{map[string]string{}, true, DepthTrue},
		{map[string]string{"WT_SESSION": "x"}, true, DepthTrue},
	}
	for _, tt := range tests {
		if got := DetectColorDepth(func(k string) string { return tt.env[k] }, tt.windows); got != tt.want {
			t.Errorf("DetectColorDepth(%v, windows=%v) = %v, want %v", tt.env, tt.windows, got, tt.want)
		}
	}
}

func TestPenApply(t *testing.T) {
	tests := []struct {
		from   Pen
		params string
		want   Pen
	}{
		{DefaultPen, "", DefaultPen},
		{DefaultPen, "1;38;2;1;2;3", Pen{Attrs: 1, Fg: "38;2;1;2;3"}},
		{DefaultPen, "38:5:200", Pen{Fg: "38;5;200"}},
		{Pen{Attrs: 3, Fg: "31"}, "22", Pen{Fg: "31"}},
		{Pen{Attrs: 1, Fg: "31", Bg: "44"}, "0", DefaultPen},
		{Pen{Fg: "31", Bg: "44"}, "39;49", DefaultPen},
		{DefaultPen, "4;7;9", Pen{Attrs: 1<<3 | 1<<5 | 1<<7}},
		{DefaultPen, "97;101", Pen{Fg: "97", Bg: "101"}},
		{DefaultPen, "38;2;1", DefaultPen}, // malformed extended colour stops the parse
	}
	for _, tt := range tests {
		if got := tt.from.Apply(tt.params); got != tt.want {
			t.Errorf("%+v.Apply(%q) = %+v, want %+v", tt.from, tt.params, got, tt.want)
		}
	}
}

func TestPenToIsTheShorterOfDeltaAndReset(t *testing.T) {
	tests := []struct {
		from, to Pen
		want     string
	}{
		{DefaultPen, DefaultPen, ""},
		{Pen{Attrs: 1}, DefaultPen, CSI + "m"},
		{DefaultPen, Pen{Attrs: 1}, CSI + "1m"},
		{Pen{Attrs: 3}, Pen{Attrs: 2}, CSI + "0;2m"},                                      // "22;2" is as long; the reset wins ties
		{Pen{Attrs: 3, Fg: "38;2;1;2;3"}, Pen{Attrs: 2, Fg: "38;2;1;2;3"}, CSI + "22;2m"}, // 22 clears both; dim set again
		{Pen{Fg: "38;2;1;2;3"}, Pen{Fg: "38;2;4;5;6"}, CSI + "38;2;4;5;6m"},
		{Pen{Attrs: 1, Fg: "31", Bg: "44"}, Pen{Fg: "32"}, CSI + "0;32m"},
	}
	for _, tt := range tests {
		got := tt.from.To(tt.to)
		if got != tt.want {
			t.Errorf("%+v.To(%+v) = %q, want %q", tt.from, tt.to, got, tt.want)
		}
		if got != "" && tt.from.Apply(got[2:len(got)-1]) != tt.to {
			t.Errorf("%+v.To(%+v) = %q does not reach the target", tt.from, tt.to, got)
		}
	}
}
