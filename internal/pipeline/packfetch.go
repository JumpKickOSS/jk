package pipeline

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/phases"
	"jumpkick.build/jk/protocol"
)

// registryFetch answers a pack host's fetch/get: one document a resolution reads from a package
// registry. The credential is jkd's (creds.Store.Lookup: the realm's login bound to the URL's
// origin, else the host's), sent only to that origin (net/http drops Authorization on a redirect
// to another host); proxies are the environment's (http.ProxyFromEnvironment); a 404 or 410 is
// NotFound so the pack can ask its next repository. The body is written to a new file in dir,
// which the pack owns from then on. No credential reaches an error, a log line or the pack.
type registryFetch struct {
	creds  creds.Store
	client *http.Client
	log    *slog.Logger
	// tries is how many times a request is sent when the network or the server (5xx) fails, or a
	// rate limit (429) asks for a pause no longer than maxRetryAfter.
	tries int
	wait  func(attempt int) time.Duration
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
	// asker is the pack's credential lookup, after the store misses (nil: the store alone).
	asker *credsAsker
	// net is jkd's ledger of registry hosts (hostLedger): when each host that rate-limited this
	// jkd may be asked again — one 429 costs one request, and every later request to that host
	// fails at once until then, so a quota is not held open by retries (as jk's HostCooldown) —
	// how many requests go to a host at once, and what each job sent and waited.
	net *hostLedger
	// keep is the CAS a successful GET's body is also stored in (nil: kept nowhere).
	keep *cas.Store
	// answerWithin bounds the wait for a response's headers, and stallWithin the wait for each
	// next byte of its body (noAnswerWithin, both): a registry that accepts a request and then
	// says nothing fails it naming the URL, instead of holding a plan for as long as the
	// connection lives. A large body streams for as long as bytes keep coming.
	answerWithin, stallWithin time.Duration
}

const (
	// maxRetryAfter is the longest Retry-After a 429 is waited out for within one request (jk's
	// Http.MAX_RETRY_AFTER_WAIT); a longer one is a quota window, and the host cools down.
	maxRetryAfter = 30 * time.Second
	// defaultCooldown is how long a host that answered 429 without a Retry-After is left alone
	// (jk's HostCooldown.DEFAULT_COOLDOWN: Maven Central sends none).
	defaultCooldown = 5 * time.Minute
	// noAnswerWithin is how long a registry may say nothing: before a response's headers, or
	// between two reads of its body (jk's Http.REQUEST_TIMEOUT and StalledBodyGuard.NO_BYTES).
	// Silence is not asked again within the request, as in jk's Http: a second try would only
	// wait as long. The failure names the URL, and the pack goes on to its next repository.
	noAnswerWithin = time.Minute
	// putWithin bounds a whole fetch/put (an upload, its answer included).
	putWithin = 5 * time.Minute
)

// newRegistryFetch answers fetch/get and fetch/put over store, accounting in net (a ledger of its
// own when nil: a test's).
func newRegistryFetch(store creds.Store, log *slog.Logger, net *hostLedger) *registryFetch {
	f := &registryFetch{
		creds:  store,
		client: &http.Client{Transport: http.DefaultTransport, CheckRedirect: noPlainRedirect},
		log:    log,
		tries:  3,
		wait:   func(n int) time.Duration { return time.Duration(250<<n) * time.Millisecond },
		now:    time.Now,
		sleep: func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		},
		net:          net,
		answerWithin: noAnswerWithin,
		stallWithin:  noAnswerWithin,
	}
	if f.net == nil {
		f.net = newHostLedger()
		f.net.now = func() time.Time { return f.now() }
	}
	return f
}

// errPlainRedirect is an https request redirected to plain http: refused, and not asked again.
var errPlainRedirect = errors.New("redirect from https to plain http refused")

