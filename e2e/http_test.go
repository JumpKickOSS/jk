package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// startDaemon starts the env's jkd (jk daemon start: detached, as any jk would) and returns its
// daemon/status.
func (e *env) startDaemon(dir string) protocol.StatusResult {
	e.t.Helper()
	if r := e.jk(dir, "daemon", "start"); r.code != 0 {
		e.t.Fatalf("jk daemon start: %s", r)
	}
	return e.status()
}

func (e *env) status() protocol.StatusResult {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := transport.Dial(ctx, transport.DialOptions{Home: e.home, Purpose: protocol.PurposeConnect, Version: "0.0.0-dev"})
	if err != nil {
		e.t.Fatal(err)
	}
	defer conn.Close()
	var st protocol.StatusResult
	if err := conn.Call(ctx, "daemon/status", protocol.StatusParams{}, &st); err != nil {
		e.t.Fatal(err)
	}
	return st
}

// httpClient talks to the daemon's HTTP surface with its token.
type httpClient struct {
	t     *testing.T
	base  string
	token string
}

func (e *env) httpClient(st protocol.StatusResult) *httpClient {
	e.t.Helper()
	if st.HTTP == nil || st.HTTP.URL == "" {
		e.t.Fatalf("no HTTP endpoint in daemon/status: %+v", st.HTTP)
	}
	if st.HTTP.TokenPath != transport.Paths(e.home).HTTPToken {
		e.t.Errorf("tokenPath %q, want %q", st.HTTP.TokenPath, transport.Paths(e.home).HTTPToken)
	}
	tok, err := os.ReadFile(st.HTTP.TokenPath)
	if err != nil {
		e.t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if fi, err := os.Stat(st.HTTP.TokenPath); err != nil || fi.Mode().Perm() != 0o600 {
			e.t.Errorf("token file mode %v (%v), want 0600", fi.Mode().Perm(), err)
		}
	}
	return &httpClient{t: e.t, base: strings.TrimSuffix(st.HTTP.URL, "/"), token: strings.TrimSpace(string(tok))}
}

