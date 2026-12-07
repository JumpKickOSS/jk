package e2e

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

// nestedEnv marks a jk run made by this suite: the repository's own e2e tests, run by that jk
// build of a copy of the repository, must not copy and build it again.
const nestedEnv = "JK_E2E_NESTED"

// copyRepo copies this repository's working tree (tracked and untracked files, not ignored ones)
// to a temporary directory, so nothing here touches the checkout.
func copyRepo(t *testing.T) string {
	t.Helper()
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	if out, err := exec.Command("git", "-C", root, "ls-files", "-co", "--exclude-standard", "-z").Output(); err == nil {
		files = strings.Split(strings.TrimRight(string(out), "\x00"), "\x00")
	} else if files, err = treeFiles(root); err != nil { // a copy with no .git (scripts/remote-check.sh)
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "jkd")
	for _, rel := range files {
		src := filepath.Join(root, filepath.FromSlash(rel))
		b, err := os.ReadFile(src)
		if err != nil {
			continue // listed, but deleted in the working tree
		}
		to := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(to, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dst
}

// treeFiles are the files under root (slash-separated, relative) that its .gitignore files do not
// ignore, for a tree without .git. It reads the patterns this repository's .gitignore files use:
// "name/" (a directory of that name at any depth below the file), "/name" and "/name/" (one
// beside the file), "*.ext" and a plain "name" (a file or directory at any depth).
func treeFiles(root string) ([]string, error) {
	type rule struct {
		base              string // the directory the .gitignore is in, slash-separated, "" at root
		pat               string
		anchored, dirOnly bool
	}
	var rules []rule
	ignored := func(rel string, dir bool) bool {
		name := path.Base(rel)
		for _, r := range rules {
			if r.dirOnly && !dir {
				continue
			}
			under := r.base == "" || strings.HasPrefix(rel, r.base+"/")
			if !under {
				continue
			}
			if r.anchored {
				if rel == path.Join(r.base, r.pat) {
					return true
				}
			} else if ok, _ := path.Match(r.pat, name); ok {
				return true
			}
		}
		return false
	}
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." && (d.Name() == ".git" || ignored(rel, true)) {
				return filepath.SkipDir
			}
			base := rel
			if base == "." {
				base = ""
			}
			if b, err := os.ReadFile(filepath.Join(p, ".gitignore")); err == nil {
				for _, line := range strings.Split(string(b), "\n") {
					line = strings.TrimSpace(line)
					if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
						continue
					}
					r := rule{base: base}
					r.dirOnly = strings.HasSuffix(line, "/")
					line = strings.TrimSuffix(line, "/")
					r.anchored = strings.HasPrefix(line, "/") || strings.Contains(line, "/")
					r.pat = strings.TrimPrefix(line, "/")
					rules = append(rules, r)
				}
			}
			return nil
		}
		if d.Name() != ".git" && !ignored(rel, false) { // a worktree's .git is a file
			files = append(files, rel)
		}
		return nil
	})
	return files, err
}

// This repository, built and tested by jk: the whole build, then one small package's tests.
func TestRepository(t *testing.T) {
	slowTest(t)
	if os.Getenv(nestedEnv) != "" {
		t.Skip("inside a jk build made by this suite")
	}
	if testing.Short() {
		t.Skip("-short")
	}
	e := newEnv(t)
	// The repository's tests as its checks run them (scripts/ci/checks.sh: -short), with room: under
	// go's own ten minutes a package, on CI's 4-vCPU runner beside the outer suite, the nested e2e
	// package (nine minutes alone on an idle runner) and graphsvc's whole-tree tests timed out,
	// and every test still running was reported failed.
	e.vars = slices.DeleteFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "GOFLAGS=") })
	e.vars = append(e.vars, nestedEnv+"=1", "GOFLAGS=-short -timeout=25m")
	// The cold build compiles the whole module and its tests: 3m56s on the workstation (24 cores,
	// load 15), past the default ten minutes on CI's 4-vCPU runner beside the other slow tests.
	e.timeout = 30 * time.Minute
	dir := copyRepo(t)
	r := e.jk(dir, "build")
	if r.code != 0 {
		t.Fatalf("jk build of this repository: %s", r)
	}
	t.Logf("jk build, cold: %v", r.wall)
	// Nothing changed: the second build is a replay, both steps without go (JK-3X7S9: it went
	// through go, which ran graphsvc's tests again on a Mac and most packages' on Windows).
	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("second jk build: %s", r)
	}
	t.Logf("jk build, warm: %v", r.wall)
	for step, s := range stepStatuses(t, r.stdout) {
		if s != "cached" {
			t.Errorf("second jk build: %s %s, want cached", step, s)
		}
	}
	r = e.jk(dir, "-O", "jsonl", "test", "-m", "internal/cas")
	if r.code != 0 {
		t.Fatalf("jk test -m internal/cas: %s", r)
	}
	st := stepStatuses(t, r.stdout)
	if len(st) != 1 || st[". go:test"] != "succeeded" {
		t.Errorf("jk test -m internal/cas ran %v", st)
	}
	// The repository has no jk.toml: its results file is in its output tree under the home.
	if _, err := os.Stat(e.out(dir, "jk-results.md")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "target")); err == nil {
		t.Error("jk wrote target/ into a repository with no jk.toml")
	}
}

