package proc

import (
	"bufio"
	"bytes"
	"errors"
	"io"

	"jumpkick.build/jk/internal/secrets"
)

// DefaultMaxLine bounds one captured line. A child that writes an unbounded line must not exhaust
// the daemon's memory; a longer line arrives in pieces of this size.
const DefaultMaxLine = 1 << 20

// readBuffer is the reader's own buffer. A line longer than it is gathered in a buffer that grows
// with that line only: a bound of tens of MiB per stream (a protocol's framing limit) costs nothing
// until a line needs it.
const readBuffer = 64 << 10

// cutWindow is how far before its bound a line may be cut at a space or a quote.
const cutWindow = 4 << 10

// CutLine is where to cut text, longer than bound, into a piece of at most bound bytes: after the last
// space or quote near the end, so that a word is whole in one of them; at bound, or before the escape that
// goes through it, when there is none.
func CutLine(text []byte, bound int) int {
	from := bound - min(bound/2, cutWindow)
	if i := bytes.LastIndexAny(text[from:bound], " \t\"'"); i >= 0 {
		return from + i + 1
	}
	if n := secrets.WholeEscape(text, bound); n > 0 {
		return n
	}
	return bound
}

// keepGathered is the largest gathering buffer kept between lines; one grown past it for a long
// line is dropped after that line.
const keepGathered = 1 << 20

// readLines calls emit with each line of r, without its line ending, until r ends or fails. A line
// longer than maxLine is delivered in pieces; a final line without a newline is delivered too. What held
// holds secret is masked in each, and no piece ends within a secret.
func readLines(r io.Reader, maxLine int, held *secrets.Set, emit func(string)) error {
	if maxLine <= 0 {
		maxLine = DefaultMaxLine
	}
	br := bufio.NewReaderSize(r, min(maxLine, readBuffer))
	var buf []byte // the line so far, when it spans several reads
	say := func(line []byte) { emit(string(held.Line(line))) }
	cut := func(line []byte) int { return held.CutBefore(line, CutLine(line, maxLine)) }
	split := false // a full piece was delivered and nothing of the line is left over
	pieces := func() {
		for len(buf) >= maxLine {
			n := cut(buf)
			say(buf[:n])
			buf = append(buf[:0], buf[n:]...)
			split = len(buf) == 0
		}
	}
	for {
		chunk, err := br.ReadSlice('\n')
		switch {
		case err == nil:
			line := chunk
			if len(buf) > 0 {
				buf = append(buf, chunk...)
				line = buf
			}
			line = bytes.TrimSuffix(bytes.TrimSuffix(line, []byte{'\n'}), []byte{'\r'})
			for len(line) > maxLine {
				n := cut(line)
				say(line[:n])
				line = line[n:]
				split = false
			}
			// A line exactly as long as a piece leaves only its newline for this read: that is
			// the end of the piece already delivered, not an empty line.
			if len(line) > 0 || !split {
				say(line)
			}
			split = false
			buf = buf[:0]
			if cap(buf) > keepGathered {
				buf = nil
			}
		case errors.Is(err, bufio.ErrBufferFull):
			buf = append(buf, chunk...)
			split = false
			pieces()
		case errors.Is(err, io.EOF):
			buf = append(buf, chunk...)
			pieces()
			if len(buf) > 0 {
				say(buf)
			}
			return nil
		default:
			return err
		}
	}
}
