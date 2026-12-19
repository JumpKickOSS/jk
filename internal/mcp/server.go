package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/osfile"
)

// Options configure a [Server].
type Options struct {
	// Name and Version are serverInfo. Version also keys stored sessions: a
	// session another version stored is not answered.
	Name    string
	Version string
	// Catalog is the tools, resources and prompts served.
	Catalog Catalog
	// AllTools lists every tool on every tools/list ([mcp] tools = "all");
	// otherwise the catalog's default list unless the call asks extended.
	AllTools bool
	// MaxSessions bounds the loaded sessions (default 256).
	MaxSessions int
	// SessionExpiry ends a session idle this long (default 24h; negative: never).
	SessionExpiry time.Duration
	// Store keeps sessions beyond the table. Optional.
	Store SessionStore
	// ResolveDir turns a user's dir (a Jk-Project header, a dir argument) into
	// the key the daemon uses. Default: ~ expanded, absolute, cleaned.
	ResolveDir func(string) (string, error)
	// Confine holds every dir argument and every argument a tool's spec names
	// in Paths to the session's workspace and the declared roots.
	Confine Confinement
	// MaxBodyBytes caps a POST body (default 64 KiB).
	MaxBodyBytes int64
	// MaxEventStreams caps concurrent GET event streams (default 16).
	MaxEventStreams int
	// MaxTextBytes cuts a tool's text answer past this many bytes, saying so
	// (default 96,000: a 32,000-token budget). Tools cut their own answers to
	// their own budgets first; this is the backstop.
	MaxTextBytes int
	// Now is the clock (default time.Now).
	Now func() time.Time
	// OnWorkspace, when set, is told a session's workspace on the session's first tool call
	// that has one (jkd marks the workspace graph-active). It runs on its own goroutine.
	OnWorkspace func(root string)
	// Postscript, when set, is asked after every tool's answer for the lines to end it with, given
	// the call's directory and the answer's text: what a job the call ran did to the project that
	// the agent must hear whichever tool ran it (jkd: the form notice, which the agent commits).
	Postscript func(dir, text string) string
}

// Server is the MCP server: one method table behind two transports, an
// [http.Handler] (ServeHTTP, Streamable HTTP) and newline-delimited stdio
// (ServeStdio).
type Server struct {
	opt      Options
	tools    map[string]Tool
	order    []string
	sessions *sessions
	anon     *scope // calls from no session

	streamsMu sync.Mutex
	streams   map[*eventStream]struct{}
}

// NewServer is a server for opt. Every default name must be a registered
// tool, and no two tools may share a name.
func NewServer(opt Options) (*Server, error) {
	if opt.Catalog == nil {
		return nil, errors.New("mcp: no catalog")
	}
	if opt.Name == "" {
		opt.Name = "jkd"
	}
	if opt.MaxSessions <= 0 {
		opt.MaxSessions = 256
	}
	if opt.SessionExpiry == 0 {
		opt.SessionExpiry = 24 * time.Hour
	}
	if opt.ResolveDir == nil {
		opt.ResolveDir = ResolveUserDir
	}
	if opt.MaxBodyBytes <= 0 {
		opt.MaxBodyBytes = 64 << 10
	}
	if opt.MaxEventStreams <= 0 {
		opt.MaxEventStreams = 16
	}
	if opt.MaxTextBytes <= 0 {
		opt.MaxTextBytes = graph.BudgetBytes(32_000)
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}
	s := &Server{opt: opt, tools: map[string]Tool{}, anon: newScope(), streams: map[*eventStream]struct{}{}}
	for _, t := range opt.Catalog.Tools() {
		name := t.Spec().Name
		if _, dup := s.tools[name]; dup {
			return nil, fmt.Errorf("mcp: duplicate tool %s", name)
		}
		s.tools[name] = t
		s.order = append(s.order, name)
	}
	for _, name := range opt.Catalog.Default("") {
		if _, ok := s.tools[name]; !ok {
			return nil, fmt.Errorf("mcp: the default list names an unregistered tool %s", name)
		}
	}
	expiry := opt.SessionExpiry
	if expiry < 0 {
		expiry = 0
	}
	s.sessions = &sessions{live: map[string]*Session{}, max: opt.MaxSessions, expiry: expiry, store: opt.Store,
		version: opt.Version, now: opt.Now}
	return s, nil
}

