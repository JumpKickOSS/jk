package mcp

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Header names of the Streamable HTTP transport.
const (
	// SessionHeader is minted on initialize and echoed by the client after.
	SessionHeader = "Mcp-Session-Id"
	// ProjectHeader names the project a single-project client (`jk mcp`) is
	// for: its session is pinned there and its tools take no dir.
	ProjectHeader = "Jk-Project"
	// ProtocolHeader is the revision the session negotiated, sent by the
	// client on every request after initialize.
	ProtocolHeader = "MCP-Protocol-Version"
	// EnvHeader is the client's environment (`jk mcp` sends the agent's): the
	// session's, fixed at initialize (env.go).
	EnvHeader = "Jk-Env"
	// CallsHeader is the form of the calls the answers name: "cli" for a client that reads them in
	// a shell (jk's own verbs), whose next step is jk's command line, not a tool call. Absent: MCP.
	CallsHeader = "Jk-Calls"
	// ToolsHeader is the tools a client lists, comma-separated (`jk mcp --tools`): tools/list
	// answers those, in that order, and initialize sends no instructions (the cards say it all).
	ToolsHeader = "Jk-Tools"
)

// writeLimit bounds one write to a response stream, so a client that stops
// reading cannot hold a call forever.
const writeLimit = 30 * time.Second

// ServeHTTP is the Streamable HTTP transport, mounted at /mcp. It does no
// authentication: the daemon admits the request (bearer token) before it
// gets here.
//
//   - POST: one JSON-RPC body. Notifications and responses are answered 202.
//     A request whose POST accepts text/event-stream has its response turned
//     into an event stream on the first message the server sends the client
//     while it is outstanding (progress, an elicitation); the response is the
//     stream's last event. Otherwise the answer is application/json.
//   - GET with Accept: text/event-stream: a stream of the server's own
//     notifications (tools/list_changed) for a known session; any other GET
//     is a small discovery document.
//   - DELETE: ends the session (204; 404 for an id never issued).
//
// An Mcp-Session-Id the server does not know is a 404 and every request in
// the body is answered CodeUnknownSession: the client sends initialize again
// (the `jk mcp` relay does, and repeats the refused request once).
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if r.Method == http.MethodGet && acceptsEventStream(r) {
			s.serveEvents(w, r)
			return
		}
		s.discovery(w)
	case http.MethodDelete:
		if s.sessions.close(r.Header.Get(SessionHeader)) {
			w.WriteHeader(http.StatusNoContent)
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	case http.MethodPost:
		s.servePost(w, r)
	default:
		w.Header().Set("Allow", "GET, HEAD, POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func acceptsEventStream(r *http.Request) bool {
	for _, v := range r.Header.Values("Accept") {
		if strings.Contains(v, "text/event-stream") {
			return true
		}
	}
	return false
}

func (s *Server) discovery(w http.ResponseWriter) {
	doc := Obj("schema", 1, "type", "mcp-discovery", "protocolVersion", string(Latest), "server", s.opt.Name,
		"version", s.opt.Version, "endpoint", "POST /mcp",
		"mcpEvents", "GET /mcp (Accept: text/event-stream)",
		"instructions", "JSON-RPC 2.0 POST. Methods: initialize, tools/list, tools/call, resources/list, resources/read, prompts/list, prompts/get, ping.")
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(MustMarshal(doc))
}

func (s *Server) servePost(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.opt.MaxBodyBytes))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, fmt.Sprintf("request body over %d bytes", s.opt.MaxBodyBytes), http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "reading request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	var named Revision
	if v := strings.TrimSpace(r.Header.Get(ProtocolHeader)); v != "" {
		rev, ok := ParseRevision(v)
		if !ok {
			http.Error(w, "unsupported MCP-Protocol-Version: "+v, http.StatusBadRequest)
			return
		}
		named = rev
	}
	pin := ""
	if p := strings.TrimSpace(r.Header.Get(ProjectHeader)); p != "" {
		abs, err := s.opt.ResolveDir(p)
		if err != nil {
			http.Error(w, "invalid Jk-Project: "+err.Error(), http.StatusBadRequest)
			return
		}
		pin = abs
	}
	env, sent, err := parseEnv(r.Header.Get(EnvHeader))
	if err != nil {
		http.Error(w, "invalid "+EnvHeader+": "+err.Error(), http.StatusBadRequest)
		return
	}
	if sent && (r.Header.Get("Origin") != "" || len(r.Header.Values(EnvHeader)) > 1) {
		// A browser never sends it; a client sends it once.
		http.Error(w, EnvHeader+" is refused on a request with an Origin header or with more than one "+EnvHeader, http.StatusBadRequest)
		return
	}
	cli := false
	switch v := strings.TrimSpace(r.Header.Get(CallsHeader)); v {
	case "", "mcp":
	case "cli":
		cli = true
	default:
		http.Error(w, "invalid "+CallsHeader+": "+v+" (cli or mcp)", http.StatusBadRequest)
		return
	}
	listed, err := s.parseTools(r.Header.Get(ToolsHeader))
	if err != nil {
		http.Error(w, "invalid "+ToolsHeader+": "+err.Error(), http.StatusBadRequest)
		return
	}
	claimed := strings.TrimSpace(r.Header.Get(SessionHeader))
	sess := s.sessions.find(claimed)
	rev := named
	if rev == "" {
		rev = HTTPDefault
		if sess != nil {
			rev = sess.revision
		}
	}
	if sess != nil {
		e, err := sess.useEnv(env, sent)
		if errors.Is(err, errEnvLost) {
			sess = nil // answered as unknown: its client opens a new session and sends it again
		} else if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		env = e
	}
	ex := &exchange{session: sess, pin: pin, revision: rev, env: env, cli: cli, listed: listed}
	if claimed != "" && sess == nil {
		// Every request in the body is answered with why, and nothing runs.
		reply := s.refuse(body, rev, Errorf(CodeUnknownSession, "unknown Mcp-Session-Id %s: send initialize to start a new session", claimed))
		writeJSON(w, http.StatusNotFound, reply)
		return
	}
	var stream *postStream
	if acceptsEventStream(r) {
		stream = &postStream{w: w, rc: http.NewResponseController(w)}
		ex.out = stream
	}
	if sess != nil {
		sess.callStarted()
	}
	reply := s.handleBody(r.Context(), ex, body)
	if sess != nil {
		sess.callEnded()
	}
	if stream != nil && stream.finish(reply) {
		return
	}
	if ex.opened != nil {
		w.Header().Set(SessionHeader, ex.opened.id)
	}
	if ex.status != 0 {
		if ex.retryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int((ex.retryAfter+time.Second-1)/time.Second)))
		}
		writeJSON(w, ex.status, reply)
		return
	}
	if reply == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSON(w, http.StatusOK, reply)
}