// noPlainRedirect is fetch/get's redirect rule: Go's limit of ten, and never from https to plain
// http (as the toolchain's default client): a file, checksum or version list the pack asked for
// over https, from Central, its mirror or any registry, is not fetched over plain http behind its
// back. Go itself drops the Authorization header on a redirect to another host.
func noPlainRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if len(via) > 0 && strings.EqualFold(via[0].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
		return fmt.Errorf("%w: %s redirected to %s", errPlainRedirect, via[0].URL.Redacted(), req.URL.Redacted())
	}
	return nil
}

// retryAfter reads a Retry-After header (seconds or an HTTP date) against now; 0 when absent.
func retryAfter(h string, now time.Time) time.Duration {
	h = strings.TrimSpace(h)
	if h == "" {
		return 0
	}
	if n, err := strconv.Atoi(h); err == nil {
		return max(0, time.Duration(n)*time.Second)
	}
	if t, err := http.ParseTime(h); err == nil {
		return max(0, t.Sub(now))
	}
	return 0
}

// fetchError is a failed fetch, said without the credential.
type fetchError struct {
	url    string
	status int
	realm  string
	sent   string // the scheme of the login sent, or ""
	dir    string // the credential store, for the hint
	// refused is why a login stored for the request was not used (its path and reason, never
	// its content), so a 401 names the file to fix rather than saying there is none.
	refused error
	until   time.Time // a rate-limited host is not asked again before
	err     error
}

func (e *fetchError) Error() string {
	where := redact(e.url)
	var what string
	switch {
	case e.err != nil:
		what = fmt.Sprintf("%s: %v", where, e.err)
	default:
		what = fmt.Sprintf("%s: HTTP %d", where, e.status)
	}
	if !e.until.IsZero() {
		what += fmt.Sprintf(" (the host is rate-limiting this machine; jkd asks it again after %s)", e.until.Format(time.TimeOnly))
	}
	if e.status == http.StatusUnauthorized || e.status == http.StatusForbidden {
		switch {
		case e.sent != "":
			what += fmt.Sprintf(" (sent the %s login jkd holds for it)", e.sent)
		case e.refused != nil:
			what += fmt.Sprintf(" (the login stored for it was not used: %v)", e.refused)
		case e.realm != "":
			what += fmt.Sprintf(" (realm %s: no login in %s for it; write one there, see internal/creds)", e.realm, e.dir)
		}
	}
	return what
}

func (e *fetchError) Unwrap() error { return e.err }

// redact drops a URL's user information and query (either may carry a secret).
func redact(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "<unparsable URL>"
	}
	u.User = nil
	u.RawQuery = ""
	return u.String()
}

// login is the login jkd holds for a request to rawURL under realm, by the path a fetch takes
// (the store, then the planning pack's creds/lookup), for worker/logins: the one place jkd hands a
// login on, to a step whose action declared the registry (pack.Executor.loginGranter). Nothing of
// it is logged; a store file that cannot be used is said by its path and reason alone.
func (f *registryFetch) login(ctx context.Context, realm, rawURL string) (protocol.RegistryLogin, bool) {
	cred, ok, cerr := f.creds.Lookup(realm, rawURL)
	if cerr != nil && f.log != nil {
		f.log.Warn("registry credential not used", "realm", realm, "err", cerr)
	}
	if !ok {
		cred, ok = f.asker.ask(ctx, realm, rawURL)
	}
	if !ok {
		return protocol.RegistryLogin{}, false
	}
	l, ok := cred.Login()
	if !ok {
		return protocol.RegistryLogin{}, false
	}
	if l.Username != "" {
		return protocol.RegistryLogin{Scheme: "basic", Username: l.Username, Secret: l.Secret}, true
	}
	return protocol.RegistryLogin{Scheme: "bearer", Secret: l.Secret}, true
}

