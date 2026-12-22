package e2e

import (
	"net/http"
	"net/url"
	"path/filepath"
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
