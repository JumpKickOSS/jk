package pipeline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/creds"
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
	// cooling is when each host that rate-limited this jkd may be asked again (host -> time.Time):
	// one 429 costs one request, and every later request to that host fails at once until then,
	// so a quota is not held open by retries (as jk's HostCooldown).
	cooling sync.Map
}

const (
	// maxRetryAfter is the longest Retry-After a 429 is waited out for within one request (jk's
	// Http.MAX_RETRY_AFTER_WAIT); a longer one is a quota window, and the host cools down.
	maxRetryAfter = 30 * time.Second
	// defaultCooldown is how long a host that answered 429 without a Retry-After is left alone
	// (jk's HostCooldown.DEFAULT_COOLDOWN: Maven Central sends none).
	defaultCooldown = 5 * time.Minute
)

func newRegistryFetch(store creds.Store, log *slog.Logger) *registryFetch {
	return &registryFetch{
		creds:  store,
		client: &http.Client{Timeout: 5 * time.Minute, Transport: http.DefaultTransport},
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
	}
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

// coolUntil is when host may be asked again, or zero.
func (f *registryFetch) coolUntil(host string) time.Time {
	v, ok := f.cooling.Load(host)
	if !ok {
		return time.Time{}
	}
	until := v.(time.Time)
	if !f.now().Before(until) {
		f.cooling.CompareAndDelete(host, v)
		return time.Time{}
	}
	return until
}

// fetchError is a failed fetch, said without the credential.
type fetchError struct {
	url    string
	status int
	realm  string
	sent   string    // the scheme of the login sent, or ""
	dir    string    // the credential store, for the hint
	until  time.Time // a rate-limited host is not asked again before
	err    error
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

func (f *registryFetch) fetch(ctx context.Context, dir string, p protocol.FetchParams) (protocol.FetchResult, error) {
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
	fe := &fetchError{url: p.URL, realm: p.Realm, dir: f.creds.Dir}
	if ok {
		fe.sent = cred.Scheme()
	}
	for attempt := 0; ; attempt++ {
		if until := f.coolUntil(u.Host); !until.IsZero() {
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
		res, retry, err := f.once(req, dir)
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
				if se.retryAfter > 0 && se.retryAfter <= maxRetryAfter {
					wait = se.retryAfter
				} else {
					d := se.retryAfter
					if d <= 0 {
						d = defaultCooldown
					}
					fe.until = f.now().Add(d)
					f.cooling.Store(u.Host, fe.until)
					if f.log != nil {
						f.log.Warn("registry rate-limited this machine", "host", u.Host, "until", fe.until.Format(time.TimeOnly))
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
	}
}

type statusError struct {
	status     int
	retryAfter time.Duration // a 429's Retry-After
}

func (e *statusError) Error() string { return fmt.Sprintf("HTTP %d", e.status) }

// once sends req and writes a 200's body into a new file in dir; retry says whether a failure
// may pass on a second try.
func (f *registryFetch) once(req *http.Request, dir string) (protocol.FetchResult, bool, error) {
	resp, err := f.client.Do(req)
	if err != nil {
		return protocol.FetchResult{}, true, err
	}
	defer resp.Body.Close()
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
	n, err := io.Copy(out, resp.Body)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(out.Name())
		return protocol.FetchResult{}, true, err
	}
	return protocol.FetchResult{Path: out.Name(), SizeBytes: n}, false, nil
}

// RegistryFetch is the fetch/get jkd serves its pack hosts (pack.Config.Fetch), over the
// credential store in credsDir: for a test that drives a pack through a pack.Manager of its own.
func RegistryFetch(credsDir string, log *slog.Logger) func(context.Context, string, protocol.FetchParams) (protocol.FetchResult, error) {
	return newRegistryFetch(creds.Store{Dir: credsDir}, log).fetch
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
	fe := &fetchError{url: p.URL, realm: p.Realm, dir: f.creds.Dir}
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
	return newRegistryFetch(creds.Store{Dir: credsDir}, log).put
}
