//go:build browser

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/osfile"
)

// TestDashboardInABrowser drives the dashboard this jk embeds in a real browser (Playwright,
// web/e2e) over a real jkd: a small Go project and, where there is a Java pack to build it, a Java one.
// It is the merge gate's browser stage (scripts/ci/browser.sh, which also runs it by hand on macOS
// and Windows), behind a build tag of its own since it needs web/node_modules, the dashboard built
// and a browser: it skips, saying which, where there is none.
//
// JK_E2E_BROWSER names another browser (web/e2e/browser.ts); JK_E2E_BROWSER_RUN is passed on as
// Playwright's --grep; JK_E2E_BROWSER_OUT keeps the screenshots and traces of what failed.
func TestDashboardInABrowser(t *testing.T) {
	if osfile.IsElevated() {
		t.Skip("this terminal is elevated, whose daemon has another token after each restart, and the tests restart it: run it from one that is not")
	}
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	web := filepath.Join(root, "web")
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH, which runs the browser tests")
	}
	playwright := filepath.Join(web, "node_modules", "@playwright", "test", "cli.js")
	if _, err := os.Stat(playwright); err != nil {
		t.Skip("web/node_modules holds no Playwright: run npm ci in web/ (scripts/ci/web.sh does)")
	}
	if _, err := os.Stat(filepath.Join(web, "dist", "index.html")); err != nil {
		t.Skip("the dashboard is not built, so this jk holds none: run scripts/ci/web.sh")
	}
	// Found with the caller's own environment: Playwright keeps its browsers under the home, and
	// nothing is written there.
	find := exec.Command(node, "e2e/browser.ts")
	find.Dir, find.Stderr = web, os.Stderr
	out, err := find.Output()
	if err != nil {
		t.Fatalf("web/e2e/browser.ts: %v", err)
	}
	var browser struct{ Name, Path, Reason string }
	if err := json.Unmarshal(out, &browser); err != nil {
		t.Fatalf("web/e2e/browser.ts printed %s: %v", out, err)
	}
	if browser.Path == "" {
		t.Skip(browser.Reason)
	}

	// The workspace is made and built first; what the tests drive is the daemon that built it.
	drive := func(t *testing.T, e *env, dir, specs string) {
		// By its real path, as jkd knows it: macOS' temporary folders are behind a link, and Windows'
		// may be spelled by a short name. The page finds a project by its path's digest.
		dir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		if local := e.lookup("LOCALAPPDATA"); runtime.GOOS == "windows" {
			// Without that folder, Chrome's first start takes the profile it is given for the person's own
			// and refuses to be driven in it.
			if err := os.MkdirAll(local, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if r := e.jk(dir, "test"); r.code != 0 {
			t.Fatalf("the first run in %s: %s", dir, r)
		}
		h := e.httpClient(e.status())
		artifacts := t.TempDir()
		if keep := os.Getenv("JK_E2E_BROWSER_OUT"); keep != "" {
			artifacts = filepath.Join(keep, filepath.Base(dir))
		}
		given, _ := json.Marshal(map[string]any{
			"url": h.base, "token": h.token, "dir": dir, "jk": filepath.Join(bin, exe("jk")), "artifacts": artifacts,
			"browser": map[string]string{"name": browser.Name, "path": browser.Path},
		})
		args := []string{playwright, "test", specs}
		if only := os.Getenv("JK_E2E_BROWSER_RUN"); only != "" {
			args = append(args, "--grep", only, "--pass-with-no-tests")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		// Its report, case by case, is the test's own.
		out, err := e.command(ctx, web, []string{"JK_E2E_WEB=" + string(given)}, node, args...).CombinedOutput()
		t.Logf("%s", out)
		if err != nil {
			t.Fatalf("playwright: %v (JK_E2E_BROWSER_OUT=<dir> keeps its screenshots and traces)", err)
		}
	}
	parallel(t, generalSlots)
	t.Run("Go", func(t *testing.T) { drive(t, newEnv(t), browserProject(t), "e2e/go/") })
	t.Run("Java", func(t *testing.T) { drive(t, javaEnv(t), fixture(t, "javaapp"), "e2e/java/") })
}

// browserProject is a Go workspace whose tests wait while a file named hold is at its root, with the
// documents that the previews are tested on: a README that attacks the page, among them.
func browserProject(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "shop")
	for name, text := range map[string]string{
		"go.mod":         "module example.com/shop\n\ngo 1.25\n",
		"shop/shop.go":   "package shop\n\n// Total is the price of all.\nfunc Total(a, b int) int { return a + b }\n",
		"shop/edited.go": "package shop\n\nconst edited = 0\n",
		"shop/shop_test.go": `package shop

import (
	"os"
	"testing"
	"time"
)

func TestTotal(t *testing.T) {
	if got := Total(2, 3); got != 5 {
		t.Fatalf("Total(2, 3) = %d, want 5", got)
	}
}

func TestWaits(t *testing.T) {
	_ = edited
	for range 600 {
		if _, err := os.Stat("../hold"); err != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}
`,
		"docs/logo.svg": `<svg xmlns="http://www.w3.org/2000/svg" width="40" height="40"><script>window.owned = 1</script><circle cx="20" cy="20" r="18" fill="#00ff87"/></svg>`,
		"docs/guide.md": "# The guide\n\n[back up](../README.md)\n",
		"docs/flow.mmd": "sequenceDiagram\n  Client->>Daemon: build\n  Daemon-->>Client: the outcome\n",
		"docs/diagrams.md": "# Diagrams\n\n```mermaid\nflowchart LR\n  forever --> and --> ever\n```\n\nthe text between\n\n" +
			"```mermaid\nflowchart LR\n  one --> two\n```\n\n```mermaid\nflowchart nonsense ((\n```\n",
		"README.md": `# A hostile README

<div id="cover" class="fixed inset-0 z-50 bg-error" style="position:fixed;inset:0;z-index:99999;background:red">cover</div>
<style>body, header { display: none !important }</style>
<script>window.owned = 1; window.parent.owned = 1; window.top.location = 'https://evil.example/'</script>
<img src="x" onerror="window.owned = 1" alt="a missing picture">
<svg onload="window.owned = 1"><style>* { display: none }</style><a href="javascript:window.owned = 1"><text>svg</text></a></svg>
<form action="https://evil.example/"><input name="q"><button>go</button></form>
<iframe src="/"></iframe>
<meta http-equiv="refresh" content="0;url=https://evil.example/">
<base href="https://evil.example/">
<link rel="stylesheet" href="https://evil.example/a.css">

[to the end](#the-far-end) · [the guide](docs/guide.md) · [script](javascript:window.owned=1)

![the logo](docs/logo.svg) ![a badge](https://evil.example/badge.png)

` + "```mermaid\n%%{init: {\"themeCSS\": \"* { display: none } body { background: red }\"}}%%\nflowchart LR\n" +
			"  A[\"<img src=x onerror='window.owned = 1'>\"] --> B[\"<style>body { display: none }</style>b\"]\n  click A href \"javascript:window.owned = 1\"\n```\n\n" +
			strings.Repeat("A paragraph that takes room.\n\n", 60) + "## The far end\n\nthe text after it all\n",
	} {
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, file, text)
	}
	return dir
}