// refuse answers every request in body with e.
func (s *Server) refuse(body []byte, rev Revision, e *Error) []byte {
	single, batch, perr := classify(body)
	if perr != nil {
		return errorBytes(nil, perr)
	}
	one := func(raw []byte) []byte {
		m, err := parseMessage(raw)
		if err != nil || m.isNotification() || m.isResponse() {
			return nil
		}
		return errorBytes(m.ID, e)
	}
	if single != nil {
		return one(single)
	}
	if !rev.Batches() {
		return errorBytes(nil, Errorf(CodeInvalidRequest, "invalid request: this protocol revision has no JSON-RPC batches"))
	}
	var parts []string
	for _, item := range batch {
		if r := one(item); r != nil {
			parts = append(parts, string(r))
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return []byte("[" + strings.Join(parts, ",") + "]")
}

func writeJSON(w http.ResponseWriter, status int, body []byte) {
	if body == nil {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// postStream is a POST's response that becomes an event stream on the first
// message the server sends the client while the request is outstanding.
// Until then nothing is committed, and a request that sends nothing answers
// plain JSON.
type postStream struct {
	mu     sync.Mutex
	w      http.ResponseWriter
	rc     *http.ResponseController
	opened bool
	done   bool
}

func (p *postStream) send(msg []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done {
		return errors.New("the call already answered")
	}
	return p.event(msg)
}

func (p *postStream) event(msg []byte) error {
	if !p.opened {
		h := p.w.Header()
		h.Set("Content-Type", "text/event-stream; charset=utf-8")
		h.Set("Cache-Control", "no-cache")
		p.w.WriteHeader(http.StatusOK)
		p.opened = true
	}
	_ = p.rc.SetWriteDeadline(time.Now().Add(writeLimit))
	if _, err := fmt.Fprintf(p.w, "event: message\ndata: %s\n\n", msg); err != nil {
		return err
	}
	return p.rc.Flush()
}

// finish writes the response as the stream's last event when the stream
// opened; false when it never did (the caller answers plain JSON).
func (p *postStream) finish(reply []byte) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.done = true
	if !p.opened {
		return false
	}
	if len(reply) > 0 {
		_ = p.event(reply)
	}
	_ = p.rc.SetWriteDeadline(time.Time{})
	return true
}

// eventStream is one GET /mcp stream.
type eventStream struct {
	ch   chan []byte
	once sync.Once
	gone chan struct{}
}

func (e *eventStream) close() { e.once.Do(func() { close(e.gone) }) }

func (s *Server) broadcast(msg []byte) {
	s.streamsMu.Lock()
	defer s.streamsMu.Unlock()
	for es := range s.streams {
		select {
		case es.ch <- msg:
		default: // a stream that does not keep up misses a notification, never blocks the rest
		}
	}
}

// serveEvents is GET /mcp with Accept: text/event-stream: the server's own
// notifications, with a comment line every keepAlive so proxies keep it open.
func (s *Server) serveEvents(w http.ResponseWriter, r *http.Request) {
	if id := r.Header.Get(SessionHeader); id != "" && s.sessions.find(id) == nil {
		http.Error(w, "unknown Mcp-Session-Id", http.StatusNotFound)
		return
	}
	es := &eventStream{ch: make(chan []byte, 16), gone: make(chan struct{})}
	s.streamsMu.Lock()
	if len(s.streams) >= s.opt.MaxEventStreams {
		s.streamsMu.Unlock()
		w.Header().Set("Retry-After", "5")
		http.Error(w, "too many MCP event streams", http.StatusServiceUnavailable)
		return
	}
	s.streams[es] = struct{}{}
	s.streamsMu.Unlock()
	defer func() {
		s.streamsMu.Lock()
		delete(s.streams, es)
		s.streamsMu.Unlock()
	}()
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_ = rc.Flush()
	keep := time.NewTicker(keepAlive)
	defer keep.Stop()
	for {
		var err error
		select {
		case <-r.Context().Done():
			return
		case <-es.gone:
			return
		case msg := <-es.ch:
			_ = rc.SetWriteDeadline(time.Now().Add(writeLimit))
			_, err = fmt.Fprintf(w, "event: message\ndata: %s\n\n", msg)
		case <-keep.C:
			_ = rc.SetWriteDeadline(time.Now().Add(writeLimit))
			_, err = io.WriteString(w, ": keep-alive\n\n")
		}
		if err == nil {
			err = rc.Flush()
		}
		if err != nil {
			return
		}
	}
}

var keepAlive = 25 * time.Second
