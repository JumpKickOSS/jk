package mcp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/mcptest"
)

const initBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"curl"}}}`

func TestHTTPSessionLifecycle(t *testing.T) {
	s := newServer(t, newHarness(), mcp.Options{})
	_, h := mcptest.NewHTTP(t, s)
	status, hdr, body := h.Post(initBody, nil)
	id := hdr.Get(mcp.SessionHeader)
	if status != 200 || len(id) != 32 {
		t.Fatalf("initialize: %d %q %s", status, id, body)
	}
	// A notification is accepted with no body.
	if status, _, body := h.Post(`{"jsonrpc":"2.0","method":"notifications/initialized"}`, map[string]string{mcp.SessionHeader: id}); status != 202 || body != "" {
		t.Errorf("notification: %d %q", status, body)
	}
	// An unknown session is a 404 and every request is answered why.
	status, _, body = h.Post(`{"jsonrpc":"2.0","id":7,"method":"ping"}`, map[string]string{mcp.SessionHeader: "feedface"})
	if status != 404 || !strings.Contains(body, `"id":7`) || !strings.Contains(body, `"code":-32001`) || !strings.Contains(body, "send initialize") {
		t.Errorf("unknown session: %d %s", status, body)
	}
	if status, _, _ := h.Do(http.MethodGet, map[string]string{"Accept": "text/event-stream", mcp.SessionHeader: "feedface"}); status != 404 {
		t.Errorf("GET stream on unknown session: %d", status)
	}
	if status, _, _ := h.Do(http.MethodDelete, map[string]string{mcp.SessionHeader: id}); status != 204 {
		t.Errorf("DELETE: %d", status)
	}
	if status, _, _ := h.Do(http.MethodDelete, map[string]string{mcp.SessionHeader: id}); status != 404 {
		t.Errorf("second DELETE: %d", status)
	}
	if status, _, _ := h.Post(`{"jsonrpc":"2.0","id":2,"method":"ping"}`, map[string]string{mcp.SessionHeader: id}); status != 404 {
		t.Errorf("ended session still answered: %d", status)
	}
	if status, hdr, _ := h.Do(http.MethodPut, nil); status != 405 || hdr.Get("Allow") == "" {
		t.Errorf("PUT: %d", status)
	}
	if status, _, body := h.Do(http.MethodGet, nil); status != 200 || !strings.Contains(body, `"type":"mcp-discovery"`) || !strings.Contains(body, `"protocolVersion":"2025-11-25"`) {
		t.Errorf("discovery: %d %s", status, body)
	}
}

func TestHTTPRefusals(t *testing.T) {
	s := newServer(t, newHarness(), mcp.Options{})
	_, h := mcptest.NewHTTP(t, s)
	if status, _, body := h.Post(initBody, map[string]string{mcp.ProtocolHeader: "2023-01-01"}); status != 400 || !strings.Contains(body, "unsupported MCP-Protocol-Version: 2023-01-01") {
		t.Errorf("revision: %d %s", status, body)
	}
	// A pinned client with no session must initialize first.
	if status, _, body := h.Post(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`, map[string]string{mcp.ProjectHeader: at("p")}); status != 400 || !strings.Contains(body, "send initialize first") {
		t.Errorf("pinned without session: %d %s", status, body)
	}
	// The header names a project by its absolute path: jkd's own directory is no client's.
	if status, _, body := h.Post(initBody, map[string]string{mcp.ProjectHeader: "proj"}); status != 400 || !strings.Contains(body, "proj is not an absolute path") {
		t.Errorf("relative project: %d %s", status, body)
	}
	big := `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"pad":"` + strings.Repeat("x", 70<<10) + `"}}`
	// Straight to the handler: over a socket net/http waits half a second before it closes a
	// connection whose body was left unread.
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(big)))
	if w.Code != 413 {
		t.Errorf("body cap: %d", w.Code)
	}
}

