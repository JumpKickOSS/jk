// Package static serves the dashboard's files from an [fs.FS] (the daemon embeds them).
//
// Every file revalidates (`Cache-Control: no-cache`) against a strong ETag of its bytes, so a new
// daemon's dashboard shows on the next load and unchanged bytes cost a 304. There is no `max-age`:
// a still-fresh cached copy would hide a replacement daemon, security fixes included. Files carry
// their tree's Content-Security-Policy; every answer, 404 and 405 included, carries
// `X-Frame-Options: DENY` and `nosniff`. Only GET and HEAD are served. A path that names no file
// and has no extension falls back to `index.html` (the dashboard routes on the fragment, but a
// bookmarked path must still land on it); a path with `..`, a backslash, a NUL, an encoded slash or
// a dot segment is a 404, and directories are never listed.
package static

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/httpapi/sse"
)

// Index is the shell page served for `/` and for the fallback.
const Index = "index.html"

// NotBuilt is the answer for every page of a tree with no index.html: this jk was compiled where the
// dashboard's own build had not run (a plain `go build` in a fresh clone).
const NotBuilt = "This jk was built without its dashboard. Run `jk build` at the root of jk's source, which builds the dashboard and then a jk that holds it."

// Policy is the Vue dashboard's Content-Security-Policy. Every script, style, font and worker the
// dashboard loads is one of its own files (the libraries ship in its vendor/ tree), so no source
// names another origin and the dashboard works with no network. 'unsafe-eval' is Vue's runtime
// template compiler (the dashboard has no build step); it also covers the WebAssembly the Graphviz
// preview compiles. Monaco needs `blob:` workers (each language worker is a blob: script that
// importScripts its vendored bundle) and 'unsafe-inline' styles (it sets style attributes and
// injects style elements); its codicon font is a data: URL in its stylesheet. Images may come from
// anywhere: a document preview shows the images the document links. Nothing frames, embeds, is
// framed or submits a form.
const Policy = "default-src 'self'; " +
	"script-src 'self' 'unsafe-eval'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"connect-src 'self'; " +
	"font-src 'self' data:; worker-src 'self' blob:; " +
	"img-src 'self' blob: data: https: http:; " +
	"frame-src 'none'; frame-ancestors 'none'; object-src 'none'; base-uri 'none'; form-action 'none'"

// AppPolicy is the Content-Security-Policy of the application at /next/: its own files alone, and
// nothing evaluated, for its templates are compiled when it is built. 'unsafe-inline' styles are for
// the short notices, whose library adds its style element, and for the style attributes that place
// what floats. What is not named here is refused.
const AppPolicy = "default-src 'none'; " +
	"script-src 'self'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"connect-src 'self'; font-src 'self'; img-src 'self'; " +
	"frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// Types maps a file extension to its Content-Type. A file whose extension is not here is served
// as application/octet-stream.
var Types = map[string]string{
	"html":        "text/html; charset=utf-8",
	"htm":         "text/html; charset=utf-8",
	"css":         "text/css; charset=utf-8",
	"js":          "text/javascript; charset=utf-8",
	"mjs":         "text/javascript; charset=utf-8",
	"json":        "application/json; charset=utf-8",
	"map":         "application/json; charset=utf-8",
	"webmanifest": "application/manifest+json; charset=utf-8",
	"md":          "text/markdown; charset=utf-8",
	"txt":         "text/plain; charset=utf-8",
	"xml":         "application/xml; charset=utf-8",
	"svg":         "image/svg+xml",
	"png":         "image/png",
	"jpg":         "image/jpeg",
	"jpeg":        "image/jpeg",
	"gif":         "image/gif",
	"webp":        "image/webp",
	"ico":         "image/x-icon",
	"woff2":       "font/woff2",
	"woff":        "font/woff",
	"wasm":        "application/wasm",
}

// Handler serves files from one tree.
type Handler struct {
	fsys   fs.FS
	policy string
	mu     sync.Mutex
	tags   map[string]string // path -> quoted ETag
	// ModTime stamps Last-Modified; zero (an embedded tree has no times) omits it.
	ModTime time.Time
	// WriteTimeout is how long one slice of a file may wait on a client that stopped reading
	// (default sse.DefaultWriteLimit): the answer needs no token and holds one of the server's
	// request slots.
	WriteTimeout time.Duration
}

