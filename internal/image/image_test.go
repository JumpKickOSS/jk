package image

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

// The logins here are made up.
const (
	user, password = "ann", "made-up-password-7f3a"
	bearer         = "made-up-token-19cc"
)

// reg is a registry on this machine that may ask for a login, count and fail.
type reg struct {
	*httptest.Server
	host string

	mu       sync.Mutex
	basic    bool           // asks for user and password
	tokens   string         // else the token service it names
	blobsAt  string         // sends blob reads there, as a registry over a storage service
	fail     map[string]int // "METHOD path-part" -> how many times to answer 503
	mounts   int
	calls    []string          // METHOD path
	authSeen map[string]string // path -> Authorization
	in       map[string]bool   // repository/blobs/digest: which repository has a blob
}

func newReg(t *testing.T) *reg {
	t.Helper()
	r := &reg{fail: map[string]int{}, authSeen: map[string]string{}, in: map[string]bool{}}
	inner := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		r.mu.Lock()
		r.calls = append(r.calls, q.Method+" "+q.URL.Path)
		auth := q.Header.Get("Authorization")
		r.authSeen[q.URL.Path] = auth
		basic, tokens, blobsAt := r.basic, r.tokens, r.blobsAt
		for k, n := range r.fail {
			m, p, _ := strings.Cut(k, " ")
			if n > 0 && q.Method == m && strings.Contains(q.URL.Path, p) {
				r.fail[k]--
				r.mu.Unlock()
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		r.mu.Unlock()
		if basic {
			if u, p, ok := q.BasicAuth(); !ok || u != user || p != password {
				w.Header().Set("WWW-Authenticate", `Basic realm="r"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
		} else if tokens != "" && auth != "Bearer "+bearer {
			w.Header().Set("WWW-Authenticate", `Bearer realm="`+tokens+`",service="reg",scope="x"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if blobsAt != "" && q.Method == http.MethodGet && strings.Contains(q.URL.Path, "/blobs/sha256:") {
			http.Redirect(w, q, blobsAt+q.URL.Path+"?signature=made-up-signature", http.StatusTemporaryRedirect)
			return
		}
		// The registry behind keeps one set of blobs; a real one keeps each repository's apart.
		if repo, up, ok := strings.Cut(q.URL.Path, "/blobs/"); ok {
			v := q.URL.Query()
			r.mu.Lock()
			switch {
			case q.Method == http.MethodHead && !r.in[repo+"/"+up]:
				r.mu.Unlock()
				w.WriteHeader(http.StatusNotFound)
				return
			case q.Method == http.MethodPut:
				r.in[repo+"/"+v.Get("digest")] = true
			case v.Get("mount") != "" && r.in["/v2/"+v.Get("from")+"/"+v.Get("mount")]:
				r.in[repo+"/"+v.Get("mount")] = true
				r.mounts++
				r.mu.Unlock()
				w.WriteHeader(http.StatusCreated)
				return
			}
			r.mu.Unlock()
		}
		inner.ServeHTTP(w, q)
	}))
	t.Cleanup(r.Close)
	r.host = strings.TrimPrefix(r.URL, "http://")
	return r
}

func (r *reg) count(prefix, part string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, c := range r.calls {
		if strings.HasPrefix(c, prefix) && strings.Contains(c, part) {
			n++
		}
	}
	return n
}

func (r *reg) forget() { r.mu.Lock(); r.calls = nil; r.mu.Unlock() }

func client(l func(context.Context, string) (Login, bool, error)) *Client {
	return &Client{Login: l, Wait: func(context.Context, time.Duration) error { return nil }}
}

func madeUp(context.Context, string) (Login, bool, error) {
	c, err := creds.FromLogin(creds.Login{Username: user, Secret: password})
	return Login{cred: c, user: user, set: true}, true, err
}

func bases(t *testing.T, c *Client) *Bases {
	t.Helper()
	s, err := cas.Open(filepath.Join(t.TempDir(), "cas"))
	if err != nil {
		t.Fatal(err)
	}
	return &Bases{Dir: filepath.Join(t.TempDir(), "images"), Store: s, Client: c}
}

func tag(t *testing.T, s string) name.Tag {
	t.Helper()
	r, err := name.NewTag(s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func text(s string) *string { return &s }

func layer(t *testing.T, n, platform string, es ...Entry) Built {
	t.Helper()
	dir := t.TempDir()
	l, err := BuildLayer(context.Background(), n, platform, es, dir)
	if err != nil {
		t.Fatal(err)
	}
	return Built{Layer: l, Dir: dir}
}

// scratch is a base from nothing, for a platform.
func scratch(platform string) Base {
	os, arch, _ := strings.Cut(platform, "/")
	m, _ := json.Marshal(v1.Manifest{SchemaVersion: 2, MediaType: types.OCIManifestSchema1, Config: v1.Descriptor{Digest: sum(nil)}})
	c, _ := json.Marshal(v1.ConfigFile{OS: os, Architecture: arch, Config: v1.Config{User: "app", Env: []string{"PATH=/bin", "LANG=C"}, Cmd: []string{"sh"}, WorkingDir: "/"}})
	return Base{Ref: "scratch.example/none", Platform: platform, Manifest: m, Config: c}
}

// seed pushes a base image of the platforms to ref.
func seed(t *testing.T, r *reg, ref string, platforms ...string) {
	t.Helper()
	var bs []Base
	for _, p := range platforms {
		bs = append(bs, scratch(p))
	}
	img, err := Build(bs, []Built{layer(t, "os", "", Entry{Text: text("base of " + ref), To: "/etc/base"}), layer(t, "certs", "", Entry{Text: text("certificates"), To: "/etc/certs"})}, Settings{})
	if err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	b, tk, at := r.basic, r.tokens, r.blobsAt
	r.basic, r.tokens, r.blobsAt = false, "", ""
	r.mu.Unlock()
	if _, err := img.Push(context.Background(), &Bases{Client: client(nil)}, tag(t, r.host+"/"+ref), func(string) {}); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.basic, r.tokens, r.blobsAt = b, tk, at
	r.mu.Unlock()
	r.forget()
}

func build(t *testing.T, b *Bases, ref string, s Settings, layers []Built, platforms ...string) *Image {
	t.Helper()
	var bs []Base
	for _, p := range platforms {
		base, err := b.Resolve(context.Background(), ref, p)
		if err != nil {
			t.Fatal(err)
		}
		bs = append(bs, base)
	}
	img, err := Build(bs, layers, s)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func silent(string) {}

// A push sends what the registry lacks: the base's layers are mounted from its repository there, the
// second push of the same image sends nothing, and one after an edit the changed layer alone.
func TestPushSendsWhatIsMissing(t *testing.T) {
	r := newReg(t)
	seed(t, r, "bases/os:1", "linux/amd64")
	b := bases(t, client(nil))
	to := tag(t, r.host+"/team/app:1")
	ctx := context.Background()
	app := func(s string) *Image {
		return build(t, b, r.host+"/bases/os:1", Settings{Entrypoint: []string{"/app/x"}}, []Built{
			layer(t, "libs", "", Entry{Text: text("libraries"), To: "/app/lib"}), layer(t, "app", "", Entry{Text: text(s), To: "/app/x"})}, "linux/amd64")
	}
	sent, err := app("one").Push(ctx, b, to, silent)
	if err != nil {
		t.Fatal(err)
	}
	if sent != 3 { // two layers and the configuration
		t.Errorf("the first push sent %d blobs, want 3 (the base's mounted)", sent)
	}
	if r.mounts != 2 {
		t.Errorf("%d layers of the base were mounted, want 2", r.mounts)
	}
	if n := r.count("GET", "/blobs/sha256:"); n != 1 {
		t.Errorf("the push read %d blobs of the base, want its configuration alone", n)
	}
	if sent, err = app("one").Push(ctx, b, to, silent); err != nil || sent != 0 {
		t.Errorf("the same push sent %d blobs (%v)", sent, err)
	}
	if sent, err = app("two").Push(ctx, b, to, silent); err != nil || sent != 2 {
		t.Errorf("a push after an edit sent %d blobs (%v), want the layer and the configuration", sent, err)
	}
	// What was pushed is what was built.
	got, err := b.Client.Digest(ctx, to)
	if err != nil || got != app("two").Digest {
		t.Errorf("the registry has %v (%v)", got, err)
	}
	// To another registry the base's layers go too.
	other := newReg(t)
	if sent, err = app("one").Push(ctx, b, tag(t, other.host+"/team/app:1"), silent); err != nil || sent != 5 {
		t.Errorf("a push elsewhere sent %d blobs (%v), want 5", sent, err)
	}
}

func TestPushOfTwoPlatforms(t *testing.T) {
	r := newReg(t)
	seed(t, r, "os:1", "linux/amd64", "linux/arm64")
	b := bases(t, client(nil))
	img := build(t, b, r.host+"/os:1", Settings{}, []Built{
		layer(t, "conf", "", Entry{Text: text("any"), To: "/etc/app"}),
		layer(t, "app", "linux/amd64", Entry{Text: text("amd64"), To: "/app"}),
		layer(t, "app", "linux/arm64", Entry{Text: text("arm64"), To: "/app"}),
	}, "linux/amd64", "linux/arm64")
	to := tag(t, r.host+"/app:1")
	if _, err := img.Push(context.Background(), b, to, silent); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"linux/amd64", "linux/arm64"} {
		got, err := bases(t, client(nil)).Resolve(context.Background(), to.String(), p)
		if err != nil {
			t.Fatal(err)
		}
		var m v1.Manifest
		if json.Unmarshal(got.Manifest, &m) != nil || len(m.Layers) != 4 || got.Digest != img.Digest.String() {
			t.Errorf("%s: %s", p, got.Manifest)
		}
	}
	if _, err := bases(t, client(nil)).Resolve(context.Background(), to.String(), "linux/riscv64"); err == nil || !strings.Contains(err.Error(), "not for linux/riscv64") {
		t.Errorf("a platform it has not: %v", err)
	}
}

// A private registry's login goes to it (Basic) or to its token service (Bearer), for the base and the
// push; without one the error says what to do; and no error, print or record shows it.
func TestLoginsReachTheRegistry(t *testing.T) {
	for _, kind := range []string{"basic", "bearer"} {
		t.Run(kind, func(t *testing.T) {
			r := newReg(t)
			var asked []string
			tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				asked = append(asked, strings.Join(q.URL.Query()["scope"], " "))
				if u, p, ok := q.BasicAuth(); !ok || u != user || p != password {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				_, _ = io.WriteString(w, `{"token":"`+bearer+`"}`)
			}))
			defer tokens.Close()
			if kind == "basic" {
				r.basic = true
			} else {
				r.tokens = tokens.URL + "/token"
			}
			seed(t, r, "private/os:1", "linux/amd64")
			ref := r.host + "/private/os:1"
			_, err := bases(t, client(nil)).Resolve(context.Background(), ref, "linux/amd64")
			if err == nil || !strings.Contains(err.Error(), "docker login "+r.host) {
				t.Fatalf("without a login: %v", err)
			}
			b := bases(t, client(madeUp))
			img := build(t, b, ref, Settings{}, []Built{layer(t, "app", "", Entry{Text: text("x"), To: "/x"})}, "linux/amd64")
			if _, err := img.Push(context.Background(), b, tag(t, r.host+"/team/app:1"), silent); err != nil {
				t.Fatal(err)
			}
			if kind == "bearer" && !slices.Contains(asked, "repository:team/app:pull,push repository:private/os:pull") {
				t.Errorf("scopes asked for: %q", asked)
			}
			wrong := func(context.Context, string) (Login, bool, error) {
				c, err := creds.FromLogin(creds.Login{Username: user, Secret: "made-up-wrong"})
				return Login{cred: c, user: user}, true, err
			}
			if _, err = bases(t, client(wrong)).Resolve(context.Background(), ref, "linux/amd64"); err == nil || strings.Contains(err.Error(), "made-up") {
				t.Errorf("a wrong login: %v", err)
			}
			// What is kept of the base holds no login.
			_ = filepath.WalkDir(b.Dir, func(p string, d fs.DirEntry, _ error) error {
				if !d.IsDir() {
					if raw, _ := os.ReadFile(p); bytes.Contains(raw, []byte(password)) || bytes.Contains(raw, []byte(bearer)) {
						t.Errorf("%s holds a login", p)
					}
				}
				return nil
			})
		})
	}
}

// A redirect to another host is followed without the login, whose own demand for one is refused.
func TestLoginsStayWithTheirRegistry(t *testing.T) {
	r, storage := newReg(t), newReg(t)
	seed(t, r, "os:1", "linux/amd64")
	seed(t, storage, "os:1", "linux/amd64")
	r.basic, r.blobsAt = true, storage.URL
	b := bases(t, client(madeUp))
	base, err := b.Resolve(context.Background(), r.host+"/os:1", "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	for p, a := range storage.authSeen {
		if a != "" {
			t.Errorf("the storage service was sent a login for %s", p)
		}
	}
	// The storage service asks for one itself, and gets none.
	storage.basic = true
	var m v1.Manifest
	_ = json.Unmarshal(base.Manifest, &m)
	_, err = b.Layer(context.Background(), base, m.Layers[0].Digest)
	if err == nil {
		t.Fatal("the storage service was given the login it asked for")
	}
	if strings.Contains(err.Error(), "signature") || strings.Contains(err.Error(), password) {
		t.Errorf("the error shows the address's query or the login: %v", err)
	}
	for p, a := range storage.authSeen {
		if a != "" {
			t.Errorf("the storage service was sent a login for %s", p)
		}
	}
	// A token service that sends a login on is refused.
	var led string
	away := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { led = q.Header.Get("Authorization") + " asked" }))
	defer away.Close()
	tokens := httptest.NewServer(http.RedirectHandler(away.URL, http.StatusFound))
	defer tokens.Close()
	r.basic, r.tokens = false, tokens.URL
	if _, err := bases(t, client(madeUp)).Resolve(context.Background(), r.host+"/os:1", "linux/amd64"); err == nil || !strings.Contains(err.Error(), "redirects a login") || led != "" {
		t.Errorf("a token service that redirects: %v (%q)", err, led)
	}
}

