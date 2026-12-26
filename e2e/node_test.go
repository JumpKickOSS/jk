package e2e

import (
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

	nodepack "jumpkick.build/jk/packs/node"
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

// nodeLinked is a workspace of one Node member (web) whose one dependency is a package in its own
// tree (greet, "file:greet"), so npm ci needs no registry yet writes node_modules (a link to
// greet and the install marker, node_modules/.package-lock.json).
func nodeLinked(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "linked")
	writeFile(t, filepath.Join(dir, "jk.toml"), "name = \"linked\"\nversion = \"1.0.0\"\n\n[workspace]\nmembers = [\"web\"]\n")
	writeFile(t, filepath.Join(dir, "web/jk.toml"), "name = \"web\"\npack = \"node\"\n")
	writeFile(t, filepath.Join(dir, "web/package.json"), `{
  "name": "web",
  "version": "1.0.0",
  "private": true,
  "dependencies": { "greet": "file:greet" },
  "scripts": { "build": "node build.mjs" }
}
`)
	writeFile(t, filepath.Join(dir, "web/package-lock.json"), `{
  "name": "web",
  "version": "1.0.0",
  "lockfileVersion": 3,
  "requires": true,
  "packages": {
    "": { "name": "web", "version": "1.0.0", "dependencies": { "greet": "file:greet" } },
    "greet": { "version": "1.0.0" },
    "node_modules/greet": { "resolved": "greet", "link": true }
  }
}
`)
	writeFile(t, filepath.Join(dir, "web/greet/package.json"), "{ \"name\": \"greet\", \"version\": \"1.0.0\", \"main\": \"index.js\" }\n")
	writeFile(t, filepath.Join(dir, "web/greet/index.js"), "module.exports = () => \"hello\";\n")
	writeFile(t, filepath.Join(dir, "web/build.mjs"), `import fs from "node:fs";
import { createRequire } from "node:module";
const greet = createRequire(import.meta.url)("greet");
fs.mkdirSync("dist", { recursive: true });
fs.writeFileSync("dist/index.html", "<p>" + greet() + "</p>\n");
`)
	return dir
}

// TestNodeModulesAfterNewHome (JK-MHQCT): a node_modules an install under another jk home left
// (that home since deleted) does not stop the next home's build: the install is a miss there, npm
// ci runs over it and the build passes. So does an install that misses under the same home
// because package.json changed. Both once failed with "node_modules/.package-lock.json is a link
// (or not a directory)": the marker, a regular file, was judged as if it had to be a directory.
// Needs Node and npm on PATH (skips before any work without them); no registry, no network and
// no Java pack.
func TestNodeModulesAfterNewHome(t *testing.T) {
	for _, tool := range []string{"node", "npm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s on PATH: the node pack discovers Node there (it would download one otherwise)", tool)
		}
	}
	first := newEnv(t)
	dir := nodeLinked(t)
	marker := filepath.Join(dir, "web", "node_modules", ".package-lock.json")
	page := filepath.Join(dir, "web", "dist", "index.html")
	if r := first.jk(dir, "build"); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	if fi, err := os.Lstat(marker); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("npm ci left no install marker (%v): the test proves nothing", err)
	}

	// The home replaced: its daemon stopped and gone, the home deleted, a new one.
	first.removeHome()
	if _, err := os.Stat(first.home); !os.IsNotExist(err) {
		t.Fatalf("the first home is still there (%v): the test proves nothing", err)
	}
	if err := os.Remove(page); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t)
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build under a new home over the old node_modules: %s", r)
	}
	if b, err := os.ReadFile(page); err != nil || !strings.Contains(string(b), "hello") {
		t.Fatalf("the page was not built under the new home: %q %v", b, err)
	}

	// The same home, package.json changed: the install misses and runs over node_modules again.
	writeFile(t, filepath.Join(dir, "web/package.json"), `{
  "name": "web",
  "version": "1.0.1",
  "private": true,
  "dependencies": { "greet": "file:greet" },
  "scripts": { "build": "node build.mjs" }
}
`)
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build after package.json changed: %s", r)
	}
	if _, err := os.Lstat(filepath.Join(dir, "web", "node_modules", "greet")); err != nil {
		t.Errorf("node_modules lost its dependency: %v", err)
	}
}

// nodeDownloadVersion is the Node release TestNodeDownloaded pins exactly, so no Node already on
// the machine (PATH, nvm, C:\Program Files\nodejs) can stand in for the download.
const nodeDownloadVersion = "22.12.0"

