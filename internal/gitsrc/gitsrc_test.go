package gitsrc

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// repo makes a git repository in a temporary directory with the system git and none of the
// account's configuration, and answers its directory, file:// URL and a git runner.
func repo(t *testing.T) (string, string, func(args ...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH")
	}
	dir := t.TempDir()
	home := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(Env(nil), "HOME="+home)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	return dir, fileURL(dir), git
}

func write(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestResolveAndCheckout(t *testing.T) {
	dir, u, git := repo(t)
	write(t, filepath.Join(dir, "jk.toml"), "name = \"lib\"\n")
	write(t, filepath.Join(dir, "sub", "a.txt"), "one\n")
	git("add", ".")
	git("commit", "-q", "-m", "one")
	git("tag", "v1")
	first := git("rev-parse", "HEAD")
	write(t, filepath.Join(dir, "sub", "a.txt"), "two\n")
	git("commit", "-q", "-am", "two")
	second := git("rev-parse", "HEAD")

	s := &Store{Dir: t.TempDir()}
	ctx := context.Background()
	cases := []struct {
		ref, want, err string
	}{
		{"tag:v1", first, ""},
		{"branch:main", second, ""},
		{"rev:" + first[:10], first, ""},
		{"tag:v9", "", "names no commit there"},
		{"branch:nope", "", "names no commit there"},
	}
	for _, tc := range cases {
		t.Run(tc.ref, func(t *testing.T) {
			ref, err := ParseRef(tc.ref)
			if err != nil {
				t.Fatal(err)
			}
			got, err := s.Resolve(ctx, nil, u, ref)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("Resolve(%s) = %q, %v; want an error containing %q", tc.ref, got, err, tc.err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("Resolve(%s) = %q, %v; want %s", tc.ref, got, err, tc.want)
			}
		})
	}

	f, err := s.Checkout(ctx, nil, u, first, false)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(f.Dir, "sub", "a.txt")); err != nil || string(b) != "one\n" {
		t.Fatalf("checkout of %s: a.txt = %q, %v", first, b, err)
	}
	if want := git("rev-parse", first+"^{tree}"); f.Tree != want {
		t.Errorf("tree %s, want %s", f.Tree, want)
	}
	// Laid down once: a second checkout, offline, finds it.
	again, err := s.Checkout(ctx, nil, u, first, true)
	if err != nil || !reflect.DeepEqual(again, f) {
		t.Fatalf("second checkout %+v, %v; want %+v", again, err, f)
	}
	// A commit the mirror lacks is fetched online and refused offline.
	write(t, filepath.Join(dir, "sub", "a.txt"), "three\n")
	git("commit", "-q", "-am", "three")
	third := git("rev-parse", "HEAD")
	if _, err := s.Checkout(ctx, nil, u, third, true); err == nil || !strings.Contains(err.Error(), protocol.OnlineOnce) {
		t.Fatalf("offline checkout of a commit the mirror lacks: %v", err)
	}
	if f, err := s.Checkout(ctx, nil, u, third, false); err != nil || f.Commit != third {
		t.Fatalf("online checkout of a new commit: %+v, %v", f, err)
	}
	if _, err := s.Checkout(ctx, nil, u, strings.Repeat("ab", 20), false); err == nil || !strings.Contains(err.Error(), "no commit") {
		t.Fatalf("checkout of a commit nowhere: %v", err)
	}
}

func TestParseRef(t *testing.T) {
	for _, tc := range []struct{ in, err string }{
		{"tag:v1.0.0", ""}, {"branch:release/2", ""}, {"rev:0123abc", ""},
		{"v1", "want tag:"}, {"tag:", "want tag:"}, {"head:x", "want tag:"}, {"tag:-x", "does not start"}, {"rev:main", "commit id"},
	} {
		_, err := ParseRef(tc.in)
		if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("ParseRef(%q) = %v, want %q", tc.in, err, tc.err)
		}
	}
}

