package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// cutBench is jk release at a real git repository, with hooks, and a daemon whose jobs are the
// test's: on is called for each verb's job, and what the lock job writes it says it wrote.
type cutBench struct {
	*harness
	t        *testing.T
	dir, top string
	env      []string
	on       map[string]func() []protocol.FileWrite
	verbs    []string
}

const cutManifest = "name = \"app\"\nversion = \"1.2.0\"\n\n[workspace]\nmembers = [\"lib\"]\n"

func newCutBench(t *testing.T) *cutBench {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	home := t.TempDir()
	b := &cutBench{harness: newHarness(t, nil), t: t, dir: filepath.Join(t.TempDir(), "app"), on: map[string]func() []protocol.FileWrite{}}
	b.top = b.dir
	b.env = []string{"HOME=" + home, "XDG_CONFIG_HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "PATH=" + os.Getenv("PATH"),
		"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "TEMP=" + home, "TMP=" + home}
	b.c.environ = func() []string { return b.env }
	b.c.getwd = func() (string, error) { return b.dir, nil }
	b.d.submit = func(_ context.Context, req *rpc.Request, p protocol.SubmitParams) (any, error) {
		_ = req.Conn().Notify(context.Background(), protocol.MethodJobEvent, protocol.Stamp(&protocol.JobStarted{Origin: p.Origin, Verb: p.Verb, Dir: p.Dir}, 7, 1))
		b.verbs = append(b.verbs, p.Verb)
		out := protocol.JobOutcome{Job: 7, Status: protocol.JobSucceeded}
		if f := b.on[p.Verb]; f != nil {
			out.Wrote = f()
		}
		return out, nil
	}
	b.init(b.dir)
	return b
}

// init makes dir a repository holding a releasable project, committed.
func (b *cutBench) init(dir string) {
	b.t.Helper()
	for f, text := range map[string]string{
		"jk.toml": cutManifest, "lib/jk.toml": "name = \"lib\"\nversion = \"1.2.0\"\n",
		"jk-lock.toml": "lock = 1\n", "AGENTS.md": "wiring = 1\n", "src.txt": "code\n",
	} {
		b.put(filepath.Join(dir, f), text)
	}
	b.git(dir, "init", "-q", "-b", "main")
	for k, v := range map[string]string{"user.name": "Ada", "user.email": "ada@example.invalid", "commit.gpgsign": "false", "tag.gpgsign": "false", "core.autocrlf": "false"} {
		b.git(dir, "config", k, v)
	}
	b.git(dir, "add", "-A")
	b.git(dir, "commit", "-q", "-m", "Start")
}

func (b *cutBench) put(path, text string) {
	b.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		b.t.Fatal(err)
	}
}

func (b *cutBench) at(f string) string { return filepath.Join(b.dir, filepath.FromSlash(f)) }

func (b *cutBench) read(f string) string {
	b.t.Helper()
	data, err := os.ReadFile(b.at(f))
	if err != nil {
		return "(" + f + " is not there)"
	}
	return string(data)
}

func (b *cutBench) git(dir string, args ...string) string {
	b.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = dir, b.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		b.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimRight(string(out), "\n")
}

func (b *cutBench) hook(name, script string) {
	b.t.Helper()
	b.put(filepath.Join(b.top, ".git", "hooks", name), "#!/bin/sh\n"+script+"\n")
	if err := os.Chmod(filepath.Join(b.top, ".git", "hooks", name), 0o755); err != nil {
		b.t.Fatal(err)
	}
}

// writes is a lock job that writes files as jkd does, and says so.
func (b *cutBench) writes(files map[string]string) func() []protocol.FileWrite {
	return func() []protocol.FileWrite {
		var out []protocol.FileWrite
		for f, text := range files {
			path := f
			if !filepath.IsAbs(f) {
				path = b.at(f)
			}
			w := protocol.FileWrite{Path: path, After: byteSum([]byte(text))}
			if old, err := os.ReadFile(path); err == nil {
				w.Before = byteSum(old)
			}
			b.put(path, text)
			out = append(out, w)
		}
		return out
	}
}

var relock = map[string]string{"jk-lock.toml": "lock = 2\n", "AGENTS.md": "wiring = 2\n", "opencode.json": "{}\n"}

