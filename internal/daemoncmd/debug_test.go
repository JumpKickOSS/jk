package daemoncmd

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// JKD_PPROF serves only a request that carries the daemon's HTTP token (SECURITY.md: it was
// unauthenticated, and any local process can reach loopback).
func TestPprofNeedsTheToken(t *testing.T) {
	h := pprofHandler("s3cret")
	for _, c := range []struct {
		name string
		req  func() *http.Request
		code int
	}{
		{"none", func() *http.Request { return httptest.NewRequest("GET", "/debug/pprof/", nil) }, http.StatusUnauthorized},
		{"wrong", func() *http.Request { return httptest.NewRequest("GET", "/debug/pprof/?token=nope", nil) }, http.StatusUnauthorized},
		{"query", func() *http.Request { return httptest.NewRequest("GET", "/debug/pprof/?token=s3cret", nil) }, http.StatusOK},
		{"bearer", func() *http.Request {
			r := httptest.NewRequest("GET", "/debug/pprof/cmdline", nil)
			r.Header.Set("Authorization", "Bearer s3cret")
			return r
		}, http.StatusOK},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, c.req())
		if w.Code != c.code {
			t.Errorf("%s: %d, want %d", c.name, w.Code, c.code)
		}
	}
	w := httptest.NewRecorder()
	pprofHandler("").ServeHTTP(w, httptest.NewRequest("GET", "/debug/pprof/?token=", nil))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("an empty token served: %d", w.Code)
	}
}
