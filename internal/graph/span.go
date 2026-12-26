package graph

import (
	"fmt"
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
// TypeScript compiler) converts once, while it still holds the line; a client
// that needs UTF-16 (an LSP editor) converts on the way out.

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
