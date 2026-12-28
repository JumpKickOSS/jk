package netproxy

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func request(t *testing.T, ctx context.Context, url string) *http.Request {
	t.Helper()
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestFor(t *testing.T) {
	for name, c := range map[string]struct {
		env  map[string]string
		url  string
		want string
	}{
		"none":                      {map[string]string{}, "https://repo.example.com/a", ""},
		"https":                     {map[string]string{"HTTPS_PROXY": "http://p:3128"}, "https://repo.example.com/a", "http://p:3128"},
		"https, lower case":         {map[string]string{"https_proxy": "http://p:3128"}, "https://repo.example.com/a", "http://p:3128"},
		"another scheme's":          {map[string]string{"HTTP_PROXY": "http://p:3128"}, "https://repo.example.com/a", ""},
		"http":                      {map[string]string{"HTTP_PROXY": "p:3128"}, "http://repo.example.com/a", "http://p:3128"},
		"a login":                   {map[string]string{"HTTPS_PROXY": "http://ann:s3cret@p:3128"}, "https://repo.example.com/a", "http://ann:s3cret@p:3128"},
		"loopback":                  {map[string]string{"HTTP_PROXY": "http://p:3128"}, "http://127.0.0.1:80/a", ""},
		"localhost":                 {map[string]string{"HTTP_PROXY": "http://p:3128"}, "http://localhost:80/a", ""},
		"every host excluded":       {map[string]string{"HTTPS_PROXY": "http://p:3128", "NO_PROXY": "*"}, "https://repo.example.com/a", ""},
		"the host excluded":         {map[string]string{"HTTPS_PROXY": "http://p:3128", "NO_PROXY": "a.b, repo.example.com"}, "https://repo.example.com/a", ""},
		"its domain excluded":       {map[string]string{"HTTPS_PROXY": "http://p:3128", "no_proxy": "example.com"}, "https://repo.example.com/a", ""},
		"subdomains, and it is one": {map[string]string{"HTTPS_PROXY": "http://p:3128", "NO_PROXY": ".example.com"}, "https://repo.example.com/a", ""},
		"subdomains, not itself":    {map[string]string{"HTTPS_PROXY": "http://p:3128", "NO_PROXY": "*.example.com"}, "https://example.com/a", "http://p:3128"},
		"a longer name":             {map[string]string{"HTTPS_PROXY": "http://p:3128", "NO_PROXY": "ample.com"}, "https://example.com/a", "http://p:3128"},
		"its port excluded":         {map[string]string{"HTTPS_PROXY": "http://p:3128", "NO_PROXY": "example.com:443"}, "https://example.com/a", ""},
		"another port excluded":     {map[string]string{"HTTPS_PROXY": "http://p:3128", "NO_PROXY": "example.com:8443"}, "https://example.com/a", "http://p:3128"},
		"its network excluded":      {map[string]string{"HTTP_PROXY": "http://p:3128", "NO_PROXY": "10.0.0.0/8"}, "http://10.1.2.3/a", ""},
		"its address excluded":      {map[string]string{"HTTP_PROXY": "http://p:3128", "NO_PROXY": "10.1.2.3"}, "http://10.1.2.3/a", ""},
	} {
		t.Run(name, func(t *testing.T) {
			// The process's own never answers for an asker who set none.
			t.Setenv("HTTPS_PROXY", "http://the-daemons:1")
			t.Setenv("HTTP_PROXY", "http://the-daemons:1")
			got, err := For(request(t, With(t.Context(), c.env), c.url))
			if err != nil {
				t.Fatal(err)
			}
			s := ""
			if got != nil {
				s = got.String()
			}
			if s != c.want {
				t.Errorf("%q, want %q", s, c.want)
			}
		})
	}
}

func TestForWorkNobodyAskedFor(t *testing.T) {
	// The empty spelling first: on Windows the two are one variable.
	t.Setenv("https_proxy", "")
	t.Setenv("HTTPS_PROXY", "http://own:1")
	t.Setenv("no_proxy", "")
	t.Setenv("NO_PROXY", "")
	got, err := For(request(t, With(t.Context(), nil), "https://repo.example.com/a"))
	if err != nil || got == nil || got.Host != "own:1" {
		t.Fatalf("%v, %v: want the process's own", got, err)
	}
}

func TestABadProxyIsNamedWithoutItsValue(t *testing.T) {
	for _, v := range []string{"http://ann:s3cret@p:port", "ftp://ann:s3cret@p", "http://ann:s3cret@", "ann:s3 cret@p\x7f"} {
		_, err := For(request(t, With(t.Context(), map[string]string{"HTTPS_PROXY": v}), "https://repo.example.com/a"))
		if err == nil || !strings.Contains(err.Error(), "HTTPS_PROXY") || strings.Contains(err.Error(), "cret") || strings.Contains(err.Error(), "ann") {
			t.Errorf("%q: %v", v, err)
		}
	}
}

func TestLoginsAndTheRest(t *testing.T) {
	env := map[string]string{"HTTPS_PROXY": "http://ann:s3%40cret@p:3128", "http_proxy": "http://p:1", "NO_PROXY": "a@b:c", "PATH": "/bin", "FTP": "x:y@z"}
	got, vars := Logins(env)
	slices.Sort(got)
	if want := []string{"ann:s3%40cret", "http://ann:s3%40cret@p:3128", "s3%40cret", "s3@cret"}; !slices.Equal(got, want) {
		t.Errorf("logins %q, want %q", got, want)
	}
	if !slices.Equal(vars, []string{"HTTPS_PROXY"}) {
		t.Errorf("variables %q", vars)
	}
	if len(Of(env)) != 3 || Of(nil) == nil {
		t.Errorf("of: %v, %v", Of(env), Of(nil))
	}
	if got := Without([]string{"A=1", "HTTPS_PROXY=x", "no_proxy=y", "B=2"}); !slices.Equal(got, []string{"A=1", "B=2"}) {
		t.Errorf("without: %q", got)
	}
}

// One transport serves askers behind different proxies, one with a password, and one behind none.
func TestEachAskersOwnProxy(t *testing.T) {
	proxy := func(name, login string) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if want := "Basic " + base64.StdEncoding.EncodeToString([]byte(login)); login != "" && r.Header.Get("Proxy-Authorization") != want {
				w.WriteHeader(http.StatusProxyAuthRequired)
				return
			}
			_, _ = io.WriteString(w, name+" "+r.URL.String())
		}))
		t.Cleanup(s.Close)
		return strings.TrimPrefix(s.URL, "http://")
	}
	one, two := proxy("one", ""), proxy("two", "ann:s3cret")
	ask := func(rt http.RoundTripper, ctx context.Context) string {
		t.Helper()
		res, err := (&http.Client{Transport: rt}).Do(request(t, ctx, "http://repo.example.invalid/a"))
		if err != nil {
			return "error"
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return string(b)
	}
	first, second := map[string]string{"HTTP_PROXY": "http://" + one}, map[string]string{"HTTP_PROXY": "http://ann:s3cret@" + two}
	for range 2 {
		if got := ask(Transport(), With(t.Context(), first)); got != "one http://repo.example.invalid/a" {
			t.Errorf("the first asker: %q", got)
		}
		if got := ask(Transport(), With(t.Context(), second)); got != "two http://repo.example.invalid/a" {
			t.Errorf("the second asker: %q", got)
		}
		if got := ask(Transport(), With(t.Context(), map[string]string{})); got != "error" {
			t.Errorf("one with no proxy: %q", got)
		}
		if got := ask(Bound(second), With(t.Context(), first)); got != "two http://repo.example.invalid/a" {
			t.Errorf("a client bound to the second: %q", got)
		}
	}
}
