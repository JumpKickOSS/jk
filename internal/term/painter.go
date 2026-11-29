package term

import (
	"strconv"
	"strings"
)

// Park is where a region's cursor rests between paints.
type Park uint8

const (
	// ParkBelow rests the cursor at column 0 of the row under the region, where a child process's
	// unlocked output lands. Newlines written there since the last paint are drift: the region is
	// that many rows further up, and the rows they left under it are erased by the next paint
	// that changes anything.
	ParkBelow Park = iota
	// ParkInRow is a one-row region; the cursor stays on that row.
	ParkInRow
)

// RegionPainter paints a live region of whole rows in place, writing only what differs from what
// the terminal already shows.
//
// It keeps the cells it last put on screen and where it left the cursor. Each Paint compares the
// new rows with them cell by cell: a frame that changes nothing writes nothing, and otherwise
// every row is encoded the cheapest of three ways, by exact byte count — left alone, only its
// changed spans, or the whole row from column 0. Between two changed spans the cursor either
// jumps or rewrites the unchanged cells between them, and every move is priced among \r, \n,
// CUU, CUD, CUF, CUB and CHA. Colours go out as a transition from the pen the cursor holds.
//
// The cursor's column is trusted only as far as the painter's own widths are: after a glyph a
// terminal may draw at another width, a row is rewritten from that glyph on rather than jumped
// into. Rows are clipped to the terminal width, so a row never wraps. After a resize, call
// Invalidate so every row is rewritten at the new clip.
//
// Not safe for concurrent use: the owner paints under its own lock.
type RegionPainter struct {
	park      Park
	screen    []*cellRow // nil for a row whose content is unknown
	status    string
	hasStatus bool
}

// NewRegionPainter returns a painter for an empty region.
func NewRegionPainter(park Park) *RegionPainter { return &RegionPainter{park: park} }

// Height is the rows the region occupies on screen.
func (p *RegionPainter) Height() int { return len(p.screen) }

// Rows is the source text of each row on screen, top first; an unknown row is empty.
func (p *RegionPainter) Rows() []string {
	out := make([]string, len(p.screen))
	for i, r := range p.screen {
		if r != nil {
			out[i] = r.source
		}
	}
	return out
}

// Paint appends to out the bytes that take the region from what is on screen to lines, each
// clipped to cols columns (cols <= 0: no clip). It appends nothing when the screen already shows
// them and no drift is pending. drift is the newlines written at the park since the last paint
// (ParkBelow only); maxClimb is how many rows the cursor can climb before leaving the viewport —
// a region whose top is further up is treated as lost and repainted from as high as it reaches.
// A ParkInRow region takes at most one line; more panics.
func (p *RegionPainter) Paint(out *strings.Builder, lines []string, cols, drift, maxClimb int) {
	clip := max(0, cols)
	next := make([]*cellRow, len(lines))
	for i, line := range lines {
		var had *cellRow
		if i < len(p.screen) {
			had = p.screen[i]
		}
		if had != nil && had.clip == clip && had.source == line {
			next[i] = had
		} else {
			next[i] = parseCellRow(line).clipTo(clip)
		}
	}
	if p.park == ParkInRow {
		p.paintInRow(out, next, cols)
	} else {
		p.paintBelow(out, next, cols, max(0, drift), max(0, maxClimb))
	}
}

// Lift appends the climb to the region's top and an erase of it and everything under it, then
// forgets it: the cursor is left at column 0 of the former top row, where the next paint starts
// a new region.
func (p *RegionPainter) Lift(out *strings.Builder, drift, maxClimb int) {
	if p.park == ParkInRow {
		out.WriteString("\r" + EraseLineToEnd)
	} else {
		if up := min(len(p.screen)+max(0, drift), max(0, maxClimb)); up > 0 {
			out.WriteString(moveUp(up))
		}
		out.WriteString("\r" + EraseDisplayToEnd)
	}
	p.screen = p.screen[:0]
}

