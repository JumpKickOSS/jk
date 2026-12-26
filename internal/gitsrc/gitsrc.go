// Package gitsrc fetches projects a member builds from source out of git repositories: a bare
// mirror per repository and one tree per commit, under jkd's cache, by the system git.
//
// jk passes git no credentials and none of the account's git configuration: the system and
// global configuration files are off (GIT_CONFIG_NOSYSTEM, GIT_CONFIG_GLOBAL), so no credential
// helper runs; no prompt is shown (GIT_TERMINAL_PROMPT=0); and every GIT_* variable of the
// caller's is dropped. What git's transports find by themselves still applies: ssh reads the
// account's ~/.ssh and talks to the agent at SSH_AUTH_SOCK, and the HTTP transport reads
// ~/.netrc. A URL that carries a user name and password is refused (CheckURL).
//
// A tree is laid down from git's objects themselves (ls-tree and cat-file), not by a checkout or
// an archive: no attribute, filter, hook or end-of-line conversion of the repository applies, and
// no entry writes outside the tree (tree.go). Fetches check every object (fsckObjects).
package gitsrc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/secrets"
)

// Ref is the reference a manifest names: a tag, a branch or a commit (rev).
type Ref struct {
	Kind string // "tag", "branch" or "rev"
	Name string
}

// ParseRef reads "tag:<name>", "branch:<name>" or "rev:<commit>".
func ParseRef(s string) (Ref, error) {
	kind, name, ok := strings.Cut(s, ":")
	if !ok || name == "" || kind != "tag" && kind != "branch" && kind != "rev" {
		return Ref{}, fmt.Errorf("git reference %q: want tag:<name>, branch:<name> or rev:<commit>", s)
	}
	if strings.HasPrefix(name, "-") {
		return Ref{}, fmt.Errorf("git reference %q: a name does not start with '-'", s)
	}
	if kind == "rev" && !hexRE.MatchString(name) {
		return Ref{}, fmt.Errorf("git reference %q: a rev is a commit id (hex)", s)
	}
	return Ref{Kind: kind, Name: name}, nil
}

func (r Ref) String() string { return r.Kind + ":" + r.Name }

// spec is what git rev-parse reads for the reference, in a mirror.
func (r Ref) spec() string {
	switch r.Kind {
	case "tag":
		return "refs/tags/" + r.Name + "^{commit}"
	case "branch":
		return "refs/heads/" + r.Name + "^{commit}"
	}
	return r.Name + "^{commit}"
}

var (
	hexRE    = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
	commitRE = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
)

// IsCommit reports whether s is a full commit id (SHA-1 or SHA-256).
func IsCommit(s string) bool { return commitRE.MatchString(s) }

// Store is the git cache under one directory: <Dir>/db/<hash of the URL> (bare mirrors) and
// <Dir>/co/<hash of the URL>/<commit> (trees, each with <commit>.complete beside it: the tree as
// it was laid down, which every later use checks the directory against). <path>.used beside a mirror
// or a tree says when it was last used (use.go), which the cache's retention goes by.
type Store struct {
	Dir string
	// Git is the program; "" is "git" on PATH.
	Git string

	mu sync.Mutex
	// held is, by tree directory, what its last full check saw (held.go): a later use whose
	// stamps all hold stats the tree, without reading its record or listing its folders.
	held map[string]*heldTree
}

// Fetched is a commit's tree on disk.
type Fetched struct {
	// Commit is the full commit id; Tree is its tree's id (git's digest of the files).
	Commit, Tree string
	// Dir is the tree's directory. A build writes nothing into it; a change made there is found
	// on the next Checkout, which refuses it.
	Dir string
	// Submodules are the tree's submodules, as slash paths: jk fetches none, so each is an empty
	// folder in Dir.
	Submodules []string
}

// CheckURL refuses what jk does not fetch as a git URL, with an error that does not repeat it: a
// path (relative to nothing a person sees: git would read it against jkd's own directory), a
// file:// URL that is not absolute, a query or fragment (where a token travels), a password, or an
// HTTP URL with any user (a token as the user name). A credential belongs to git's own sources (an
// SSH agent, ~/.ssh, ~/.netrc), never to jk.toml, the lock or jk's output.
func CheckURL(raw string) error {
	if strings.HasPrefix(raw, "-") {
		return errors.New("a git URL does not start with '-'")
	}
	if strings.ContainsAny(raw, "?#") {
		return errors.New("the git URL has a query or fragment ('?' or '#'), where a token travels: jk.toml holds none; write the repository's URL alone")
	}
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		host, _, scp := strings.Cut(raw, ":")
		if !scp || strings.ContainsAny(host, "/\\") || len(host) == 1 || strings.EqualFold(host, "file") {
			return errors.New("the git URL is a path, not a URL, and jkd would read it against its own directory: a project beside this one is a path dependency (lib = { path = \"../lib\" }), and a local repository is an absolute file:// URL (file:///…)")
		}
		return nil // scp-like (user@host:path): a user there is an SSH login name
	}
	if strings.EqualFold(scheme, "file") {
		if !strings.HasPrefix(rest, "/") {
			return errors.New("a local repository is an absolute file:// URL (file:///…), not a relative one")
		}
		return nil
	}
	host := rest
	if i := strings.IndexByte(host, '/'); i >= 0 {
		host = host[:i]
	}
	at := strings.LastIndex(host, "@")
	if at < 0 {
		return nil
	}
	_, _, password := strings.Cut(host[:at], ":")
	if password || strings.HasPrefix(strings.ToLower(scheme), "http") {
		return errors.New("the git URL carries a credential (a user or password before '@'): jk.toml holds none; remove it and let git's credential source supply it (an SSH agent, ~/.ssh or ~/.netrc)")
	}
	return nil
}

