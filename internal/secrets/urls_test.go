package secrets

import (
	"slices"
	"strings"
	"testing"
)

func TestWithoutLogins(t *testing.T) {
	for _, tc := range []struct{ in, want, use string }{ // use: WithoutUser's answer where it is not want
		{in: "https://bob:hunter2pw@h.example/x", want: "https://h.example/x"},
		{in: "https://ghp_token@h.example/x", want: "https://h.example/x"},
		{in: "HTTPS://bob:pw@h.example", want: "HTTPS://h.example"},
		{in: "git+https://bob:pw@h.example/x.git#v1", want: "git+https://h.example/x.git#v1"},
		{in: "ssh://git@h.example/x.git", want: "ssh://git@h.example/x.git"},
		{in: "ssh://git:pw@h.example/x.git", want: "ssh://h.example/x.git"},
		{in: "https://bob:p/w#1@h.example/x", want: "https://h.example/x"},
		{in: "https://bob:p%zz@h.example/x", want: "https://h.example/x"},
		{in: "https://h.example/@scope/pkg", want: "https://h.example/@scope/pkg"},
		{in: "https://h.example:8443/a@b", want: "https://h.example:8443/a@b"},
		{in: "http://[::1]:80/a", want: "http://[::1]:80/a"},
		{in: "git@h.example:x/y.git", want: "git@h.example:x/y.git"},
		{in: "https://a:b1@one,https://c:d2@two|http://e@three,direct", want: "https://one,https://two|http://three,direct"},
		{in: `clone "https://a:b1@one/x" failed: see https://two/y.`, want: `clone "https://one/x" failed: see https://two/y.`},
		{in: "https://h/x?token=abc&v=1#a", want: "https://h/x?token=***&v=1#a", use: "https://h/x?token=abc&v=1#a"},
		{in: "https://h/x?X-Amz-Signature=abc&sig=q&code=404", want: "https://h/x?X-Amz-Signature=***&sig=***&code=404", use: "https://h/x?X-Amz-Signature=abc&sig=q&code=404"},
		{in: "no address: a@b ://", want: "no address: a@b ://"},
		{in: "", want: ""},
	} {
		if got := WithoutLogins(tc.in); got != tc.want {
			t.Errorf("WithoutLogins(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if tc.use == "" {
			tc.use = tc.want
		}
		if got := WithoutUser(tc.in); got != tc.use {
			t.Errorf("WithoutUser(%q) = %q, want %q", tc.in, got, tc.use)
		}
	}
}

func TestLogins(t *testing.T) {
	for in, want := range map[string]string{
		"https://bob:zqxPassw0rd1@h/x":                "zqxPassw0rd1",
		"https://ghp_a8Kd02mQz7Lx1@h/x":               "ghp_a8Kd02mQz7Lx1",
		"https://a:b1longer@one,https://c:d2more@two": "d2more",
	} {
		if got := Logins(in); !slices.Contains(got, want) {
			t.Errorf("Logins(%q) = %q, lacks %q", in, got, want)
		}
	}
	for _, in := range []string{"https://${NEXUS_USER}:${NEXUS_PW}@h/x", "ssh://deploy@h/x", "https://h/x", "plain"} {
		if got := Logins(in); len(got) > 0 {
			t.Errorf("Logins(%q) = %q, want none", in, got)
		}
	}
	if got := Logins("https://username@h/x"); slices.Contains(got, "username") {
		t.Errorf("an ordinary word is masked wherever it stands: %q", got)
	}
}

func TestWithoutLoginsIn(t *testing.T) {
	type sub struct{ URL string }
	type rec struct {
		N    int64
		Subs []*sub
		M    map[string]string
	}
	in := &rec{N: 1<<60 + 1, Subs: []*sub{{"https://a:b@h/x"}}, M: map[string]string{"k": "https://c@h"}}
	got, err := WithoutLoginsIn(in)
	if err != nil {
		t.Fatal(err)
	}
	if got.N != in.N || got.Subs[0].URL != "https://h/x" || got.M["k"] != "https://h" {
		t.Errorf("got %+v %+v", got, got.Subs[0])
	}
	if !strings.Contains(in.Subs[0].URL, "a:b@") {
		t.Error("the value given was changed")
	}
	if got, err := WithoutLoginsIn[*rec](nil); got != nil || err != nil {
		t.Errorf("nil: %v, %v", got, err)
	}
}

func TestURLForMessage(t *testing.T) {
	for in, want := range map[string]string{"bob:pw@h.example/x": "h.example/x", "https://bob:pw@h/x": "https://h/x", "h.example:80/a@b": "h.example:80/a@b", "corp": "corp"} {
		if got := URLForMessage(in); got != want {
			t.Errorf("URLForMessage(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestImageLogins(t *testing.T) {
	sha := "@sha256:" + strings.Repeat("ab", 32)
	for in, want := range map[string]struct {
		name   string
		logins []string
	}{
		"bob:made-up@r.example/x/app:1":          {"r.example/x/app:1", []string{"bob:made-up@r.example", "bob:made-up", "bob:made-up@", "made-up", "made-up"}},
		"bob:made-up@r.example:5000/x" + sha:     {"r.example:5000/x" + sha, []string{"bob:made-up@r.example:5000", "bob:made-up", "bob:made-up@", "made-up", "made-up"}},
		"docker://bob:p%40/w@r.example/x":        {"docker://r.example/x", []string{"bob:p%40/w@r.example", "bob:p%40/w", "bob:p%40/w@", "p%40/w", "p@/w"}},
		"bob:p@ss@localhost:5000/x":              {"localhost:5000/x", []string{"bob:p@ss@localhost:5000", "bob:p@ss", "bob:p@ss@", "p@ss", "p@ss"}},
		"bob:x@r.example/x":                      {"r.example/x", []string{"bob:x@r.example", "bob:x", "bob:x@"}},
		"bob@r.example/x":                        {"r.example/x", []string{"bob@r.example"}},
		"${CI_USER}:${CI_PASSWORD}@r.example/x":  {"r.example/x", nil},
		"r.example/x/app:1.0" + sha:              {"r.example/x/app:1.0" + sha, nil},
		"app" + sha:                              {"app" + sha, nil},
		"app@sha256:cut":                         {"app@sha256:cut", nil},
		"app@sha512:" + strings.Repeat("0", 128): {"app@sha512:" + strings.Repeat("0", 128), nil},
		"r.example:5000/app:1.0":                 {"r.example:5000/app:1.0", nil},
		"@acme/web":                              {"@acme/web", nil},
		"git@github.com:x/y":                     {"git@github.com:x/y", nil},
		"":                                       {"", nil},
	} {
		if got := WithoutImageLogin(in); got != want.name {
			t.Errorf("WithoutImageLogin(%q) = %q, want %q", in, got, want.name)
		}
		if got := ImageLogins(in); !slices.Equal(got, want.logins) {
			t.Errorf("ImageLogins(%q) = %q, want %q", in, got, want.logins)
		}
	}
	// Text that is no image's name is not read as one.
	for _, s := range []string{"app" + sha, "bob@mail.example", "npm:left-pad@1.3.0", "@acme/web@1.0.0", "git@github.com:x/y", "mailto:bob@mail.example"} {
		if got := WithoutLogins(s); got != s || Logins(s) != nil {
			t.Errorf("%q reads %q, with the logins %q", s, got, Logins(s))
		}
	}
}