func TestPlainHTTPIsForThisMachine(t *testing.T) {
	for u, ok := range map[string]bool{"https://ghcr.io/v2/": true, "http://localhost:5000/v2/": true, "http://127.0.0.1/": true, "http://[::1]:5000/": true, "http://ghcr.io/": false, "http://10.0.0.1/": false, "ftp://localhost/": false} {
		q, _ := http.NewRequest(http.MethodGet, u, nil)
		if err := fetchable(q.URL); (err == nil) != ok {
			t.Errorf("%s: %v", u, err)
		}
	}
	c := client(madeUp)
	c.Transport = roundTrip(func(q *http.Request) (*http.Response, error) {
		if q.URL.Scheme != "https" {
			t.Errorf("%s was asked", q.URL)
		}
		return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": {"http://ghcr.example/x"}}, Body: http.NoBody, Request: q}, nil
	})
	if _, err := bases(t, c).Resolve(context.Background(), "ghcr.example/os:1", "linux/amd64"); err == nil || !strings.Contains(err.Error(), "over HTTPS") {
		t.Errorf("a redirect to plain HTTP: %v", err)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(q *http.Request) (*http.Response, error) { return f(q) }

// A base named by a tag follows it; held, it serves an offline run; one named by a digest is asked for
// once.
func TestBasesHeldAndOffline(t *testing.T) {
	r := newReg(t)
	seed(t, r, "os:1", "linux/amd64")
	ctx, b := context.Background(), bases(t, client(nil))
	ref := r.host + "/os:1"
	first, err := b.Resolve(ctx, ref, "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	var m v1.Manifest
	_ = json.Unmarshal(first.Manifest, &m)
	for _, l := range m.Layers {
		rc, err := b.Layer(ctx, first, l.Digest)
		if err != nil {
			t.Fatal(err)
		}
		_ = rc.Close()
	}
	if held, err := List(b.Dir); err != nil || len(held) != 1 || len(held[0].Blobs) != 2 {
		t.Fatalf("held: %+v %v", held, err)
	}
	b.Offline = true
	r.forget()
	if got, err := b.Resolve(ctx, ref, "linux/amd64"); err != nil || got.Digest != first.Digest {
		t.Errorf("offline: %v", err)
	}
	if rc, err := b.Layer(ctx, first, m.Layers[0].Digest); err != nil {
		t.Errorf("offline: %v", err)
	} else {
		_ = rc.Close()
	}
	if len(r.calls) > 0 {
		t.Errorf("offline asked %v", r.calls)
	}
	if _, err := b.Resolve(ctx, r.host+"/other:1", "linux/amd64"); err == nil || !strings.Contains(err.Error(), protocol.OnlineOnce) {
		t.Errorf("one not held: %v", err)
	}
	b.Offline = false
	if _, err := b.Resolve(ctx, r.host+"/os@"+first.Digest, "linux/amd64"); err != nil {
		t.Fatal(err)
	}
	r.forget()
	if _, err := b.Resolve(ctx, r.host+"/os@"+first.Digest, "linux/amd64"); err != nil || len(r.calls) > 0 {
		t.Errorf("a digest was asked for again: %v %v", r.calls, err)
	}
	// The tag moves.
	img, _ := Build([]Base{scratch("linux/amd64")}, []Built{layer(t, "os", "", Entry{Text: text("newer"), To: "/etc/base"})}, Settings{})
	if _, err := img.Push(ctx, &Bases{Client: client(nil)}, tag(t, ref), silent); err != nil {
		t.Fatal(err)
	}
	if got, err := b.Resolve(ctx, ref, "linux/amd64"); err != nil || got.Digest != img.Digest.String() {
		t.Errorf("the moved tag: %v %v", got.Digest, err)
	}
}

// A registry's passing failure is waited out, for a read, an upload and a manifest.
func TestTransientFailuresAreRetried(t *testing.T) {
	r := newReg(t)
	seed(t, r, "os:1", "linux/amd64")
	r.fail = map[string]int{"GET /manifests/": 2, "GET /blobs/": 1, "PATCH /blobs/uploads": 1, "PUT /manifests/": 2}
	b := bases(t, client(nil))
	img := build(t, b, r.host+"/os:1", Settings{}, []Built{layer(t, "app", "", Entry{Text: text("x"), To: "/x"})}, "linux/amd64")
	if _, err := img.Push(context.Background(), b, tag(t, r.host+"/app:1"), silent); err != nil {
		t.Fatal(err)
	}
	r.fail = map[string]int{"PUT /manifests/": 100}
	_, err := img.Push(context.Background(), b, tag(t, r.host+"/app:2"), silent)
	var se *StatusError
	if !errors.As(err, &se) || se.Status != 503 {
		t.Errorf("a registry that stays down: %v", err)
	}
}

func readTar(t *testing.T, r io.Reader) (map[string]*tar.Header, map[string]string) {
	t.Helper()
	heads, bodies := map[string]*tar.Header{}, map[string]string{}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return heads, bodies
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		heads[h.Name], bodies[h.Name] = h, string(b)
	}
}

func layerTar(t *testing.T, dir string) (map[string]*tar.Header, map[string]string) {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, layerFile))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	return readTar(t, z)
}