// TestNodeDownloaded (JK-NJSY0): a Node member that pins a release exactly gets it downloaded from
// nodejs.org into jk's store for this platform (tar.xz on Linux and macOS, zip on Windows), its
// archive's sha256 checked against the release's SHASUMS256.txt, and its node and npm run the
// build; the next build, every action redone, downloads nothing. The test reads SHASUMS256.txt itself and compares the
// digest the store recorded with the line for this platform's archive. Network: JK_E2E_NETWORK=1.
func TestNodeDownloaded(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("downloads Node from nodejs.org: JK_E2E_NETWORK=1")
	}
	e := newEnv(t)
	dir := filepath.Join(t.TempDir(), "pinned")
	writeFile(t, filepath.Join(dir, "jk.toml"), "name = \"pinned\"\nversion = \"1.0.0\"\n\n[workspace]\nmembers = [\"web\"]\n")
	writeFile(t, filepath.Join(dir, "web/jk.toml"), "name = \"web\"\npack = \"node\"\n\n[node]\nversion = \"="+nodeDownloadVersion+"\"\n")
	writeFile(t, filepath.Join(dir, "web/package.json"), `{
  "name": "web",
  "version": "1.0.0",
  "private": true,
  "scripts": { "build": "node build.mjs" }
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
fs.writeFileSync("dist/version.txt", process.version + " " + (process.env.npm_config_user_agent || "") + "\n");
`)
	installing := func(r result) []string {
		var out []string
		for _, ev := range events(t, r.stdout) {
			if s, _ := ev["text"].(string); ev["type"] == "note" && strings.HasPrefix(s, "installing toolchain:node:") {
				out = append(out, s)
			}
		}
		return out
	}
	r := e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	notes := installing(r)
	t.Logf("download: %v", notes)
	if len(notes) != 1 || notes[0] != "installing toolchain:node:"+nodeDownloadVersion {
		t.Errorf("want one note installing toolchain:node:%s, got %v", nodeDownloadVersion, notes)
	}
	b, err := os.ReadFile(filepath.Join(dir, "web", "dist", "version.txt"))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the build ran: %s", strings.TrimSpace(string(b)))
	if !strings.HasPrefix(string(b), "v"+nodeDownloadVersion+" npm/") {
		t.Errorf("the build did not run on the downloaded node and its npm: %q", b)
	}

	// The store's install: its marker names the archive and the digest it was checked against.
	var marker string
	_ = filepath.WalkDir(e.home, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Name() == ".jk-toolchain.json" && filepath.Base(filepath.Dir(p)) == nodeDownloadVersion {
			marker = p
		}
		return nil
	})
	if marker == "" {
		t.Fatalf("no node %s install in the store under %s", nodeDownloadVersion, e.home)
	}
	var m struct {
		URL, SHA256 string
		Unverified  bool
	}
	mb, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(mb, &m); err != nil {
		t.Fatal(err)
	}
	t.Logf("installed %s from %s, sha256 %s", filepath.Dir(marker), m.URL, m.SHA256)
	if m.Unverified || m.SHA256 == "" {
		t.Fatalf("the install was not verified: %s", mb)
	}
	archive := m.URL[strings.LastIndex(m.URL, "/")+1:]
	want := map[string]string{"linux": "linux-", "darwin": "darwin-", "windows": "win-"}[runtime.GOOS]
	if want == "" || !strings.HasPrefix(archive, "node-v"+nodeDownloadVersion+"-"+want) {
		t.Errorf("downloaded %s on %s/%s", archive, runtime.GOOS, runtime.GOARCH)
	}
	sums := fetchText(t, nodepack.DistBase+"v"+nodeDownloadVersion+"/SHASUMS256.txt")
	listed := ""
	for _, line := range strings.Split(sums, "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[1] == archive {
			listed = f[0]
		}
	}
	t.Logf("SHASUMS256.txt lists %s  %s", listed, archive)
	if listed == "" || listed != m.SHA256 {
		t.Errorf("SHASUMS256.txt lists %q for %s, the store recorded %s", listed, archive, m.SHA256)
	}

	// The next build finds the install: nothing is downloaded again.
	if err := os.RemoveAll(filepath.Join(dir, "web", "dist")); err != nil {
		t.Fatal(err)
	}
	if r = e.jk(dir, "-O", "jsonl", "build", "-r"); r.code != 0 {
		t.Fatalf("second build: %s", r)
	}
	if notes := installing(r); len(notes) != 0 {
		t.Errorf("the second build downloaded Node again: %v", notes)
	}
}

