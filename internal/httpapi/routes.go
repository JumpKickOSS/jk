package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// EpochHeader carries the epoch a page latched. A request naming another epoch is a 409, so a tab
// left open across a daemon restart reloads instead of mixing two daemons' answers.
const EpochHeader = "X-Jk-Daemon-Epoch"

// routes registers the REST surface. ROUTES.md is the table with each route's Java predecessor.
// A route that takes a directory or a file from the request names where, through confined
// (confine.go): those paths stay inside the workspaces the daemon serves.
func (s *Server) routes() {
	m := s.mux
	api := func(pattern string, h http.HandlerFunc) { m.Handle(pattern, s.authed(s.epochGate(h), authAPI)) }

	m.HandleFunc("GET /api/identity", s.identity)
	// Exempt from the epoch gate: status is how a page learns the epoch.
	m.Handle("GET /api/status", s.authed(s.status, authAPI))
	api("POST /api/jobs", s.confined(s.submit, jobPaths...))
	api("GET /api/jobs/{id}", s.job)
	api("POST /api/jobs/{id}/cancel", s.control("cancel"))
	api("POST /api/jobs/{id}/suspend", s.control("suspend"))
	api("POST /api/jobs/{id}/resume", s.control("resume"))
	api("POST /api/cancel", s.confined(s.cancel, inBody("dir")))
	m.Handle("GET /api/jobs/{id}/events", s.authed(s.epochGate(s.jobStream), authStream))
	m.Handle("GET /api/events", s.authed(s.dashboardStream, authStream))
	api("POST /api/events/{stream}", s.presence)
	api("GET /api/project", s.confined(s.project, inQuery("dir")))
	api("GET /api/project/model", s.confined(s.projectModel, inQuery("dir")))
	api("GET /api/history", s.confined(s.history, inQuery("dir"), historyQuery("before")))
	api("GET /api/history/{id}", s.confined(s.record, historySegment("id")))
	api("GET /api/history/{id}/details", s.confined(s.details, historySegment("id")))
	api("GET /api/config", s.config)
	api("GET /api/toolchains", s.toolchains)
	api("GET /api/decisions", s.decisions)
	api("GET /api/decisions/{id}", s.decision)
	api("POST /api/decisions/{id}", s.answerDecision)
	// Every other /api path: token first (an unknown path tells a tokenless caller nothing), then
	// 405 with Allow when another method has a route there, else 404.
	m.Handle("/api/", s.authed(s.apiFallback, authAPI))
	m.Handle("/api", s.authed(s.apiFallback, authAPI))
}

// epochGate refuses a request whose epoch header names another process. A request without the
// header (the CLI, curl, an editor) passes.
func (s *Server) epochGate(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if e := strings.TrimSpace(r.Header.Get(EpochHeader)); e != "" && e != s.epoch {
			writeJSON(w, http.StatusConflict, map[string]any{"error": "daemon-epoch-mismatch", "daemonEpoch": s.epoch})
			return
		}
		next(w, r)
	}
}

func (s *Server) apiFallback(w http.ResponseWriter, r *http.Request) {
	var allow []string
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
		probe := r.Clone(r.Context())
		probe.Method = method
		if _, pattern := s.mux.Handler(probe); pattern != "" && pattern != "/api/" && pattern != "/api" && pattern != "/" {
			allow = append(allow, method)
			if method == http.MethodGet {
				allow = append(allow, http.MethodHead)
			}
		}
	}
	if len(allow) > 0 {
		w.Header().Set("Allow", strings.Join(allow, ", "))
		writeError(w, http.StatusMethodNotAllowed, "method not allowed", CodeMethodNotFound, nil)
		return
	}
	writeError(w, http.StatusNotFound, "no such endpoint", CodeMethodNotFound, nil)
}

func (s *Server) identity(w http.ResponseWriter, r *http.Request) {
	if s.opt.Identity == nil {
		writeError(w, http.StatusNotFound, "no identity", CodeMethodNotFound, nil)
		return
	}
	writeJSON(w, http.StatusOK, s.opt.Identity)
}

