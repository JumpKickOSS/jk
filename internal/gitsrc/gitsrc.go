// Package gitsrc fetches projects a member builds from source out of git repositories: a bare
// mirror per repository and one read-only tree per commit, under jkd's cache, by the system git.
//
// jk passes git no credentials and none of the account's git configuration: the system and
// global configuration files are off (GIT_CONFIG_NOSYSTEM, GIT_CONFIG_GLOBAL), no prompt is
// shown (GIT_TERMINAL_PROMPT=0), and every GIT_* variable of the caller's that would move what a
// command reads or where it writes is dropped. A repository that needs a login is reached as the
// transport reaches it on its own (an SSH agent the caller runs), or not at all.
package gitsrc

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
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
// <Dir>/co/<hash of the URL>/<commit> (trees).
type Store struct {
	Dir string
	// Git is the program; "" is "git" on PATH.
	Git string

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// Fetched is a commit's tree on disk.
type Fetched struct {
	// Commit is the full commit id; Tree is its tree's id (git's digest of the files).
	Commit, Tree string
	// Dir is the tree's directory (read only by convention: a build writes nothing into it).
	Dir string
}

// Resolve fetches url into its mirror and answers the commit ref names there now. Git runs in
// env (the job's; nil is jkd's own) as Env leaves it.
func (s *Store) Resolve(ctx context.Context, env []string, url string, ref Ref) (string, error) {
	db, unlock, err := s.mirror(ctx, env, url, true)
	if err != nil {
		return "", err
	}
	defer unlock()
	out, err := s.git(ctx, env, db, "rev-parse", "--verify", "--quiet", "--end-of-options", ref.spec())
	if err != nil {
		return "", fmt.Errorf("git %s: %s names no commit there", url, ref)
	}
	return strings.TrimSpace(out), nil
}

// Checkout lays commit's tree of url down under the store (once; a later call finds it) and
// answers it. With offline set nothing is fetched: a commit the mirror lacks is an error saying
// so. A commit the mirror lacks online is fetched first.
func (s *Store) Checkout(ctx context.Context, env []string, url, commit string, offline bool) (Fetched, error) {
	if !IsCommit(commit) {
		return Fetched{}, fmt.Errorf("git %s: %q is no full commit id", url, commit)
	}
	key := urlKey(url)
	dir := filepath.Join(s.Dir, "co", key, commit)
	if b, err := os.ReadFile(dir + ".complete"); err == nil {
		return Fetched{Commit: commit, Tree: strings.TrimSpace(string(b)), Dir: dir}, nil
	}
	db, unlock, err := s.mirror(ctx, env, url, false)
	if err != nil && !offline {
		return Fetched{}, err
	}
	if err == nil {
		defer unlock()
	}
	if err != nil || !s.has(ctx, env, db, commit) {
		if offline {
			return Fetched{}, fmt.Errorf("git %s: commit %s is not on this machine, and the job is offline: run it once online", url, commit)
		}
		if err := s.fetch(ctx, env, db, url); err != nil {
			return Fetched{}, err
		}
		if !s.has(ctx, env, db, commit) {
			return Fetched{}, fmt.Errorf("git %s: no commit %s there (a history rewritten under the lock?); jk update moves the lock to what the reference names now", url, commit)
		}
	}
	tree, err := s.git(ctx, env, db, "rev-parse", "--verify", "--end-of-options", commit+"^{tree}")
	if err != nil {
		return Fetched{}, err
	}
	tree = strings.TrimSpace(tree)
	if err := s.extract(ctx, env, db, commit, dir); err != nil {
		return Fetched{}, err
	}
	if err := os.WriteFile(dir+".complete", []byte(tree+"\n"), 0o644); err != nil {
		return Fetched{}, err
	}
	return Fetched{Commit: commit, Tree: tree, Dir: dir}, nil
}

// mirror is url's bare mirror, made (and, with fetch, fetched) under its lock, which the caller
// releases.
func (s *Store) mirror(ctx context.Context, env []string, url string, fetch bool) (string, func(), error) {
	key := urlKey(url)
	s.mu.Lock()
	if s.locks == nil {
		s.locks = map[string]*sync.Mutex{}
	}
	l := s.locks[key]
	if l == nil {
		l = &sync.Mutex{}
		s.locks[key] = l
	}
	s.mu.Unlock()
	l.Lock()
	db := filepath.Join(s.Dir, "db", key)
	if _, err := os.Stat(filepath.Join(db, "HEAD")); err != nil {
		if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
			l.Unlock()
			return "", nil, err
		}
		_ = os.RemoveAll(db)
		if _, err := s.git(ctx, env, "", "init", "--quiet", "--bare", db); err != nil {
			l.Unlock()
			return "", nil, err
		}
		fetch = true
	}
	if fetch {
		if err := s.fetch(ctx, env, db, url); err != nil {
			l.Unlock()
			return "", nil, err
		}
	}
	return db, l.Unlock, nil
}