func TestHTTPMalformedBodies(t *testing.T) {
	s := newServer(t, newHarness(), mcp.Options{})
	_, h := mcptest.NewHTTP(t, s)
	cases := []struct {
		name, body string
		headers    map[string]string
		status     int
		want       string
	}{
		{"empty", "", nil, 200, `"code":-32700`},
		{"not json", "{nope", nil, 200, `"code":-32700`},
		{"a string", `"hi"`, nil, 200, `"code":-32600`},
		{"no method", `{"jsonrpc":"2.0","id":4}`, nil, 200, `"code":-32600`},
		{"empty batch", `[]`, nil, 200, `{"jsonrpc":"2.0","id":null,"error":{"code":-32600,"message":"invalid request: empty batch"}}`},
		{"batch entries", `[1,{"jsonrpc":"2.0","id":5,"method":"ping"}]`, nil, 200, `[{"jsonrpc":"2.0","id":null,"error":{"code":-32600,"message":"invalid request: expected object"}},{"jsonrpc":"2.0","id":5,"result":{}}]`},
		{"notifications batch", `[{"jsonrpc":"2.0","method":"notifications/initialized"}]`, nil, 202, ``},
		{"batch after 2025-06-18", `[{"jsonrpc":"2.0","id":5,"method":"ping"}]`, map[string]string{mcp.ProtocolHeader: "2025-06-18"}, 200, `no JSON-RPC batches`},
		{"big id echoed whole", `{"jsonrpc":"2.0","id":12345678901234567890,"method":"ping"}`, nil, 200, `"id":12345678901234567890`},
		{"string id", `{"jsonrpc":"2.0","id":"a-1","method":"ping"}`, nil, 200, `"id":"a-1"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, _, body := h.Post(tc.body, tc.headers)
			if status != tc.status {
				t.Errorf("status %d, want %d (%s)", status, tc.status, body)
			}
			if tc.want == "" && body != "" || !strings.Contains(body, tc.want) {
				t.Errorf("body %s\nwant %s", body, tc.want)
			}
		})
	}
}

func TestHTTPPinnedSession(t *testing.T) {
	s := newServer(t, newHarness(), mcp.Options{})
	c, h := mcptest.NewHTTP(t, s)
	h.Project = at("proj")
	if res := c.Initialize(nil).ResultMap(); res["serverInfo"] == nil || res["instructions"] != nil {
		t.Fatalf("initialize: %v", res)
	}
	if list := string(c.Request("tools/list", nil).Raw); strings.Contains(list, `"dir"`) {
		t.Errorf("pinned card lists dir: %s", list)
	}
	if r := c.Tool("echo", nil); !strings.Contains(r.Text, "dir="+at("proj")) {
		t.Errorf("pinned dir: %q", r.Text)
	}
	// An explicit dir inside the pinned workspace wins for the call, and does not move the pin.
	if r := c.Tool("echo", map[string]any{"dir": "sub"}); !strings.Contains(r.Text, "dir="+at("proj/sub")) {
		t.Errorf("explicit dir: %q", r.Text)
	}
	if r := c.Tool("echo", nil); !strings.Contains(r.Text, "dir="+at("proj")) {
		t.Errorf("pin moved: %q", r.Text)
	}
	// One outside it is taken as given.
	if r := c.Tool("echo", map[string]any{"dir": at("other")}); r.IsError || !strings.Contains(r.Text, "dir="+at("other")) {
		t.Errorf("dir outside the pin: %+v", r)
	}
}

func TestHTTPBindsAreTheSessionsOwn(t *testing.T) {
	s := newServer(t, newHarness(), mcp.Options{})
	a, _ := mcptest.NewHTTP(t, s)
	b, _ := mcptest.NewHTTP(t, s)
	a.Initialize(nil)
	b.Initialize(nil)
	a.Tool("echo", map[string]any{"dir": at("a")})
	b.Tool("echo", map[string]any{"dir": at("b")})
	if r := a.Tool("echo", nil); !strings.Contains(r.Text, "dir="+at("a")) {
		t.Errorf("a: %q", r.Text)
	}
	if r := b.Tool("echo", nil); !strings.Contains(r.Text, "dir="+at("b")) {
		t.Errorf("b: %q", r.Text)
	}
	// An anonymous call has no bind to fall back on: echo's required dir is missing.
	anon, h := mcptest.NewHTTP(t, s)
	h.SetSession("")
	if r := anon.Tool("echo", nil); !r.IsError || !strings.HasPrefix(r.Text, `echo: dir: required`) {
		t.Errorf("anonymous: %q", r.Text)
	}
}

func TestHTTPCancelIsTheSessionsOwn(t *testing.T) {
	hn := newHarness()
	s := newServer(t, hn, mcp.Options{})
	a, _ := mcptest.NewHTTP(t, s)
	b, _ := mcptest.NewHTTP(t, s)
	a.Initialize(nil)
	b.Initialize(nil)
	p := a.GoTool("slow", map[string]any{"hook": true}, "same")
	<-hn.started
	// b sends a cancel with the same token: it reaches nothing of a's.
	b.Notify("notifications/cancelled", map[string]any{"_meta": map[string]any{"progressToken": "same"}})
	select {
	case <-p.Done():
		t.Fatal("another session's cancel ended the call")
	case <-time.After(50 * time.Millisecond):
	}
	a.Notify("notifications/cancelled", map[string]any{"_meta": map[string]any{"progressToken": "same"}})
	if r := mcptest.ToolResultOf(p.Wait(t)); r.Text != "cancelled by hook" {
		t.Fatalf("own cancel: %+v", r)
	}
}

// Clients without a session count their request ids alike, so a cancel by id ends no call of
// theirs; one by the progress token a client chose does.
func TestHTTPCancelWithoutASessionGoesByToken(t *testing.T) {
	hn := newHarness()
	s := newServer(t, hn, mcp.Options{})
	a, ha := mcptest.NewHTTP(t, s)
	b, hb := mcptest.NewHTTP(t, s)
	ha.SetSession("")
	hb.SetSession("")
	p := a.GoTool("slow", map[string]any{"hook": true}, "a-token")
	<-hn.started
	b.Notify("notifications/cancelled", map[string]any{"requestId": p.ID})
	select {
	case <-p.Done():
		t.Fatal("another client's cancel by request id ended the call")
	case <-time.After(50 * time.Millisecond):
	}
	a.Notify("notifications/cancelled", map[string]any{"requestId": p.ID, "_meta": map[string]any{"progressToken": "a-token"}})
	if r := mcptest.ToolResultOf(p.Wait(t)); r.Text != "cancelled by hook" {
		t.Fatalf("own cancel by token: %+v", r)
	}
}

func TestHTTPFullTableRefusesWithRetryAfter(t *testing.T) {
	s := newServer(t, newHarness(), mcp.Options{MaxSessions: 1})
	_, h := mcptest.NewHTTP(t, s)
	if status, _, _ := h.Post(initBody, nil); status != 200 {
		t.Fatal(status)
	}
	status, hdr, body := h.Post(initBody, nil)
	if status != 503 || hdr.Get("Retry-After") == "" || !strings.Contains(body, "MCP session limit") {
		t.Fatalf("full: %d %v %s", status, hdr, body)
	}
	if c := s.Counts(); c.Max != 1 || c.Loaded != 1 {
		t.Errorf("counts %+v", c)
	}
}

// memStore is a SessionStore in memory.
type memStore struct {
	mu sync.Mutex
	m  map[string]mcp.StoredSession
}

func (s *memStore) Save(st mcp.StoredSession) { s.mu.Lock(); s.m[st.ID] = st; s.mu.Unlock() }
func (s *memStore) Load(id string) (mcp.StoredSession, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.m[id]
	return st, ok
}
func (s *memStore) Delete(id string)     { s.mu.Lock(); delete(s.m, id); s.mu.Unlock() }
func (s *memStore) Holds(id string) bool { _, ok := s.Load(id); return ok }

func TestHTTPStoredSessionOutlivesTheServer(t *testing.T) {
	store := &memStore{m: map[string]mcp.StoredSession{}}
	s1 := newServer(t, newHarness(), mcp.Options{Store: store})
	c1, h1 := mcptest.NewHTTP(t, s1)
	c1.Initialize(nil)
	c1.Tool("echo", map[string]any{"dir": at("kept")})
	id := h1.Session()

	// A new server of the same version answers the session, bind and all.
	s2 := newServer(t, newHarness(), mcp.Options{Store: store})
	c2, h2 := mcptest.NewHTTP(t, s2)
	h2.SetSession(id)
	if r := c2.Tool("echo", nil); !strings.Contains(r.Text, "dir="+at("kept")) {
		t.Fatalf("reloaded session: %+v", r)
	}
	// Another version does not: its client listed other tools.
	s3 := newServer(t, newHarness(), mcp.Options{Store: store, Version: "2.0"})
	_, h3 := mcptest.NewHTTP(t, s3)
	if status, _, _ := h3.Post(`{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{mcp.SessionHeader: id}); status != 404 {
		t.Errorf("other version answered a stored session: %d", status)
	}
}

func TestHTTPIdleSessionsUnloadWithAStore(t *testing.T) {
	store := &memStore{m: map[string]mcp.StoredSession{}}
	now := time.Unix(1_000_000, 0)
	var mu sync.Mutex
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	s := newServer(t, newHarness(), mcp.Options{Store: store, MaxSessions: 1, Now: clock})
	c, h := mcptest.NewHTTP(t, s)
	c.Initialize(nil)
	first := h.Session()
	mu.Lock()
	now = now.Add(time.Minute)
	mu.Unlock()
	// The idle first session is set aside for a second.
	if status, _, _ := h.Post(initBody, nil); status != 200 {
		t.Fatalf("second initialize: %d", status)
	}
	// And comes back on its next request.
	h.SetSession(first)
	if m := c.Request("ping", nil); m.Error != nil {
		t.Fatalf("unloaded session did not come back: %s", m.Raw)
	}
}

// Without a store (as jkd serves), clients that went without a word do not fill the table: one
// more session takes the place of the least recently used quiet one, or of every expired one, and
// a client whose session made room is told to open another. Only sessions in use refuse a new one
// (JK-GNZ4F).
func TestHTTPQuietSessionsMakeRoom(t *testing.T) {
	const most = 3
	now := time.Unix(1_000_000, 0)
	s := newServer(t, newHarness(), mcp.Options{MaxSessions: most, SessionExpiry: time.Hour, Now: func() time.Time { return now }})
	_, h := mcptest.NewHTTP(t, s)
	open := func() (int, string) {
		status, hdr, _ := h.Post(initBody, nil)
		return status, hdr.Get(mcp.SessionHeader)
	}
	ping := func(id string) int {
		status, _, _ := h.Post(`{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{mcp.SessionHeader: id})
		return status
	}
	var ids []string
	for i := range most {
		status, id := open()
		if status != 200 {
			t.Fatalf("session %d: %d", i, status)
		}
		ids = append(ids, id)
	}
	if status, _ := open(); status != 503 {
		t.Fatalf("a session past %d in use: %d, want 503", most, status)
	}
	now = now.Add(time.Minute)
	if status := ping(ids[0]); status != 200 { // ids[1] is now the least recently used
		t.Fatal(status)
	}
	if status, _ := open(); status != 200 {
		t.Fatalf("a new session beside quiet ones: %d", status)
	}
	for i, want := range []int{200, 404, 200} {
		if status := ping(ids[i]); status != want {
			t.Errorf("session %d after one made room: %d, want %d", i, status, want)
		}
	}
	now = now.Add(2 * time.Hour)
	if status, _ := open(); status != 200 {
		t.Fatalf("a new session beside expired ones: %d", status)
	}
	if c := s.Counts(); c.Loaded != 1 {
		t.Errorf("%d sessions loaded, want the new one: the rest expired", c.Loaded)
	}
}

func TestHTTPSessionExpiry(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	var mu sync.Mutex
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	s := newServer(t, newHarness(), mcp.Options{SessionExpiry: time.Hour, Now: clock})
	c, h := mcptest.NewHTTP(t, s)
	c.Initialize(nil)
	mu.Lock()
	now = now.Add(2 * time.Hour)
	mu.Unlock()
	if status, _, _ := h.Post(`{"jsonrpc":"2.0","id":1,"method":"ping"}`, map[string]string{mcp.SessionHeader: h.Session()}); status != 404 {
		t.Errorf("expired session answered: %d", status)
	}
}

func TestHTTPProgressTurnsTheResponseIntoAStream(t *testing.T) {
	hn := newHarness()
	s := newServer(t, hn, mcp.Options{})
	c, h := mcptest.NewHTTP(t, s)
	c.Initialize(nil)
	// Without progress or questions the answer is plain JSON.
	status, hdr, body := h.Post(`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"echo","arguments":{"dir":`+strconv.Quote(at("x"))+`}}}`,
		map[string]string{mcp.SessionHeader: h.Session(), "Accept": "application/json, text/event-stream"})
	if status != 200 || !strings.HasPrefix(hdr.Get("Content-Type"), "application/json") {
		t.Fatalf("plain call: %d %s %s", status, hdr.Get("Content-Type"), body)
	}
	// With progress it is an event stream whose last event is the response.
	go func() {
		<-hn.started
		time.Sleep(30 * time.Millisecond)
		close(hn.release)
	}()
	status, hdr, body = h.Post(`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"slow","_meta":{"progressToken":"p"}}}`,
		map[string]string{mcp.SessionHeader: h.Session(), "Accept": "application/json, text/event-stream"})
	if status != 200 || !strings.HasPrefix(hdr.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("stream: %d %s", status, hdr.Get("Content-Type"))
	}
	events := strings.Split(strings.TrimSpace(body), "\n\n")
	if len(events) < 2 || !strings.Contains(events[0], "notifications/progress") {
		t.Fatalf("events: %q", body)
	}
	last := strings.TrimPrefix(strings.SplitN(events[len(events)-1], "\n", 2)[1], "data: ")
	var resp struct {
		ID json.Number `json:"id"`
	}
	if err := json.Unmarshal([]byte(last), &resp); err != nil || resp.ID != "10" {
		t.Fatalf("last event %q: %v", last, err)
	}
}

func TestHTTPEventStreamCarriesListChanged(t *testing.T) {
	s := newServer(t, newHarness(), mcp.Options{})
	_, h := mcptest.NewHTTP(t, s)
	req, _ := http.NewRequest(http.MethodGet, h.URL, nil)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got := make(chan string, 1)
	go func() {
		buf := make([]byte, 4096)
		n, _ := resp.Body.Read(buf)
		got <- string(buf[:n])
	}()
	// The stream registers before its headers go out; give the notify a moment.
	deadline := time.After(hungAfter)
	for {
		s.NotifyToolsChanged()
		select {
		case text := <-got:
			if !strings.Contains(text, "notifications/tools/list_changed") {
				t.Fatalf("stream: %q", text)
			}
			return
		case <-deadline:
			t.Fatal(hung("list_changed on the stream"))
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// A session's workspace is announced once, on its first tool call that has one (jkd marks it
// graph-active): a pinned session's on its first call, an unpinned one's when a call binds it.
func TestHTTPSessionAnnouncesItsWorkspaceOnce(t *testing.T) {
	var mu sync.Mutex
	var told []string
	got := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(told)
	}
	opt := mcp.Options{OnWorkspace: func(root string) { mu.Lock(); told = append(told, root); mu.Unlock() }}
	s := newServer(t, newHarness(), opt)
	pinned, h := mcptest.NewHTTP(t, s)
	h.Project = at("proj")
	pinned.Initialize(nil)
	pinned.Tool("echo", nil)
	pinned.Tool("echo", nil)
	free, _ := mcptest.NewHTTP(t, s)
	free.Initialize(nil)
	free.Tool("echo", map[string]any{"dir": at("b")})
	free.Tool("echo", map[string]any{"dir": "sub"})
	waitUntil(t, "second workspace announcement", func() bool { return len(got()) >= 2 })
	time.Sleep(50 * time.Millisecond)
	if g := got(); len(g) != 2 || !slices.Contains(g, at("proj")) || !slices.Contains(g, at("b")) {
		t.Errorf("workspaces announced: %v, want /abs/proj and /abs/b once each", g)
	}
}

// envHarness is a server with an "env" tool that answers its call's environment, and the
// environment the context its tool runs under carries (mcp.EnvOf).
func envServer(t *testing.T, opt mcp.Options) *mcp.Server {
	h := newHarness()
	h.cat.tools = append(h.cat.tools, fakeTool{mcp.Spec{Name: "env", Description: "Env.", Input: mcp.ObjectOf(nil)},
		func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
			if c.Env() == nil {
				return mcp.Text("env=none ctx=" + fmt.Sprint(mcp.EnvOf(ctx))), nil
			}
			d := c.WithArgs(map[string]any{}) // a call made from this one keeps its environment
			return mcp.Text(fmt.Sprintf("env=%v derived=%v ctx=%v", c.Env(), d.Env(), mcp.EnvOf(ctx))), nil
		}})
	return newServer(t, h, opt)
}

// The environment a client sends (Jk-Env: jk mcp sends the agent's) reaches the call and the
// context its tool runs under, and through them the jobs the call causes; none sent is none.
func TestHTTPEnvReachesTheCall(t *testing.T) {
	s := envServer(t, mcp.Options{})
	agent := map[string]string{"GOFLAGS": "-tags=x", "GOMODCACHE": "/m"}
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"none sent", nil, "env=none ctx=map[]"},
		{"the agent's", agent, "env=map[GOFLAGS:-tags=x GOMODCACHE:/m] derived=map[GOFLAGS:-tags=x GOMODCACHE:/m] ctx=map[GOFLAGS:-tags=x GOMODCACHE:/m]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, hc := mcptest.NewHTTP(t, s)
			hc.Env = tc.env
			c.Initialize(nil)
			if r := c.Tool("env", nil); r.Text != tc.want {
				t.Errorf("got %q, want %q", r.Text, tc.want)
			}
		})
	}
	if got := mcp.EncodeEnv(map[string]string{"A": "1"}); got != "eyJBIjoiMSJ9" {
		t.Errorf("EncodeEnv %q", got)
	}
}

// A Jk-Env that is malformed, too large, on a browser's request (Origin) or sent twice is
// refused before anything runs, and the refusal quotes no name or value.
func TestHTTPEnvRefusals(t *testing.T) {
	s := envServer(t, mcp.Options{})
	many := map[string]string{}
	for i := range 4097 {
		many[fmt.Sprintf("V%d", i)] = "x"
	}
	const secret = "s3cr3t-value"
	for _, tc := range []struct {
		name    string
		headers map[string]string
		twice   bool
		want    string
	}{
		{"not base64", map[string]string{mcp.EnvHeader: "%%%"}, false, "not standard base64"},
		{"a JSON array", map[string]string{mcp.EnvHeader: "WyJhIl0="}, false, "not a JSON object of strings"},
		{"a name with =", map[string]string{mcp.EnvHeader: mcp.EncodeEnv(map[string]string{"A=B": secret})}, false, "a name is empty or holds '=' or NUL"},
		{"a name with NUL", map[string]string{mcp.EnvHeader: mcp.EncodeEnv(map[string]string{"A\x00": secret})}, false, "a name is empty or holds '=' or NUL"},
		{"an empty name", map[string]string{mcp.EnvHeader: mcp.EncodeEnv(map[string]string{"": secret})}, false, "a name is empty"},
		{"a value with NUL", map[string]string{mcp.EnvHeader: mcp.EncodeEnv(map[string]string{"A": secret + "\x00"})}, false, "a value holds NUL"},
		{"too many", map[string]string{mcp.EnvHeader: mcp.EncodeEnv(many)}, false, "more than 4096 variables"},
		{"too large", map[string]string{mcp.EnvHeader: mcp.EncodeEnv(map[string]string{"A": strings.Repeat("x", 300<<10)})}, false, "over 256 KiB"},
		{"from a browser", map[string]string{mcp.EnvHeader: mcp.EncodeEnv(map[string]string{"A": secret}), "Origin": "http://127.0.0.1:1"}, false, "refused on a request with an Origin header"},
		{"sent twice", map[string]string{mcp.EnvHeader: mcp.EncodeEnv(map[string]string{"A": secret})}, true, "more than one Jk-Env"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, hc := mcptest.NewHTTP(t, s)
			var status int
			var body string
			if tc.twice {
				req, _ := http.NewRequest(http.MethodPost, hc.URL, strings.NewReader(initBody))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Add(mcp.EnvHeader, tc.headers[mcp.EnvHeader])
				req.Header.Add(mcp.EnvHeader, tc.headers[mcp.EnvHeader])
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				b, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				status, body = resp.StatusCode, string(b)
			} else {
				status, _, body = hc.Post(initBody, tc.headers)
			}
			if status != 400 || !strings.Contains(body, tc.want) {
				t.Errorf("%d %s, want 400 %q", status, body, tc.want)
			}
			if strings.Contains(body, secret) || strings.Contains(body, "A=B") {
				t.Errorf("the refusal quotes the environment: %s", body)
			}
		})
	}
}

// A session's environment is the one it was opened with: a later request may leave the header
// out or repeat it, never change it (refused), so one session's jobs never run in two
// environments. After a restart the session log holds only its digest: the same environment
// sent again gives it back; a request without it is an unknown session (its client opens a new
// one, sending it); another environment is refused.
func TestHTTPEnvIsTheSessions(t *testing.T) {
	store := &memStore{m: map[string]mcp.StoredSession{}}
	s1 := envServer(t, mcp.Options{Store: store})
	agent := map[string]string{"GOMODCACHE": "/m"}
	want := "env=map[GOMODCACHE:/m] derived=map[GOMODCACHE:/m] ctx=map[GOMODCACHE:/m]"
	c, hc := mcptest.NewHTTP(t, s1)
	hc.Env = agent
	c.Initialize(nil)
	id := hc.Session()
	hc.Env = nil
	if r := c.Tool("env", nil); r.Text != want {
		t.Errorf("header left out: %q", r.Text)
	}
	hc.Env = agent
	if r := c.Tool("env", nil); r.Text != want {
		t.Errorf("header repeated: %q", r.Text)
	}
	other := map[string]string{mcp.SessionHeader: id, mcp.EnvHeader: mcp.EncodeEnv(map[string]string{"GOMODCACHE": "/other"})}
	if status, _, body := hc.Post(`{"jsonrpc":"2.0","id":9,"method":"ping"}`, other); status != 400 || !strings.Contains(body, "differs from the environment this session was opened with") {
		t.Errorf("another environment: %d %s", status, body)
	}
	// A session opened without one cannot take one later.
	c0, h0 := mcptest.NewHTTP(t, s1)
	c0.Initialize(nil)
	if status, _, _ := h0.Post(`{"jsonrpc":"2.0","id":9,"method":"ping"}`, map[string]string{mcp.SessionHeader: h0.Session(), mcp.EnvHeader: mcp.EncodeEnv(agent)}); status != 400 {
		t.Errorf("an environment on a session opened without one: %d", status)
	}
	for _, st := range store.m {
		b, _ := json.Marshal(st)
		if strings.Contains(string(b), "/m") || strings.Contains(string(b), "GOMODCACHE") {
			t.Errorf("the session log holds the environment: %s", b)
		}
	}

	// A restart: the session is reloaded from the log.
	restart := func() (*mcptest.Client, *mcptest.HTTP) {
		s := envServer(t, mcp.Options{Store: store})
		c, h := mcptest.NewHTTP(t, s)
		h.SetSession(id)
		return c, h
	}
	_, h2 := restart()
	if status, _, _ := h2.Post(`{"jsonrpc":"2.0","id":9,"method":"ping"}`, map[string]string{mcp.SessionHeader: id}); status != 404 {
		t.Errorf("reloaded, no environment sent: %d, want 404 (open a new session)", status)
	}
	_, h3 := restart()
	if status, _, _ := h3.Post(`{"jsonrpc":"2.0","id":9,"method":"ping"}`, other); status != 400 {
		t.Errorf("reloaded, another environment: %d", status)
	}
	c4, h4 := restart()
	h4.Env = agent
	if r := c4.Tool("env", nil); r.Text != want {
		t.Errorf("reloaded, the same environment: %q", r.Text)
	}
	h4.Env = nil
	if r := c4.Tool("env", nil); r.Text != want {
		t.Errorf("reloaded, then left out: %q", r.Text)
	}
}
