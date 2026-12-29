package secrets

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/osfile"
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
		{"a value of several lines, whole", []string{"line-one-x\nline-two-y\n"}, "a line-one-x\nline-two-y\n b", "a *** b"},
		{"a value of several lines, one line at a time", []string{"line-one-x\r\n  line-two-y\nend\n"}, "line-two-y, line-one-x, end", "***, ***, end"},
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
		"KEY": true, "clientSecret": true, "KEY_FILE": true, "CACHE_KEY_SEED": true, "SECRET_CACHE_KEY": true, "RESORT_KEY": true,
		"HOME": false, "NODE_ENV": false, "": false,
		// A key that is looked up, or public, opens nothing.
		"CACHE_KEY": false, "CI_CACHE_KEY": false, "sort-key": false, "publicKey": false, "PARTITION_KEY": false,
		// These open something, whatever word stands before the key.
		"PAGERDUTY_ROUTING_KEY": true, "AZURE_STORAGE_PRIMARY_KEY": true, "COSMOS_PRIMARY_KEY": true, "ENCRYPTION_LOOKUP_KEY": true,
		"REMOTE_CACHE_KEY": true, "remoteCacheKey": true, "AUTH_CACHE_KEY": true,
		// auth, pwd and dsn count as words of their own.
		"BASIC_AUTH": true, "npm_config__auth": true, "_auth": true, "DB_PASS": true, "DB_PW": true, "GCP_CREDS": true, "SIGNING_JWT": true, "PASSWORD_SALT": true, "WIFI_PSK": true, "ADMIN_PASSCODE": true,
		"PINNED": false, "OTPIMIZE": false, "CREDITS": false, "SALTY": false, "GITHUB_PAT": true, "pass": true, "SSHPASS": true, "OAUTH": true, "basicAuth": true, "AUTH": true, "DB_PWD": true, "SENTRY_DSN": true,
		"AUTHOR": false, "GIT_AUTHOR_NAME": false, "XAUTHORITY": false, "DSNAME": false, "PATH": false, "COMPASS": false, "PASSTHROUGH": false, "BYPASS": false, "PATTERN": false,
		// Places.
		"PWD": false, "OLDPWD": false, "SSH_AUTH_SOCK": false,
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
	write(root, "NEXUS_TOKEN=file-default-value\nPORT=8080\nCOMPOSE_PROJECT_NAME=backend\nDB_PASSWORD=postgres\n")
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
	want := []string{"//u:pw@", "ci-exported-value", "postgres", "postgres://u:pw@", "s3cr3tvalue123"}
	if !slices.Equal(got, want) {
		t.Errorf("Declared = %q, want %q", got, want)
	}
	if out := New(got...).String("8080 backend/b.go ci-exported-value file-default-value undeclared-token"); out != "8080 backend/b.go *** file-default-value undeclared-token" {
		t.Errorf("masked %q", out)
	}
}

