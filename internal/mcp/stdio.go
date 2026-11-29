package mcp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
)

// Stdio framing bounds.
const (
	// MaxLine is the longest line read; a longer one ends the connection (the
	// peer is runaway, and a skipped line could be the answer a call waits on).
	MaxLine = 64 << 20
	// MaxInFlight is how many requests run at once; a line past it waits.
	MaxInFlight = 32
)

// ServeStdio serves one client over newline-delimited JSON-RPC on r and w,
// as `jk mcp` does when it serves directly: one JSON object per line, no raw
// newline inside one. project, when not empty, pins the session initialize
// opens to that project (its tools take no dir).
//
// Requests run concurrently: while a build waits, a ping or a second call
// answers at once. initialize is handled before the next line is read, so
// the session it opens carries every later request. A server request
// (elicitation/create) is written while its call is outstanding and the
// client's response on r goes back to it. ServeStdio returns at EOF once
// every request in flight has answered, or when ctx ends.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer, project string) error {
	pin := ""
	if strings.TrimSpace(project) != "" {
		abs, err := s.opt.ResolveDir(project)
		if err != nil {
			return fmt.Errorf("mcp: project %q: %w", project, err)
		}
		pin = abs
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	conn := &stdioConn{w: w, scope: newScope()}
	var wg sync.WaitGroup
	room := make(chan struct{}, MaxInFlight)
	defer func() {
		// No answer to a question can arrive any more; the calls still running
		// finish and answer, then the session ends.
		sess := conn.current()
		if sess != nil {
			sess.failPending()
		}
		wg.Wait()
		if sess != nil {
			s.sessions.close(sess.id)
		}
	}()
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := readLine(br)
		if len(bytes.TrimSpace(line)) > 0 {
			if herr := s.stdioLine(ctx, conn, pin, line, &wg, room); herr != nil {
				return herr
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

func (s *Server) stdioLine(ctx context.Context, conn *stdioConn, pin string, line []byte, wg *sync.WaitGroup, room chan struct{}) error {
	line = bytes.TrimSpace(line)
	ex := func() *exchange {
		sess := conn.current()
		rev := HTTPDefault
		if sess != nil {
			rev = sess.revision
		}
		return &exchange{session: sess, out: conn, pin: pin, scope: conn.scope, revision: rev}
	}
	m, perr := parseMessage(line)
	if line[0] != '{' || perr != nil {
		// Garbage, or a batch: answered in order, on this goroutine.
		conn.writeReply(s.handleBody(ctx, ex(), line))
		return nil
	}
	switch {
	case m.isResponse(), m.isNotification():
		// Responses go to the call waiting on them; notifications (a cancel)
		// are handled in arrival order.
		conn.writeReply(s.handleBody(ctx, ex(), line))
		return nil
	case m.Method == "initialize":
		e := ex()
		reply := s.handleBody(ctx, e, line)
		if e.opened != nil {
			if old := conn.swap(e.opened); old != nil {
				s.sessions.close(old.id)
			}
		}
		conn.writeReply(reply)
		return nil
	}
	select {
	case room <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	wg.Add(1)
	e := ex()
	go func() {
		defer wg.Done()
		defer func() { <-room }()
		if e.session != nil {
			e.session.callStarted()
			defer e.session.callEnded()
		}
		conn.writeReply(s.handleBody(ctx, e, line))
	}()
	return nil
}

// readLine reads one line, bounded by MaxLine.
func readLine(br *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		chunk, err := br.ReadSlice('\n')
		buf = append(buf, chunk...)
		if len(buf) > MaxLine {
			return nil, fmt.Errorf("mcp: line over %d bytes", MaxLine)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return buf, err
	}
}

// stdioConn is the write side of a stdio connection and its session.
type stdioConn struct {
	mu    sync.Mutex
	w     io.Writer
	sess  *Session
	scope *scope
}

func (c *stdioConn) current() *Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sess
}

func (c *stdioConn) swap(s *Session) *Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	old := c.sess
	c.sess = s
	return old
}

func (c *stdioConn) send(msg []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.w.Write(append(oneLine(msg), '\n')); err != nil {
		return err
	}
	return nil
}

func (c *stdioConn) writeReply(reply []byte) {
	if len(reply) > 0 {
		_ = c.send(reply)
	}
}

// oneLine drops raw line breaks, which JSON has only outside strings.
func oneLine(b []byte) []byte {
	if bytes.IndexByte(b, '\n') < 0 && bytes.IndexByte(b, '\r') < 0 {
		return b
	}
	b = bytes.ReplaceAll(b, []byte{'\r'}, nil)
	return bytes.ReplaceAll(b, []byte{'\n'}, nil)
}
