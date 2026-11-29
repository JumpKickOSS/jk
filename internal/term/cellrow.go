package term

import (
	"strings"
	"unicode/utf8"
)

// cell is one glyph as the terminal holds it: a base code point plus any zero-width marks after
// it, the column it starts at, its width, pen and OSC 8 link ("" for none).
type cell struct {
	col       int
	glyph     string
	width     int
	pen       Pen
	link      string
	uncertain bool
}

// paintsLike reports whether a terminal showing o needs no write to show c.
func (c cell) paintsLike(o cell) bool {
	return c.col == o.col && c.width == o.width && c.glyph == o.glyph && c.pen == o.pen && c.link == o.link
}

// cellRow is one painted row: its cells left to right. SGR and OSC 8 in the source become cell
// state; every other escape and control character is dropped, as a clipped live row carries none
// that move the cursor.
type cellRow struct {
	source string
	cells  []cell
	// width is the columns the row covers: the end of its last cell.
	width int
	// clip is the width the row was clipped to; 0 when it was not.
	clip int
}

var emptyRow = &cellRow{}

// clipTo returns the row cut to the cells that end within cols columns.
func (r *cellRow) clipTo(cols int) *cellRow {
	if cols == r.clip {
		return r
	}
	end, n := 0, 0
	for _, c := range r.cells {
		if c.col+c.width > cols {
			break
		}
		end = c.col + c.width
		n++
	}
	return &cellRow{source: r.source, cells: r.cells[:n:n], width: end, clip: cols}
}

// same reports whether the terminal shows the same thing for both rows.
func (r *cellRow) same(o *cellRow) bool {
	if r.width != o.width || len(r.cells) != len(o.cells) {
		return false
	}
	for i := range r.cells {
		if r.cells[i] != o.cells[i] {
			return false
		}
	}
	return true
}

// changedSpans returns the column ranges [start, end) of r's cells that had does not already
// paint the same, adjacent cells merged, left to right.
func (r *cellRow) changedSpans(had *cellRow) [][2]int {
	at := make([]*cell, had.width)
	for i := range had.cells {
		at[had.cells[i].col] = &had.cells[i]
	}
	var spans [][2]int
	for _, c := range r.cells {
		if c.col < len(at) && at[c.col] != nil && at[c.col].paintsLike(c) {
			continue
		}
		end := c.col + c.width
		if n := len(spans); n > 0 && spans[n-1][1] == c.col {
			spans[n-1][1] = end
		} else {
			spans = append(spans, [2]int{c.col, end})
		}
	}
	return spans
}

// firstUncertain is the column of the first glyph of uncertain width, or maxInt if none.
func (r *cellRow) firstUncertain() int {
	for _, c := range r.cells {
		if c.uncertain {
			return c.col
		}
	}
	return maxInt
}

const maxInt = int(^uint(0) >> 1)

// startsAt reports whether a cell starts at col: the cursor there can write on.
func (r *cellRow) startsAt(col int) bool {
	for _, c := range r.cells {
		if c.col == col {
			return true
		}
		if c.col > col {
			return false
		}
	}
	return false
}

// cellStartAtOrBefore is the start of the cell covering col, or width past the last cell.
func (r *cellRow) cellStartAtOrBefore(col int) int {
	if col >= r.width {
		return r.width
	}
	start := 0
	for _, c := range r.cells {
		if c.col > col {
			break
		}
		start = c.col
	}
	return start
}

func parseCellRow(source string) *cellRow {
	var cells []cell
	pen := DefaultPen
	link := ""
	col := 0
	for i := 0; i < len(source); {
		if source[i] == 0x1b {
			end := SkipEscape(source, i)
			if i+1 < len(source) && source[i+1] == '[' && source[end-1] == 'm' {
				pen = pen.Apply(source[i+2 : end-1])
			} else if strings.HasPrefix(source[i+1:], "]8;") {
				link = linkOf(source, i, end)
			}
			i = end
			continue
		}
		r, size := utf8.DecodeRuneInString(source[i:])
		i += size
		w := Wcwidth(r)
		if w < 0 {
			continue
		}
		if w == 0 {
			if n := len(cells); n > 0 {
				cells[n-1].glyph += string(r)
				cells[n-1].uncertain = true
			}
			continue
		}
		cells = append(cells, cell{col: col, glyph: string(r), width: w, pen: pen, link: link, uncertain: uncertainWidth(r)})
		col += w
	}
	return &cellRow{source: source, cells: cells, width: col}
}

// uncertainWidth reports whether a terminal may give r another width than Wcwidth does: emoji and
// pictographs, and private-use glyphs (Nerd Font icons and powerline caps).
func uncertainWidth(r rune) bool {
	return (r >= 0x1F000 && r <= 0x1FAFF) || (r >= 0xE000 && r <= 0xF8FF) || r >= 0xF0000
}

// linkOf is the URI an OSC 8 sequence s[start:end] opens, or "" for the empty URI that closes one.
func linkOf(s string, start, end int) string {
	params := start + 4
	sep := strings.IndexByte(s[params:], ';')
	if sep < 0 || params+sep >= end {
		return ""
	}
	sep += params
	stop := end
	if s[end-1] == '\a' {
		stop = end - 1
	} else if end-2 >= start && s[end-2] == 0x1b && s[end-1] == '\\' {
		stop = end - 2
	}
	if stop <= sep+1 {
		return ""
	}
	return s[sep+1 : stop]
}
