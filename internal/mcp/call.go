package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/osfile"
)

// Call is one tools/call: the client's arguments, the progress token from
// params._meta as the client sent it (a string or a json.Number), the session
// the call rode in on (nil when the client sent no Mcp-Session-Id) and the way
// back to that client while the call is outstanding (nil when the transport
// has none). The argument readers live here so every tool decodes dir, limit
// and the flags the same way.
type Call struct {
	Name  string
	Args  map[string]any
	Token any

	session *Session
	out     outbound
	server  *Server
	flight  *inflight
	env     map[string]string
	cli     bool     // CallsHeader: the answer names jk's command line
	listed  []string // ToolsHeader: the tools the client lists, nil for the default

	progressMu sync.Mutex
	sent       float64 // the last progress value sent; -1 for none
}

// Session is the call's session, or nil for an anonymous call.
func (c *Call) Session() *Session { return c.session }

// CLI reports whether the call came from jk's command line (CallsHeader: cli), which opens a
// session per call: nothing an earlier answer of it handed out is remembered (Session.Mark).
func (c *Call) CLI() bool { return c.cli }

// Lists reports whether tools/list gives the call's client the tool named name: the tools it
// chose (ToolsHeader), else the default list of its session's project.
func (c *Call) Lists(name string) bool {
	if c.server == nil {
		return false
	}
	return slices.Contains(c.server.listedNames(&exchange{session: c.session, listed: c.listed}, false), name)
}

// Env is the environment the client sent with the call (EnvHeader: `jk mcp` sends the agent's),
// or nil when it sent none. A job the call starts runs in it, so an agent's build is the build jk
// would run from the agent's shell: the same keys, and the same tool caches (a go command's
// module cache and flags), rather than the daemon's minimal environment.
func (c *Call) Env() map[string]string { return c.env }

// WithArgs is this call with other arguments: same session, token, environment and way back.
func (c *Call) WithArgs(args map[string]any) *Call {
	return &Call{Name: c.Name, Args: args, Token: c.Token, session: c.session, out: c.out, server: c.server,
		flight: c.flight, env: c.env, cli: c.cli, listed: c.listed, sent: -1}
}

// Delegate runs the tool named name with args as if the client had called it
// on this call's session: the same bind-by-dir, progress token, cancellation
// and backstop. It is how a listed tool reaches one a host never lists, since
// hosts let the model call only the tools tools/list returned. An unknown
// name is a refused argument.
func (c *Call) Delegate(ctx context.Context, name string, args map[string]any) (Result, error) {
	if c.server == nil {
		return Result{}, InvalidParams("no server to call %s on", name)
	}
	tool, ok := c.server.tools[name]
	if !ok {
		return Result{}, InvalidParams("unknown tool: %s", name)
	}
	if args == nil {
		args = map[string]any{}
	}
	d := &Call{Name: name, Args: args, Token: c.Token, session: c.session, out: c.out, server: c.server,
		flight: c.flight, env: c.env, cli: c.cli, listed: c.listed, sent: -1}
	return c.server.dispatch(ctx, tool, d)
}

// Card is the tools/list row of the tool named name, as this call's session
// would list it, or false when the server has no such tool.
func (c *Call) Card(name string) (Object, bool) {
	if c.server == nil {
		return nil, false
	}
	tool, ok := c.server.tools[name]
	if !ok {
		return nil, false
	}
	return tool.Spec().Card(c.session != nil && c.session.Pinned()), true
}

// Label is the session's label, or "" for an anonymous call.
func (c *Call) Label() string {
	if c.session == nil {
		return ""
	}
	return c.session.Label()
}

// ClientName is the session's clientInfo.name, or "".
func (c *Call) ClientName() string {
	if c.session == nil {
		return ""
	}
	return c.session.client
}

// SessionCounts is the server's session table.
func (c *Call) SessionCounts() SessionCounts {
	if c.server == nil {
		return SessionCounts{}
	}
	return c.server.Counts()
}

// ResolveDir is a user-supplied dir as the server keys it (absolute, ~
// expanded). A relative one is read from the session's root
// ([Session.Root]) and must stay inside it.
func (c *Call) ResolveDir(dir string) (string, error) {
	if c.server == nil {
		return dir, nil
	}
	if d := strings.TrimSpace(dir); relativeDir(d) {
		abs, err := underRoot(c.session, d)
		if err != nil {
			return "", err
		}
		dir = abs
	}
	return c.server.opt.ResolveDir(dir)
}

// relativeDir reports whether d is neither absolute nor from the user's home. On Windows `\x` and
// `C:x` are relative.
func relativeDir(d string) bool { return d != "" && !filepath.IsAbs(d) && !homeDir(d) }