// Counts is the session table's bound and load.
func (s *Server) Counts() SessionCounts { return s.sessions.counts() }

// Close ends every loaded session (their pending questions fail, their calls
// are cancelled) and every event stream. Stored sessions stay stored.
func (s *Server) Close() {
	s.sessions.closeAll()
	s.streamsMu.Lock()
	for es := range s.streams {
		es.close()
	}
	s.streamsMu.Unlock()
}

// NotifyToolsChanged tells every open event stream the tool list changed.
func (s *Server) NotifyToolsChanged() {
	s.broadcast(notificationBytes("notifications/tools/list_changed", nil))
}

// ResolveUserDir is the default [Options.ResolveDir]: "~" and "~/…" from the
// user's home, then absolute and clean.
func ResolveUserDir(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("empty dir")
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, dir[1:])
	}
	return filepath.Abs(dir)
}

// exchange is one transport request's context: who sent it and the way back.
type exchange struct {
	session *Session
	out     outbound
	pin     string
	// scope is where calls without a session are kept for cancellation.
	scope *scope
	// opened is the session initialize minted.
	opened *Session
	// status and retryAfter are an HTTP refusal (0: none).
	status     int
	retryAfter time.Duration
	// revision governs batches.
	revision Revision
	// env is the environment the exchange's calls run in (its session's, env.go), nil for none.
	env map[string]string
	// cli says the answers name jk's command line as the next call (CallsHeader).
	cli bool
	// listed are the tools the client lists (ToolsHeader), nil for the catalog's default.
	listed []string
}

// parseTools reads a ToolsHeader value: registered tool names, comma-separated, each once; ""
// is none.
func (s *Server) parseTools(v string) ([]string, error) {
	var out []string
	for _, n := range strings.Split(v, ",") {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if _, ok := s.tools[n]; !ok {
			why := "no tool " + n
			if near := nearest(n, s.order); near != "" {
				why += " (did you mean " + near + "?)"
			}
			return nil, fmt.Errorf("%s; tools: %s", why, strings.Join(s.order, ", "))
		}
		if slices.Contains(out, n) {
			return nil, fmt.Errorf("%s is named twice", n)
		}
		out = append(out, n)
	}
	return out, nil
}

// handleBody answers one body (a message or, where the revision allows, a
// batch): the response bytes, or nil when nothing is answered.
func (s *Server) handleBody(ctx context.Context, ex *exchange, body []byte) []byte {
	single, batch, perr := classify(body)
	if perr != nil {
		return errorBytes(nil, perr)
	}
	if single != nil {
		return s.handleOne(ctx, ex, single)
	}
	if !ex.revision.Batches() {
		return errorBytes(nil, Errorf(CodeInvalidRequest, "invalid request: this protocol revision has no JSON-RPC batches"))
	}
	if len(batch) == 0 {
		return errorBytes(nil, Errorf(CodeInvalidRequest, "invalid request: empty batch"))
	}
	var out [][]byte
	for _, item := range batch {
		trimmed := strings.TrimSpace(string(item))
		if !strings.HasPrefix(trimmed, "{") {
			out = append(out, errorBytes(nil, Errorf(CodeInvalidRequest, "invalid request: expected object")))
			continue
		}
		if r := s.handleOne(ctx, ex, item); r != nil {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil
	}
	b := []byte{'['}
	for i, r := range out {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, r...)
	}
	return append(b, ']')
}

// handleOne answers one message.
func (s *Server) handleOne(ctx context.Context, ex *exchange, raw json.RawMessage) []byte {
	m, err := parseMessage(raw)
	if err != nil {
		return errorBytes(nil, Errorf(CodeParseError, "parse error: %v", err))
	}
	if m.isResponse() {
		if ex.session != nil {
			ex.session.answer(m, raw)
		}
		return nil
	}
	if !m.HasMethod {
		if m.isNotification() {
			return nil
		}
		return errorBytes(m.ID, Errorf(CodeInvalidRequest, "invalid request: missing method"))
	}
	result, rerr := s.route(ctx, ex, m)
	if m.isNotification() {
		return nil
	}
	if rerr != nil {
		var e *Error
		if !errors.As(rerr, &e) {
			e = &Error{Code: CodeInternal, Message: "internal error: " + rerr.Error()}
		}
		return errorBytes(m.ID, e)
	}
	if result == nil {
		// A notification-shaped method sent with an id is a request; a client
		// that waits for its answer must get one.
		result = Object{}
	}
	return resultBytes(m.ID, result)
}