func (f *registryFetch) fetch(ctx context.Context, dir string, p protocol.FetchParams) (res protocol.FetchResult, err error) {
	if phases.On() {
		t0 := time.Now()
		defer func() {
			phases.Mark("fetch.get", t0, "url", redact(p.URL), "bytes", res.SizeBytes, "notFound", res.NotFound, "err", err != nil, "ctxErr", ctx.Err() != nil)
		}()
	}
	u, err := url.Parse(p.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return protocol.FetchResult{}, fmt.Errorf("fetch/get: %s is not an http(s) URL", redact(p.URL))
	}
	method := http.MethodGet
	switch p.Method {
	case "", http.MethodGet:
	case http.MethodPost:
		method = http.MethodPost
		if fi, err := os.Stat(p.BodyPath); err != nil || !fi.Mode().IsRegular() {
			return protocol.FetchResult{}, fmt.Errorf("fetch/get POST %s: body %q is not a file", redact(p.URL), p.BodyPath)
		}
	default:
		return protocol.FetchResult{}, fmt.Errorf("fetch/get: method %q is not GET or POST", p.Method)
	}
	cred, ok, cerr := f.creds.Lookup(p.Realm, p.URL)
	if cerr != nil && f.log != nil {
		f.log.Warn("registry credential not used", "realm", p.Realm, "err", cerr)
	}
	if !ok {
		cred, ok = f.asker.ask(ctx, p.Realm, p.URL)
	}
	fe := &fetchError{url: p.URL, realm: p.Realm, dir: f.creds.Dir, refused: cerr}
	if ok {
		fe.sent = cred.Scheme()
	}
	for attempt := 0; ; attempt++ {
		if until := f.net.coolUntil(u.Host); !until.IsZero() {
			f.net.refused(u.Host)
			fe.status, fe.err, fe.until = http.StatusTooManyRequests, nil, until
			return protocol.FetchResult{}, fe
		}
		var body io.ReadCloser
		if method == http.MethodPost {
			if body, err = os.Open(p.BodyPath); err != nil {
				return protocol.FetchResult{}, err
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, p.URL, body)
		if err != nil {
			if body != nil {
				body.Close()
			}
			return protocol.FetchResult{}, err
		}
		if p.ContentType != "" && method == http.MethodPost {
			req.Header.Set("Content-Type", p.ContentType)
		}
		if ok {
			req.Header.Set("Authorization", cred.Authorization())
		}
		release, err := f.net.acquire(ctx, u.Host)
		if err != nil {
			if body != nil {
				body.Close()
			}
			return protocol.FetchResult{}, err
		}
		f.net.sent(u.Host)
		res, retry, err := f.once(req, dir)
		release()
		if err == nil {
			return res, nil
		}
		var se *statusError
		wait := f.wait(attempt)
		if errors.As(err, &se) {
			fe.status, fe.err = se.status, nil
			if se.status == http.StatusTooManyRequests {
				// A short pause asked for is waited out; otherwise the host cools down and this
				// request fails now (the pack may ask another source, as jk's mirror failover).
				if se.retryAfter > 0 && se.retryAfter <= maxRetryAfter && attempt+1 < f.tries {
					wait = se.retryAfter
					f.net.rateLimited(u.Host, 0)
				} else {
					d := se.retryAfter
					if d <= 0 {
						d = defaultCooldown
					}
					fe.until = f.net.rateLimited(u.Host, d)
					if f.log != nil {
						f.log.Warn("registry rate-limited this machine", "host", u.Host, "until", fe.until.Format(time.TimeOnly), "url", redact(p.URL))
					}
					return protocol.FetchResult{}, fe
				}
			}
		} else {
			fe.status, fe.err = 0, err
		}
		if !retry || attempt+1 >= f.tries || ctx.Err() != nil {
			return protocol.FetchResult{}, fe
		}
		if err := f.sleep(ctx, wait); err != nil {
			return protocol.FetchResult{}, err
		}
		if se != nil && se.status == http.StatusTooManyRequests {
			f.net.wait(u.Host, wait)
		}
	}
}

type statusError struct {
	status     int
	retryAfter time.Duration // a 429's Retry-After
}

func (e *statusError) Error() string { return fmt.Sprintf("HTTP %d", e.status) }

// silenceError is a registry that said nothing for its bound: before the headers, or mid-body.
type silenceError struct {
	within time.Duration
	body   bool
}

func (e *silenceError) Error() string {
	if e.body {
		return "the body stopped arriving: no bytes for " + e.within.String()
	}
	return "got no answer within " + e.within.String()
}

// stallReader is a response body whose every read that brings bytes moves the silence timer on.
type stallReader struct {
	r     io.Reader
	timer *time.Timer
	d     time.Duration
}

func (s *stallReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if n > 0 {
		s.timer.Reset(s.d)
	}
	return n, err
}

// once sends req and writes a 200's body into a new file in dir; retry says whether a failure
// may pass on a second try. Silence past answerWithin (before the headers) or stallWithin (between
// two reads of the body) ends the request with a *silenceError, which is not tried again.
func (f *registryFetch) once(req *http.Request, dir string) (protocol.FetchResult, bool, error) {
	ctx, cancel := context.WithCancelCause(req.Context())
	defer cancel(nil)
	timer := time.AfterFunc(f.answerWithin, func() { cancel(&silenceError{within: f.answerWithin}) })
	defer func() { timer.Stop() }()
	silent := func(err error) error {
		var se *silenceError
		if errors.As(context.Cause(ctx), &se) {
			return se
		}
		return err
	}
	resp, err := f.client.Do(req.WithContext(ctx))
	if err != nil {
		if err := silent(err); errors.As(err, new(*silenceError)) {
			return protocol.FetchResult{}, false, err
		}
		return protocol.FetchResult{}, !errors.Is(err, errPlainRedirect), err
	}
	defer resp.Body.Close()
	// The headers came: from here the bound is on each next byte of the body.
	timer.Stop()
	timer = time.AfterFunc(f.stallWithin, func() { cancel(&silenceError{within: f.stallWithin, body: true}) })
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return protocol.FetchResult{NotFound: true}, false, nil
	case resp.StatusCode == http.StatusTooManyRequests:
		return protocol.FetchResult{}, true, &statusError{status: resp.StatusCode, retryAfter: retryAfter(resp.Header.Get("Retry-After"), f.now())}
	case resp.StatusCode >= 500:
		return protocol.FetchResult{}, true, &statusError{status: resp.StatusCode}
	case resp.StatusCode != http.StatusOK:
		return protocol.FetchResult{}, false, &statusError{status: resp.StatusCode}
	}
	out, err := os.CreateTemp(dir, "f-*")
	if err != nil {
		return protocol.FetchResult{}, false, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), &stallReader{r: resp.Body, timer: timer, d: f.stallWithin})
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(out.Name())
		if err := silent(err); errors.As(err, new(*silenceError)) {
			return protocol.FetchResult{}, false, err
		}
		return protocol.FetchResult{}, true, err
	}
	if f.keep != nil && req.Method == http.MethodGet {
		// The bytes a resolution read are kept by their digest: a package file the lock then
		// names with that digest (a jar the solve fetched to record its sha256) is materialized
		// from the CAS, not downloaded a second time. Content-addressed, so only identical bytes
		// ever answer for it; a body nothing names is left to the CAS sweep.
		var d cas.Digest
		h.Sum(d[:0])
		if _, err := f.keep.PutFileTrusted(out.Name(), d); err != nil && f.log != nil {
			f.log.Debug("fetched body not kept", "url", redact(req.URL.String()), "err", err)
		}
	}
	return protocol.FetchResult{Path: out.Name(), SizeBytes: n}, false, nil
}

