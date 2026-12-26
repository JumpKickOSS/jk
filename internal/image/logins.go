package image

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/creds"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/secrets"
)

// Logins finds a registry's login: in jk's own store, then in the files Docker and Podman keep
// theirs in and the credential helpers those name. Only a login stored for the registry's host is
// its login.
type Logins struct {
	Store creds.Store
	// Env is the job's environment: whose files, and whose helpers.
	Env map[string]string
	// Held gets every secret found, before it is used.
	Held *secrets.Set
}

// helperTimeout bounds a credential helper: one that opens a window to ask a person never answers.
const helperTimeout = 30 * time.Second

// For is the login for a registry's host.
func (s Logins) For(ctx context.Context, host string) (Login, bool, error) {
	if l, ok, err := s.stored(host); ok || err != nil {
		return l, ok, err
	}
	for _, f := range s.files() {
		l, ok, err := s.file(ctx, f, host)
		if ok || err != nil {
			return l, ok, err
		}
	}
	return Login{}, false, nil
}

// stored is jk's own login for the host: the host's, else a repository's bound to its address.
func (s Logins) stored(host string) (Login, bool, error) {
	if s.Store.Dir == "" {
		return Login{}, false, nil
	}
	var refused error
	for _, h := range aliases(host) {
		c, ok, err := s.Store.Lookup("", origin(h)+"/")
		if ok {
			return s.hold(c), true, nil
		}
		refused = errors.Join(refused, err)
	}
	if refused != nil {
		return Login{}, false, refused
	}
	list, err := s.Store.List()
	if err != nil {
		return Login{}, false, err
	}
	for _, st := range list {
		if st.Kind != "repo" || st.Problem != "" {
			continue
		}
		for _, h := range aliases(host) {
			if !slices.Contains(st.Origins, origin(h)) {
				continue
			}
			if c, ok, err := s.Store.Lookup(st.Name, origin(h)+"/"); ok || err != nil {
				return s.hold(c), ok, err
			}
		}
	}
	return Login{}, false, nil
}

func (s Logins) hold(c creds.Credential) Login {
	l, _ := c.Login()
	s.keep(l.Secret, c.Authorization())
	return Login{cred: c, user: l.Username, set: true}
}

// keep puts a secret among the job's, with the forms a header holds it in.
func (s Logins) keep(values ...string) {
	if s.Held == nil {
		return
	}
	var all []string
	for _, v := range values {
		all = append(all, v)
		if _, t, ok := strings.Cut(v, " "); ok {
			all = append(all, t)
		}
	}
	s.Held.Add(all, nil)
}

func (s Logins) basic(user, secret string) (Login, bool, error) {
	if secret == "" {
		return Login{}, false, nil
	}
	s.keep(secret)
	if user == "<token>" || user == "" {
		return Login{refresh: secret, set: true}, true, nil
	}
	c, err := creds.FromLogin(creds.Login{Username: user, Secret: secret})
	if err != nil {
		return Login{}, false, err
	}
	s.keep(c.Authorization())
	return Login{cred: c, user: user, set: true}, true, nil
}

// aliases are the names a registry's logins are kept under: Docker Hub has several.
func aliases(host string) []string {
	switch host {
	case "index.docker.io", "docker.io", "registry-1.docker.io":
		return []string{"index.docker.io", "docker.io", "registry-1.docker.io"}
	}
	return []string{host}
}

// files are the settings files that may hold logins, those that exist, the more particular first.
func (s Logins) files() []string {
	home := s.Env["HOME"]
	if runtime.GOOS == "windows" && s.Env["USERPROFILE"] != "" {
		home = s.Env["USERPROFILE"]
	}
	var out []string
	add := func(dir string, rest ...string) {
		if dir != "" && filepath.IsAbs(dir) {
			f := filepath.Join(append([]string{dir}, rest...)...)
			if fi, err := os.Stat(f); err == nil && fi.Mode().IsRegular() {
				out = append(out, f)
			}
		}
	}
	add(s.Env["REGISTRY_AUTH_FILE"])
	if s.Env["DOCKER_CONFIG"] != "" {
		add(s.Env["DOCKER_CONFIG"], "config.json")
	} else {
		add(home, ".docker", "config.json")
	}
	add(s.Env["XDG_RUNTIME_DIR"], "containers", "auth.json")
	if s.Env["XDG_CONFIG_HOME"] != "" {
		add(s.Env["XDG_CONFIG_HOME"], "containers", "auth.json")
	} else {
		add(home, ".config", "containers", "auth.json")
	}
	return out
}

// authFile is what a settings file says of logins.
type authFile struct {
	Auths map[string]struct {
		Auth, Username, Password string
		IdentityToken            string `json:"identitytoken"`
		RegistryToken            string `json:"registrytoken"`
	} `json:"auths"`
	CredsStore  string            `json:"credsStore"`
	CredHelpers map[string]string `json:"credHelpers"`
}

