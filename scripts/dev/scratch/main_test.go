package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// testHost is a host of its own: a scratch space, a home and a keep list in the test's directory,
// seen days from now, since nothing can write a file's change time.
func testHost(t *testing.T, days int) *host {
	t.Helper()
	base := t.TempDir()
	if real, err := filepath.EvalSymlinks(base); err == nil {
		base = real
	}
	h := &host{root: filepath.Join(base, "scratch"), state: filepath.Join(base, "state"), homes: []string{filepath.Join(base, "home")},
		from: base, now: func() time.Time { return time.Now().Add(time.Duration(days) * 24 * time.Hour) }, inUse: openPaths}
	for _, d := range []string{h.root, h.homes[0]} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func put(t *testing.T, at ...string) string {
	t.Helper()
	p := filepath.Join(at...)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func link(t *testing.T, target, at string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, at); err != nil {
		t.Skipf("no links here: %v", err)
	}
}

func approve(t *testing.T, h *host) { put(t, h.state, "approved") }

func sweep(t *testing.T, h *host, del bool) string {
	t.Helper()
	var out strings.Builder
	if err := h.sweep(del, &out); err != nil {
		t.Fatalf("sweep: %v\n%s", err, out.String())
	}
	return out.String()
}

func there(p string) bool { _, err := os.Lstat(p); return err == nil }

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "init.defaultBranch=main", "-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// clone is a checkout at dir of a remote with one commit, all of it pushed.
func clone(t *testing.T, h *host, dir string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	remote := filepath.Join(h.from, "remote-"+filepath.Base(filepath.Dir(dir))+".git")
	if err := os.MkdirAll(remote, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, remote, "init", "-q", "--bare")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "init", "-q")
	put(t, dir, "a.txt")
	git(t, dir, "add", "a.txt")
	git(t, dir, "commit", "-qm", "one")
	git(t, dir, "remote", "add", "origin", remote)
	git(t, dir, "push", "-q", "origin", "main")
}

