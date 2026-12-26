package static

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

var tree = fstest.MapFS{
	"index.html":           {Data: []byte("<!doctype html>shell")},
	"app.js":               {Data: []byte("export {}")},
	"style.css":            {Data: []byte("body{}")},
	"sw.js":                {Data: []byte("self")},
	"vendor/vue/vue.js":    {Data: []byte("vue")},
	"icon.png":             {Data: []byte("png")},
	"manifest.webmanifest": {Data: []byte("{}")},
	"blob.bin":             {Data: []byte{0}},
}

func get(h http.Handler, method, target string, hdr map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://127.0.0.1"+"/", nil)
	r.URL.Path = target
	r.URL.RawPath = ""
	if strings.Contains(target, "%") {
		r.URL.RawPath = target
	}
	r.RequestURI = target
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestServe(t *testing.T) {
	h := New(tree, Policy)
	cases := []struct {
		path, ctype, body string
		want              int
	}{
		{"/", "text/html; charset=utf-8", "<!doctype html>shell", 200},
		{"/index.html", "text/html; charset=utf-8", "<!doctype html>shell", 200},
		{"/app.js", "text/javascript; charset=utf-8", "export {}", 200},
		{"/style.css", "text/css; charset=utf-8", "body{}", 200},
		{"/vendor/vue/vue.js", "text/javascript; charset=utf-8", "vue", 200},
		{"/icon.png", "image/png", "png", 200},
		{"/manifest.webmanifest", "application/manifest+json; charset=utf-8", "{}", 200},
		{"/blob.bin", "application/octet-stream", "\x00", 200},
		// SPA fallback: an extension-less path that names nothing lands on the shell.
		{"/project/abc", "text/html; charset=utf-8", "<!doctype html>shell", 200},
		{"/vendor/", "text/html; charset=utf-8", "<!doctype html>shell", 200}, // a directory is never listed
		{"/missing.js", "", "", 404},
		{"/vendor/vue/missing.css", "", "", 404},
	}
	for _, c := range cases {
		w := get(h, "GET", c.path, nil)
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d", c.path, w.Code, c.want)
			continue
		}
		if w.Header().Get("X-Frame-Options") != "DENY" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: safe headers missing", c.path)
		}
		if c.want != 200 {
			continue
		}
		if got := w.Header().Get("Content-Type"); got != c.ctype {
			t.Errorf("%s: content type %q", c.path, got)
		}
		if w.Body.String() != c.body {
			t.Errorf("%s: body %q", c.path, w.Body.String())
		}
		if w.Header().Get("Content-Security-Policy") != Policy || w.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("%s: CSP or cache headers", c.path)
		}
	}
	if w := get(h, "GET", "/sw.js", nil); w.Header().Get("Service-Worker-Allowed") != "/" {
		t.Error("service worker scope")
	}
}

func TestETag(t *testing.T) {
	h := New(tree, Policy)
	w := get(h, "GET", "/app.js", nil)
	tag := w.Header().Get("ETag")
	if !strings.HasPrefix(tag, `"`) || len(tag) < 10 {
		t.Fatalf("etag %q", tag)
	}
	for _, inm := range []string{tag, "W/" + tag, `"other", ` + tag, "*"} {
		w := get(h, "GET", "/app.js", map[string]string{"If-None-Match": inm})
		if w.Code != 304 || w.Body.Len() != 0 || w.Header().Get("ETag") != tag {
			t.Errorf("If-None-Match %s: %d", inm, w.Code)
		}
	}
	if w := get(h, "GET", "/app.js", map[string]string{"If-None-Match": `"stale"`}); w.Code != 200 {
		t.Errorf("stale tag: %d", w.Code)
	}
	if other := get(h, "GET", "/style.css", nil).Header().Get("ETag"); other == tag {
		t.Error("two files share a tag")
	}
}

func TestMethodsAndHead(t *testing.T) {
	h := New(tree, Policy)
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		w := get(h, m, "/app.js", nil)
		if w.Code != 405 || w.Header().Get("Allow") != "GET, HEAD" || w.Header().Get("X-Frame-Options") != "DENY" {
			t.Errorf("%s: %d %v", m, w.Code, w.Header())
		}
	}
	w := get(h, "HEAD", "/app.js", nil)
	if w.Code != 200 || w.Body.Len() != 0 || w.Header().Get("Content-Length") != "9" {
		t.Errorf("HEAD: %d %q %q", w.Code, w.Body.String(), w.Header().Get("Content-Length"))
	}
}