// jk builds this repository, its dashboard first and then the jk that embeds it, and that jk serves
// the page of the same build. Node and npm's packages come from the network, as in the gate's web stage.
func TestJkBuildsItselfWithItsDashboard(t *testing.T) {
	if _, err := exec.LookPath("npm"); err != nil {
		t.Skip("no npm on PATH, which installs the dashboard's packages")
	}
	e := newEnv(t)
	e.timeout = 15 * time.Minute
	e.online = true
	dir := copyWorkspace(t)
	if r := e.jk(dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build of this repository: %s", r)
	}
	page, err := os.ReadFile(filepath.Join(dir, "web", "dist", "index.html"))
	if err != nil {
		t.Fatalf("the build left no page: %v", err)
	}
	built := filepath.Join(dir, "target", "go", "bin", runtime.GOOS+"-"+runtime.GOARCH, exe("jk"))
	if _, err := os.Stat(built); err != nil {
		t.Fatal(err)
	}
	// Its own daemon, in the place of the one that built it.
	if r := e.jk(dir, "daemon", "stop"); r.code != 0 {
		t.Fatal(r)
	}
	if r := e.run(dir, nil, built, "daemon", "start"); r.code != 0 {
		t.Fatalf("the built jk's daemon: %s", r)
	}
	h := e.httpClient(e.status())
	resp, err := http.Get(h.base + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	served, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || !bytes.Equal(served, page) {
		t.Errorf("the built jk answers %s with a page of %d bytes; the build's has %d", resp.Status, len(served), len(page))
	}
}
