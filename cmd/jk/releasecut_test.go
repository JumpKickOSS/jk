package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// cutBench is jk release at a real git repository, with hooks, and a daemon whose jobs are the
// test's: on is called for each verb's job, and what the lock job writes it says it wrote.
type cutBench struct {
	home string // the person's, whose git settings change what git prints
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
	b := &cutBench{harness: newHarness(t, nil), t: t, home: home, dir: filepath.Join(t.TempDir(), "app"), on: map[string]func() []protocol.FileWrite{}}
	b.top = b.dir
	b.env = []string{"HOME=" + home, "XDG_CONFIG_HOME=" + home, "GIT_CONFIG_NOSYSTEM=1", "PATH=" + os.Getenv("PATH"),
		"SYSTEMROOT=" + os.Getenv("SYSTEMROOT"), "TEMP=" + home, "TMP=" + home}
	// Settings a person has that change what git prints, and commits it signs: jk reads git all the
	// same.
	b.put(filepath.Join(home, ".gitconfig"), `[log]
	showSignature = true
	decorate = full
	date = relative
[color]
	ui = always
[column]
	ui = always
[core]
	quotePath = true
	abbrev = 5
[status]
	branch = true
	short = true
	showStash = true
[diff]
	external = false
	noprefix = true
	autoRefreshIndex = false
[branch]
	sort = -committerdate
[tag]
	sort = -version:refname
`)
	b.c.environ = func() []string { return b.env }
	b.c.windows = runtime.GOOS == "windows" // where no interrupt ends git by force
	b.c.getwd = func() (string, error) { return b.dir, nil }
	b.d.submit = func(_ context.Context, req *rpc.Request, p protocol.SubmitParams) (any, error) {
		_ = req.Conn().Notify(context.Background(), protocol.MethodJobEvent, protocol.Stamp(&protocol.JobStarted{Origin: p.Origin, Verb: p.Verb, Dir: p.Dir}, 7, 1))
		b.verbs = append(b.verbs, p.Verb)
		if p.Verb == "publish" {
			_ = req.Conn().Notify(context.Background(), protocol.MethodJobEvent, protocol.Stamp(&protocol.Plan{Members: []protocol.PlanMember{{Member: ".",
				Steps: []protocol.PlanStep{{Step: "x", Kind: "x:publish", Stage: "publish", Label: "publish app:1.2.0 to https://repo.example/"}}}}}, 7, 2))
		}
		out := protocol.JobOutcome{Job: 7, Status: protocol.JobSucceeded}
		if f := b.on[p.Verb]; f != nil {
			out.Wrote = f()
		}
		return out, nil
	}
	b.init(b.dir)
	if !b.c.windows { // no shell script stands in for gpg.exe
		b.signs()
	}
	return b
}

