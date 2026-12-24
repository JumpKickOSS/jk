package releasetree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
		{name: "tags of another version, listed in columns and colours", setup: func(t *testing.T, d string) {
			git(t, d, "tag", "v0.9.0")
			git(t, d, "tag", "v0.9.1")
			git(t, d, "config", "column.ui", "always")
			git(t, d, "config", "color.ui", "always")
			git(t, d, "config", "tag.sort", "-refname")
		}, verb: Build, version: "1.0.0", refusal: "HEAD carries v0.9.0, not v1.0.0, so"},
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
		{name: "untracked file git status is told not to show", setup: func(t *testing.T, d string) {
			git(t, d, "tag", "v1.0.0")
			git(t, d, "config", "status.showUntrackedFiles", "no")
			if err := os.WriteFile(filepath.Join(d, "notes.txt"), []byte("wip"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, verb: Publish, version: "1.0.0",
			line:    "HEAD is v1.0.0 but the tree differs from it, so this build is a snapshot",
			refusal: "commit or stash, then publish"},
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

// Committed reads the commit itself, so what git status leaves out (an ignored file, one told to be
// assumed unchanged) is told apart from the file HEAD holds, in a directory below the checkout's
// top and in a linked worktree too.
func TestCommitted(t *testing.T) {
	ctx := context.Background()
	dir := checkout(t)
	put := func(file, text string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return file
	}
	is := func(name, file string, want bool) {
		t.Helper()
		if err := Committed(ctx, file); (err == nil) != want || err != nil && !errors.Is(err, ErrNotHeld) {
			t.Errorf("%s: Committed = %v, want held %v", name, err, want)
		}
	}
	lock := put(filepath.Join(dir, "ws", "a.lock"), "a = 1\nb = 2\n")
	is("untracked", lock, false)
	put(filepath.Join(dir, ".gitignore"), "a.lock\n")
	git(t, dir, "add", ".gitignore")
	git(t, dir, "commit", "-q", "-m", "Ignore")
	is("ignored", lock, false)
	git(t, dir, "add", "-f", "ws/a.lock")
	is("staged alone", lock, false)
	git(t, dir, "commit", "-q", "-m", "Lock")
	is("committed, below the top", lock, true)
	wt := filepath.Join(t.TempDir(), "wt")
	git(t, dir, "worktree", "add", "-q", "--detach", wt, "HEAD")
	is("a linked worktree", filepath.Join(wt, "ws", "a.lock"), true)
	put(lock, "a = 1\r\nb = 2\r\n")
	is("CRLF line ends", lock, true)
	git(t, dir, "update-index", "--assume-unchanged", "ws/a.lock")
	put(lock, "a = 1\nb = 3\n")
	is("edited, git told to assume it unchanged", lock, false)
	is("missing", filepath.Join(dir, "ws", "gone.lock"), false)

	fresh := t.TempDir()
	git(t, fresh, "init", "-q")
	is("a checkout with no commit", put(filepath.Join(fresh, "a.lock"), "a = 1\n"), false)
}

// HEAD's copy is read through the filter git checks the file out with. A filter that fails, or that
// this machine does not have, answers with git's own words, never that the file is held, though
// the bytes the commit stores are the ones on disk.
func TestCommittedThroughAFilter(t *testing.T) {
	if _, err := exec.LookPath("tr"); err != nil {
		t.Skip("no tr")
	}
	ctx := context.Background()
	dir := checkout(t)
	lock := filepath.Join(dir, "a.lock")
	put := func(file, text string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git(t, dir, "config", "filter.up.clean", "tr a-z A-Z")
	git(t, dir, "config", "filter.up.smudge", "tr A-Z a-z")
	put(filepath.Join(dir, ".gitattributes"), "a.lock filter=up\n")
	put(lock, "a = 1\n")
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "Lock")
	if raw := git(t, dir, "cat-file", "blob", "HEAD:a.lock"); raw != "A = 1" {
		t.Fatalf("the filter did not run: %q", raw)
	}
	if err := Committed(ctx, lock); err != nil {
		t.Errorf("behind a filter: %v", err)
	}
	put(lock, "a = 2\n")
	if err := Committed(ctx, lock); !errors.Is(err, ErrNotHeld) {
		t.Errorf("edited behind a filter: %v", err)
	}
	put(lock, "A = 1\n") // what the commit stores, as a checkout without the filter holds it
	for _, broken := range [][]string{{"filter.up.smudge", "false"}, {"--remove-section", "filter.up"}} {
		git(t, dir, append([]string{"config"}, broken...)...)
		if err := Committed(ctx, lock); err == nil || errors.Is(err, ErrNotHeld) || !strings.Contains(err.Error(), "smudge filter up failed") {
			t.Errorf("git config %v: %v, want git's reason", broken, err)
		}
	}
}

// A filter that does not end, or that leaves behind a child holding git's output open, holds nothing
// past the limit: the first is an error that says so, the second git's own answer.
func TestAFilterThatHangsEndsAtTheLimit(t *testing.T) {
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("no sleep")
	}
	limit, drain := gitLimit, gitDrain
	t.Cleanup(func() { gitLimit, gitDrain = limit, drain })
	ctx := context.Background()
	for _, c := range []struct {
		name, smudge string
		limit        time.Duration
		says         string
	}{
		{"a filter that hangs", "sleep 40; cat", time.Second, "did not end within 1s"},
		{"a filter whose child hangs", "sleep 40 | cat", time.Second, "did not end within 1s"},
		{"a filter that leaves a child behind", "sh -c 'sleep 40 >&2 & cat'", 20 * time.Second, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := checkout(t)
			lock := filepath.Join(dir, "a.lock")
			for f, text := range map[string]string{filepath.Join(dir, ".gitattributes"): "a.lock filter=slow\n", lock: "a = 1\n"} {
				if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			git(t, dir, "config", "filter.slow.clean", "cat")
			git(t, dir, "add", "-A")
			git(t, dir, "commit", "-q", "-m", "Lock")
			git(t, dir, "config", "filter.slow.smudge", c.smudge)
			gitLimit, gitDrain = c.limit, 300*time.Millisecond
			start := time.Now()
			err := Committed(ctx, lock)
			if took := time.Since(start); took > 15*time.Second {
				t.Errorf("it took %s", took)
			}
			switch {
			case c.says == "" && err != nil:
				t.Errorf("%v, want the file held", err)
			case c.says != "" && (err == nil || errors.Is(err, ErrNotHeld) || !strings.Contains(err.Error(), c.says)):
				t.Errorf("%v, want %q", err, c.says)
			}
		})
	}
}

// A linked lock is held where the commit holds the link and, in the same checkout, its file.
func TestCommittedThroughALink(t *testing.T) {
	ctx := context.Background()
	dir := checkout(t)
	outside := filepath.Join(t.TempDir(), "o.lock")
	put := func(file, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(outside, "a = 1\n")
	put(filepath.Join(dir, "shared", "s.lock"), "a = 1\n")
	link := func(to, at string) string {
		t.Helper()
		if err := os.Symlink(to, filepath.Join(dir, at)); err != nil {
			t.Skipf("no symlinks here: %v", err)
		}
		return filepath.Join(dir, at)
	}
	in, abs, out := link("shared/s.lock", "in.lock"), link(filepath.Join(dir, "shared", "s.lock"), "abs.lock"), link(outside, "out.lock")
	link("shared", "dir")
	loop := link("loop.lock", "loop.lock")
	if err := Committed(ctx, in); !errors.Is(err, ErrNotHeld) {
		t.Errorf("an uncommitted link: %v", err)
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "Links")
	for name, c := range map[string]struct {
		file string
		held bool
	}{"into the tree": {in, true}, "in a linked directory": {filepath.Join(dir, "dir", "s.lock"), true},
		"absolute": {abs, false}, "out of the tree": {out, false}, "a loop": {loop, false}} {
		if err := Committed(ctx, c.file); (err == nil) != c.held {
			t.Errorf("a link %s: %v, want held %v", name, err, c.held)
		}
	}
	put(filepath.Join(dir, "shared", "s.lock"), "a = 2\n")
	if err := Committed(ctx, in); !errors.Is(err, ErrNotHeld) {
		t.Errorf("a link to an edited file: %v", err)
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