// file is the host's login as the file f has it: its own helper's, the entry in the file, then the
// default helper's.
func (s Logins) file(ctx context.Context, f, host string) (Login, bool, error) {
	b, err := os.ReadFile(f)
	if errors.Is(err, fs.ErrNotExist) {
		return Login{}, false, nil
	}
	if err != nil {
		return Login{}, false, err
	}
	var a authFile
	if json.Unmarshal(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), &a) != nil {
		return Login{}, false, fmt.Errorf("%s is not a settings file jk can read", f) // its text may hold a secret
	}
	names := aliases(host)
	for _, n := range names {
		if h := a.CredHelpers[n]; h != "" {
			return s.helper(ctx, h, n)
		}
	}
	for key, e := range a.Auths {
		if !slices.Contains(names, authHost(key)) {
			continue
		}
		switch {
		case e.IdentityToken != "":
			return s.basic("", e.IdentityToken)
		case e.RegistryToken != "":
			c, err := creds.FromLogin(creds.Login{Secret: e.RegistryToken})
			if err != nil {
				return Login{}, false, err
			}
			return s.hold(c), true, nil
		case e.Auth != "":
			raw, err := base64.StdEncoding.DecodeString(strings.TrimRight(e.Auth, "\x00"))
			user, pass, ok := strings.Cut(string(raw), ":")
			if err != nil || !ok {
				return Login{}, false, fmt.Errorf("%s: its entry for %s is not a login", f, host)
			}
			return s.basic(user, strings.TrimRight(pass, "\x00"))
		case e.Username != "" && e.Password != "":
			return s.basic(e.Username, e.Password)
		}
	}
	if a.CredsStore != "" {
		for _, n := range names {
			key := n
			if n == "index.docker.io" {
				key = "https://index.docker.io/v1/"
			}
			if l, ok, err := s.helper(ctx, a.CredsStore, key); ok || err != nil {
				return l, ok, err
			}
		}
	}
	return Login{}, false, nil
}

// authHost is the registry's host an entry is for: "https://index.docker.io/v1/", "ghcr.io". An entry
// for a part of a registry ("quay.io/team") is not the registry's.
func authHost(key string) string {
	rest := strings.TrimPrefix(strings.TrimPrefix(key, "https://"), "http://")
	h, path, _ := strings.Cut(rest, "/")
	if path = strings.Trim(path, "/"); path != "" && path != "v1" && path != "v2" {
		return ""
	}
	return strings.ToLower(h)
}

var helperName = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`) })

// helper asks docker-credential-<name> for the login it keeps under key.
func (s Logins) helper(ctx context.Context, name, key string) (Login, bool, error) {
	if !helperName().MatchString(name) {
		return Login{}, false, fmt.Errorf("the credential helper %q has no name of a program", name)
	}
	prog := "docker-credential-" + name
	exe := LookPath(s.Env, prog)
	if exe == "" {
		return Login{}, false, fmt.Errorf("%s, which keeps the login for %s, is not on PATH", prog, key)
	}
	ctx, cancel := context.WithTimeout(ctx, helperTimeout)
	defer cancel()
	cmd := proc.CommandContext(ctx, exe, "get")
	cmd.Env = environ(s.Env)
	cmd.Stdin = strings.NewReader(key)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if err != nil {
		if ctx.Err() != nil {
			return Login{}, false, fmt.Errorf("%s did not answer within %s", prog, helperTimeout)
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) && bytes.Contains(bytes.ToLower(out.Bytes()), []byte("not found")) {
			return Login{}, false, nil // "credentials not found in native keychain"
		}
		return Login{}, false, fmt.Errorf("%s could not say the login for %s (%v)", prog, key, err)
	}
	var got struct{ Username, Secret string }
	if json.Unmarshal(out.Bytes(), &got) != nil {
		return Login{}, false, fmt.Errorf("%s answered no login for %s", prog, key)
	}
	return s.basic(got.Username, got.Secret)
}

// LookPath is the program name on the PATH of env, or "".
func LookPath(env map[string]string, name string) string {
	path := env["PATH"]
	exts := []string{""}
	if runtime.GOOS == "windows" {
		if path == "" {
			path = env["Path"]
		}
		exts = []string{".exe", ".cmd", ".bat"}
	}
	for _, d := range filepath.SplitList(path) {
		if !filepath.IsAbs(d) {
			continue
		}
		for _, x := range exts {
			f := filepath.Join(d, name+x)
			if fi, err := os.Stat(f); err == nil && fi.Mode().IsRegular() && (runtime.GOOS == "windows" || fi.Mode()&0o111 != 0) {
				return f
			}
		}
	}
	return ""
}

func environ(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	slices.Sort(out)
	return out
}
