package mcpbridge

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Endpoint is where the daemon serves MCP: the full URL of its /mcp and its bearer token.
type Endpoint struct {
	URL   string
	Token string
}

// Config is one bridge.
type Config struct {
	In  io.Reader // the MCP client's messages, one JSON-RPC object per line
	Out io.Writer // replies and daemon messages, one per line; nothing else is written here
	Err io.Writer // diagnostics; nil discards them

	// Project is the Jk-Project header value: the project directory. Empty sends no header,
	// and the tools then take a directory argument.
	Project string

	// Env is the client's environment (the agent's, which started jk mcp), sent as the Jk-Env
	// header with every request: the jobs a call starts run in it and are keyed on it, as a job
	// jk submits from the agent's shell is. Nil sends none (the jobs run in the daemon's minimal
	// environment), and so does one whose encoding is over maxEnvHeader, said once on Err.
	Env map[string]string

	// Tools are the tools the client lists (`jk mcp --tools`), sent as the Jk-Tools header: the
	// daemon lists those. Nil: its default list.
	Tools []string

	// CLICalls marks the answers as read in a shell (jk's own verbs ask the tools), sent as the
	// Jk-Calls header: the calls they name are jk's command line.
	CLICalls bool

	// Discover finds the daemon's endpoint, starting the daemon if need be. It is called before
	// the first request and again after a request could not connect or was refused for its token.
	Discover func(ctx context.Context) (Endpoint, error)

	// Client sends the requests; nil uses one with a connect timeout and no overall timeout
	// (a parked call may stream for an hour).
	Client *http.Client
}

const (
	projectHeader  = "Jk-Project"
	sessionHeader  = "Mcp-Session-Id"
	protocolHeader = "MCP-Protocol-Version"
	envHeader      = "Jk-Env"
	toolsHeader    = "Jk-Tools"
	callsHeader    = "Jk-Calls"

	// maxEnvHeader bounds the encoded environment, under the daemon's 64 KiB for all headers.
	maxEnvHeader = 48 << 10

	// maxInFlight requests at once; a line past this waits for one to answer.
	maxInFlight = 32
	// requestTimeout is longer than any parked call: the daemon's own wait cap answers first.
	requestTimeout = 65 * time.Minute
	// endTimeout bounds the end of the session when the bridge is done: a daemon that does not
	// answer ends it by itself, later (internal/mcp).
	endTimeout     = 2 * time.Second
	connectTimeout = 10 * time.Second
)

// toolsChanged tells the client a renewal found a different daemon version.
const toolsChanged = `{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}`

const initializedNote = `{"jsonrpc":"2.0","method":"notifications/initialized"}`

// Run relays until In reaches EOF (it then waits for every request in flight, since a client that
// pipes its calls in and closes still reads their answers, and returns nil), ctx is done, or Out fails, then ends its session with the daemon. When ctx ends first, a goroutine blocked reading In stays blocked
// until In yields; the process is expected to exit.
func Run(ctx context.Context, c Config) error {
	if c.In == nil || c.Out == nil || c.Discover == nil {
		return errors.New("mcpbridge: In, Out and Discover are required")
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	b, err := newBridge(c, cancel)
	if err != nil {
		return err
	}
	if c.Client == nil {
		defer b.client.CloseIdleConnections()
	}
	defer b.endSession(context.WithoutCancel(ctx))

	lines := make(chan string)
	readErr := make(chan error, 1)
	go func() {
		defer close(lines)
		r := bufio.NewReader(c.In)
		for {
			s, err := r.ReadString('\n')
			if s != "" {
				select {
				case lines <- s:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				if !errors.Is(err, io.EOF) {
					readErr <- err
				}
				return
			}
		}
	}()

	var wg sync.WaitGroup
	room := make(chan struct{}, maxInFlight)
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			return context.Cause(ctx)
		case line, ok := <-lines:
			if !ok {
				wg.Wait()
				if err := b.out.failure(); err != nil {
					return err
				}
				select {
				case err := <-readErr:
					return fmt.Errorf("mcpbridge: reading stdin: %w", err)
				default:
					return nil
				}
			}
			b.handle(ctx, line, room, &wg)
		}
	}
}