// status answers daemon/status, with the process epoch beside it in a header so the page can
// latch it without the result growing a field the socket does not have.
func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	if s.opt.Status == nil {
		unsupported(w)
		return
	}
	w.Header().Set(EpochHeader, s.epoch)
	s.reply(w, r, http.StatusOK, func(ctx context.Context) (json.RawMessage, error) { return s.opt.Status.Status(ctx) })
}

// submit is job/submit, detached: 202 with the JobOutcome naming the job; its progress is
// GET /api/jobs/{id}/events (or the dashboard stream).
func (s *Server) submit(w http.ResponseWriter, r *http.Request) {
	if s.opt.Jobs == nil {
		unsupported(w)
		return
	}
	body, ok := s.readObject(w, r)
	if !ok {
		return
	}
	var verb string
	if raw, ok := body["verb"]; ok {
		_ = json.Unmarshal(raw, &verb)
	}
	allowed := s.opt.JobVerbs
	if allowed == nil {
		allowed = DefaultJobVerbs
	}
	if !slices.Contains(allowed, verb) {
		writeError(w, http.StatusForbidden, fmt.Sprintf("verb %q is not one POST /api/jobs starts (%s); the operator lists more with [agent] http-verbs in jk's config.toml, or runs it with the jk CLI",
			verb, strings.Join(allowed, ", ")), CodeInvalidParams, nil)
		return
	}
	// A job from HTTP gets the daemon's minimal environment, never one the request names.
	delete(body, "env")
	body["detach"] = json.RawMessage("true")
	if _, ok := body["trigger"]; !ok {
		body["trigger"] = json.RawMessage(`"web"`)
	}
	if _, ok := body["origin"]; !ok {
		body["origin"] = json.RawMessage(strconv.Quote("http-" + strconv.FormatInt(time.Now().UnixNano(), 36)))
	}
	params, _ := json.Marshal(body)
	s.reply(w, r, http.StatusAccepted, func(ctx context.Context) (json.RawMessage, error) {
		return s.opt.Jobs.Submit(ctx, params)
	})
}

func (s *Server) job(w http.ResponseWriter, r *http.Request) {
	if s.opt.Jobs == nil {
		unsupported(w)
		return
	}
	id, ok := jobID(w, r)
	if !ok {
		return
	}
	info, err := s.opt.Jobs.Job(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeRaw(w, http.StatusOK, info.Summary)
}

// control is POST /api/jobs/{id}/cancel|suspend|resume.
func (s *Server) control(verb string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.opt.Jobs == nil {
			unsupported(w)
			return
		}
		id, ok := jobID(w, r)
		if !ok {
			return
		}
		if !s.drain(w, r) {
			return
		}
		s.reply(w, r, http.StatusOK, func(ctx context.Context) (json.RawMessage, error) {
			switch verb {
			case "suspend":
				return s.opt.Jobs.Suspend(ctx, id)
			case "resume":
				return s.opt.Jobs.Resume(ctx, id)
			}
			p, _ := json.Marshal(map[string]int64{"job": id})
			return s.opt.Jobs.Cancel(ctx, p)
		})
	}
}

// cancel is job/cancel with its own params: a job, or every live job under a dir.
func (s *Server) cancel(w http.ResponseWriter, r *http.Request) {
	if s.opt.Jobs == nil {
		unsupported(w)
		return
	}
	body, ok := s.readObject(w, r)
	if !ok {
		return
	}
	params, _ := json.Marshal(body)
	s.reply(w, r, http.StatusOK, func(ctx context.Context) (json.RawMessage, error) { return s.opt.Jobs.Cancel(ctx, params) })
}