// New serves fsys, whose root holds index.html, under a Content-Security-Policy.
func New(fsys fs.FS, policy string) *Handler {
	return &Handler{fsys: fsys, policy: policy, tags: map[string]string{}, WriteTimeout: sse.DefaultWriteLimit}
}

// Write writes a large body in slices, each under a write deadline of limit, so a slow client
// that keeps reading gets all of it and one that stopped is cut off.
func Write(w http.ResponseWriter, limit time.Duration, b []byte) {
	rc := http.NewResponseController(w)
	for len(b) > 0 {
		n := min(len(b), 64<<10)
		_ = rc.SetWriteDeadline(time.Now().Add(limit))
		if _, err := w.Write(b[:n]); err != nil {
			return
		}
		b = b[n:]
	}
}

// ServeHTTP implements [http.Handler].
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	hd := w.Header()
	hd.Set("X-Frame-Options", "DENY")
	hd.Set("X-Content-Type-Options", "nosniff")
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		hd.Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name, ok := Clean(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	body, err := fs.ReadFile(h.fsys, name)
	if err != nil {
		// A directory, or nothing: an extension-less path lands on the shell; anything else is a 404.
		if path.Ext(name) != "" && name != Index {
			http.NotFound(w, r)
			return
		}
		name = Index
		if body, err = fs.ReadFile(h.fsys, name); err != nil {
			http.Error(w, NotBuilt, http.StatusNotImplemented)
			return
		}
	}
	tag := h.etag(name, body)
	hd.Set("Content-Security-Policy", h.policy)
	hd.Set("Cache-Control", "no-cache")
	hd.Set("ETag", tag)
	hd.Set("Content-Type", TypeOf(name))
	if name == "sw.js" {
		// The service worker's scope is the whole dashboard.
		hd.Set("Service-Worker-Allowed", "/")
	}
	if !h.ModTime.IsZero() {
		hd.Set("Last-Modified", h.ModTime.UTC().Format(http.TimeFormat))
	}
	if match := r.Header.Get("If-None-Match"); match != "" && etagMatches(match, tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	hd.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	Write(w, h.WriteTimeout, body)
}

// Clean turns a request path into a name in the tree, or false for a path that could reach
// outside it or route differently than it reads: `..` or `.` segments, empty segments, a
// backslash, a NUL or other control character, or an encoded `/`, `\` or `%`.
func Clean(r *http.Request) (string, bool) {
	raw := r.URL.EscapedPath()
	low := strings.ToLower(raw)
	if strings.Contains(low, "%2f") || strings.Contains(low, "%5c") || strings.Contains(low, "%25") || strings.Contains(low, "%00") {
		return "", false
	}
	p := r.URL.Path
	if !strings.HasPrefix(p, "/") {
		return "", false
	}
	p = p[1:]
	if p == "" {
		return Index, true
	}
	if strings.HasSuffix(p, "/") {
		p = strings.TrimSuffix(p, "/")
		if p == "" {
			return Index, true
		}
	}
	for _, c := range p {
		if c == '\\' || c < 0x20 || c == 0x7f {
			return "", false
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", false
		}
	}
	if !fs.ValidPath(p) {
		return "", false
	}
	return p, true
}

// TypeOf is the Content-Type for a file name.
func TypeOf(name string) string {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))
	if t, ok := Types[ext]; ok {
		return t
	}
	return "application/octet-stream"
}

func (h *Handler) etag(name string, body []byte) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if t, ok := h.tags[name]; ok {
		return t
	}
	sum := sha256.Sum256(body)
	t := `"` + hex.EncodeToString(sum[:16]) + `"`
	h.tags[name] = t
	return t
}

// etagMatches implements If-None-Match's weak comparison over a list (or `*`).
func etagMatches(header, tag string) bool {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "*" || strings.TrimPrefix(part, "W/") == tag {
			return true
		}
	}
	return false
}