// release runs jk release --no-push and is its exit code and all it said, on one line.
func (b *cutBench) release(args ...string) (int, string) {
	b.t.Helper()
	b.out.b.Reset()
	b.err.b.Reset()
	code := b.run(append([]string{"--no-ansi", "release"}, args...)...)
	return code, strings.Join(strings.Fields(b.out.String()+b.err.String()), " ")
}

// asBefore fails the test unless the checkout is as it was at head: no tag, no commit, no change.
func (b *cutBench) asBefore(head, status string) {
	b.t.Helper()
	if now := b.git(b.dir, "rev-parse", "HEAD"); now != head {
		b.t.Errorf("HEAD moved: %s", b.git(b.dir, "log", "--oneline", "-3"))
	}
	if tags := b.git(b.dir, "tag", "--list"); tags != "" {
		b.t.Errorf("tags left: %q", tags)
	}
	if st := b.git(b.dir, "status", "--porcelain", "--untracked-files=all"); st != status {
		b.t.Errorf("git status:\n%s\nwant:\n%s", st, status)
	}
	if left, _ := filepath.Glob(filepath.Join(b.git(b.dir, "rev-parse", "--absolute-git-dir"), "jk-releases", "*")); len(left) > 0 {
		b.t.Errorf("records left: %v", left)
	}
}

func (b *cutBench) says(name, said string, want ...string) {
	b.t.Helper()
	for _, w := range want {
		if !strings.Contains(said, w) {
			b.t.Errorf("%s: no %q in:\n%s", name, w, said)
		}
	}
}

// The version commit holds what jk wrote and nothing else: work somebody staged or edited while
// the release ran is in the index and the tree as it was, and in no commit. --undo then drops the
// commit alone.
func TestReleaseCommitsOnlyItsOwnBytes(t *testing.T) {
	b := newCutBench(t)
	head := b.git(b.dir, "rev-parse", "HEAD")
	b.on["lock"] = func() []protocol.FileWrite {
		b.put(b.at("staged.txt"), "mine\n")
		b.git(b.dir, "add", "staged.txt")
		b.put(b.at("src.txt"), "edited\n")
		b.put(b.at(".mcp.json"), "{\"mine\": 1}\n")
		return b.writes(relock)()
	}
	code, said := b.release("--no-push")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, said)
	}
	if got := b.git(b.dir, "show", "--name-only", "--format=%s", "HEAD"); got != "Start 1.2.1\n\nAGENTS.md\njk-lock.toml\njk.toml\nlib/jk.toml\nopencode.json" {
		t.Errorf("the version commit holds:\n%s", got)
	}
	const mine = " M src.txt\nA  staged.txt\n?? .mcp.json"
	if st := b.git(b.dir, "status", "--porcelain"); st != mine {
		t.Errorf("git status:\n%s\nwant\n%s", st, mine)
	}
	if code, said := b.release("--undo"); code == 0 || !strings.Contains(said, "not the release's") {
		t.Errorf("an undo over somebody's changes: exit %d: %s", code, said)
	}
	b.git(b.dir, "stash", "-q", "-u")
	if code, said := b.release("--undo"); code != 0 {
		t.Fatalf("undo: exit %d: %s", code, said)
	}
	b.asBefore(head, "")
	b.git(b.dir, "stash", "pop", "-q", "--index")
	if st := b.git(b.dir, "status", "--porcelain"); st != mine {
		t.Errorf("after the undo:\n%s", st)
	}
}

// What changes during the build stops the release before its tag, and stays: an edit, a new file,
// a staged change, an edit of jk.toml, a commit.
func TestReleaseStopsAtAChangeMadeDuringTheBuild(t *testing.T) {
	for _, c := range []struct {
		name   string
		edit   func(b *cutBench)
		status string
		says   string
	}{
		{"an edit of the wiring", func(b *cutBench) { b.put(b.at("AGENTS.md"), "mine\n") }, " M AGENTS.md", "M AGENTS.md"},
		{"a new wiring file", func(b *cutBench) { b.put(b.at("opencode.json"), "mine\n") }, "?? opencode.json", "?? opencode.json"},
		{"a staged change", func(b *cutBench) { b.put(b.at("src.txt"), "mine\n"); b.git(b.dir, "add", "src.txt") }, "M  src.txt", "M src.txt"},
		{"an edit of jk.toml", func(b *cutBench) { b.put(b.at("jk.toml"), cutManifest+"# mine\n") }, " M jk.toml", "M jk.toml"},
		{"a commit", func(b *cutBench) { b.git(b.dir, "commit", "-q", "--allow-empty", "-m", "Mine") }, "", "HEAD moved during the build"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newCutBench(t)
			var now string
			b.on["install"] = func() []protocol.FileWrite {
				c.edit(b)
				now = b.read("jk.toml") + b.read("AGENTS.md") + b.read("opencode.json") + b.read("src.txt")
				return nil
			}
			b.on["lock"] = b.writes(relock)
			code, said := b.release("--no-push")
			if code != tui.ExitConfig {
				t.Errorf("exit %d", code)
			}
			b.says(c.name, said, c.says, "nothing was tagged or changed")
			b.asBefore(b.git(b.dir, "rev-parse", "HEAD"), c.status)
			if b.read("jk.toml")+b.read("AGENTS.md")+b.read("opencode.json")+b.read("src.txt") != now {
				t.Error("the edit was changed")
			}
		})
	}
}

