package image

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"

	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/internal/webreq"
)

// Client speaks the OCI distribution protocol to registries: over HTTPS, or plain HTTP to this
// machine alone. A login goes to the registry it was found for and to the token service that registry
// names, and nowhere a redirect leads.
type Client struct {
	// Login is the login for a registry's host, or ok false; asked once a host.
	Login func(ctx context.Context, host string) (Login, bool, error)
	// Transport is the HTTP transport; netproxy.Transport (the asker's proxy) when nil.
	Transport http.RoundTripper
	// Wait pauses before a retry; a timer when nil.
	Wait func(ctx context.Context, d time.Duration) error

	mu     sync.Mutex
	logins map[string]*hostLogin
	tokens map[string]string // host and scope -> the Authorization header
}

type hostLogin struct {
	once sync.Once
	l    Login
	ok   bool
	err  error
}

// Login is a registry login: a user and password, a token the registry itself takes, or a refresh
// token for its token service. It prints as nothing.
type Login struct {
	cred    creds.Credential
	user    string
	refresh string
	set     bool
}

func (l Login) String() string   { return "login" }
func (l Login) GoString() string { return "login" }

const (
	tries       = 4
	maxManifest = 8 << 20
	maxPause    = 30 * time.Second
)

// StatusError is a registry's refusal.
type StatusError struct {
	Method, URL string // without the query
	Status      int
	Message     string
}

func (e *StatusError) Error() string {
	s := fmt.Sprintf("%s %s: HTTP %d", e.Method, e.URL, e.Status)
	if e.Message != "" {
		s += ": " + e.Message
	}
	return s
}

func status(err error) int {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Status
	}
	return 0
}

// host is the registry's API host.
func host(r name.Repository) string { return r.RegistryStr() }

// loopback says whether a host[:port] is this machine.
func loopback(hostport string) bool {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return webreq.Loopback(h)
	}
	return webreq.Loopback(hostport)
}

func scheme(hostport string) string {
	if loopback(hostport) {
		return "http"
	}
	return "https"
}

func origin(hostport string) string { return scheme(hostport) + "://" + hostport }

func (c *Client) client(from string) *http.Client {
	return &http.Client{Transport: c.transport(), CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("more than 10 redirects")
		}
		if err := fetchable(req.URL); err != nil {
			return fmt.Errorf("a redirect: %w", err)
		}
		if !strings.EqualFold(req.URL.Host, from) || req.URL.Scheme != scheme(from) {
			req.Header.Del("Authorization")
		}
		req.Header.Del("Referer")
		return nil
	}}
}

// fetchable refuses a URL that is not HTTPS, or plain HTTP to another machine.
func fetchable(u *url.URL) error {
	if u.Scheme == "https" || u.Scheme == "http" && loopback(u.Host) {
		return nil
	}
	return fmt.Errorf("%s://%s is refused: images are moved over HTTPS (plain HTTP only to this machine)", u.Scheme, u.Host)
}

func (c *Client) transport() http.RoundTripper {
	if c.Transport != nil {
		return c.Transport
	}
	return netproxy.Transport()
}

