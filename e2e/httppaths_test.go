package e2e

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

// The routes that take a path, in one home and daemon serving a workspace per subtest (each a
// fresh copy of the tiny fixture under a directory of its own).
func TestHTTPPaths(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		name string
		run  func(*testing.T, *env)
	}{
		{"history record by id", httpHistoryRecordByID},
		{"job pack sections", httpJobPackSections},
		{"any absolute path", httpAnyAbsolutePath},
		{"project files", httpProjectFiles},
	} {
		t.Run(c.name, func(t *testing.T) { c.run(t, e.sub(t)) })
	}
}

// httpAnyAbsolutePath: a route's directory may be any absolute path, also a project no jk has
// opened yet; a relative one, which would be read against the daemon's own directory, is a 400.
func httpAnyAbsolutePath(t *testing.T, e *env) {
	ws, unopened := fixture(t, "tiny"), fixture(t, "tiny")
	if r := e.jk(ws, "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	h := e.httpClient(e.status())
	q := url.QueryEscape
	for name, get := range map[string]func(p string) (*http.Response, []byte){
		"GET /api/project": func(p string) (*http.Response, []byte) { return h.do("GET", "/api/project?dir="+q(p), nil, true) },
		"GET /api/history": func(p string) (*http.Response, []byte) { return h.do("GET", "/api/history?dir="+q(p), nil, true) },
		"POST /api/cancel": func(p string) (*http.Response, []byte) {
			return h.do("POST", "/api/cancel", map[string]any{"dir": p}, true)
		},
	} {
		for _, p := range []string{ws, filepath.Join(ws, "calc"), unopened} {
			if resp, body := get(p); resp.StatusCode != 200 {
				t.Errorf("%s with %s: %d %.300s", name, p, resp.StatusCode, body)
			}
		}
		if resp, body := get("calc"); resp.StatusCode != 400 {
			t.Errorf("%s with a relative path: %d %.300s, want 400", name, resp.StatusCode, body)
		}
	}
}

// httpProjectFiles: the file viewer's routes serve the source of a workspace jk ran in, and of no
// other directory.
func httpProjectFiles(t *testing.T, e *env) {
	ws, unopened := fixture(t, "tiny"), fixture(t, "tiny")
	writeFile(t, filepath.Join(ws, ".env"), "KEY=hunter2\n")
	if r := e.jk(ws, "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	h := e.httpClient(e.status())
	_, body := h.do("GET", "/api/history?limit=1&dir="+url.QueryEscape(ws), nil, true)
	var recs []struct{ Workspace string }
	if json.Unmarshal(body, &recs) != nil || len(recs) != 1 {
		t.Fatalf("GET /api/history: %.300s", body)
	}
	for _, c := range []struct {
		route, dir, path string
		status           int
		want             string
	}{
		{"tree", recs[0].Workspace, "", 200, `"go.mod"`},
		{"file", recs[0].Workspace, "go.mod", 200, `"content":"module `},
		{"file/raw", recs[0].Workspace, "go.mod", 200, "module "},
		{"file/raw", recs[0].Workspace, ".env", 404, `"reason":"not-found"`},
		{"file/raw", recs[0].Workspace, "../x", 400, `"reason":"bad-path"`},
		{"file", unopened, "go.mod", 404, "no workspace"},
	} {
		target := "/api/project/" + c.route + "?dir=" + url.QueryEscape(c.dir) + "&path=" + url.QueryEscape(c.path)
		if resp, body := h.do("GET", target, nil, true); resp.StatusCode != c.status || !strings.Contains(string(body), c.want) || strings.Contains(string(body), "hunter2") {
			t.Errorf("GET %s: %d %.300s, want %d with %s", target, resp.StatusCode, body, c.status, c.want)
		}
		if resp, _ := h.do("GET", target, nil, false); resp.StatusCode != 401 {
			t.Errorf("GET %s with no token: %d", target, resp.StatusCode)
		}
	}
}