// A credential-named setting's expanded value is secret, and what it is made of where that is the
// credential; a setting of another name gives only a credential-named variable.
func TestExpanded(t *testing.T) {
	env := map[string]string{"CI_TOKEN": "fake-token-1", "CI_VALUE": "fake-value-2", "REGION": "eu-west-1", "EMPTY": "", "HOME": "/home/someone"}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	for _, tc := range []struct {
		name  string
		s     Setting
		wants []string
	}{
		{"one reference", Setting{"API_TOKEN", "${CI_VALUE}"}, []string{"fake-value-2", "fake-value-2"}},
		{"the env: spelling", Setting{"API_TOKEN", "${env:CI_VALUE}"}, []string{"fake-value-2", "fake-value-2"}},
		{"text around it", Setting{"API_KEY", "Bearer ${CI_VALUE}"}, []string{"Bearer fake-value-2", "fake-value-2"}},
		{"several: the whole, and the credential among them", Setting{"API_KEY", "${REGION}:${CI_TOKEN}"}, []string{"eu-west-1:fake-token-1", "eu-west-1", "fake-token-1"}},
		{"several plain ones: the whole and each", Setting{"API_KEY", "${REGION}/${CI_VALUE}"}, []string{"eu-west-1/fake-value-2", "eu-west-1", "fake-value-2"}},
		{"under a place: the whole", Setting{"SHARED_CREDENTIALS_FILE", "${HOME}/.aws/test"}, []string{"/home/someone/.aws/test"}},
		{"under a place, not all known", Setting{"KEY_FILE", "${HOME}/${NOT_SET}/${CI_VALUE}"}, []string{"fake-value-2"}},
		{"a place alone", Setting{"KEY_DIR", "${HOME}"}, nil},
		{"a key that opens nothing", Setting{"CACHE_KEY", "v1-${REGION}"}, nil},
		{"a key that opens nothing, of a credential", Setting{"CACHE_KEY", "v1-${CI_TOKEN}"}, []string{"fake-token-1"}},
		{"a reference only its owner knows", Setting{"API_KEY", "${module}/${CI_VALUE}"}, []string{"fake-value-2"}},
		{"a plain name, a credential's variable", Setting{"URL", "https://x/?t=${CI_TOKEN}&r=${REGION}"}, []string{"fake-token-1"}},
		{"a plain name, plain variables", Setting{"GREETING", "hello ${CI_VALUE}"}, nil},
		{"a literal is the file's own", Setting{"API_TOKEN", "written-here"}, nil},
		{"unset", Setting{"API_TOKEN", "${NOT_SET}"}, nil},
		{"another vocabulary's placeholder", Setting{"API_TOKEN", "${module.dir}/${CI_VALUE}"}, []string{"${module.dir}/fake-value-2", "fake-value-2"}},
		{"unclosed", Setting{"API_TOKEN", "${CI_TOKEN"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Expanded([]Setting{tc.s}, lookup); !slices.Equal(got, tc.wants) {
				t.Errorf("Expanded(%v) = %q, want %q", tc.s, got, tc.wants)
			}
		})
	}
}

// A value that is one of the directories, or above one, is dropped: masked, it would take every
// path with it. One that only starts like a directory's name is not above it.
func TestOutsidePaths(t *testing.T) {
	got := OutsidePaths([]string{"/home/someone", "/home/someone/", "/home/someone/src", "/home/some", "/home/someone/.aws/test", "fake-value-1", ""},
		"/home/someone/src/app", "")
	if want := []string{"/home/some", "/home/someone/.aws/test", "fake-value-1"}; !slices.Equal(got, want) {
		t.Errorf("OutsidePaths = %q, want %q", got, want)
	}
}

