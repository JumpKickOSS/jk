// Package creds is jkd's credential store: the secrets a download needs (a private package feed,
// an authenticated registry), kept under <home>/creds and handed to nothing but the HTTP request
// they are for. A pack names a credential only by its realm (PackageFile.realm, a repository
// id); it never sees one, and no credential reaches an action key, a log line, an event or the
// journal (Credential's String and GoString print only its scheme).
//
// # Layout
//
// One file per login, owner-only (a file another user can read is refused, on Unix):
//
//	<home>/creds/repo/<realm>     a repository's login, by the realm packs name
//	<home>/creds/host/<host>      a login for an origin's every repository ("npm.corp.example",
//	                              "repo.example_8443" for a port)
//
// This package is their only reader and writer; a pack that needs one asks jkd (the pack contract's
// creds/login). The first line is the scheme and the origins the login was stored for, then the secret's fields:
//
//	bearer https://npm.corp.example
//	<token>
//
//	basic https://nexus.corp.example https://nexus-publish.corp.example
//	<username>
//	<password>
//
// A credential is sent only to an origin (scheme://host[:port]) its first line names; a host file
// whose first line names none is bound to https://<host>. A repo file whose first line names no
// origin is bound to nothing and never sent. A record whose secret is in an OS keychain (first line
// ending in "keychain") is refused: jkd reads no keychain.
//
// # Lookup
//
// For a download of url with realm r: the repo file of r when it is bound to url's origin, else
// the host file of url's host when it is. Nothing else here: what another tool keeps (its
// settings file, variables by its naming) is the pack's to look up, which jkd
// asks for (the pack contract's creds/lookup) when this store holds none.
package creds

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/webreq"
)

// Credential is one login: what goes in a request's Authorization header.
type Credential struct {
	scheme string // bearer, basic
	header string
	token  string // the bearer form: the token, or base64(user:password)
}

// Scheme is "bearer" or "basic".
func (c Credential) Scheme() string { return c.scheme }

// Authorization is the value of the Authorization header.
func (c Credential) Authorization() string { return c.header }

// BearerAuthorization is the login as a bearer token: a token as stored, a username and password
// as the base64 of user:password (the form some registries' user tokens take).
func (c Credential) BearerAuthorization() string { return "Bearer " + c.token }

// Login is c as the login it was made from: a basic credential's username and password, a bearer
// one's token. It exists for the one hand-over jkd makes of a login (a step's own client that
// opens the repository, worker/logins); never put it in a key, log line, event or file.
func (c Credential) Login() (Login, bool) {
	switch c.scheme {
	case "bearer":
		tok := strings.TrimSpace(strings.TrimPrefix(c.header, "Bearer "))
		return Login{Secret: tok}, tok != ""
	case "basic":
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(c.header, "Basic "))
		if err != nil {
			return Login{}, false
		}
		user, pass, ok := strings.Cut(string(raw), ":")
		if !ok || user == "" {
			return Login{}, false
		}
		return Login{Username: user, Secret: pass}, true
	}
	return Login{}, false
}

// String names the scheme only, so a credential printed by mistake leaks nothing.
func (c Credential) String() string { return "credential(" + c.scheme + ")" }

// GoString is String, for %#v.
func (c Credential) GoString() string { return c.String() }

// Store reads logins under its directory (<home>/creds).
type Store struct {
	Dir string
}

// ErrInsecure is a credential file other users can read.
var ErrInsecure = errors.New("readable by other users")

