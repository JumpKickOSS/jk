package creds

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/proc"
)

// Forge logins: a token for a git forge's API and its HTTPS git remotes, by host. They live
// beside the repository logins, one owner-only file per host, as the Java engine kept them
// (shared/client-io TokenStore):
//
//	<home>/creds/forge/<host>     the token itself (a file that holds "keychain <backend> <item>"
//	                              points at an OS keychain, which jkd does not read)
//
// A token is found, first match wins, in JK_<KIND>_TOKEN, the forge's own variables (GH_TOKEN,
// GITHUB_TOKEN, GITLAB_TOKEN, …), the forge's own CLI (gh auth token, glab auth token), then the
// store: the Java engine's order (ForgeAuth.resolveSilently).

// Forge is a kind of git forge.
type Forge struct {
	ID, Display string
	// DefaultHost is the public instance; "" when a host must be named (Gitea, Forgejo).
	DefaultHost string
	// CLI is the forge's own command that prints its token; nil when none.
	CLI []string
	// Env is the forge's own token variables, in precedence order.
	Env []string
}

// JkEnv is jk's own override variable for the forge, JK_<KIND>_TOKEN.
func (f Forge) JkEnv() string { return "JK_" + strings.ToUpper(f.ID) + "_TOKEN" }

// Forges is every forge jk logs in to, in the order a status lists them.
var Forges = []Forge{
	{ID: "github", Display: "GitHub", DefaultHost: "github.com", CLI: []string{"gh", "auth", "token"}, Env: []string{"GH_TOKEN", "GITHUB_TOKEN"}},
	{ID: "gitlab", Display: "GitLab", DefaultHost: "gitlab.com", CLI: []string{"glab", "auth", "token"}, Env: []string{"GITLAB_TOKEN"}},
	{ID: "gitea", Display: "Gitea/Forgejo", Env: []string{"GITEA_TOKEN", "FORGEJO_TOKEN"}},
	{ID: "bitbucket", Display: "Bitbucket", DefaultHost: "bitbucket.org", Env: []string{"BITBUCKET_TOKEN"}},
}

// ForgeByID is the forge with this id, or an error naming the ones there are.
func ForgeByID(id string) (Forge, error) {
	for _, f := range Forges {
		if strings.EqualFold(f.ID, id) {
			return f, nil
		}
	}
	return Forge{}, fmt.Errorf("unknown provider '%s'; use github, gitlab, gitea (Forgejo, Codeberg) or bitbucket", id)
}

// ForgeHost is the host a login is for: host (a URL's scheme and path dropped), else the forge's
// public instance; an error when the forge has none.
func ForgeHost(f Forge, host string) (string, error) {
	h := strings.TrimSpace(host)
	if _, rest, ok := strings.Cut(h, "://"); ok {
		h = rest
	}
	h, _, _ = strings.Cut(h, "/")
	if h == "" {
		h = f.DefaultHost
	}
	if h == "" {
		return "", fmt.Errorf("%s has no default host: pass --host", f.Display)
	}
	return strings.ToLower(h), nil
}

// Token sources, as a status names them.
const (
	SourceJkEnv     = "jk_env"
	SourceNativeEnv = "native_env"
	SourceNativeCLI = "native_cli"
	SourceStore     = "store"
)

// ForgeToken is a token found for a forge host, and where it came from.
type ForgeToken struct {
	token  string
	Source string
	// Var is the variable it came from (Source jk_env or native_env); "" otherwise.
	Var string
}

// Token is the secret.
func (t ForgeToken) Token() string { return t.token }

// String names the source only, so a token printed by mistake leaks nothing.
func (t ForgeToken) String() string { return "forge-token(" + t.Source + ")" }

// GoString is String, for %#v.
func (t ForgeToken) GoString() string { return t.String() }

// ForgeStore reads and writes forge logins under its directory (<home>/creds/forge).
type ForgeStore struct {
	Dir string
	// Env is the caller's environment (KEY=value): the only one Resolve reads, the PATH a forge's
	// own CLI is found on and the environment it runs with. The process's own is never read.
	Env []string
	// CLIToken runs a forge's own token command and returns what it printed; nil runs it (two
	// seconds at most) unless Env's JK_FORGE_CLI is "0", and a func returning "" disables it. The
	// forge's CLI reads its own login (an OS keychain), not jk's home: tests turn it off.
	CLIToken func(argv []string) string
}