// A directory of the job is one as the job was given it, through a link or not, and resolved; with a
// trailing separator or a step back too. What lies in it is not, nor is another link to it.
func TestOutsidePathsAsGivenAndResolved(t *testing.T) {
	base := osfile.RealPath(t.TempDir())
	ws := filepath.Join(base, "real", "ws")
	if err := os.MkdirAll(filepath.Join(ws, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	above, to := filepath.Join(base, "above"), filepath.Join(base, "to")
	for link, target := range map[string]string{above: filepath.Join(base, "real"), to: ws} {
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("no links here: %v", err)
		}
	}
	sep, byAbove, src := string(filepath.Separator), filepath.Join(above, "ws"), filepath.Join(ws, "src")
	real := []string{base, ws, ws + sep, src + sep + "..", filepath.ToSlash(ws), filepath.Dir(ws)}
	for _, tc := range []struct {
		dir        string
		none, kept []string
	}{
		{ws, nil, []string{to, above, byAbove, src}},
		{to, []string{to, to + sep}, []string{above, byAbove, src, filepath.Join(to, "key.pem")}},
		{byAbove, []string{above, byAbove, byAbove + sep}, []string{to, src, filepath.Join(byAbove, "key.pem")}},
		{filepath.Join(to, "not", "made", "yet"), []string{to, filepath.Join(to, "not"), filepath.Join(ws, "not", "made")}, []string{above, src}},
	} {
		if got := OutsidePaths(slices.Concat(real, tc.none, tc.kept), tc.dir); !slices.Equal(got, tc.kept) {
			t.Errorf("under %s: %q, want %q", tc.dir, got, tc.kept)
		}
	}
}

// Only the job's directories are looked up, and only for a value that reads as an absolute path: a
// value may lie on a mount that does not answer.
func TestOutsidePathsLooksNoValueUp(t *testing.T) {
	dirs := []string{"/work/ws", "/home/someone", ""}
	asked := []string{}
	look := func(p string) [][]string {
		if !slices.Contains(dirs, p) {
			t.Errorf("looked up %q", p)
		}
		asked = append(asked, p)
		return [][]string{{p}}
	}
	values := []string{"fake-value-1", "a/b", `x\y`, "https://host/x"}
	if got := outsidePaths(values, dirs, look); !slices.Equal(got, values) || len(asked) != 0 {
		t.Errorf("got %q, looked up %q for no path", got, asked)
	}
	values = []string{"/net/gone/key", "/work/other", `C:\link\to\share`, `\\192.0.2.1\share`, "//192.0.2.1/share", `\\?\UNC\192.0.2.1\share`}
	if got := outsidePaths(append([]string{"/work"}, values...), dirs, look); !slices.Equal(got, values) || !slices.Equal(asked, dirs[:2]) {
		t.Errorf("got %q, looked up %q", got, asked)
	}
}

// Windows' short names and long ones match name by name: one spelling may mix them.
func TestOutsidePathsMixedNames(t *testing.T) {
	look := func(string) [][]string {
		return [][]string{{"/w/temporary-directory/a long name/001", "/w/TEMPOR~1/ALONGN~1/001"}}
	}
	kept := []string{"/w/TEMPOR~1/other", "/w/TEMPOR~2"}
	if got := outsidePaths(append([]string{"/w/TEMPOR~1/a long name/001", "/w/temporary-directory/ALONGN~1"}, kept...), []string{"/d"}, look); !slices.Equal(got, kept) {
		t.Errorf("got %q, want %q", got, kept)
	}
}

func TestWithoutNamespace(t *testing.T) {
	for p, want := range map[string]string{
		`\\?\C:\w`: `C:\w`, `//?/C:/w`: `C:/w`, `\??\C:\w`: `C:\w`, `C:\w`: `C:\w`,
		`\\?\UNC\host\share`: `\\?\UNC\host\share`, `\\host\share`: `\\host\share`, `\\.\COM1`: `\\.\COM1`, `\\?\`: `\\?\`, "": "",
	} {
		if got := withoutNamespace(p); got != want {
			t.Errorf("withoutNamespace(%q) = %q, want %q", p, got, want)
		}
	}
}

// A .env file that says where the home is makes no path of the output a secret.
func TestDeclaredLeavesPlacesOut(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("HOME=/srv/someone\nUserName=somebody\nDB_PASS=fake-value-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := Declared([]string{dir}, nil, func(string) (string, bool) { return "", false })
	if !slices.Equal(got, []string{"fake-value-1"}) {
		t.Errorf("Declared = %q", got)
	}
}

// The variables a setting takes a credential from are named whether or not they are set, and
// however short what they hold; a place is none.
func TestCredentialVars(t *testing.T) {
	got := CredentialVars([]Setting{
		{"API_TOKEN", "${CI_VALUE}"}, {"API_KEY", "${REGION}/${env:CI_OTHER}"}, {"URL", "https://${HOST}/?t=${CI_TOKEN}"},
		{"SHARED_CREDENTIALS_FILE", "${HOME}/.aws/test"}, {"CACHE_KEY", "v1-${CI_REL}"}, {"API_TOKEN", "written-here"},
	})
	if want := []string{"CI_VALUE", "REGION", "CI_OTHER", "CI_TOKEN"}; !slices.Equal(got, want) {
		t.Errorf("CredentialVars = %q, want %q", got, want)
	}
}

// A set grows as a job learns of more: what was added masks from then on, for all who hold it, while
// others read it, and what it held stays.
func TestSetGrows(t *testing.T) {
	s := New("fake-value-1")
	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() {
			for range 200 {
				_ = s.String("fake-value-1 fake-value-2")
				_ = s.Credential("CI_VALUE")
			}
		})
	}
	s.Add([]string{"fake-value-2", "tiny"}, []string{"CI_VALUE"})
	s.Add(nil, nil)
	readers.Wait()
	if got := s.String("fake-value-1 fake-value-2 tiny"); got != "*** *** tiny" || s.Len() != 2 {
		t.Errorf("masked %q, %d values", got, s.Len())
	}
	if !s.Credential("CI_VALUE") || !s.Credential("API_TOKEN") || s.Credential("CI_MODE") {
		t.Error("the variables a credential is taken from are not the set's")
	}
	var none *Set
	if none.Credential("CI_VALUE") || !none.Credential("API_TOKEN") || none.Len() != 0 || none.In("x") || none.InJSON([]byte("x")) {
		t.Error("the nil set")
	}
}

// A key that a .env file or the environment holds over several lines: nothing of it is left in what prints
// it whole, indented, a line at a time or cut short, however it is quoted, and the armour of
// another key stays readable.
func TestAKeyOfSeveralLines(t *testing.T) {
	const body = "zqMIIone1+/a\nzqMIItwo2+/b\nzqEnd3=="
	key := "-----BEGIN RSA PRIVATE KEY-----\n" + body + "\n-----END RSA PRIVATE KEY-----"
	dir := t.TempDir()
	none := func(string) (string, bool) { return "", false }
	env := func(name string) (string, bool) {
		return strings.ReplaceAll(key, "\n", "\r\n") + "\r\n", name == "SIGNING_KEY"
	}
	for from, tc := range map[string]struct {
		file, name string
		lookup     func(string) (string, bool)
	}{
		".env":                             {`SIGNING_KEY="` + key + `"`, "SIGNING_KEY", none},
		".env, by its value":               {"MATERIAL='" + key + "'", "MATERIAL", none},
		"the environment":                  {"", "SIGNING_KEY", env},
		"the environment over a .env":      {"SIGNING_KEY=x", "SIGNING_KEY", env},
		".env, with \\n between its lines": {`SIGNING_KEY="` + strings.ReplaceAll(key, "\n", `\n`) + `"`, "SIGNING_KEY", none},
	} {
		if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(tc.file+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		s := New(Declared([]string{dir}, []string{tc.name}, tc.lookup)...)
		for how, quote := range quoted {
			for _, text := range []string{quote(key), quote("    " + strings.ReplaceAll(key, "\n", "\n    ")), quoted["JSON"](quote(key)), Shorten(quote(key), len(key)-40)} {
				if got := s.String(text); strings.Contains(got, "zq") {
					t.Errorf("%s, as %s: %q is left of %q", from, how, got, text)
				}
			}
		}
		for line := range strings.Lines(body) {
			if got := s.String("> " + line); got != "> "+Mask+"\n" && got != "> "+Mask {
				t.Errorf("%s: a line by itself: %q", from, got)
			}
		}
		if other := "-----BEGIN RSA PRIVATE KEY-----\nother\n-----END RSA PRIVATE KEY-----\n--------"; s.String(other) != other {
			t.Errorf("%s: another key reads %q", from, s.String(other))
		}
	}
	if s := New("[section-1]\n--------\n{[(<>)]}\n"); s.String("a --------\n{[(<>)]}") != "a --------\n{[(<>)]}" {
		t.Error("a line that says nothing is masked by itself")
	}
}

// A folder with a random name, as a Mac's temporary one, is no secret for standing in a .env file's
// path of the work. What the variable's name or a URL's login says is one stays one.
func TestDeclaredKnowsTheWorksOwnFolders(t *testing.T) {
	const folder, token = "609dj45d7gl546wl1mn7dsbh0000gn", "x7Kq9ZpL2mVb8RtY4wNc"
	base := t.TempDir()
	root := filepath.Join(base, folder, "mywork")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, env string
		want      []string
	}{
		{"the work's folder", "PROJECT=/x/" + folder + "/mywork", nil},
		{"another random word in the path", "PROJECT=/x/" + folder + "/" + token, []string{token}},
		{"a variable said to be secret", "API_TOKEN=" + folder, []string{folder}},
		{"a password that is a folder's name", "DB=postgres://me:mywork@db/x", []string{"me:mywork", "//me:mywork@", "postgres://me:mywork@", "mywork"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(root, ".env"), []byte(c.env+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			got := Declared([]string{root}, nil, func(string) (string, bool) { return "", false })
			if !slices.Equal(got, c.want) {
				t.Errorf("%q, want %q", got, c.want)
			}
		})
	}
}
