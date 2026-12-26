package rpc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// DefaultMaxLine is the longest line a reader accepts unless told otherwise: generous for real
// traffic (large dependency graphs, long diagnostics), fatal for a runaway peer. It matches the
// bound of the implementation jkd replaces.
const DefaultMaxLine = 64 << 20

// keepBuffer is the largest buffer a reader or writer keeps between lines: one huge message (a
// large plan's answer) must not pin tens of MiB for the life of its connection.
const keepBuffer = 1 << 20

// ErrLineTooLong is returned by LineReader.ReadLine for a line longer than the reader's bound.
var ErrLineTooLong = errors.New("rpc: line exceeds maximum length")

// LineReader reads newline-delimited lines with a bounded length.
type LineReader struct {
	r   *bufio.Reader
	max int
	buf []byte
}

// NewLineReader reads lines of at most max bytes (excluding the line end) from r. A max of zero
// or less means DefaultMaxLine.
func NewLineReader(r io.Reader, max int) *LineReader {
	if max <= 0 {
		max = DefaultMaxLine
	}
	size := 64 << 10
	if max < size {
		size = max + 2
		if size < 16 {
			size = 16
		}
	}
	return &LineReader{r: bufio.NewReaderSize(r, size), max: max}
}

// ReadLine returns the next non-blank line without its line end ("\n" or "\r\n"). The slice is
// valid until the next call. A final line with no line end is returned before io.EOF. A line over
// the bound returns ErrLineTooLong; the reader is then unusable.
func (lr *LineReader) ReadLine() ([]byte, error) {
	for {
		line, err := lr.readRaw()
		if err != nil {
			if err == io.EOF && len(line) > 0 {
				return trimEOL(line), nil
			}
			return nil, err
		}
		line = trimEOL(line)
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		return line, nil
	}
}

func (lr *LineReader) readRaw() ([]byte, error) {
	if cap(lr.buf) > keepBuffer {
		lr.buf = nil // before the wait for the next line, which may be hours
	}
	lr.buf = lr.buf[:0]
	tooLong := fmt.Errorf("%w (%d bytes)", ErrLineTooLong, lr.max)
	for {
		frag, err := lr.r.ReadSlice('\n')
		if err == nil && len(lr.buf) == 0 { // the common case: the whole line was buffered
			if len(trimEOL(frag)) > lr.max {
				return nil, tooLong
			}
			return frag, nil
		}
		lr.buf = append(lr.buf, frag...)
		switch {
		case err == nil:
			if len(trimEOL(lr.buf)) > lr.max {
				return nil, tooLong
			}
			return lr.buf, nil
		case err == bufio.ErrBufferFull:
			if len(lr.buf) > lr.max+1 { // +1: a trailing '\r' may still belong to the line end
				return nil, tooLong
			}
		default:
			if len(lr.buf) > lr.max {
				return nil, tooLong
			}
			return lr.buf, err
		}
	}
}

func trimEOL(b []byte) []byte {
	if n := len(b); n > 0 && b[n-1] == '\n' {
		b = b[:n-1]
		if n := len(b); n > 0 && b[n-1] == '\r' {
			b = b[:n-1]
		}
	}
	return b
}

// LineWriter writes one JSON value per line. It is safe for concurrent use; each value reaches
// the underlying writer in a single Write, so lines never interleave.
type LineWriter struct {
	mu  sync.Mutex
	w   io.Writer
	buf bytes.Buffer
	enc *json.Encoder
}

// NewLineWriter writes lines to w.
func NewLineWriter(w io.Writer) *LineWriter {
	lw := &LineWriter{w: w}
	lw.enc = json.NewEncoder(&lw.buf)
	lw.enc.SetEscapeHTML(false)
	return lw
}

// WriteValue encodes v as compact JSON and writes it followed by '\n'.
func (lw *LineWriter) WriteValue(v any) error {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	lw.buf.Reset()
	if err := lw.enc.Encode(v); err != nil { // Encode appends '\n'
		return err
	}
	return lw.flush()
}

// flush writes the buffered line, and lets go of a buffer over keepBuffer. Under the lock.
func (lw *LineWriter) flush() error {
	_, err := lw.w.Write(lw.buf.Bytes())
	if lw.buf.Cap() > keepBuffer {
		lw.buf = bytes.Buffer{}
	}
	return err
}

// WriteLines writes each of lines, which must be complete lines ending in '\n', in one write.
func (lw *LineWriter) WriteLines(lines []byte) error {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	_, err := lw.w.Write(lines)
	return err
}

// WriteLine writes raw, which must be one compact JSON value with no newline, followed by '\n'.
func (lw *LineWriter) WriteLine(raw []byte) error {
	if bytes.IndexByte(raw, '\n') >= 0 {
		return errors.New("rpc: line contains a newline")
	}
	lw.mu.Lock()
	defer lw.mu.Unlock()
	lw.buf.Reset()
	lw.buf.Write(raw)
	lw.buf.WriteByte('\n')
	return lw.flush()
}
