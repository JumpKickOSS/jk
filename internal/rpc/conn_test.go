package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// pair connects two Conns over in-memory pipes.
func pair(t *testing.T, a, b Handler) (*Conn, *Conn) {
	t.Helper()
	ar, bw := io.Pipe() // b writes, a reads
	br, aw := io.Pipe() // a writes, b reads
	ca := NewConn(ar, aw, Options{Handler: a})
	cb := NewConn(br, bw, Options{Handler: b})
	t.Cleanup(func() {
		ca.Close()
		cb.Close()
		ca.Wait()
		cb.Wait()
	})
	return ca, cb
}

// rawPeer is a Conn whose peer is the test itself, speaking raw lines.
type rawPeer struct {
	conn *Conn
	in   *io.PipeWriter // what the test writes, the Conn reads
	out  *LineReader    // what the Conn writes
}

func newRawPeer(t *testing.T, h Handler, maxLine int) *rawPeer {
	t.Helper()
	cr, tw := io.Pipe()
	tr, cw := io.Pipe()
	c := NewConn(cr, cw, Options{Handler: h, MaxLine: maxLine})
	t.Cleanup(func() {
		c.Close()
		tw.Close()
		tr.Close()
		c.Wait()
	})
	return &rawPeer{conn: c, in: tw, out: NewLineReader(tr, 0)}
}

func (p *rawPeer) send(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(p.in, line+"\n"); err != nil {
		t.Fatalf("send: %v", err)
	}
}

func (p *rawPeer) recv(t *testing.T) map[string]any {
	t.Helper()
	type res struct {
		line []byte
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		l, err := p.out.ReadLine()
		ch <- res{append([]byte(nil), l...), err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			t.Fatalf("recv: %v", r.err)
		}
		var m map[string]any
		if err := json.Unmarshal(r.line, &m); err != nil {
			t.Fatalf("recv %q: %v", r.line, err)
		}
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("recv: timeout")
		return nil
	}
}

// RegisterFunc registers f for method.
func (m *Mux) RegisterFunc(method string, f HandlerFunc) { m.Register(method, f) }

func echoMux() *Mux {
	m := NewMux()
	m.Register("echo", Typed(func(ctx context.Context, p map[string]any) (map[string]any, error) { return p, nil }))
	m.Register("add", Typed(func(ctx context.Context, p [2]int) (int, error) { return p[0] + p[1], nil }))
	m.RegisterFunc("fail", func(ctx context.Context, req *Request) (any, error) {
		return nil, Errorf(CodeVersionSkew, "daemon is 9.9.9").WithData(map[string]string{"daemonVersion": "9.9.9"})
	})
	m.RegisterFunc("plain-error", func(ctx context.Context, req *Request) (any, error) {
		return nil, errors.New("boom")
	})
	m.RegisterFunc("panic", func(ctx context.Context, req *Request) (any, error) { panic("kaboom") })
	m.RegisterFunc("nil", func(ctx context.Context, req *Request) (any, error) { return nil, nil })
	return m
}

func TestCallResultsAndErrors(t *testing.T) {
	client, _ := pair(t, nil, echoMux())
	ctx := context.Background()

	tests := []struct {
		name     string
		method   string
		params   any
		want     string // result JSON
		wantCode Code   // 0: success
	}{
		{"echo object", "echo", map[string]any{"a": "b"}, `{"a":"b"}`, 0},
		{"typed params", "add", []int{2, 3}, `5`, 0},
		{"null result", "nil", nil, `null`, 0},
		{"jk error with data", "fail", nil, "", CodeVersionSkew},
		{"plain error is internal", "plain-error", nil, "", CodeInternalError},
		{"panic is internal", "panic", nil, "", CodeInternalError},
		{"unknown method", "nope", nil, "", CodeMethodNotFound},
		{"bad params", "add", "not an array", "", CodeInvalidParams},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got json.RawMessage
			err := client.Call(ctx, tt.method, tt.params, &got)
			if tt.wantCode != 0 {
				if !IsCode(err, tt.wantCode) {
					t.Fatalf("err = %v, want code %d", err, tt.wantCode)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Fatalf("result = %s, want %s", got, tt.want)
			}
		})
	}

	var e *Error
	err := client.Call(ctx, "fail", nil, nil)
	if !errors.As(err, &e) || string(e.Data) != `{"daemonVersion":"9.9.9"}` {
		t.Fatalf("error data = %v", err)
	}
}

