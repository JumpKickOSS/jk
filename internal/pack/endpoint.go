package pack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// peerSpec is a pack host or worker to start: a process (argv) or an in-process Serve.
type peerSpec struct {
	label   string
	serve   Serve
	argv    []string
	env     []string
	dir     string
	memory  int64
	onStart func(pid int)
	// killOf says who killed the process, asked once as it ends (proc.Containment.MemoryKillOf).
	killOf func(*proc.Exit) proc.MemoryKill
	onLine func(line string) // lines of its stdout and stderr, besides the tail
	tap    Tap
	// register adds the methods jkd serves this peer (fetch/get, fetch/put) to its mux.
	register func(*rpc.Mux)
}

// endpoint is a started peer with its JSON-RPC connection. Process and in-process peers look the
// same from here on.
type endpoint struct {
	label string
	argv  []string
	conn  *rpc.Conn
	pid   int
	p     *proc.Process
	stop  func()
	done  chan struct{} // closed once the peer is gone and how it ended is known

	mu     sync.Mutex
	ended  string // how it ended, once done
	exit   *proc.Exit
	kill   proc.MemoryKill
	tail   []string
	spoke  bool // it wrote to its channel: it had started
	closed bool // we closed it on purpose
}

const tailLines = 20

func (e *endpoint) addLine(line string) {
	e.mu.Lock()
	e.tail = append(e.tail, line)
	if len(e.tail) > tailLines {
		e.tail = e.tail[len(e.tail)-tailLines:]
	}
	e.mu.Unlock()
}

// startEndpoint starts spec and serves handler on its connection.
func startEndpoint(spec peerSpec, handler rpc.Handler, logf func(string, ...any)) (*endpoint, error) {
	e := &endpoint{label: spec.label, argv: spec.argv, done: make(chan struct{})}
	opts := rpc.Options{Handler: handler, OnProtocolError: func(line []byte, err error) {
		logf("%s: not a protocol line (%v): %.200s", spec.label, err, line)
	}}
	if spec.serve != nil {
		a, b := net.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		opts.Closer = a
		var r io.Reader = a
		var w io.Writer = a
		if spec.tap != nil {
			r = &tapReader{r: a, f: func(l []byte) { spec.tap(spec.label, false, l) }}
			w = tapWriter{w: a, f: func(l []byte) { spec.tap(spec.label, true, l) }}
		}
		e.conn = rpc.NewConn(r, w, opts)
		e.stop = func() { _ = e.conn.Close(); cancel() }
		go func() {
			err := runServe(ctx, spec.serve, b)
			_ = b.Close()
			cancel()
			_ = e.conn.Close()
			e.finish(describeServe(err))
		}()
		return e, nil
	}

	ch, err := proc.NewChannel()
	if err != nil {
		return nil, err
	}
	in, out := ch.Names()
	env := spec.env
	if env == nil {
		env = os.Environ()
	}
	env = append(slices.Clip(env), protocol.ChannelInEnv+"="+in, protocol.ChannelOutEnv+"="+out)
	// Neither standard stream of the peer is the protocol's: what it, a library in it or a process
	// it starts prints is its log, and there is nothing to read.
	said := func(line string) {
		e.addLine(truncateLine(line))
		if spec.onLine != nil {
			spec.onLine(line)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	p, err := proc.Start(ctx, proc.Spec{
		Argv:        spec.argv,
		Env:         env,
		Dir:         spec.dir,
		Label:       spec.label,
		MemoryBytes: spec.memory,
		Channel:     ch,
		Stdout:      said,
		Stderr:      said,
		StopGrace:   2 * time.Second,
		OnStart:     spec.onStart,
	})
	if err != nil {
		cancel()
		_ = ch.Close()
		return nil, fmt.Errorf("start %s: %w", spec.label, err)
	}
	e.p, e.pid = p, p.PID()
	opts.Closer = channelCloser{ch}
	var r io.Reader = spokeReader{ch, e}
	var w io.Writer = ch
	if spec.tap != nil {
		r = &tapReader{r: r, f: func(l []byte) { spec.tap(spec.label, false, l) }}
		w = tapWriter{w: ch, f: func(l []byte) { spec.tap(spec.label, true, l) }}
	}
	e.conn = rpc.NewConn(r, w, opts)
	// The stop ends the process tree whatever the connection's close does: on Windows closing the
	// channel can wait for a write pending on it, and the cancel that is to end that write can
	// miss it, so a peer that does not read held a stop for ever (JK-KKGTF). Once the tree is
	// gone the pipe has no reader and the write fails, so the close ends then; a reader that
	// escaped the job is waited on for stopCloseWait at most.
	e.stop = func() {
		closed := e.closeConn()
		p.Stop(2 * time.Second)
		cancel()
		select {
		case <-closed:
		case <-time.After(stopCloseWait):
			logf("%s: its connection did not close within %s of its process ending; left to close", spec.label, stopCloseWait)
		}
	}
	go func() {
		exit, werr := p.Wait()
		// What it wrote before it ended is still read: the connection ends at the end of it, unless
		// something the peer started holds the channel open.
		select {
		case <-e.conn.Done():
		case <-time.After(proc.DefaultDrainGrace):
		}
		_ = e.conn.Close()
		cancel()
		var kill proc.MemoryKill
		if spec.killOf != nil {
			kill = spec.killOf(exit)
		}
		e.mu.Lock()
		e.exit, e.kill = exit, kill
		e.mu.Unlock()
		e.finish(describeExit(exit, kill, werr))
	}()
	return e, nil
}

func runServe(ctx context.Context, serve Serve, rwc io.ReadWriteCloser) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return serve(ctx, rwc)
}

func (e *endpoint) finish(how string) {
	e.mu.Lock()
	e.ended = how
	e.mu.Unlock()
	close(e.done)
}

// alive reports whether the peer still runs and its connection is open.
func (e *endpoint) alive() bool {
	select {
	case <-e.done:
		return false
	case <-e.conn.Done():
		return false
	default:
		return true
	}
}

func (e *endpoint) wasClosed() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closed
}

