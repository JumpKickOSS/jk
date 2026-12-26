// Package mcptest is a scripted MCP client for tests: the same calls over
// Streamable HTTP (an http.Handler behind an httptest server) and over
// newline-delimited stdio (a pair of pipes), so one script exercises both
// transports. It answers the server's requests (elicitation/create) through
// [Client.Answer] and collects every notification on [Client.Notes].
package mcptest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Message is one JSON-RPC message the server sent.
type Message struct {
	Raw    json.RawMessage
	ID     json.RawMessage
	Method string
	Params map[string]any
	Result json.RawMessage
	Error  *RPCError
}

// RPCError is a response's error object.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// IsResponse reports whether m answers a request.
func (m Message) IsResponse() bool { return m.Method == "" && (m.Result != nil || m.Error != nil) }

// IsRequest reports whether m is a request the server sent the client.
func (m Message) IsRequest() bool { return m.Method != "" && m.ID != nil }

// ResultMap is the result decoded as an object.
func (m Message) ResultMap() map[string]any {
	var out map[string]any
	_ = json.Unmarshal(m.Result, &out)
	return out
}

func parse(raw []byte) (Message, error) {
	var w struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params map[string]any  `json:"params"`
		Result json.RawMessage `json:"result"`
		Error  *RPCError       `json:"error"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return Message{}, fmt.Errorf("server sent non-JSON %q: %w", raw, err)
	}
	return Message{Raw: append(json.RawMessage(nil), raw...), ID: w.ID, Method: w.Method, Params: w.Params,
		Result: w.Result, Error: w.Error}, nil
}

// ToolResult is a tools/call answer.
type ToolResult struct {
	Text       string
	IsError    bool
	Structured json.RawMessage
	// Err is a protocol error instead of a result.
	Err *RPCError
	Msg Message
}

// Client is a scripted MCP client.
type Client struct {
	t  testing.TB
	tr transport
	id atomic.Int64
	// Notes receives every notification the server sends, in order.
	Notes chan Message
	// Requests receives every request the server sends, after Answer saw it.
	Requests chan Message
	// Answer answers a server request; ok false leaves it unanswered.
	Answer func(Message) (result any, ok bool)
}

type transport interface {
	roundTrip(ctx context.Context, key string, msg []byte) (Message, error)
	send(msg []byte) error
	close()
}

func newClient(t testing.TB) *Client {
	return &Client{t: t, Notes: make(chan Message, 1024), Requests: make(chan Message, 64)}
}

// serverMessage handles a message the server sent that is not the response
// being waited for.
func (c *Client) serverMessage(m Message) {
	switch {
	case m.IsRequest():
		var res any
		ok := false
		if c.Answer != nil {
			res, ok = c.Answer(m)
		}
		select {
		case c.Requests <- m:
		default:
		}
		if ok {
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": res})
			if err := c.tr.send(b); err != nil {
				c.t.Errorf("answering %s: %v", m.Method, err)
			}
		}
	case m.Method != "":
		select {
		case c.Notes <- m:
		default:
			c.t.Errorf("notification buffer full; dropped %s", m.Raw)
		}
	}
}

// Close ends the client's transport.
func (c *Client) Close() { c.tr.close() }

func key(id json.RawMessage) string { return strings.TrimSpace(string(id)) }

// Request sends a request and waits for its response.
func (c *Client) Request(method string, params any) Message {
	c.t.Helper()
	return c.Go(method, params).Wait(c.t)
}

// Pending is a request in flight.
type Pending struct {
	ID   int64
	done chan struct{}
	msg  Message
	err  error
}

// hungAfter ends a wait whose event never came: a backstop for a hung server, never a bound on how
// long an answer may take on a loaded machine.
const hungAfter = 5 * time.Minute

// Wait waits for the response.
func (p *Pending) Wait(t testing.TB) Message {
	t.Helper()
	select {
	case <-p.done:
	case <-time.After(hungAfter):
		t.Fatalf("no response to request %d after %s: hung", p.ID, hungAfter)
	}
	if p.err != nil {
		t.Fatalf("request %d: %v", p.ID, p.err)
	}
	return p.msg
}

// Done is closed when the response has arrived.
func (p *Pending) Done() <-chan struct{} { return p.done }

// Go sends a request without waiting.
func (c *Client) Go(method string, params any) *Pending {
	id := c.id.Add(1)
	msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	b, _ := json.Marshal(msg)
	p := &Pending{ID: id, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		p.msg, p.err = c.tr.roundTrip(context.Background(), strconv.FormatInt(id, 10), b)
	}()
	return p
}

// Notify sends a notification.
func (c *Client) Notify(method string, params any) {
	c.t.Helper()
	msg := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		msg["params"] = params
	}
	b, _ := json.Marshal(msg)
	if err := c.tr.send(b); err != nil {
		c.t.Fatalf("notify %s: %v", method, err)
	}
}

// Initialize sends initialize (protocolVersion, capabilities and clientInfo
// default to the latest revision, no capabilities, "mcptest") and then
// notifications/initialized.
func (c *Client) Initialize(params map[string]any) Message {
	c.t.Helper()
	p := map[string]any{"protocolVersion": "2025-11-25", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "mcptest"}}
	for k, v := range params {
		p[k] = v
	}
	m := c.Request("initialize", p)
	if m.Error == nil {
		c.Notify("notifications/initialized", nil)
	}
	return m
}

// Tool calls a tool and waits.
func (c *Client) Tool(name string, args map[string]any) ToolResult {
	c.t.Helper()
	return ToolResultOf(c.Request("tools/call", map[string]any{"name": name, "arguments": args}))
}

// GoTool calls a tool with a progress token without waiting.
func (c *Client) GoTool(name string, args map[string]any, token any) *Pending {
	params := map[string]any{"name": name, "arguments": args}
	if token != nil {
		params["_meta"] = map[string]any{"progressToken": token}
	}
	return c.Go("tools/call", params)
}

// ToolResultOf decodes a tools/call response.
func ToolResultOf(m Message) ToolResult {
	r := ToolResult{Err: m.Error, Msg: m}
	var res struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
		IsError    bool            `json:"isError"`
	}
	if m.Result != nil && json.Unmarshal(m.Result, &res) == nil {
		for _, c := range res.Content {
			r.Text += c.Text
		}
		r.Structured, r.IsError = res.Structured, res.IsError
	}
	return r
}

// NextNote waits up to d for the next notification of method.
func (c *Client) NextNote(t testing.TB, method string, d time.Duration) Message {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case m := <-c.Notes:
			if m.Method == method {
				return m
			}
		case <-deadline:
			t.Fatalf("no %s within %v", method, d)
			return Message{}
		}
	}
}

// --- HTTP ---

// HTTP is the Streamable HTTP side of a client.
type HTTP struct {
	c       *Client
	srv     *httptest.Server
	URL     string
	mu      sync.Mutex
	session string
	// Project, when set, is sent as Jk-Project.
	Project string
	// Revision, when set, is sent as MCP-Protocol-Version.
	Revision string
	// Env, when set, is sent as Jk-Env (base64 of its JSON), as jk mcp sends the agent's.
	Env map[string]string
	// LastStatus is the HTTP status of the last request.
	LastStatus int
}

// NewHTTP is a client of handler served on a loopback test server.
func NewHTTP(t testing.TB, handler http.Handler) (*Client, *HTTP) {
	c := newClient(t)
	h := &HTTP{c: c, srv: httptest.NewServer(handler)}
	h.URL = h.srv.URL + "/mcp"
	c.tr = h
	t.Cleanup(h.close)
	return c, h
}

// Session is the Mcp-Session-Id the server minted.
func (h *HTTP) Session() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.session
}

// SetSession replaces the session id the client sends ("" for none).
func (h *HTTP) SetSession(id string) {
	h.mu.Lock()
	h.session = id
	h.mu.Unlock()
}

// Post sends body as is, with headers, and returns the status, the header
// and the body (an event stream's raw text).
func (h *HTTP) Post(body string, headers map[string]string) (int, http.Header, string) {
	req, _ := http.NewRequest(http.MethodPost, h.URL, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.c.t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(b)
}

// Do sends any request to the endpoint.
func (h *HTTP) Do(method string, headers map[string]string) (int, http.Header, string) {
	req, _ := http.NewRequest(method, h.URL, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.c.t.Fatalf("%s: %v", method, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(b)
}

func (h *HTTP) request(ctx context.Context, msg []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.URL, bytes.NewReader(msg))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if s := h.Session(); s != "" {
		req.Header.Set("Mcp-Session-Id", s)
	}
	if h.Project != "" {
		req.Header.Set("Jk-Project", h.Project)
	}
	if h.Revision != "" {
		req.Header.Set("MCP-Protocol-Version", h.Revision)
	}
	if h.Env != nil {
		b, _ := json.Marshal(h.Env)
		req.Header.Set("Jk-Env", base64.StdEncoding.EncodeToString(b))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if id := resp.Header.Get("Mcp-Session-Id"); id != "" {
		h.SetSession(id)
	}
	h.mu.Lock()
	h.LastStatus = resp.StatusCode
	h.mu.Unlock()
	return resp, nil
}

func (h *HTTP) roundTrip(ctx context.Context, _ string, msg []byte) (Message, error) {
	resp, err := h.request(ctx, msg)
	if err != nil {
		return Message{}, err
	}
	defer resp.Body.Close()
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		b, _ := io.ReadAll(resp.Body)
		if len(bytes.TrimSpace(b)) == 0 {
			return Message{}, fmt.Errorf("HTTP %d with no body", resp.StatusCode)
		}
		if b[0] != '{' {
			return Message{Raw: b}, nil
		}
		return parse(b)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	var data []string
	for sc.Scan() {
		line := sc.Text()
		if v, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(v, " "))
			continue
		}
		if line != "" || len(data) == 0 {
			continue
		}
		m, err := parse([]byte(strings.Join(data, "\n")))
		data = nil
		if err != nil {
			return Message{}, err
		}
		if m.IsResponse() {
			return m, nil
		}
		h.c.serverMessage(m)
	}
	return Message{}, errors.New("event stream ended before the response")
}

func (h *HTTP) send(msg []byte) error {
	resp, err := h.request(context.Background(), msg)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}

func (h *HTTP) close() { h.srv.Close() }

// --- stdio ---

// Stdio is the stdio side of a client.
type Stdio struct {
	c       *Client
	w       *io.PipeWriter
	wmu     sync.Mutex // writes; never held while delivering a response
	mu      sync.Mutex
	waiters map[string]chan Message
	done    chan error
	once    sync.Once
}

// NewStdio is a client of serve, which reads requests from r and writes
// responses to w until r reaches EOF.
func NewStdio(t testing.TB, serve func(ctx context.Context, r io.Reader, w io.Writer) error) (*Client, *Stdio) {
	c := newClient(t)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := &Stdio{c: c, w: inW, waiters: map[string]chan Message{}, done: make(chan error, 1)}
	c.tr = s
	go func() {
		err := serve(context.Background(), inR, outW)
		_ = outW.Close()
		s.done <- err
	}()
	go s.read(outR)
	t.Cleanup(s.close)
	return c, s
}

func (s *Stdio) read(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 64<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if bytes.ContainsAny(bytes.TrimRight(line, "\r"), "\r\n") {
			s.c.t.Errorf("a stdio message held a raw line break")
		}
		m, err := parse(line)
		if err != nil {
			s.c.t.Errorf("%v", err)
			continue
		}
		if m.IsResponse() {
			s.mu.Lock()
			ch := s.waiters[key(m.ID)]
			delete(s.waiters, key(m.ID))
			s.mu.Unlock()
			if ch != nil {
				ch <- m
			} else {
				s.c.t.Errorf("response to no request: %s", line)
			}
			continue
		}
		// A request is answered on its own goroutine: the read loop must keep
		// reading while the answer is written.
		go s.c.serverMessage(m)
	}
	s.mu.Lock()
	for k, ch := range s.waiters {
		close(ch)
		delete(s.waiters, k)
	}
	s.mu.Unlock()
}

func (s *Stdio) roundTrip(ctx context.Context, k string, msg []byte) (Message, error) {
	ch := make(chan Message, 1)
	s.mu.Lock()
	s.waiters[k] = ch
	s.mu.Unlock()
	if err := s.send(msg); err != nil {
		return Message{}, err
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return Message{}, errors.New("server closed stdout before answering")
		}
		return m, nil
	case <-ctx.Done():
		return Message{}, ctx.Err()
	}
}

// Raw writes line as is and waits for the response with id (JSON text, such
// as "7" or "null").
func (s *Stdio) Raw(line, id string) Message {
	s.c.t.Helper()
	m, err := s.roundTrip(context.Background(), id, []byte(line))
	if err != nil {
		s.c.t.Fatalf("raw %q: %v", line, err)
	}
	return m
}

func (s *Stdio) send(msg []byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	_, err := s.w.Write(append(append([]byte(nil), msg...), '\n'))
	return err
}

// CloseInput closes the server's stdin and waits for it to return.
func (s *Stdio) CloseInput() error {
	_ = s.w.Close()
	select {
	case err := <-s.done:
		s.done <- err
		return err
	case <-time.After(hungAfter):
		return errors.New("server did not return after EOF")
	}
}

func (s *Stdio) close() { s.once.Do(func() { _ = s.CloseInput() }) }
