package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/httpapi/sse"
	"jumpkick.build/jk/internal/httpapi/static"
)

// Options configures a [Server]. Only Token is required; every backend left nil answers 501.
type Options struct {
	// Token is the bearer token every /api route (but /api/identity) and every mounted handler
	// requires. See [LoadOrMintToken].
	Token string

	// Version and StartedAt name this daemon process; together they are its epoch
	// (`version@startedAtMillis`), which a page latches and compares to notice a restart.
	Version   string
	StartedAt time.Time

	// Identity is the body of GET /api/identity, answered without a token: it must name nothing
	// secret (id, label, version). Nil answers 404.
	Identity any

	Status Status
	Jobs   Jobs
	// JobVerbs are the verbs POST /api/jobs starts; nil is [DefaultJobVerbs]. Any other verb is
	// refused (403) before the backend hears of it.
	JobVerbs []string
	// Confine is asked about every path a request names (a route's `dir`, a job's output files, a
	// history id's workspace), absolute and cleaned, and again as the kernel walks it, before the
	// route runs; an error refuses the request with its code (403 for CodeAuth) and text. Nil takes
	// paths as given. See confine.go.
	Confine func(path string) error
	// PackPaths answers, for a request Confine applies to, the per-pack sections of a job's
	// build.packs (as encoding/json decodes them into an interface; at is where they are): the
	// paths their keys name, which Confine then checks, or an error refusing a key the caller may
	// not send (its code decides the status; CodeInvalidParams is 400). Nil with Confine set: any
	// build.packs is refused.
	PackPaths   func(sections any, at string) ([]NamedPath, error)
	Projects    Projects
	Ide         IdeModels
	History     History
	Config      Config
	Toolchains  Toolchains
	Decisions   Decisions
	Presence    Presence
	Snapshotter Snapshotter

	// Web is the dashboard's file tree (index.html at its root); nil serves no dashboard.
	Web fs.FS

	// Hosts are extra names the Host header may carry besides IP literals, `localhost` and this
	// machine's hostname (os.Hostname). Names only, no ports.
	Hosts []string

	// Activity, when set, is called for every request admitted: the daemon is in use.
	Activity func()

	// Logf receives handler failures; nil discards them.
	Logf func(format string, args ...any)

	// MaxBodyBytes caps a request body (default 64 KiB); past it the answer is 413.
	MaxBodyBytes int64
	// MaxStreams caps concurrent event streams (default 32) and MaxRequests concurrent other
	// requests (default 64); past either the answer is 503 with Retry-After.
	MaxStreams  int
	MaxRequests int
	// Heartbeat is how often a quiet stream writes a comment (default 10 s); PresenceEvery how often a
	// dashboard stream repeats its presence frame (default 15 s); WriteTimeout how long one write
	// may block on a client that stopped reading (default 30 s); BodyTimeout how long a request
	// body may take to arrive (default 30 s).
	Heartbeat     time.Duration
	PresenceEvery time.Duration
	WriteTimeout  time.Duration
	BodyTimeout   time.Duration
	// Hub sizes the dashboard stream's replay ring and per-reader queues.
	Hub sse.HubOptions
}

// Server is the daemon's HTTP surface: the REST routes, the two event streams, the dashboard's
// files, and handlers mounted beside them (MCP at /mcp). It is an [http.Handler]; [Server.Serve]
// runs it on a listener with the timeouts it needs.
type Server struct {
	opt     Options
	token   []byte
	epoch   string
	mux     *http.ServeMux
	hub     *sse.Hub
	streams chan struct{} // admission: event streams
	calls   chan struct{} // admission: everything else
	hosts   map[string]bool

	closing   chan struct{}
	closeOnce sync.Once

	mu      sync.Mutex
	srv     []*http.Server
	tabs    map[string]*sse.Sub // dashboard streams by presence id
	mounted []string
}

// New builds a server.
func New(opt Options) (*Server, error) {
	if strings.TrimSpace(opt.Token) == "" {
		return nil, errors.New("httpapi: a bearer token is required")
	}
	if opt.MaxBodyBytes <= 0 {
		opt.MaxBodyBytes = 64 << 10
	}
	if opt.MaxStreams <= 0 {
		opt.MaxStreams = 32
	}
	if opt.MaxRequests <= 0 {
		opt.MaxRequests = 64
	}
	if opt.Heartbeat <= 0 {
		opt.Heartbeat = 10 * time.Second
	}
	if opt.PresenceEvery <= 0 {
		opt.PresenceEvery = 15 * time.Second
	}
	if opt.WriteTimeout <= 0 {
		opt.WriteTimeout = sse.DefaultWriteLimit
	}
	if opt.BodyTimeout <= 0 {
		opt.BodyTimeout = 30 * time.Second
	}
	if opt.StartedAt.IsZero() {
		opt.StartedAt = time.Now()
	}
	if opt.Logf == nil {
		opt.Logf = func(string, ...any) {}
	}
	if opt.Hub.FirstID <= 0 {
		// An id an earlier process handed out is below every id of this one.
		opt.Hub.FirstID = opt.StartedAt.UnixMicro()
	}
	s := &Server{
		opt:     opt,
		token:   []byte(strings.TrimSpace(opt.Token)),
		epoch:   opt.Version + "@" + strconv.FormatInt(opt.StartedAt.UnixMilli(), 10),
		mux:     http.NewServeMux(),
		hub:     sse.NewHub(opt.Hub),
		streams: make(chan struct{}, opt.MaxStreams),
		calls:   make(chan struct{}, opt.MaxRequests),
		hosts:   map[string]bool{"localhost": true},
		closing: make(chan struct{}),
		tabs:    map[string]*sse.Sub{},
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		s.hosts[strings.ToLower(h)] = true
	}
	for _, h := range opt.Hosts {
		s.hosts[strings.ToLower(strings.TrimSpace(h))] = true
	}
	s.routes()
	if opt.Web != nil {
		s.mux.Handle("/", static.New(opt.Web))
	} else {
		s.mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Frame-Options", "DENY")
			http.NotFound(w, r)
		}))
	}
	return s, nil
}

