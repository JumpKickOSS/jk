package httpapi

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The gates every request passes, in order (ServeHTTP, then the route's own):
//
//  1. Safe headers on every answer: nosniff, no referrer, no framing.
//  2. A closing server answers 503.
//  3. Host: an IP literal, localhost, this machine's name or a configured one, with the
//     listener's own port when a port is given. Anything else is a 421: a page on a DNS name that
//     rebinds to 127.0.0.1 never reaches a route.
//  4. Origin: a request carrying an Origin that is not this listener's own (http, the Host's
//     name, the listener's port), or a `Sec-Fetch-Site` of `cross-site` or `same-site` (another
//     port on localhost is same-site), is a 403, whatever its method and before its token is read.
//     A client that is not a page (the CLI, an editor, an agent's MCP host) sends neither and
//     passes. There is no CORS: no Access-Control-* header is ever sent, so no other origin can
//     read an answer either.
//  5. Admission: a bounded number of event streams and of other requests; past either, 503 with
//     Retry-After. The body is capped and has BodyTimeout to arrive, whoever reads it.
//  6. Per route: the bearer token (Authorization: Bearer; `?access_token=` only on the GET of an
//     event stream, which EventSource cannot give a header), the epoch header.

// ServeHTTP implements [http.Handler].
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	select {
	case <-s.closing:
		h.Set("Connection", "close")
		writeError(w, http.StatusServiceUnavailable, "the daemon is shutting down", CodeShuttingDown, nil)
		return
	default:
	}
	port := localPort(r)
	if !s.hostAllowed(r.Host, port) {
		writeError(w, http.StatusMisdirectedRequest, "unrecognized Host header", CodeInvalidRequest, nil)
		return
	}
	if !sameOrigin(r, port) {
		writeError(w, http.StatusForbidden, "refused: this request came from another page", CodeAuth, nil)
		return
	}
	lane := s.calls
	if isStream(r) {
		lane = s.streams
	}
	select {
	case lane <- struct{}{}:
	default:
		h.Set("Retry-After", "1")
		writeError(w, http.StatusServiceUnavailable, "the daemon is busy; retry", CodeQueueWait, nil)
		return
	}
	defer func() { <-lane }()
	if s.opt.Activity != nil {
		s.opt.Activity()
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.opt.MaxBodyBytes)
	if r.ContentLength != 0 {
		// Whoever reads the body (the path check, a route, a mounted handler) reads it under this
		// one deadline: a client that stops in the middle holds its slot no longer. The server
		// clears it at the body's end.
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(s.opt.BodyTimeout))
	}
	s.mux.ServeHTTP(w, r)
}

// isStream reports whether r asks for an event stream: the two SSE routes, and a GET on a mounted
// handler that accepts text/event-stream (MCP's).
func isStream(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	p := r.URL.Path
	if p == "/api/events" || (strings.HasPrefix(p, "/api/jobs/") && strings.HasSuffix(p, "/events")) {
		return true
	}
	return !strings.HasPrefix(p, "/api/") && acceptsEventStream(r)
}

func acceptsEventStream(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream")
}

// localPort is the port of the listener the request arrived on, or -1 when unknown (a handler
// called directly).
func localPort(r *http.Request) int {
	addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok || addr == nil {
		return -1
	}
	if tcp, ok := addr.(*net.TCPAddr); ok {
		return tcp.Port
	}
	_, p, err := net.SplitHostPort(addr.String())
	if err != nil {
		return -1
	}
	n, err := strconv.Atoi(p)
	if err != nil {
		return -1
	}
	return n
}

// hostAllowed is the DNS-rebinding defence.
func (s *Server) hostAllowed(host string, port int) bool {
	host = strings.TrimSpace(host)
	if host == "" {
		return false // HTTP/1.1 requires Host
	}
	name, portPart := splitHost(host)
	if name == "" {
		return false
	}
	if portPart != "" {
		n, err := strconv.Atoi(portPart)
		if err != nil || n < 0 || n > 65535 || len(portPart) > 5 {
			return false
		}
		if port >= 0 && n != port {
			return false
		}
	}
	if strings.HasPrefix(name, "[") {
		// An IPv6 literal: a DNS name never holds a colon, so nothing rebindable passes.
		return net.ParseIP(name[1:len(name)-1]) != nil
	}
	if ip := net.ParseIP(name); ip != nil && ip.To4() != nil && strings.Count(name, ".") == 3 {
		return true
	}
	return s.hosts[strings.ToLower(name)]
}

// splitHost splits a Host header into its name (an IPv6 literal keeps its brackets) and port.
func splitHost(host string) (name, port string) {
	if strings.HasPrefix(host, "[") {
		end := strings.IndexByte(host, ']')
		if end < 0 {
			return "", ""
		}
		name, rest := host[:end+1], host[end+1:]
		if rest == "" {
			return name, ""
		}
		if !strings.HasPrefix(rest, ":") || len(rest) == 1 {
			return "", ""
		}
		return name, rest[1:]
	}
	if i := strings.LastIndexByte(host, ':'); i >= 0 {
		if i == len(host)-1 {
			return "", ""
		}
		return host[:i], host[i+1:]
	}
	return host, ""
}

// sameOrigin is the cross-site request defence: no Origin (not a page) or this listener's own.
func sameOrigin(r *http.Request, port int) bool {
	switch strings.ToLower(r.Header.Get("Sec-Fetch-Site")) {
	case "cross-site", "same-site":
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" || u.User != nil || (u.Path != "" && u.Path != "/") ||
		u.RawQuery != "" || u.Fragment != "" || u.Host == "" {
		return false // includes "null": a sandboxed frame or a file: page
	}
	oname, oport := splitHost(u.Host)
	if oport == "" {
		oport = "80"
	}
	rname, _ := splitHost(strings.TrimSpace(r.Host))
	if !strings.EqualFold(oname, rname) {
		return false
	}
	if port >= 0 {
		return oport == strconv.Itoa(port)
	}
	_, rport := splitHost(strings.TrimSpace(r.Host))
	if rport == "" {
		rport = "80"
	}
	return oport == rport
}

type authKind int

const (
	authAPI    authKind = iota // bearer header only
	authStream                 // bearer header, or ?access_token= on GET
	authMount                  // bearer header, or ?access_token= on a GET accepting an event stream
)

// authed wraps a handler in the token gate.
func (s *Server) authed(next http.HandlerFunc, kind authKind) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.authorized(r, kind) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="jkd"`)
			writeError(w, http.StatusUnauthorized, "missing or invalid bearer token", CodeAuth, nil)
			return
		}
		next(w, r)
	}
}

func (s *Server) authorized(r *http.Request, kind authKind) bool {
	if s.tokenValid(bearer(r.Header.Get("Authorization"))) {
		return true
	}
	if r.Method != http.MethodGet {
		return false
	}
	switch kind {
	case authStream:
	case authMount:
		if !acceptsEventStream(r) {
			return false
		}
	default:
		return false
	}
	return s.tokenValid(r.URL.Query().Get("access_token"))
}

// bearer is the credential of a Bearer header; the scheme is case-insensitive (RFC 9110 §11.1).
func bearer(h string) string {
	const scheme = "bearer "
	if len(h) < len(scheme) || !strings.EqualFold(h[:len(scheme)], scheme) {
		return ""
	}
	return strings.TrimSpace(h[len(scheme):])
}

// tokenValid reports whether presented is the daemon's token.
func (s *Server) tokenValid(presented string) bool {
	return presented != "" && equalSecret(presented, string(s.token))
}

// equalSecret compares in constant time.
func equalSecret(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