// route is the method table. Every capability initialize declares has an arm
// here, and every arm a capability.
func (s *Server) route(ctx context.Context, ex *exchange, m *message) (result any, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = &Error{Code: CodeInternal, Message: fmt.Sprintf("internal error: %v", p)}
		}
	}()
	if m.Method == "initialize" {
		return s.initialize(ex, m.Params)
	}
	if ex.session == nil && ex.pin != "" {
		ex.status = 400
		return nil, Errorf(CodeRequestFailed, "no Mcp-Session-Id: send initialize first")
	}
	switch m.Method {
	case "notifications/initialized", "initialized":
		return nil, nil
	case "notifications/cancelled":
		s.scopeOf(ex).cancel(m.Params)
		return nil, nil
	case "ping":
		return Object{}, nil
	case "tools/list":
		return s.listTools(ex, m.Params), nil
	case "tools/call":
		return s.callTool(ctx, ex, m)
	case "resources/list":
		var rows []Object
		for _, r := range s.opt.Catalog.Resources() {
			rows = append(rows, Obj("uri", r.URI, "name", r.URI, "description", r.Description, "mimeType", r.MimeType))
		}
		return Obj("resources", nonNil(rows)), nil
	case "resources/read":
		uri, _ := m.Params["uri"].(string)
		if uri == "" {
			return nil, InvalidParams("resources/read requires uri")
		}
		c := s.newCall(ex, "", map[string]any{}, nil)
		rc, err := s.opt.Catalog.ReadResource(ctx, c, uri)
		if err != nil {
			return nil, err
		}
		return Obj("contents", []Object{Obj("uri", rc.URI, "mimeType", rc.MimeType, "text", rc.Text)}), nil
	case "prompts/list":
		var rows []Object
		for _, p := range s.opt.Catalog.Prompts() {
			rows = append(rows, Obj("name", p.Name, "description", p.Description))
		}
		return Obj("prompts", nonNil(rows)), nil
	case "prompts/get":
		name, _ := m.Params["name"].(string)
		if strings.TrimSpace(name) == "" {
			return nil, InvalidParams("prompts/get requires name")
		}
		for _, p := range s.opt.Catalog.Prompts() {
			if p.Name == name {
				return Obj("description", p.Description, "messages", []Object{
					Obj("role", "user", "content", Obj("type", "text", "text", p.Text))}), nil
			}
		}
		return nil, InvalidParams("unknown prompt: %s", name)
	case "logging/setLevel":
		return Object{}, nil // a declared capability; the daemon's log level is its own
	}
	return nil, Errorf(CodeMethodNotFound, "method not found: %s", m.Method)
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func (s *Server) scopeOf(ex *exchange) *scope {
	if ex.session != nil {
		return ex.session.scope
	}
	if ex.scope != nil {
		return ex.scope
	}
	return s.anon
}

// initialize opens the session an initialize asks for, pinned to the
// exchange's project when it names one.
func (s *Server) initialize(ex *exchange, params map[string]any) (any, error) {
	requested, _ := params["protocolVersion"].(string)
	rev := Negotiate(requested)
	modes := declaredModes(params["capabilities"], rev)
	client := ""
	if info, ok := params["clientInfo"].(map[string]any); ok {
		client, _ = info["name"].(string)
	}
	sess, err := s.sessions.open(client, ex.pin, rev, modes, ex.env)
	if err != nil {
		var full *errFull
		if errors.As(err, &full) {
			ex.status = 503
			ex.retryAfter = full.retryAfter
			return nil, Errorf(CodeRequestFailed, "%s", full.Error())
		}
		return nil, err
	}
	ex.opened = sess
	caps := Obj(
		// A client that reconnects to a newer daemon is told the list may have changed.
		"tools", Obj("listChanged", true),
		"resources", Obj("subscribe", false, "listChanged", false),
		"prompts", Obj("listChanged", false),
		"logging", Object{},
	)
	reply := Obj("protocolVersion", string(rev), "capabilities", caps,
		"serverInfo", Obj("name", s.opt.Name, "version", s.opt.Version))
	// No instructions: a host shows them on every request, and on the agent bench (r74b, JK-SW4M0)
	// their loop added a closing build turn; AGENTS.md's section and the cards say what an agent
	// needs. The field is optional in InitializeResult, so it is left out.
	return reply, nil
}