// Epoch is this process's generation, `version@startedAtMillis`.
func (s *Server) Epoch() string { return s.epoch }

// Mount serves h under prefix (`/mcp` serves `/mcp` and everything under `/mcp/`). A mounted
// handler gets the same gates as /api — Host check, a same-origin rule on every method, the
// bearer token (`?access_token=` only on a GET that accepts an event stream), the body cap — and
// sees the request otherwise untouched. Call it before serving.
func (s *Server) Mount(prefix string, h http.Handler) {
	prefix = "/" + strings.Trim(prefix, "/")
	if prefix == "/" || prefix == "/api" || strings.HasPrefix(prefix, "/api/") {
		panic("httpapi: cannot mount at " + prefix)
	}
	gated := s.authed(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }, authMount)
	s.mux.Handle(prefix, gated)
	s.mux.Handle(prefix+"/", gated)
	s.mu.Lock()
	s.mounted = append(s.mounted, prefix)
	s.mu.Unlock()
}

// Publish sends one frame to every dashboard stream (GET /api/events) and keeps it for replay.
// The daemon publishes each job event (data = the event object) and the dashboard's own frames
// (`status`, `decision`, `notice`, ...). It never blocks; it returns the frame's id.
func (s *Server) Publish(eventType string, data json.RawMessage) int64 {
	return s.hub.Publish(eventType, data)
}

// DeliverTo sends one frame to the dashboard stream a presence id names (a notification for the
// tab the daemon chose); false when that stream has ended.
func (s *Server) DeliverTo(stream, eventType string, data json.RawMessage) bool {
	s.mu.Lock()
	sub := s.tabs[stream]
	s.mu.Unlock()
	if sub == nil {
		return false
	}
	sub.Deliver(sse.Frame{Type: eventType, Data: data})
	return true
}

// Watching reports whether any dashboard stream is open (the daemon skips sampling vitals for
// nobody).
func (s *Server) Watching() bool { return s.hub.Subscribers() > 0 }

// Serve accepts connections on l until [Server.Shutdown] or [Server.Close]. Header reads are
// bounded (10 s, 64 KiB), idle keep-alive connections close after two minutes, bodies and writes
// carry per-request deadlines, and there is no whole-response timeout, which would cut event
// streams.
func (s *Server) Serve(l net.Listener) error {
	hs := &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          nil,
	}
	s.mu.Lock()
	select {
	case <-s.closing:
		s.mu.Unlock()
		_ = l.Close()
		return http.ErrServerClosed
	default:
	}
	s.srv = append(s.srv, hs)
	s.mu.Unlock()
	return hs.Serve(l)
}

// Shutdown stops accepting, ends every event stream (each writes nothing more and returns), and
// waits for the remaining requests until ctx ends.
func (s *Server) Shutdown(ctx context.Context) error {
	s.beginClose()
	var first error
	for _, hs := range s.servers() {
		if err := hs.Shutdown(ctx); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// Close stops at once, dropping open connections.
func (s *Server) Close() error {
	s.beginClose()
	var first error
	for _, hs := range s.servers() {
		if err := hs.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func (s *Server) beginClose() {
	s.closeOnce.Do(func() {
		close(s.closing)
		s.hub.Close()
	})
}

func (s *Server) servers() []*http.Server {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*http.Server(nil), s.srv...)
}

// Listen opens the daemon's listener: loopback unless allowRemote, which the caller passes only
// when the user configured a non-loopback host (every route stays token-gated either way). addr
// is host:port; an empty host is 127.0.0.1, port 0 picks a free port.
func Listen(addr string, allowRemote bool) (net.Listener, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("httpapi: listen address %q: %w", addr, err)
	}
	if host == "" {
		host = "127.0.0.1"
	}
	if !allowRemote && !isLoopbackHost(host) {
		return nil, fmt.Errorf("httpapi: refusing to listen on %s: not a loopback address", host)
	}
	return net.Listen("tcp", net.JoinHostPort(host, port))
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// DefaultJobVerbs are the verbs POST /api/jobs starts unless the operator lists others: the build
// and check verbs, whose effects stay in the workspace's outputs and jk's caches. Not run (it
// starts a program), nor the verbs with effects beyond this machine's build outputs (publish,
// install, uninstall, image).
var DefaultJobVerbs = []string{"build", "test", "compile", "check", "vet", "lint", "format", "package", "dist", "docs",
	"assemble", "native", "lock", "guard", "audit", "deny"}

// InFlight is how many requests are being served now, event streams included.
func (s *Server) InFlight() int { return len(s.calls) + len(s.streams) }