func TestEnvDropsTheCallersGit(t *testing.T) {
	got := Env([]string{"PATH=/bin", "GIT_DIR=/x", "git_work_tree=/y", "HOME=/h", "GIT_CONFIG_GLOBAL=/home/me/.gitconfig", "JK_CACHE_KEY_SEED=fake-seed"})
	for _, kv := range got {
		if kv == "GIT_DIR=/x" || kv == "git_work_tree=/y" || kv == "JK_CACHE_KEY_SEED=fake-seed" || kv == "GIT_CONFIG_GLOBAL=/home/me/.gitconfig" {
			t.Errorf("Env kept %s", kv)
		}
	}
	for _, want := range []string{"PATH=/bin", "HOME=/h", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0"} {
		if !slices.Contains(got, want) {
			t.Errorf("Env lacks %s: %v", want, got)
		}
	}
}

// TestCheckURL: a git URL is a URL with a scheme or an scp-like host:path, never a path (relative
// paths would resolve against jkd's directory), and carries no credential, query or fragment;
// the error never repeats the URL.
func TestCheckURL(t *testing.T) {
	for _, c := range []struct{ url, err string }{
		{"https://example.com/r.git", ""},
		{"ssh://git@example.com/r.git", ""},
		{"git@example.com:org/r.git", ""},
		{"file:///srv/r", ""},
		{"../../../gattr", "a path"},
		{"lib", "a path"},
		{"/srv/r", "a path"},
		{`C:\repos\r`, "a path"},
		{"file://../r", "absolute file:// URL"},
		{"file:r", "a path"},
		{"https://example.com/r.git?access_token=SECRET", "query"},
		{"https://example.com/r.git#SECRET", "query"},
		{"https://user:SECRET@example.com/r.git", "credential"},
		{"https://SECRET@example.com/r.git", "credential"},
		{"-oProxyCommand=x", "'-'"},
	} {
		err := CheckURL(c.url)
		if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Errorf("CheckURL(%q) = %v, want %q", c.url, err, c.err)
		}
		if err != nil && strings.Contains(err.Error(), "SECRET") {
			t.Errorf("CheckURL(%q) repeats it: %v", c.url, err)
		}
	}
}

// TestURLKey: the mirror is keyed on the canonical URL: case of scheme and host, trailing
// slashes and a file URL's spelling do not make a second mirror.
func TestURLKey(t *testing.T) {
	same := [][2]string{
		{"https://Example.COM/r.git", "https://example.com/r.git"},
		{"HTTPS://example.com/r.git/", "https://example.com/r.git"},
		{"file:///srv/x/../r", "file:///srv/r"},
	}
	for _, p := range same {
		if urlKey(p[0]) != urlKey(p[1]) {
			t.Errorf("urlKey(%q) != urlKey(%q)", p[0], p[1])
		}
	}
	if urlKey("https://example.com/a.git") == urlKey("https://example.com/b.git") {
		t.Errorf("two repositories share a key")
	}
}

// fileURL is the file:// URL of an absolute directory (file:///C:/... on Windows).
func fileURL(dir string) string {
	p := filepath.ToSlash(dir)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// TestCheckoutBounds: a tree past the bounds of entries or bytes is refused before anything is
// laid down, naming the bound; a tree within them is laid down.
func TestCheckoutBounds(t *testing.T) {
	dir, u, git := repo(t)
	for i := range 5 {
		write(t, filepath.Join(dir, "d", strings.Repeat("f", i+1)), strings.Repeat("x", 10))
	}
	git("add", ".")
	git("commit", "-q", "-m", "one")
	commit := git("rev-parse", "HEAD")
	defer func(e int, b int64) { maxEntries, maxBytes = e, b }(maxEntries, maxBytes)
	for _, c := range []struct {
		entries int
		bytes   int64
		err     string
	}{
		{4, 1 << 20, "more than 4 entries"},
		{100, 49, "more than 49 bytes"},
		{5, 50, ""},
	} {
		maxEntries, maxBytes = c.entries, c.bytes
		s := &Store{Dir: t.TempDir()}
		f, err := s.Checkout(context.Background(), nil, u, commit, false)
		if c.err == "" {
			if err != nil {
				t.Fatalf("Checkout within the bounds: %v", err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.err) {
			t.Fatalf("Checkout with %d entries, %d bytes at most = %v, %v; want %q", c.entries, c.bytes, f, err, c.err)
		}
		if co, _ := filepath.Glob(filepath.Join(s.Dir, "co", "*", "*")); len(co) > 0 {
			t.Errorf("a refused tree left %v", co)
		}
	}
}