var safeName = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`) })

// Lookup finds the credential a download of rawURL needs: realm's login when it is bound to the
// URL's origin, else the URL host's. ok is false when there is none; err says why a file that
// exists was not used (unreadable, insecure, malformed), without its content.
func (s Store) Lookup(realm, rawURL string) (c Credential, ok bool, err error) {
	if s.Dir == "" {
		return Credential{}, false, nil
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return Credential{}, false, nil
	}
	origin := webreq.Origin(u)
	var errs []error
	if realm != "" && safeName().MatchString(realm) {
		c, ok, err := s.read(filepath.Join(s.Dir, "repo", realm), "", origin)
		if ok || err != nil {
			return c, ok, err
		}
	}
	host := strings.ReplaceAll(u.Host, ":", "_")
	if safeName().MatchString(host) {
		c, ok, err := s.read(filepath.Join(s.Dir, "host", host), "https://"+u.Host, origin)
		if ok {
			return c, true, nil
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	return Credential{}, false, errors.Join(errs...)
}

// Elsewhere is the origins realm's stored login is for, when it is stored and rawURL is at none of
// them: why a repository that refuses a request was sent no login. "" otherwise.
func (s Store) Elsewhere(realm, rawURL string) string {
	p, err := s.RepoPath(realm)
	u, uerr := url.Parse(rawURL)
	if err != nil || uerr != nil || OwnerOnly(p) != nil {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	first, _, _ := strings.Cut(string(b), "\n")
	head := strings.Fields(first)
	if len(head) < 2 {
		return ""
	}
	var origins []string
	for _, o := range head[1:] {
		at, err := url.Parse(o)
		if err != nil || at.Host == "" || webreq.Origin(at) == webreq.Origin(u) {
			return ""
		}
		origins = append(origins, webreq.Origin(at))
	}
	return strings.Join(origins, " and ")
}

// read parses one file; bound is the origin a file that names none is bound to ("" none).
func (s Store) read(path, bound, origin string) (Credential, bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Credential{}, false, nil
	}
	if err != nil {
		return Credential{}, false, fmt.Errorf("credential %s: %w", path, err)
	}
	if err := OwnerOnly(path); err != nil {
		return Credential{}, false, fmt.Errorf("credential %s: %w", path, err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return Credential{}, false, fmt.Errorf("credential %s: %w", path, err)
	}
	lines := strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	head := strings.Fields(lines[0])
	if len(head) == 0 {
		return Credential{}, false, fmt.Errorf("credential %s: no scheme on its first line", path)
	}
	scheme, origins := head[0], head[1:]
	if len(origins) > 0 && origins[len(origins)-1] == "keychain" {
		return Credential{}, false, fmt.Errorf("credential %s: its secret is in a keychain, which jkd does not read", path)
	}
	for i, o := range origins {
		if u, err := url.Parse(o); err == nil && u.Host != "" {
			origins[i] = webreq.Origin(u)
		}
	}
	if len(origins) == 0 && bound != "" {
		if u, err := url.Parse(bound); err == nil {
			origins = []string{webreq.Origin(u)}
		}
	}
	if !slices.Contains(origins, origin) {
		return Credential{}, false, nil // stored for another origin: never sent here
	}
	field := func(i int) string {
		if i < len(lines) {
			return strings.TrimRight(lines[i], "\r")
		}
		return ""
	}
	switch scheme {
	case "bearer":
		tok := strings.TrimSpace(field(1))
		if tok == "" {
			return Credential{}, false, fmt.Errorf("credential %s: no token", path)
		}
		return Credential{scheme: "bearer", header: "Bearer " + tok, token: tok}, true, nil
	case "basic":
		user, pass := field(1), field(2)
		if user == "" {
			return Credential{}, false, fmt.Errorf("credential %s: no username", path)
		}
		enc := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
		return Credential{scheme: "basic", header: "Basic " + enc, token: enc}, true, nil
	}
	return Credential{}, false, fmt.Errorf("credential %s: scheme %q (bearer or basic)", path, scheme)
}

// ---- writing logins (jk repo login / logout) ----

// Login is a credential to store: Username and a password (basic), or a token alone (bearer).
type Login struct {
	Username string
	Secret   string
}

// String names the scheme only.
func (l Login) String() string {
	if l.Username != "" {
		return "login(basic)"
	}
	return "login(bearer)"
}

// GoString is String, for %#v.
func (l Login) GoString() string { return l.String() }

// FromLogin is l as a request's credential (basic with a username, bearer without), for a login
// jkd did not read from its store (a pack's answer to creds/lookup); it is sent like any other,
// only to the origin it was found for.
func FromLogin(l Login) (Credential, error) {
	if strings.ContainsAny(l.Username, "\r\n") || strings.ContainsAny(l.Secret, "\r\n") {
		return Credential{}, errors.New("a username or secret holds a line break")
	}
	if l.Username != "" {
		enc := base64.StdEncoding.EncodeToString([]byte(l.Username + ":" + l.Secret))
		return Credential{scheme: "basic", header: "Basic " + enc, token: enc}, nil
	}
	tok := strings.TrimSpace(l.Secret)
	if tok == "" {
		return Credential{}, errors.New("no secret")
	}
	return Credential{scheme: "bearer", header: "Bearer " + tok, token: tok}, nil
}

// RepoPath is where realm's login lives; an error for a realm no file may be named after.
func (s Store) RepoPath(realm string) (string, error) {
	if s.Dir == "" {
		return "", errors.New("no credential directory")
	}
	if !safeName().MatchString(realm) {
		return "", fmt.Errorf("repository id %q: use letters, digits, '.', '_' and '-'", realm)
	}
	return filepath.Join(s.Dir, "repo", realm), nil
}

// Record is a login's file text, bound to the origins of urls (each scheme://host[:port]; at least
// one, http or https), as Lookup reads it.
func Record(l Login, urls []string) ([]byte, []string, error) {
	if strings.TrimSpace(l.Secret) == "" {
		return nil, nil, errors.New("no secret")
	}
	if strings.ContainsAny(l.Username, "\r\n") || strings.ContainsAny(l.Secret, "\r\n") {
		return nil, nil, errors.New("a username or secret holds a line break")
	}
	var origins []string
	for _, raw := range urls {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return nil, nil, fmt.Errorf("%q is not an http(s) URL", secrets.URLForMessage(raw))
		}
		if o := webreq.Origin(u); !slices.Contains(origins, o) {
			origins = append(origins, o)
		}
	}
	if len(origins) == 0 {
		return nil, nil, errors.New("a login is bound to at least one URL")
	}
	var b strings.Builder
	if l.Username != "" {
		b.WriteString("basic " + strings.Join(origins, " ") + "\n" + l.Username + "\n" + l.Secret + "\n")
	} else {
		b.WriteString("bearer " + strings.Join(origins, " ") + "\n" + strings.TrimSpace(l.Secret) + "\n")
	}
	return []byte(b.String()), origins, nil
}

// Remove deletes realm's login; it reports whether there was one.
func (s Store) Remove(realm string) (bool, error) {
	p, err := s.RepoPath(realm)
	if err != nil {
		return false, err
	}
	err = os.Remove(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Stored is a login as listed: its realm (or host), scheme and origins, never its secret.
type Stored struct {
	Kind    string   `json:"kind"` // repo or host
	Name    string   `json:"name"`
	Scheme  string   `json:"scheme"`
	Origins []string `json:"origins,omitempty"`
	// Problem is why Lookup would not use it (readable by others, malformed), or "".
	Problem string `json:"problem,omitempty"`
}

// List is every stored login, by kind then name; it reads only each file's first line.
func (s Store) List() ([]Stored, error) {
	var out []Stored
	for _, kind := range []string{"host", "repo"} {
		ents, err := os.ReadDir(filepath.Join(s.Dir, kind))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range ents {
			if e.IsDir() {
				continue
			}
			st := Stored{Kind: kind, Name: e.Name()}
			path := filepath.Join(s.Dir, kind, e.Name())
			if err := OwnerOnly(path); err != nil {
				st.Problem = err.Error()
			}
			b, err := os.ReadFile(path)
			if err != nil {
				st.Problem = err.Error()
			} else {
				first, _, _ := strings.Cut(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
				head := strings.Fields(first)
				if len(head) > 0 {
					st.Scheme, st.Origins = head[0], head[1:]
				}
				if st.Scheme != "basic" && st.Scheme != "bearer" && st.Problem == "" {
					st.Problem = "not a login jkd reads"
				}
			}
			out = append(out, st)
		}
	}
	return out, nil
}

// OwnerOnly is ErrInsecure, saying what to do, when a user other than its owner can read the file
// at path; on Windows, when its ACL lets another principal or someone else owns it (jk writes logins
// owner-only, but a file made by hand outside the user's profile inherits Authenticated Users' access
// from C:\). A file that is not there is no error.
func OwnerOnly(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return nil
	}
	if runtime.GOOS == "windows" {
		if err := osfile.OpenToOthers(path, osfile.ReadAccess|osfile.WriteAccess); err != nil {
			return fmt.Errorf("%w: %v (%s)", ErrInsecure, err, osfile.OwnerOnlyAdvice(path))
		}
		return nil
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%w (chmod 600 it)", ErrInsecure)
	}
	return nil
}
