package graphsvc

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/graph"
)

// A parse helper does not store a fragment in the cache before it reports the file: the
// fragment's bytes go to the run's spool, one file the helper appends to, and the report names
// where they are. The refresh reads them from there and links them at once; the helper stores
// each in the cache (its blob, then its key) behind the reports, two at a time, and exits once
// every one is stored. Until then the service reads a blob it needs back from the spool (pending,
// Service.decode), and no table naming one is written (wsState.persistLater waits for parser.stored).
// A helper that dies or is killed leaves the rest to this process, which stores them from the spool
// (parser.storeRest): the spool holds every fragment reported, whole, since a report follows its
// write.
//
// What a crash leaves at any point is a state that reloads: a key is written only after its blob,
// each through a staged file renamed into place; the table, the only thing that names blobs for a
// later process, is written after every blob it names; a spool is a temporary file nothing reads
// after its run (Sweep removes one left behind).

// spooled is a fragment a parse helper put in its spool: its cache key, its blob's digest, and its
// bytes' place in the spool.
type spooled struct {
	key, blob string
	off, n    int64
}

// spoolWriter appends fragments to a spool from any number of goroutines.
type spoolWriter struct {
	f   *os.File
	end atomic.Int64
}

// add writes data, fragment key's binary form, to the spool.
func (s *spoolWriter) add(key string, data []byte) (spooled, error) {
	n := int64(len(data))
	off := s.end.Add(n) - n
	if _, err := s.f.WriteAt(data, off); err != nil {
		return spooled{}, err
	}
	return spooled{key: key, blob: cas.Sum(data).String(), off: off, n: n}, nil
}

// storeSpooled stores fragment e, read from spool r into buf (grown as needed, so a writer's
// reads make no garbage), in the cache: its blob, then its key.
func storeSpooled(blobs blobStore, keys keyIndex, r io.ReaderAt, e spooled, buf *[]byte) error {
	if int64(cap(*buf)) < e.n {
		*buf = make([]byte, e.n)
	}
	data := (*buf)[:e.n]
	if _, err := r.ReadAt(data, e.off); err != nil {
		return err
	}
	if h := cas.Sum(data).String(); h != e.blob {
		return fmt.Errorf("spooled fragment %s: the spool holds %s", e.blob, h)
	}
	h, err := putBlob(blobs, data)
	if err != nil {
		return err
	}
	if hook := testHookStored; hook != nil {
		hook()
	}
	if err := keys.put(e.key, h); err != nil {
		return err
	}
	if hook := testHookStored; hook != nil {
		hook()
	}
	return nil
}

// testHookStored, when set, runs after each blob and each key storeSpooled writes (tests: a
// helper killed between any two of them). It and testHookStoreWait are set only in a test's
// parse helper process, before ServeParse starts.
var testHookStored func()

// testHookStoreWait, when set, runs before a parse helper stores each spooled fragment (tests:
// stores held back until the test lets them go).
var testHookStoreWait func()

// storeQueue stores the fragments added to it on writeSlots' worth of goroutines, in order.
type storeQueue struct {
	mu     sync.Mutex
	cond   *sync.Cond
	q      []spooled
	closed bool
	err    error
	wg     sync.WaitGroup
}

func newStoreQueue(store func(e spooled, buf *[]byte) error) *storeQueue {
	q := &storeQueue{}
	q.cond = sync.NewCond(&q.mu)
	for range cap(writeSlots) {
		q.wg.Go(func() {
			var buf []byte
			for {
				q.mu.Lock()
				for len(q.q) == 0 && !q.closed {
					q.cond.Wait()
				}
				if len(q.q) == 0 {
					q.mu.Unlock()
					return
				}
				e := q.q[0]
				q.q = q.q[1:]
				q.mu.Unlock()
				if hook := testHookStoreWait; hook != nil {
					hook()
				}
				if err := store(e, &buf); err != nil {
					q.mu.Lock()
					if q.err == nil {
						q.err = err
					}
					q.mu.Unlock()
				}
			}
		})
	}
	return q
}

func (q *storeQueue) add(es ...spooled) {
	if len(es) == 0 {
		return
	}
	q.mu.Lock()
	q.q = append(q.q, es...)
	q.mu.Unlock()
	q.cond.Broadcast()
}

// close waits until every fragment added is stored and returns the first error.
func (q *storeQueue) close() error {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.cond.Broadcast()
	q.wg.Wait()
	return q.err
}

// formatReport is a helper's line for job i: its index, then each fragment it spooled.
func formatReport(i int, es []spooled) string {
	var b strings.Builder
	b.WriteString(strconv.Itoa(i))
	for _, e := range es {
		fmt.Fprintf(&b, " %s %s %d %d", e.key, e.blob, e.off, e.n)
	}
	b.WriteByte('\n')
	return b.String()
}

// maxSpooled bounds the size a report may give one fragment (a source file is at most
// MaxFileBytes; its fragment is a few times that at most).
const maxSpooled = 256 << 20