func put(t *testing.T, dir string, files map[string]string, mode os.FileMode) {
	t.Helper()
	for n, s := range files {
		p := filepath.Join(dir, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), mode); err != nil {
			t.Fatal(err)
		}
	}
}

// The same files give the same layer whatever their times, modes and place; a served file's time
// follows its content.
func TestLayersAreReproducible(t *testing.T) {
	files := map[string]string{"index.html": "<html>", "js/a.js": "a", "bin/tool": "#!/bin/sh\n", "lib/x.so": "\x7fELF..."}
	at := func(mode os.FileMode, when time.Time, edit map[string]string, served bool) (Built, string) {
		dir := filepath.Join(t.TempDir(), "site")
		put(t, dir, files, mode)
		put(t, dir, edit, mode)
		_ = filepath.WalkDir(dir, func(p string, _ fs.DirEntry, _ error) error { return os.Chtimes(p, when, when) })
		return layer(t, "site", "", Entry{Paths: []string{dir}, To: "/srv", Served: served}), dir
	}
	a, _ := at(0o600, time.Now(), nil, false)
	b, _ := at(0o777, time.Unix(1e9, 0), nil, false)
	if a.Digest != b.Digest || a.DiffID != b.DiffID {
		t.Errorf("two builds of the same files: %s and %s", a.Digest, b.Digest)
	}
	// The digest of a fixed tree, the same on every machine and Go release: a change of the format or of
	// Go's compressor fails here, and is a new Version.
	const want = "sha256:4055a0f61a7e72cd4388a6a33711128cf9d2e75537ab55226bcef24de982d755"
	if a.Digest.String() != want {
		t.Errorf("the layer's digest is %s, was %s: bump image.Version with it", a.Digest, want)
	}
	heads, _ := layerTar(t, a.Dir)
	for n, mode := range map[string]int64{"srv/index.html": 0o644, "srv/bin/tool": 0o755, "srv/lib/x.so": 0o755, "srv/js/": 0o755} {
		if h := heads[n]; h == nil || h.Mode != mode || h.Uid != 0 || h.Uname != "" || !h.ModTime.Equal(time.Unix(1, 0)) {
			t.Errorf("%s: %+v", n, h)
		}
	}
	s1, _ := at(0o644, time.Now(), nil, true)
	s2, _ := at(0o644, time.Now(), map[string]string{"js/a.js": "b"}, true)
	h1, _ := layerTar(t, s1.Dir)
	h2, _ := layerTar(t, s2.Dir)
	if h1["srv/js/a.js"].ModTime.Equal(h2["srv/js/a.js"].ModTime) || !h1["srv/index.html"].ModTime.Equal(h2["srv/index.html"].ModTime) {
		t.Error("a served file's time is not its content's")
	}
}