// homeDir reports whether d is spelled from the user's home.
func homeDir(d string) bool {
	return d == "~" || strings.HasPrefix(d, "~/") || strings.HasPrefix(d, `~\`)
}

// underRoot is the relative dir d under the root of sess. jkd's own directory is no agent's, so
// without a root d names nothing; one that leaves the root, by .. or through a link, is refused
// (another project is named by its absolute path).
func underRoot(sess *Session, d string) (string, error) {
	root := ""
	if sess != nil {
		root = sess.Root()
	}
	if root == "" {
		return "", fmt.Errorf("%s is relative and this connection has no project to read it from: pass an absolute dir", d)
	}
	abs := filepath.Join(root, d)
	if !filepath.IsLocal(d) || !osfile.Within(root, abs) {
		return "", fmt.Errorf("%s leaves this connection's project %s: pass an absolute dir", d, root)
	}
	return abs, nil
}

// Str is a string argument; "" when absent. A number or a boolean is read as
// its text.
func (c *Call) Str(key string) string {
	switch v := c.Args[key].(type) {
	case nil:
		return ""
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	default:
		b, _ := Marshal(v)
		return string(b)
	}
}

// Has reports whether the argument is present (and not null).
func (c *Call) Has(key string) bool { return c.Args[key] != nil }

// Int is an integer argument; false when absent or not an integer.
func (c *Call) Int(key string) (int64, bool) {
	switch v := c.Args[key].(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n, true
		}
		if f, err := v.Float64(); err == nil && f == math.Trunc(f) {
			return int64(f), true
		}
	case float64:
		if v == math.Trunc(v) {
			return int64(v), true
		}
	case int:
		return int64(v), true
	case int64:
		return v, true
	}
	return 0, false
}

// Count is a bounded integer argument: absent, unparseable or out of range all
// clamp to the band.
func (c *Call) Count(key string, fallback, lo, hi int) int {
	n := fallback
	if v, ok := c.Int(key); ok {
		n = int(max(min(v, math.MaxInt32), math.MinInt32))
	} else if s := strings.TrimSpace(c.Str(key)); s != "" {
		if p, err := strconv.Atoi(s); err == nil {
			n = p
		}
	}
	return max(lo, min(hi, n))
}

// List is a string-array argument, or one comma-separated string; blanks are
// dropped.
func (c *Call) List(key string) []string {
	var out []string
	switch v := c.Args[key].(type) {
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case []string:
		for _, s := range v {
			if strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case string:
		for part := range strings.SplitSeq(v, ",") {
			if strings.TrimSpace(part) != "" {
				out = append(out, strings.TrimSpace(part))
			}
		}
	}
	return out
}

// Tri is a three-state flag: nil when the client said nothing or said
// something that is not a truth value.
func (c *Call) Tri(key string) *bool {
	b, ok := ParseBool(c.Args[key])
	if !ok {
		return nil
	}
	return &b
}

// Flag is an opt-in flag: absent means false.
func (c *Call) Flag(key string) bool { return c.FlagOr(key, false) }

// FlagOr is a flag with a declared default.
func (c *Call) FlagOr(key string, fallback bool) bool {
	if b := c.Tri(key); b != nil {
		return *b
	}
	return fallback
}

// ParseBool reads a JSON boolean, a number (0 is false) or a string in jk's
// truth set (true/false, yes/no, on/off, 1/0).
func ParseBool(v any) (bool, bool) {
	switch t := v.(type) {
	case bool:
		return t, true
	case json.Number:
		f, err := t.Float64()
		return f != 0, err == nil
	case float64:
		return t != 0, true
	case string:
		switch strings.ToLower(strings.TrimSpace(t)) {
		case "true", "yes", "on", "1":
			return true, true
		case "false", "no", "off", "0":
			return false, true
		}
	}
	return false, false
}

// Action is arguments.action, or fallback when absent or blank.
func (c *Call) Action(fallback string) string {
	if a := strings.TrimSpace(c.Str("action")); a != "" {
		return a
	}
	return fallback
}

// Dir is the target checkout: the explicit argument (resolved as the server
// resolves dirs; "" when it cannot be), else the session's bind, else
// "". An anonymous call has no bind to fall back on.
func (c *Call) Dir() string {
	if d := strings.TrimSpace(c.Str("dir")); d != "" {
		abs, _ := c.ResolveDir(d)
		return abs
	}
	return c.BoundDir()
}

// BoundDir is the session's bind, or "".
func (c *Call) BoundDir() string {
	if c.session == nil {
		return ""
	}
	return c.session.Dir()
}

// RequiredDir is [Call.Dir] for a tool that cannot run without one.
func (c *Call) RequiredDir() (string, error) {
	d := c.Dir()
	if d == "" {
		return "", InvalidParams("requires arguments.dir (the first call that carries it binds the connection)")
	}
	return d, nil
}

// Unknown is the argument names not in allowed, sorted.
func (c *Call) Unknown(allowed ...string) []string {
	var out []string
	for k := range c.Args {
		if !slices.Contains(allowed, k) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// CanAsk reports whether the session declared an elicitation mode and the
// call has a way back to the client (or the client can open a link).
func (c *Call) CanAsk() bool {
	if c.session == nil || c.session.modes.None() {
		return false
	}
	return c.out != nil || c.session.modes.URL
}

// CanStream reports whether the call has a way back to its client while it
// is outstanding (progress, elicitation).
func (c *Call) CanStream() bool { return c.out != nil }

// Progress sends notifications/progress for the call's token: percent of a
// total of 100 (NaN when unknown) and message. Every value rises above the
// last, as the spec requires, nudged by a hundredth when the percent has not
// moved. Silent when the call carries no token or has no way back.
func (c *Call) Progress(percent float64, message string) {
	if c.Token == nil || c.out == nil {
		return
	}
	c.progressMu.Lock()
	base := percent
	if math.IsNaN(base) {
		base = 0
	}
	v := math.Round(max(base, c.sent+0.01)*100) / 100
	if v <= c.sent {
		v = math.Round((c.sent+0.01)*100) / 100
	}
	c.sent = v
	c.progressMu.Unlock()
	params := Obj("progressToken", c.Token, "progress", v)
	if v <= 100 {
		params = params.With("total", 100)
	}
	params = params.With("message", message)
	_ = c.out.send(notificationBytes("notifications/progress", params))
}

// OnCancel sets what a notifications/cancelled naming this call does: a call
// that started a job cancels the job and still answers with its verdict. With
// no hook the call's context is cancelled. A cancel that arrived before the
// hook was set runs it at once.
func (c *Call) OnCancel(f func()) {
	if c.flight != nil {
		c.flight.setHook(f)
	}
}

// Notify sends the client a notification on the call's way back; false when
// it has none.
func (c *Call) Notify(method string, params any) bool {
	if c.out == nil {
		return false
	}
	return c.out.send(notificationBytes(method, params)) == nil
}

// outbound is the way back to a client while a call is outstanding.
type outbound interface {
	send(msg []byte) error
}

// inflight is one call being served, for cancellation.
type inflight struct {
	cancel context.CancelFunc
	mu     sync.Mutex
	hook   func()
	asked  bool // a cancel arrived
	ran    bool
}

func (f *inflight) setHook(h func()) {
	f.mu.Lock()
	f.hook = h
	run := f.asked && !f.ran && h != nil
	if run {
		f.ran = true
	}
	f.mu.Unlock()
	if run {
		go h()
	}
}

func (f *inflight) cancelRequested() {
	f.mu.Lock()
	f.asked = true
	h := f.hook
	run := h != nil && !f.ran
	if run {
		f.ran = true
	}
	f.mu.Unlock()
	switch {
	case run:
		go h()
	case h == nil:
		f.cancel()
	}
}

// scope is the calls in flight of one session (or of no session), by request
// id and by progress token. A token is the session's own: a cancel finds it
// only in the scope the call went out on.
type scope struct {
	// shared is that the calls are of many clients, each counting its request
	// ids from 1 (HTTP without a session): an id names no one call, so a cancel
	// by id is not honoured, only one by progress token.
	shared  bool
	mu      sync.Mutex
	byID    map[string]*inflight
	byToken map[string]*inflight
}

func newScope() *scope {
	return &scope{byID: map[string]*inflight{}, byToken: map[string]*inflight{}}
}

// sharedScope is the scope of the calls that name no session.
func sharedScope() *scope {
	s := newScope()
	s.shared = true
	return s
}

func (s *scope) add(id json.RawMessage, token any, cancel context.CancelFunc) (*inflight, func()) {
	f := &inflight{cancel: cancel}
	ik, tk := idKey(id), tokenKey(token)
	s.mu.Lock()
	s.byID[ik] = f
	if tk != "" {
		s.byToken[tk] = f
	}
	s.mu.Unlock()
	return f, func() {
		s.mu.Lock()
		if s.byID[ik] == f {
			delete(s.byID, ik)
		}
		if tk != "" && s.byToken[tk] == f {
			delete(s.byToken, tk)
		}
		s.mu.Unlock()
	}
}

// cancel handles notifications/cancelled: the call named by requestId, else
// the one carrying params._meta.progressToken. False when neither is in
// flight here.
func (s *scope) cancel(params map[string]any) bool {
	var f *inflight
	s.mu.Lock()
	if rid, ok := params["requestId"]; ok && rid != nil && !s.shared {
		raw, _ := Marshal(rid)
		f = s.byID[idKey(raw)]
	}
	if f == nil {
		if meta, ok := params["_meta"].(map[string]any); ok {
			if tk := tokenKey(meta["progressToken"]); tk != "" {
				f = s.byToken[tk]
			}
		}
	}
	s.mu.Unlock()
	if f == nil {
		return false
	}
	f.cancelRequested()
	return true
}

func (s *scope) cancelAll() {
	if s == nil {
		return
	}
	s.mu.Lock()
	all := make([]*inflight, 0, len(s.byID))
	for _, f := range s.byID {
		all = append(all, f)
	}
	s.mu.Unlock()
	for _, f := range all {
		f.cancel()
	}
}
