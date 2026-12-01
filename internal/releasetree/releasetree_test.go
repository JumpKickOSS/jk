package releasetree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestTag(t *testing.T) {
	for _, c := range []struct{ template, version, want string }{
		{"", "1.4.7", "v1.4.7"},
		{"release-{version}", "1.4.7", "release-1.4.7"},
		{"cache-v{version}", "2.0.0", "cache-v2.0.0"},
	} {
		if got := Tag(c.template, c.version); got != c.want {
			t.Errorf("Tag(%q, %q) = %q, want %q", c.template, c.version, got, c.want)
		}
	}
}

// git runs git in dir with no user or system configuration.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	home := t.TempDir()
	cmd.Env = append(os.Environ(), "HOME="+home, "XDG_CONFIG_HOME="+home, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Ada", "GIT_AUTHOR_EMAIL=ada@example.invalid", "GIT_COMMITTER_NAME=Ada",
		"GIT_COMMITTER_EMAIL=ada@example.invalid")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// checkout is a fresh repository at dir with one commit of jk.toml.
func checkout(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	git(t, dir, "config", "commit.gpgsign", "false")
	git(t, dir, "config", "tag.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(dir, "jk.toml"), []byte("name = \"app\"\nversion = \"1.0.0\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "jk.toml")
	git(t, dir, "commit", "-q", "-m", "Start")
	return dir
}

func TestDecideOutsideGit(t *testing.T) {
	dir := t.TempDir()
	if _, ok := findGit(dir); ok {
		t.Skip("the temporary directory is inside a git checkout")
	}
	ctx := context.Background()
	for _, c := range []struct {
		verb Verb
		want bool
	}{{Build, false}, {Publish, true}, {Cut, true}} {
		v := Decide(ctx, dir, "1.0.0", "", c.verb)
		if v.Release != c.want || v.Checkout != "" || v.Tag != "v1.0.0" {
			t.Errorf("verb %d outside git: %+v, want release %v", c.verb, v, c.want)
		}
		if r := v.PublishRefusal(ctx); r != "" {
			t.Errorf("verb %d outside git: refusal %q", c.verb, r)
		}
	}
}

func TestDecideInGit(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name    string
		setup   func(t *testing.T, dir string)
		verb    Verb
		version string
		tmpl    string
		release bool
		line    string
		refusal string
	}{
		{name: "no tag", verb: Build, version: "1.0.0",
			refusal: "HEAD carries no tag v1.0.0, so this is a snapshot; publish from a clean checkout of v1.0.0"},
		{name: "no tag, publish", verb: Publish, version: "1.0.0",
			refusal: "HEAD carries no tag v1.0.0, so this is a snapshot"},
		{name: "no tag, cut", verb: Cut, version: "1.0.0", release: true},
		{name: "lightweight tag", setup: func(t *testing.T, d string) { git(t, d, "tag", "v1.0.0") },
			verb: Build, version: "1.0.0", release: true, line: "Release 1.0.0 (tag v1.0.0)"},
		{name: "annotated tag", setup: func(t *testing.T, d string) { git(t, d, "tag", "-a", "v1.0.0", "-m", "Release") },
			verb: Publish, version: "1.0.0", release: true, line: "Release 1.0.0 (tag v1.0.0)"},
		{name: "packed annotated tag", setup: func(t *testing.T, d string) {
			git(t, d, "tag", "-a", "v1.0.0", "-m", "Release")
			git(t, d, "pack-refs", "--all")
		}, verb: Build, version: "1.0.0", release: true, line: "Release 1.0.0 (tag v1.0.0)"},
		{name: "template", setup: func(t *testing.T, d string) { git(t, d, "tag", "app-v1.0.0") },
			verb: Build, version: "1.0.0", tmpl: "app-v{version}", release: true, line: "Release 1.0.0 (tag app-v1.0.0)"},
		{name: "tag of another version", setup: func(t *testing.T, d string) { git(t, d, "tag", "v0.9.0") },
			verb: Build, version: "1.0.0",
			refusal: "HEAD carries v0.9.0, not v1.0.0, so this is a snapshot; publish from a clean checkout of v1.0.0"},
		{name: "tag on an older commit", setup: func(t *testing.T, d string) {
			git(t, d, "tag", "v1.0.0")
			git(t, d, "commit", "-q", "--allow-empty", "-m", "Next")
		}, verb: Build, version: "1.0.0", refusal: "HEAD carries no tag v1.0.0"},
		{name: "untracked file at the tag", setup: func(t *testing.T, d string) {
			git(t, d, "tag", "v1.0.0")
			if err := os.WriteFile(filepath.Join(d, "notes.txt"), []byte("wip"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, verb: Build, version: "1.0.0",
			line:    "HEAD is v1.0.0 but the tree differs from it, so this build is a snapshot",
			refusal: "HEAD is v1.0.0 but the tree differs from it, so this build is a snapshot; commit or stash, then publish"},
		{name: "no version declared", setup: func(t *testing.T, d string) { git(t, d, "tag", "v1.0.0") },
			verb: Build, refusal: "declares no version"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := checkout(t)
			if c.setup != nil {
				c.setup(t, dir)
			}
			v := Decide(ctx, dir, c.version, c.tmpl, c.verb)
			if v.Release != c.release || v.Line != c.line || v.Checkout == "" {
				t.Fatalf("Decide = %+v, want release %v line %q", v, c.release, c.line)
			}
			r := v.PublishRefusal(ctx)
			if (c.refusal == "") != (r == "") || !strings.Contains(r, c.refusal) {
				t.Fatalf("PublishRefusal = %q, want %q", r, c.refusal)
			}
		})
	}
}

// A linked worktree (.git a file naming its git directory, refs in the common one) and a member
// below the checkout's top read the same tag.
func TestDecideWorktreeAndMember(t *testing.T) {
	ctx := context.Background()
	dir := checkout(t)
	git(t, dir, "tag", "v1.0.0")
	wt := filepath.Join(t.TempDir(), "wt")
	git(t, dir, "worktree", "add", "-q", "--detach", wt, "v1.0.0")
	if v := Decide(ctx, wt, "1.0.0", "", Build); !v.Release {
		t.Fatalf("a worktree at the tag: %+v", v)
	}
	sub := filepath.Join(dir, "lib")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if v := Decide(ctx, sub, "1.0.0", "", Build); !v.Release || v.Checkout != dir {
		t.Fatalf("a member directory at the tag (an empty directory is no change): %+v", v)
	}
}