// close stops the peer at once. A peer already gone was not closed on purpose: closing it now
// (the host's reap) ends nothing, and how it ended still says whether it died of memory.
func (e *endpoint) close() {
	e.mu.Lock()
	select {
	case <-e.done:
	default:
		e.closed = true
	}
	e.mu.Unlock()
	e.stop()
}

// shutdown asks the peer to finish (method, answered), then stops it; at most grace in all.
func (e *endpoint) shutdown(method string, grace time.Duration) {
	if e.alive() {
		ctx, cancel := context.WithTimeout(context.Background(), grace)
		err := e.conn.Call(ctx, method, nil, nil)
		e.mu.Lock()
		e.closed = true
		e.mu.Unlock()
		// The answer is the peer's last word: end-of-input on its channel lets a reader blocked
		// there return, so it can exit on its own within the grace. The close is not waited on
		// (closeConn); the stop below ends the peer if it does not.
		e.closeConn()
		if err == nil {
			select {
			case <-e.done:
			case <-ctx.Done():
			}
		}
		cancel()
	}
	e.close()
	<-e.done
}

// gone describes how the peer ended, waiting briefly for the exit to be known, with the last
// lines it wrote outside the protocol. One that never started for a path its system's encoding
// cannot spell (jk's home under a folder named with other letters) says that and the way out.
func (e *endpoint) gone() string {
	select {
	case <-e.done:
	case <-time.After(3 * time.Second):
		return "stopped answering"
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.ended
	if len(e.tail) > 0 {
		n := len(e.tail)
		if n > 5 {
			n = 5
		}
		s += "; last lines: " + strings.Join(e.tail[len(e.tail)-n:], " | ")
	}
	if e.p != nil && !e.spoke {
		if a := proc.UnreadableArg(e.argv); a != "" {
			s += fmt.Sprintf(" (it cannot read %s, which has letters this system's encoding lacks: set JK_HOME to a folder without them)", a)
		}
	}
	return s
}

// memoryDeath reads how the peer, gone, died by spec (readMemoryDeath). One we closed on purpose
// did not die of memory.
func (e *endpoint) memoryDeath(spec *protocol.OutOfMemory) memoryDeath {
	select {
	case <-e.done:
	case <-time.After(3 * time.Second):
		return memoryDeath{}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return memoryDeath{}
	}
	return readMemoryDeath(spec, e.exit, e.kill, e.tail)
}

// truncateLine bounds a line kept in a tail.
func truncateLine(line string) string {
	const most = 512
	if len(line) > most {
		return line[:most]
	}
	return line
}

func describeExit(x *proc.Exit, kill proc.MemoryKill, err error) string {
	switch {
	case err != nil:
		return "failed: " + err.Error()
	case x == nil:
		return "exited"
	case kill.Cause != proc.KillUnknown:
		return kill.String()
	case x.Signal != "":
		return "was " + x.Signal
	default:
		return fmt.Sprintf("exited with code %d", x.Code)
	}
}

func describeServe(err error) string {
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe) ||
		errors.Is(err, rpc.ErrClosed) || errors.Is(err, context.Canceled) {
		return "returned"
	}
	return "returned an error: " + err.Error()
}

// stopCloseWait bounds how long a stop waits for the connection's close once the process is gone.
const stopCloseWait = 5 * time.Second

// closeConn closes the connection without waiting on it; the channel is closed when the close
// has returned. Closing a process peer's channel can wait on a write pending on it (stop).
func (e *endpoint) closeConn() <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = e.conn.Close()
	}()
	return done
}

// channelCloser closes a process peer's channel; testHookChannelClose, when a test sets it, runs
// first (a close that blocks, as one does while a write to a peer that does not read is pending).
type channelCloser struct{ c *proc.Channel }

var testHookChannelClose atomic.Pointer[func()]

func (c channelCloser) Close() error {
	if hook := testHookChannelClose.Load(); hook != nil {
		(*hook)()
	}
	return c.c.Close()
}

// spokeReader notes that the peer wrote to its channel: it had started.
type spokeReader struct {
	r io.Reader
	e *endpoint
}

func (s spokeReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if n > 0 {
		s.e.mu.Lock()
		s.e.spoke = true
		s.e.mu.Unlock()
	}
	return n, err
}

// Tap sees every line on a pack host's or worker's connection: peer is its label ("pack host
// acme", "worker acme/compile"), fromJkd says which way the line went. The line has no line end
// and must not be kept past the call.
type Tap func(peer string, fromJkd bool, line []byte)

// tapWriter hands each written line to f (rpc writes one whole line per Write).
type tapWriter struct {
	w io.Writer
	f func([]byte)
}

func (t tapWriter) Write(p []byte) (int, error) {
	t.f(bytes.TrimRight(p, "\r\n"))
	return t.w.Write(p)
}

// tapReader hands each line read through it to f.
type tapReader struct {
	r   io.Reader
	f   func([]byte)
	buf []byte
}

func (t *tapReader) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	t.buf = append(t.buf, p[:n]...)
	for {
		i := bytes.IndexByte(t.buf, '\n')
		if i < 0 {
			break
		}
		t.f(bytes.TrimRight(t.buf[:i], "\r"))
		t.buf = t.buf[i+1:]
	}
	return n, err
}
