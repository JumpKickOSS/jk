package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// nodeShop is a workspace of a Node front end (web: npm, a build script that writes dist/, node
// --test tests) and a Java member (app) that depends on it and carries its files under static/.
// The package has no dependencies, so npm ci needs no registry. log is where the build script
// appends a line each time it runs.
func nodeShop(t *testing.T, log string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "shop")
	writeFile(t, filepath.Join(dir, "jk.toml"), "name = \"shop\"\nversion = \"1.0.0\"\n\n[workspace]\nmembers = [\"web\", \"app\"]\n")
	writeFile(t, filepath.Join(dir, "web/jk.toml"), "name = \"web\"\npack = \"node\"\n\n[node]\nversion = 18\n")
	writeFile(t, filepath.Join(dir, "web/package.json"), `{
  "name": "web",
  "version": "1.0.0",
  "private": true,
  "scripts": { "build": "node build.mjs", "test": "node --test" }
}
`)
	writeFile(t, filepath.Join(dir, "web/package-lock.json"), `{
  "name": "web",
  "version": "1.0.0",
  "lockfileVersion": 3,
  "requires": true,
  "packages": { "": { "name": "web", "version": "1.0.0" } }
}
`)
	writeFile(t, filepath.Join(dir, "web/build.mjs"), `import fs from "node:fs";
fs.mkdirSync("dist", { recursive: true });
fs.copyFileSync("src/index.html", "dist/index.html");
fs.appendFileSync(`+"`${process.env.JK_E2E_NODE_LOG}`"+`, "build\n");
`)
	writeFile(t, filepath.Join(dir, "web/src/index.html"), "<p>hello</p>\n")
	writeFile(t, filepath.Join(dir, "web/test/page.test.mjs"), `import test from "node:test";
import assert from "node:assert";
import fs from "node:fs";
test("the page greets", () => assert.match(fs.readFileSync("src/index.html", "utf8"), /hello|bye/));
`)
	writeFile(t, filepath.Join(dir, "app/jk.toml"), `name = "app"

[java]
group = "com.example"
version = 25

[java.dependencies]
web = { workspace = true }

[java.application]
main = "app.Main"
`)
	writeFile(t, filepath.Join(dir, "app/src/main/java/app/Main.java"), `package app;

/** Prints its page. */
public final class Main {
    private Main() {}

    /** Prints static/index.html from the classpath. */
    public static void main(String[] args) throws Exception {
        try (var in = Main.class.getResourceAsStream("/static/index.html")) {
            System.out.print(new String(in.readAllBytes(), java.nio.charset.StandardCharsets.UTF_8));
        }
    }
}
`)
	if err := os.WriteFile(log, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func lines(t *testing.T, p string) int {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "\n")
}

// TestNodeFrontEnd: the front end is built by the node pack on a discovered Node, keyed and
// cached, its static files ride in the Java member's jar under static/, its tests report through
// JUnit, a no-op build starts nothing, an edit of the front end rebuilds it, and a front end jk
// cannot install exactly fails the build loudly.
func TestNodeFrontEnd(t *testing.T) {
	for _, tool := range []string{"node", "npm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s on PATH: the node pack discovers Node there (it would download one otherwise)", tool)
		}
	}
	e := javaEnv(t)
	log := filepath.Join(t.TempDir(), "builds.log")
	e.vars = append(e.vars, "JK_E2E_NODE_LOG="+log)
	dir := nodeShop(t, log)

	r := firstJavaBuild(t, e, dir, "build")
	if r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	if n := lines(t, log); n != 1 {
		t.Fatalf("the build script ran %d times, want 1", n)
	}
	jar := func() []byte {
		b, err := os.ReadFile(findOut(t, dir, "app-1.0.0-SNAPSHOT.jar"))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if b := jar(); !zipHas(t, b, "static/index.html") {
		t.Fatalf("the app jar has no static/index.html: %v", zipNames(t, b))
	}
	if strings.Contains(r.stdout+r.stderr, "built without node") {
		t.Errorf("the front end is still reported unbuilt: %s", r)
	}

	// The tests report through JUnit.
	r = e.jk(dir, "-O", "jsonl", "test", "--rerun")
	if r.code != 0 || !strings.Contains(r.stdout, "the page greets") {
		t.Fatalf("jk test: the Node case is not reported: %s", r)
	}

	// A no-op build runs no Node step.
	r = e.jk(dir, "build")
	if r.code != 0 {
		t.Fatalf("no-op build: %s", r)
	}
	if n := lines(t, log); n != 1 {
		t.Errorf("a no-op build ran the build script (%d runs)", n)
	}

	// An edit of the front end rebuilds it, and the jar carries the new page.
	writeFile(t, filepath.Join(dir, "web/src/index.html"), "<p>bye</p>\n")
	if r = e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build after an edit: %s", r)
	}
	if n := lines(t, log); n != 2 {
		t.Errorf("the build script ran %d times after an edit, want 2", n)
	}
	if r = e.jk(dir, "run", "-m", "app"); r.code != 0 || !strings.Contains(r.stdout, "<p>bye</p>") {
		t.Errorf("jk run -m app does not serve the new page: %s", r)
	}

	// The build output deleted: restored from the cache, the script does not run.
	if err := os.RemoveAll(filepath.Join(dir, "web", "dist")); err != nil {
		t.Fatal(err)
	}
	if r = e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build after dist was deleted: %s", r)
	}
	if _, err := os.Stat(filepath.Join(dir, "web", "dist", "index.html")); err != nil || lines(t, log) != 2 {
		t.Errorf("dist was not restored from the cache (runs %d): %v", lines(t, log), err)
	}

	// No lock: the build fails, naming the step that fixes it; nothing is silently skipped.
	if err := os.Remove(filepath.Join(dir, "web", "package-lock.json")); err != nil {
		t.Fatal(err)
	}
	r = e.jk(dir, "build")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "no package-lock.json") {
		t.Errorf("a front end without a lock built green or said nothing: %s", r)
	}
}