// project is project/info: ?dir= (required) and ?member=.
func (s *Server) project(w http.ResponseWriter, r *http.Request) {
	if s.opt.Projects == nil {
		unsupported(w)
		return
	}
	q := r.URL.Query()
	if !onlyParams(w, q, "dir", "member") {
		return
	}
	dir := q.Get("dir")
	if dir == "" {
		writeError(w, http.StatusBadRequest, "dir is required", CodeInvalidParams, nil)
		return
	}
	p := map[string]string{"dir": dir}
	if m := q.Get("member"); m != "" {
		p["member"] = m
	}
	params, _ := json.Marshal(p)
	s.reply(w, r, http.StatusOK, func(ctx context.Context) (json.RawMessage, error) {
		return s.opt.Projects.ProjectInfo(ctx, params)
	})
}

// projectModel is the packs' IDE model of dir (ide/model), the first pack's document, in the
// view asked for (the pack's word): what an editor extension imports the project from.
func (s *Server) projectModel(w http.ResponseWriter, r *http.Request) {
	if s.opt.Ide == nil {
		unsupported(w)
		return
	}
	q := r.URL.Query()
	if !onlyParams(w, q, "dir", "view") {
		return
	}
	if q.Get("dir") == "" {
		writeError(w, http.StatusBadRequest, "dir is required", CodeInvalidParams, nil)
		return
	}
	params, _ := json.Marshal(map[string]any{"dir": q.Get("dir"), "view": q.Get("view"), "sources": true})
	s.reply(w, r, http.StatusOK, func(ctx context.Context) (json.RawMessage, error) {
		return s.opt.Ide.IdeModel(ctx, params)
	})
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	if s.opt.History == nil {
		unsupported(w)
		return
	}
	q := r.URL.Query()
	if !onlyParams(w, q, "dir", "before", "since", "limit") {
		return
	}
	hq := HistoryQuery{Dir: q.Get("dir"), Before: q.Get("before"), Limit: 200}
	if v := q.Get("since"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, "since is a Unix time in milliseconds", CodeInvalidParams, nil)
			return
		}
		hq.Since = n
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeError(w, http.StatusBadRequest, "limit is a positive number", CodeInvalidParams, nil)
			return
		}
		hq.Limit = min(n, 500)
	}
	s.reply(w, r, http.StatusOK, func(ctx context.Context) (json.RawMessage, error) { return s.opt.History.History(ctx, hq) })
}

func (s *Server) record(w http.ResponseWriter, r *http.Request) {
	if s.opt.History == nil {
		unsupported(w)
		return
	}
	id, ok := historySegmentID(w, r, "id")
	if !ok {
		return
	}
	s.reply(w, r, http.StatusOK, func(ctx context.Context) (json.RawMessage, error) { return s.opt.History.Record(ctx, id) })
}