func (h *httpClient) do(method, path string, body any, auth bool) (*http.Response, []byte) {
	h.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, h.base+path, rd)
	if err != nil {
		h.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth {
		req.Header.Set("Authorization", "Bearer "+h.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

// The daemon serves HTTP: identity without a token, status with it (and 401 without), a build
// submitted over HTTP whose SSE stream runs to job-finished, and the dashboard's files. Then, in
// the same home, a daemon whose config.toml turns HTTP off ([daemon] http = false, what jk daemon
// run's --no-http overrides to) serves nothing beside the socket and says why.
func TestHTTPSurface(t *testing.T) {
	e := newEnv(t)
	t.Run("served", func(t *testing.T) { httpSurface(t, e.sub(t)) })
	t.Run("disabled", func(t *testing.T) {
		e := e.sub(t)
		e.stopDaemon()
		if err := os.WriteFile(filepath.Join(e.home, "config.toml"), []byte("[daemon]\nhttp = false\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		st := e.startDaemon(t.TempDir())
		if st.HTTP == nil || st.HTTP.URL != "" || !strings.Contains(st.HTTP.Error, "disabled") {
			t.Errorf("http %+v", st.HTTP)
		}
	})
}

func httpSurface(t *testing.T, e *env) {
	dir := fixture(t, "tiny")
	st := e.startDaemon(dir)
	if st.MCP == nil || !strings.HasSuffix(st.MCP.URL, "/mcp") {
		t.Errorf("mcp endpoint %+v", st.MCP)
	}
	h := e.httpClient(st)

	resp, body := h.do("GET", "/api/identity", nil, false)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"version":"0.0.0-dev"`) {
		t.Fatalf("identity: %d %s", resp.StatusCode, body)
	}
	if resp, _ := h.do("GET", "/api/status", nil, false); resp.StatusCode != 401 {
		t.Errorf("status without a token: %d", resp.StatusCode)
	}
	resp, body = h.do("GET", "/api/status", nil, true)
	var hs protocol.StatusResult
	if resp.StatusCode != 200 || json.Unmarshal(body, &hs) != nil || hs.PID != st.PID || hs.HTTP == nil || hs.HTTP.URL == "" {
		t.Fatalf("status: %d %s", resp.StatusCode, body)
	}
	if resp.Header.Get("X-Jk-Daemon-Epoch") == "" {
		t.Errorf("no epoch header")
	}

	// HTTP builds only where jkd already serves a workspace: the operator's jk opens it.
	if resp, body := h.do("POST", "/api/jobs", protocol.SubmitParams{Verb: "build", Dir: dir}, true); resp.StatusCode != 403 ||
		!strings.Contains(string(body), "outside the workspaces") {
		t.Errorf("a build over HTTP in a workspace jkd never opened: %d %s", resp.StatusCode, body)
	}
	if r := e.jk(dir, "test"); r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}

	t0 := time.Now()
	resp, body = h.do("POST", "/api/jobs", protocol.SubmitParams{Verb: "build", Dir: dir}, true)
	var out protocol.JobOutcome
	if resp.StatusCode != 202 || json.Unmarshal(body, &out) != nil || out.Job == 0 || out.Status != protocol.JobDetached {
		t.Fatalf("submit: %d %s", resp.StatusCode, body)
	}

	// The job's event stream, from its first event to job-finished.
	req, _ := http.NewRequest("GET", h.base+"/api/jobs/"+itoa(out.Job)+"/events", nil)
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Accept", "text/event-stream")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	sresp, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer sresp.Body.Close()
	if ct := sresp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("stream content type %q", ct)
	}
	sc := bufio.NewScanner(sresp.Body)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	var types []string
	var finished map[string]any
	lastID := ""
	for sc.Scan() && finished == nil {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event: "):
			types = append(types, strings.TrimPrefix(line, "event: "))
		case strings.HasPrefix(line, "id: "):
			lastID = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "data: ") && len(types) > 0 && types[len(types)-1] == "job-finished":
			_ = json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &finished)
		}
	}
	if finished == nil {
		t.Fatalf("no job-finished on the stream; types %v (err %v)", types, sc.Err())
	}
	t.Logf("build over HTTP settled in %v, %d events", time.Since(t0).Round(time.Millisecond), len(types))
	if types[0] != "job-started" {
		t.Errorf("first event %q", types[0])
	}
	o, _ := finished["outcome"].(map[string]any)
	if o["status"] != "succeeded" {
		t.Errorf("outcome %v", o)
	}
	// A reconnect that has every event is a 204: EventSource stops.
	req, _ = http.NewRequest("GET", h.base+"/api/jobs/"+itoa(out.Job)+"/events", nil)
	req.Header.Set("Authorization", "Bearer "+h.token)
	req.Header.Set("Last-Event-ID", lastID)
	if r2, err := http.DefaultClient.Do(req); err != nil || r2.StatusCode != 204 {
		t.Errorf("reconnect at the end: %v %v", r2.StatusCode, err)
	} else {
		r2.Body.Close()
	}

	resp, body = h.do("GET", "/api/jobs/"+itoa(out.Job), nil, true)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"state":"finished"`) || !strings.Contains(string(body), `"outcome"`) {
		t.Errorf("job: %d %s", resp.StatusCode, body)
	}
	resp, body = h.do("GET", "/api/history?dir="+dir, nil, true)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"id":"1@`) || !strings.Contains(string(body), `"trigger":"web"`) {
		t.Errorf("history: %d %.300s", resp.StatusCode, body)
	}
	resp, body = h.do("GET", "/api/toolchains", nil, true)
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"kinds"`) {
		t.Errorf("toolchains: %d %s", resp.StatusCode, body)
	}
	if resp, body = h.do("GET", "/api/config", nil, true); resp.StatusCode != 200 || !strings.Contains(string(body), "daemon.http") {
		t.Errorf("config: %d %s", resp.StatusCode, body)
	}
	if resp, body = h.do("GET", "/", nil, false); resp.StatusCode != 200 || !strings.Contains(string(body), "<html") {
		t.Errorf("dashboard: %d %.200s", resp.StatusCode, body)
	}
	// The client finds the same endpoint and token.
	if r := e.jk(dir, "web"); r.code != 0 || strings.TrimSpace(r.stdout) != h.base+"/#t="+h.token {
		t.Errorf("jk web: %s", r)
	}
	if r := e.jk(dir, "decide"); r.code != 0 || !strings.Contains(r.stdout, "no decision is waiting") {
		t.Errorf("jk decide with none waiting: %s", r)
	}
	if r := e.jk(dir, "-O", "jsonl", "web", "-T"); r.code != 0 || !strings.Contains(r.stdout, `"token":"`+h.token+`"`) {
		t.Errorf("jk web -T -O jsonl: %s", r)
	}
	if r := e.jk(dir, "-O", "jsonl", "web"); r.code != 0 || strings.Contains(r.stdout, `"token"`) {
		t.Errorf("jk web -O jsonl carries the token unasked: %s", r)
	}
	if r := e.jk(dir, "decide", "nope"); r.code != 1 || !strings.Contains(r.stderr, "no decision nope") {
		t.Errorf("jk decide nope: %s", r)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