// getenv is Env's value of key ("" when unset); the last setting wins, and on Windows names
// match without regard to case.
func (s ForgeStore) getenv(key string) string {
	for i := len(s.Env) - 1; i >= 0; i-- {
		k, v, ok := strings.Cut(s.Env[i], "=")
		if ok && (k == key || runtime.GOOS == "windows" && strings.EqualFold(k, key)) {
			return v
		}
	}
	return ""
}

// ForgeCLIEnv set to "0" keeps Resolve from asking a forge's own CLI (gh, glab) for its token.
const ForgeCLIEnv = "JK_FORGE_CLI"

// ForgeDir is the forge store's directory under a jk home's creds directory.
func ForgeDir(credsDir string) string { return filepath.Join(credsDir, "forge") }

func (s ForgeStore) path(host string) string { return filepath.Join(s.Dir, sanitizeHost(host)) }

// sanitizeHost is the Java engine's file name for a host: letters, digits, dots and hyphens
// kept (lower-cased), every other character an underscore.
func sanitizeHost(host string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(host) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// Resolve finds the token for f at host without prompting; ok is false when none is configured.
func (s ForgeStore) Resolve(f Forge, host string) (t ForgeToken, ok bool, err error) {
	getenv := s.getenv
	if v := strings.TrimSpace(getenv(f.JkEnv())); v != "" {
		return ForgeToken{token: v, Source: SourceJkEnv, Var: f.JkEnv()}, true, nil
	}
	for _, name := range f.Env {
		if v := strings.TrimSpace(getenv(name)); v != "" {
			return ForgeToken{token: v, Source: SourceNativeEnv, Var: name}, true, nil
		}
	}
	if len(f.CLI) > 0 && host == f.DefaultHost && (s.CLIToken != nil || getenv(ForgeCLIEnv) != "0") {
		run := s.CLIToken
		if run == nil {
			run = s.runTokenCLI
		}
		if v := strings.TrimSpace(run(f.CLI)); v != "" {
			return ForgeToken{token: v, Source: SourceNativeCLI}, true, nil
		}
	}
	tok, ok, err := s.Read(host)
	if err != nil || !ok {
		return ForgeToken{}, false, err
	}
	return ForgeToken{token: tok, Source: SourceStore}, true, nil
}

// runTokenCLI runs a forge CLI's token command, found on Env's PATH and run with Env, best
// effort: "" when it is not there, fails or takes more than two seconds.
func (s ForgeStore) runTokenCLI(argv []string) string {
	exe := ""
	for _, d := range filepath.SplitList(s.getenv("PATH")) {
		if d == "" || !filepath.IsAbs(d) {
			continue
		}
		if p, err := exec.LookPath(filepath.Join(d, argv[0])); err == nil {
			exe = p
			break
		}
	}
	if exe == "" {
		return ""
	}
	cmd := proc.Command(exe, argv[1:]...)
	cmd.Env = s.Env
	cmd.Stdin = nil
	done := make(chan struct{})
	var out []byte
	go func() {
		out, _ = cmd.Output()
		close(done)
	}()
	select {
	case <-done:
		return strings.TrimSpace(string(out))
	case <-time.After(2 * time.Second):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		return ""
	}
}

// ErrKeychain is a stored login whose token an OS keychain holds: jkd reads none yet.
var ErrKeychain = errors.New("the token is in an OS keychain, which this jk does not read: run jk auth login again")

// Read is the stored token for host; ok is false when none is stored. A file another user can
// read is refused, as the repository logins are.
func (s ForgeStore) Read(host string) (string, bool, error) {
	p := s.path(host)
	st, err := os.Stat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0 {
		return "", false, fmt.Errorf("forge login %s: %w (chmod 600 it)", p, ErrInsecure)
	}
	if err := othersMayRead(p); err != nil {
		return "", false, fmt.Errorf("forge login %s: %w: %v (%s)", p, ErrInsecure, err, osfile.OwnerOnlyAdvice(p))
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", false, err
	}
	tok := strings.TrimSpace(string(b))
	if strings.HasPrefix(tok, "keychain ") {
		return "", false, fmt.Errorf("%s: %w", p, ErrKeychain)
	}
	return tok, tok != "", nil
}

// Path is where the login for host is stored (for a writer that makes it owner-only).
func (s ForgeStore) Path(host string) string { return s.path(host) }

// Clear removes the stored login for host; false when there was none.
func (s ForgeStore) Clear(host string) (bool, error) {
	err := os.Remove(s.path(host))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Hosts is every host with a stored login, sorted.
func (s ForgeStore) Hosts() ([]string, error) {
	ents, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if e.Type().IsRegular() {
			out = append(out, e.Name())
		}
	}
	slices.Sort(out)
	return out, nil
}
