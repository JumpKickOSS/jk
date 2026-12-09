package devloop

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// probeEvery is how often a URL probe asks, and how often a port held before the start is looked
// at again (Config.every).
const probeEvery = 250 * time.Millisecond

// answers reports whether rawURL answers 2xx or 3xx now. A localhost URL is tried on 127.0.0.1 and
// on [::1]: Node binds only ::1 on many hosts, a JVM often only 127.0.0.1.
func answers(ctx context.Context, rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	hosts := []string{u.Host}
	if strings.EqualFold(u.Hostname(), "localhost") {
		port := u.Port()
		if port == "" {
			port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
		}
		hosts = []string{net.JoinHostPort("127.0.0.1", port), net.JoinHostPort("::1", port)}
	}
	for _, h := range hosts {
		v := *u
		v.Host = h
		if get(ctx, v.String(), u.Host) {
			return true
		}
	}
	return false
}

var probeClient = &http.Client{
	Timeout: 2 * time.Second,
	// A redirect is an answer: 3xx counts as up, never followed (it may point anywhere).
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Transport: &http.Transport{
		Proxy:             nil, // a probe of this machine never goes through a proxy
		DisableKeepAlives: true,
	},
}

func get(ctx context.Context, rawURL, host string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return false
	}
	req.Host = host
	resp, err := probeClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 400
}