// RegistryFetch is the fetch/get jkd serves its pack hosts (pack.Config.Fetch), over the
// credential store in credsDir: for a test that drives a pack through a pack.Manager of its own.
func RegistryFetch(credsDir string, log *slog.Logger) func(context.Context, string, protocol.FetchParams) (protocol.FetchResult, error) {
	return newRegistryFetch(creds.Store{Dir: credsDir}, log, nil).fetch
}

// put answers a host's or worker's fetch/put: the file at p.Path sent to p.URL with PUT, under
// the same credential as a fetch of that URL (the realm's login bound to its origin, else the
// host's), with the environment's proxies. A network failure, 429 or 5xx is tried again (the body
// is read from the file each time); any other HTTP answer is the result, for the publisher to
// judge (a 409 is its business), except 401 and 403, which are errors naming the login jkd sent
// or the file it would read one from.
func (f *registryFetch) put(ctx context.Context, p protocol.PutParams) (protocol.PutResult, error) {
	u, err := url.Parse(p.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return protocol.PutResult{}, fmt.Errorf("fetch/put: %s is not an http(s) URL", redact(p.URL))
	}
	method := http.MethodPut
	switch p.Method {
	case "", http.MethodPut:
	case http.MethodPost:
		method = http.MethodPost
	default:
		return protocol.PutResult{}, fmt.Errorf("fetch/put %s: method %q (PUT or POST)", redact(p.URL), p.Method)
	}
	fi, err := os.Stat(p.Path)
	if err != nil || !fi.Mode().IsRegular() {
		return protocol.PutResult{}, fmt.Errorf("fetch/put %s: %s is not a file", redact(p.URL), p.Path)
	}
	cred, ok, cerr := f.creds.Lookup(p.Realm, p.URL)
	if cerr != nil && f.log != nil {
		f.log.Warn("registry credential not used", "realm", p.Realm, "err", cerr)
	}
	fe := &fetchError{url: p.URL, realm: p.Realm, dir: f.creds.Dir, refused: cerr}
	if ok {
		fe.sent = cred.Scheme()
	}
	for attempt := 0; ; attempt++ {
		status, answer, err := f.putOnce(ctx, method, p, fi.Size(), func(r *http.Request) {
			switch {
			case ok && p.Auth == "bearer":
				r.Header.Set("Authorization", cred.BearerAuthorization())
			case ok:
				r.Header.Set("Authorization", cred.Authorization())
			}
		})
		retry := err != nil || status == http.StatusTooManyRequests || status >= 500
		if !retry || (method == http.MethodPost && err == nil) {
			if status == http.StatusUnauthorized || status == http.StatusForbidden {
				fe.status, fe.err = status, nil
				return protocol.PutResult{}, fe
			}
			return protocol.PutResult{Status: status, Body: answer}, nil
		}
		fe.status, fe.err = status, err
		if attempt+1 >= f.tries || ctx.Err() != nil || method == http.MethodPost {
			if err == nil {
				return protocol.PutResult{Status: status}, nil // the server's last answer, for the publisher
			}
			return protocol.PutResult{}, fe
		}
		select {
		case <-ctx.Done():
			return protocol.PutResult{}, ctx.Err()
		case <-time.After(f.wait(attempt)):
		}
	}
}

// maxAnswer is how much of a POST's answer comes back to the sender.
const maxAnswer = 64 << 10

// putOnce sends the file once; answer is a POST's body, up to maxAnswer.
func (f *registryFetch) putOnce(ctx context.Context, method string, p protocol.PutParams, size int64, auth func(*http.Request)) (status int, answer string, err error) {
	body, err := os.Open(p.Path)
	if err != nil {
		return 0, "", err
	}
	defer body.Close()
	ctx, cancel := context.WithTimeout(ctx, putWithin)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, p.URL, body)
	if err != nil {
		return 0, "", err
	}
	req.ContentLength = size
	if p.ContentType != "" {
		req.Header.Set("Content-Type", p.ContentType)
	}
	auth(req)
	resp, err := f.client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	if method == http.MethodPost {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
		answer = string(b)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, answer, nil
}

// RegistryPut is the fetch/put jkd serves its packs (pack.Config.Put), over the credential store
// in credsDir: for a test that drives a pack through a pack.Manager of its own.
func RegistryPut(credsDir string, log *slog.Logger) func(context.Context, protocol.PutParams) (protocol.PutResult, error) {
	return newRegistryFetch(creds.Store{Dir: credsDir}, log, nil).put
}
