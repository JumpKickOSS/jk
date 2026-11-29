package term

import (
	"io"
	"strings"
	"sync"
)

// Region is a live region on a stream: a RegionPainter, the writer it paints to, and the terminal
// size. Every method is a no-op when the region is not live (the stream is not a terminal, or
// the output mode forbids a live region), so a caller paints unconditionally. After a resize the
// next paint rewrites every row at the new width. Safe for concurrent use.
type Region struct {
	mu      sync.Mutex
	painter *RegionPainter
	w       io.Writer
	live    bool
	size    func() Window
	gen     uint64
	buf     strings.Builder
}

// NewRegion returns a region that paints on w when live, sized by CurrentSize.
func NewRegion(w io.Writer, park Park, live bool) *Region {
	return &Region{painter: NewRegionPainter(park), w: w, live: live, size: CurrentSize, gen: SizeGeneration()}
}

// WithSize makes the region ask size for the terminal's size instead of CurrentSize; for tests
// and for a session other than the process's own terminal.
func (r *Region) WithSize(size func() Window) *Region {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.size = size
	return r
}

// Live reports whether the region paints.
func (r *Region) Live() bool { return r.live }

// Height is the rows on screen.
func (r *Region) Height() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.painter.Height()
}

// Paint shows lines, clipped to the terminal's width, in one write. drift is the newlines
// written under a ParkBelow region since the last paint.
func (r *Region) Paint(lines []string, drift int) error {
	if !r.live {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	win := r.size()
	if g := SizeGeneration(); g != r.gen {
		r.gen = g
		r.painter.Invalidate()
	}
	r.buf.Reset()
	r.painter.Paint(&r.buf, lines, win.Cols, drift, max(0, win.Rows-1))
	return r.flush()
}

// Status writes sequence (an OSC status string) when it differs from the last one written.
func (r *Region) Status(sequence string) error {
	if !r.live {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf.Reset()
	r.painter.Status(&r.buf, sequence)
	return r.flush()
}

// Lift erases the region and leaves the cursor where its top was.
func (r *Region) Lift(drift int) error {
	if !r.live {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf.Reset()
	r.painter.Lift(&r.buf, drift, max(0, r.size().Rows-1))
	return r.flush()
}

// Invalidate makes the next paint rewrite every row: something else wrote over the region.
func (r *Region) Invalidate() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.painter.Invalidate()
}

func (r *Region) flush() error {
	if r.buf.Len() == 0 {
		return nil
	}
	_, err := io.WriteString(r.w, r.buf.String())
	return err
}
