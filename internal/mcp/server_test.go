package mcp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/mcptest"
)

// fakeTool is a tool from a spec and a body.
type fakeTool struct {
	spec mcp.Spec
	run  func(ctx context.Context, c *mcp.Call) (mcp.Result, error)
}

func (t fakeTool) Spec() mcp.Spec { return t.spec }
func (t fakeTool) Call(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
	return t.run(ctx, c)
}

type catalog struct {
	tools []mcp.Tool
	def   []string
}

func (c *catalog) Tools() []mcp.Tool       { return c.tools }
func (c *catalog) Default(string) []string { return c.def }
func (c *catalog) Prompts() []mcp.Prompt {
	return []mcp.Prompt{{Name: "fix", Description: "build then edit", Text: "build then edit"}}
}
func (c *catalog) Resources() []mcp.Resource {
	return []mcp.Resource{{URI: "jk://dir", Description: "the bound dir", MimeType: "text/plain"}}
}
func (c *catalog) ReadResource(_ context.Context, call *mcp.Call, uri string) (mcp.ResourceContents, error) {
	if uri != "jk://dir" {
		return mcp.ResourceContents{}, mcp.InvalidParams("unknown resource: %s", uri)
	}
	return mcp.ResourceContents{URI: uri, MimeType: "text/plain", Text: "bound=" + call.BoundDir()}, nil
}

// slowGate releases the slow tool's calls.
type harness struct {
	cat     *catalog
	release chan struct{}
	started chan struct{}
}

func newHarness() *harness {
	h := &harness{release: make(chan struct{}), started: make(chan struct{}, 8)}
	echo := fakeTool{mcp.Spec{Name: "echo", Description: "Echo.", ReadOnly: true,
		Input: mcp.ObjectOf([]mcp.Prop{mcp.P("text", mcp.String()), mcp.P("dir", mcp.String())}, "dir")},
		func(_ context.Context, c *mcp.Call) (mcp.Result, error) {
			return mcp.Text(fmt.Sprintf("text=%s dir=%s label=%s", c.Str("text"), c.Dir(), c.Label())), nil
		}}
	refuse := fakeTool{mcp.Spec{Name: "refuse", Description: "Refuse.", Input: mcp.ObjectOf(nil)},
		func(context.Context, *mcp.Call) (mcp.Result, error) {
			return mcp.Result{}, mcp.InvalidParams("refuse needs nothing")
		}}
	boom := fakeTool{mcp.Spec{Name: "boom", Description: "Boom.", Input: mcp.ObjectOf(nil)},
		func(context.Context, *mcp.Call) (mcp.Result, error) {
			return mcp.Result{}, mcp.Errorf(mcp.CodeRequestFailed, "could not run")
		}}
	fail := fakeTool{mcp.Spec{Name: "fail", Description: "Fail.", Input: mcp.ObjectOf(nil)},
		func(context.Context, *mcp.Call) (mcp.Result, error) { return mcp.Result{}, errors.New("disk full") }}
	panics := fakeTool{mcp.Spec{Name: "panics", Description: "Panic.", Input: mcp.ObjectOf(nil)},
		func(context.Context, *mcp.Call) (mcp.Result, error) { panic("oops") }}
	big := fakeTool{mcp.Spec{Name: "big", Description: "Big.", Input: mcp.ObjectOf(nil)},
		func(context.Context, *mcp.Call) (mcp.Result, error) {
			return mcp.Text(strings.Repeat("a line of text\n", 20_000)), nil
		}}
	// slow parks until released or cancelled, sending progress; a cancel runs
	// its hook, which releases it with "cancelled".
	slow := fakeTool{mcp.Spec{Name: "slow", Description: "Slow.", Input: mcp.ObjectOf([]mcp.Prop{mcp.P("hook", mcp.Boolean())})},
		func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
			cancelled := make(chan struct{})
			var once sync.Once
			if c.Flag("hook") {
				c.OnCancel(func() { once.Do(func() { close(cancelled) }) })
			}
			h.started <- struct{}{}
			tick := time.NewTicker(5 * time.Millisecond)
			defer tick.Stop()
			for i := 0; ; i++ {
				select {
				case <-h.release:
					return mcp.Text("done"), nil
				case <-cancelled:
					return mcp.Text("cancelled by hook"), nil
				case <-ctx.Done():
					return mcp.Text("context ended"), nil
				case <-tick.C:
					c.Progress(math.NaN(), fmt.Sprintf("tick %d", i))
				}
			}
		}}
	ask := fakeTool{mcp.Spec{Name: "ask", Description: "Ask.",
		Input: mcp.ObjectOf([]mcp.Prop{mcp.P("url", mcp.Boolean()), mcp.P("wait_ms", mcp.Integer())})},
		func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
			q := mcp.Elicitation{Message: "Proceed?", Schema: mcp.ObjectOf([]mcp.Prop{mcp.P("ok", mcp.Boolean())}, "ok")}
			if c.Flag("url") {
				q = mcp.Elicitation{Message: "Open it", URL: "http://localhost/d/1", ElicitationID: "d1"}
			}
			wait := hungAfter
			if n, ok := c.Int("wait_ms"); ok {
				wait = time.Duration(n) * time.Millisecond
			}
			r := c.Elicit(ctx, q, wait, nil)
			return mcp.Text(fmt.Sprintf("outcome=%d content=%v reason=%s", r.Outcome, r.Content, r.Reason)), nil
		}}
	h.cat = &catalog{tools: []mcp.Tool{echo, refuse, boom, fail, panics, big, slow, ask}, def: []string{"echo", "slow"}}
	return h
}

