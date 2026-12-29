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
	"regexp"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/phases"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/webreq"
	"jumpkick.build/jk/protocol"
)

// registryFetch answers a pack host's fetch/get: one document a resolution reads from a package
// registry. The credential is jkd's (creds.Store.Lookup: the realm's login bound to the URL's
// origin, else the host's, else the pack's own lookup), sent only to that origin (webreq.Redirect); the proxy is the asker's (netproxy); a 404 or 410 is
// NotFound so the pack can ask its next repository. The body is written to a new file in dir,
// which the pack owns from then on. A login in the URL itself is not sent. No credential reaches an error, a log line or the pack.
type registryFetch struct {
	logins logins
	client *http.Client
	log    *slog.Logger
	// tries is how many times a request is sent when the network or the server (5xx) fails, or a
	// rate limit (429) asks for a pause no longer than maxRetryAfter.
	tries int
	wait  func(attempt int) time.Duration
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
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
	// putWithin bounds a whole fetch/put (an upload, its answer included), with a second more for
	// each putPace bytes of the file.
	putWithin = 5 * time.Minute
	putPace   = 1 << 20
)

// newRegistryFetch answers fetch/get and fetch/put over store, accounting in net (a ledger of its
// own when nil: a test's).
func newRegistryFetch(store creds.Store, log *slog.Logger, net *hostLedger) *registryFetch {
	f := &registryFetch{
		logins: logins{store: store, log: log},
		client: &http.Client{Transport: netproxy.Transport(), CheckRedirect: webreq.Redirect},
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
	// refused is why a login stored for the request was not used (its path and reason, never
	// its content), so a 401 names the file to fix rather than saying there is none.
	refused error
	// elsewhere is the origins the realm's stored login is for, when none of them is this URL's.
	elsewhere string
	// unsent is the login the pack found and did not send, and why, in its words.
	unsent string
	// signed: the pack signed the request itself, so there is no login to speak of.
	signed bool
	code   string    // the store's own word for refusing it
	until  time.Time // a rate-limited host is not asked again before
	err    error
}

func (e *fetchError) Error() string {
	where := webreq.Redact(e.url)
	var what string
	switch {
	case e.err != nil:
		what = fmt.Sprintf("%s: %v", where, e.err)
	default:
		what = strings.TrimSpace(fmt.Sprintf("%s: HTTP %d %s", where, e.status, e.code))
	}
	if !e.until.IsZero() {
		what += fmt.Sprintf(" (the host is rate-limiting this machine; jkd asks it again after %s)", e.until.Format(time.TimeOnly))
	}
	if said := e.LoginSaid(); said != "" {
		what += " (" + said + ")"
	}
	return what
}

// LoginSaid is, of a registry's 401 or 403, which login was sent or why none was: never the login.
func (e *fetchError) LoginSaid() string {
	switch {
	case !denied(e.status):
		return ""
	case e.signed:
		return "the signature the pack sent with it was refused"
	case e.sent != "":
		return fmt.Sprintf("sent the %s login jkd holds for it", e.sent)
	case e.refused != nil:
		return fmt.Sprintf("the login stored for it was not used: %v", e.refused)
	case e.elsewhere != "":
		return fmt.Sprintf("the login stored for %s is for %s and was not sent; if the repository moved, log in again", e.realm, e.elsewhere)
	case e.unsent != "":
		return fmt.Sprintf("realm %s: %s", e.realm, e.unsent)
	case e.realm != "":
		return fmt.Sprintf("realm %s: %s", e.realm, noLogin(e.realm, e.url))
	}
	return ""
}

// noLogin says that jkd holds no login for realm, whose registry refused rawURL, and how to store
// one for the URL's origin.
func noLogin(realm, rawURL string) string {
	origin := "<url>"
	if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
		origin = u.Scheme + "://" + u.Host
	}
	return fmt.Sprintf("jk holds no login for it; store one with `jk repo login %s --url %s` (the token on stdin, or --username and the password)", realm, origin)
}

func (e *fetchError) Unwrap() error { return e.err }

// HTTPStatus is the registry's answer, 0 when it gave none.
func (e *fetchError) HTTPStatus() int { return e.status }

// StoreCode is what the store called its refusal of a signed request, or "".
func (e *fetchError) StoreCode() string { return e.code }