func fetchText(t *testing.T, url string) string {
	t.Helper()
	c := &http.Client{Timeout: time.Minute}
	resp, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: %s", url, resp.Status)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestNodeFrontEndNonASCIIName: a front end's file whose name the locale cannot spell is in the jar
// of the member that ships it, under its own name.
func TestNodeFrontEndNonASCIIName(t *testing.T) {
	for _, tool := range []string{"node", "npm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s on PATH", tool)
		}
	}
	parallel(t, jvmSlots)
	const plain = "[java.dependencies]\n"
	const boot = "[java.spring-boot]\nversion = \"4.1.2\"\n\n" + plain + "spring-boot = { group = \"org.springframework.boot\" }\n"
	for _, c := range []struct {
		name, deps string
		env        func(*testing.T) *env
		classes    string // where the jar holds the classes
		locale     []string
	}{
		{"C", plain, javaEnv, "", []string{"LC_ALL=C"}},
		{"no locale", plain, javaEnv, "", nil}, // a test's environment holds no LANG and no LC_
		{"UTF-8", plain, javaEnv, "", []string{"LC_ALL=C.UTF-8"}},
		{"Boot, no locale", boot, springBootEnv, "BOOT-INF/classes/", nil},
		{"Boot, UTF-8", boot, springBootEnv, "BOOT-INF/classes/", []string{"LC_ALL=C.UTF-8"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := c.env(t)
			log := filepath.Join(t.TempDir(), "builds.log")
			e.vars = append(append(e.vars, "JK_E2E_NODE_LOG="+log), c.locale...)
			dir := nodeShop(t, log)
			app := filepath.Join(dir, "app/jk.toml")
			write(t, app, strings.Replace(read(t, app), plain, c.deps, 1))
			mjs := filepath.Join(dir, "web/build.mjs")
			// Two names that would read alike where neither can be spelled.
			write(t, mjs, read(t, mjs)+"fs.mkdirSync(\"dist/été\", { recursive: true });\nfor (const n of [\"données\", \"donnèes\"]) fs.writeFileSync(`dist/été/${n}.json`, \"{}\\n\");\n")
			if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
				t.Fatalf("jk build: %s", r)
			}
			b, err := os.ReadFile(findOut(t, dir, "app-1.0.0-SNAPSHOT.jar"))
			if err != nil {
				t.Fatal(err)
			}
			for _, n := range []string{"données", "donnèes"} {
				if entry := c.classes + "static/été/" + n + ".json"; !zipHas(t, b, entry) {
					t.Errorf("the jar has no %s: %q", entry, zipNames(t, b))
				}
			}
		})
	}
}

// TestNodeFrontEndNonASCIIDirectory: a front end in a directory whose name the locale cannot spell,
// or spells otherwise, is in the jar of the member that ships it, whose own resources are too. It was
// left out, and nothing said so.
func TestNodeFrontEndNonASCIIDirectory(t *testing.T) {
	for _, tool := range []string{"node", "npm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s on PATH", tool)
		}
	}
	parallel(t, jvmSlots)
	for name, locale := range narrowLocales {
		t.Run(name, func(t *testing.T) { nodeFrontEndNonASCIIDirectory(t, locale) })
	}
}

func nodeFrontEndNonASCIIDirectory(t *testing.T, locale []string) {
	skipWithoutLatin1(t, locale)
	e := javaEnv(t)
	log := filepath.Join(t.TempDir(), "builds.log")
	e.vars = append(append(e.vars, "JK_E2E_NODE_LOG="+log), locale...)
	dir := nodeShop(t, log)
	if err := os.Rename(filepath.Join(dir, "web"), filepath.Join(dir, "vitrine-été")); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"jk.toml", "app/jk.toml"} {
		write(t, filepath.Join(dir, f), strings.ReplaceAll(read(t, filepath.Join(dir, f)), `"web"`, `"vitrine-été"`))
	}
	writeFile(t, filepath.Join(dir, "app/src/main/resources/réglages.txt"), "x\n")
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	b, err := os.ReadFile(findOut(t, dir, "app-1.0.0-SNAPSHOT.jar"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"static/index.html", "réglages.txt"} {
		if !zipHas(t, b, entry) {
			t.Errorf("the jar has no %s: %q", entry, zipNames(t, b))
		}
	}
}

// narrowLocales are the ones that cannot spell every path: none, as a service or a container has (a
// test's environment holds no LANG and no LC_), and one of a single byte a character.
var narrowLocales = map[string][]string{"no locale": nil, "Latin-1": {"LC_ALL=en_US.ISO-8859-1"}}

// skipWithoutLatin1 skips where locale asks for ISO-8859-1 and it is not installed: a program that
// asks for it there runs in the C locale.
func skipWithoutLatin1(t *testing.T, locale []string) {
	t.Helper()
	if len(locale) == 0 {
		return
	}
	cmd := exec.Command("locale", "charmap")
	cmd.Env = append(os.Environ(), locale...)
	if b, err := cmd.Output(); err != nil || !strings.Contains(string(b), "8859-1") {
		t.Skipf("no en_US.ISO-8859-1 locale on this machine (%q, %v)", b, err)
	}
}
