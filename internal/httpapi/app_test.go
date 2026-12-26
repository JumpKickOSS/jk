package httpapi

import (
	"strings"
	"testing"
	"testing/fstest"

	"jumpkick.build/jk/internal/httpapi/static"
)

// The application beside the dashboard: its files and pages under /next/, the dashboard's
// everywhere else, and a page that says so when the application was not built.
func TestAppServedBesideTheDashboard(t *testing.T) {
	built := fstest.MapFS{"index.html": {Data: []byte("the application")}, "assets/index-1.js": {Data: []byte("app code")}}
	for _, c := range []struct {
		name string
		app  fstest.MapFS
		path string
		code int
		body string
	}{
		{"its page", built, "/next/", 200, "the application"},
		{"the page without its slash", built, "/next", 307, ""},
		{"its asset", built, "/next/assets/index-1.js", 200, "app code"},
		{"an asset it lacks", built, "/next/assets/index-2.js", 404, ""},
		{"outside it", built, "/next/%2e%2e/index.html", 404, ""},
		{"the dashboard", built, "/", 200, string(webFS["index.html"].Data)},
		{"not built", fstest.MapFS{".gitkeep": {}}, "/next/", 501, static.NotBuilt},
	} {
		srv, _, _ := testServer(t, func(o *Options) { o.App = c.app })
		w := serve(srv, "GET", c.path, "")
		if body := w.Body.String(); w.Code != c.code || !strings.Contains(body, c.body) {
			t.Errorf("%s: %s answers %d %q, want %d %q", c.name, c.path, w.Code, body, c.code, c.body)
		}
	}
}

// Each dashboard has its own policy: the application's never gets the one Vue needs.
func TestEachDashboardHasItsPolicy(t *testing.T) {
	srv, _, _ := testServer(t, func(o *Options) { o.App = fstest.MapFS{"index.html": {Data: []byte("the application")}} })
	for path, want := range map[string]string{"/": static.Policy, "/next/": static.AppPolicy, "/next/project": static.AppPolicy} {
		if got := serve(srv, "GET", path, "").Header().Get("Content-Security-Policy"); got != want {
			t.Errorf("%s: policy %q, want %q", path, got, want)
		}
	}
}