// login is the login jkd holds for a request to rawURL under realm, by the path a fetch takes
// (the store, then the planning pack's creds/lookup): the one place jkd hands a login on, to a step
// whose action declared the registry (pack.Executor.loginGranter) or a pack host's own client
// (creds/login). Nothing of it is logged; a store file that cannot be used is the error, by its path
// and reason alone.
func (f *registryFetch) login(ctx context.Context, realm, rawURL string) (protocol.RegistryLogin, bool, error) {
	cred, ok, err := f.logins.find(ctx, realm, rawURL)
	if !ok {
		return protocol.RegistryLogin{}, false, err
	}
	l, ok := cred.Login()
	if !ok {
		return protocol.RegistryLogin{}, false, nil
	}
	if l.Username != "" {
		return protocol.RegistryLogin{Scheme: "basic", Username: l.Username, Secret: l.Secret}, true, nil
	}
	return protocol.RegistryLogin{Scheme: "bearer", Secret: l.Secret}, true, nil
}

// forgeToken is the token jkd holds for the git forge named forge at host, found as jk auth finds
// it, in the environment of the job on ctx (creds/forge).
func (f *registryFetch) forgeToken(ctx context.Context, forge, host string) (string, bool, error) {
	kind, err := creds.ForgeByID(forge)
	if err != nil {
		return "", false, err
	}
	if host, err = creds.ForgeHost(kind, host); err != nil {
		return "", false, err
	}
	var env []string
	for k, v := range pack.JobEnvOf(ctx) {
		env = append(env, k+"="+v)
	}
	t, ok, err := creds.ForgeStore{Dir: creds.ForgeDir(f.logins.store.Dir), Env: env}.Resolve(kind, host)
	return t.Token(), ok, err
}