// canonicalURL is url as one repository is spelled once: scheme and host in lower case, no
// trailing slash, a file URL's path cleaned. What mirrors and trees are keyed on.
func canonicalURL(url string) string {
	url = strings.TrimSpace(url)
	scheme, rest, ok := strings.Cut(url, "://")
	if !ok {
		host, p, _ := strings.Cut(url, ":")
		return strings.ToLower(host) + ":" + strings.TrimRight(p, "/")
	}
	scheme = strings.ToLower(scheme)
	if scheme == "file" {
		return "file://" + path.Clean(rest)
	}
	host, p, _ := strings.Cut(rest, "/")
	if at := strings.LastIndex(host, "@"); at >= 0 {
		host = host[:at+1] + strings.ToLower(host[at+1:])
	} else {
		host = strings.ToLower(host)
	}
	return scheme + "://" + host + "/" + strings.TrimRight(p, "/")
}

// Resolve fetches url into its mirror and answers the commit ref names there now. Git runs in
// env (the job's; nil is jkd's own) as Env leaves it. A rev no branch or tag reaches is fetched by
// its id, which needs the full id and a server that gives one (most do).
func (s *Store) Resolve(ctx context.Context, env []string, url string, ref Ref) (string, error) {
	if err := CheckURL(url); err != nil {
		return "", err
	}
	key := urlKey(url)
	unlock, err := s.lock(ctx, key)
	if err != nil {
		return "", err
	}
	defer unlock()
	db, err := s.mirror(ctx, env, key)
	if err != nil {
		return "", err
	}
	if err := s.fetch(ctx, env, db, url); err != nil {
		return "", err
	}
	used(db)
	out, err := s.git(ctx, env, db, "rev-parse", "--verify", "--quiet", "--end-of-options", ref.spec())
	if err == nil {
		return strings.TrimSpace(out), nil
	}
	if ref.Kind != "rev" {
		return "", fmt.Errorf("git %s: %s names no commit there", url, ref)
	}
	if !IsCommit(ref.Name) {
		return "", fmt.Errorf("git %s: %s: no branch or tag there reaches it; write the full commit id, which jk fetches by id", url, ref)
	}
	if err := s.fetchID(ctx, env, db, url, ref.Name); err != nil {
		return "", fmt.Errorf("git %s: %s: no branch or tag there reaches it, and fetching it by id failed: %v", url, ref, err)
	}
	return ref.Name, nil
}

// Checkout lays commit's tree of url down under the store, once, and answers it; a later call
// checks the directory against the tree as it was laid down, and refuses it changed. With offline
// set nothing is fetched: a commit the mirror lacks is an error saying so. A commit the mirror
// lacks online is fetched (by its id when no branch or tag reaches it).
func (s *Store) Checkout(ctx context.Context, env []string, url, commit string, offline bool) (Fetched, error) {
	if err := CheckURL(url); err != nil {
		return Fetched{}, err
	}
	if !IsCommit(commit) {
		return Fetched{}, fmt.Errorf("git %s: %q is no full commit id", url, commit)
	}
	key := urlKey(url)
	unlock, err := s.lock(ctx, key)
	if err != nil {
		return Fetched{}, err
	}
	defer unlock()
	dir := filepath.Join(s.Dir, "co", key, commit)
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		_ = os.Remove(recordPath(dir)) // the tree deleted: laid down again below
	}
	if m := s.holds(dir); m != nil {
		used(dir)
		return m.fetched(commit, dir), nil
	}
	if m, err := readManifest(dir); err == nil {
		if err := m.verify(dir); err != nil {
			return Fetched{}, fmt.Errorf("git %s: commit %s, laid down at %s, was changed there: %v; jk builds no changed copy: delete %s and the next build lays it down again", url, commit, dir, err, dir)
		}
		s.remember(dir, m)
		used(dir)
		return m.fetched(commit, dir), nil
	}
	db := filepath.Join(s.Dir, "db", key)
	if !s.exists(db) || !s.has(ctx, env, db, commit) {
		if offline {
			return Fetched{}, fmt.Errorf("git %s: commit %s is not on this machine, and the job is offline: run it once online", url, commit)
		}
		if db, err = s.mirror(ctx, env, key); err != nil {
			return Fetched{}, err
		}
		if err := s.fetch(ctx, env, db, url); err != nil {
			return Fetched{}, err
		}
		if !s.has(ctx, env, db, commit) {
			if err := s.fetchID(ctx, env, db, url, commit); err != nil || !s.has(ctx, env, db, commit) {
				return Fetched{}, fmt.Errorf("git %s: no commit %s there (a history rewritten under the lock?); jk update moves the lock to what the reference names now", url, commit)
			}
		}
	}
	tree, err := s.git(ctx, env, db, "rev-parse", "--verify", "--end-of-options", commit+"^{tree}")
	if err != nil {
		return Fetched{}, err
	}
	used(db)
	m, err := s.lay(ctx, env, db, commit, dir)
	if err != nil {
		return Fetched{}, fmt.Errorf("git %s: commit %s: %w", url, commit, err)
	}
	m.Tree = strings.TrimSpace(tree)
	if err := m.write(dir); err != nil {
		return Fetched{}, err
	}
	used(dir)
	return m.fetched(commit, dir), nil
}