// listTools answers the tools the client chose (ToolsHeader), else the default
// list, or every tool when the server is set to or the call asks extended: true.
func (s *Server) listTools(ex *exchange, params map[string]any) any {
	extended, _ := ParseBool(params["extended"])
	names := s.listedNames(ex, extended)
	pinned := ex.session != nil && ex.session.Pinned()
	rows := make([]Object, 0, len(names))
	for _, n := range names {
		rows = append(rows, s.tools[n].Spec().Card(pinned))
	}
	return Obj("tools", rows)
}

// listedNames is the tools tools/list gives the exchange's client (listTools).
func (s *Server) listedNames(ex *exchange, extended bool) []string {
	project := ""
	if ex.session != nil {
		project = ex.session.Project()
	}
	names := slices.DeleteFunc(s.opt.Catalog.Default(project), func(n string) bool { return s.tools[n] == nil })
	if s.opt.AllTools || extended || len(names) == 0 {
		names = s.order
	}
	if len(ex.listed) > 0 && !extended {
		names = ex.listed
	} else {
		names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return s.tools[n].Spec().OnRequest })
	}
	return names
}

// Listing is the tools/list reply for a session that is pinned or not, as
// bytes: what a test holds to the byte ceilings.
func (s *Server) Listing(extended, pinned bool) []byte {
	return s.ListingOf(nil, extended, pinned)
}

// ListingOf is Listing for a client that lists only the tools named (ToolsHeader); nil names
// none, the catalog's default.
func (s *Server) ListingOf(names []string, extended, pinned bool) []byte {
	ex := &exchange{listed: names}
	if pinned {
		ex.session = &Session{project: "/pinned"}
	}
	return MustMarshal(s.listTools(ex, map[string]any{"extended": extended}))
}

func (s *Server) newCall(ex *exchange, name string, args map[string]any, token any) *Call {
	return &Call{Name: name, Args: args, Token: token, session: ex.session, out: ex.out, server: s, env: ex.env, cli: ex.cli, listed: ex.listed, sent: -1}
}

// callTool dispatches one tools/call. An unbound session whose call carries
// dir is bound to it (bind binds explicitly).
func (s *Server) callTool(ctx context.Context, ex *exchange, m *message) (any, error) {
	name, _ := m.Params["name"].(string)
	if strings.TrimSpace(name) == "" {
		return nil, InvalidParams("tools/call requires name")
	}
	tool, ok := s.tools[name]
	if !ok {
		return nil, InvalidParams("unknown tool: %s", name)
	}
	args, _ := m.Params["arguments"].(map[string]any)
	if args == nil {
		args = map[string]any{}
	}
	var token any
	if meta, ok := m.Params["_meta"].(map[string]any); ok {
		switch t := meta["progressToken"].(type) {
		case json.Number:
			token = t
		case string:
			if strings.TrimSpace(t) != "" {
				token = t
			}
		}
	}
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	flight, done := s.scopeOf(ex).add(m.ID, token, cancel)
	defer done()
	c := s.newCall(ex, name, args, token)
	c.flight = flight
	res, err := s.dispatch(callCtx, tool, c)
	if err != nil {
		return nil, err
	}
	return res, nil
}