func (s *Server) details(w http.ResponseWriter, r *http.Request) {
	if s.opt.History == nil {
		unsupported(w)
		return
	}
	id, ok := historySegmentID(w, r, "id")
	if !ok {
		return
	}
	ctype, body, err := s.opt.History.Details(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if ctype == "" {
		ctype = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		s.writeBody(w, body)
	}
}

func (s *Server) config(w http.ResponseWriter, r *http.Request) {
	if s.opt.Config == nil {
		unsupported(w)
		return
	}
	s.reply(w, r, http.StatusOK, func(ctx context.Context) (json.RawMessage, error) { return s.opt.Config.Config(ctx) })
}

func (s *Server) toolchains(w http.ResponseWriter, r *http.Request) {
	if s.opt.Toolchains == nil {
		unsupported(w)
		return
	}
	s.reply(w, r, http.StatusOK, func(ctx context.Context) (json.RawMessage, error) { return s.opt.Toolchains.Toolchains(ctx) })
}

func (s *Server) decisions(w http.ResponseWriter, r *http.Request) {
	if s.opt.Decisions == nil {
		unsupported(w)
		return
	}
	s.reply(w, r, http.StatusOK, func(ctx context.Context) (json.RawMessage, error) { return s.opt.Decisions.Decisions(ctx) })
}

func (s *Server) decision(w http.ResponseWriter, r *http.Request) {
	if s.opt.Decisions == nil {
		unsupported(w)
		return
	}
	id, ok := segment(w, r, "id")
	if !ok {
		return
	}
	s.reply(w, r, http.StatusOK, func(ctx context.Context) (json.RawMessage, error) { return s.opt.Decisions.Decision(ctx, id) })
}

// reply runs one backend call and writes its JSON (headers alone for a HEAD).
func (s *Server) reply(w http.ResponseWriter, r *http.Request, status int, call func(context.Context) (json.RawMessage, error)) {
	out, err := call(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		return
	}
	writeRaw(w, status, out)
}

// answerDecision is POST /api/decisions/{id}.
func (s *Server) answerDecision(w http.ResponseWriter, r *http.Request) {
	if s.opt.Decisions == nil {
		unsupported(w)
		return
	}
	id, ok := segment(w, r, "id")
	if !ok {
		return
	}
	body, ok := s.readObject(w, r)
	if !ok {
		return
	}
	var action string
	if raw, ok := body["action"]; !ok || json.Unmarshal(raw, &action) != nil || (action != "accept" && action != "decline") {
		writeError(w, http.StatusBadRequest, `action is "accept" or "decline"`, CodeInvalidParams, nil)
		return
	}
	params, _ := json.Marshal(body)
	out, err := s.opt.Decisions.Answer(r.Context(), id, params)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeRaw(w, http.StatusOK, out)
}

// readObject reads a JSON object body under the cap and the body deadline.
func (s *Server) readObject(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, bool) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(s.opt.BodyTimeout))
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
				"error": "request body too large", "code": CodeInvalidRequest, "maxBytes": tooBig.Limit,
			})
			return nil, false
		}
		writeError(w, http.StatusBadRequest, "could not read the request body", CodeInvalidRequest, nil)
		return nil, false
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return map[string]json.RawMessage{}, true
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		writeError(w, http.StatusBadRequest, "the body is a JSON object", CodeParseError, nil)
		return nil, false
	}
	return body, true
}

// drain reads and discards an optional body (a POST with no params), still under the cap.
func (s *Server) drain(w http.ResponseWriter, r *http.Request) bool {
	_, ok := s.readObject(w, r)
	return ok
}

// fail answers a backend error.
func (s *Server) fail(w http.ResponseWriter, err error) {
	code, data := int64(CodeRequestFailed), json.RawMessage(nil)
	var coded interface{ ErrorCode() int64 }
	if errors.As(err, &coded) {
		code = coded.ErrorCode()
	}
	var withData interface{ ErrorData() json.RawMessage }
	if errors.As(err, &withData) {
		data = withData.ErrorData()
	}
	if errors.Is(err, context.Canceled) {
		code = CodeRequestCancelled
	} else if errors.Is(err, context.DeadlineExceeded) {
		code = CodeDeadline
	}
	status := statusFor(code)
	if status >= 500 && status != http.StatusNotImplemented {
		s.opt.Logf("httpapi: %v", err)
	}
	if code == CodeQueueWait || code == CodeMemoryBudget || code == CodeShuttingDown {
		w.Header().Set("Retry-After", "1")
	}
	writeError(w, status, err.Error(), code, data)
}

// statusFor maps a JSON-RPC code to an HTTP status. An unknown code in jk's range reads as
// request-failed, as the protocol says.
func statusFor(code int64) int {
	switch code {
	case CodeParseError, CodeInvalidRequest, CodeInvalidParams:
		return http.StatusBadRequest
	case CodeMethodNotFound, CodeUnknownJob:
		return http.StatusNotFound
	case CodeAlreadyRunning, CodeVersionSkew:
		return http.StatusConflict
	case CodeAuth:
		return http.StatusForbidden
	case CodeUnsupported:
		return http.StatusNotImplemented
	case CodeShuttingDown, CodeQueueWait, CodeMemoryBudget, CodeRequestCancelled:
		return http.StatusServiceUnavailable
	case CodeDeadline:
		return http.StatusGatewayTimeout
	case CodeDisk:
		return http.StatusInsufficientStorage
	}
	return http.StatusInternalServerError
}