type bridge struct {
	project  string
	env      string // the Jk-Env value, "" for none
	tools    string // the Jk-Tools value, "" for none
	cli      bool   // Jk-Calls: cli
	discover func(context.Context) (Endpoint, error)
	client   *http.Client
	out      *lineWriter
	errOut   io.Writer
	errMu    sync.Mutex
	prefix   string // of a progress token the bridge adds; never one the client chose
	tokens   atomic.Int64

	epMu     sync.Mutex // held while discovering, so concurrent calls discover once
	endpoint *Endpoint

	mu          sync.Mutex
	session     string
	protocol    string            // the revision initialize negotiated
	version     string            // the daemon's serverInfo.version
	hello       string            // the client's initialize, repeated on a renewal
	outstanding map[string]string // tools/call id key → raw progress token

	renewMu sync.Mutex // held while a forgotten session is replaced, so it is replaced once
}

func newBridge(c Config, cancel context.CancelCauseFunc) (*bridge, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, fmt.Errorf("mcpbridge: %w", err)
	}
	client := c.Client
	if client == nil {
		client = defaultClient()
	}
	errOut := c.Err
	if errOut == nil {
		errOut = io.Discard
	}
	env := ""
	if c.Env != nil {
		b, _ := json.Marshal(c.Env)
		env = base64.StdEncoding.EncodeToString(b)
		if len(env) > maxEnvHeader {
			fmt.Fprintf(errOut, "jk mcp: the environment is %d KiB encoded, over %d KiB: the jobs this agent starts run in jk's minimal environment\n",
				len(env)>>10, maxEnvHeader>>10)
			env = ""
		}
	}
	return &bridge{
		project:     c.Project,
		env:         env,
		tools:       strings.Join(c.Tools, ","),
		cli:         c.CLICalls,
		discover:    c.Discover,
		client:      client,
		out:         &lineWriter{w: c.Out, cancel: cancel},
		errOut:      errOut,
		prefix:      "jk-mcp-" + hex.EncodeToString(nonce[:]) + "-",
		outstanding: map[string]string{},
	}, nil
}

// defaultClient talks to a loopback daemon: no proxy, a bounded connect, no overall timeout.
func defaultClient() *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext:         (&net.Dialer{Timeout: connectTimeout, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConnsPerHost: maxInFlight,
		IdleConnTimeout:     90 * time.Second,
	}}
}

// lineWriter writes whole lines under one lock; the first failure cancels the bridge.
type lineWriter struct {
	mu     sync.Mutex
	w      io.Writer
	err    error
	cancel context.CancelCauseFunc
}

func (l *lineWriter) write(line string) {
	if line == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return
	}
	if _, err := io.WriteString(l.w, line+"\n"); err != nil {
		l.err = fmt.Errorf("mcpbridge: writing stdout: %w", err)
		l.cancel(l.err)
	}
}

func (l *lineWriter) failure() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

func (b *bridge) logf(format string, args ...any) {
	b.errMu.Lock()
	defer b.errMu.Unlock()
	fmt.Fprintf(b.errOut, "jk mcp: "+format+"\n", args...)
}