// Forget drops the region without writing anything: the caller already erased it and left the
// cursor where the next region starts.
func (p *RegionPainter) Forget() { p.screen = p.screen[:0] }

// Invalidate keeps the region's height but forgets what its rows show, so the next paint
// rewrites every row in place: after a resize changed the clip, or after something else wrote
// over the region.
func (p *RegionPainter) Invalidate() {
	for i := range p.screen {
		p.screen[i] = nil
	}
}

// Status appends sequence (an OSC status string) only when it differs from the last one sent.
func (p *RegionPainter) Status(out *strings.Builder, sequence string) {
	if p.hasStatus && sequence == p.status {
		return
	}
	p.status, p.hasStatus = sequence, true
	out.WriteString(sequence)
}

// ForgetStatus makes the next Status write whatever it is given.
func (p *RegionPainter) ForgetStatus() { p.status, p.hasStatus = "", false }

func (p *RegionPainter) paintInRow(out *strings.Builder, next []*cellRow, cols int) {
	if len(next) > 1 {
		panic("term: a ParkInRow region is one row")
	}
	row := emptyRow
	if len(next) == 1 {
		row = next[0]
	}
	var had *cellRow
	if len(p.screen) > 0 {
		had = p.screen[0]
	}
	// Column unknown: the row was written by this painter, but nothing proves where it stopped.
	done := newPass(cols, 0, 0).rowTo(had, row)
	if done == nil {
		return
	}
	done.endPen()
	out.WriteString(done.sb.String())
	p.screen = append(p.screen[:0], row)
}

func (p *RegionPainter) paintBelow(out *strings.Builder, next []*cellRow, cols, drift, maxClimb int) {
	oldHeight := len(p.screen)
	parkRow := oldHeight + drift
	newHeight := len(next)
	stale := parkRow > newHeight
	top := -1
	for i := range newHeight {
		if i >= oldHeight || p.screen[i] == nil || !p.screen[i].same(next[i]) {
			top = i
			break
		}
	}
	if top < 0 && !stale {
		return
	}
	pass := newPass(cols, parkRow, parkRow)
	known := append([]*cellRow(nil), p.screen...)
	reach := top
	if top < 0 {
		reach = newHeight
	}
	if parkRow-reach > maxClimb {
		// The region's top scrolled out of reach: wipe what can be reached and start over there.
		if up := min(parkRow, maxClimb); up > 0 {
			out.WriteString(moveUp(up))
		}
		out.WriteString("\r" + EraseDisplayToEnd)
		pass = newPass(cols, 0, 0)
		known = nil
		stale = false
	}
	for i := range newHeight {
		var had *cellRow
		if i < len(known) {
			had = known[i]
		}
		row := next[i]
		if had != nil && had.same(row) {
			continue
		}
		pass = pass.at(i, had, row)
	}
	pass.endPen()
	pass.toPark(newHeight, stale)
	out.WriteString(pass.sb.String())
	p.screen = append(p.screen[:0], next...)
}

// Cursor moves, the count left out where it defaults to 1.
func moveUp(n int) string   { return CSI + countParam(n) + "A" }
func moveDown(n int) string { return CSI + countParam(n) + "B" }
func moveFwd(n int) string  { return CSI + countParam(n) + "C" }
func moveBack(n int) string { return CSI + countParam(n) + "D" }

func moveColumn(col int) string {
	if col == 0 {
		return CSI + "G"
	}
	return CSI + strconv.Itoa(col+1) + "G"
}

func countParam(n int) string {
	if n == 1 {
		return ""
	}
	return strconv.Itoa(n)
}

// pass is one way of writing a frame so far: the bytes and the terminal state they leave —
// cursor row and column, pen and link. copy forks it so alternatives can be priced side by side.
type pass struct {
	sb   strings.Builder
	cols int
	// row is the cursor row, relative to the region's top.
	row int
	// col is the cursor column; -1 when unknown.
	col int
	// bottom is the highest row known to exist: moving below it takes \n, which scrolls; CUD does not.
	bottom int
	// pen is the pen the terminal holds: every frame and every styled line ends in the default.
	pen  Pen
	link string
	// edge: the last write ended in the last column, where the cursor waits to wrap.
	edge bool
}