func unsupported(w http.ResponseWriter) {
	writeError(w, http.StatusNotImplemented, "not served by this daemon", CodeUnsupported, nil)
}

func jobID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "a job id is a positive integer", CodeInvalidParams, nil)
		return 0, false
	}
	return id, true
}

// segment is a path value restricted to one segment of letters, digits, '.', '-', '_' and ':'.
func segment(w http.ResponseWriter, r *http.Request, name string) (string, bool) {
	v := r.PathValue(name)
	ok := v != "" && len(v) <= 200 && v != "." && v != ".."
	for _, c := range v {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_' || c == ':') {
			ok = false
			break
		}
	}
	if !ok {
		writeError(w, http.StatusBadRequest, "malformed "+name, CodeInvalidParams, nil)
	}
	return v, ok
}

// historySegmentID is a history id from the path, as GET /api/history gives it: "<build>@<workspace>",
// a positive build number and an absolute path (the page escapes the separators as %2F, so the id
// is one segment). The workspace was already held to Options.Confine (historySegment); here the
// shape: no control character, at most 4096 bytes.
func historySegmentID(w http.ResponseWriter, r *http.Request, name string) (string, bool) {
	v := r.PathValue(name)
	n, ws, found := strings.Cut(v, "@")
	build, err := strconv.ParseInt(n, 10, 64)
	ok := found && err == nil && build > 0 && len(v) <= 4096 && filepath.IsAbs(ws) &&
		!strings.ContainsFunc(v, func(c rune) bool { return c < 0x20 || c == 0x7f })
	if !ok {
		writeError(w, http.StatusBadRequest, "malformed "+name+": a history id is <build>@<absolute workspace path>, as GET /api/history gives it", CodeInvalidParams, nil)
	}
	return v, ok
}

// onlyParams refuses a query parameter the route does not read, so a typo is not silently a
// different request.
func onlyParams(w http.ResponseWriter, q map[string][]string, known ...string) bool {
	for k := range q {
		found := false
		for _, n := range known {
			if k == n {
				found = true
				break
			}
		}
		if !found {
			writeError(w, http.StatusBadRequest, "unknown query parameter: "+k, CodeInvalidParams, nil)
			return false
		}
	}
	return true
}

func writeError(w http.ResponseWriter, status int, msg string, code int64, data json.RawMessage) {
	body := map[string]any{"error": msg, "code": code}
	if len(data) > 0 {
		body["data"] = data
	}
	writeJSON(w, status, body)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		b = []byte(`{"error":"could not encode the answer","code":-32603}`)
		status = http.StatusInternalServerError
	}
	writeRaw(w, status, b)
}

func writeRaw(w http.ResponseWriter, status int, b []byte) {
	if len(b) == 0 {
		b = []byte("null")
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Length", strconv.Itoa(len(b)+1))
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(writeLimit))
	w.WriteHeader(status)
	_, _ = w.Write(b)
	_, _ = w.Write([]byte("\n"))
}

// writeLimit bounds a plain answer's write; streams use Options.WriteTimeout per frame.
var writeLimit = 30 * time.Second

// writeBody writes a large body in slices, each under its own write deadline, so a slow client
// that keeps reading gets all of it and one that stopped is cut off.
func (s *Server) writeBody(w http.ResponseWriter, b []byte) {
	rc := http.NewResponseController(w)
	for len(b) > 0 {
		n := min(len(b), 64<<10)
		_ = rc.SetWriteDeadline(time.Now().Add(s.opt.WriteTimeout))
		if _, err := w.Write(b[:n]); err != nil {
			return
		}
		b = b[n:]
	}
}