func (c *Client) wait(ctx context.Context, d time.Duration) error {
	if c.Wait != nil {
		return c.Wait(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (c *Client) login(ctx context.Context, h string) (Login, bool, error) {
	if c.Login == nil {
		return Login{}, false, nil
	}
	c.mu.Lock()
	if c.logins == nil {
		c.logins = map[string]*hostLogin{}
	}
	l := c.logins[h]
	if l == nil {
		l = &hostLogin{}
		c.logins[h] = l
	}
	c.mu.Unlock()
	l.once.Do(func() { l.l, l.ok, l.err = c.Login(ctx, h) })
	return l.l, l.ok, l.err
}

// request is one call to a registry.
type request struct {
	method, url string
	header      http.Header
	body        func() (io.ReadCloser, int64, error) // opened anew for each try
	scope       string                               // the token's: repository:<name>:pull
	registry    string                               // the host whose login and tokens it takes
	once        bool                                 // no retry: the caller starts over
}

// do sends r, authorizing as the registry asks, and answers a response of a wanted status. The caller
// closes its body.
func (c *Client) do(ctx context.Context, r request, want ...int) (*http.Response, error) {
	u, err := url.Parse(r.url)
	if err != nil {
		return nil, errors.New("a registry named an address that is no URL")
	}
	if err := fetchable(u); err != nil {
		return nil, err
	}
	key := r.registry + " " + r.scope
	asked := false
	var last error
	for try := 0; try < tries; try++ {
		req, err := http.NewRequestWithContext(ctx, r.method, r.url, nil)
		if err != nil {
			return nil, bare(err)
		}
		for k, v := range r.header {
			req.Header[k] = v
		}
		req.Header.Set("User-Agent", "jk")
		if r.body != nil {
			b, n, err := r.body()
			if err != nil {
				return nil, err
			}
			req.Body, req.ContentLength = b, n
		}
		// The registry's token goes to the registry: an upload's address may be a storage service's.
		if strings.EqualFold(u.Host, r.registry) {
			c.mu.Lock()
			if t := c.tokens[key]; t != "" {
				req.Header.Set("Authorization", t)
			}
			c.mu.Unlock()
		}
		resp, err := c.client(r.registry).Do(req)
		pause := time.Duration(1<<try) * 500 * time.Millisecond
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			last = fmt.Errorf("%s %s: %w", r.method, noQuery(u), bare(err))
		case slices.Contains(want, resp.StatusCode):
			return resp, nil
		case resp.StatusCode == http.StatusUnauthorized && !asked && strings.EqualFold(resp.Request.URL.Host, r.registry):
			// Only the registry itself may ask: a storage service it sent the request on to does not
			// learn a login by asking for one.
			asked = true
			ch := resp.Header.Values("WWW-Authenticate")
			drop(resp)
			if err := c.authorize(ctx, r, key, ch); err != nil {
				return nil, err
			}
			try--
			continue
		default:
			last = refusal(r.method, u, resp)
			if s := resp.StatusCode; s != http.StatusTooManyRequests && s < 500 {
				return nil, last
			}
			if n, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && n > 0 {
				pause = time.Duration(n) * time.Second
			}
		}
		if r.once || pause > maxPause {
			return nil, last
		}
		if try < tries-1 {
			if err := c.wait(ctx, pause); err != nil {
				return nil, err
			}
		}
	}
	return nil, last
}

func drop(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
}

func noQuery(u *url.URL) string {
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String()
}

// bare is a transport's error without the URL net/http puts before it, whose query may sign a request.
func bare(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

func refusal(method string, u *url.URL, resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	if resp.Request != nil && resp.Request.URL != nil {
		u = resp.Request.URL // where the redirects led
	}
	e := &StatusError{Method: method, URL: noQuery(u), Status: resp.StatusCode}
	var said struct {
		Errors []struct{ Code, Message string }
	}
	if json.Unmarshal(b, &said) == nil && len(said.Errors) > 0 {
		e.Message = strings.TrimSpace(said.Errors[0].Code + " " + said.Errors[0].Message)
		if len(e.Message) > 200 {
			e.Message = e.Message[:200]
		}
	}
	return e
}

// authorize answers a registry's challenge: Basic with the login, or Bearer with a token its token
// service gives for the login, or for no one.
func (c *Client) authorize(ctx context.Context, r request, key string, challenges []string) error {
	l, ok, err := c.login(ctx, r.registry)
	if err != nil {
		return fmt.Errorf("the login for %s: %w", r.registry, err)
	}
	set := func(h string) {
		c.mu.Lock()
		if c.tokens == nil {
			c.tokens = map[string]string{}
		}
		c.tokens[key] = h
		c.mu.Unlock()
	}
	for _, ch := range challenges {
		kind, params := parseChallenge(ch)
		switch kind {
		case "basic":
			if !ok || l.refresh != "" {
				return fmt.Errorf("%s asks for a login and jk has none for it (%s)", r.registry, loginRemedy(r.registry))
			}
			set(l.cred.Authorization())
			return nil
		case "bearer":
			if ok && l.user == "" && l.refresh == "" {
				set(l.cred.Authorization()) // a token of the registry's own
				return nil
			}
			tok, err := c.token(ctx, r, params, l, ok)
			if err != nil {
				return err
			}
			set("Bearer " + tok)
			return nil
		}
	}
	return fmt.Errorf("%s asks for an authorization jk does not know", r.registry)
}

func loginRemedy(h string) string { return "docker login " + h + ", or podman login " + h }

// token asks the registry's token service.
func (c *Client) token(ctx context.Context, r request, params map[string]string, l Login, ok bool) (string, error) {
	u, err := url.Parse(params["realm"])
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("%s names no token service", r.registry)
	}
	if err := fetchable(u); err != nil {
		return "", fmt.Errorf("%s's token service: %w", r.registry, err)
	}
	if loopback(u.Host) && !loopback(r.registry) {
		return "", fmt.Errorf("%s names a token service on this machine, which is refused", r.registry)
	}
	scope := r.scope
	if scope == "" {
		scope = params["scope"]
	}
	q := u.Query()
	q.Set("service", params["service"])
	if scope != "" {
		q["scope"] = strings.Fields(scope)
	}
	var req *http.Request
	if ok && l.refresh != "" {
		f := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {l.refresh}, "client_id": {"jk"},
			"service": {params["service"]}, "scope": {scope}}
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(f.Encode()))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	} else {
		u.RawQuery = q.Encode()
		if req, err = http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil); err == nil && ok {
			req.Header.Set("Authorization", l.cred.Authorization())
		}
	}
	if err != nil {
		return "", bare(err)
	}
	req.Header.Set("User-Agent", "jk")
	hc := c.client(u.Host)
	if ok {
		// The answer to a login is a token: neither is taken elsewhere.
		hc.CheckRedirect = func(*http.Request, []*http.Request) error {
			return errors.New("the token service redirects a login, which is refused")
		}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("%s: %w", noQuery(u), bare(err))
	}
	if resp.StatusCode != http.StatusOK {
		se := refusal(req.Method, u, resp)
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			if ok {
				return "", fmt.Errorf("%s refused jk's login for it: %w (%s again)", r.registry, se, loginRemedy(r.registry))
			}
			return "", fmt.Errorf("%s gives nothing without a login, and jk has none for it: %w (%s)", r.registry, se, loginRemedy(r.registry))
		}
		return "", se
	}
	defer resp.Body.Close()
	var t struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&t); err != nil {
		return "", fmt.Errorf("%s answered no token", noQuery(u))
	}
	if t.Token == "" {
		t.Token = t.AccessToken
	}
	if t.Token == "" {
		return "", fmt.Errorf("%s answered no token", noQuery(u))
	}
	return t.Token, nil
}

