// Package webreq holds the rules every HTTP client of jkd's that may carry a login keeps: a login
// goes to the origin it was given for (scheme, host and port) and nowhere a redirect leads from
// there, nothing asked for over https is fetched over plain http, a request that sends something is
// never turned into one that reads, and no message holds a URL's user information or query.
package webreq

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Origin is u's scheme://host[:port], lower-cased, the default port dropped.
func Origin(u *url.URL) string {
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		host += ":" + port
	}
	return scheme + "://" + host
}

// WithoutLogin is raw without its user information. net/http sends a URL's as a login; jk sends the
// logins it was given for an origin and no other.
func WithoutLogin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	u.User = nil
	return u.String()
}

// Redact is raw without its user information, query and fragment (each may carry a secret).
func Redact(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "<unparsable URL>"
	}
	return redact(u)
}

func redact(u *url.URL) string {
	c := *u
	c.User, c.RawQuery, c.ForceQuery, c.Fragment, c.RawFragment = nil, "", false, "", ""
	return c.String()
}

// Cause is err as a message may hold it. net/http and net/url wrap a failure in a *url.Error whose
// text is the whole URL of the request that failed, which after a redirect is one the caller never
// saw (a presigned address): what is under it is kept, and the caller names the URL, redacted.
func Cause(err error) error {
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err
	}
	if strings.Contains(ue.Err.Error(), "Location header") {
		return errors.New("redirected to an address that does not parse") // net/http quotes it whole
	}
	return Cause(ue.Err)
}

// ErrPlainRedirect is an https request redirected to plain http: refused, and not worth asking again.
var ErrPlainRedirect = errors.New("redirect from https to plain http refused")

// maxRedirects is Go's own limit.
const maxRedirects = 10

// Redirect is the CheckRedirect of a client that may carry a login: ten hops at most, never from
// https to plain http, the login dropped once a hop leaves the first request's origin (DropLogin),
// and a redirect Go would follow with a GET in place of the PUT or POST that was sent (301, 302,
// 303) not followed: the redirect itself is the answer, for the caller to report.
func Redirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return fmt.Errorf("stopped after %d redirects", maxRedirects)
	}
	first := via[0]
	if strings.EqualFold(first.URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
		return fmt.Errorf("%w: %s redirected to %s", ErrPlainRedirect, redact(first.URL), redact(req.URL))
	}
	if req.Method != first.Method {
		return http.ErrUseLastResponse
	}
	DropLogin(req, via)
	return nil
}

// DropLogin takes the login off a redirected request when it, or a hop before it, left the first
// request's origin. Go keeps it for a subdomain and for another port of the same host, which are
// other servers than the one the login was given for.
func DropLogin(req *http.Request, via []*http.Request) {
	origin := Origin(via[0].URL)
	left := Origin(req.URL) != origin
	for _, hop := range via[1:] {
		left = left || Origin(hop.URL) != origin
	}
	if left {
		req.Header.Del("Authorization")
		req.Header.Del("Cookie")
	}
}
