package creds

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLookup(t *testing.T) {
	dir := privateDir(t)
	write := func(rel, text string, mode os.FileMode) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	write("repo/corp", "basic https://nexus.corp.example https://publish.corp.example:8443\nalice\npa ss\n", 0o600)
	write("repo/unbound", "bearer\ntok\n", 0o600)
	write("repo/chain", "bearer https://chain.example keychain\nsecret-service repo/chain\n", 0o600)
	write("host/npm.corp.example", "bearer\nnpm-tok\n", 0o600)
	write("host/open.example", "bearer\nopen-tok\n", 0o644)
	s := Store{Dir: dir}
	cases := []struct {
		realm, url, want string // want: the Authorization, "" none
		err              string
	}{
		{"corp", "https://nexus.corp.example/repo/a.jar", "Basic YWxpY2U6cGEgc3M=", ""},
		{"corp", "https://NEXUS.corp.example:443/repo/a.jar", "Basic YWxpY2U6cGEgc3M=", ""},
		{"corp", "https://publish.corp.example:8443/x", "Basic YWxpY2U6cGEgc3M=", ""},
		{"corp", "http://nexus.corp.example/repo/a.jar", "", ""}, // another origin (scheme)
		{"corp", "https://evil.example/repo/a.jar", "", ""},      // another origin
		{"unbound", "https://anything.example/x", "", ""},        // bound to nothing: never sent
		{"", "https://npm.corp.example/left-pad/-/x.tgz", "Bearer npm-tok", ""},
		{"nope", "https://npm.corp.example/x.tgz", "Bearer npm-tok", ""}, // no realm file: the host's
		{"", "http://npm.corp.example/x.tgz", "", ""},                    // a host file binds https only
		{"chain", "https://chain.example/x", "", "keychain"},
		{"../../etc", "https://npm.corp.example/x", "Bearer npm-tok", ""}, // not a realm name
	}
	if runtime.GOOS != "windows" {
		cases = append(cases, struct{ realm, url, want, err string }{"", "https://open.example/x", "", "readable by other users"})
	}
	for _, c := range cases {
		cred, ok, err := s.Lookup(c.realm, c.url)
		got := ""
		if ok {
			got = cred.Authorization()
		}
		if got != c.want || (c.err == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.err)) {
			t.Errorf("Lookup(%q, %q) = %q, %v; want %q, error %q", c.realm, c.url, got, err, c.want, c.err)
		}
		if err != nil && (strings.Contains(err.Error(), "tok") || strings.Contains(err.Error(), "secret-service")) {
			t.Errorf("an error shows the secret: %v", err)
		}
		if ok {
			for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
				if p := fmt.Sprintf(f, cred); strings.Contains(p, "tok") || strings.Contains(p, "YWxp") {
					t.Errorf("%s of a credential prints its secret: %s", f, p)
				}
			}
		}
	}
	if _, ok, err := (Store{}).Lookup("corp", "https://nexus.corp.example/"); ok || err != nil {
		t.Error("an empty store found something")
	}
}

// A login written by Record is read back by Lookup for its origins only; List names it without
// its secret; Remove deletes it.
func TestRecordRoundTrip(t *testing.T) {
	s := Store{Dir: privateDir(t)}
	cases := []struct {
		realm string
		login Login
		urls  []string
		auth  string // Authorization at urls[0]
	}{
		{"corp", Login{Username: "alice", Secret: "pa ss"}, []string{"https://nexus.corp.example/repository/maven", "https://publish.corp.example:8443/x"}, "Basic YWxpY2U6cGEgc3M="},
		{"npm", Login{Secret: " tok-123 "}, []string{"https://NPM.corp.example:443/"}, "Bearer tok-123"},
	}
	for _, tc := range cases {
		b, origins, err := Record(tc.login, tc.urls)
		if err != nil {
			t.Fatal(err)
		}
		p, err := s.RepoPath(tc.realm)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, u := range tc.urls {
			c, ok, err := s.Lookup(tc.realm, u+"/a/b.jar")
			if err != nil || !ok || c.Authorization() != tc.auth {
				t.Errorf("%s at %s: %v %v %q, want %q (origins %v)", tc.realm, u, ok, err, c.Authorization(), tc.auth, origins)
			}
		}
		if _, ok, _ := s.Lookup(tc.realm, "https://elsewhere.example/a.jar"); ok {
			t.Errorf("%s was sent to another origin", tc.realm)
		}
	}
	ls, err := s.List()
	if err != nil || len(ls) != 2 || ls[0].Name != "corp" || ls[0].Scheme != "basic" || len(ls[0].Origins) != 2 || ls[1].Scheme != "bearer" {
		t.Fatalf("List: %+v %v", ls, err)
	}
	if got := fmt.Sprintf("%v %+v %#v", ls, ls, cases[0].login); strings.Contains(got, "pa ss") || strings.Contains(got, "alice") || strings.Contains(got, "tok-123") {
		t.Fatalf("a listing or a printed login shows a secret: %s", got)
	}
	if ok, err := s.Remove("corp"); !ok || err != nil {
		t.Fatalf("Remove: %v %v", ok, err)
	}
	if ok, err := s.Remove("corp"); ok || err != nil {
		t.Fatalf("Remove again: %v %v", ok, err)
	}
	for _, bad := range []struct {
		l    Login
		urls []string
	}{
		{Login{Secret: ""}, []string{"https://a.example"}},
		{Login{Secret: "x"}, nil},
		{Login{Secret: "x"}, []string{"ftp://a.example"}},
		{Login{Username: "a\nb", Secret: "x"}, []string{"https://a.example"}},
	} {
		if _, _, err := Record(bad.l, bad.urls); err == nil {
			t.Errorf("Record(%v, %v) was accepted", bad.l, bad.urls)
		}
	}
	if _, err := s.RepoPath("../x"); err == nil {
		t.Error("a realm escaping the directory was accepted")
	}
}

func TestCredentialLogin(t *testing.T) {
	cases := []struct {
		login Login
		want  Login
	}{
		{Login{Username: "alice", Secret: "pa:ss word"}, Login{Username: "alice", Secret: "pa:ss word"}},
		{Login{Secret: " tok "}, Login{Secret: "tok"}},
	}
	for _, c := range cases {
		cred, err := FromLogin(c.login)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := cred.Login()
		if !ok || got != c.want {
			t.Errorf("%v: Login() = %v %v", c.login, got.Username, ok)
		}
	}
	// A store record gives the same login back.
	dir := privateDir(t)
	if err := os.MkdirAll(filepath.Join(dir, "repo"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "repo", "corp"), []byte("basic https://nexus.corp.example\nbob\nhunter2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cred, ok, err := Store{Dir: dir}.Lookup("corp", "https://nexus.corp.example/x")
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	if l, ok := cred.Login(); !ok || l.Username != "bob" || l.Secret != "hunter2" {
		t.Errorf("store login: %v %v", l.Username, ok)
	}
	if _, ok := (Credential{}).Login(); ok {
		t.Error("the zero credential has a login")
	}
}