// parseChallenge reads one WWW-Authenticate value: its scheme in lower case, and its parameters.
func parseChallenge(s string) (string, map[string]string) {
	kind, rest, _ := strings.Cut(strings.TrimSpace(s), " ")
	params := map[string]string{}
	for rest = strings.TrimSpace(rest); rest != ""; {
		k, after, ok := strings.Cut(rest, "=")
		if !ok {
			break
		}
		k = strings.ToLower(strings.Trim(k, " ,"))
		var v string
		if strings.HasPrefix(after, `"`) {
			var b strings.Builder
			i := 1
			for ; i < len(after) && after[i] != '"'; i++ {
				if after[i] == '\\' && i+1 < len(after) {
					i++
				}
				b.WriteByte(after[i])
			}
			v, rest = b.String(), after[min(i+1, len(after)):]
		} else {
			v, rest, _ = strings.Cut(after, ",")
		}
		params[k] = v
		rest = strings.TrimLeft(rest, " ,")
	}
	return strings.ToLower(kind), params
}

// ---- what images need of a registry ----

func pull(r name.Repository) string { return "repository:" + r.RepositoryStr() + ":pull" }

func push(r name.Repository) string { return "repository:" + r.RepositoryStr() + ":pull,push" }

func api(r name.Repository, rest string) string {
	return origin(host(r)) + "/v2/" + r.RepositoryStr() + "/" + rest
}

var manifestTypes = []string{string(types.OCIImageIndex), string(types.DockerManifestList), string(types.OCIManifestSchema1), string(types.DockerManifestSchema2)}

// Digest asks which digest ref is now, without fetching it.
func (c *Client) Digest(ctx context.Context, ref name.Reference) (v1.Hash, error) {
	resp, err := c.do(ctx, request{method: http.MethodHead, url: api(ref.Context(), "manifests/"+ref.Identifier()),
		header: http.Header{"Accept": {strings.Join(manifestTypes, ", ")}}, scope: pull(ref.Context()), registry: host(ref.Context())}, http.StatusOK)
	if err != nil {
		return v1.Hash{}, err
	}
	drop(resp)
	h, err := v1.NewHash(resp.Header.Get("Docker-Content-Digest"))
	if err != nil {
		_, h, err = c.Manifest(ctx, ref) // a registry that does not say it
	}
	return h, err
}

// Manifest fetches the manifest or index ref names, checked against a digest it is named by.
func (c *Client) Manifest(ctx context.Context, ref name.Reference) ([]byte, v1.Hash, error) {
	resp, err := c.do(ctx, request{method: http.MethodGet, url: api(ref.Context(), "manifests/"+ref.Identifier()),
		header: http.Header{"Accept": {strings.Join(manifestTypes, ", ")}}, scope: pull(ref.Context()), registry: host(ref.Context())}, http.StatusOK)
	if err != nil {
		return nil, v1.Hash{}, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxManifest+1))
	if err != nil {
		return nil, v1.Hash{}, fmt.Errorf("%s: %w", ref, bare(err))
	}
	if len(b) > maxManifest {
		return nil, v1.Hash{}, fmt.Errorf("%s: its manifest is over %d MiB", ref, maxManifest>>20)
	}
	h := sum(b)
	if d, ok := ref.(name.Digest); ok && d.DigestStr() != h.String() {
		return nil, v1.Hash{}, fmt.Errorf("%s: the registry answered other content, %s", ref, h)
	}
	return b, h, nil
}