// handle dispatches one line from the client.
func (b *bridge) handle(ctx context.Context, raw string, room chan struct{}, wg *sync.WaitGroup) {
	line := strings.TrimSuffix(strings.TrimSuffix(raw, "\n"), "\r")
	if strings.TrimSpace(line) == "" {
		return
	}
	m := parseMessage(line)
	switch {
	case m.method == "initialize":
		// Answered before the next line is read, so later requests carry its session.
		b.mu.Lock()
		b.hello = line
		b.mu.Unlock()
		reply := b.forward(ctx, line, true)
		b.noteInitialized(reply)
		b.out.write(reply)
	case m.isResponse():
		// The client's answer to a request the daemon sent; it gets no reply.
		b.forward(ctx, line, false)
	case m.method == "notifications/cancelled":
		b.out.write(b.forward(ctx, b.cancellation(m, line), false))
	case m.isNotification():
		b.out.write(b.forward(ctx, line, false))
	default:
		select {
		case room <- struct{}{}:
		case <-ctx.Done():
			return
		}
		// Recorded here, on the reading goroutine, so a cancel on the next line finds the call.
		sent, key := b.prepare(m, line)
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-room }()
			reply := b.forward(ctx, sent, false)
			if key != "" {
				b.mu.Lock()
				delete(b.outstanding, key)
				b.mu.Unlock()
			}
			b.out.write(reply)
		}()
	}
}

// prepare gives a tools/call a progress token, the client's or a new one, and records it as
// outstanding under its id key; other requests go as they are.
func (b *bridge) prepare(m message, line string) (sent, key string) {
	if m.method != "tools/call" || !m.hasID() {
		return line, ""
	}
	key, ok := idKey(m.id)
	if !ok {
		return line, ""
	}
	sent = line
	token := string(progressToken(m.params))
	if token == "" {
		token = strconv.Quote(b.prefix + strconv.FormatInt(b.tokens.Add(1), 10))
		sent = withProgressToken(line, token)
	}
	b.mu.Lock()
	b.outstanding[key] = token
	b.mu.Unlock()
	return sent, key
}

// cancellation is a notifications/cancelled carrying the cancelled call's progress token when it
// names an outstanding call; otherwise the line as the client sent it.
func (b *bridge) cancellation(m message, line string) string {
	key, ok := idKey(requestID(m.params))
	if !ok {
		return line
	}
	b.mu.Lock()
	token := b.outstanding[key]
	b.mu.Unlock()
	if token == "" {
		return line
	}
	return withProgressToken(line, token)
}

// minted reports a progress notification for a token the bridge added, which its client never sent.
func (b *bridge) minted(m message) bool {
	if m.method != "notifications/progress" {
		return false
	}
	var p struct {
		ProgressToken any `json:"progressToken"`
	}
	if json.Unmarshal(m.params, &p) != nil {
		return false
	}
	s, ok := p.ProgressToken.(string)
	return ok && strings.HasPrefix(s, b.prefix)
}

