package tui

import (
	"math"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/term"
)

// BarSegments is the plan bar's width in cells (the earlier client's ProgressBar.SEGMENTS).
const BarSegments = 40

// fraction is num/den clamped to [0,1]; 0 when den <= 0.
func fraction(num, den int64) float64 {
	if den <= 0 {
		return 0
	}
	return max(0, min(1, float64(num)/float64(den)))
}

// Percent is num/den as a whole percentage, rounded half up.
func Percent(num, den int64) int {
	return int(math.Floor(fraction(num, den)*100 + 0.5))
}

// barCells is how many whole cells are full, the eighths of the frontier cell, and the cells
// touched at all.
func barCells(num, den int64, width int) (full, eighths, fill int) {
	exact := fraction(num, den) * float64(width)
	full = int(math.Floor(exact))
	eighths = int(math.Floor((exact-float64(full))*8 + 0.5))
	if eighths == 8 {
		full++
		eighths = 0
	}
	if full >= width {
		full, eighths = width, 0
	}
	fill = full
	if eighths > 0 {
		fill++
	}
	return full, eighths, fill
}

// barStyles are the gradient's colours over width cells.
func (t Theme) barStyles(g gradient, width int) []term.Style {
	out := make([]term.Style, width)
	for i := range out {
		tt := 0.0
		if width > 1 {
			tt = float64(i) / float64(width-1)
		}
		out[i] = t.fg(g.at(tt))
	}
	return out
}

// Bar renders the plan bar: width cells, then a space and the percentage. Under ANSI the fill
// is full blocks with an eighth-block frontier, painted with the gradient's bright end leading
// so the frontier is always the brightest cell, every cell underlined so the empty track reads
// as a line; plain mode is '#' for every touched cell and '-' for the rest.
func (t Theme) Bar(num, den int64, width int, held bool) string {
	if width <= 0 {
		width = BarSegments
	}
	var b strings.Builder
	full, eighths, fill := barCells(num, den, width)
	if !t.ANSI {
		for i := range width {
			if i < fill {
				b.WriteByte(barFullPlain)
			} else {
				b.WriteByte(barEmptyPlain)
			}
		}
	} else {
		g := progressGradient
		if held {
			g = heldGradient
		}
		colors := t.barStyles(g, width)
		brightest := colors[width-1].Underline()
		glyphs := make([]rune, width)
		styles := make([]term.Style, width)
		for i := range width {
			switch {
			case i < full:
				glyphs[i], styles[i] = fullBlock, colors[width-fill+i].Underline()
			case i == full && eighths > 0:
				glyphs[i], styles[i] = rune(0x2590-eighths), colors[width-fill+i].Underline()
			default:
				glyphs[i], styles[i] = ' ', brightest
			}
		}
		b.WriteString(term.RenderRuns(glyphs, styles))
	}
	b.WriteByte(' ')
	b.WriteString(t.Paint(strconv.Itoa(Percent(num, den))+"%", t.brightWhite()))
	return b.String()
}

// barLead is the colour of the bar's first cell, which the header wedge's cap blends into.
func barLead(num, den int64, width int, held bool) term.RGB {
	g := progressGradient
	if held {
		g = heldGradient
	}
	_, _, fill := barCells(num, den, width)
	idx := width - 1
	if fill > 0 {
		idx = width - fill
	}
	tt := 0.0
	if width > 1 {
		tt = float64(idx) / float64(width-1)
	}
	return g.at(tt)
}