func newPass(cols, row, bottom int) *pass {
	p := &pass{cols: cols, row: row, col: -1, bottom: bottom}
	p.sb.Grow(256)
	return p
}

func (p *pass) copy() *pass {
	c := &pass{cols: p.cols, row: p.row, col: p.col, bottom: p.bottom, pen: p.pen, link: p.link, edge: p.edge}
	c.sb.Grow(p.sb.Len() + 64)
	c.sb.WriteString(p.sb.String())
	return c
}

func (p *pass) adopt(o *pass) {
	p.sb.Reset()
	p.sb.WriteString(o.sb.String())
	p.row, p.col, p.bottom, p.pen, p.link, p.edge = o.row, o.col, o.bottom, o.pen, o.link, o.edge
}

// cheapest is the candidate with the fewest bytes, the first among equals.
func cheapest(candidates ...*pass) *pass {
	best := candidates[0]
	for _, c := range candidates[1:] {
		if c.sb.Len() < best.sb.Len() {
			best = c
		}
	}
	return best
}

// at is the cheapest way to move to row target and bring it from had to row.
func (p *pass) at(target int, had, row *cellRow) *pass {
	var ways []*pass
	switch {
	case target < p.row:
		w := p.copy()
		w.sb.WriteString(moveUp(p.row - target))
		w.row = target
		ways = append(ways, w)
	case target > p.row:
		n := target - p.row
		nl := p.copy()
		nl.sb.WriteString(strings.Repeat("\n", n))
		nl.row = target
		nl.col = -1
		nl.bottom = max(nl.bottom, target)
		ways = append(ways, nl)
		if target <= p.bottom {
			cud := p.copy()
			cud.sb.WriteString(moveDown(n))
			cud.row = target
			ways = append(ways, cud)
		}
	default:
		ways = append(ways, p.copy())
	}
	done := make([]*pass, 0, len(ways))
	for _, w := range ways {
		if w.row != p.row {
			w.edge = false
		}
		if d := w.rowTo(had, row); d != nil {
			done = append(done, d)
		} else {
			done = append(done, w)
		}
	}
	return cheapest(done...)
}

// rowTo brings the cursor's row from had (nil: unknown) to row, the cheaper of a whole-row
// rewrite and a write of the changed spans; nil when the row already shows it.
func (p *pass) rowTo(had, row *cellRow) *pass {
	if had != nil && had.same(row) {
		return nil
	}
	whole := p.copy()
	whole.moveTo(0)
	whole.write(row, 0, row.width)
	if had == nil || had.width > row.width {
		whole.erase()
	}
	if had == nil {
		return whole
	}
	spans := p.copy().spans(had, row)
	if spans.sb.Len() < whole.sb.Len() {
		return spans
	}
	return whole
}

// spans writes only the cells of row that differ from had, then erases a shorter tail.
func (p *pass) spans(had, row *cellRow) *pass {
	spans := row.changedSpans(had)
	tail := had.width > row.width
	end := 0
	switch {
	case tail:
		end = row.width
	case len(spans) > 0:
		end = spans[len(spans)-1][1]
	}
	if uncertain := min(had.firstUncertain(), row.firstUncertain()); uncertain < end {
		// Past a glyph of uncertain width, rewrite contiguously from that glyph's cell.
		from := row.cellStartAtOrBefore(uncertain)
		var kept [][2]int
		for _, s := range spans {
			if s[1] <= from {
				kept = append(kept, s)
			} else {
				from = min(from, s[0])
				break
			}
		}
		spans = append(kept, [2]int{from, end})
	}
	for _, s := range spans {
		if p.col >= 0 && p.col < s[0] && row.startsAt(p.col) {
			// Jump the gap, or rewrite the unchanged cells in it: whichever is fewer bytes.
			fill := p.copy()
			fill.write(row, p.col, s[0])
			jump := p.copy()
			jump.moveTo(s[0])
			jumpDone := jump.write(row, s[0], s[1])
			fillDone := fill.write(row, s[0], s[1])
			p.adopt(cheapest(jumpDone, fillDone))
			continue
		}
		if p.col != s[0] && s[0] > 0 {
			// From an unknown column: a column move, or a return and the cells before it.
			fill := p.copy()
			fill.moveTo(0)
			fill.write(row, 0, s[0])
			jump := p.copy()
			jump.moveTo(s[0])
			p.adopt(cheapest(jump.write(row, s[0], s[1]), fill.write(row, s[0], s[1])))
			continue
		}
		p.moveTo(s[0])
		p.write(row, s[0], s[1])
	}
	if tail {
		p.moveTo(row.width)
		p.erase()
	}
	return p
}

