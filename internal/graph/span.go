package graph

import (
	"fmt"
	"sort"
	"unicode/utf8"
)

// Positions.
//
// A line is 1-based. A column is 1-based and counts UTF-8 bytes from the start
// of the line, as go/token, gcc and tree-sitter (0-based) count it. Line 0 means
// the position is unknown; column 0 with a known line means only the line is
// known.
//
// Why bytes: the daemon holds source as []byte, so a byte column slices the line
// with no scan, and an edit at a span is a byte splice. Every parser the daemon
// links (go/parser, tree-sitter) reports bytes, and LSP 3.17 can negotiate
// utf-8. A pack whose compiler counts UTF-16 units (javac, Roslyn, the
// TypeScript compiler) converts once, while it still holds the line, with
// [ByteColumnFromUTF16]; a client that needs UTF-16 (an LSP editor) converts on
// the way out with [UTF16Column]. Code points ([RuneColumn]) are offered for
// display only.

// Pos is a line and a byte column, both 1-based.
type Pos struct {
	Line int
	Col  int
}

// Known reports whether the position names a line.
func (p Pos) Known() bool { return p.Line > 0 }

// Less orders positions by line then column.
func (p Pos) Less(q Pos) bool {
	if p.Line != q.Line {
		return p.Line < q.Line
	}
	return p.Col < q.Col
}

func (p Pos) String() string {
	if p.Col == 0 {
		return fmt.Sprintf("%d", p.Line)
	}
	return fmt.Sprintf("%d:%d", p.Line, p.Col)
}

// Span is a half-open range [Start, End). The zero Span is unknown; a span with
// Start.Col == 0 knows only its line.
type Span struct {
	Start Pos
	End   Pos
}

// LineSpan is a span that knows only its line.
func LineSpan(line int) Span { return Span{Start: Pos{Line: line}, End: Pos{Line: line}} }

// SpanOn is a span on one line from byte column start to end (exclusive).
func SpanOn(line, start, end int) Span {
	return Span{Start: Pos{line, start}, End: Pos{line, end}}
}

// Known reports whether the span names at least a line.
func (s Span) Known() bool { return s.Start.Known() }

// Line is the start line, 0 when unknown.
func (s Span) Line() int { return s.Start.Line }

// Contains reports whether p falls within s.
func (s Span) Contains(p Pos) bool {
	return !p.Less(s.Start) && p.Less(s.End)
}

// Less orders spans by start, then end.
func (s Span) Less(t Span) bool {
	if s.Start != t.Start {
		return s.Start.Less(t.Start)
	}
	return s.End.Less(t.End)
}

func (s Span) String() string {
	switch {
	case !s.Known():
		return ""
	case s.Start.Col == 0:
		return fmt.Sprintf("%d", s.Start.Line)
	case s.Start.Line == s.End.Line:
		return fmt.Sprintf("%d:%d-%d", s.Start.Line, s.Start.Col, s.End.Col)
	}
	return fmt.Sprintf("%d:%d-%d:%d", s.Start.Line, s.Start.Col, s.End.Line, s.End.Col)
}

// Validate reports a span whose end precedes its start, or whose columns are
// negative.
func (s Span) Validate() error {
	if s.Start.Line < 0 || s.Start.Col < 0 || s.End.Line < 0 || s.End.Col < 0 {
		return fmt.Errorf("span %v: negative field", s)
	}
	if s.Known() && s.End.Less(s.Start) {
		return fmt.Errorf("span %v: end before start", s)
	}
	return nil
}

// LineIndex maps byte offsets in one text to positions and back.
type LineIndex struct {
	starts []int // byte offset of each line's first byte
	size   int
}

// NewLineIndex indexes text. A line ends at "\n"; a "\r" before it belongs to
// the line's text, so "\r\n" files count as editors count them.
func NewLineIndex(text []byte) *LineIndex {
	starts := make([]int, 1, 64)
	for i, c := range text {
		if c == '\n' {
			starts = append(starts, i+1)
		}
	}
	return &LineIndex{starts: starts, size: len(text)}
}

// Lines is the number of lines (a final line with no newline counts).
func (x *LineIndex) Lines() int { return len(x.starts) }

// Pos is the position of byte offset off (clamped to the text).
func (x *LineIndex) Pos(off int) Pos {
	off = max(0, min(off, x.size))
	i := sort.Search(len(x.starts), func(i int) bool { return x.starts[i] > off }) - 1
	return Pos{Line: i + 1, Col: off - x.starts[i] + 1}
}

// Span is the span of byte offsets [start, end).
func (x *LineIndex) Span(start, end int) Span {
	return Span{Start: x.Pos(start), End: x.Pos(end)}
}

// Offset is the byte offset of p, and false when p is outside the text.
func (x *LineIndex) Offset(p Pos) (int, bool) {
	if p.Line < 1 || p.Line > len(x.starts) || p.Col < 1 {
		return 0, false
	}
	off := x.starts[p.Line-1] + p.Col - 1
	end := x.size
	if p.Line < len(x.starts) {
		end = x.starts[p.Line] // the newline itself is addressable
	}
	if off > end {
		return 0, false
	}
	return off, true
}

// LineStart is the byte offset where line (1-based) starts.
func (x *LineIndex) LineStart(line int) int {
	if line < 1 || line > len(x.starts) {
		return -1
	}
	return x.starts[line-1]
}

// UTF16Column is the 1-based UTF-16 column of 1-based byte column col in line
// (the line's bytes, without its newline). A column inside a multi-byte
// character counts as that character's start.
func UTF16Column(line []byte, col int) int {
	n := 0
	for i := 0; i < len(line) && i < col-1; {
		r, w := utf8.DecodeRune(line[i:])
		if i+w > col-1 {
			break
		}
		n += utf16Len(r)
		i += w
	}
	return n + 1
}

// ByteColumnFromUTF16 is the 1-based byte column of 1-based UTF-16 column col
// in line. A column past the end lands just past the line.
func ByteColumnFromUTF16(line []byte, col int) int {
	units := 0
	i := 0
	for i < len(line) && units < col-1 {
		r, w := utf8.DecodeRune(line[i:])
		units += utf16Len(r)
		i += w
	}
	return i + 1
}

// RuneColumn is the 1-based code-point column of 1-based byte column col.
func RuneColumn(line []byte, col int) int {
	end := min(max(col-1, 0), len(line))
	return utf8.RuneCount(line[:end]) + 1
}

// ByteColumnFromRune is the 1-based byte column of 1-based code-point column col.
func ByteColumnFromRune(line []byte, col int) int {
	i := 0
	for n := 1; n < col && i < len(line); n++ {
		_, w := utf8.DecodeRune(line[i:])
		i += w
	}
	return i + 1
}

func utf16Len(r rune) int {
	if r >= 0x10000 && r <= utf8.MaxRune {
		return 2
	}
	return 1
}
