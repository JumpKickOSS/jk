package term_test

import (
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/term/vtscreen"
)

const (
	rows = 24
	cols = 60
)

func paint(p *term.RegionPainter, lines []string, width, drift, maxClimb int) string {
	var b strings.Builder
	p.Paint(&b, lines, width, drift, maxClimb)
	return b.String()
}

func pulse(frame int) string {
	return term.SGR(fmt.Sprintf("38;2;%d;%d;200", frame, frame)) + "●" + term.Reset
}

func bar(cells int) string {
	g := make([]rune, cells)
	s := make([]term.Style, cells)
	for i := range cells {
		g[i] = '█'
		s[i] = term.Plain.Underline().Foreground(uint8(60+i*4), uint8(155-i), 255)
	}
	return term.RenderRuns(g, s)
}

func TestAnUnchangedFrameWritesNothing(t *testing.T) {
	p := term.NewRegionPainter(term.ParkBelow)
	frame := []string{pulse(0) + " Build " + bar(40), "  ├─ compile", "  ╰─ test"}
	paint(p, frame, cols, 0, rows-1)
	if again := paint(p, frame, cols, 0, rows-1); again != "" {
		t.Errorf("unchanged frame wrote %q", again)
	}
}

func TestAPulseOnlyFrameWritesTheOneCell(t *testing.T) {
	p := term.NewRegionPainter(term.ParkBelow)
	lines := []string{pulse(0) + " Build " + bar(40)}
	for i := range 9 {
		lines = append(lines, "  ├─ module-"+strconv.Itoa(i)+" › Compile")
	}
	vt := vtscreen.New(rows, cols+40)
	vt.MustWrite(paint(p, lines, cols+40, 0, rows-1))
	lines[0] = pulse(7) + " Build " + bar(40)
	f := paint(p, lines, cols+40, 0, rows-1)
	vt.MustWrite(f)
	if len(f) > 40 {
		t.Errorf("a one-cell change cost %d bytes: %q", len(f), f)
	}
	if !strings.HasPrefix(vt.Text(vt.Row-10), "● Build ") || vt.Cells(vt.Row - 10)[0].Pen.Fg != "38;2;7;7;200" {
		t.Errorf("screen shows %q in %+v", vt.Text(vt.Row-10), vt.Cells(vt.Row - 10)[0].Pen)
	}
}

func TestAWholeChangedRowIsWrittenWholeNotJumpedThrough(t *testing.T) {
	p := term.NewRegionPainter(term.ParkInRow)
	paint(p, []string{"abcdefghij"}, cols, 0, 0)
	// Five one-cell spans: rewriting the run from the first change beats five jumps.
	if got := paint(p, []string{"aXcXeXgXiX"}, cols, 0, 0); got != "\raXcXeXgXiX" {
		t.Errorf("got %q", got)
	}
}

func TestAShorterRowErasesItsOldTail(t *testing.T) {
	p := term.NewRegionPainter(term.ParkInRow)
	vt := vtscreen.New(rows, cols)
	vt.MustWrite(paint(p, []string{"Resolving 12 of 40 artifacts"}, cols, 0, 0))
	vt.MustWrite(paint(p, []string{"Resolving 13 of 40"}, cols, 0, 0))
	if got := vt.Text(vt.Row); got != "Resolving 13 of 40" {
		t.Errorf("screen shows %q", got)
	}
}

func TestStatusIsSentOnlyWhenItChanges(t *testing.T) {
	p := term.NewRegionPainter(term.ParkBelow)
	var b strings.Builder
	p.Status(&b, term.TaskbarProgress(40))
	p.Status(&b, term.TaskbarProgress(40))
	if b.String() != term.TaskbarProgress(40) {
		t.Errorf("got %q", b.String())
	}
	p.Status(&b, term.TaskbarProgress(41))
	if b.String() != term.TaskbarProgress(40)+term.TaskbarProgress(41) {
		t.Errorf("got %q", b.String())
	}
	p.ForgetStatus()
	p.Status(&b, term.TaskbarProgress(41))
	if strings.Count(b.String(), term.TaskbarProgress(41)) != 2 {
		t.Error("ForgetStatus did not make the next status write")
	}
}

