package cas

import (
	"io"
	"sync"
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