// signs has git sign every commit and tag with a program that says something of each it checks.
func (b *cutBench) signs() {
	b.t.Helper()
	gpg := filepath.Join(b.t.TempDir(), "gpg")
	b.put(gpg, `#!/bin/sh
cat >/dev/null
case "$*" in *--verify*) echo 'gpg: Signature made today' >&2; echo '[GNUPG:] ERRSIG 1 1 1 1 1 9'; exit 1;; esac
printf '\n[GNUPG:] SIG_CREATED D\n' >&2
printf -- '-----BEGIN PGP SIGNATURE-----\n\nabc\n-----END PGP SIGNATURE-----\n'
`)
	if err := os.Chmod(gpg, 0o755); err != nil {
		b.t.Fatal(err)
	}
	b.git(b.dir, "config", "gpg.program", gpg)
	b.git(b.dir, "config", "commit.gpgsign", "true")
	b.git(b.dir, "config", "--unset", "tag.gpgsign")
	b.git(b.dir, "config", "--file", filepath.Join(b.home, ".gitconfig"), "tag.gpgsign", "true") // jk's tags alone
	b.git(b.dir, "commit", "-q", "--amend", "--no-edit")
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
	cmd.Dir, cmd.Env = dir, append(slices.Clip(b.env), "GIT_CONFIG_GLOBAL="+os.DevNull)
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
	if left, _ := filepath.Glob(filepath.Join(b.git(b.dir, "rev-parse", "--absolute-git-dir"), "jk-releases", "*.json")); len(left) > 0 {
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
		b.says("a moved tag", said, "left as they are: tag v1.2.0 (it is not the one jk made)")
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
		lock := filepath.Join(osfile.RealPath(outer), "jk-lock.toml") // as jk names it: no 8.3 name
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
			var pressed atomic.Int64
			go func() {
				for { // however long a busy machine takes to come to the hook
					if _, err := os.Stat(started); err == nil {
						break
					}
					if t.Context().Err() != nil {
						return // the release ended without it
					}
					time.Sleep(10 * time.Millisecond)
				}
				pressed.Store(time.Now().UnixMilli())
				for range presses {
					b.sigs <- syscall.SIGINT
					time.Sleep(20 * time.Millisecond)
				}
			}()
			code, said := b.release("--no-push")
			took := time.Since(time.UnixMilli(pressed.Load()))
			if code != tui.ExitInterrupted || runtime.GOOS != "windows" && took > 15*time.Second {
				t.Errorf("%d presses: exit %d, %s after the first", presses, code, took)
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
			// All but the running release's lock, which Windows lets nobody read, and which a killed
			// release leaves unheld.
			src := os.DirFS(b.dir)
			err := fs.WalkDir(src, ".", func(p string, d fs.DirEntry, err error) error {
				switch {
				case err != nil:
					return err
				case d.IsDir():
					return os.MkdirAll(filepath.Join(saved, p), 0o755)
				case p == ".git/jk-releases/lock":
					return nil
				}
				text, err := fs.ReadFile(src, p)
				if err != nil {
					return err
				}
				fi, err := d.Info()
				if err != nil {
					return err
				}
				return os.WriteFile(filepath.Join(saved, p), text, fi.Mode().Perm())
			})
			if err != nil {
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
			b.hook("commit-msg", "mkdir '"+filepath.ToSlash(saved)+"' && { cp -R . '"+filepath.ToSlash(saved)+"' || true; }")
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

// again is another jk in the same checkout, with the same daemon.
func (b *cutBench) again() *cutBench {
	o := *b
	o.harness = newHarness(b.t, nil)
	o.c.environ, o.c.getwd, o.d.submit = b.c.environ, b.c.getwd, b.d.submit
	return &o
}

// remote gives the checkout an origin that has its main branch.
func (b *cutBench) remote() string {
	b.t.Helper()
	bare := filepath.Join(b.t.TempDir(), "remote.git")
	b.git(filepath.Dir(bare), "init", "-q", "--bare", "-b", "main", bare)
	b.git(b.dir, "remote", "add", "origin", bare)
	b.git(b.dir, "push", "-q", "-u", "origin", "main")
	return bare
}

// before runs script, with $GIT the real git, right before jk's git gets an argument like arg.
func (b *cutBench) before(arg, script string) {
	b.t.Helper()
	if runtime.GOOS == "windows" {
		b.t.Skip("no shell script stands in for git.exe")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		b.t.Fatal(err)
	}
	bin := b.t.TempDir()
	b.put(filepath.Join(bin, "git"), "#!/bin/sh\nGIT='"+git+"'\ncase \" $* \" in *\" "+arg+" \"*)\ncd '"+b.dir+"'\n"+script+"\n;; esac\nexec \"$GIT\" \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		b.t.Fatal(err)
	}
	b.t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func (b *cutBench) records() string {
	return filepath.Join(b.git(b.dir, "rev-parse", "--absolute-git-dir"), "jk-releases")
}

// While a release runs, a second one and an undo in its checkout say so and touch nothing.
func TestReleaseRunsAloneInItsCheckout(t *testing.T) {
	b := newCutBench(t)
	asked := false
	busy := func() {
		if asked {
			return // by a second release, which should not have come this far
		}
		asked = true
		defer func() { asked = false }()
		for _, args := range [][]string{{"--no-push"}, {"--undo"}, {"--undo", "--dry-run"}, {"--dry-run"}} {
			code, said := b.again().release(args...)
			if want := "a release is running here (pid " + strconv.Itoa(os.Getpid()) + ")"; code == 0 || !strings.Contains(said, want) {
				t.Errorf("jk release %v meanwhile: exit %d: %s", args, code, said)
			}
		}
	}
	b.on["install"] = func() []protocol.FileWrite { busy(); return nil }
	b.on["lock"] = func() []protocol.FileWrite { busy(); return b.writes(relock)() }
	if code, said := b.release("--no-push"); code != 0 {
		t.Fatalf("exit %d: %s", code, said)
	}
	if got := b.git(b.dir, "tag", "--list") + b.git(b.dir, "status", "--porcelain"); got != "v1.2.0" {
		t.Errorf("after the release: %q", got)
	}
	if code, said := b.release("--undo"); code != 0 {
		t.Errorf("undo: exit %d: %s", code, said)
	}
}

// A tag that is not the one jk made is neither pushed nor uploaded.
func TestReleasePushesOnlyItsOwnTag(t *testing.T) {
	for _, args := range [][]string{{"--publish", "local"}, {"--no-push", "--publish", "local"}} {
		b := newCutBench(t)
		bare := b.remote()
		b.hook("post-commit", "git tag -f v1.2.0 HEAD >/dev/null")
		code, said := b.release(args...)
		if code == 0 || !strings.Contains(said, "tag v1.2.0 is no longer the one jk made") {
			t.Errorf("%v: exit %d: %s", args, code, said)
		}
		if got := b.git(bare, "tag", "--list") + b.git(bare, "log", "-1", "--format=%s", "main"); got != "Start" {
			t.Errorf("%v: the remote has %q", args, got)
		}
		if n := strings.Count(strings.Join(b.verbs, " "), "publish"); n != 1 {
			t.Errorf("%v: jobs %v, want the dry run alone", args, b.verbs)
		}
	}
}

// An upload is on record before it starts, and a release that has one is not undone.
func TestReleaseUndoRefusesAnUploadedRelease(t *testing.T) {
	b := newCutBench(t)
	uploads := 0
	b.on["publish"] = func() []protocol.FileWrite {
		files, _ := filepath.Glob(filepath.Join(b.records(), "*.json"))
		if uploads++; uploads == 2 {
			if len(files) != 1 {
				t.Fatalf("records %v", files)
			}
			if data, _ := os.ReadFile(files[0]); !strings.Contains(string(data), "https://repo.example/") {
				t.Errorf("the upload is not on record as it starts: %s", data)
			}
		}
		return nil
	}
	if code, said := b.release("--no-push", "--publish", "local"); code != 0 || uploads != 2 {
		t.Fatalf("exit %d, %d publish jobs: %s", code, uploads, said)
	}
	head := b.git(b.dir, "rev-parse", "HEAD")
	code, said := b.release("--undo")
	if code == 0 || !strings.Contains(said, "publish app:1.2.0 to https://repo.example/") {
		t.Errorf("undo: exit %d: %s", code, said)
	}
	if b.git(b.dir, "rev-parse", "HEAD") != head || b.git(b.dir, "tag", "--list") != "v1.2.0" {
		t.Error("it was taken back")
	}
}

// A tag somebody else made meanwhile stays, though it reads as jk's does.
func TestReleaseLeavesATagItDidNotMake(t *testing.T) {
	b := newCutBench(t)
	b.before("tag -a", "\"$GIT\" tag -a v1.2.0 -m 'Release 1.2.0' HEAD")
	theirs := func() string { return b.git(b.dir, "tag", "--list") }
	code, said := b.release("--no-push")
	if code == 0 || !strings.Contains(said, "already exists") || !strings.Contains(said, "tag v1.2.0 (it is not the one jk made)") {
		t.Errorf("exit %d: %s", code, said)
	}
	if theirs() != "v1.2.0" {
		t.Error("their tag is gone")
	}
}

// A pushed release stays, whatever became of its tag in this checkout.
func TestReleaseUndoAsksTheRemoteWithoutALocalTag(t *testing.T) {
	for _, change := range [][]string{{"tag", "-d", "v1.2.0"}, {"tag", "-f", "v1.2.0", "HEAD"}} {
		b := newCutBench(t)
		b.remote()
		if code, said := b.release(); code != 0 {
			t.Fatalf("exit %d: %s", code, said)
		}
		b.git(b.dir, change...)
		head := b.git(b.dir, "rev-parse", "HEAD")
		if code, said := b.release("--undo"); code == 0 || !strings.Contains(said, "tag v1.2.0 is on origin") || b.git(b.dir, "rev-parse", "HEAD") != head {
			t.Errorf("git %v, then undo: exit %d: %s", change, code, said)
		}
	}
}

// Hooks that add to the commit leave the index at it, and what somebody staged as it was.
func TestReleaseIndexFollowsWhatAHookAdds(t *testing.T) {
	for _, c := range []struct{ name, hook, status string }{
		{"a formatter", "echo '# formatted' >> jk.toml; git add jk.toml", "AM staged.txt\n?? new.txt"},
		{"git add -A", "git add -A", "MM staged.txt"},
	} {
		b := newCutBench(t)
		b.on["lock"] = func() []protocol.FileWrite {
			b.put(b.at("staged.txt"), "one\n")
			b.git(b.dir, "add", "staged.txt")
			b.put(b.at("staged.txt"), "two\n")
			b.put(b.at("new.txt"), "new\n")
			return b.writes(relock)()
		}
		b.hook("pre-commit", c.hook)
		if code, said := b.release("--no-push"); code != 0 {
			t.Fatalf("%s: exit %d: %s", c.name, code, said)
		}
		if st := b.git(b.dir, "status", "--porcelain"); st != c.status {
			t.Errorf("%s: git status:\n%s\nwant:\n%s", c.name, st, c.status)
		}
		if got := b.git(b.dir, "show", ":staged.txt"); got != "one" {
			t.Errorf("%s: staged %q", c.name, got)
		}
	}
}

// A commit somebody makes right before jk's stays, and the release is taken back off it.
func TestReleaseBesideACommitMadeMeanwhile(t *testing.T) {
	b := newCutBench(t)
	b.on["lock"] = b.writes(relock)
	b.before("commit -q", "[ -e .git/once ] || { touch .git/once; \"$GIT\" commit -q --allow-empty -m Mine; }")
	code, said := b.release("--no-push")
	if code == 0 {
		t.Errorf("it released: %s", said)
	}
	b.says("a commit", said, "a commit was made while the release ran", "took back the version commit, tag v1.2.0", "HEAD stays at", "(Mine)")
	if strings.Contains(said, "the checkout is as it was") {
		t.Errorf("it is not: %s", said)
	}
	if got := b.git(b.dir, "log", "-1", "--format=%s"); got != "Mine" {
		t.Errorf("HEAD is %q", got)
	}
	b.asBefore(b.git(b.dir, "rev-parse", "HEAD"), "")
}

// A record that does not read, or of a release that is not at HEAD any more, stops the release
// before its build and is named.
func TestReleaseFindsABadRecordBeforeTheBuild(t *testing.T) {
	refused := func(name string, b *cutBench, args ...string) {
		t.Helper()
		files, _ := filepath.Glob(filepath.Join(b.records(), "*.json"))
		if len(files) != 1 {
			t.Fatalf("%s: records %v", name, files)
		}
		b.verbs = nil
		code, said := b.release(args...)
		if code == 0 || !strings.Contains(said, "delete "+files[0]) || len(b.verbs) != 0 {
			t.Errorf("%s: exit %d after %v: %s", name, code, b.verbs, said)
		}
	}
	b := newCutBench(t)
	head := b.git(b.dir, "rev-parse", "HEAD")
	b.put(recordFile(b.records(), head, "v1.2.0"), "{\"version\": \"1.2")
	refused("a torn record", b, "--no-push")
	refused("an undo of a torn record", b, "--undo")

	b = newCutBench(t)
	if code, said := b.release("--no-push"); code != 0 {
		t.Fatalf("exit %d: %s", code, said)
	}
	b.git(b.dir, "tag", "-d", "v1.2.0")
	b.git(b.dir, "checkout", "-q", "-b", "side", "HEAD^")
	refused("a stale record", b, "--no-push")
}

// A release killed once git had made its version commit was neither pushed nor uploaded: the next
// jk release says so before it does anything, and what to run.
func TestReleaseSaysWhatACutOffReleaseLacks(t *testing.T) {
	killed := func(args ...string) *cutBench {
		b := newCutBench(t)
		b.remote()
		saved := filepath.Join(t.TempDir(), "saved")
		b.hook("post-commit", "mkdir '"+filepath.ToSlash(saved)+"' && { cp -R . '"+filepath.ToSlash(saved)+"' || true; }")
		b.on["lock"] = b.writes(relock)
		if code, said := b.release(args...); code != 0 {
			t.Fatalf("%v: exit %d: %s", args, code, said)
		}
		b.dir, b.top, b.verbs = saved, saved, nil
		_ = os.Remove(b.at(".git/hooks/post-commit"))
		// The copy's origin is one of its own: the first release went on and pushed.
		b.git(b.dir, "remote", "remove", "origin")
		b.remote()
		b.git(b.dir, "push", "-q", "-f", "origin", "HEAD^:main")
		b.git(b.dir, "fetch", "-q")
		return b
	}
	b := killed("--publish", "none")
	code, said := b.release()
	if code == 0 || len(b.verbs) != 0 {
		t.Errorf("exit %d after %v", code, b.verbs)
	}
	b.says("killed before the push", said, "1.2.0 was cut off after its version commit", "neither pushed nor uploaded", "`git push --follow-tags`", "`jk release --undo`")
	origin := b.git(b.dir, "remote", "get-url", "origin")
	b.git(b.dir, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
	if _, said = b.release(); strings.Contains(said, "neither pushed") {
		t.Errorf("a remote that does not answer: %s", said)
	}
	b.says("a remote that does not answer", said, "could not be seen", "origin did not answer")
	b.git(b.dir, "remote", "set-url", "origin", origin)
	b.git(b.dir, "push", "-q", "--follow-tags")
	b.on["lock"] = b.writes(map[string]string{"jk-lock.toml": "lock = 3\n"})
	if code, said := b.release("--publish", "none"); code != 0 || !strings.Contains(said, "Released 1.2.1") {
		t.Errorf("once pushed: exit %d: %s", code, said)
	}

	b = killed("--publish", "local")
	_, said = b.release()
	b.says("killed before the push and the upload", said, "neither pushed nor uploaded", "`git push --follow-tags`", "`jk publish` in a checkout of v1.2.0")

	b = killed("--no-push")
	if code, said = b.release("--no-push"); code == 0 || !strings.Contains(said, "neither pushed nor uploaded, as asked") || len(b.verbs) != 0 {
		t.Errorf("killed with --no-push: exit %d after %v: %s", code, b.verbs, said)
	}
	if code, said = b.release("--undo"); code != 0 {
		t.Errorf("undo: exit %d: %s", code, said)
	}
	b.asBefore(b.git(b.dir, "rev-parse", "HEAD"), "")
}

// A relock whose jkd died after it wrote a wiring file and before it said so: the file is named.
func TestReleaseNamesWiringNobodyAccountsFor(t *testing.T) {
	b := newCutBench(t)
	head := b.git(b.dir, "rev-parse", "HEAD")
	plain := b.d.submit
	b.d.submit = func(ctx context.Context, req *rpc.Request, p protocol.SubmitParams) (any, error) {
		if p.Verb == "lock" {
			b.put(b.at("AGENTS.md"), "wiring = 2\n")
			return nil, errors.New("jkd is gone")
		}
		return plain(ctx, req, p)
	}
	code, said := b.release("--no-push")
	if code == 0 {
		t.Error("it released")
	}
	b.says("a dead jkd", said, "left as they are: AGENTS.md (changed, and jk cannot tell by whom)")
	b.asBefore(head, " M AGENTS.md")
}

// A tag somebody pushed while the release was still to be taken back is on the remote yet.
func TestReleaseTakenBackNamesATagOnTheRemote(t *testing.T) {
	b := newCutBench(t)
	head := b.git(b.dir, "rev-parse", "HEAD")
	b.remote()
	b.hook("pre-commit", "git push -q origin v1.2.0; exit 1")
	_, said := b.release()
	b.says("a pushed tag", said, "took back tag v1.2.0", "still on origin", "git push origin :refs/tags/v1.2.0")
	b.asBefore(head, "")
}

// An interrupt is either within the hold, and close then says so, or ends the process.
func TestInterruptHoldClosesWithNoGap(t *testing.T) {
	h := newHarness(t, nil)
	exits, said := 0, 0
	h.c.exit = func(int) { exits++ }
	hold := h.c.holdInterrupts(func() { said++ })
	h.c.onSignal(os.Interrupt)
	if hold.close() || said != 1 || exits != 0 {
		t.Errorf("closed over an interrupt; said %d, exits %d", said, exits)
	}
	hold.release()
	hold = h.c.holdInterrupts(func() { said++ })
	if !hold.close() {
		t.Error("it did not close")
	}
	h.c.onSignal(os.Interrupt)
	if said != 1 || exits != 1 {
		t.Errorf("after the hold: said %d, exits %d", said, exits)
	}
	hold.release()
}

// A second Ctrl-C that lands as a git of the taking back is started ends that process before it is
// git (it is still in jk's process group): git is started again, and the release is taken back.
func TestReleaseTakenBackOverASecondInterrupt(t *testing.T) {
	for _, arg := range []string{"rev-parse -q --verify HEAD", "ls-files -s"} {
		t.Run(arg, func(t *testing.T) {
			b := newCutBench(t)
			head := b.git(b.dir, "rev-parse", "HEAD")
			b.on["lock"] = b.writes(relock)
			b.hook("pre-commit", "touch .git/again; exit 1")
			b.before(arg, "if [ -e .git/again ]; then rm .git/again; touch .git/hit; kill -INT $$; fi")
			code, said := b.release("--no-push")
			if code == 0 || strings.Contains(said, "not all of it") {
				t.Errorf("exit %d: %s", code, said)
			}
			if _, err := os.Lstat(filepath.Join(b.dir, ".git", "hit")); err != nil {
				t.Error("the taking back ran no such git")
			}
			if now := b.git(b.dir, "rev-parse", "HEAD"); now != head || b.git(b.dir, "status", "--porcelain") != "" || b.git(b.dir, "tag", "--list") != "" {
				t.Errorf("not as it was: %s", b.git(b.dir, "status", "--porcelain"))
			}
		})
	}
}

// failing has jk's git fail, as one that did not start does, at any command with an argument like
// arg while the file .git/broken is there.
func (b *cutBench) failing(arg string) {
	b.t.Helper()
	b.before(arg, "if [ -e .git/broken ]; then echo 'fatal: git is broken' >&2; exit 128; fi")
}

// A git command that fails while a release is taken back is said, and nothing is half done: the
// record stays, and --undo, once git answers, leaves the checkout as it was. A failed read is
// never taken for "not there".
func TestReleaseTakenBackOverAFailingGit(t *testing.T) {
	for _, arg := range []string{"ls-files -s", "ls-tree --full-tree", "diff-tree -r", "reset -q", "log -g",
		"rev-parse -q --verify HEAD", "rev-parse -q --verify refs/tags/v1.2.0"} {
		t.Run(arg, func(t *testing.T) {
			b := newCutBench(t)
			head := b.git(b.dir, "rev-parse", "HEAD")
			b.on["lock"] = b.writes(relock)
			started := filepath.Join(t.TempDir(), "started")
			// The hook commits a file of its own too, which --undo has to drop with the commit.
			b.hook("pre-commit", "echo x > hooked.txt; git add hooked.txt; touch .git/broken '"+filepath.ToSlash(started)+"'; sleep 1 >/dev/null 2>&1")
			b.failing(arg)
			go func() {
				for t.Context().Err() == nil {
					if _, err := os.Stat(started); err == nil {
						b.sigs <- syscall.SIGINT
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
			}()
			code, said := b.release("--no-push")
			if code != tui.ExitInterrupted {
				t.Errorf("exit %d", code)
			}
			b.says("a failing git", said, "not all of it could be taken back", "git is broken", "run `jk release --undo`")
			if err := os.Remove(b.at(".git/broken")); err != nil {
				t.Fatal(err)
			}
			// An undo that cannot read all it has to has changed nothing, the index neither.
			index, mend := b.git(b.dir, "ls-files", "-s"), b.breakTag("junk")
			if code, said := b.release("--undo"); code == 0 || !strings.Contains(said, "refs/tags/v1.2.0") {
				t.Errorf("undo over a tag that does not read: exit %d: %s", code, said)
			}
			if now := b.git(b.dir, "ls-files", "-s"); now != index {
				t.Errorf("the index moved:\n%s\nwas\n%s", now, index)
			}
			mend()
			if code, said := b.release("--undo"); code != 0 {
				t.Errorf("undo: exit %d: %s", code, said)
			}
			b.asBefore(head, "")
		})
	}
}

// The same for --undo of a whole release: a tag that could not be read is not a tag that is gone.
func TestReleaseUndoOverAFailingGit(t *testing.T) {
	for _, arg := range []string{"rev-parse -q --verify refs/tags/v1.2.0", "rev-parse -q --verify HEAD", "reset -q"} {
		t.Run(arg, func(t *testing.T) {
			b := newCutBench(t)
			head := b.git(b.dir, "rev-parse", "HEAD")
			if code, said := b.release("--no-push"); code != 0 {
				t.Fatalf("exit %d: %s", code, said)
			}
			b.failing(arg)
			b.put(b.at(".git/broken"), "")
			code, said := b.release("--undo")
			if code == 0 || !strings.Contains(said, "git is broken") {
				t.Errorf("exit %d: %s", code, said)
			}
			if err := os.Remove(b.at(".git/broken")); err != nil {
				t.Fatal(err)
			}
			if code, said := b.release("--undo"); code != 0 {
				t.Errorf("undo: exit %d: %s", code, said)
			}
			b.asBefore(head, "")
		})
	}
}

// An index that could not be read after the version commit is a warning, not an index that agrees.
func TestReleaseWarnsOfAnIndexItCouldNotRead(t *testing.T) {
	for _, arg := range []string{"ls-files -s", "ls-tree --full-tree"} {
		b := newCutBench(t)
		b.on["lock"] = b.writes(relock)
		b.hook("pre-commit", "touch .git/broken")
		b.failing(arg)
		code, said := b.release("--no-push")
		if code != 0 {
			t.Errorf("%s: exit %d: %s", arg, code, said)
		}
		b.says(arg, said, "git's index is behind the version commit", "git is broken", "Released 1.2.0")
	}
}

// breakTag leaves git a tag it cannot read: a file of text, or with "" one nobody may read. mend
// puts it right.
func (b *cutBench) breakTag(text string) (mend func()) {
	b.t.Helper()
	path := filepath.Join(b.records(), "..", "refs", "tags", "v1.2.0")
	was, err := os.ReadFile(path)
	if err != nil {
		b.t.Fatal(err)
	}
	if text != "" {
		b.put(path, text)
		return func() { b.put(path, string(was)) }
	}
	if err := os.Chmod(path, 0); err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	return func() { _ = os.Chmod(path, 0o644) }
}

// A tag file git cannot read is no tag that is gone, though git answers the same for both: undo
// says so and keeps its record.
func TestReleaseUndoOverATagGitCannotRead(t *testing.T) {
	for _, text := range []string{"junk\n", ""} {
		if text == "" && (runtime.GOOS == "windows" || os.Getuid() == 0) {
			continue // the mode keeps nobody out
		}
		b := newCutBench(t)
		head := b.git(b.dir, "rev-parse", "HEAD")
		if code, said := b.release("--no-push"); code != 0 {
			t.Fatalf("exit %d: %s", code, said)
		}
		mend := b.breakTag(text)
		if code, said := b.release("--undo"); code == 0 || !strings.Contains(said, "refs/tags/v1.2.0") {
			t.Errorf("%q: exit %d: %s", text, code, said)
		}
		mend()
		if code, said := b.release("--undo"); code != 0 {
			t.Errorf("%q: undo once it reads: exit %d: %s", text, code, said)
		}
		b.asBefore(head, "")
	}
}

// Remotes that could not be read are not none: the release is refused before anything is cut.
func TestReleaseRefusesRemotesItCouldNotRead(t *testing.T) {
	b := newCutBench(t)
	head := b.git(b.dir, "rev-parse", "HEAD")
	b.remote()
	b.failing("remote")
	b.put(b.at(".git/broken"), "")
	for _, args := range [][]string{nil, {"--publish", "ci"}, {"--dry-run"}} {
		if code, said := b.release(args...); code == 0 || !strings.Contains(said, "git is broken") || len(b.verbs) != 0 {
			t.Errorf("%v: exit %d after %v: %s", args, code, b.verbs, said)
		}
	}
	b.asBefore(head, "")
}

// A version commit git has pruned is on no branch: what is left of its release is taken back, and
// the commit can be released again.
func TestReleaseOverAPrunedVersionCommit(t *testing.T) {
	for _, c := range []struct {
		verb []string
		tag  bool // the tag is still there
	}{{[]string{"--undo"}, true}, {[]string{"--no-push"}, false}} {
		b := newCutBench(t)
		head := b.git(b.dir, "rev-parse", "HEAD")
		if code, said := b.release("--no-push"); code != 0 {
			t.Fatalf("exit %d: %s", code, said)
		}
		b.git(b.dir, "reset", "-q", "--hard", "HEAD^")
		if !c.tag {
			b.git(b.dir, "tag", "-d", "v1.2.0")
		}
		b.git(b.dir, "reflog", "expire", "--expire=now", "--expire-unreachable=now", "--all")
		b.git(b.dir, "gc", "-q", "--prune=now")
		code, said := b.release(c.verb...)
		if code != 0 {
			t.Errorf("%v: exit %d: %s", c.verb, code, said)
		}
		if c.tag {
			b.asBefore(head, "")
		} else if !strings.Contains(said, "Released 1.2.0") {
			t.Errorf("%v: %s", c.verb, said)
		}
	}
}

// A version commit git cannot read is not one that is gone: undo says so, and keeps its record.
func TestReleaseUndoOverAVersionCommitGitCannotRead(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("the mode keeps nobody out")
	}
	b := newCutBench(t)
	if code, said := b.release("--no-push"); code != 0 {
		t.Fatalf("exit %d: %s", code, said)
	}
	made := b.git(b.dir, "rev-parse", "HEAD")
	b.git(b.dir, "checkout", "-q", "--detach", "HEAD^") // main still holds it
	objects := b.at(".git/objects/" + made[:2])
	if err := os.Chmod(objects, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(objects, 0o755) })
	if code, said := b.release("--undo"); code == 0 {
		t.Errorf("exit %d: %s", code, said)
	}
	_ = os.Chmod(objects, 0o755)
	if tag := b.git(b.dir, "tag", "--list"); tag != "v1.2.0" {
		t.Errorf("tags: %q", tag)
	}
	b.git(b.dir, "checkout", "-q", "main")
	if code, said := b.release("--undo"); code != 0 {
		t.Errorf("undo once it reads: exit %d: %s", code, said)
	}
	b.asBefore(b.git(b.dir, "rev-parse", "HEAD"), "")
}

// Whether a branch holds the version commit is answered where its parent is gone too.
func TestOnABranch(t *testing.T) {
	b := newCutBench(t)
	head, gone := b.git(b.dir, "rev-parse", "HEAD"), strings.Repeat("1", 40)
	b.put(b.at("src.txt"), "more\n")
	b.git(b.dir, "commit", "-q", "-a", "-m", "Next")
	next := b.git(b.dir, "rev-parse", "HEAD")
	for _, c := range []struct {
		commit, parent string
		want           bool
	}{{next, head, true}, {next, gone, true}, {gone, head, false}, {gone, strings.Repeat("2", 40), false}} {
		r := &releaseRecord{Commit: c.commit, Parent: c.parent, git: gitRunner{dir: b.dir, env: b.env}}
		if on, err := r.onABranch(); on != c.want || err != nil {
			t.Errorf("%s after %s: %v, %v", c.commit, c.parent, on, err)
		}
	}
}

// A git that could not run is told in its own words wherever a release asks for its records, and is
// never read as "there is no record" (JK-ZX96V).
func TestReleaseTellsAGitThatFailed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no shell script stands in for git.exe")
	}
	b := newCutBench(t)
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	b.put(filepath.Join(bin, "git"), "#!/bin/sh\ncase \"$*\" in *--absolute-git-dir*) echo 'fatal: no resources left' >&2; exit 114;; esac\nexec '"+real+"' \"$@\"\n")
	if err := os.Chmod(filepath.Join(bin, "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	git := gitRunner{dir: b.dir, env: b.env}
	head, err := git.object("HEAD")
	if err != nil {
		t.Fatal(err)
	}
	_, busy := lockReleases(git, false)
	_, found := findRelease(git, b.home, b.top, b.dir, head)
	for what, said := range map[string]string{"the lock": busy, "a stale record": staleRecord(git, head, "v1.2.0"), "the record at HEAD": fmt.Sprint(found),
		"a new record": fmt.Sprint((&releaseRecord{git: git, Head: head, Tag: "v1.2.0"}).save(true))} {
		if !strings.Contains(said, "no resources left") {
			t.Errorf("%s: %q does not tell what git said", what, said)
		}
	}
}

// pressAt interrupts jk as it writes what holds text, before the write is made.
type pressAt struct {
	io.Writer
	text  string
	press func()
	once  sync.Once
}

func (p *pressAt) Write(b []byte) (int, error) {
	if strings.Contains(string(b), p.text) {
		p.once.Do(p.press)
	}
	return p.Writer.Write(b)
}

// An interrupt after the release was taken back and before that is said ends nothing: the person
// is told what became of it.
func TestReleaseInterruptedAsItSaysWhatItTookBack(t *testing.T) {
	b := newCutBench(t)
	head := b.git(b.dir, "rev-parse", "HEAD")
	b.on["lock"] = b.writes(relock)
	b.hook("pre-commit", "exit 1")
	pressed := false
	b.c.stderr = &pressAt{Writer: b.err, text: "took back", press: func() {
		pressed = true
		b.c.mu.Lock()
		on := b.c.onSignal
		b.c.mu.Unlock()
		if on == nil {
			t.Error("the interrupt would end jk before it said what it took back")
			return
		}
		on(os.Interrupt)
	}}
	code, said := b.release("--no-push")
	if !pressed || code != tui.ExitConfig {
		t.Errorf("pressed %v, exit %d", pressed, code)
	}
	b.says("a late interrupt", said, "took back", "the checkout is as it was")
	if strings.Contains(said, "interrupted") {
		t.Errorf("it says it is taking back what it took back:\n%s", said)
	}
	b.asBefore(head, "")
	if b.c.held != nil {
		t.Error("the hold outlives the release")
	}
}
