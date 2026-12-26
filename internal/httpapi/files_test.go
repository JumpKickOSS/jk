package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/srctree"
)

// onlyDir is a Files that knows one workspace.
type onlyDir string

func (d onlyDir) Files(_ context.Context, dir string) (*srctree.Tree, error) {
	if dir != string(d) {
		return nil, &Error{Code: CodeUnknownJob, Message: "no such workspace"}
	}
	return srctree.Open(dir)
}

const pngBytes = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"

func filesServer(t *testing.T) (get func(route, path string, hdr map[string]string) (*http.Response, string), do func(method, target string, hdr map[string]string) (*http.Response, string), dir string) {
	t.Helper()
	base := t.TempDir()
	dir = filepath.Join(base, "ws")
	for rel, body := range map[string]string{
		"ws/src/main.go": "package main // <b>\n", "ws/.env": "KEY=hunter2\n", "ws/.gitignore": "dist/\n", "ws/dist/a.js": "x\n",
		"ws/logo.png": pngBytes, "ws/page.png": "<html><script>alert(1)</script>", "ws/page.html": "<html><script>alert(1)</script>",
		"ws/art.svg": `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`, "ws/é \"q\".txt": "q\n",
		"ws/big.txt": strings.Repeat("a", srctree.MaxTextBytes+1), "outside.txt": "hunter2\n",
	} {
		if os.PathSeparator == '\\' && strings.Contains(rel, `"`) {
			continue // no name on Windows
		}
		p := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, ts, _ := testServer(t, func(o *Options) { o.Files = onlyDir(dir) })
	do = func(method, target string, hdr map[string]string) (*http.Response, string) {
		t.Helper()
		resp := req(t, ts, method, target, "", hdr)
		return resp, readAll(t, resp)
	}
	get = func(route, path string, hdr map[string]string) (*http.Response, string) {
		t.Helper()
		return do("GET", route+"?dir="+url.QueryEscape(dir)+"&path="+url.QueryEscape(path), hdr)
	}
	return get, do, dir
}

const (
	treeRoute = "/api/project/tree"
	fileRoute = "/api/project/file"
	rawRoute  = "/api/project/file/raw"
)

var fileRoutes = []string{treeRoute, fileRoute, rawRoute}

func TestFileRoutes(t *testing.T) {
	get, do, dir := filesServer(t)
	resp, body := get(treeRoute, "", nil)
	var l srctree.Listing
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &l) != nil || l.Path != "." || len(l.Entries) < 5 {
		t.Fatalf("tree: %d %s", resp.StatusCode, body)
	}
	for _, e := range l.Entries {
		if e.Name == ".env" || e.Name == "dist" || e.Name == ".gitignore" {
			t.Errorf("the tree lists %s", e.Name)
		}
	}
	resp, body = get(fileRoute, "src/main.go", nil)
	var f srctree.Text
	if resp.StatusCode != 200 || json.Unmarshal([]byte(body), &f) != nil || f.Path != "src/main.go" || f.Content != "package main // <b>\n" {
		t.Errorf("file: %d %s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("file: Content-Type %q", ct)
	}
	for _, route := range fileRoutes {
		path := "src/main.go"
		if route == treeRoute {
			path = "src"
		}
		q := route + "?dir=" + url.QueryEscape(dir) + "&path=" + path
		if resp, body := do("HEAD", q, nil); resp.StatusCode != 200 || body != "" || resp.ContentLength <= 0 {
			t.Errorf("HEAD %s: %d, length %d, body %q", route, resp.StatusCode, resp.ContentLength, body)
		}
		if resp, _ := do("GET", q+"&line=3", nil); resp.StatusCode != 400 {
			t.Errorf("%s with an unknown parameter: %d", route, resp.StatusCode)
		}
		if resp, _ := do("GET", route+"?path="+path, nil); resp.StatusCode != 400 {
			t.Errorf("%s without dir: %d", route, resp.StatusCode)
		}
		if resp, _ := do("GET", route+"?dir=ws&path="+path, nil); resp.StatusCode != 400 {
			t.Errorf("%s with a relative dir: %d", route, resp.StatusCode)
		}
		// Not the workspace itself: its parent, and a directory in it.
		for _, other := range []string{filepath.Dir(dir), filepath.Join(dir, "src"), dir + string(filepath.Separator) + ".."} {
			if resp, body := do("GET", route+"?dir="+url.QueryEscape(other)+"&path=ws/.env", nil); resp.StatusCode != 404 || strings.Contains(body, "hunter2") {
				t.Errorf("%s of an unknown workspace: %d %s", route, resp.StatusCode, body)
			}
		}
	}
}

// Every refusal is an error object with its reason, and never the file's bytes.
func TestFileRefusals(t *testing.T) {
	get, do, dir := filesServer(t)
	for _, c := range []struct {
		route, path string
		status      int
		reason      srctree.Reason
	}{
		{fileRoute, "../outside.txt", 400, srctree.ReasonPath},
		{rawRoute, "../outside.txt", 400, srctree.ReasonPath},
		{treeRoute, "..", 400, srctree.ReasonPath},
		{rawRoute, filepath.ToSlash(filepath.Join(filepath.Dir(dir), "outside.txt")), 400, srctree.ReasonPath},
		{fileRoute, ".env", 404, srctree.ReasonNotFound},
		{rawRoute, ".env", 404, srctree.ReasonNotFound},
		{rawRoute, "dist/a.js", 404, srctree.ReasonNotFound},
		{fileRoute, "nope", 404, srctree.ReasonNotFound},
		{fileRoute, "src", 404, srctree.ReasonNotFile},
		{treeRoute, "logo.png", 404, srctree.ReasonNotDirectory},
		{fileRoute, "big.txt", 413, srctree.ReasonTooLarge},
		{fileRoute, "logo.png", 415, srctree.ReasonBinary},
	} {
		resp, body := get(c.route, c.path, nil)
		var e struct {
			Error string `json:"error"`
			Code  int64  `json:"code"`
			Data  struct {
				Reason         srctree.Reason `json:"reason"`
				Size, MaxBytes int64
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(body), &e); err != nil || resp.StatusCode != c.status || e.Data.Reason != c.reason || e.Error == "" || e.Code == 0 || strings.Contains(body, "hunter2") {
			t.Errorf("%s %q: %d %s, want %d %s", c.route, c.path, resp.StatusCode, body, c.status, c.reason)
		}
		if c.reason == srctree.ReasonTooLarge && (e.Data.Size != srctree.MaxTextBytes+1 || e.Data.MaxBytes != srctree.MaxTextBytes) {
			t.Errorf("too large says %+v", e.Data)
		}
	}
	// Escaped again in the query, "..", "/" and NUL are the characters of a name.
	for _, p := range []string{"%252e%252e%252foutside.txt", "..%2foutside.txt", "%2e%2e/outside.txt", "src/main.go%00.png"} {
		if resp, body := do("GET", rawRoute+"?dir="+url.QueryEscape(dir)+"&path="+p, nil); resp.StatusCode < 400 || strings.Contains(body, "hunter2") {
			t.Errorf("path=%s: %d %s", p, resp.StatusCode, body)
		}
	}
}

// Raw bytes are never a page: an image only when the bytes are one, and everything a download.
func TestRawContent(t *testing.T) {
	get, _, _ := filesServer(t)
	for path, ctype := range map[string]string{
		"logo.png": "image/png", "page.png": "application/octet-stream", "page.html": "application/octet-stream",
		"art.svg": "application/octet-stream", "src/main.go": "application/octet-stream",
	} {
		resp, body := get(rawRoute, path, nil)
		h := resp.Header
		if resp.StatusCode != 200 || h.Get("Content-Type") != ctype || h.Get("X-Content-Type-Options") != "nosniff" ||
			!strings.HasPrefix(h.Get("Content-Disposition"), "attachment; ") || h.Get("Content-Security-Policy") != "default-src 'none'; sandbox" ||
			h.Get("Cross-Origin-Resource-Policy") != "same-origin" || h.Get("Cache-Control") != "no-store" || int64(len(body)) != resp.ContentLength {
			t.Errorf("%s: %d %v", path, resp.StatusCode, h)
		}
		if path == "logo.png" && body != pngBytes {
			t.Errorf("logo.png: %q", body)
		}
	}
	if resp, body := get(rawRoute, "big.txt", nil); resp.StatusCode != 200 || len(body) != srctree.MaxTextBytes+1 {
		t.Errorf("a file too large for text: %d, %d bytes", resp.StatusCode, len(body))
	}
	if os.PathSeparator == '/' {
		resp, _ := get(rawRoute, `é "q".txt`, nil)
		if got := resp.Header.Get("Content-Disposition"); got != "attachment; filename*=UTF-8''%C3%A9%20%22q%22.txt" {
			t.Errorf("a name that needs quoting: %s", got)
		}
	}
}

// The file routes stand behind the gates of every other, and none writes.
func TestFileRouteGates(t *testing.T) {
	get, do, dir := filesServer(t)
	for _, route := range fileRoutes {
		path := "src/main.go"
		if route == treeRoute {
			path = ""
		}
		for name, c := range map[string]struct {
			hdr  map[string]string
			want int
		}{
			"no token":          {map[string]string{"Authorization": ""}, 401},
			"another origin":    {map[string]string{"Origin": "http://evil.example"}, 403},
			"a null origin":     {map[string]string{"Origin": "null"}, 403},
			"a cross-site load": {map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
			"another port":      {map[string]string{"Sec-Fetch-Site": "same-site"}, 403},
			"a rebound name":    {map[string]string{"Host": "evil.example"}, 421},
			"another daemon":    {map[string]string{EpochHeader: "0@0"}, 409},
		} {
			if resp, body := get(route, path, c.hdr); resp.StatusCode != c.want || strings.Contains(body, "package main") {
				t.Errorf("%s, %s: %d, want %d: %s", route, name, resp.StatusCode, c.want, body)
			}
		}
		q := route + "?dir=" + url.QueryEscape(dir) + "&path=" + path
		if resp, _ := do("GET", q+"&access_token="+testToken, map[string]string{"Authorization": ""}); resp.StatusCode != 401 {
			t.Errorf("%s with the token in the query: %d", route, resp.StatusCode)
		}
		for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
			if resp, _ := do(m, q, nil); resp.StatusCode != 405 || resp.Header.Get("Allow") != "GET, HEAD" {
				t.Errorf("%s %s: %d, Allow %q", m, route, resp.StatusCode, resp.Header.Get("Allow"))
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "src", "main.go")); err != nil || string(b) != "package main // <b>\n" {
		t.Errorf("the file after them all: %q %v", b, err)
	}
}

func TestFilesUnsupported(t *testing.T) {
	_, ts, _ := testServer(t, nil)
	for _, route := range fileRoutes {
		if resp := req(t, ts, "GET", route+"?dir="+url.QueryEscape(dirW), "", nil); resp.StatusCode != 501 {
			t.Errorf("%s with no backend: %d", route, resp.StatusCode)
		}
	}
}