// What goes after three days and what stays whatever its age, each with its reason, in a list first
// and then in a sweep of the same host.
func TestSweep(t *testing.T) {
	type want struct {
		at   string // the folder, under the scratch space
		stay string // part of the reason, "" when it goes
	}
	for name, c := range map[string]struct {
		days int
		make func(t *testing.T, h *host)
		want []want
	}{
		"unused": {4, func(t *testing.T, h *host) {
			put(t, h.root, "jk", "me-bench", "home", "x")
			put(t, h.root, "jk-gate.1", "x")
			put(t, h.root, "075-ci", "x")
			put(t, h.root, "orch", "old", "x")
			put(t, h.root, "TestThing123", "001", "x")
			put(t, h.root, "go-build99", "x")
		}, []want{{"jk/me-bench", ""}, {"jk-gate.1", ""}, {"075-ci", ""}, {"orch/old", ""}, {"TestThing123", ""}, {"go-build99", ""}}},
		"used within three days": {2, func(t *testing.T, h *host) { put(t, h.root, "jk", "me-bench", "x") },
			[]want{{"jk/me-bench", "used 2 days ago"}}},
		"used deep inside": {4, func(t *testing.T, h *host) {
			// Only the file's own time says so: the folders were last changed when it was made.
			p := put(t, h.root, "jk", "me-bench", "a", "b", "x")
			at := h.now().Add(-time.Hour)
			if err := os.Chtimes(p, time.Time{}, at); err != nil {
				t.Fatal(err)
			}
		}, []want{{"jk/me-bench", "used 1 hours ago"}}},
		"read since": {4, func(t *testing.T, h *host) {
			p := put(t, h.root, "jk", "me-seed", "x")
			if err := os.Chtimes(p, h.now().Add(-25*time.Hour), time.Time{}); err != nil {
				t.Fatal(err)
			}
		}, []want{{"jk/me-seed", "used 25 hours ago"}}},
		"names that are not scratch's": {40, func(t *testing.T, h *host) {
			put(t, h.root, "someone-else", "x")
			put(t, h.root, "Testament", "x") // no upper-case letter after Test
			put(t, h.root, "jk", "me", "x")
		}, []want{{"jk/me", ""}, {"someone-else", "-"}, {"Testament", "-"}}},
		"a read-only module cache": {4, func(t *testing.T, h *host) {
			p := put(t, h.root, "jk-mod", "cache", "m@v1", "x")
			if err := os.Chmod(filepath.Dir(p), 0o555); err != nil {
				t.Fatal(err)
			}
		}, []want{{"jk-mod", ""}}},
		"links": {4, func(t *testing.T, h *host) {
			put(t, h.from, "precious", "x")
			link(t, filepath.Join(h.from, "precious"), filepath.Join(h.root, "jk-link"))
			link(t, filepath.Join(h.from, "precious"), filepath.Join(h.root, "jk-holds", "inner"))
			put(t, h.from, "elsewhere", "old", "x")
			link(t, filepath.Join(h.from, "elsewhere"), filepath.Join(h.root, "orch"))
		}, []want{{"jk-link", "not followed"}, {"jk-holds", ""}, {"orch/old", "-"}}},
		"git": {4, func(t *testing.T, h *host) {
			for _, n := range []string{"pushed", "dirty", "new", "ahead", "branch", "stash", "alone", "broken"} {
				clone(t, h, filepath.Join(h.root, "jk-"+n, "tree"))
			}
			at := func(n string) string { return filepath.Join(h.root, "jk-"+n, "tree") }
			if err := os.WriteFile(filepath.Join(at("dirty"), "a.txt"), []byte("changed\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			put(t, at("new"), "b.txt")
			git(t, at("ahead"), "commit", "-q", "--allow-empty", "-m", "two")
			git(t, at("branch"), "switch", "-qc", "side")
			git(t, at("branch"), "commit", "-q", "--allow-empty", "-m", "two")
			git(t, at("branch"), "switch", "-q", "main")
			if err := os.WriteFile(filepath.Join(at("stash"), "a.txt"), []byte("changed\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			git(t, at("stash"), "stash", "-q")
			git(t, at("alone"), "remote", "remove", "origin")
			if err := os.Remove(filepath.Join(at("broken"), ".git", "HEAD")); err != nil {
				t.Fatal(err)
			}
		}, []want{{"jk-pushed", ""}, {"jk-dirty", "uncommitted"}, {"jk-new", "uncommitted"}, {"jk-ahead", "unpushed"}, {"jk-branch", "unpushed"},
			{"jk-stash", "stashed"}, {"jk-alone", "unpushed"}, {"jk-broken", "cannot read"}}},
		"a linked worktree": {4, func(t *testing.T, h *host) {
			main := filepath.Join(h.from, "src", "project")
			clone(t, h, main)
			git(t, main, "branch", "unpushed-elsewhere")
			for _, n := range []string{"clean", "ahead"} {
				at := filepath.Join(h.root, "jk-wt-"+n)
				git(t, main, "worktree", "add", "-q", "--detach", at, "main")
				if n == "ahead" {
					git(t, at, "commit", "-q", "--allow-empty", "-m", "two")
				}
			}
			clone(t, h, filepath.Join(h.root, "jk-owner", "tree"))
			git(t, filepath.Join(h.root, "jk-owner", "tree"), "worktree", "add", "-q", "--detach", filepath.Join(h.from, "used-elsewhere"))
		}, []want{{"jk-wt-clean", ""}, {"jk-wt-ahead", "unpushed"}, {"jk-owner", "used-elsewhere"}}},
	} {
		t.Run(name, func(t *testing.T) {
			h := testHost(t, c.days)
			c.make(t, h)
			for _, del := range []bool{false, true} {
				if del {
					approve(t, h)
				}
				out := sweep(t, h, del)
				t.Logf("delete %v:\n%s", del, out)
				for _, w := range c.want {
					p := filepath.Join(h.root, filepath.FromSlash(w.at))
					var line string
					for l := range strings.Lines(out) {
						if strings.Contains(l, " "+p+": ") {
							line = l
						}
					}
					switch {
					case w.stay == "-":
						if line != "" || !there(p) {
							t.Errorf("%s: named (%q) or gone, want it left alone", w.at, line)
						}
					case w.stay != "":
						if !strings.HasPrefix(line, "stays") || !strings.Contains(line, w.stay) || !there(p) {
							t.Errorf("%s: %q, there %v; want it to stay: %s", w.at, line, there(p), w.stay)
						}
					case !del:
						if !strings.HasPrefix(line, "goes") || !there(p) {
							t.Errorf("%s: listed as %q, there %v", w.at, line, there(p))
						}
					default:
						if !strings.HasPrefix(line, "deleted") || there(p) {
							t.Errorf("%s: %q, there %v; want it deleted", w.at, line, there(p))
						}
					}
				}
			}
			for _, p := range []string{"precious", "elsewhere/old"} {
				if there(filepath.Join(h.from, "precious")) && !there(filepath.Join(h.from, filepath.FromSlash(p), "x")) {
					t.Errorf("%s was reached through a link", p)
				}
			}
			if left, _ := filepath.Glob(filepath.Join(h.root, "*.swept-*")); len(left) > 0 {
				t.Errorf("left behind: %v", left)
			}
			log, _ := os.ReadFile(filepath.Join(h.state, "sweep.log"))
			for _, w := range c.want {
				if p := filepath.Join(h.root, filepath.FromSlash(w.at)); (w.stay == "") != strings.Contains(string(log), " bytes "+p+": last used ") {
					t.Errorf("%s: the log says\n%s", w.at, log)
				}
			}
		})
	}
}

// The real homes' stores are never candidates, even where the patterns reach them.
func TestSweepRefusesTheHomes(t *testing.T) {
	for _, d := range []string{".jk", ".m2", ".gradle", "src"} {
		h := testHost(t, 40)
		// A home inside the scratch space, and one a scratch folder is a part of.
		h.homes = []string{filepath.Join(h.root, "jk-home"), filepath.Join(h.root, "jk")}
		put(t, h.root, "jk-home", d, "x")
		put(t, h.root, "jk", d, "x")
		approve(t, h)
		out := sweep(t, h, true)
		if !there(filepath.Join(h.root, "jk-home", d, "x")) || !there(filepath.Join(h.root, "jk", d, "x")) || !strings.Contains(out, "0 deleted") {
			t.Errorf("%s: %s", d, out)
		}
	}
	h, err := thisHost()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{".jk", ".jk/store", ".m2/repository", ".gradle", "src/project"} {
		if f := h.judge(filepath.Join(h.homes[0], filepath.FromSlash(d)), nil); f.stay == "" {
			t.Errorf("~/%s would go", d)
		}
	}
}

func TestSweepSparesWhatIsInUse(t *testing.T) {
	argv := []string{"sleep", "300"}
	if runtime.GOOS == "windows" {
		// Git's sleep would do, but an MSYS program lets its folder be renamed under it.
		argv = []string{"ping", "-n", "300", "127.0.0.1"}
	}
	wait, err := exec.LookPath(argv[0])
	if err != nil {
		t.Skipf("no %s command", argv[0])
	}
	h := testHost(t, 4)
	put(t, h.root, "jk-cwd", "x")
	put(t, h.root, "jk-idle", "x")
	cmd := exec.Command(wait, argv[1:]...)
	cmd.Dir = filepath.Join(h.root, "jk-cwd")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	approve(t, h)
	out := sweep(t, h, true)
	if !there(filepath.Join(h.root, "jk-cwd", "x")) || there(filepath.Join(h.root, "jk-idle")) || runtime.GOOS != "windows" && !strings.Contains(out, "in use by ") {
		t.Errorf("%s", out)
	}
}

// Nothing goes where the system does not say what is open, where the keep list cannot be read, and
// before the host's owner said so.
func TestSweepWhenNotKnown(t *testing.T) {
	h := testHost(t, 4)
	p := put(t, h.root, "jk-old", "x")
	var out strings.Builder
	if err := h.sweep(true, &out); err == nil || !strings.Contains(err.Error(), "approved") || !there(p) {
		t.Fatalf("swept before it was approved: %v\n%s", err, out.String())
	}
	approve(t, h)
	h.inUse = func(string) ([]string, error) { return nil, os.ErrPermission }
	if got := sweep(t, h, true); !there(p) || !strings.Contains(got, "not known") {
		t.Fatalf("swept with no word on what is open:\n%s", got)
	}
	h.inUse = openPaths
	for _, bad := range []string{"[[keep]\n", "[[keep]]\npath = \"relative\"\nuntil = 2027-01-01T00:00:00Z\n", "[[keep]]\npath = \"/x\"\n"} {
		if err := os.WriteFile(h.keepList(), []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := h.sweep(true, &out); err == nil || !there(p) {
			t.Fatalf("swept with a keep list of %q: %v", bad, err)
		}
	}
}

func TestKeep(t *testing.T) {
	h := testHost(t, 4)
	for _, n := range []string{"itself", "inner", "around", "lapsed", "owners", "none"} {
		put(t, h.root, "jk", n, "deep", "x")
	}
	var out strings.Builder
	keep := func(want string, args ...string) {
		t.Helper()
		err := h.keep(args, &out)
		if (err == nil) != (want == "") || err != nil && !strings.Contains(err.Error(), want) {
			t.Fatalf("keep %q: %v, want %q", args, err, want)
		}
	}
	now := h.now
	h.now = func() time.Time { return now().Add(-2 * 24 * time.Hour) }
	keep("", filepath.Join(h.root, "jk", "lapsed"), "--why", "a day more", "--days", "1")
	h.now = now
	h.from = filepath.Join(h.root, "jk")
	keep("", "itself", "--why", "the bench is still running")
	keep("", filepath.Join("inner", "deep"), "--why", "a seed")
	keep("--why", "none")
	keep("the owner writes", "none", "--why", "for ever", "--days", "30")
	keep("the owner writes", "none", "--why", "never", "--days", "0")
	keep("", "around", "--why", "x", "--days", "2")
	if err := h.keep([]string{"missing", "--why", "x"}, &out); err == nil {
		t.Fatal("a folder that is not there was renewed")
	}
	// The owner's own entry, by hand, with a comment a later renewal leaves alone.
	const owners = "\n# the owner's: until the release\n[[keep]]\npath = %q\nwho = \"owner\"\nwhy = \"the release\"\nuntil = 2100-01-01T00:00:00Z\n"
	if err := appendTo(h.keepList(), strings.Replace(owners, "%q", "'"+filepath.Join(h.root, "jk", "owners")+"'", 1)); err != nil {
		t.Fatal(err)
	}
	keep("", "itself", "--why", "again")
	if b, _ := os.ReadFile(h.keepList()); !strings.Contains(string(b), "# the owner's: until the release") {
		t.Errorf("the owner's comment is gone:\n%s", b)
	}
	approve(t, h)
	got := sweep(t, h, true)
	for n, stays := range map[string]bool{"itself": true, "inner": true, "around": true, "owners": true, "lapsed": false, "none": false} {
		if there(filepath.Join(h.root, "jk", n)) != stays {
			t.Errorf("%s: there %v, want %v\n%s", n, !stays, stays, got)
		}
	}
	if !strings.Contains(got, "the bench is still running") {
		t.Errorf("the reason is not said:\n%s", got)
	}
}
