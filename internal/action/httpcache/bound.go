package httpcache

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"
)

// Time bounds. A transfer has no total: one that moves is let finish, however large the blob or
// slow the link, and one that stops moving ends. A lookup has a total, since a build waits on it
// for an answer it can do without.
const (
	// defaultStall is how long a transfer may move no byte.
	defaultStall = 10 * time.Second
	// defaultLookup is how long a question (the capabilities, a record lookup) may take.
	defaultLookup = 5 * time.Second
	// The last bytes of a body are read by the client long before a slow link has carried them:
	// up to bufferedMost of them wait in buffers no reader sees move. Once a body is read, the
	// answer has the stall bound and the time those bytes take at bufferedRate.
	bufferedMost = 4 << 20
	bufferedRate = 64 << 10 // bytes a second
	// slowWindow lookups that waited longer than the lookup bound together take the tier down as
	// a failure does: a service that answers every question slowly costs a build more than misses.
	slowWindow = 5
)

// stallError is a transfer that moved no byte for its bound.
type stallError struct{ after time.Duration }

func (e *stallError) Error() string { return "nothing moved for " + e.after.String() }

// watch ends a request's context when nothing has moved for a while.
type watch struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	stall  time.Duration
	mu     sync.Mutex
	timer  *time.Timer
	done   bool
}

func (b *Backend) watched(ctx context.Context) *watch {
	w := &watch{stall: b.cfg.Stall}
	w.ctx, w.cancel = context.WithCancelCause(ctx)
	w.timer = time.AfterFunc(w.stall, w.expired(w.stall))
	return w
}

func (w *watch) expired(after time.Duration) func() {
	return func() { w.cancel(&stallError{after: after}) }
}

// moved starts the bound again, longer by extra.
func (w *watch) moved(extra time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.done {
		return
	}
	w.timer.Stop()
	w.timer = time.AfterFunc(w.stall+extra, w.expired(w.stall+extra))
}

func (w *watch) end() {
	w.mu.Lock()
	w.done = true
	w.timer.Stop()
	w.mu.Unlock()
	w.cancel(nil)
}

// why is err, or the stall that ended the request.
func (w *watch) why(err error) error {
	if se, ok := context.Cause(w.ctx).(*stallError); ok && err != nil {
		return se
	}
	return err
}

// sending is body of size bytes, each read of which is movement.
func (w *watch) sending(body io.Reader, size int64) io.ReadCloser {
	return &sending{w: w, r: body, left: size, size: size}
}

type sending struct {
	w          *watch
	r          io.Reader
	left, size int64
}

func (s *sending) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	s.left -= int64(n)
	var extra time.Duration
	if s.left <= 0 {
		extra = time.Duration(min(s.size, bufferedMost)) * time.Second / bufferedRate
	}
	if n > 0 {
		s.w.moved(extra)
	}
	return n, err
}

// Close leaves the source open: its owner closes it, once the request has ended.
func (s *sending) Close() error { return nil }

// receiving is a response body whose every read that brings bytes is movement.
type receiving struct {
	w *watch
	r io.Reader
}

func (r *receiving) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		r.w.moved(0)
	}
	if err != nil && err != io.EOF {
		err = r.w.why(err)
	}
	return n, err
}

// waited counts one answered lookup's wait, and takes the tier down when the last few together
// waited longer than one may.
func (b *Backend) waited(d time.Duration) {
	b.mu.Lock()
	b.waits[b.nwaits%slowWindow] = d
	b.nwaits++
	var sum time.Duration
	for _, w := range b.waits {
		sum += w
	}
	slow := b.nwaits >= slowWindow && sum > b.cfg.Lookup
	if slow {
		b.waits, b.nwaits = [slowWindow]time.Duration{}, 0
	}
	b.mu.Unlock()
	if slow {
		_ = b.fail(fmt.Errorf("its last %d lookups took %s", slowWindow, sum.Round(time.Millisecond)))
	}
}
