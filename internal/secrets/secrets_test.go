package secrets

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestString(t *testing.T) {
	for _, tc := range []struct {
		name    string
		secrets []string
		in      string
		want    string
	}{
		{"none", nil, "token abcdefgh", "token abcdefgh"},
		{"one", []string{"s3cr3tvalue123"}, "FOO_TOKEN=s3cr3tvalue123 done", "FOO_TOKEN=*** done"},
		{"every occurrence", []string{"abcdefgh"}, "abcdefgh-abcdefgh", "***-***"},
		{"shorter than the floor is configuration", []string{"8080", "test"}, "port 8080 test", "port 8080 test"},
		{"overlapping secrets mask together", []string{"abcdef12", "ef123456"}, "x abcdef123456 y", "x *** y"},
		{"one inside another", []string{"inner1", "outer-inner1-x"}, "outer-inner1-x and inner1", "*** and ***"},
		{"empty", []string{"abcdefgh"}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := New(tc.secrets...).String(tc.in); got != tc.want {
				t.Errorf("String(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestJSON(t *testing.T) {
	s := New("s3cret-token", "ab", `quo"te\back`, "12345678901234567890")
	for _, tc := range []struct{ in, want string }{
		{`{"line":"no secret here"}`, `{"line":"no secret here"}`},
		{`{"line":"Authorization: s3cret-token!"}`, `{"line":"Authorization: ***!"}`},
		{`{"d":{"stack":["x s3cret-token y"]},"n":1}`, `{"d":{"stack":["x *** y"]},"n":1}`},
		{`{"short":"ab ab"}`, `{"short":"ab ab"}`},
		{`{"line":"a quo\"te\\back b"}`, `{"line":"a *** b"}`},
		{`{"n":12345678901234567890}`, `{"n":12345678901234567890}`}, // a number is not text
		{`not json s3cret-token`, `not json ***`},
	} {
		if got := string(s.JSON([]byte(tc.in))); got != tc.want {
			t.Errorf("JSON(%s) = %s, want %s", tc.in, got, tc.want)
		}
	}
	var none *Set
	if got := string(none.JSON([]byte(`{"a":"s3cret-token"}`))); got != `{"a":"s3cret-token"}` {
		t.Errorf("nil set: %s", got)
	}
}

func TestLooksSecret(t *testing.T) {
	for name, want := range map[string]bool{
		"FOO_TOKEN": true, "db_password": true, "API_KEY": true, "AWS_SECRET_ACCESS_KEY": true,
		"GPG_PASSPHRASE": true, "MY_CREDENTIALS": true, "SMTP_PASSWD": true,
		"HOME": false, "PATH": false, "NODE_ENV": false,
	} {
		if got := LooksSecret(name); got != want {
			t.Errorf("LooksSecret(%q) = %v", name, got)
		}
	}
}

func TestDeclared(t *testing.T) {
	root := t.TempDir()
	member := filepath.Join(root, "app")
	if err := os.MkdirAll(member, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(dir, body string) {
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(root, "NEXUS_TOKEN=file-default-value\nPORT=8080\n")
	write(member, "DB_URL=postgres://u:pw@db/x\n")
	env := map[string]string{
		"NEXUS_TOKEN": "ci-exported-value", // shadows the file: the shell's value is the secret
		"FOO_TOKEN":   "s3cr3tvalue123",    // declared in the manifest, reads as a credential
		"FOO_MODE":    "verbose-mode",      // declared, but not a credential name
		"BAR_TOKEN":   "undeclared-token",  // declared nowhere: not guessed at
	}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	got := Declared([]string{root, member}, []string{"FOO_TOKEN", "FOO_MODE", "UNSET_TOKEN"}, lookup)
	slices.Sort(got)
	want := []string{"8080", "ci-exported-value", "postgres://u:pw@db/x", "s3cr3tvalue123"}
	if !slices.Equal(got, want) {
		t.Errorf("Declared = %q, want %q", got, want)
	}
	// 8080 is declared but under the floor: New drops it.
	if out := New(got...).String("8080 ci-exported-value file-default-value undeclared-token"); out != "8080 *** file-default-value undeclared-token" {
		t.Errorf("masked %q", out)
	}
}

func TestParseDotEnv(t *testing.T) {
	got := ParseDotEnv(strings.NewReader("# c\nA=1\nexport B = \"x\\ny\\q\"\nC='lit\\n'\nD=v # note\n9X=bad\nE\n=none\nA=2\n"))
	want := map[string]string{"A": "2", "B": "x\ny\\q", "C": "lit\\n", "D": "v"}
	if len(got) != len(want) {
		t.Errorf("parsed %q", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}
