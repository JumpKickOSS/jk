package release

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// tracked are the repository's files a git pattern names, by their path from its root.
func tracked(t *testing.T, patterns ...string) []string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"ls-files", "-co", "--exclude-standard", "--"}, patterns...)...)
	cmd.Dir = filepath.Join("..", "..")
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("no git checkout to list: %v", err)
	}
	return strings.Fields(string(out))
}

// fetchAndRun is a command that fetches a tool from the registry and runs it unasked: whatever the
// registry serves that minute, with everything it depends on.
var fetchAndRun = regexp.MustCompile(`\b(npx|npm exec|pnpm dlx|yarn dlx|bunx)\b[^|;&]*(\s--yes\b|\s-y\b|dlx)|\b(pnpm|yarn) dlx\b|\bbunx\b`)

// No script and no workflow runs a tool the registry chooses: the one that deploys the site did, on
// the machine that holds the site's login. A tool is locked by a package-lock.json and installed
// with npm ci.
func TestNoScriptFetchesAndRunsATool(t *testing.T) {
	files := tracked(t, "*.sh", "*.ps1", ".github/*.yml")
	if len(files) < 20 {
		t.Fatalf("only %d scripts and workflows found", len(files))
	}
	for _, f := range files {
		if strings.HasPrefix(f, "docs/") || strings.HasPrefix(f, "packs/java/jvm/") || strings.Contains(f, "/testdata/") {
			continue
		}
		b, err := os.ReadFile(filepath.Join("..", "..", f))
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if code := strings.TrimSpace(line); !strings.HasPrefix(code, "#") && fetchAndRun.MatchString(code) {
				t.Errorf("%s:%d: %s\n  lock the tool with a package-lock.json and install it with npm ci", f, i+1, code)
			}
		}
	}
	for line, want := range map[string]bool{
		"npx --yes firebase-tools@15.30.2 deploy": true, "npx -y x": true, "pnpm dlx x": true, "bunx x": true,
		"npm ci --ignore-scripts": false, "npx --no-install firebase deploy": false,
	} {
		if fetchAndRun.MatchString(line) != want {
			t.Errorf("%q: fetches and runs %v, want %v", line, !want, want)
		}
	}
}

// Every image a container is built from is one digest, and the performance job's log names its own:
// a tag alone changes the machine the budgets are judged on with nothing to show for it.
func TestEveryImageIsPinned(t *testing.T) {
	from := regexp.MustCompile(`(?m)^FROM\s+(\S+)`)
	pinned := regexp.MustCompile(`:[\w.-]+@sha256:[0-9a-f]{64}$`)
	n := 0
	for _, f := range tracked(t, "*Containerfile", "*Dockerfile", ":!packs/java/jvm", ":!docs", ":!*/testdata/*") {
		b, err := os.ReadFile(filepath.Join("..", "..", f))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range from.FindAllStringSubmatch(string(b), -1) {
			n++
			if !pinned.MatchString(m[1]) {
				t.Errorf("%s: FROM %s names no version and digest", f, m[1])
			}
		}
	}
	if n == 0 {
		t.Error("no container file found")
	}
	runner, err := os.ReadFile(filepath.Join("..", "..", "scripts", "ci", "perf-runner", "perf-runner.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--pull=missing", `-e "JK_PERF_IMAGE=$image"`} {
		if !strings.Contains(string(runner), want) {
			t.Errorf("perf-runner.sh has no %s", want)
		}
	}
	ci, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
	if err != nil || !strings.Contains(string(ci), "image: ${JK_PERF_IMAGE:-") {
		t.Errorf("the performance job's log does not name its image (%v)", err)
	}
}

// The performance runner's work folder is where GitHub's own runners have theirs: CI's cache keeps
// the pack's build home by its path from the checkout, so it is restored nowhere else.
func TestPerfRunnerWorksWhereHostedRunnersDo(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "scripts", "ci", "perf-runner", "perf-runner.sh"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"work_folder=/home/runner/work ", `-v "$job/work:/home/runner/work" `, `-v "$job/jkb:/home/runner/jkb" `} {
		if !strings.Contains(string(b), want) {
			t.Errorf("perf-runner.sh has no %s", want)
		}
	}
}

// Every package the site's deploy installs is named with its digest and the public registry.
func TestHostingLockIsWhole(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "scripts", "release", "hosting", "package-lock.json"))
	if err != nil {
		t.Fatal(err)
	}
	var lock struct {
		Packages map[string]struct{ Version, Resolved, Integrity string }
	}
	if err := json.Unmarshal(b, &lock); err != nil {
		t.Fatal(err)
	}
	if lock.Packages["node_modules/firebase-tools"].Version == "" {
		t.Error("the lock has no firebase-tools")
	}
	for name, p := range lock.Packages {
		if name != "" && (!strings.HasPrefix(p.Integrity, "sha512-") || !strings.HasPrefix(p.Resolved, "https://registry.npmjs.org/")) {
			t.Errorf("%s: resolved %q, integrity %q", name, p.Resolved, p.Integrity)
		}
	}
}
