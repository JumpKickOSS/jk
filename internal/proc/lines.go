package proc

import (
	"bufio"
	"bytes"
	"errors"
	"io"
)

// DefaultMaxLine bounds one captured line. A child that writes an unbounded line must not exhaust
// the daemon's memory; a longer line arrives in pieces of this size.
const DefaultMaxLine = 1 << 20

// readBuffer is the reader's own buffer. A line longer than it is gathered in a buffer that grows
// with that line only: a bound of tens of MiB per stream (a protocol's framing limit) costs nothing
// until a line needs it.
const readBuffer = 64 << 10

// keepGathered is the largest gathering buffer kept between lines; one grown past it for a long
// line is dropped after that line.
const keepGathered = 1 << 20

// readLines calls emit with each line of r, without its line ending, until r ends or fails. A line
// longer than maxLine is delivered in pieces; a final line without a newline is delivered too.
func readLines(r io.Reader, maxLine int, emit func(string)) error {
	if maxLine <= 0 {
		maxLine = DefaultMaxLine
	}
	br := bufio.NewReaderSize(r, min(maxLine, readBuffer))
	var buf []byte // the line so far, when it spans several reads
	split := false // a full piece was delivered and nothing of the line is left over
	pieces := func() {
		for len(buf) >= maxLine {
			emit(string(buf[:maxLine]))
			buf = append(buf[:0], buf[maxLine:]...)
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
				emit(string(line[:maxLine]))
				line = line[maxLine:]
				split = false
			}
			// A line exactly as long as a piece leaves only its newline for this read: that is
			// the end of the piece already delivered, not an empty line.
			if len(line) > 0 || !split {
				emit(string(line))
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
				emit(string(buf))
			}
			return nil
		default:
			return err
		}
	}
}