func TestRowsAreClippedSoTheyNeverWrap(t *testing.T) {
	p := term.NewRegionPainter(term.ParkBelow)
	vt := vtscreen.New(rows, 20)
	vt.MustWrite(paint(p, []string{strings.Repeat("x", 30), "second"}, 20, 0, rows-1))
	if vt.Text(vt.Row-2) != strings.Repeat("x", 20) || vt.Text(vt.Row-1) != "second" {
		t.Errorf("screen:\n%s", vt)
	}
}

func TestAWideGlyphThatWouldStraddleTheEdgeIsClipped(t *testing.T) {
	p := term.NewRegionPainter(term.ParkInRow)
	vt := vtscreen.New(rows, 5)
	vt.MustWrite(paint(p, []string{"abcd中"}, 5, 0, 0))
	if vt.Row != 0 || vt.Text(0) != "abcd" {
		t.Errorf("row %d shows %q", vt.Row, vt.Text(0))
	}
}

func TestLiftLeavesTheCursorAtTheFormerTop(t *testing.T) {
	p := term.NewRegionPainter(term.ParkBelow)
	vt := vtscreen.New(rows, cols)
	vt.MustWrite("above\r\n")
	var f strings.Builder
	p.Paint(&f, []string{"one", "two", "three"}, cols, 0, rows-1)
	p.Lift(&f, 0, rows-1)
	f.WriteString("scrollback line\r\n")
	p.Paint(&f, []string{"one", "two", "three"}, cols, 0, rows-1)
	vt.MustWrite(f.String())
	for i, want := range []string{"above", "scrollback line", "one", "two", "three"} {
		if got := vt.Text(vt.Row - 5 + i); got != want {
			t.Errorf("row %d = %q, want %q", i, got, want)
		}
	}
}

func TestAResizeRepaintsEveryRowAtTheNewWidth(t *testing.T) {
	p := term.NewRegionPainter(term.ParkBelow)
	vt := vtscreen.New(rows, 40)
	lines := []string{strings.Repeat("a", 39), "short"}
	vt.MustWrite(paint(p, lines, 40, 0, rows-1))
	// The terminal narrowed to 20 columns. A real terminal reflows; this one keeps the old cells,
	// which is the worst case: the painter must not trust them.
	narrow := vtscreen.New(rows, 20)
	narrow.Row = vt.Row
	p.Invalidate()
	narrow.MustWrite(paint(p, lines, 20, 0, rows-1))
	if narrow.Text(narrow.Row-2) != strings.Repeat("a", 20) || narrow.Text(narrow.Row-1) != "short" {
		t.Errorf("after resize:\n%s", narrow)
	}
}

func TestARegionWhoseTopScrolledOutOfReachIsRepaintedFromAsHighAsItReaches(t *testing.T) {
	const short = 10
	p := term.NewRegionPainter(term.ParkBelow)
	vt := vtscreen.New(short, cols)
	vt.MustWrite(paint(p, []string{"one", "two", "three"}, cols, 0, short-1))
	drift := short
	for d := range drift {
		vt.MustWrite("child line " + strconv.Itoa(d) + "\r\n")
	}
	f := paint(p, []string{"ONE", "two", "three"}, cols, drift, short-1)
	vt.MustWrite(f)
	if want := term.CSI + strconv.Itoa(short-1) + "A\r" + term.EraseDisplayToEnd; !strings.HasPrefix(f, want) {
		t.Errorf("frame %q does not start with the wipe %q", f, want)
	}
	if vt.Row != 3 {
		t.Errorf("cursor row %d, want 3: the region starts again at the top the cursor reached", vt.Row)
	}
	assertShows(t, vt, []string{"ONE", "two", "three"}, "after the wipe")
}

