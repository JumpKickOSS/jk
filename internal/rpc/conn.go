package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"strconv"
	"sync"
	"sync/atomic"
)

// Request is an inbound request or notification as a handler sees it.
type Request struct {
	// ID is the request's id as the peer wrote it; empty for a notification.
	ID     json.RawMessage
	Method string
	Params json.RawMessage
	conn   *Conn
}

// IsNotification reports whether the message expects no response.
func (r *Request) IsNotification() bool { return len(r.ID) == 0 }

// Conn is the connection the request arrived on, for calling or notifying the peer back.
func (r *Request) Conn() *Conn { return r.conn }

// Decode unmarshals the params into v. A failure is an *Error with CodeInvalidParams, ready to
// return from the handler. Absent params decode as JSON null (v is left unchanged).
func (r *Request) Decode(v any) error {
	p := r.Params
	if len(p) == 0 {
		p = nullID
	}
	if err := json.Unmarshal(p, v); err != nil {
		return Errorf(CodeInvalidParams, "%s: %v", r.Method, err)
	}
	return nil
}

// Handler serves inbound requests and notifications. For a notification the result is ignored.
type Handler interface {
	Handle(ctx context.Context, req *Request) (result any, err error)
}

// HandlerFunc adapts a function to Handler.
type HandlerFunc func(ctx context.Context, req *Request) (any, error)

// Handle calls f.
func (f HandlerFunc) Handle(ctx context.Context, req *Request) (any, error) { return f(ctx, req) }

// Options configure a Conn.
type Options struct {
	// Handler serves the peer's requests and notifications. Nil answers every request with
	// CodeMethodNotFound and drops every notification.
	Handler Handler
	// MaxLine bounds an inbound line; zero means DefaultMaxLine.
	MaxLine int
	// Closer is closed by Close, to unblock the reader (typically the socket or pipe). Nil when
	// the reader is an io.Closer is taken to mean that reader, and the writer too if it is one.
	Closer io.Closer
	// OnProtocolError, when set, is told of every inbound line that was not a valid message.
	OnProtocolError func(line []byte, err error)
}

// Conn is one JSON-RPC connection. See the package documentation for its guarantees.
type Conn struct {
	opts   Options
	lr     *LineReader
	lw     *LineWriter
	closer []io.Closer

	nextID atomic.Int64

	mu       sync.Mutex
	pending  map[string]chan *wireMsg
	inbound  map[string]context.CancelFunc
	stopping bool // Shutdown began: refuse new inbound requests
	closed   bool
	err      error // why the Conn closed

	baseCtx    context.Context
	baseCancel context.CancelFunc
	handlers   sync.WaitGroup
	done       chan struct{} // closed when the Conn is closed
	readDone   chan struct{} // closed when the read loop has returned
}

// NewConn starts a Conn reading r and writing w. It serves the peer at once, so opts.Handler must
// be ready.
func NewConn(r io.Reader, w io.Writer, opts Options) *Conn {
	c := &Conn{
		opts:     opts,
		lr:       NewLineReader(r, opts.MaxLine),
		lw:       NewLineWriter(w),
		pending:  map[string]chan *wireMsg{},
		inbound:  map[string]context.CancelFunc{},
		done:     make(chan struct{}),
		readDone: make(chan struct{}),
	}
	if opts.Closer != nil {
		c.closer = []io.Closer{opts.Closer}
	} else {
		if rc, ok := r.(io.Closer); ok {
			c.closer = append(c.closer, rc)
		}
		if wc, ok := w.(io.Closer); ok { // closing one object twice is harmless
			c.closer = append(c.closer, wc)
		}
	}
	c.baseCtx, c.baseCancel = context.WithCancel(context.Background())
	go c.readLoop()
	return c
}

// Done is closed when the Conn has closed, by either side.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err is why the Conn closed (wrapping ErrClosed), or nil while it is open.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Call sends a request and waits for its response, decoding the result into result (unless
// result is nil). An error response is returned as *Error. When ctx ends first, Call sends
// "$/cancel" for the request and returns ctx.Err().
func (c *Conn) Call(ctx context.Context, method string, params, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id := c.nextID.Add(1)
	key := strconv.FormatInt(id, 10)
	ch := make(chan *wireMsg, 1)

	c.mu.Lock()
	if c.closed {
		err := c.err
		c.mu.Unlock()
		return err
	}
	c.pending[key] = ch
	c.mu.Unlock()

	if err := c.write(outRequest{JSONRPC: Version, ID: id, Method: method, Params: params}); err != nil {
		c.forget(key)
		return err
	}

	select {
	case m := <-ch:
		return decodeResponse(m, result)
	case <-ctx.Done():
		c.forget(key)
		select {
		case m := <-ch: // the response won the race after all
			return decodeResponse(m, result)
		default:
		}
		_ = c.Notify(context.Background(), CancelMethod, CancelParams{ID: json.RawMessage(key)})
		return ctx.Err()
	case <-c.done:
		select {
		case m := <-ch:
			return decodeResponse(m, result)
		default:
		}
		return c.Err()
	}
}