// dispatch runs one tool for c: an unbound session whose call carries dir is
// bound to it first (bind binds explicitly), a refused argument becomes a
// result flagged isError, and the text is cut to the backstop.
func (s *Server) dispatch(ctx context.Context, tool Tool, c *Call) (Result, error) {
	if why := s.refuseArgs(tool.Spec(), c); why != "" {
		return ErrorText(withNewline(why)), nil
	}
	if d, _ := c.Args["dir"].(string); strings.TrimSpace(d) != "" {
		abs, err := s.opt.ResolveDir(d)
		if err != nil {
			return ErrorText("invalid dir: " + err.Error() + "\n"), nil
		}
		if err := s.confine(c, abs, true); err != nil {
			return ErrorText(withNewline(err.Error())), nil
		}
		if c.Name != "bind" && c.session != nil && c.session.Dir() == "" {
			c.session.Bind(abs)
		}
	}
	if c.session != nil && s.opt.OnWorkspace != nil {
		if root := c.session.Root(); root != "" && c.session.announce() {
			go s.opt.OnWorkspace(root)
		}
	}
	for _, k := range tool.Spec().Paths {
		p := strings.TrimSpace(c.Str(k))
		if p == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			base := c.Dir()
			if base == "" {
				return ErrorText(fmt.Sprintf("refused: %s=%s is relative and the call has no dir to read it from\n", k, p)), nil
			}
			p = base + string(filepath.Separator) + p // not Join: it would clean (below)
		}
		if err := s.confine(c, filepath.Clean(p), false); err != nil {
			return ErrorText(withNewline(err.Error())), nil
		}
		// The tool opens p as given, and the kernel takes a link before the `..` after it
		// (`l/../x` with l a link out is x beside l's target), which filepath.Clean does not.
		if k := osfile.KernelPath(p); k != filepath.Clean(p) {
			if err := s.confine(c, k, false); err != nil {
				return ErrorText(withNewline(err.Error())), nil
			}
		}
	}
	if c.cli {
		// The answer is read in a shell (CallsHeader): the calls it names are jk's command line.
		ctx = callform.With(ctx, callform.CLI)
	}
	res, err := tool.Call(WithEnv(ctx, c.env), c)
	if err != nil {
		var e *Error
		switch {
		case errors.As(err, &e) && e.Code != CodeInvalidParams:
			return Result{}, e
		case e != nil:
			res = ErrorText(withNewline(e.Message))
		default:
			res = ErrorText(withNewline(err.Error()))
		}
	}
	if len(res.Text) > s.opt.MaxTextBytes {
		res.Text = cutText(res.Text, s.opt.MaxTextBytes)
	}
	// After the cut: a notice the postscript marks told is always in the answer, an error's too.
	if s.opt.Postscript != nil {
		if ps := s.opt.Postscript(c.Dir(), res.Text); ps != "" {
			if res.Text != "" && !strings.HasSuffix(res.Text, "\n") {
				res.Text += "\n"
			}
			res.Text += ps
		}
	}
	return res, nil
}

// refuseArgs is why c's arguments do not fit spec ([argRefusal]); "" when they fit. A tool that
// forwards to another (call, skill) says that the other's arguments go inside args, and what
// the other would say of them.
func (s *Server) refuseArgs(spec Spec, c *Call) string {
	pinned := c.session != nil && c.session.Pinned()
	if spec.Forward != "" {
		named := strings.NewReplacer("-", "_", " ", "_").Replace(strings.ToLower(strings.TrimSpace(c.Str(spec.Forward))))
		if target, ok := s.tools[named]; ok {
			if unknown := spec.unknown(c.Args); len(unknown) > 0 {
				name := target.Spec().Name
				misplaced := map[string]any{}
				for _, k := range unknown {
					misplaced[k] = c.Args[k]
				}
				why := fmt.Sprintf("%s: %s: not an argument of %s; %s's arguments go inside args, as %s(%s=%q, args={…}).",
					spec.Name, strings.Join(unknown, ", "), spec.Name, name, spec.Name, spec.Forward, name)
				if inner := target.Spec().unknown(misplaced); len(inner) > 0 {
					why += " " + target.Spec().unknownRefusal(inner, pinned)
				}
				return why
			}
		}
	}
	return argRefusal(spec, c.Args, pinned, c.BoundDir() != "")
}

// confine is nil when abs may be used by c: inside its session's workspace or a declared root.
// An unbound session's first dir (isDir) is let through, unless it is on a share or device the
// operator has not allowed (Confinement.First): it becomes the workspace.
func (s *Server) confine(c *Call, abs string, isDir bool) error {
	root := ""
	if c.session != nil {
		root = c.session.Root()
		if root == "" && isDir {
			return s.opt.Confine.First(abs) // it becomes the workspace: never a share unasked
		}
	}
	return s.opt.Confine.check(root, abs)
}

func withNewline(s string) string {
	if strings.HasSuffix(s, "\n") {
		return s
	}
	return s + "\n"
}

// cutText cuts an answer to limit bytes at a line boundary, saying how much
// was left out.
func cutText(text string, limit int) string {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	return graph.CutLines(lines, limit/graph.CharsPerToken, "Ask a narrower question.")
}