// A tree nothing built has no index.html: every page says so, and a file is still a plain 404.
func TestNotBuilt(t *testing.T) {
	h := New(fstest.MapFS{".gitkeep": {}}, Policy)
	for path, want := range map[string]int{"/": 501, "/index.html": 501, "/project/abc": 501, "/assets/index.js": 404} {
		w := get(h, "GET", path, nil)
		if w.Code != want || (w.Code == 501) != strings.Contains(w.Body.String(), NotBuilt) {
			t.Errorf("%s: %d %q, want %d", path, w.Code, w.Body.String(), want)
		}
	}
}

func TestTraversal(t *testing.T) {
	h := New(tree, Policy)
	for _, p := range []string{
		"/../etc/passwd",
		"/vendor/../../secret",
		"/./app.js",
		"/vendor//vue/vue.js",
		"/vendor/..",
		"/app.js%2f..%2f",
		"/..%2fapp.js",
		"/%2e%2e/app.js",
		"/a%5cb",
		"/a\\b",
		"/app.js\x00.png",
		"/%00",
		"/%252e%252e/x",
	} {
		w := get(h, "GET", p, nil)
		if w.Code != 404 {
			t.Errorf("%q: %d %q", p, w.Code, w.Body.String())
		}
	}
}

func TestTypeOf(t *testing.T) {
	for name, want := range map[string]string{
		"a.MJS": "text/javascript; charset=utf-8", "x.woff2": "font/woff2", "x.svg": "image/svg+xml",
		"x": "application/octet-stream", "x.exe": "application/octet-stream",
	} {
		if got := TypeOf(name); got != want {
			t.Errorf("TypeOf(%q) = %q", name, got)
		}
	}
}

// directives are a policy's sources, by directive.
func directives(policy string) map[string][]string {
	out := map[string][]string{}
	for _, d := range strings.Split(policy, ";") {
		if f := strings.Fields(d); len(f) > 0 {
			out[f[0]] = f[1:]
		}
	}
	return out
}

// A dashboard loads nothing from another origin, so the directives for what it loads name only
// itself and the keywords it needs. A host, a scheme wildcard or a missing directive (which would
// fall back to default-src) fails.
func TestPolicyNamesNoOtherOrigin(t *testing.T) {
	allowed := map[string]bool{"'self'": true, "'unsafe-eval'": true, "'unsafe-inline'": true, "blob:": true, "data:": true}
	for name, policy := range map[string]string{"Policy": Policy, "AppPolicy": AppPolicy} {
		got := directives(policy)
		for _, d := range []string{"script-src", "style-src", "font-src", "connect-src"} {
			if len(got[d]) == 0 {
				t.Errorf("%s has no %s", name, d)
			}
			for _, src := range got[d] {
				if !allowed[src] {
					t.Errorf("%s: %s allows %s", name, d, src)
				}
			}
		}
	}
}

// The application's policy allows nothing that the Vue dashboard's does not, and no evaluated code.
func TestAppPolicyIsNoLooser(t *testing.T) {
	vue, app := directives(Policy), directives(AppPolicy)
	sources := func(p map[string][]string, d string) []string {
		if s, ok := p[d]; ok {
			return s
		}
		return p["default-src"]
	}
	for d := range app {
		for _, src := range app[d] {
			if src != "'none'" && !slices.Contains(sources(vue, d), src) {
				t.Errorf("%s allows %s, which Policy does not", d, src)
			}
		}
	}
	for d := range vue {
		// These do not fall back to default-src: left out, they allow everything.
		if d == "frame-ancestors" || d == "base-uri" || d == "form-action" {
			if !slices.Equal(app[d], vue[d]) {
				t.Errorf("%s is %v, want %v", d, app[d], vue[d])
			}
		}
	}
	if got := app["default-src"]; !slices.Equal(got, []string{"'none'"}) {
		t.Errorf("default-src is %v", got)
	}
	if strings.Contains(AppPolicy, "unsafe-eval") {
		t.Error("the application needs no evaluated code")
	}
}