// seeds is how many random seeds a painter property runs: all of them, or under -short the few
// that still catch a painter that drops a row every time.
func seeds(all, short uint64) uint64 {
	if testing.Short() {
		return short
	}
	return all
}

// Random frames, growth, shrink, drift and styles, with and without ONLCR: after every paint the
// emulated region shows exactly the frame and nothing is left under it.
func TestTheScreenAlwaysShowsTheFrame(t *testing.T) {
	var wg sync.WaitGroup
	for i := range seeds(300, 50) {
		seed := i + 1
		wg.Go(func() {
			rnd := rand.New(rand.NewPCG(seed, 7))
			vt := vtscreen.New(rows, cols)
			vt.ONLCR = rnd.IntN(2) == 0
			for range rows + 3 {
				vt.MustWrite("~ earlier output\r\n")
			}
			p := term.NewRegionPainter(term.ParkBelow)
			frame := randomFrame(rnd, nil)
			for step := range 40 {
				drift := 0
				if p.Height() > 0 && rnd.IntN(8) == 0 {
					drift = 1 + rnd.IntN(3)
					for d := range drift {
						vt.MustWrite("child line " + strconv.Itoa(d) + "\r\n")
					}
				}
				vt.MustWrite(paint(p, frame, cols, drift, rows-1))
				if !assertShows(t, vt, frame, fmt.Sprintf("seed %d step %d onlcr %v", seed, step, vt.ONLCR)) {
					return
				}
				frame = randomFrame(rnd, frame)
			}
		})
	}
	wg.Wait()
}

func TestAnInRowRegionAlwaysShowsTheFrame(t *testing.T) {
	var wg sync.WaitGroup
	for i := range seeds(200, 30) {
		seed := i + 1
		wg.Go(func() {
			rnd := rand.New(rand.NewPCG(seed, 11))
			vt := vtscreen.New(rows, cols)
			vt.MustWrite("$ jk outdated\r\n")
			p := term.NewRegionPainter(term.ParkInRow)
			at := vt.Row
			for step := range 40 {
				was := ""
				if rnd.IntN(3) != 0 && len(p.Rows()) > 0 {
					was = p.Rows()[0]
				}
				line := randomRow(rnd, was)
				vt.MustWrite(paint(p, []string{line}, cols, 0, 0))
				if vt.Row != at {
					t.Errorf("seed %d: cursor left the row", seed)
					return
				}
				if !assertRow(t, vt, at, line, fmt.Sprintf("seed %d step %d", seed, step)) {
					return
				}
			}
		})
	}
	wg.Wait()
}

func assertShows(t *testing.T, vt *vtscreen.Screen, frame []string, why string) bool {
	t.Helper()
	if vt.Col != 0 {
		t.Errorf("%s: parked at column %d, not 0", why, vt.Col)
		return false
	}
	top := vt.Row - len(frame)
	for i, line := range frame {
		if !assertRow(t, vt, top+i, line, fmt.Sprintf("%s row %d", why, i)) {
			return false
		}
	}
	for r := vt.Row; r < vt.Rows; r++ {
		if below := vt.Text(r); below != "" {
			t.Errorf("%s: %q left below the region", why, below)
			return false
		}
	}
	return true
}

func assertRow(t *testing.T, vt *vtscreen.Screen, r int, line, why string) bool {
	t.Helper()
	ref := vtscreen.New(1, cols)
	ref.MustWrite(line)
	want, got := ref.Cells(0), vt.Cells(r)
	for c := range cols {
		if got[c] != want[c] {
			t.Errorf("%s col %d: %+v, want %+v\n got  %q\n want %q", why, c, got[c], want[c], vt.Text(r), ref.Text(0))
			return false
		}
	}
	return true
}