// TestBenchRepository measures jk against plain go on a copy of this repository: cold, warm no-op
// and after a one-file edit. It runs only with JK_E2E_BENCH=1; e2e/BENCH.md records its numbers.
func TestBenchRepository(t *testing.T) {
	if os.Getenv("JK_E2E_BENCH") == "" || os.Getenv(nestedEnv) != "" {
		t.Skip("JK_E2E_BENCH not set")
	}
	const reps = 5
	dir := copyRepo(t)
	edits := 0
	edit := func() {
		edits++
		f := filepath.Join(dir, "internal", "cas", "digest.go")
		b, _ := os.ReadFile(f)
		write(t, f, string(b)+fmt.Sprintf("\n// bench edit %d\n", edits))
	}
	measure := func(name string, run func() result) {
		t.Helper()
		var cold, edited time.Duration
		var warm []time.Duration
		r := run()
		if r.code != 0 {
			t.Fatalf("%s cold: %s", name, r)
		}
		cold = r.wall
		for i := 0; i < reps; i++ {
			r = run()
			if r.code != 0 {
				t.Fatalf("%s warm: %s", name, r)
			}
			warm = append(warm, r.wall)
		}
		edit()
		r = run()
		if r.code != 0 {
			t.Fatalf("%s edit: %s", name, r)
		}
		edited = r.wall
		sort.Slice(warm, func(i, j int) bool { return warm[i] < warm[j] })
		t.Logf("%-40s cold %7.2fs  warm median %6.3fs (min %6.3fs, max %6.3fs)  one-file edit %6.2fs", name,
			cold.Seconds(), warm[len(warm)/2].Seconds(), warm[0].Seconds(), warm[len(warm)-1].Seconds(), edited.Seconds())
	}
	goEnv := newEnv(t)
	goEnv.vars = append(goEnv.vars, nestedEnv+"=1")
	gocmd := func(args ...string) result { return goEnv.run(dir, nil, "go", args...) }
	measure("go build && go vet && go test ./...", func() result {
		var total result
		for _, a := range [][]string{{"build", "./..."}, {"vet", "./..."}, {"test", "./..."}} {
			r := gocmd(a...)
			total.wall += r.wall
			if r.code != 0 {
				return r
			}
		}
		return total
	})
	measure("go test ./internal/cas", func() result { return gocmd("test", "./internal/cas") })

	jkEnv := newEnv(t)
	jkEnv.vars = append(jkEnv.vars, nestedEnv+"=1")
	measure("jk build", func() result { return jkEnv.jk(dir, "build") })
	measure("jk test -m internal/cas", func() result { return jkEnv.jk(dir, "test", "-m", "internal/cas") })
}

// treeFiles, the copy without .git, lists what git does for this repository.
func TestTreeFilesMatchesGit(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("git", "-C", root, "ls-files", "-co", "--exclude-standard", "-z").Output()
	if err != nil {
		t.Skipf("not a git checkout: %v", err)
	}
	var want []string
	for _, rel := range strings.Split(strings.TrimRight(string(out), "\x00"), "\x00") {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err == nil {
			want = append(want, rel)
		}
	}
	got, err := treeFiles(root)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		extra, missing := []string{}, []string{}
		for _, g := range got {
			if !slices.Contains(want, g) {
				extra = append(extra, g)
			}
		}
		for _, w := range want {
			if !slices.Contains(got, w) {
				missing = append(missing, w)
			}
		}
		t.Fatalf("treeFiles differs from git: extra %v, missing %v", extra[:min(len(extra), 20)], missing[:min(len(missing), 20)])
	}
}
