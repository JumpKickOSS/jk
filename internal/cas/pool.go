package cas

import (
	"io"
	"sync"

	"jumpkick.build/jk/internal/phases"
)

var copyBufs = sync.Pool{New: func() any { b := make([]byte, 64<<10); return &b }}

// copyPooled is io.Copy through a pooled buffer. The reader is wrapped so a *os.File source
// cannot route around the buffer through its WriteTo, which allocates its own for a writer it
// has no fast path to (a hash).
func copyPooled(dst io.Writer, src io.Reader) (int64, error) {
	bp := copyBufs.Get().(*[]byte)
	defer copyBufs.Put(bp)
	return io.CopyBuffer(dst, struct{ io.Reader }{src}, *bp)
}

// copyTraced is copyPooled whose reads and writes are counted apart when phases are traced: the
// reads as phases.Kept.Read, the writes in out.
func copyTraced(dst io.Writer, src io.Reader, out *phases.Counter) (int64, error) {
	if !phases.On() {
		return copyPooled(dst, src)
	}
	return copyPooled(tracedWriter{dst, out}, tracedReader{src})
}

type tracedReader struct{ r io.Reader }

func (t tracedReader) Read(p []byte) (int, error) {
	c := phases.Clock()
	n, err := t.r.Read(p)
	phases.Kept.Read.Since(c)
	return n, err
}

type tracedWriter struct {
	w   io.Writer
	out *phases.Counter
}

func (t tracedWriter) Write(p []byte) (int, error) {
	c := phases.Clock()
	n, err := t.w.Write(p)
	t.out.Since(c)
	return n, err
}