// at is an absolute directory for this system, by a slash path under one root. Nothing is there.
func at(rel string) string {
	root := "/abs"
	if runtime.GOOS == "windows" {
		root = `C:\abs`
	}
	return filepath.Join(root, filepath.FromSlash(rel))
}

func newServer(t *testing.T, h *harness, opt mcp.Options) *mcp.Server {
	t.Helper()
	opt.Catalog = h.cat
	if opt.Version == "" {
		opt.Version = "1.0-test"
	}
	s, err := mcp.NewServer(opt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// transports runs f against a client over each transport.
func transports(t *testing.T, opt mcp.Options, f func(t *testing.T, h *harness, c *mcptest.Client)) {
	for _, name := range []string{"http", "stdio"} {
		t.Run(name, func(t *testing.T) {
			h := newHarness()
			s := newServer(t, h, opt)
			var c *mcptest.Client
			if name == "http" {
				c, _ = mcptest.NewHTTP(t, s)
			} else {
				c, _ = mcptest.NewStdio(t, func(ctx context.Context, r io.Reader, w io.Writer) error {
					return s.ServeStdio(ctx, r, w, "")
				})
			}
			f(t, h, c)
		})
	}
}

func TestInitializeAndList(t *testing.T) {
	transports(t, mcp.Options{}, func(t *testing.T, _ *harness, c *mcptest.Client) {
		m := c.Initialize(map[string]any{"protocolVersion": "2025-06-18"})
		res := m.ResultMap()
		// instructions is optional in InitializeResult, and jk sends none.
		if _, has := res["instructions"]; res["protocolVersion"] != "2025-06-18" || has || res["serverInfo"] == nil {
			t.Fatalf("initialize: %s", m.Raw)
		}
		caps := res["capabilities"].(map[string]any)
		for _, k := range []string{"tools", "resources", "prompts", "logging"} {
			if _, ok := caps[k]; !ok {
				t.Errorf("capability %s missing: %v", k, caps)
			}
		}
		if info := res["serverInfo"].(map[string]any); info["name"] != "jkd" || info["version"] != "1.0-test" {
			t.Errorf("serverInfo %v", info)
		}
		names := func(m mcptest.Message) []string {
			var out []string
			for _, row := range m.ResultMap()["tools"].([]any) {
				out = append(out, row.(map[string]any)["name"].(string))
			}
			return out
		}
		if got := names(c.Request("tools/list", nil)); strings.Join(got, ",") != "echo,slow" {
			t.Errorf("default list %v", got)
		}
		for _, ext := range []any{true, "true", 1} {
			if got := names(c.Request("tools/list", map[string]any{"extended": ext})); len(got) != 8 {
				t.Errorf("extended=%v listed %v", ext, got)
			}
		}
		// A tool off the default list is callable by name.
		if r := c.Tool("refuse", nil); !r.IsError || r.Text != "refuse needs nothing\n" {
			t.Errorf("refuse: %+v", r)
		}
		// The echo card keeps dir for an unpinned session.
		list := string(c.Request("tools/list", nil).Raw)
		if !strings.Contains(list, `"dir"`) || !strings.Contains(list, `"readOnlyHint":true`) {
			t.Errorf("card: %s", list)
		}
	})
}

func TestUnknownRevisionNegotiatesLatest(t *testing.T) {
	transports(t, mcp.Options{}, func(t *testing.T, _ *harness, c *mcptest.Client) {
		res := c.Initialize(map[string]any{"protocolVersion": "1999-01-01"}).ResultMap()
		if res["protocolVersion"] != string(mcp.Latest) {
			t.Fatalf("negotiated %v", res["protocolVersion"])
		}
	})
}

func TestToolResultsAndErrors(t *testing.T) {
	transports(t, mcp.Options{MaxTextBytes: 3000}, func(t *testing.T, _ *harness, c *mcptest.Client) {
		c.Initialize(nil)
		// The label is "<client> <tag>": four hex digits of the session id.
		if r := c.Tool("echo", map[string]any{"text": "hi", "dir": at("p")}); r.IsError || !strings.HasPrefix(r.Text, "text=hi dir="+at("p")+" label=mcptest ") || len(tagOf(r.Text)) != 4 {
			t.Errorf("echo: %+v", r)
		}
		// The first call with dir bound the session; the next omits it.
		if r := c.Tool("echo", map[string]any{"text": "again"}); !strings.Contains(r.Text, "dir="+at("p")) {
			t.Errorf("implicit bind: %q", r.Text)
		}
		if r := c.Tool("boom", nil); r.Err == nil || r.Err.Code != mcp.CodeRequestFailed {
			t.Errorf("boom: %+v", r)
		}
		if r := c.Tool("fail", nil); !r.IsError || r.Text != "disk full\n" {
			t.Errorf("fail: %+v", r)
		}
		if r := c.Tool("panics", nil); r.Err == nil || r.Err.Code != mcp.CodeInternal || !strings.Contains(r.Err.Message, "oops") {
			t.Errorf("panics: %+v", r)
		}
		if r := c.Tool("nope", nil); r.Err == nil || r.Err.Code != mcp.CodeInvalidParams || r.Err.Message != "unknown tool: nope" {
			t.Errorf("unknown tool: %+v", r)
		}
		if m := c.Request("tools/call", map[string]any{}); m.Error == nil || m.Error.Message != "tools/call requires name" {
			t.Errorf("no name: %s", m.Raw)
		}
		r := c.Tool("big", nil)
		if len(r.Text) > 3500 || !strings.HasPrefix(r.Text, "[!] TRUNCATED: showing ") || !strings.Contains(r.Text, "more lines") {
			t.Errorf("big answer not cut honestly: %d bytes, %.120q", len(r.Text), r.Text)
		}
	})
}

func tagOf(s string) string {
	f := strings.Fields(s)
	return f[len(f)-1]
}

func TestMethodsOtherThanTools(t *testing.T) {
	transports(t, mcp.Options{}, func(t *testing.T, _ *harness, c *mcptest.Client) {
		c.Initialize(nil)
		if m := c.Request("ping", nil); string(m.Result) != "{}" {
			t.Errorf("ping: %s", m.Raw)
		}
		if m := c.Request("logging/setLevel", map[string]any{"level": "debug"}); m.Error != nil {
			t.Errorf("setLevel: %s", m.Raw)
		}
		// A notification-shaped method sent with an id gets an empty result.
		if m := c.Request("notifications/initialized", nil); string(m.Result) != "{}" {
			t.Errorf("initialized with id: %s", m.Raw)
		}
		if m := c.Request("bogus/method", nil); m.Error == nil || m.Error.Code != mcp.CodeMethodNotFound {
			t.Errorf("unknown method: %s", m.Raw)
		}
		if m := c.Request("resources/list", nil); !strings.Contains(string(m.Raw), `"uri":"jk://dir"`) {
			t.Errorf("resources/list: %s", m.Raw)
		}
		c.Tool("echo", map[string]any{"dir": at("w")})
		if m := c.Request("resources/read", map[string]any{"uri": "jk://dir"}); !strings.Contains(string(m.Raw), "bound="+strings.ReplaceAll(at("w"), `\`, `\\`)) {
			t.Errorf("resources/read: %s", m.Raw)
		}
		if m := c.Request("resources/read", map[string]any{"uri": "jk://nope"}); m.Error == nil || m.Error.Code != mcp.CodeInvalidParams {
			t.Errorf("unknown resource: %s", m.Raw)
		}
		if m := c.Request("prompts/get", map[string]any{"name": "fix"}); !strings.Contains(string(m.Raw), `"role":"user"`) {
			t.Errorf("prompts/get: %s", m.Raw)
		}
		if m := c.Request("prompts/get", map[string]any{"name": "nope"}); m.Error == nil {
			t.Errorf("unknown prompt: %s", m.Raw)
		}
	})
}

func TestProgressAndCancelByRequestID(t *testing.T) {
	transports(t, mcp.Options{}, func(t *testing.T, h *harness, c *mcptest.Client) {
		c.Initialize(nil)
		p := c.GoTool("slow", map[string]any{"hook": true}, "tok-1")
		<-h.started
		var last float64 = -1
		for range 3 {
			n := c.NextNote(t, "notifications/progress", hungAfter)
			if n.Params["progressToken"] != "tok-1" {
				t.Fatalf("token %v", n.Params["progressToken"])
			}
			v := n.Params["progress"].(float64)
			if v <= last {
				t.Fatalf("progress did not rise: %v after %v", v, last)
			}
			last = v
		}
		// While the slow call is parked, a ping answers at once.
		if m := c.Request("ping", nil); m.Error != nil {
			t.Fatal("ping blocked")
		}
		c.Notify("notifications/cancelled", map[string]any{"requestId": p.ID, "reason": "user"})
		r := mcptest.ToolResultOf(p.Wait(t))
		if r.Text != "cancelled by hook" {
			t.Fatalf("cancel: %+v", r)
		}
	})
}

func TestCancelByProgressTokenAndWithoutHook(t *testing.T) {
	transports(t, mcp.Options{}, func(t *testing.T, h *harness, c *mcptest.Client) {
		c.Initialize(nil)
		p := c.GoTool("slow", map[string]any{"hook": true}, 77)
		<-h.started
		c.Notify("notifications/cancelled", map[string]any{"_meta": map[string]any{"progressToken": 77}})
		if r := mcptest.ToolResultOf(p.Wait(t)); r.Text != "cancelled by hook" {
			t.Fatalf("by token: %+v", r)
		}
		// A numeric token goes back as a number.
		p = c.GoTool("slow", nil, 5)
		<-h.started
		n := c.NextNote(t, "notifications/progress", hungAfter)
		if _, isNum := n.Params["progressToken"].(float64); !isNum {
			t.Errorf("numeric token came back as %T", n.Params["progressToken"])
		}
		// No hook: the call's context is cancelled.
		c.Notify("notifications/cancelled", map[string]any{"requestId": p.ID})
		if r := mcptest.ToolResultOf(p.Wait(t)); r.Text != "context ended" {
			t.Fatalf("no hook: %+v", r)
		}
		// A cancel naming nothing in flight changes nothing.
		c.Notify("notifications/cancelled", map[string]any{"requestId": 999})
	})
}

func TestElicitation(t *testing.T) {
	transports(t, mcp.Options{}, func(t *testing.T, _ *harness, c *mcptest.Client) {
		c.Initialize(map[string]any{"capabilities": map[string]any{"elicitation": map[string]any{"form": map[string]any{}, "url": map[string]any{}}}})
		var asked mcptest.Message
		var mu sync.Mutex
		c.Answer = func(m mcptest.Message) (any, bool) {
			mu.Lock()
			asked = m
			mu.Unlock()
			if m.Params["mode"] == "url" {
				return map[string]any{"action": "decline"}, true
			}
			return map[string]any{"action": "accept", "content": map[string]any{"ok": true}}, true
		}
		r := c.Tool("ask", nil)
		if r.Text != fmt.Sprintf("outcome=%d content=map[ok:true] reason=", mcp.ElicitAccepted) {
			t.Fatalf("form: %q", r.Text)
		}
		mu.Lock()
		if asked.Method != "elicitation/create" || asked.Params["mode"] != "form" || asked.Params["message"] != "Proceed?" {
			t.Errorf("request: %s", asked.Raw)
		}
		mu.Unlock()
		if r := c.Tool("ask", map[string]any{"url": true}); !strings.HasPrefix(r.Text, fmt.Sprintf("outcome=%d", mcp.ElicitDeclined)) {
			t.Fatalf("url: %q", r.Text)
		}
		// Unanswered: the question is withdrawn.
		c.Answer = nil
		if r := c.Tool("ask", map[string]any{"wait_ms": 50}); !strings.HasPrefix(r.Text, fmt.Sprintf("outcome=%d", mcp.ElicitTimedOut)) {
			t.Fatalf("timeout: %q", r.Text)
		}
		n := c.NextNote(t, "notifications/cancelled", hungAfter)
		if n.Params["reason"] != "timed out" || !strings.HasPrefix(fmt.Sprint(n.Params["requestId"]), "jk-") {
			t.Errorf("withdraw: %s", n.Raw)
		}
	})
}

func TestElicitationNeedsTheModeDeclared(t *testing.T) {
	transports(t, mcp.Options{}, func(t *testing.T, _ *harness, c *mcptest.Client) {
		// 2025-03-26 has no elicitation, declared or not.
		c.Initialize(map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{"elicitation": map[string]any{}}})
		r := c.Tool("ask", nil)
		if !strings.HasPrefix(r.Text, fmt.Sprintf("outcome=%d", mcp.ElicitUnsupported)) || !strings.Contains(r.Text, "declared no form elicitation under 2025-03-26") {
			t.Fatalf("got %q", r.Text)
		}
	})
}

func TestStdioPinnedProjectAndConcurrency(t *testing.T) {
	h := newHarness()
	s := newServer(t, h, mcp.Options{})
	c, st := mcptest.NewStdio(t, func(ctx context.Context, r io.Reader, w io.Writer) error {
		return s.ServeStdio(ctx, r, w, at("proj"))
	})
	// Before initialize a pinned client is refused.
	if m := c.Request("tools/list", nil); m.Error == nil || m.Error.Code != mcp.CodeRequestFailed {
		t.Fatalf("pre-initialize: %s", m.Raw)
	}
	res := c.Initialize(nil).ResultMap()
	if _, has := res["instructions"]; has || res["serverInfo"] == nil {
		t.Fatalf("initialize: %v", res)
	}
	if list := string(c.Request("tools/list", nil).Raw); strings.Contains(list, `"dir"`) {
		t.Errorf("pinned card lists dir: %s", list)
	}
	if r := c.Tool("echo", nil); !strings.Contains(r.Text, "dir="+at("proj")) {
		t.Errorf("pinned dir: %q", r.Text)
	}
	// Garbage is answered with a parse error and the connection carries on.
	if m := st.Raw("{not json", "null"); m.Error == nil || m.Error.Code != mcp.CodeParseError {
		t.Errorf("garbage: %s", m.Raw)
	}
	if m := st.Raw(`[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, "null"); m.Error == nil || m.Error.Code != mcp.CodeInvalidRequest {
		t.Errorf("batch under 2025-11-25: %s", m.Raw)
	}
	// EOF while a call runs: the call still answers.
	p := c.GoTool("slow", nil, nil)
	<-h.started
	go func() {
		time.Sleep(20 * time.Millisecond)
		close(h.release)
	}()
	if err := st.CloseInput(); err != nil {
		t.Fatal(err)
	}
	if r := mcptest.ToolResultOf(p.Wait(t)); r.Text != "done" {
		t.Errorf("in-flight call at EOF: %+v", r)
	}
}

func TestNewServerRejectsBadCatalogs(t *testing.T) {
	h := newHarness()
	dup := &catalog{tools: append(h.cat.tools, h.cat.tools[0]), def: nil}
	if _, err := mcp.NewServer(mcp.Options{Catalog: dup}); err == nil || !strings.Contains(err.Error(), "duplicate tool echo") {
		t.Errorf("duplicate: %v", err)
	}
	typo := &catalog{tools: h.cat.tools, def: []string{"echo", "ecoh"}}
	if _, err := mcp.NewServer(mcp.Options{Catalog: typo}); err == nil || !strings.Contains(err.Error(), "ecoh") {
		t.Errorf("default typo: %v", err)
	}
}

func TestMarshalKeepsAnglesAndOrder(t *testing.T) {
	b := mcp.MustMarshal(mcp.Obj("z", "<a & b>", "a", 1))
	if string(b) != `{"z":"<a & b>","a":1}` {
		t.Fatalf("%s", b)
	}
	var back map[string]any
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
}

// The postscript ends the answer after its cut: a notice it tells is never cut away.
func TestPostscriptAfterTheCut(t *testing.T) {
	ps := func(dir, text string) string { return "notice: rewrote AGENTS.md\n" }
	transports(t, mcp.Options{MaxTextBytes: 3000, Postscript: ps}, func(t *testing.T, _ *harness, c *mcptest.Client) {
		c.Initialize(nil)
		if r := c.Tool("big", nil); !strings.HasPrefix(r.Text, "[!] TRUNCATED") || !strings.HasSuffix(r.Text, "\nnotice: rewrote AGENTS.md\n") {
			t.Errorf("big answer: %d bytes, ends %q", len(r.Text), r.Text[max(0, len(r.Text)-80):])
		}
		// An error's answer carries it too: the files a job rewrote are the agent's to commit
		// whatever the tool answered (Y6).
		if r := c.Tool("fail", nil); !r.IsError || r.Text != "disk full\nnotice: rewrote AGENTS.md\n" {
			t.Errorf("error answer: %+v", r)
		}
	})
}

// A failed action's text says so and why, whatever its summary was written to say.
func TestStructuredSaysTheError(t *testing.T) {
	for _, tc := range []struct {
		name, summary string
		err           any
		text          string
		isError       bool
	}{
		{"done", "workspace applied", nil, "workspace applied", false},
		{"empty error", "workspace applied", "", "workspace applied", false},
		{"failed", "workspace applied", "web is not a member", "workspace applied: web is not a member", true},
		{"said already", "toolchain install: no such spec", "no such spec", "toolchain install: no such spec", true},
		{"open summary", "details ", "no matching run", "details: no matching run", true},
	} {
		o := mcp.Obj("dir", "d")
		if tc.err != nil {
			o = o.With("error", tc.err)
		}
		if r := mcp.Structured(o, tc.summary); r.Text != tc.text || r.IsError != tc.isError {
			t.Errorf("%s: %q isError=%v, want %q %v", tc.name, r.Text, r.IsError, tc.text, tc.isError)
		}
	}
}

// A relative dir is read from the session's own root, never from the server's directory, and does
// not leave it by .. or through a link; an absolute one may name any project.
func TestRelativeDirIsTheSessionsOwn(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "web", "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	linked := os.Symlink(other, filepath.Join(root, "out")) == nil
	transports(t, mcp.Options{}, func(t *testing.T, _ *harness, c *mcptest.Client) {
		c.Initialize(nil)
		if r := c.Tool("echo", map[string]any{"dir": "web"}); !r.IsError || !strings.Contains(r.Text, "no project to read it from: pass an absolute dir") {
			t.Errorf("before a bind: %+v", r)
		}
		c.Tool("echo", map[string]any{"dir": root})
		for _, tc := range []struct{ dir, want, refused string }{
			{"web", filepath.Join(root, "web"), ""},
			{"web/api", filepath.Join(root, "web", "api"), ""},
			{"./web/../web", filepath.Join(root, "web"), ""},
			{".", root, ""},
			{"new", filepath.Join(root, "new"), ""},
			{"..", "", "leaves this connection's project"},
			{"web/../../x", "", "leaves this connection's project"},
			{"out", "", "leaves this connection's project"},
			{other, other, ""},
		} {
			if tc.dir == "out" && !linked {
				continue
			}
			r := c.Tool("echo", map[string]any{"dir": tc.dir})
			switch {
			case tc.refused != "":
				if !r.IsError || !strings.Contains(r.Text, tc.refused) {
					t.Errorf("%s: %+v, want a refusal", tc.dir, r)
				}
			case r.IsError || !strings.Contains(r.Text, "dir="+tc.want+" label="):
				t.Errorf("%s: %q, want %s", tc.dir, r.Text, tc.want)
			}
		}
	})
}