// A step that fails takes back what jk wrote where it still is what jk wrote. What somebody edited
// since, or before jk's write of the same file, is left and named; what somebody staged stays.
func TestReleaseTakesBackOnlyItsOwnBytes(t *testing.T) {
	t.Run("the commit fails", func(t *testing.T) {
		b := newCutBench(t)
		head := b.git(b.dir, "rev-parse", "HEAD")
		b.on["lock"] = func() []protocol.FileWrite {
			b.put(b.at("staged.txt"), "mine\n")
			b.git(b.dir, "add", "staged.txt")
			return b.writes(relock)()
		}
		b.hook("pre-commit", "echo mine >> src.txt; echo mine >> AGENTS.md; echo no commits today >&2; exit 1")
		code, said := b.release("--no-push")
		if code != tui.ExitConfig {
			t.Errorf("exit %d", code)
		}
		b.says("a hook that refuses", said, "no commits today", "took back tag v1.2.0, jk.toml, lib/jk.toml", "jk-lock.toml", "opencode.json", "left as they are: AGENTS.md (edited since jk wrote it)")
		b.asBefore(head, " M AGENTS.md\n M src.txt\nA  staged.txt")
		if got := b.read("AGENTS.md"); got != "wiring = 2\nmine\n" {
			t.Errorf("AGENTS.md: %q", got)
		}
	})
	t.Run("an edit right before the relock's write", func(t *testing.T) {
		b := newCutBench(t)
		head := b.git(b.dir, "rev-parse", "HEAD")
		b.on["lock"] = func() []protocol.FileWrite {
			b.put(b.at("AGENTS.md"), "wiring = 1\nmine\n")
			return b.writes(map[string]string{"AGENTS.md": "wiring = 2\nmine\n", "jk-lock.toml": "lock = 2\n"})()
		}
		code, said := b.release("--no-push")
		if code == 0 {
			t.Error("the edit was committed")
		}
		b.says("an edit", said, "AGENTS.md was edited while the release ran", "left as they are: AGENTS.md")
		b.asBefore(head, " M AGENTS.md")
		if got := b.read("AGENTS.md"); got != "wiring = 2\nmine\n" {
			t.Errorf("AGENTS.md: %q", got)
		}
	})
	t.Run("git's index is locked", func(t *testing.T) {
		b := newCutBench(t)
		head := b.git(b.dir, "rev-parse", "HEAD")
		lock := filepath.Join(b.dir, ".git", "index.lock")
		b.on["lock"] = func() []protocol.FileWrite { b.put(lock, ""); return b.writes(relock)() }
		code, said := b.release("--no-push")
		if code == 0 {
			t.Error("it released")
		}
		b.says("a locked index", said, "index.lock", "took back tag v1.2.0", "AGENTS.md", "the checkout is as it was")
		if err := os.Remove(lock); err != nil {
			t.Error(err)
		}
		b.asBefore(head, "")
	})
	t.Run("the tag moved", func(t *testing.T) {
		b := newCutBench(t)
		b.hook("pre-commit", "git tag -f -a v1.2.0 -m theirs HEAD >/dev/null; exit 1")
		_, said := b.release("--no-push")
		b.says("a moved tag", said, "left as they are: tag v1.2.0 (it names something else now)")
		if got := b.git(b.dir, "for-each-ref", "--format=%(contents:subject)", "refs/tags"); got != "theirs" {
			t.Errorf("the tag: %q", got)
		}
	})
	t.Run("the relock fails", func(t *testing.T) {
		b := newCutBench(t)
		head := b.git(b.dir, "rev-parse", "HEAD")
		plain := b.d.submit
		b.d.submit = func(ctx context.Context, req *rpc.Request, p protocol.SubmitParams) (any, error) {
			out, err := plain(ctx, req, p)
			if o, ok := out.(protocol.JobOutcome); ok && p.Verb == "lock" {
				o.Status, o.ExitCode = protocol.JobFailed, 4
				out = o
			}
			return out, err
		}
		b.on["lock"] = b.writes(map[string]string{"AGENTS.md": "wiring = 2\n"})
		code, said := b.release("--no-push")
		if code != 4 {
			t.Errorf("exit %d", code)
		}
		b.says("a failed relock", said, "relocking failed", "took back tag v1.2.0, jk.toml, lib/jk.toml and AGENTS.md")
		b.asBefore(head, "")
	})
}

