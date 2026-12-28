// Package netproxy sends a request through the proxy of whoever asked for it. One daemon serves
// many commands, each with its own HTTPS_PROXY, HTTP_PROXY and NO_PROXY, so what a request goes
// through is read from the environment its context carries (With), and from the process's own only
// for work nobody's environment came with. net/http's ProxyFromEnvironment reads the process's, once.
//
// A proxy's URL may hold a login. No error of this package holds one, nor any part of the value.
package netproxy

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
)

// names are the proxy variables, in both spellings tools read.
var names = []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "no_proxy", "all_proxy"}

func isName(name string) bool {
	return slices.Contains(names, name) || runtime.GOOS == "windows" && slices.Contains(names, strings.ToUpper(name))
}

type envKey struct{}

// With is ctx whose requests go through the proxies env names, and through none where it names
// none. A nil env changes nothing.
func With(ctx context.Context, env map[string]string) context.Context {
	if env == nil {
		return ctx
	}
	return context.WithValue(ctx, envKey{}, Of(env))
}

// Asked is the proxy variables a request under ctx goes by: its asker's (With), else this process's
// own. Never nil.
func Asked(ctx context.Context) map[string]string {
	if env, ok := ctx.Value(envKey{}).(map[string]string); ok {
		return env
	}
	own := map[string]string{}
	for _, n := range names {
		if v, set := os.LookupEnv(n); set {
			own[n] = v
		}
	}
	return own
}

// Of is the proxy variables of env, never nil: what a process that asks the network on the asker's
// behalf is handed.
func Of(env map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range env {
		if isName(k) {
			out[k] = v
		}
	}
	return out
}

// Without is environ ("NAME=value") less the proxy variables: the environment of a process that
// serves many askers, or the base an asker's own is laid over.
func Without(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return isName(k)
	})
}

// Logins are what of env's proxies must appear nowhere: each proxy's URL that holds a password, its
// user information, and the password as written and as read; and the variables that hold one, which
// are credentials whatever their names say.
func Logins(env map[string]string) (out, vars []string) {
	for k, v := range env {
		if !isName(k) || strings.HasSuffix(strings.ToUpper(k), "NO_PROXY") {
			continue
		}
		rest := v
		if _, after, ok := strings.Cut(v, "://"); ok {
			rest = after
		}
		at := strings.LastIndexByte(rest, '@')
		if at < 0 {
			continue
		}
		info := rest[:at]
		_, pass, ok := strings.Cut(info, ":")
		if !ok || pass == "" {
			continue
		}
		vars = append(vars, k)
		out = append(out, v, info, pass)
		if read, err := url.PathUnescape(pass); err == nil && read != pass {
			out = append(out, read)
		}
	}
	return out, vars
}

// Transport is the one transport of the daemon's requests: net/http's default, each request through
// its own asker's proxy. Its connections are kept per proxy, so none is shared across two.
var Transport = sync.OnceValue(func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = For
	return t
})

// Bound is Transport for the requests of a client that outlives any one request and serves one
// asker: they go through the proxies env names, whatever their context carries. A nil env leaves
// it to their context.
func Bound(env map[string]string) http.RoundTripper {
	if env == nil {
		return Transport()
	}
	return bound(Of(env))
}

type bound map[string]string

func (b bound) RoundTrip(r *http.Request) (*http.Response, error) {
	return Transport().RoundTrip(r.WithContext(With(r.Context(), b)))
}

// For is the proxy of r (http.Transport's Proxy), nil for none: HTTPS_PROXY or HTTP_PROXY by r's
// scheme, unless NO_PROXY names its host or it is this machine.
func For(r *http.Request) (*url.URL, error) {
	env := Asked(r.Context())
	get := func(name string) string {
		if v := env[name]; v != "" || runtime.GOOS != "windows" {
			return v
		}
		for k, v := range env {
			if strings.EqualFold(k, name) {
				return v
			}
		}
		return ""
	}
	either := func(upper string) (value, name string) {
		if v := get(upper); v != "" {
			return v, upper
		}
		lower := strings.ToLower(upper)
		return get(lower), lower
	}
	var value, name string
	switch r.URL.Scheme {
	case "https":
		value, name = either("HTTPS_PROXY")
	case "http":
		value, name = either("HTTP_PROXY")
	}
	if value == "" {
		return nil, nil
	}
	if not, _ := either("NO_PROXY"); direct(r.URL, not) {
		return nil, nil
	}
	return parse(name, value)
}

// parse is the proxy value names; one without a scheme is an http proxy.
func parse(name, value string) (*url.URL, error) {
	if !strings.Contains(value, "://") {
		value = "http://" + value
	}
	if u, err := url.Parse(value); err == nil && u.Hostname() != "" {
		switch u.Scheme {
		case "http", "https", "socks5", "socks5h":
			return u, nil
		}
	}
	return nil, fmt.Errorf("%s does not name a proxy: want http://host:port", name)
}

// direct reports whether u is reached without a proxy: this machine, or a host noProxy lists, by
// "*", an address, a network (10.0.0.0/8), a domain with its subdomains (corp.example), or the
// subdomains alone (.corp.example, *.corp.example); an entry may name one port (host:8443).
func direct(u *url.URL, noProxy string) bool {
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	ip, err := netip.ParseAddr(host)
	isIP := err == nil
	if host == "localhost" || isIP && ip.Unmap().IsLoopback() {
		return true
	}
	for _, e := range strings.Split(noProxy, ",") {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" {
			continue
		}
		if e == "*" {
			return true
		}
		if n, err := netip.ParsePrefix(e); err == nil {
			if isIP && n.Contains(ip.Unmap()) {
				return true
			}
			continue
		}
		if h, p, err := net.SplitHostPort(e); err == nil {
			if p != "" && p != port {
				continue
			}
			e = h
		}
		e = strings.Trim(e, "[]")
		if a, err := netip.ParseAddr(e); err == nil {
			if isIP && a.Unmap() == ip.Unmap() {
				return true
			}
			continue
		}
		e = strings.TrimSuffix(strings.TrimPrefix(e, "*"), ".")
		if e == "" {
			continue
		}
		if sub := "." + strings.TrimPrefix(e, "."); strings.HasSuffix(host, sub) || e[0] != '.' && host == e {
			return true
		}
	}
	return false
}
