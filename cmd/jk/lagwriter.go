package main

import (
	"io"
	"sync"
	"time"
)

// lagWriter batches the lines of a -O jsonl stream into few writes: a replayed suite of 18,000
// cases was 18,000 write calls. What it holds goes out once it passes lagBytes, lagAfter after the
// first line it held (a reader following the stream sees each line within that), and at Drain.
type lagWriter struct {
	mu    sync.Mutex
	w     io.Writer
	buf   []byte
	timer *time.Timer
}

const (
	lagBytes = 64 << 10
	lagAfter = 10 * time.Millisecond
)

func newLagWriter(w io.Writer) *lagWriter { return &lagWriter{w: w} }

func (l *lagWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.buf = append(l.buf, p...)
	if len(l.buf) >= lagBytes {
		return len(p), l.drainLocked()
	}
	if l.timer == nil {
		l.timer = time.AfterFunc(lagAfter, l.Drain)
	}
	return len(p), nil
}

// Drain writes out what is held.
func (l *lagWriter) Drain() {
	l.mu.Lock()
	defer l.mu.Unlock()
	_ = l.drainLocked()
}

func (l *lagWriter) drainLocked() error {
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	if len(l.buf) == 0 {
		return nil
	}
	_, err := l.w.Write(l.buf)
	l.buf = l.buf[:0]
	return err
}