func decodeResponse(m *wireMsg, result any) error {
	if m.Error != nil {
		return m.Error
	}
	if result == nil {
		return nil
	}
	if err := json.Unmarshal(m.Result, result); err != nil {
		return fmt.Errorf("rpc: decode result: %w", err)
	}
	return nil
}

func (c *Conn) forget(key string) {
	c.mu.Lock()
	delete(c.pending, key)
	c.mu.Unlock()
}

// Notify sends a notification. It returns once the line is written; ctx is checked first.
func (c *Conn) Notify(ctx context.Context, method string, params any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.write(outNotification{JSONRPC: Version, Method: method, Params: params})
}

// NotifyBatch sends one notification of method per params, in order and in one write: each of
// params is a compact JSON value (no newline), sent as it is. A stream of many small events costs
// one system call per batch, not per event, and none is encoded again.
func (c *Conn) NotifyBatch(method string, params []json.RawMessage) error {
	if len(params) == 0 {
		return nil
	}
	head, _ := json.Marshal(method)
	prefix := append(append([]byte(`{"jsonrpc":"2.0","method":`), head...), `,"params":`...)
	n := 0
	for _, p := range params {
		n += len(prefix) + len(p) + 2
	}
	buf := make([]byte, 0, n)
	for _, p := range params {
		if bytes.IndexByte(p, '\n') >= 0 {
			return fmt.Errorf("rpc: encode: a %s notification's params hold a newline", method)
		}
		buf = append(append(append(buf, prefix...), p...), '}', '\n')
	}
	c.mu.Lock()
	closed, cerr := c.closed, c.err
	c.mu.Unlock()
	if closed {
		return cerr
	}
	if err := c.lw.WriteLines(buf); err != nil {
		c.closeWith(fmt.Errorf("%w: write: %w", ErrClosed, err))
		return c.Err()
	}
	return nil
}

func (c *Conn) write(v any) error {
	c.mu.Lock()
	closed, cerr := c.closed, c.err
	c.mu.Unlock()
	if closed {
		return cerr
	}
	if err := c.lw.WriteValue(v); err != nil {
		var ute *json.UnsupportedTypeError
		var uve *json.UnsupportedValueError
		var me *json.MarshalerError
		if errors.As(err, &ute) || errors.As(err, &uve) || errors.As(err, &me) {
			return fmt.Errorf("rpc: encode: %w", err)
		}
		c.closeWith(fmt.Errorf("%w: write: %w", ErrClosed, err))
		return c.Err()
	}
	return nil
}

// Close closes the Conn at once: pending calls fail, handler contexts are cancelled, the
// underlying closer is closed. It is safe to call more than once.
func (c *Conn) Close() error {
	c.closeWith(ErrClosed)
	return nil
}

// Shutdown closes the Conn in order: new inbound requests are refused with CodeShuttingDown,
// in-flight handlers run until they answer or ctx ends (then their contexts are cancelled), and
// the Conn closes. It returns ctx.Err() if the handlers did not finish in time.
func (c *Conn) Shutdown(ctx context.Context) error {
	c.mu.Lock()
	c.stopping = true
	c.mu.Unlock()
	finished := make(chan struct{})
	go func() { c.handlers.Wait(); close(finished) }()
	var err error
	select {
	case <-finished:
	case <-ctx.Done():
		err = ctx.Err()
	case <-c.done:
	}
	c.closeWith(ErrClosed)
	return err
}

// Wait blocks until the Conn is closed and its read loop and handlers have returned.
func (c *Conn) Wait() {
	<-c.done
	<-c.readDone
	c.handlers.Wait()
}

// testHookClosing, when set by a test, runs in closeWith between its two signals: the handlers'
// contexts cancelled and Done closed.
var testHookClosing atomic.Pointer[func()]

func (c *Conn) closeWith(cause error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	if !errors.Is(cause, ErrClosed) {
		cause = fmt.Errorf("%w: %w", ErrClosed, cause)
	}
	c.err = cause
	c.pending = map[string]chan *wireMsg{}
	c.mu.Unlock()
	// Handlers' contexts end before Done closes: a handler that sees Done has its context
	// cancelled already. The other order let a handler that waited on Done return with its context
	// still live and stop the AfterFunc that was to end its job, on a loaded machine (JK-AMXFZ).
	// An AfterFunc on the context is still not sure to run before a handler that returns stops
	// it (a cancel closes the context's Done before it starts its AfterFuncs): a handler that needs
	// the effect does it itself on its way out.
	c.baseCancel()
	if hook := testHookClosing.Load(); hook != nil {
		(*hook)()
	}
	close(c.done)
	for _, cl := range c.closer {
		_ = cl.Close()
	}
}

func (c *Conn) readLoop() {
	defer close(c.readDone)
	for {
		line, err := c.lr.ReadLine()
		if err != nil {
			switch {
			case errors.Is(err, io.EOF):
				c.closeWith(fmt.Errorf("%w: peer closed", ErrClosed))
			case errors.Is(err, ErrLineTooLong):
				c.protocolError(nil, err)
				c.closeWith(fmt.Errorf("%w: %w", ErrClosed, err))
			default:
				c.closeWith(fmt.Errorf("%w: read: %w", ErrClosed, err))
			}
			return
		}
		select {
		case <-c.done:
			return
		default:
		}
		c.dispatch(line)
	}
}