// Blob opens a blob of repo. Its content is not checked here.
func (c *Client) Blob(ctx context.Context, repo name.Repository, h v1.Hash) (io.ReadCloser, error) {
	resp, err := c.do(ctx, request{method: http.MethodGet, url: api(repo, "blobs/"+h.String()), scope: pull(repo), registry: host(repo)}, http.StatusOK)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// has reports whether repo holds the blob.
func (c *Client) has(ctx context.Context, repo name.Repository, h v1.Hash) (bool, error) {
	resp, err := c.do(ctx, request{method: http.MethodHead, url: api(repo, "blobs/"+h.String()), scope: push(repo), registry: host(repo)}, http.StatusOK)
	if err != nil {
		if status(err) == http.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	drop(resp)
	return true, nil
}

// start opens an upload to repo, or mounts the blob from another repository of the registry; mounted
// says it needs no upload.
func (c *Client) start(ctx context.Context, repo name.Repository, h v1.Hash, from *name.Repository) (location string, mounted bool, err error) {
	q, scope := "", push(repo)
	if from != nil {
		q = "?" + url.Values{"mount": {h.String()}, "from": {from.RepositoryStr()}}.Encode()
		scope += " " + pull(*from)
	}
	resp, err := c.do(ctx, request{method: http.MethodPost, url: api(repo, "blobs/uploads/") + q, scope: scope, registry: host(repo),
		body: func() (io.ReadCloser, int64, error) { return http.NoBody, 0, nil }}, http.StatusAccepted, http.StatusCreated)
	if err != nil {
		return "", false, err
	}
	drop(resp)
	if resp.StatusCode == http.StatusCreated {
		return "", true, nil
	}
	loc, err := next(resp)
	return loc, false, err
}

// next is the address a response's Location names for the rest of an upload.
func next(resp *http.Response) (string, error) {
	loc, err := resp.Location()
	if err != nil {
		return "", errors.New("the registry named no address to upload to")
	}
	return loc.String(), nil
}

// upload sends one blob to repo, from a mount where the registry can. It reports whether bytes were
// sent.
func (c *Client) upload(ctx context.Context, repo name.Repository, h v1.Hash, size int64, open func() (io.ReadCloser, error), from *name.Repository) (bool, error) {
	var last error
	for try := 0; try < tries; try++ {
		if try > 0 {
			if err := c.wait(ctx, time.Duration(1<<try)*500*time.Millisecond); err != nil {
				return false, err
			}
			from = nil
		}
		sent, err := c.uploadOnce(ctx, repo, h, size, open, from)
		if err == nil || ctx.Err() != nil {
			return sent, err
		}
		if s := status(err); s != 0 && s < 500 && s != http.StatusTooManyRequests && s != http.StatusNotFound && s != http.StatusRequestedRangeNotSatisfiable {
			return false, err
		}
		last = err
	}
	return false, last
}

func (c *Client) uploadOnce(ctx context.Context, repo name.Repository, h v1.Hash, size int64, open func() (io.ReadCloser, error), from *name.Repository) (bool, error) {
	loc, mounted, err := c.start(ctx, repo, h, from)
	if err != nil || mounted {
		return false, err
	}
	scope := push(repo)
	if from != nil {
		scope += " " + pull(*from)
	}
	resp, err := c.do(ctx, request{method: http.MethodPatch, url: loc, scope: scope, registry: host(repo), once: true,
		header: http.Header{"Content-Type": {"application/octet-stream"}},
		body:   func() (io.ReadCloser, int64, error) { b, err := open(); return b, size, err }},
		http.StatusAccepted, http.StatusNoContent, http.StatusCreated)
	if err != nil {
		return false, err
	}
	drop(resp)
	if loc, err = next(resp); err != nil {
		return false, err
	}
	u, err := url.Parse(loc)
	if err != nil {
		return false, errors.New("the registry named an address that is no URL")
	}
	q := u.Query()
	q.Set("digest", h.String())
	u.RawQuery = q.Encode()
	resp, err = c.do(ctx, request{method: http.MethodPut, url: u.String(), scope: scope, registry: host(repo), once: true,
		body: func() (io.ReadCloser, int64, error) { return http.NoBody, 0, nil }}, http.StatusCreated, http.StatusNoContent)
	if err != nil {
		return false, err
	}
	drop(resp)
	return true, nil
}

// putManifest stores a manifest or index under a tag or digest, and answers what the registry said.
func (c *Client) putManifest(ctx context.Context, repo name.Repository, id string, mt types.MediaType, b []byte) (http.Header, error) {
	resp, err := c.do(ctx, request{method: http.MethodPut, url: api(repo, "manifests/"+id), scope: push(repo), registry: host(repo),
		header: http.Header{"Content-Type": {string(mt)}}, body: bytesBody(b)}, http.StatusCreated, http.StatusOK, http.StatusAccepted)
	if err != nil {
		return nil, err
	}
	drop(resp)
	return resp.Header, nil
}
