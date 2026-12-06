package trust

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Prefix matching: what each prefix trusts and what it must not.
func TestTrusted(t *testing.T) {
	cases := []struct {
		prefix string
		yes    []string
		no     []string
	}{
		{"https://github.com/acme/",
			[]string{"https://github.com/acme/widgets/blob/main/x.java", "HTTPS://GITHUB.COM/acme/x.java", "https://github.com:443/acme/x.java", "https://github.com/acme/widgets/x.java"},
			[]string{"https://github.com/other/x.java", "https://github.com/ACME/x.java", "https://example.com/acme/x.java",
				"https://github.com/acme/../blob/EVIL/REPO/main/x.java", "https://github.com/acme/./x.java", "https://github.com/acme/%2e%2e/x.java",
				"https://github.com/acme%2F../x.java", "https://github.com/acme/%2Fevil/x.java", "https://github.com//acme/x.java",
				"https://github.com/acme//x.java", "https://github.com@evil.example/acme/x.java", "https://user:pw@github.com/acme/x.java",
				"https://github.com:8443/acme/x.java", "http://github.com/acme/x.java", "not a url"}},
		{"https://GitHub.com",
			[]string{"https://github.com/acme/x.java", "https://github.com"},
			[]string{"https://github.com.evil.example/x.java", "https://github.community/x.java", "https://evil.example/github.com/x.java"}},
		{"https://github.com/acme",
			[]string{"https://github.com/acme", "https://github.com/acme/widgets/blob/main/x.java"},
			[]string{"https://github.com/acme-evil/x.java", "https://github.com/acmeX/x.java", "https://github.com/acme.evil/x.java"}},
		{"https://acme.dev/tool.jar",
			[]string{"https://acme.dev/tool.jar", "https://acme.dev/tool.jar?download=1"},
			[]string{"https://acme.dev/tool.jar.evil", "https://acme.dev/other.jar"}},
		{"file:///work/tools/", []string{"file:///work/tools/repo"}, []string{"file:///work/other", "file://host/work/tools/x"}},
	}
	for _, c := range cases {
		s, err := Load(privateDir(t))
		if err != nil {
			t.Fatal(err)
		}
		if ok, err := s.Add(c.prefix); !ok || err != nil {
			t.Fatalf("add %s: %v %v", c.prefix, ok, err)
		}
		for _, u := range c.yes {
			if !s.Trusted(u) {
				t.Errorf("%s should cover %s", c.prefix, u)
			}
		}
		for _, u := range c.no {
			if s.Trusted(u) {
				t.Errorf("%s should not cover %s", c.prefix, u)
			}
		}
	}
}

func TestStore(t *testing.T) {
	state := privateDir(t)
	s, _ := Load(state)
	if ok, _ := s.Add("https://github.com/acme/"); !ok {
		t.Fatal("add")
	}
	if ok, _ := s.Add("https://github.com/acme/"); ok {
		t.Error("added twice")
	}
	if ok, _ := s.Add("https://GitHub.com"); !ok {
		t.Fatal("add host")
	}
	r, _ := Load(state)
	if got := r.List(); !slices.Equal(got, []string{"https://github.com/acme/", "https://github.com/"}) {
		t.Errorf("reloaded %v", got)
	}
	for _, bad := range []string{"https:///acme/", "https://github.com/acme/../", "https://github.com//acme/", "https://me@github.com/acme/", "https://github.com/acme%2Fx/", "github.com/acme"} {
		if _, err := r.Add(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if ok, _ := r.Remove("https://github.com/acme/"); !ok {
		t.Error("remove")
	}
	if got, _ := Load(state); !slices.Equal(got.List(), []string{"https://github.com/"}) {
		t.Errorf("after remove %v", got.List())
	}
	// A hand-written file, IPv6 brackets inside quotes included.
	if err := os.WriteFile(filepath.Join(state, FileName), []byte("# hand written\nsources = [\"https://[::1]:8443/tools/\", \"https://acme.dev/\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	j, _ := Load(state)
	if !slices.Equal(j.List(), []string{"https://[::1]:8443/tools/", "https://acme.dev/"}) || !j.Trusted("https://acme.dev/x.jar") || !j.Trusted("https://[::1]:8443/tools/a.jar") {
		t.Errorf("hand-written file: %v", j.List())
	}
}

func TestSuggested(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/acme/widgets/blob/main/x.java": "https://github.com/acme/",
		"http://127.0.0.1:8080/scripts/x.java":             "http://127.0.0.1:8080/scripts/",
		"https://example.com/":                             "https://example.com/",
		"file:///work/tools/repo":                          "file:///work/tools/",
	} {
		if got := Suggested(in); got != want {
			t.Errorf("Suggested(%s) = %s, want %s", in, got, want)
		}
	}
	for s, want := range map[string]bool{"https://x/y.jar": true, "file:///a": true, "com.example:tool:1.0": false, "g:a@latest": false, "./tool.jar": false} {
		if IsURL(s) != want {
			t.Errorf("IsURL(%s)", s)
		}
	}
}