// lock holds key's repository (its mirror and trees) for the caller, against every other job and
// every other process on the store, until the caller runs the answer. A caller that waits for it
// gives up when ctx ends.
func (s *Store) lock(ctx context.Context, key string) (func(), error) {
	dir := filepath.Join(s.Dir, "lock")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return cas.LockFileContext(ctx, filepath.Join(dir, key))
}

func (s *Store) exists(db string) bool {
	_, err := os.Stat(filepath.Join(db, "HEAD"))
	return err == nil
}

// mirror is key's bare mirror, made if absent; the caller holds key's lock.
func (s *Store) mirror(ctx context.Context, env []string, key string) (string, error) {
	db := filepath.Join(s.Dir, "db", key)
	if s.exists(db) {
		return db, nil
	}
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		return "", err
	}
	_ = os.RemoveAll(db)
	if _, err := s.git(ctx, env, "", "init", "--quiet", "--bare", db); err != nil {
		return "", err
	}
	return db, nil
}

// fetchFlags check every object a fetch brings (a malformed tree, a .git entry, a symlink out of
// the tree are refused there), keep git from pruning what a pin names, and have it give up on an
// HTTP server that sends nothing for two minutes. A server at work on a large repository sends a
// few bytes every five seconds.
var fetchFlags = []string{"-c", "fetch.fsckObjects=true", "-c", "transfer.fsckObjects=true", "-c", "gc.auto=0",
	"-c", "http.lowSpeedLimit=1", "-c", "http.lowSpeedTime=120"}

func (s *Store) fetch(ctx context.Context, env []string, db, url string) error {
	args := append(slices.Clone(fetchFlags), "fetch", "--quiet", "--prune", "--no-tags", "--end-of-options", url,
		"+refs/heads/*:refs/heads/*", "+refs/tags/*:refs/tags/*")
	if _, err := s.git(ctx, env, db, args...); err != nil {
		return fmt.Errorf("git fetch %s: %w", url, err)
	}
	return nil
}

// fetchID fetches commit by its id and keeps it under refs/jk/, so no later fetch prunes it.
func (s *Store) fetchID(ctx context.Context, env []string, db, url, commit string) error {
	args := append(slices.Clone(fetchFlags), "fetch", "--quiet", "--no-tags", "--end-of-options", url, commit)
	if _, err := s.git(ctx, env, db, args...); err != nil {
		return err
	}
	_, err := s.git(ctx, env, db, "update-ref", "refs/jk/"+commit, commit)
	return err
}

func (s *Store) has(ctx context.Context, env []string, db, commit string) bool {
	_, err := s.git(ctx, env, db, "cat-file", "-e", "--end-of-options", commit+"^{commit}")
	return err == nil
}

func (s *Store) git(ctx context.Context, env []string, db string, args ...string) (string, error) {
	cmd := s.command(ctx, env, db, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := proc.RunGroup(cmd); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return stdout.String(), nil
}

// command is git with args on the mirror db, for proc.StartGroup or RunGroup: git fetches by helper
// processes (git-remote-https, ssh, index-pack), and the end of ctx ends them all.
func (s *Store) command(ctx context.Context, env []string, db string, args ...string) *exec.Cmd {
	prog := s.Git
	if prog == "" {
		prog = "git"
	}
	if db != "" {
		args = append([]string{"--git-dir", db}, args...)
	}
	cmd := proc.CommandContext(ctx, prog, args...)
	cmd.Env = Env(env)
	return cmd
}

// Env is base (nil: this process's) as git runs in it here: the account's configuration files
// and prompts off, no credential helper, none of jk's own secrets, and no variable of the caller's
// that would move what git reads or where it writes.
func Env(base []string) []string {
	if base == nil {
		base = os.Environ()
	}
	out := make([]string, 0, len(base)+4)
	for _, kv := range secrets.WithoutOwn(base, nil) {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(strings.ToUpper(name), "GIT_") {
			continue
		}
		out = append(out, kv)
	}
	if runtime.GOOS == "windows" {
		// ssh asks on the console, which nobody sees (internal/proc, console.go): it fails instead.
		out = append(out, "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	}
	return append(out, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", "LC_ALL=C")
}

// urlKey names a repository's directories: its URL's hash.
func urlKey(url string) string {
	sum := sha256.Sum256([]byte(canonicalURL(url)))
	return hex.EncodeToString(sum[:12])
}
