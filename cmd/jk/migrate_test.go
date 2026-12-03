package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile"
)

// fakeRewriterEnv makes this test binary act as a pack's manifest rewriter (pack.json "migrate"):
// a jk.toml holding `old = true` is rewritten to `new = true`, one holding `refuse = true` is
// refused (exit 2, nothing written). It speaks the rewriter's output: "rewrote <file>", or "would
// rewrite <file>" and exit 1 under --check.
const fakeRewriterEnv = "JK_TEST_FAKE_REWRITER"

func TestMain(m *testing.M) {
	if os.Getenv(fakeRewriterEnv) == "1" {
		os.Exit(fakeRewriter(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func fakeRewriter(argv []string) int {
	check := len(argv) > 0 && argv[0] == "--check"
	if check {
		argv = argv[1:]
	}
	root := argv[0]
	var files []string
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && info.Name() == "jk.toml" {
			files = append(files, p)
		}
		return nil
	})
	var change []string
	for _, f := range files {
		b, _ := os.ReadFile(f)
		if strings.Contains(string(b), "refuse = true") {
			fmt.Fprintf(os.Stderr, "fake-rewrite: %s: a layout the line editor cannot express\n", f)
			return 2
		}
		if strings.Contains(string(b), "old = true") {
			change = append(change, f)
		}
	}
	for _, f := range change {
		if check {
			fmt.Println("would rewrite", f)
			continue
		}
		b, _ := os.ReadFile(f)
		_ = os.WriteFile(f, []byte(strings.ReplaceAll(string(b), "old = true", "new = true")), 0o644)
		fmt.Println("rewrote", f)
	}
	if check && len(change) > 0 {
		return 1
	}
	return 0
}

// migrateHarness is a client whose only pack carries the fake rewriter.
func migrateHarness(t *testing.T) *harness {
	t.Helper()
	packs := t.TempDir()
	bin := filepath.Join(packs, "fake", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(bin, "rewrite")
	if runtime.GOOS == "windows" {
		dst += ".exe"
	}
	copyExe(t, exe, dst)
	if err := os.WriteFile(filepath.Join(packs, "fake", "pack.json"), []byte(`{"pack": "fake", "migrate": "bin/rewrite"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, nil)
	env := []string{"JK_PACKS=" + packs, fakeRewriterEnv + "=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + filepath.Join(packs, "gitconfig"), "HOME=" + packs}
	if p := os.Getenv("PATH"); p != "" {
		env = append(env, "PATH="+p)
	}
	h.c.environ = func() []string { return env }
	return h
}

func copyExe(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Link(from, to); err == nil {
		return
	}
	in, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

const oldLock = "version = 1\ngenerated-by = \"jk 0.53.0\"\n\n[[artifact]]\nname = \"a:b:jar:\"\nversion = \"1\"\n"

const currentLock = "# jk-lock.toml: written by jk. Edit jk.toml and run jk lock instead of editing this file.\n"

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			if info != nil && info.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		b, _ := os.ReadFile(p)
		out[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	return out
}

// jk migrate --dry-run lists every file it would change and previews the lock it would translate
// with a jk lock job on a scratch copy under the jk home (removed after), writing nothing in the
// workspace; jk migrate writes; a second run changes nothing and says so.
func TestMigrateDryRunWriteIdempotent(t *testing.T) {
	ws := t.TempDir()
	writeTree(t, ws, map[string]string{
		"jk.toml":      "name = \"ws\"\nold = true\n\n[workspace]\nmodules = [\"a\"]\n",
		"a/jk.toml":    "name = \"a\"\nold = true\n",
		"jk-lock.toml": oldLock,
	})
	before := readTree(t, ws)
	h := migrateHarness(t)
	h.run("migrate", "--dry-run", ws) // its exit is the previewed lock job's (the fake's replay)
	if len(h.d.submits) != 1 || h.d.submits[0].Verb != "lock" || !strings.HasPrefix(h.d.submits[0].Dir, osfile.LongPath(filepath.Join(h.c.homeDir, "cache", "migrate-"))) {
		t.Fatalf("the dry run previewed no lock on a scratch copy: %+v", h.d.submits)
	}
	if left, _ := filepath.Glob(filepath.Join(h.c.homeDir, "cache", "migrate-*")); len(left) > 0 {
		t.Errorf("the scratch copy is left: %v", left)
	}
	out := h.out.String()
	for _, want := range []string{"would rewrite jk.toml", "would rewrite a/jk.toml", "would translate jk-lock.toml (jk 0.53.0, 1 rows)", "dry run: nothing written", "one-way"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run does not say %q:\n%s", want, out)
		}
	}
	if got := readTree(t, ws); fmt.Sprint(got) != fmt.Sprint(before) {
		t.Errorf("the dry run changed files")
	}

	// A workspace whose lock is already this jk's: only the manifests change.
	writeTree(t, ws, map[string]string{"jk-lock.toml": currentLock})
	h = migrateHarness(t)
	if code := h.run("migrate", ws); code != 0 {
		t.Fatalf("migrate: exit %d\n%s%s", code, h.out, h.err)
	}
	got := readTree(t, ws)
	if got["jk.toml"] != strings.ReplaceAll(before["jk.toml"], "old = true", "new = true") || got["a/jk.toml"] != "name = \"a\"\nnew = true\n" {
		t.Errorf("not rewritten: %q", got)
	}
	if !strings.Contains(h.out.String(), "rewrote a/jk.toml") || !strings.Contains(h.out.String(), "migrated 1 of 1 workspaces, 2 files written. One-way") {
		t.Errorf("summary:\n%s", h.out)
	}
	if len(h.d.submits) != 0 {
		t.Errorf("a lock job ran over this jk's lock: %v", h.d.submits)
	}

	h = migrateHarness(t)
	if code := h.run("migrate", filepath.Join(ws, "a")); code != 0 || !strings.Contains(h.out.String(), "nothing to migrate: already in this jk's format") {
		t.Errorf("second run (from a member's directory): exit %d\n%s%s", code, h.out, h.err)
	}
	if again := readTree(t, ws); fmt.Sprint(again) != fmt.Sprint(got) {
		t.Errorf("the second run changed files")
	}
}

// The old lock is translated by a jk lock job in the workspace; when that leaves the old lock in
// place, the manifests are rewritten, the lock is not, and jk migrate fails saying so.
func TestMigrateLockThroughJkLock(t *testing.T) {
	ws := t.TempDir()
	writeTree(t, ws, map[string]string{"jk.toml": "name = \"ws\"\nold = true\n", "jk-lock.toml": oldLock})
	h := migrateHarness(t)
	code := h.run("migrate", ws)
	if len(h.d.submits) != 1 || h.d.submits[0].Verb != "lock" || h.d.submits[0].Dir != osfile.LongPath(ws) {
		t.Fatalf("no jk lock job in the workspace: %+v", h.d.submits)
	}
	if code == 0 || !strings.Contains(h.out.String(), "the manifests are rewritten; jk-lock.toml is not") {
		t.Errorf("exit %d\n%s", code, h.out)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "jk-lock.toml")); string(b) != oldLock {
		t.Errorf("the old lock changed")
	}
}

// A git work tree with uncommitted changes under the workspace is refused, nothing written, unless
// --allow-dirty; untracked files and changes outside the workspace do not count.
func TestMigrateRefusesDirtyTree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	repo := t.TempDir()
	ws := filepath.Join(repo, "ws")
	writeTree(t, repo, map[string]string{
		"ws/jk.toml":      "name = \"ws\"\nold = true\n",
		"ws/README.md":    "x\n",
		"ws/jk-lock.toml": currentLock,
		"other/x.txt":     "x\n",
	})
	h := migrateHarness(t)
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.email=t@example.com", "-c", "user.name=t", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Env = h.c.environ()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "init")
	writeTree(t, repo, map[string]string{"ws/README.md": "changed\n", "other/x.txt": "changed\n", "ws/new.txt": "untracked\n"})
	if code := h.run("migrate", ws); code == 0 || !strings.Contains(h.err.String(), "uncommitted changes") || !strings.Contains(h.err.String(), "README.md") || strings.Contains(h.err.String(), "x.txt") {
		t.Errorf("dirty tree: exit %d\n%s%s", code, h.out, h.err)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "jk.toml")); !strings.Contains(string(b), "old = true") {
		t.Error("a dirty tree was rewritten")
	}
	h = migrateHarness(t)
	if code := h.run("migrate", "--dry-run", ws); code != 0 {
		t.Errorf("a dry run of a dirty tree: exit %d", code)
	}
	h = migrateHarness(t)
	if code := h.run("migrate", "--allow-dirty", ws); code != 0 {
		t.Fatalf("--allow-dirty: exit %d\n%s%s", code, h.out, h.err)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "jk.toml")); !strings.Contains(string(b), "new = true") {
		t.Error("--allow-dirty did not rewrite")
	}
}

// From a group root every listed workspace is migrated on its own: one the rewriter refuses is
// left whole and named, the others are migrated, and the run fails.
func TestMigrateGroupWithARefusedWorkspace(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"jk.toml":           "[workspaces]\nmembers = [\"good\", \"bad\", \"done\"]\n",
		"good/jk.toml":      "name = \"good\"\nold = true\n",
		"good/jk-lock.toml": currentLock,
		"bad/jk.toml":       "name = \"bad\"\nold = true\nrefuse = true\n",
		"done/jk.toml":      "name = \"done\"\n",
	})
	h := migrateHarness(t)
	code := h.run("migrate", root)
	out := h.out.String()
	if code == 0 {
		t.Errorf("exit 0 with a refused workspace:\n%s", out)
	}
	for _, want := range []string{"good: written for jk 0.60 and earlier", "rewrote jk.toml", "bad: refused, nothing written: ", "a layout the line editor cannot express", "done: nothing to migrate", "migrated 1 of 3 workspaces"} {
		if !strings.Contains(out, want) {
			t.Errorf("does not say %q:\n%s", want, out)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(root, "bad", "jk.toml")); !strings.Contains(string(b), "old = true") {
		t.Error("the refused workspace was written")
	}
	if b, _ := os.ReadFile(filepath.Join(root, "good", "jk.toml")); !strings.Contains(string(b), "new = true") {
		t.Error("the good workspace was not migrated")
	}
}

// No jk.toml anywhere, or no pack that rewrites: said, nothing done.
func TestMigrateNothingToDo(t *testing.T) {
	h := migrateHarness(t)
	empty := t.TempDir()
	if code := h.run("migrate", empty); code == 0 || !strings.Contains(h.err.String(), "nothing to migrate") {
		t.Errorf("no jk.toml: exit %d %s", code, h.err)
	}
	h = newHarness(t, nil)
	h.c.environ = func() []string { return []string{"JK_PACKS=" + t.TempDir()} }
	writeTree(t, empty, map[string]string{"jk.toml": "name = \"x\"\n"})
	if code := h.run("migrate", empty); code == 0 || !strings.Contains(h.err.String(), "no installed pack carries a manifest rewriter") {
		t.Errorf("no rewriter: exit %d %s", code, h.err)
	}
}
