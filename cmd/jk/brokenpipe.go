package main

import (
	"io"
	"sync"
)

// keepWriting is a stream a job's rendering writes through: once a write fails (the reader of a
// pipe went away, as in `jk build | head`), it stops writing and reports every later write done.
// The build an agent asked for is not the pipe's to cancel: jk keeps following the job, so the
// daemon records it in full, and exits with the build's status.
type keepWriting struct {
	mu     sync.Mutex
	w      io.Writer
	broken bool
}

func (k *keepWriting) Write(p []byte) (int, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.broken {
		if _, err := k.w.Write(p); err != nil {
			k.broken = true
		}
	}
	return len(p), nil
}

// survivePipeClose makes the client's streams outlive their readers until the returned func is
// called: a failed write stops that stream instead of failing the command, and a broken pipe is
// an error the write returns, not a signal that ends the process (c.pipes).
func (c *client) survivePipeClose() (restore func()) {
	stop := func() {}
	if c.pipes != nil {
		stop = c.pipes()
	}
	out, errw := c.stdout, c.stderr
	c.stdout, c.stderr = &keepWriting{w: out}, &keepWriting{w: errw}
	return func() {
		c.stdout, c.stderr = out, errw
		stop()
	}
}