// The project's root can lie outside the checkout: a worktree nested in its own main checkout, and
// a member that is a repository of its own. The release is of the checkout it runs in; what the
// relock writes outside of it is named, and put back when the release fails.
func TestReleaseInACheckoutInsideAnotherProject(t *testing.T) {
	t.Run("a nested worktree", func(t *testing.T) {
		b := newCutBench(t)
		main := b.dir
		b.put(filepath.Join(main, ".git", "info", "exclude"), ".wt/\n")
		b.git(main, "worktree", "add", "-q", "-b", "side", filepath.Join(main, ".wt", "side"))
		b.dir = filepath.Join(main, ".wt", "side")
		b.on["lock"] = b.writes(relock)
		code, said := b.release("--no-push")
		if code != 0 {
			t.Fatalf("exit %d: %s", code, said)
		}
		if st := b.git(b.dir, "status", "--porcelain") + b.git(main, "status", "--porcelain"); st != "" {
			t.Errorf("changes left: %s", st)
		}
		if got := b.git(main, "log", "-1", "--format=%s", "main") + ", " + b.git(main, "log", "-1", "--format=%s", "side"); got != "Start, Start 1.2.1" {
			t.Errorf("commits: %s", got)
		}
	})
	t.Run("a member of its own repository", func(t *testing.T) {
		b := newCutBench(t)
		outer := b.dir
		b.dir = filepath.Join(outer, "own")
		b.init(b.dir)
		b.put(b.at("jk.toml"), "name = \"own\"\nversion = \"1.2.0\"\n")
		b.git(b.dir, "rm", "-q", "jk-lock.toml", "AGENTS.md", "lib/jk.toml")
		b.git(b.dir, "commit", "-q", "-am", "A member")
		b.top = b.dir
		head := b.git(b.dir, "rev-parse", "HEAD")
		lock := filepath.Join(outer, "jk-lock.toml")
		b.on["lock"] = b.writes(map[string]string{lock: "lock = 2\n"})
		b.hook("pre-commit", "exit 1")
		if code, said := b.release("--no-push"); code == 0 || !strings.Contains(said, "took back tag v1.2.0, jk.toml and "+lock) {
			t.Errorf("exit %d: %s", code, said)
		}
		b.asBefore(head, "")
		if got, _ := os.ReadFile(lock); string(got) != "lock = 1\n" {
			t.Errorf("the outer lock: %q", got)
		}
		b.hook("pre-commit", "exit 0")
		code, said := b.release("--no-push")
		if code != 0 {
			t.Fatalf("exit %d: %s", code, said)
		}
		b.says("a member", said, "changed outside this checkout", lock)
		if got := b.git(b.dir, "show", "--name-only", "--format=", "HEAD"); got != "jk.toml" {
			t.Errorf("the version commit holds %q", got)
		}
	})
}