// moveTo is the cheapest move to column target on this row.
func (p *pass) moveTo(target int) {
	if p.col == target {
		return
	}
	p.edge = false
	if target == 0 {
		p.sb.WriteByte('\r')
		p.col = 0
		return
	}
	best := moveColumn(target)
	if cr := "\r" + moveFwd(target); len(cr) < len(best) {
		best = cr
	}
	if p.col >= 0 {
		rel := moveBack(p.col - target)
		if target > p.col {
			rel = moveFwd(target - p.col)
		}
		if len(rel) < len(best) {
			best = rel
		}
	}
	p.sb.WriteString(best)
	p.col = target
}

// write writes the cells of row starting in columns [from, to); the cursor is at from.
func (p *pass) write(row *cellRow, from, to int) *pass {
	lost := false
	for _, c := range row.cells {
		if c.col < from || c.col >= to {
			continue
		}
		if p.pen != c.pen {
			p.sb.WriteString(p.pen.To(c.pen))
			p.pen = c.pen
		}
		if p.link != c.link {
			p.sb.WriteString(OSC + "8;;" + c.link + ST)
			p.link = c.link
		}
		p.sb.WriteString(c.glyph)
		lost = lost || c.uncertain
		p.col = c.col + c.width
	}
	if p.col < 0 {
		p.col = to
	}
	// At the right edge the cursor waits to wrap; a relative move from there lands one short.
	p.edge = p.cols > 0 && p.col >= p.cols
	if lost || p.edge {
		p.col = -1
	}
	return p
}

// erase erases from the cursor to the end of the row, in the default background.
func (p *pass) erase() {
	// Waiting to wrap at the last column, the cursor sits on that column: EL would erase it.
	if p.edge {
		return
	}
	if p.pen.TintsErase() {
		p.sb.WriteString(p.pen.To(DefaultPen))
		p.pen = DefaultPen
	}
	p.sb.WriteString(EraseLineToEnd)
}

// endPen closes any link and returns the pen to default, so whoever writes next starts clean.
func (p *pass) endPen() {
	if p.link != "" {
		p.sb.WriteString(OSC + "8;;" + ST)
		p.link = ""
	}
	if p.pen != DefaultPen {
		p.sb.WriteString(p.pen.To(DefaultPen))
		p.pen = DefaultPen
	}
}

// toPark rests the cursor at column 0 under the region's height rows, erasing anything below.
func (p *pass) toPark(height int, stale bool) {
	p.edge = false
	switch {
	case p.row > height:
		p.sb.WriteString(moveUp(p.row - height))
		p.row = height
	case p.row < height:
		n := height - p.row
		cud := moveDown(n)
		extra := 1
		if p.col == 0 {
			extra = 0
		}
		if height <= p.bottom && len(cud)+extra < n+1 {
			p.sb.WriteString(cud)
		} else {
			p.sb.WriteString(strings.Repeat("\n", n))
			p.col = -1
			p.bottom = max(p.bottom, height)
		}
		p.row = height
	}
	if p.col != 0 {
		p.sb.WriteByte('\r')
	}
	p.col = 0
	if stale {
		p.sb.WriteString(EraseDisplayToEnd)
	}
}
