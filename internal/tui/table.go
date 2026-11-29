package tui

import (
	"strings"

	"jumpkick.build/jk/internal/term"
)

// Align is a table column's alignment.
type Align uint8

// The alignments.
const (
	AlignLeft Align = iota
	AlignRight
)

// Column is one table column.
type Column struct {
	Name  string
	Align Align
}

// Table is a box-drawn table whose title line is a menu wedge (the earlier client's Table, without
// appended sections): "≡ Title ─────╮", the column headers in italic, the rows between rails,
// "╰──┴──╯". Plain mode draws it in ASCII ("+", "-", "|") under a title line of its own,
// "jk: = Title >": a fill of dashes after the wedge would read as part of the border below it.
type Table struct {
	Title   string
	Warning bool
	Columns []Column
	Rows    [][]string
}

// NewTable is a table with left-aligned columns named names.
func NewTable(title string, names ...string) *Table {
	t := &Table{Title: title}
	for _, n := range names {
		t.Columns = append(t.Columns, Column{Name: n})
	}
	return t
}

// Row appends a row; missing cells are blank.
func (tb *Table) Row(cells ...string) *Table {
	tb.Rows = append(tb.Rows, cells)
	return tb
}

// Lines renders the table in theme t.
func (tb *Table) Lines(t Theme) []string {
	cols := tb.Columns
	if len(cols) == 0 {
		cols = []Column{{}}
	}
	cell := func(s string) string {
		if !t.ANSI {
			return PlainASCII(term.StripANSI(s))
		}
		return s
	}
	widths := make([]int, len(cols))
	for i, c := range cols {
		widths[i] = term.Columns(cell(c.Name))
	}
	for _, r := range tb.Rows {
		for i := range cols {
			if i < len(r) {
				widths[i] = max(widths[i], term.Columns(cell(r[i])))
			}
		}
	}
	inner := innerWidth(widths)
	if d := term.Columns(tb.Title) + 7 - (inner + 2); t.ANSI && d > 0 {
		widths[len(widths)-1] += d
		inner += d
	}
	w := Wedge{Icon: IconMenu, Title: tb.Title, Variant: Work}
	if tb.Warning {
		w.Icon, w.Variant = IconBang, Warning
	}
	var out []string
	if t.ANSI {
		out = append(out, w.TitleBar(t, inner+2))
	} else {
		out = append(out, PlainWedge(w.Icon.glyph(t), tb.Title, ""))
	}
	out = append(out, divider(t, "├", "┬", "┤", widths))
	bar := "|"
	if t.ANSI {
		bar = t.Paint("│", t.darkGray())
	}
	head := bar
	for i, c := range cols {
		name := cell(c.Name)
		if t.ANSI && name != "" {
			name = term.Plain.Italic().Render(name)
		}
		head += " " + pad(name, widths[i], c.Align) + " " + bar
	}
	out = append(out, head)
	if len(tb.Rows) > 0 {
		out = append(out, divider(t, "├", "┼", "┤", widths))
	}
	for _, r := range tb.Rows {
		line := bar
		for i, c := range cols {
			s := ""
			if i < len(r) {
				s = cell(r[i])
			}
			line += " " + pad(s, widths[i], c.Align) + " " + bar
		}
		out = append(out, line)
	}
	return append(out, divider(t, "╰", "┴", "╯", widths))
}

func innerWidth(w []int) int {
	n := 0
	for _, x := range w {
		n += x + 2
	}
	return n + max(0, len(w)-1)
}

func divider(t Theme, left, junction, right string, widths []int) string {
	h := "─"
	if !t.ANSI {
		left, junction, right, h = "+", "+", "+", "-"
	}
	var b strings.Builder
	b.WriteString(left)
	for i, w := range widths {
		b.WriteString(strings.Repeat(h, w+2))
		if i == len(widths)-1 {
			b.WriteString(right)
		} else {
			b.WriteString(junction)
		}
	}
	if !t.ANSI {
		return b.String()
	}
	return t.Paint(b.String(), t.darkGray())
}

func pad(s string, width int, a Align) string {
	extra := max(0, width-term.Columns(s))
	if a == AlignRight {
		return strings.Repeat(" ", extra) + s
	}
	return s + strings.Repeat(" ", extra)
}