func (f *registryFetch) fetch(ctx context.Context, dir string, p protocol.FetchParams) (res protocol.FetchResult, err error) {
	if phases.On() {
		t0 := time.Now()
		defer func() {
			phases.Mark("fetch.get", t0, "url", webreq.Redact(p.URL), "bytes", res.SizeBytes, "notFound", res.NotFound, "err", err != nil, "ctxErr", ctx.Err() != nil)
		}()
	}
	p.URL = secrets.WithoutUser(p.URL) // net/http would send a login in it; jk sends the ones it was given
	u, err := url.Parse(p.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return protocol.FetchResult{}, fmt.Errorf("fetch/get: %s is not an http(s) URL", webreq.Redact(p.URL))
	}
	method := http.MethodGet
	switch p.Method {
	case "", http.MethodGet:
	case http.MethodPost:
		method = http.MethodPost
		if fi, err := os.Stat(p.BodyPath); err != nil || !fi.Mode().IsRegular() {
			return protocol.FetchResult{}, fmt.Errorf("fetch/get POST %s: body %q is not a file", webreq.Redact(p.URL), p.BodyPath)
		}
	default:
		return protocol.FetchResult{}, fmt.Errorf("fetch/get: method %q is not GET or POST", p.Method)
	}
	for h := range p.Signed {
		if name := http.CanonicalHeaderKey(h); method != http.MethodGet || name != "Authorization" && !strings.HasPrefix(name, "X-") {
			return protocol.FetchResult{}, fmt.Errorf("fetch/get %s: %s is not a header a pack may sign a GET with", webreq.Redact(p.URL), name)
		}
	}
	signed := len(p.Signed) > 0
	var cred creds.Credential
	var ok bool
	var cerr error
	if !signed {
		cred, ok, cerr = f.logins.find(ctx, p.Realm, p.URL)
	}
	fe := &fetchError{url: p.URL, realm: p.Realm, refused: cerr, signed: signed}
	if signed {
		// The signature is the pack's: no login is missing or misplaced.
	} else if ok {
		fe.sent = cred.Scheme()
	} else {
		fe.elsewhere = f.logins.store.Elsewhere(p.Realm, p.URL)
		fe.unsent = f.logins.asker.unsent(ctx, p.Realm, p.URL)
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
		if p.IfNoneMatch != "" && method == http.MethodGet {
			req.Header.Set("If-None-Match", p.IfNoneMatch)
		}
		if ok {
			req.Header.Set("Authorization", cred.Authorization())
		}
		for h, v := range p.Signed {
			req.Header.Set(h, v)
		}
		release, err := f.net.acquire(ctx, u.Host)
		if err != nil {
			if body != nil {
				body.Close()
			}
			return protocol.FetchResult{}, err
		}
		f.net.sent(u.Host)
		res, retry, err := f.once(req, dir, signed)
		release()
		if err == nil {
			return res, nil
		}
		var se *statusError
		wait := f.wait(attempt)
		if errors.As(err, &se) {
			fe.status, fe.code, fe.err = se.status, se.code, nil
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
						f.log.Warn("registry rate-limited this machine", "host", u.Host, "until", fe.until.Format(time.TimeOnly), "url", webreq.Redact(p.URL))
					}
					return protocol.FetchResult{}, fe
				}
			}
		} else {
			fe.status, fe.code, fe.err = 0, "", err
		}
		if ok && denied(fe.status) {
			if fresh, renewed := f.logins.asker.again(ctx, p.Realm, p.URL, cred); renewed {
				cred = fresh
				continue
			}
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

// denied says a registry wants a login, or refuses the one it was sent.
func denied(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden
}

type statusError struct {
	status     int
	retryAfter time.Duration // a 429's Retry-After
	code       string        // a store's own word for refusing a signed request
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
func (f *registryFetch) once(req *http.Request, dir string, signed bool) (protocol.FetchResult, bool, error) {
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
	client := f.client
	if signed {
		client = stayingPut(client)
	}
	resp, err := client.Do(req.WithContext(ctx))
	if err != nil {
		if err := silent(err); errors.As(err, new(*silenceError)) {
			return protocol.FetchResult{}, false, err
		}
		return protocol.FetchResult{}, !errors.Is(err, webreq.ErrPlainRedirect), webreq.Cause(err)
	}
	defer resp.Body.Close()
	// The headers came: from here the bound is on each next byte of the body.
	timer.Stop()
	timer = time.AfterFunc(f.stallWithin, func() { cancel(&silenceError{within: f.stallWithin, body: true}) })
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return protocol.FetchResult{NotFound: true}, false, nil
	case resp.StatusCode == http.StatusNotModified && req.Header.Get("If-None-Match") != "":
		return protocol.FetchResult{NotModified: true, ETag: resp.Header.Get("ETag")}, false, nil
	case resp.StatusCode == http.StatusTooManyRequests:
		return protocol.FetchResult{}, true, &statusError{status: resp.StatusCode, retryAfter: retryAfter(resp.Header.Get("Retry-After"), f.now())}
	case resp.StatusCode != http.StatusOK:
		se := &statusError{status: resp.StatusCode}
		if signed {
			se.code = storeCode(resp.Body)
		}
		return protocol.FetchResult{}, resp.StatusCode >= 500, se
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
			f.log.Debug("fetched body not kept", "url", webreq.Redact(req.URL.String()), "err", err)
		}
	}
	res := protocol.FetchResult{Path: out.Name(), SizeBytes: n, ETag: resp.Header.Get("ETag")}
	if signed {
		res.Headers = map[string]string{}
		for h := range resp.Header {
			if strings.HasPrefix(h, "X-") {
				res.Headers[h] = resp.Header.Get(h)
			}
		}
	}
	return res, false, nil
}

// stayingPut is c following no redirect: a signature is for the one address, and a session token
// beside it is a secret of its own.
func stayingPut(c *http.Client) *http.Client {
	stays := *c
	stays.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &stays
}

var errorCode = regexp.MustCompile(`<Code>([A-Za-z0-9._-]{1,64})</Code>`)