var (
	glyphs = []string{"a", "b", "x", " ", "█", "●", "─", "中", "", "✓"}
	pens   = []string{"", "1", "2", "38;2;10;20;30", "38;2;200;10;10", "4;38;2;61;155;255", "48;2;15;71;134", "1;3;9", "7"}
)

func randomFrame(rnd *rand.Rand, prev []string) []string {
	height := len(prev)
	if len(prev) == 0 || rnd.IntN(5) == 0 {
		height = 1 + rnd.IntN(8)
	}
	out := make([]string, height)
	for i := range out {
		was := ""
		if i < len(prev) {
			was = prev[i]
		}
		if rnd.IntN(3) == 0 && was != "" {
			out[i] = was
		} else {
			out[i] = randomRow(rnd, was)
		}
	}
	return out
}

// randomRow is a random row, or was with a few cells changed so the diff has spans to find.
func randomRow(rnd *rand.Rand, was string) string {
	var cells, cellPens []string
	length := 0
	if was != "" && rnd.IntN(2) == 0 {
		ref := vtscreen.New(1, cols)
		ref.MustWrite(was)
		for _, s := range ref.Cells(0) {
			if s.Cont {
				continue
			}
			cells = append(cells, s.Glyph)
			cellPens = append(cellPens, s.Pen.Body())
		}
		length = max(0, len([]rune(ref.Text(0)))+rnd.IntN(5)-2)
		for range 1 + rnd.IntN(3) {
			at := rnd.IntN(len(cells))
			cells[at] = glyphs[rnd.IntN(len(glyphs))]
			cellPens[at] = pens[rnd.IntN(len(pens))]
		}
	} else {
		length = rnd.IntN(cols + 1)
		pen := ""
		for range length {
			if rnd.IntN(4) == 0 {
				pen = pens[rnd.IntN(len(pens))]
			}
			cells = append(cells, glyphs[rnd.IntN(len(glyphs))])
			cellPens = append(cellPens, pen)
		}
	}
	var b strings.Builder
	width := 0
	for i := 0; i < len(cells) && i < length; i++ {
		w := term.Columns(cells[i])
		if width+w > cols {
			break
		}
		b.WriteString(term.CSI + "0;" + cellPens[i] + "m" + cells[i])
		width += w
	}
	b.WriteString(term.Reset)
	return b.String()
}

func TestRegionIsANoOpWhenNotLive(t *testing.T) {
	var out strings.Builder
	r := term.NewRegion(&out, term.ParkBelow, false)
	r.Paint([]string{"hello"}, 0)
	r.Status(term.TaskbarProgress(5))
	r.Lift(0)
	if out.Len() != 0 || r.Height() != 0 {
		t.Errorf("a region that is not live wrote %q", out.String())
	}
}

func TestRegionPaintsInOneWriteAndClipsToTheSize(t *testing.T) {
	var out strings.Builder
	size := term.Window{Rows: 10, Cols: 8}
	r := term.NewRegion(&out, term.ParkBelow, true).WithSize(func() term.Window { return size })
	if err := r.Paint([]string{"0123456789", "b"}, 0); err != nil {
		t.Fatal(err)
	}
	vt := vtscreen.New(10, 8)
	vt.MustWrite(out.String())
	if vt.Text(0) != "01234567" || vt.Text(1) != "b" || vt.Row != 2 || vt.Col != 0 {
		t.Errorf("screen:\n%s cursor %d,%d", vt, vt.Row, vt.Col)
	}
	out.Reset()
	r.Paint([]string{"0123456789", "b"}, 0)
	if out.Len() != 0 {
		t.Errorf("an unchanged frame wrote %q", out.String())
	}
	term.OnResize() // a resize: the next paint rewrites every row, unchanged or not
	r.Paint([]string{"0123456789", "b"}, 0)
	if out.Len() == 0 {
		t.Error("a paint after a resize wrote nothing")
	}
}
