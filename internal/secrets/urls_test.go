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