// From the tag to the commit an interrupt, or several, takes the release back once the step under
// way ended: a git hook, the relock.
func TestReleaseInterruptedIsTakenBack(t *testing.T) {
	t.Run("in a hook", func(t *testing.T) {
		for _, presses := range []int{1, 2, 5} {
			b := newCutBench(t)
			head := b.git(b.dir, "rev-parse", "HEAD")
			b.on["lock"] = b.writes(relock)
			started := filepath.Join(t.TempDir(), "started")
			nap := "sleep 1"
			if presses > 1 && runtime.GOOS != "windows" {
				nap = "sleep 20" // the second press ends git, not the hook
			}
			b.hook("pre-commit", "touch '"+filepath.ToSlash(started)+"'; "+nap+" >/dev/null 2>&1")
			go func() {
				for range 400 {
					if _, err := os.Stat(started); err == nil {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
				for range presses {
					b.sigs <- syscall.SIGINT
					time.Sleep(20 * time.Millisecond)
				}
			}()
			start := time.Now()
			code, said := b.release("--no-push")
			if code != tui.ExitInterrupted || time.Since(start) > 15*time.Second {
				t.Errorf("%d presses: exit %d after %s", presses, code, time.Since(start))
			}
			b.says("an interrupt", said, "interrupted: taking the release of 1.2.0 back", "took back", "tag v1.2.0", "AGENTS.md")
			b.asBefore(head, "")
		}
	})
	t.Run("in the relock", func(t *testing.T) {
		b := newCutBench(t)
		head := b.git(b.dir, "rev-parse", "HEAD")
		b.on["lock"] = func() []protocol.FileWrite {
			for range 3 {
				b.sigs <- syscall.SIGINT
			}
			time.Sleep(200 * time.Millisecond) // the job ends in its own time, and writes yet
			return b.writes(relock)()
		}
		code, said := b.release("--no-push")
		if code != tui.ExitInterrupted {
			t.Errorf("exit %d", code)
		}
		b.says("an interrupt", said, "interrupted", "took back tag v1.2.0")
		b.asBefore(head, "")
		if len(b.d.cancels) != 1 {
			t.Errorf("cancels %v", b.d.cancels)
		}
	})
}

// A release that a kill or a power loss cut off is on record: jk release refuses and says what to
// do, and --undo puts back what jk wrote, whatever moment it was cut off at. An edit on top is
// refused, and kept.
func TestReleaseCutOffIsUndone(t *testing.T) {
	// cutOff is what stands after a release that was killed as its verb's job ran, or in its hook.
	cutOff := func(t *testing.T, hook bool) (*cutBench, string) {
		b := newCutBench(t)
		head := b.git(b.dir, "rev-parse", "HEAD")
		saved := filepath.Join(t.TempDir(), "saved")
		keep := func() {
			if err := os.CopyFS(saved, os.DirFS(b.dir)); err != nil {
				t.Error(err)
			}
		}
		b.on["lock"] = func() []protocol.FileWrite {
			if !hook {
				keep()
				return nil
			}
			return b.writes(relock)()
		}
		if hook {
			b.hook("commit-msg", "mkdir '"+filepath.ToSlash(saved)+"' && cp -R . '"+filepath.ToSlash(saved)+"'")
		}
		if code, said := b.release("--no-push"); code != 0 {
			t.Fatalf("exit %d: %s", code, said)
		}
		b.dir, b.top = saved, saved
		_ = os.Remove(b.at(".git/hooks/commit-msg"))
		return b, head
	}
	for _, hook := range []bool{false, true} {
		b, head := cutOff(t, hook)
		_ = os.Remove(b.at(".git/index.lock")) // git's own, of the commit that was killed
		_ = os.Remove(b.at(".git/HEAD.lock"))
		if !strings.Contains(b.read("jk.toml"), "1.2.1") || b.git(b.dir, "tag", "--list") != "v1.2.0" {
			t.Fatal("nothing was cut off: the test shows nothing")
		}
		if code, said := b.release("--no-push"); code == 0 || !strings.Contains(said, "cut off half way; run `jk release --undo`") {
			t.Errorf("a second release: exit %d: %s", code, said)
		}
		b.put(b.at("src.txt"), "mine\n")
		if code, said := b.release("--undo"); code == 0 || !strings.Contains(said, "M src.txt") || strings.Contains(said, "jk.toml") {
			t.Errorf("an undo over an edit: exit %d: %s", code, said)
		}
		b.git(b.dir, "checkout", "-q", "--", "src.txt")
		b.put(b.at("jk.toml"), b.read("jk.toml")+"# mine\n")
		if code, said := b.release("--undo"); code == 0 || !strings.Contains(said, "M jk.toml") {
			t.Errorf("an undo over an edit of jk.toml: exit %d: %s", code, said)
		}
		b.put(b.at("jk.toml"), strings.TrimSuffix(b.read("jk.toml"), "# mine\n"))
		if code, said := b.release("--undo", "--dry-run"); code != 0 || !strings.Contains(said, "put back the files it moved to 1.2.1") {
			t.Errorf("a dry run: exit %d: %s", code, said)
		}
		b.verbs = nil
		if code, said := b.release("--undo"); code != 0 {
			t.Errorf("undo: exit %d: %s", code, said)
		}
		b.asBefore(head, "")
		if !slices.Equal(b.verbs, []string{"uninstall"}) {
			t.Errorf("jobs %v", b.verbs)
		}
	}
}

// --undo touches what jk release made and nothing else: a tag somebody made at HEAD, a version
// commit somebody amended and a tag somebody moved are not its own.
func TestReleaseUndoTouchesOnlyJksRelease(t *testing.T) {
	b := newCutBench(t)
	b.git(b.dir, "tag", "v1.2.0")
	if code, said := b.release("--undo"); code == 0 || b.git(b.dir, "tag", "--list") != "v1.2.0" {
		t.Errorf("a tag made by hand: exit %d: %s", code, said)
	}
	b.git(b.dir, "tag", "-d", "v1.2.0")
	if code, said := b.release("--no-push"); code != 0 {
		t.Fatalf("exit %d: %s", code, said)
	}
	b.put(b.at("src.txt"), "mine\n")
	b.git(b.dir, "commit", "-q", "-a", "--amend", "--no-edit")
	head := b.git(b.dir, "rev-parse", "HEAD")
	if code, said := b.release("--undo"); code == 0 || b.git(b.dir, "rev-parse", "HEAD") != head {
		t.Errorf("an amended version commit: exit %d: %s", code, said)
	}
	b.git(b.dir, "reset", "-q", "--hard", "HEAD@{1}")
	b.git(b.dir, "tag", "-f", "v1.2.0", "HEAD")
	code, said := b.release("--undo")
	if code != 0 || !strings.Contains(said, "tag v1.2.0 left, as it names something else now") || b.git(b.dir, "tag", "--list") != "v1.2.0" {
		t.Errorf("a moved tag: exit %d: %s", code, said)
	}
	if got := b.git(b.dir, "log", "-1", "--format=%s") + b.git(b.dir, "status", "--porcelain"); got != "Start" {
		t.Errorf("after the undo: %q", got)
	}
}

// An undo that was cut off after it dropped the version commit is run again; a checkout of the
// released commit, with the version commit on its branch, is no release to take back.
func TestReleaseUndoIsRunAgain(t *testing.T) {
	b := newCutBench(t)
	head := b.git(b.dir, "rev-parse", "HEAD")
	if code, said := b.release("--no-push"); code != 0 {
		t.Fatalf("exit %d: %s", code, said)
	}
	b.git(b.dir, "checkout", "-q", "v1.2.0")
	if code, said := b.release("--undo"); code == 0 || b.git(b.dir, "tag", "--list") != "v1.2.0" {
		t.Errorf("at the tag: exit %d: %s", code, said)
	}
	b.git(b.dir, "checkout", "-q", "main")
	b.git(b.dir, "reset", "-q", "--hard", "HEAD^")
	if code, said := b.release("--undo"); code != 0 {
		t.Errorf("the version commit dropped: exit %d: %s", code, said)
	}
	b.asBefore(head, "")
}

// A linked jk.toml stays a link: the file it leads to moves, and is put back.
func TestReleaseWritesThroughALinkedManifest(t *testing.T) {
	b := newCutBench(t)
	b.put(b.at("real.toml"), cutManifest)
	if err := os.Remove(b.at("jk.toml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real.toml", b.at("jk.toml")); err != nil {
		t.Skip(err)
	}
	b.git(b.dir, "add", "-A")
	b.git(b.dir, "commit", "-q", "-m", "Linked")
	head := b.git(b.dir, "rev-parse", "HEAD")
	b.hook("pre-commit", "exit 1")
	if code, said := b.release("--no-push"); code == 0 {
		t.Errorf("it released: %s", said)
	}
	b.asBefore(head, "")
	b.hook("pre-commit", "exit 0")
	if code, said := b.release("--no-push"); code != 0 {
		t.Fatalf("exit %d: %s", code, said)
	}
	if to, err := os.Readlink(b.at("jk.toml")); err != nil || to != "real.toml" || !strings.Contains(b.read("real.toml"), "1.2.1") {
		t.Errorf("jk.toml leads to %q (%v)", to, err)
	}
}
