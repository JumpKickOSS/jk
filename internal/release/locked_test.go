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
