package graph

import (
	"encoding/json"
	"testing"
)

func TestLineIndex(t *testing.T) {
	text := []byte("ab\r\nçd\n\nlast")
	x := NewLineIndex(text)
	if x.Lines() != 4 {
		t.Fatalf("Lines() = %d", x.Lines())
	}
	tests := []struct {
		off int
		pos Pos
	}{
		{0, Pos{1, 1}},
		{2, Pos{1, 3}}, // the \r
		{3, Pos{1, 4}}, // the \n
		{4, Pos{2, 1}},
		{6, Pos{2, 3}}, // after the two bytes of ç
		{8, Pos{3, 1}},
		{9, Pos{4, 1}},
		{13, Pos{4, 5}}, // end of text
		{99, Pos{4, 5}},
	}
	for _, tt := range tests {
		if got := x.Pos(tt.off); got != tt.pos {
			t.Errorf("Pos(%d) = %v, want %v", tt.off, got, tt.pos)
		}
		if tt.off <= len(text) {
			if off, ok := x.Offset(tt.pos); !ok || off != tt.off {
				t.Errorf("Offset(%v) = %d, %v; want %d", tt.pos, off, ok, tt.off)
			}
		}
	}
	for _, p := range []Pos{{0, 1}, {5, 1}, {1, 0}, {2, 9}} {
		if _, ok := x.Offset(p); ok {
			t.Errorf("Offset(%v) accepted", p)
		}
	}
	if got := x.Span(4, 6); got != SpanOn(2, 1, 3) {
		t.Errorf("Span = %v", got)
	}
	if x.LineStart(2) != 4 || x.LineStart(0) != -1 {
		t.Errorf("LineStart")
	}
}

func TestColumnConversions(t *testing.T) {
	line := []byte("aé😀b") // a:1 byte, é:2 bytes/1 unit, 😀:4 bytes/2 units, b
	tests := []struct {
		byteCol, utf16Col, runeCol int
	}{
		{1, 1, 1}, // a
		{2, 2, 2}, // é
		{4, 3, 3}, // 😀
		{8, 5, 4}, // b
		{9, 6, 5}, // end
	}
	for _, tt := range tests {
		if got := UTF16Column(line, tt.byteCol); got != tt.utf16Col {
			t.Errorf("UTF16Column(%d) = %d, want %d", tt.byteCol, got, tt.utf16Col)
		}
		if got := ByteColumnFromUTF16(line, tt.utf16Col); got != tt.byteCol {
			t.Errorf("ByteColumnFromUTF16(%d) = %d, want %d", tt.utf16Col, got, tt.byteCol)
		}
		if got := RuneColumn(line, tt.byteCol); got != tt.runeCol {
			t.Errorf("RuneColumn(%d) = %d, want %d", tt.byteCol, got, tt.runeCol)
		}
		if got := ByteColumnFromRune(line, tt.runeCol); got != tt.byteCol {
			t.Errorf("ByteColumnFromRune(%d) = %d, want %d", tt.runeCol, got, tt.byteCol)
		}
	}
	if got := UTF16Column(line, 5); got != 3 {
		t.Errorf("a column inside 😀 counts as its start: %d", got)
	}
	if got := ByteColumnFromUTF16(line, 99); got != len(line)+1 {
		t.Errorf("past the end: %d", got)
	}
}

func TestSpanJSON(t *testing.T) {
	tests := []struct {
		span Span
		json string
	}{
		{LineSpan(7), "[7]"},
		{SpanOn(3, 5, 9), "[3,5,9]"},
		{Span{Pos{3, 5}, Pos{4, 2}}, "[3,5,4,2]"},
		{Span{Pos{3, 0}, Pos{9, 0}}, "[3,0,9,0]"},
	}
	for _, tt := range tests {
		b, err := json.Marshal(tt.span)
		if err != nil || string(b) != tt.json {
			t.Errorf("Marshal(%v) = %s, %v; want %s", tt.span, b, err, tt.json)
		}
		var back Span
		if err := json.Unmarshal(b, &back); err != nil || back != tt.span {
			t.Errorf("Unmarshal(%s) = %v, %v", b, back, err)
		}
	}
	for _, bad := range []string{"[]", "[1,2]", "[1,2,3,4,5]", "[3,5,2,1]", "[-1]", `"x"`} {
		var s Span
		if err := json.Unmarshal([]byte(bad), &s); err == nil {
			t.Errorf("Unmarshal(%s) accepted: %v", bad, s)
		}
	}
}

func TestSpanOrderAndContains(t *testing.T) {
	s := Span{Pos{2, 3}, Pos{4, 1}}
	for p, want := range map[Pos]bool{{2, 3}: true, {3, 99}: true, {4, 1}: false, {2, 2}: false} {
		if s.Contains(p) != want {
			t.Errorf("Contains(%v) != %v", p, want)
		}
	}
	if !SpanOn(1, 1, 2).Less(SpanOn(1, 1, 3)) || SpanOn(2, 1, 2).Less(SpanOn(1, 9, 9)) {
		t.Error("Less")
	}
	if got := s.String(); got != "2:3-4:1" {
		t.Errorf("String() = %q", got)
	}
	if (Span{}).Known() {
		t.Error("zero span known")
	}
}