// parseReport reads a line formatReport wrote. A line that does not read whole as one (a
// cut-off line, a size past maxSpooled or past the end of what a file can hold, a key or digest
// that is not one) is refused.
func parseReport(line string) (int, []spooled, bool) {
	f := strings.Fields(line)
	if len(f) == 0 || (len(f)-1)%4 != 0 {
		return 0, nil, false
	}
	i, err := strconv.Atoi(f[0])
	if err != nil || i < 0 {
		return 0, nil, false
	}
	var es []spooled
	for k := 1; k < len(f); k += 4 {
		off, err1 := strconv.ParseInt(f[k+2], 10, 64)
		n, err2 := strconv.ParseInt(f[k+3], 10, 64)
		key, isKey := strings.CutPrefix(f[k], "sha256:")
		if err1 != nil || err2 != nil || off < 0 || n < 0 || n > maxSpooled || off > math.MaxInt64-n || !isKey || !cas.IsDigest(key) || !cas.IsDigest(f[k+1]) {
			return 0, nil, false
		}
		// Copies: the line itself is not kept.
		es = append(es, spooled{key: strings.Clone(f[k]), blob: strings.Clone(f[k+1]), off: off, n: n})
	}
	return i, es, true
}

// spoolSeq numbers the spools this process names.
var spoolSeq atomic.Uint64

// spoolPath is a new spool's name in the service's graph directory.
func (s *Service) spoolPath() string {
	return filepath.Join(filepath.Dir(s.keys.dir), fmt.Sprintf("spool-%d-%s-%d.tmp", os.Getpid(), s.id, spoolSeq.Add(1)))
}

// isSpool reports whether a graph directory entry's name is a spool's.
func isSpool(name string) bool {
	return strings.HasPrefix(name, "spool-") && strings.HasSuffix(name, ".tmp")
}

// pendingBlob is a blob a running helper spooled and may not have stored yet.
type pendingBlob struct {
	p *parser
	e spooled
}

// addPending makes blobs p spooled readable from its spool until it is done.
func (s *Service) addPending(p *parser, es []spooled) {
	if len(es) == 0 {
		return
	}
	s.pendMu.Lock()
	defer s.pendMu.Unlock()
	if s.pending == nil {
		s.pending = map[string]pendingBlob{}
	}
	for _, e := range es {
		s.pending[e.blob] = pendingBlob{p, e}
	}
}

// dropPending forgets the blobs p spooled (they are stored, or cannot be).
func (s *Service) dropPending(p *parser) {
	s.pendMu.Lock()
	defer s.pendMu.Unlock()
	for h, b := range s.pending {
		if b.p == p {
			delete(s.pending, h)
		}
	}
	delete(s.spools, p.spool)
}

// spooledBlob is blob h's bytes from the spool of a helper that may not have stored it yet.
func (s *Service) spooledBlob(h string) ([]byte, bool) {
	s.pendMu.Lock()
	b, ok := s.pending[h]
	s.pendMu.Unlock()
	if !ok {
		return nil, false
	}
	data, err := b.p.read(b.e)
	if err != nil || cas.Sum(data).String() != h {
		return nil, false
	}
	return data, true
}

// decode reads the fragment in blob h: from a running helper's spool while it may not be stored
// yet, else from the cache.
func (s *Service) decode(h string) (*graph.Fragment, error) {
	if data, ok := s.spooledBlob(h); ok {
		return unmarshal(data)
	}
	return decode(s.blobs, h)
}

// read is e's bytes from p's spool.
func (p *parser) read(e spooled) ([]byte, error) {
	p.rmu.Lock()
	defer p.rmu.Unlock()
	if p.gone {
		return nil, errors.New("graph: the spool is gone")
	}
	if p.rf == nil {
		f, err := os.Open(p.spool)
		if err != nil {
			return nil, err
		}
		p.rf = f
	}
	data := make([]byte, e.n)
	if _, err := p.rf.ReadAt(data, e.off); err != nil {
		return nil, err
	}
	return data, nil
}

// ReadAt reads p's spool (storeRest).
func (p *parser) ReadAt(b []byte, off int64) (int, error) {
	data, err := p.read(spooled{off: off, n: int64(len(b))})
	return copy(b, data), err
}

// removeSpool closes and removes p's spool: nothing reads it after.
func (p *parser) removeSpool() {
	p.rmu.Lock()
	defer p.rmu.Unlock()
	p.gone = true
	if p.rf != nil {
		p.rf.Close()
		p.rf = nil
	}
	os.Remove(p.spool)
}

// storeRest stores every fragment p's helper spooled and reported that the cache lacks: the
// helper died or was stopped before it stored them all. It returns the blobs it could not store
// (nil when every one is).
func (p *parser) storeRest(s *Service) map[string]bool {
	var lost map[string]bool
	var buf []byte
	for _, es := range p.got {
		for _, e := range es {
			if blob, has := s.keys.get(e.key); has && blob == e.blob {
				continue // a key is written after its blob
			}
			err := error(nil)
			if hook := s.storeRestHook.Load(); hook != nil {
				err = (*hook)()
			}
			if err == nil {
				err = storeSpooled(s.blobs, s.keys, p, e, &buf)
			}
			if err != nil {
				s.log.Warn("graph: storing a spooled fragment", "blob", e.blob, "err", err)
				if lost == nil {
					lost = map[string]bool{}
				}
				lost[e.blob] = true
			}
		}
	}
	return lost
}