func TestLayerEntries(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, map[string]string{"dist/a.txt": "a", "dist/deep/b.map": "m", "dist/deep/b.js": "b", "conf/app.conf": "c"}, 0o644)
	in := func(p string) string { return filepath.Join(dir, filepath.FromSlash(p)) }
	skipMaps := func(rel string, dir bool) bool { return strings.HasSuffix(rel, ".map") }
	for _, c := range []struct {
		name    string
		entries []Entry
		want    []string // the files, sorted
		says    string
	}{
		{"a directory's files", []Entry{{Paths: []string{in("dist")}, To: "/srv"}}, []string{"srv/a.txt", "srv/deep/b.js", "srv/deep/b.map"}, ""},
		{"part of it, some left out", []Entry{{Paths: []string{in("dist")}, Sub: "deep", Skip: skipMaps, To: "/srv"}}, []string{"srv/b.js"}, ""},
		{"a file renamed", []Entry{{Paths: []string{in("conf/app.conf")}, To: "/etc/x.conf"}}, []string{"etc/x.conf"}, ""},
		{"a file into a directory", []Entry{{Paths: []string{in("conf/app.conf")}, To: "/etc/"}}, []string{"etc/app.conf"}, ""},
		{"a glob's matches", []Entry{{Paths: []string{in("dist/a.txt"), in("dist/deep/b.js")}, Root: in("dist"), To: "/srv"}}, []string{"srv/a.txt", "srv/deep/b.js"}, ""},
		{"a later entry over an earlier", []Entry{{Text: text("1"), To: "/x"}, {Text: text("2"), To: "/x"}}, []string{"x"}, ""},
		{"a missing part", []Entry{{Paths: []string{in("dist")}, Sub: "gone", To: "/srv"}}, nil, "made no gone"},
		{"a file above another's", []Entry{{Text: text("1"), To: "/x"}, {Text: text("2"), To: "/x/y"}}, nil, "/x is a file"},
		{"nothing to serve", []Entry{{Paths: []string{t.TempDir()}, To: "/srv", Served: true}}, nil, "no files to serve"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := t.TempDir()
			_, err := BuildLayer(context.Background(), "l", "", c.entries, out)
			if c.says != "" {
				if err == nil || !strings.Contains(err.Error(), c.says) {
					t.Fatalf("got %v, want %q", err, c.says)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			heads, bodies := layerTar(t, out)
			var got []string
			for n, h := range heads {
				if h.Typeflag == tar.TypeReg {
					got = append(got, n)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, c.want) {
				t.Errorf("files %v, want %v", got, c.want)
			}
			if c.name == "a later entry over an earlier" && bodies["x"] != "2" {
				t.Errorf("x is %q", bodies["x"])
			}
		})
	}
	if runtime.GOOS == "windows" {
		return
	}
	// A link stays one inside what is taken, and is refused where it leads out.
	if err := os.Symlink("a.txt", in("dist/link")); err != nil {
		t.Fatal(err)
	}
	b := layer(t, "l", "", Entry{Paths: []string{in("dist")}, To: "/srv"})
	if heads, _ := layerTar(t, b.Dir); heads["srv/link"] == nil || heads["srv/link"].Linkname != "a.txt" {
		t.Errorf("the link: %+v", heads["srv/link"])
	}
	_ = os.Symlink(in("conf"), in("dist/out"))
	if _, err := BuildLayer(context.Background(), "l", "", []Entry{{Paths: []string{in("dist")}, To: "/srv"}}, t.TempDir()); err == nil || !strings.Contains(err.Error(), "outside what goes in the image") {
		t.Errorf("a link out: %v", err)
	}
}

func TestSettingsOverTheBase(t *testing.T) {
	img, err := Build([]Base{scratch("linux/amd64")}, []Built{layer(t, "app", "", Entry{Text: text("x"), To: "/x"})},
		Settings{Entrypoint: []string{"/x"}, WorkingDir: "/app", Ports: []int{8080}, Env: map[string]string{"LANG": "C.UTF-8", "A": "1"}, Labels: map[string]string{"l": "v"}})
	if err != nil {
		t.Fatal(err)
	}
	var c v1.ConfigFile
	if err := json.Unmarshal(img.platforms[0].config, &c); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.Config.Env, []string{"PATH=/bin", "LANG=C.UTF-8", "A=1"}) || c.Config.Cmd != nil || c.Config.User != "app" || c.Config.WorkingDir != "/app" ||
		len(c.Config.ExposedPorts) != 1 || c.Config.Labels["l"] != "v" || !c.Created.Equal(time.Unix(0, 0)) || len(c.RootFS.DiffIDs) != 1 {
		t.Errorf("the configuration: %s", img.platforms[0].config)
	}
	if img.Root() {
		t.Error("app is not root")
	}
	for u, root := range map[string]bool{"0": true, "root:root": true, "0:1000": true, "1000": false} {
		if img, _ := Build([]Base{scratch("linux/amd64")}, nil, Settings{User: u}); img.Root() != root {
			t.Errorf("user %s: root %v", u, !root)
		}
	}
}