func TestConcurrentCalls(t *testing.T) {
	m := NewMux()
	m.Register("slow-add", Typed(func(ctx context.Context, p [2]int) (int, error) {
		time.Sleep(time.Duration(p[0]%7) * time.Millisecond)
		return p[0] + p[1], nil
	}))
	client, _ := pair(t, nil, m)
	const n = 200
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			got, err := CallResult[int](context.Background(), client, "slow-add", [2]int{i, 1000})
			if err != nil {
				errs <- err
				return
			}
			if got != i+1000 {
				errs <- fmt.Errorf("call %d got %d", i, got)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestCancellationPropagates(t *testing.T) {
	started := make(chan struct{})
	sawCancel := make(chan error, 1)
	m := NewMux()
	m.RegisterFunc("block", func(ctx context.Context, req *Request) (any, error) {
		close(started)
		<-ctx.Done()
		sawCancel <- ctx.Err()
		return nil, ctx.Err()
	})
	m.Register("echo", echoMux().handlers["echo"])
	client, _ := pair(t, nil, m)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- client.Call(ctx, "block", nil, nil) }()
	<-started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Call err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Call did not return on cancel")
	}
	select {
	case err := <-sawCancel:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("handler saw %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("handler never saw $/cancel")
	}
	// The connection is still good, and the late cancelled response was dropped quietly.
	var got map[string]any
	if err := client.Call(context.Background(), "echo", map[string]any{"x": 1.0}, &got); err != nil || got["x"] != 1.0 {
		t.Fatalf("after cancel: %v %v", got, err)
	}
}

func TestCancelledHandlerAnswersRequestCancelled(t *testing.T) {
	p := newRawPeer(t, HandlerFunc(func(ctx context.Context, req *Request) (any, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}), 0)
	p.send(t, `{"jsonrpc":"2.0","id":"a1","method":"block"}`)
	p.send(t, `{"jsonrpc":"2.0","method":"$/cancel","params":{"id":"a1"}}`)
	m := p.recv(t)
	if m["id"] != "a1" || m["error"].(map[string]any)["code"] != float64(CodeRequestCancelled) {
		t.Fatalf("got %v", m)
	}
}

func TestDeadlineCallContext(t *testing.T) {
	m := NewMux()
	m.RegisterFunc("block", func(ctx context.Context, req *Request) (any, error) { <-ctx.Done(); return nil, ctx.Err() })
	client, _ := pair(t, nil, m)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := client.Call(ctx, "block", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if err := client.Call(ctx, "block", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expired ctx: err = %v", err)
	}
}

// The daemon calls the client back in the middle of the client's own request (an env ask).
func TestSymmetricCallBack(t *testing.T) {
	clientMux := NewMux()
	clientMux.Register("env/ask", Typed(func(ctx context.Context, p struct{ Names []string }) (map[string]string, error) {
		out := map[string]string{}
		for _, n := range p.Names {
			out[n] = "value-of-" + n
		}
		return out, nil
	}))
	daemonMux := NewMux()
	daemonMux.RegisterFunc("job/submit", func(ctx context.Context, req *Request) (any, error) {
		vars, err := CallResult[map[string]string](ctx, req.Conn(), "env/ask", map[string][]string{"names": {"HOME"}})
		if err != nil {
			return nil, err
		}
		return vars["HOME"], nil
	})
	client, _ := pair(t, clientMux, daemonMux)
	got, err := CallResult[string](context.Background(), client, "job/submit", nil)
	if err != nil || got != "value-of-HOME" {
		t.Fatalf("got %q, %v", got, err)
	}
}

// Events a handler sends before it returns all reach the caller, in order, before Call returns.
func TestStreamOrderedBeforeResponse(t *testing.T) {
	const n = 500
	var mu sync.Mutex
	var seen []int
	clientMux := NewMux()
	clientMux.Register("job/event", Notification(func(ctx context.Context, p struct{ Seq int }) {
		mu.Lock()
		seen = append(seen, p.Seq)
		mu.Unlock()
	}))
	daemonMux := NewMux()
	daemonMux.RegisterFunc("job/submit", func(ctx context.Context, req *Request) (any, error) {
		for i := 1; i <= n; i++ {
			if err := req.Conn().Notify(ctx, "job/event", map[string]int{"seq": i}); err != nil {
				return nil, err
			}
		}
		return "done", nil
	})
	client, _ := pair(t, clientMux, daemonMux)
	for round := 0; round < 3; round++ {
		mu.Lock()
		seen = nil
		mu.Unlock()
		if _, err := CallResult[string](context.Background(), client, "job/submit", nil); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		if len(seen) != n {
			t.Fatalf("round %d: saw %d events before the response, want %d", round, len(seen), n)
		}
		for i, s := range seen {
			if s != i+1 {
				t.Fatalf("event %d has seq %d", i, s)
			}
		}
		mu.Unlock()
	}
}

func TestOversizedLineIsFatal(t *testing.T) {
	p := newRawPeer(t, nil, 64)
	done := make(chan error, 1)
	go func() { done <- p.conn.Call(context.Background(), "x", nil, nil) }()
	p.recv(t) // the request reached us
	// The Conn gives up mid-line and closes the pipe, so this write may fail.
	go io.WriteString(p.in, `{"jsonrpc":"2.0","id":1,"result":"`+strings.Repeat("z", 100)+`"}`+"\n")
	select {
	case err := <-done:
		if !errors.Is(err, ErrClosed) || !errors.Is(err, ErrLineTooLong) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pending call not failed")
	}
	if !errors.Is(p.conn.Err(), ErrLineTooLong) {
		t.Fatalf("conn err = %v", p.conn.Err())
	}
}

func TestMalformedLines(t *testing.T) {
	p := newRawPeer(t, echoMux(), 0)
	tests := []struct {
		name string
		line string
		code Code
		id   any
	}{
		{"not json", `{"jsonrpc":"2.0",`, CodeParseError, nil},
		{"garbage", `hello`, CodeParseError, nil},
		{"json number", `42`, CodeInvalidRequest, nil},
		{"batch", `[{"jsonrpc":"2.0","id":1,"method":"echo"}]`, CodeInvalidRequest, nil},
		{"wrong version", `{"jsonrpc":"1.0","id":7,"method":"echo"}`, CodeInvalidRequest, 7.0},
		{"no method no result", `{"jsonrpc":"2.0","id":8}`, CodeInvalidRequest, 8.0},
		{"result and error", `{"jsonrpc":"2.0","id":9,"result":1,"error":{"code":1,"message":"x"}}`, CodeInvalidRequest, 9.0},
		{"null id request", `{"jsonrpc":"2.0","id":null,"method":"echo"}`, CodeInvalidRequest, nil},
		{"object id", `{"jsonrpc":"2.0","id":{},"method":"echo"}`, CodeInvalidRequest, nil},
		{"wrong field type", `{"jsonrpc":"2.0","id":3,"method":5}`, CodeInvalidRequest, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p.send(t, tt.line)
			m := p.recv(t)
			e, _ := m["error"].(map[string]any)
			if e == nil || e["code"] != float64(tt.code) {
				t.Fatalf("got %v, want code %d", m, tt.code)
			}
			if m["id"] != tt.id {
				t.Fatalf("id = %v, want %v", m["id"], tt.id)
			}
		})
	}
	// Still serving.
	p.send(t, `{"jsonrpc":"2.0","id":"after","method":"echo","params":{"ok":true}}`)
	m := p.recv(t)
	if m["id"] != "after" || m["result"].(map[string]any)["ok"] != true {
		t.Fatalf("after malformed lines: %v", m)
	}
}

func TestDuplicateInboundID(t *testing.T) {
	release := make(chan struct{})
	p := newRawPeer(t, HandlerFunc(func(ctx context.Context, req *Request) (any, error) {
		<-release
		return "ok", nil
	}), 0)
	p.send(t, `{"jsonrpc":"2.0","id":5,"method":"a"}`)
	p.send(t, `{"jsonrpc":"2.0","id":5,"method":"b"}`)
	m := p.recv(t)
	if m["error"].(map[string]any)["code"] != float64(CodeInvalidRequest) {
		t.Fatalf("got %v", m)
	}
	close(release)
	if m := p.recv(t); m["result"] != "ok" {
		t.Fatalf("got %v", m)
	}
}

func TestPeerCloseMidCall(t *testing.T) {
	started := make(chan struct{})
	m := NewMux()
	m.RegisterFunc("block", func(ctx context.Context, req *Request) (any, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	client, server := pair(t, nil, m)
	done := make(chan error, 1)
	go func() { done <- client.Call(context.Background(), "block", nil, nil) }()
	<-started
	server.Close()
	select {
	case err := <-done:
		if !errors.Is(err, ErrClosed) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Call did not fail on peer close")
	}
	<-client.Done()
	if err := client.Call(context.Background(), "x", nil, nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("call after close: %v", err)
	}
	if err := client.Notify(context.Background(), "x", nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("notify after close: %v", err)
	}
}

// TestHandlerSeesItsContextEndedWhenDoneCloses: a handler that wakes on the Conn's Done finds its
// own context already cancelled. The close is held between its two signals until the handler has
// woken on the first, so the order, not the scheduler, decides (JK-AMXFZ: Done first let jkd's
// submit return with its context still live). Nothing is claimed about a context.AfterFunc on that
// context: a cancel closes the context's Done before it starts its AfterFuncs, so a handler that
// returns and stops one can still win, and a caller that needs the effect does it itself on the
// way out (jkd's submit does).
func TestHandlerSeesItsContextEndedWhenDoneCloses(t *testing.T) {
	started, looked := make(chan struct{}), make(chan struct{})
	var seen error
	m := NewMux()
	m.RegisterFunc("follow", func(ctx context.Context, req *Request) (any, error) {
		close(started)
		select {
		case <-req.Conn().Done():
		case <-ctx.Done():
		}
		seen = ctx.Err()
		close(looked)
		return nil, ctx.Err()
	})
	client, server := pair(t, nil, m)
	// An atomic pointer: a Conn closing on another goroutine (this test's client side, as the
	// test ends) reads the hook while the cleanup clears it (CI run 47555318977: the race detector
	// failed the test on the plain variable).
	hook := func() {
		select {
		case <-looked:
		case <-time.After(5 * time.Second): // only if the first signal woke nothing
		}
	}
	testHookClosing.Store(&hook)
	t.Cleanup(func() { testHookClosing.Store(nil) })
	go func() { _ = client.Call(context.Background(), "follow", nil, nil) }()
	<-started
	server.Close()
	select {
	case <-looked:
	case <-time.After(5 * time.Second):
		t.Fatal("the handler never woke")
	}
	if seen == nil {
		t.Fatal("the handler saw Done with its context still live")
	}
}

func TestShutdownIsOrderly(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	m := NewMux()
	m.RegisterFunc("work", func(ctx context.Context, req *Request) (any, error) {
		close(started)
		<-release
		return "finished", nil
	})
	m.Register("echo", echoMux().handlers["echo"])
	client, server := pair(t, nil, m)

	first := make(chan error, 1)
	var result string
	go func() {
		var err error
		result, err = CallResult[string](context.Background(), client, "work", nil)
		first <- err
	}()
	<-started
	shut := make(chan error, 1)
	go func() { shut <- server.Shutdown(context.Background()) }()
	// Wait until Shutdown has begun refusing.
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := client.Call(context.Background(), "echo", nil, nil)
		if IsCode(err, CodeShuttingDown) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("new request not refused: %v", err)
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	if err := <-first; err != nil || result != "finished" {
		t.Fatalf("in-flight call: %q %v", result, err)
	}
	if err := <-shut; err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	<-client.Done()
}

func TestShutdownDeadlineCancelsHandlers(t *testing.T) {
	sawCancel := make(chan struct{})
	started := make(chan struct{})
	m := NewMux()
	m.RegisterFunc("stuck", func(ctx context.Context, req *Request) (any, error) {
		close(started)
		<-ctx.Done()
		close(sawCancel)
		return nil, ctx.Err()
	})
	client, server := pair(t, nil, m)
	go func() { _ = client.Call(context.Background(), "stuck", nil, nil) }()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := server.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Shutdown = %v", err)
	}
	select {
	case <-sawCancel:
	case <-time.After(5 * time.Second):
		t.Fatal("handler context not cancelled")
	}
}

func TestNotificationsUnknownAndPanicking(t *testing.T) {
	var got atomic.Int32
	m := NewMux()
	m.RegisterFunc("boom", func(ctx context.Context, req *Request) (any, error) { panic("x") })
	m.RegisterFunc("count", func(ctx context.Context, req *Request) (any, error) { got.Add(1); return nil, nil })
	m.Register("echo", echoMux().handlers["echo"])
	var protoErrs atomic.Int32
	ar, bw := io.Pipe()
	br, aw := io.Pipe()
	client := NewConn(ar, aw, Options{})
	server := NewConn(br, bw, Options{Handler: m, OnProtocolError: func([]byte, error) { protoErrs.Add(1) }})
	defer func() { client.Close(); server.Close(); client.Wait(); server.Wait() }()

	ctx := context.Background()
	for _, method := range []string{"unknown", "boom", "count", "count"} {
		if err := client.Notify(ctx, method, nil); err != nil {
			t.Fatal(err)
		}
	}
	// A request after the notifications is answered after they were handled (FIFO reads).
	if err := client.Call(ctx, "echo", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got.Load() != 2 {
		t.Fatalf("count notifications handled = %d", got.Load())
	}
	if protoErrs.Load() != 1 {
		t.Fatalf("panic reported %d times", protoErrs.Load())
	}
}

func TestNilHandlerAnswersMethodNotFound(t *testing.T) {
	client, _ := pair(t, nil, nil)
	if err := client.Call(context.Background(), "anything", nil, nil); !IsCode(err, CodeMethodNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestUnencodableParamsKeepConnection(t *testing.T) {
	client, _ := pair(t, nil, echoMux())
	if err := client.Call(context.Background(), "echo", map[string]any{"f": func() {}}, nil); err == nil || errors.Is(err, ErrClosed) {
		t.Fatalf("err = %v", err)
	}
	if err := client.Call(context.Background(), "echo", nil, nil); err != nil {
		t.Fatalf("connection broken by an encode error: %v", err)
	}
}

func TestErrorNamesAndCodes(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range Codes() {
		name := CodeName(c)
		if name == "" || seen[name] {
			t.Errorf("code %d has name %q", c, name)
		}
		seen[name] = true
		if c >= -32099 && c <= -32000 {
			continue
		}
		switch c {
		case CodeParseError, CodeInvalidRequest, CodeMethodNotFound, CodeInvalidParams, CodeInternalError, CodeRequestCancelled:
		default:
			t.Errorf("code %d is outside the standard codes and the jk range", c)
		}
	}
	if s := Errorf(CodeDisk, "low").Error(); !strings.Contains(s, "disk") {
		t.Errorf("Error() = %q", s)
	}
}