// noteInitialized records the revision and daemon version an initialize reply carries.
func (b *bridge) noteInitialized(reply string) {
	var r struct {
		Result *struct {
			ProtocolVersion string `json:"protocolVersion"`
			ServerInfo      struct {
				Version string `json:"version"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if json.Unmarshal([]byte(reply), &r) != nil || r.Result == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if v := r.Result.ProtocolVersion; v != "" {
		b.protocol = v
	}
	if v := r.Result.ServerInfo.Version; v != "" {
		b.version = v
	}
}

func (b *bridge) currentSession() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.session
}

// Failures before a request reached the network.
type (
	discoveryError struct{ err error }
	setupError     struct{ err error }
)

func (e discoveryError) Error() string { return e.err.Error() }
func (e discoveryError) Unwrap() error { return e.err }
func (e setupError) Error() string     { return e.err.Error() }
func (e setupError) Unwrap() error     { return e.err }

// refusedError is a daemon that did not take the endpoint's token (401): the token was replaced
// since it was read, and nothing of the request ran.
type refusedError struct{ body string }

func (e refusedError) Error() string { return "jkd answered HTTP 401: " + e.body }

// forward sends one message and returns the reply line, "" for a notification. A request that never
// reached the daemon, or that it refused for its token, rediscovers the daemon and goes once more;
// any failure becomes a JSON-RPC error.
func (b *bridge) forward(ctx context.Context, msg string, fresh bool) string {
	reply, err := b.send(ctx, msg, fresh)
	var refused refusedError
	if err != nil && (neverDelivered(err) || errors.As(err, &refused)) {
		b.forgetEndpoint()
		reply, err = b.send(ctx, msg, fresh)
	}
	if err != nil {
		text := describe(ctx, err)
		b.logf("%s", text)
		return errorReply(msg, text)
	}
	return oneLine(reply)
}

// describe is the client's error text for a failed send.
func describe(ctx context.Context, err error) string {
	var setup setupError
	var refused refusedError
	switch {
	case ctx.Err() != nil:
		return "interrupted"
	case errors.As(err, &setup):
		return "jk mcp: " + setup.Error()
	case errors.As(err, &refused):
		return refused.Error()
	}
	var u *url.Error
	if errors.As(err, &u) {
		err = u.Err
	}
	return "jkd unreachable: " + err.Error()
}

// neverDelivered is a failure to connect at all: the daemon moved (a restart on a new port) or is
// gone, and nothing was sent. A timeout or reset after the request went out may be a build already
// running, and sending it again would run it twice.
func neverDelivered(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// send posts msg on the current session (none when fresh) and once more on a new session when the
// daemon answers 404 for it. A non-2xx answer or a stream without a response is an error reply.
func (b *bridge) send(ctx context.Context, msg string, fresh bool) (string, error) {
	sent := ""
	if !fresh {
		sent = b.currentSession()
	}
	a, err := b.post(ctx, msg, sent)
	if err != nil {
		return "", err
	}
	if a.status == http.StatusNotFound && sent != "" {
		renewed, err := b.renew(ctx, sent, msg)
		if err != nil {
			return "", err
		}
		if renewed {
			if a, err = b.post(ctx, msg, b.currentSession()); err != nil {
				return "", err
			}
		}
	}
	if a.status/100 != 2 {
		return errorReply(msg, fmt.Sprintf("jkd answered HTTP %d: %s", a.status, strings.TrimSpace(a.body))), nil
	}
	if a.body == "" {
		// A request always gets an answer; a notification's empty 202 stays empty.
		return errorReply(msg, "jkd closed the call before answering"), nil
	}
	return a.body, nil
}

// answer is the daemon's status and body: the call's response when the body was an event stream.
type answer struct {
	status int
	body   string
}

func (b *bridge) post(ctx context.Context, msg, session string) (answer, error) {
	ep, err := b.currentEndpoint(ctx)
	if err != nil {
		return answer{}, discoveryError{err}
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.URL, strings.NewReader(msg))
	if err != nil {
		return answer{}, setupError{err}
	}
	h := req.Header
	h.Set("Authorization", "Bearer "+ep.Token)
	h.Set("Content-Type", "application/json")
	h.Set("Accept", "application/json, text/event-stream")
	if b.project != "" {
		h.Set(projectHeader, b.project)
	}
	if b.env != "" {
		h.Set(envHeader, b.env)
	}
	if b.tools != "" {
		h.Set(toolsHeader, b.tools)
	}
	if b.cli {
		h.Set(callsHeader, "cli")
	}
	if session != "" {
		h.Set(sessionHeader, session)
	}
	b.mu.Lock()
	protocol := b.protocol
	b.mu.Unlock()
	if protocol != "" {
		h.Set(protocolHeader, protocol)
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer resp.Body.Close()
	if opened := resp.Header.Get(sessionHeader); opened != "" {
		b.mu.Lock()
		b.session = opened
		b.mu.Unlock()
	}
	if resp.StatusCode == http.StatusAccepted {
		_, _ = io.Copy(io.Discard, resp.Body)
		return answer{status: resp.StatusCode}, nil
	}
	if resp.StatusCode/100 == 2 && isEventStream(resp.Header.Get("Content-Type")) {
		body, err := b.stream(resp.Body)
		return answer{resp.StatusCode, body}, err
	}
	body, err := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusUnauthorized {
		return answer{}, refusedError{strings.TrimSpace(string(body))}
	}
	return answer{resp.StatusCode, string(body)}, err
}

// endSession tells the daemon the session is over (DELETE), so it does not keep it for a client
// that is gone. It asks only the daemon the bridge already talked to: one that is gone took the
// session with it, and none is started for this.
func (b *bridge) endSession(ctx context.Context) {
	b.epMu.Lock()
	ep := b.endpoint
	b.epMu.Unlock()
	session := b.currentSession()
	if ep == nil || session == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, endTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, ep.URL, nil)
	if err != nil {
		return
	}
	req.Header.Set("Authorization", "Bearer "+ep.Token)
	req.Header.Set(sessionHeader, session)
	resp, err := b.client.Do(req)
	if err != nil {
		b.logf("ending the session: %v", err)
		return
	}
	resp.Body.Close()
}

func isEventStream(contentType string) bool {
	t, _, err := mime.ParseMediaType(contentType)
	return err == nil && t == "text/event-stream"
}

func (b *bridge) currentEndpoint(ctx context.Context) (Endpoint, error) {
	b.epMu.Lock()
	defer b.epMu.Unlock()
	if b.endpoint == nil {
		ep, err := b.discover(ctx)
		if err != nil {
			return Endpoint{}, err
		}
		b.endpoint = &ep
	}
	return *b.endpoint, nil
}

func (b *bridge) forgetEndpoint() {
	b.epMu.Lock()
	b.endpoint = nil
	b.epMu.Unlock()
}

// renew replaces session gone, which the daemon no longer knows, by repeating the client's
// initialize without a session; its reply is the bridge's own. True when msg may go again on the
// new session, which a concurrent call may already have opened.
func (b *bridge) renew(ctx context.Context, gone, msg string) (bool, error) {
	b.mu.Lock()
	hello := b.hello
	b.mu.Unlock()
	if hello == "" || hello == msg {
		return false, nil
	}
	b.renewMu.Lock()
	defer b.renewMu.Unlock()
	if now := b.currentSession(); now != "" && now != gone {
		return true, nil
	}
	a, err := b.post(ctx, hello, "")
	if err != nil {
		return false, err
	}
	opened := b.currentSession()
	if a.status/100 != 2 || opened == "" || opened == gone {
		return false, nil
	}
	b.mu.Lock()
	before := b.version
	b.mu.Unlock()
	b.noteInitialized(a.body)
	if _, err := b.post(ctx, initializedNote, opened); err != nil {
		return false, err
	}
	b.mu.Lock()
	after := b.version
	b.mu.Unlock()
	b.logf("jkd no longer knew the session; renewed it")
	if before != "" && after != "" && before != after {
		// jk updated itself: the new daemon may serve other tools, so the client reads them again.
		b.out.write(toolsChanged)
	}
	return true, nil
}

// stream reads a POST's event stream: each request or notification for the client is written as it
// arrives; the response, the stream's last event, is returned ("" when the stream ends without one).
func (b *bridge) stream(r io.Reader) (string, error) {
	br := bufio.NewReader(r)
	var data strings.Builder
	for {
		line, err := br.ReadString('\n')
		if line != "" {
			line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			if v, ok := strings.CutPrefix(line, "data:"); ok {
				if data.Len() > 0 {
					data.WriteByte('\n')
				}
				data.WriteString(strings.TrimPrefix(v, " "))
			} else if line == "" && data.Len() > 0 {
				event := data.String()
				data.Reset()
				m := parseMessage(event)
				if m.method == "" {
					return oneLine(event), nil
				}
				if !b.minted(m) {
					b.out.write(oneLine(event))
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return oneLine(data.String()), nil
			}
			return "", err
		}
	}
}