// storeCode is the code a store's XML error names, or "". The rest of the document stays here: one
// that refuses a signature repeats the request it was over, session token and all.
func storeCode(body io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(body, maxAnswer))
	if m := errorCode.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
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
// or the file it would read one from, and a redirect net/http would follow with a GET (a sign-in
// page's 302): nothing was stored, and the error names where it led. One the pack signed itself is
// sent once and with no login, and every answer to it is the result.
func (f *registryFetch) put(ctx context.Context, p protocol.PutParams) (protocol.PutResult, error) {
	p.URL = secrets.WithoutUser(p.URL) // net/http would send a login in it; jk sends the ones it was given
	u, err := url.Parse(p.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return protocol.PutResult{}, fmt.Errorf("fetch/put: %s is not an http(s) URL", webreq.Redact(p.URL))
	}
	method := http.MethodPut
	switch p.Method {
	case "", http.MethodPut:
	case http.MethodPost:
		method = http.MethodPost
	default:
		return protocol.PutResult{}, fmt.Errorf("fetch/put %s: method %q (PUT or POST)", webreq.Redact(p.URL), p.Method)
	}
	fi, err := os.Stat(p.Path)
	if err != nil || !fi.Mode().IsRegular() {
		return protocol.PutResult{}, fmt.Errorf("fetch/put %s: %s is not a file", webreq.Redact(p.URL), p.Path)
	}
	for h := range p.Signed {
		switch name := http.CanonicalHeaderKey(h); {
		case method == http.MethodPut && (name == "Authorization" || name == "If-Match" || name == "If-None-Match" || strings.HasPrefix(name, "X-")):
		default:
			return protocol.PutResult{}, fmt.Errorf("fetch/put %s: %s is not a header a pack may sign a PUT with", webreq.Redact(p.URL), name)
		}
	}
	if len(p.Signed) > 0 {
		status, code, err := f.putOnce(ctx, method, p, fi.Size(), func(r *http.Request) {
			for h, v := range p.Signed {
				r.Header.Set(h, v)
			}
		})
		if err != nil {
			return protocol.PutResult{}, &fetchError{url: p.URL, signed: true, err: err}
		}
		return protocol.PutResult{Status: status, Code: code}, nil
	}
	cred, ok, cerr := f.logins.find(ctx, p.Realm, p.URL)
	fe := &fetchError{url: p.URL, realm: p.Realm, refused: cerr}
	if ok {
		fe.sent = cred.Scheme()
	} else {
		fe.elsewhere = f.logins.store.Elsewhere(p.Realm, p.URL)
		fe.unsent = f.logins.asker.unsent(ctx, p.Realm, p.URL)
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
		var moved *movedError
		if errors.As(err, &moved) || errors.Is(err, webreq.ErrPlainRedirect) {
			fe.status, fe.err = 0, err
			return protocol.PutResult{}, fe
		}
		retry := err != nil || status == http.StatusTooManyRequests || status >= 500
		if !retry || (method == http.MethodPost && err == nil) {
			if denied(status) {
				if fresh, renewed := f.logins.asker.again(ctx, p.Realm, p.URL, cred); ok && renewed {
					cred = fresh
					continue
				}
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

// movedError is an upload answered with a redirect that is not followed.
type movedError struct {
	status int
	to     string // redacted
}

func (e *movedError) Error() string {
	where := e.to
	if where == "" {
		where = "an address it did not name"
	}
	return fmt.Sprintf("the server answered HTTP %d, a redirect to %s, and stored nothing: a sign-in page or a moved repository; check the login, or use the repository's own URL", e.status, where)
}

// maxAnswer is how much of a POST's answer comes back to the sender, and of a store's error is read.
const maxAnswer = 64 << 10

// putOnce sends the file once; answer is a POST's body, up to maxAnswer, or the code (storeCode) of a
// refused request the pack signed.
func (f *registryFetch) putOnce(ctx context.Context, method string, p protocol.PutParams, size int64, auth func(*http.Request)) (status int, answer string, err error) {
	body, err := os.Open(p.Path)
	if err != nil {
		return 0, "", err
	}
	defer body.Close()
	ctx, cancel := context.WithTimeout(ctx, putWithin+time.Duration(size/putPace)*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, p.URL, body)
	if err != nil {
		return 0, "", err
	}
	req.ContentLength = size
	if len(p.Signed) == 0 {
		// A 307 or 308 sends it again. Never a signed one: it goes once, and net/http, told to stay,
		// would leave open the file it had opened to follow.
		req.GetBody = func() (io.ReadCloser, error) { return os.Open(p.Path) }
	}
	if p.ContentType != "" {
		req.Header.Set("Content-Type", p.ContentType)
	}
	auth(req)
	client := f.client
	if len(p.Signed) > 0 {
		client = stayingPut(client)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", webreq.Cause(err)
	}
	defer resp.Body.Close()
	if len(p.Signed) > 0 {
		return resp.StatusCode, storeCode(resp.Body), nil
	}
	if resp.StatusCode/100 == 3 {
		to := ""
		if u, err := resp.Location(); err == nil {
			to = webreq.Redact(u.String())
		}
		return resp.StatusCode, "", &movedError{status: resp.StatusCode, to: to}
	}
	if method == http.MethodPost {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
		answer = string(b)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, answer, nil
}