// An archive is an OCI layout, with docker's manifest.json for one platform; the same image writes the
// same bytes; and an engine is handed it.
func TestArchiveAndLoad(t *testing.T) {
	r := newReg(t)
	seed(t, r, "os:1", "linux/amd64", "linux/arm64")
	b := bases(t, client(nil))
	img := build(t, b, r.host+"/os:1", Settings{Entrypoint: []string{"/x"}}, []Built{layer(t, "app", "", Entry{Text: text("x"), To: "/x"})}, "linux/amd64", "linux/arm64")
	ref := tag(t, "acme/shop:1.0")
	file := filepath.Join(t.TempDir(), "deep", "shop.tar")
	if err := img.WriteArchive(context.Background(), b, ref, file); err != nil {
		t.Fatal(err)
	}
	read := func(img *Image) (map[string]string, []byte) {
		t.Helper()
		var buf bytes.Buffer
		if err := img.Archive(context.Background(), b, ref, &buf); err != nil {
			t.Fatal(err)
		}
		_, bodies := readTar(t, bytes.NewReader(buf.Bytes()))
		return bodies, buf.Bytes()
	}
	bodies, raw := read(img)
	if on, _ := os.ReadFile(file); !bytes.Equal(on, raw) {
		t.Error("two archives of one image differ")
	}
	if !strings.Contains(bodies["index.json"], img.Digest.String()) || bodies["blobs/sha256/"+img.Digest.Hex] == "" || bodies["manifest.json"] != "" || bodies["oci-layout"] == "" {
		t.Errorf("a two-platform archive: %v", slices.Sorted(keys(bodies)))
	}
	one, ok := img.For("linux/arm64")
	if !ok {
		t.Fatal("no arm64 image")
	}
	bodies, _ = read(one)
	var m []struct {
		Config   string
		RepoTags []string
		Layers   []string
	}
	if json.Unmarshal([]byte(bodies["manifest.json"]), &m) != nil || len(m) != 1 || !slices.Equal(m[0].RepoTags, []string{"acme/shop:1.0"}) || len(m[0].Layers) != 3 || !strings.Contains(bodies[m[0].Config], "arm64") {
		t.Errorf("manifest.json: %s", bodies["manifest.json"])
	}
	if runtime.GOOS == "windows" {
		return
	}
	dir := t.TempDir()
	engine := filepath.Join(dir, "podman")
	put(t, dir, map[string]string{"podman": "#!/bin/sh\n[ \"$1 $2\" = 'load -i' ] && cp \"$3\" '" + dir + "/loaded' && echo \"$MARK\" > '" + dir + "/mark'\n"}, 0o755)
	if err := one.Load(context.Background(), b, ref, engine, map[string]string{"PATH": os.Getenv("PATH"), "MARK": "job"}, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if mark, _ := os.ReadFile(filepath.Join(dir, "mark")); string(mark) != "job\n" {
		t.Error("the engine did not get the job's environment")
	}
	put(t, dir, map[string]string{"podman": "#!/bin/sh\necho no daemon >&2; exit 3\n"}, 0o755)
	if err := one.Load(context.Background(), b, ref, engine, nil, t.TempDir()); err == nil || !strings.Contains(err.Error(), "podman load") || !strings.Contains(err.Error(), "no daemon") {
		t.Errorf("a failed load: %v", err)
	}
}

func keys(m map[string]string) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// Where a login is found, in order: jk's store, the files Docker and Podman keep, their helpers. A
// login for another host, or for a part of a registry, is not the registry's.
func TestLoginsAreFound(t *testing.T) {
	enc := func(u, p string) string { return base64.StdEncoding.EncodeToString([]byte(u + ":" + p)) }
	docker := func(s string) func(*testing.T, string) {
		return func(t *testing.T, home string) { put(t, home, map[string]string{".docker/config.json": s}, 0o600) }
	}
	helper := func(name, script string) func(*testing.T, string) {
		return func(t *testing.T, home string) {
			put(t, home, map[string]string{"bin/docker-credential-" + name: "#!/bin/sh\nread key\n" + script}, 0o755)
		}
	}
	both := func(fs ...func(*testing.T, string)) func(*testing.T, string) {
		return func(t *testing.T, home string) {
			for _, f := range fs {
				f(t, home)
			}
		}
	}
	for _, c := range []struct {
		name, host string
		setup      func(*testing.T, string)
		env        map[string]string
		user       string // whose login; "" for none
		says       string
		helpers    bool
	}{
		{name: "none", host: "ghcr.io", setup: func(*testing.T, string) {}},
		{name: "docker's file", host: "ghcr.io", setup: docker(`{"auths":{"ghcr.io":{"auth":"` + enc("ann", password) + `"}}}`), user: "ann"},
		{name: "another registry's", host: "ghcr.io", setup: docker(`{"auths":{"ghcr.io.evil.example":{"auth":"` + enc("ann", password) + `"}}}`)},
		{name: "a part of a registry", host: "quay.io", setup: docker(`{"auths":{"quay.io/team":{"auth":"` + enc("ann", password) + `"}}}`)},
		{name: "Docker Hub by its old address", host: "index.docker.io", setup: docker(`{"auths":{"https://index.docker.io/v1/":{"auth":"` + enc("hub", password) + `"}}}`), user: "hub"},
		{name: "podman's file", host: "ghcr.io", setup: func(t *testing.T, home string) {
			put(t, home, map[string]string{".config/containers/auth.json": `{"auths":{"ghcr.io":{"auth":"` + enc("pod", password) + `"}}}`}, 0o600)
		}, user: "pod"},
		{name: "DOCKER_CONFIG over the home's", host: "ghcr.io", setup: both(docker(`{"auths":{"ghcr.io":{"auth":"`+enc("home", password)+`"}}}`), func(t *testing.T, home string) {
			put(t, home, map[string]string{"other/config.json": `{"auths":{"ghcr.io":{"auth":"` + enc("other", password) + `"}}}`}, 0o600)
		}), env: map[string]string{"DOCKER_CONFIG": "$HOME/other"}, user: "other"},
		{name: "a file that is none", host: "ghcr.io", setup: docker(`{"auths": ` + password), says: "is not a settings file"},
		{name: "the registry's helper", host: "ghcr.io", helpers: true, setup: both(docker(`{"credHelpers":{"ghcr.io":"one"},"credsStore":"two"}`),
			helper("one", `[ "$key" = ghcr.io ] && echo '{"Username":"helped","Secret":"`+password+`"}'`)), user: "helped"},
		{name: "the store's helper", host: "index.docker.io", helpers: true, setup: both(docker(`{"credsStore":"two"}`),
			helper("two", `[ "$key" = https://index.docker.io/v1/ ] && echo '{"Username":"kept","Secret":"`+password+`"}'`)), user: "kept"},
		{name: "a helper with none", host: "ghcr.io", helpers: true, setup: both(docker(`{"credsStore":"two"}`), helper("two", "echo credentials not found in native keychain; exit 1"))},
		{name: "a helper that fails", host: "ghcr.io", helpers: true, setup: both(docker(`{"credsStore":"two"}`), helper("two", "echo "+password+"; exit 1")), says: "docker-credential-two could not say"},
		{name: "a helper that is not there", host: "ghcr.io", setup: docker(`{"credsStore":"gone"}`), says: "docker-credential-gone, which keeps the login for ghcr.io, is not on PATH"},
		{name: "a helper named as a path", host: "ghcr.io", setup: docker(`{"credsStore":"../x"}`), says: "has no name of a program"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.helpers && runtime.GOOS == "windows" {
				t.Skip("the helpers here are shell scripts")
			}
			home := t.TempDir()
			c.setup(t, home)
			env := map[string]string{"HOME": home, "USERPROFILE": home, "PATH": filepath.Join(home, "bin")}
			for k, v := range c.env {
				env[k] = filepath.FromSlash(strings.ReplaceAll(v, "$HOME", home))
			}
			held := &secrets.Set{}
			l, ok, err := Logins{Store: creds.Store{Dir: filepath.Join(home, "creds")}, Env: env, Held: held}.For(context.Background(), c.host)
			if c.says != "" {
				if err == nil || !strings.Contains(err.Error(), c.says) || strings.Contains(err.Error(), password) {
					t.Fatalf("got %v, want %q", err, c.says)
				}
				return
			}
			if err != nil || ok != (c.user != "") || l.user != c.user {
				t.Fatalf("login of %q, %v, %v; want %q", l.user, ok, err, c.user)
			}
			if ok && strings.Contains(held.String("x "+password+" "+enc(c.user, password)), password) {
				t.Error("the login found is not among the job's secrets")
			}
		})
	}
}