func (c *Conn) protocolError(line []byte, err error) {
	if c.opts.OnProtocolError != nil {
		c.opts.OnProtocolError(line, err)
	}
}

func (c *Conn) dispatch(line []byte) {
	var m wireMsg
	if line[0] != '{' {
		code, what := CodeParseError, "not a JSON object"
		if line[0] == '[' {
			code, what = CodeInvalidRequest, "batches are not supported"
		} else if json.Valid(line) {
			code = CodeInvalidRequest
		}
		c.protocolError(line, errors.New(what))
		_ = c.write(outError{JSONRPC: Version, ID: nullID, Error: Errorf(code, "%s", what)})
		return
	}
	if err := json.Unmarshal(line, &m); err != nil {
		var se *json.SyntaxError
		code := CodeInvalidRequest
		if errors.As(err, &se) || !json.Valid(line) {
			code = CodeParseError
		}
		c.protocolError(line, err)
		_ = c.write(outError{JSONRPC: Version, ID: nullID, Error: Errorf(code, "%v", err)})
		return
	}
	switch m.kind() {
	case kindResponse:
		c.mu.Lock()
		key := idKey(m.ID)
		ch, ok := c.pending[key]
		delete(c.pending, key)
		c.mu.Unlock()
		if ok {
			ch <- &m
		}
		// A response nobody waits for (a cancelled call's late answer) is dropped.
	case kindNotification:
		if m.Method == CancelMethod {
			var p CancelParams
			if json.Unmarshal(m.Params, &p) == nil && len(p.ID) > 0 {
				c.mu.Lock()
				cancel := c.inbound[idKey(p.ID)]
				c.mu.Unlock()
				if cancel != nil {
					cancel()
				}
			}
			return
		}
		c.serveNotification(&m)
	case kindRequest:
		c.serveRequest(&m)
	default:
		c.protocolError(line, errors.New("not a JSON-RPC 2.0 message"))
		id := nullID
		if validID(m.ID) {
			id = m.ID
		}
		_ = c.write(outError{JSONRPC: Version, ID: id, Error: Errorf(CodeInvalidRequest, "not a JSON-RPC 2.0 message")})
	}
}

func (c *Conn) serveNotification(m *wireMsg) {
	if c.opts.Handler == nil {
		return
	}
	req := &Request{Method: m.Method, Params: m.Params, conn: c}
	func() {
		defer func() {
			if r := recover(); r != nil {
				c.protocolError(nil, fmt.Errorf("notification %s handler panic: %v", m.Method, r))
			}
		}()
		_, _ = c.opts.Handler.Handle(c.baseCtx, req)
	}()
}

func (c *Conn) serveRequest(m *wireMsg) {
	key := idKey(m.ID)
	c.mu.Lock()
	if c.stopping {
		c.mu.Unlock()
		_ = c.write(outError{JSONRPC: Version, ID: m.ID, Error: Errorf(CodeShuttingDown, "connection is shutting down")})
		return
	}
	if _, dup := c.inbound[key]; dup {
		c.mu.Unlock()
		_ = c.write(outError{JSONRPC: Version, ID: m.ID, Error: Errorf(CodeInvalidRequest, "duplicate request id %s", key)})
		return
	}
	ctx, cancel := context.WithCancel(c.baseCtx)
	c.inbound[key] = cancel
	c.handlers.Add(1)
	c.mu.Unlock()

	req := &Request{ID: m.ID, Method: m.Method, Params: m.Params, conn: c}
	go func() {
		defer c.handlers.Done()
		result, err := c.call(ctx, req)
		c.mu.Lock()
		delete(c.inbound, key)
		c.mu.Unlock()
		cancel()
		if err != nil {
			_ = c.write(outError{JSONRPC: Version, ID: req.ID, Error: toError(ctx, err)})
			return
		}
		if werr := c.write(outResult{JSONRPC: Version, ID: req.ID, Result: result}); werr != nil && !errors.Is(werr, ErrClosed) {
			// The result could not be encoded: say so rather than leave the caller waiting.
			_ = c.write(outError{JSONRPC: Version, ID: req.ID, Error: Errorf(CodeInternalError, "%v", werr)})
		}
	}()
}

func (c *Conn) call(ctx context.Context, req *Request) (result any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = Errorf(CodeInternalError, "%s: handler panic: %v", req.Method, r)
			c.protocolError(nil, fmt.Errorf("%w\n%s", err, debug.Stack()))
		}
	}()
	if c.opts.Handler == nil {
		return nil, Errorf(CodeMethodNotFound, "method not found: %s", req.Method)
	}
	return c.opts.Handler.Handle(ctx, req)
}

func toError(ctx context.Context, err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	if errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return Errorf(CodeRequestCancelled, "request cancelled")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return Errorf(CodeDeadline, "%v", err)
	}
	return Errorf(CodeInternalError, "%v", err)
}