func (s *Store) fetch(ctx context.Context, env []string, db, url string) error {
	_, err := s.git(ctx, env, db, "fetch", "--quiet", "--prune", "--no-tags", "--end-of-options", url,
		"+refs/heads/*:refs/heads/*", "+refs/tags/*:refs/tags/*")
	if err != nil {
		return fmt.Errorf("git fetch %s: %w", url, err)
	}
	return nil
}

func (s *Store) has(ctx context.Context, env []string, db, commit string) bool {
	_, err := s.git(ctx, env, db, "cat-file", "-e", "--end-of-options", commit+"^{commit}")
	return err == nil
}

// extract writes commit's files to dir from git archive's tar stream (no worktree, no checkout
// hooks, no filters), in a scratch directory renamed into place.
func (s *Store) extract(ctx context.Context, env []string, db, commit, dir string) error {
	tmp := dir + ".partial"
	_ = os.RemoveAll(tmp)
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return err
	}
	cmd := s.command(ctx, env, db, "archive", "--format=tar", "--end-of-options", commit)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	rerr := untar(out, tmp)
	_, _ = io.Copy(io.Discard, out)
	if werr := cmd.Wait(); werr != nil {
		return fmt.Errorf("git archive %s: %v: %s", commit, werr, strings.TrimSpace(stderr.String()))
	}
	if rerr != nil {
		return rerr
	}
	_ = os.RemoveAll(dir)
	return os.Rename(tmp, dir)
}

// untar writes a tar stream's regular files, directories and links under dir; a name that
// would leave dir is refused.
func untar(r io.Reader, dir string) error {
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(h.Name)
		if name == "." || name == "pax_global_header" {
			continue
		}
		if path.IsAbs(name) || name == ".." || strings.HasPrefix(name, "../") {
			return fmt.Errorf("git archive: %s leaves the tree", h.Name)
		}
		p := filepath.Join(dir, filepath.FromSlash(name))
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if h.Mode&0o111 != 0 {
				mode = 0o755
			}
			f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			_, cerr := io.Copy(f, tr)
			if err := f.Close(); cerr == nil {
				cerr = err
			}
			if cerr != nil {
				return cerr
			}
		case tar.TypeSymlink:
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(h.Linkname, p); err != nil {
				return err
			}
		}
	}
}

func (s *Store) git(ctx context.Context, env []string, db string, args ...string) (string, error) {
	cmd := s.command(ctx, env, db, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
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

func (s *Store) command(ctx context.Context, env []string, db string, args ...string) *exec.Cmd {
	prog := s.Git
	if prog == "" {
		prog = "git"
	}
	if db != "" {
		args = append([]string{"--git-dir", db}, args...)
	}
	cmd := exec.CommandContext(ctx, prog, args...)
	cmd.Env = Env(env)
	return cmd
}

// Env is base (nil: this process's) as git runs in it here: the account's configuration files
// and prompts off, and no variable of the caller's that would move what git reads or where it
// writes.
func Env(base []string) []string {
	if base == nil {
		base = os.Environ()
	}
	out := make([]string, 0, len(base)+4)
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(strings.ToUpper(name), "GIT_") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", "LC_ALL=C")
}

// urlKey names a repository's directories: its URL's hash.
func urlKey(url string) string {
	sum := sha256.Sum256([]byte(strings.TrimSuffix(strings.TrimSpace(url), "/")))
	return hex.EncodeToString(sum[:12])
}
