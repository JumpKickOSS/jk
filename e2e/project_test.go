package e2e

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestJavaNew makes projects from the Java pack's templates through the real jk and jkd: a project
// of its own (jkd's format, the seeded .gitignore, AGENTS.md wired), a dry run that writes
// nothing, a member of a jkd-format workspace (listed in the root's members, the root's identity
// left to the root), the template list and lint; the new project builds, its tests pass and
// jk guard runs the starter guard pack its template extends.
func TestJavaNew(t *testing.T) {
	e := javaEnv(t)
	top := t.TempDir()
	// A repository's top: the climb for a project to join stops here.
	if err := os.Mkdir(filepath.Join(top, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	r := e.jk(top, "new", "-t", "library", "-U", "com.acme", "demo")
	if r.code != 0 {
		t.Fatalf("jk new: %s", r)
	}
	demo := filepath.Join(top, "demo")
	manifest := read(t, filepath.Join(demo, "jk.toml"))
	for _, want := range []string{"name = \"demo\"", "[java]", "group = \"com.acme\"", "[java.nullness]", "[test.suites.network]", "[format]"} {
		if !strings.Contains(manifest, want) {
			t.Errorf("jk.toml has no %q:\n%s", want, manifest)
		}
	}
	if top := topLevel(manifest); strings.Contains(top, "group") || strings.Contains(top, "java") || strings.Contains(manifest, "\n[nullness]") {
		t.Errorf("jk.toml is in jk's flat format:\n%s", manifest)
	}
	for _, f := range []string{".gitignore", "AGENTS.md", "src/main/java/com/acme/Greeter.java", "src/test/java/com/acme/GreeterTest.java"} {
		if _, err := os.Stat(filepath.Join(demo, f)); err != nil {
			t.Errorf("jk new wrote no %s: %v\n%s", f, err, r)
		}
	}
	if !strings.Contains(r.stdout, "New Project") || !strings.Contains(r.stdout, "AGENTS.md") {
		t.Errorf("jk new's report: %s", r)
	}
	if r := e.jk(top, "new", "demo"); r.code == 0 {
		t.Errorf("jk new over an existing project succeeded: %s", r)
	}

	// No group given: as jk new, a project of its own takes it from the git user's email.
	writeAll(t, filepath.Join(e.user, ".gitconfig"), "[user]\n\tname = Made Up\n\temail = made-up@users.noreply.github.com\n")
	// The pack's processes read the private HOME, not the account's (the JVM's user.home is the
	// password database's unless the host sets it).
	if r := e.jk(top, "new", "-t", "library", "guessed"); r.code != 0 || !strings.Contains(read(t, filepath.Join(top, "guessed", "jk.toml")), "group = \"io.github.madeup\"") {
		t.Errorf("jk new without --group: %s\n%s", r, read(t, filepath.Join(top, "guessed", "jk.toml")))
	}

	r = e.jk(top, "new", "--dry-run", "-t", "app", "preview")
	if r.code != 0 || !strings.Contains(r.stdout, "would write jk.toml") || !strings.Contains(r.stdout, "[java]") {
		t.Fatalf("jk new --dry-run: %s", r)
	}
	if _, err := os.Stat(filepath.Join(top, "preview")); err == nil {
		t.Fatal("jk new --dry-run wrote the project")
	}

	// A member of a workspace in jkd's format: the root's group, version and Java level are the
	// member's by inheritance, so the member's manifest leaves them out, as jk's does.
	ws := filepath.Join(top, "ws")
	writeAll(t, filepath.Join(ws, "jk.toml"), "name = \"ws\"\nversion = \"1.2.0\"\n\n[java]\nversion = 25\ngroup = \"com.acme\"\n\n[workspace]\nmembers = []\n")
	r = e.jk(ws, "new", "-t", "library", "core")
	if r.code != 0 || !strings.Contains(r.stdout, "New Member") {
		t.Fatalf("jk new (member): %s", r)
	}
	if root := read(t, filepath.Join(ws, "jk.toml")); !strings.Contains(root, "members = [\"core\"]") {
		t.Fatalf("the root does not list the member:\n%s", root)
	}
	member := read(t, filepath.Join(ws, "core", "jk.toml"))
	if !strings.Contains(member, "name = \"core\"") || strings.Contains(member, "group") || strings.Contains(member, "version = ") {
		t.Errorf("the member's manifest keeps what the root gives it:\n%s", member)
	}
	if _, err := os.Stat(filepath.Join(ws, "core", "AGENTS.md")); err == nil {
		t.Error("a member was wired for agents (its workspace root is)")
	}
	if r := e.jk(ws, "new", "-N", "-t", "library", "alone"); r.code != 0 || strings.Contains(read(t, filepath.Join(ws, "jk.toml")), "alone") {
		t.Errorf("jk new -N listed the project in the workspace: %s", r)
	}

	r = e.jk(top, "template", "list")
	if r.code != 0 || !strings.Contains(r.stdout, "app") || !strings.Contains(r.stdout, "library") {
		t.Fatalf("jk template list: %s", r)
	}
	bad := filepath.Join(top, "templates", "broken.g8")
	writeAll(t, filepath.Join(bad, ".jk-template.toml"), "language = \"java\"\nname = \"broken\"\n\n[[ask]]\nkey = \"x\"\nkind = \"nonsense\"\n")
	writeAll(t, filepath.Join(bad, "src", "main", "g8", "jk.toml"), "name = \"$name$\"\n")
	if r := e.jk(top, "template", "lint", "templates"); r.code == 0 {
		t.Errorf("jk template lint passed a broken template: %s", r)
	}

	// The MCP tool new: the same templates and the same project.
	c := e.mcp(top)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	if text, isErr := c.tool("new", map[string]any{"action": "templates", "dir": top}); isErr || !strings.Contains(text, "library (java)") {
		t.Fatalf("new(action=templates): %v %s", isErr, text)
	}
	text, isErr := c.tool("new", map[string]any{"name": "viamcp", "template": "library", "dir": top, "group": "com.acme"})
	if isErr || !strings.Contains(text, "created "+filepath.Join(top, "viamcp")) || !strings.Contains(text, "bind {dir:") {
		t.Fatalf("new: %v %s", isErr, text)
	}
	for _, f := range []string{"jk.toml", "AGENTS.md", "src/main/java/com/acme/Greeter.java"} {
		if _, err := os.Stat(filepath.Join(top, "viamcp", f)); err != nil {
			t.Errorf("new (MCP) wrote no %s: %v", f, err)
		}
	}

	if os.Getenv("JK_E2E_NETWORK") != "1" {
		// Offline, the tools [java.nullness] brings (Error Prone, NullAway) are not in the seeded
		// stores: the project builds and tests with JSpecify alone in their place.
		t.Log("JK_E2E_NETWORK unset: the new project is built with JSpecify in place of its [java.nullness] table")
		m := read(t, filepath.Join(demo, "jk.toml"))
		write(t, filepath.Join(demo, "jk.toml"), strings.Replace(m, "[java.nullness]\n", "[java.dependencies]\njspecify = \"1.0.0\"\n", 1))
	}
	r = firstJavaBuild(t, e, demo, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Fatalf("jk test in the new project: %s", r)
	}
	if n := passedCases(t, r.stdout); n == 0 {
		t.Fatalf("jk test in the new project ran no passing test:\n%s", r)
	}
	noJFRNote(t, "jk test", r)
	// jk build, as a user's first command in the new project: its test step's output (replayed or
	// run again) carries nothing of jk's recording of what the suite read.
	r = e.jk(demo, "build", "-F")
	if r.code != 0 {
		t.Fatalf("jk build in the new project: %s", r)
	}
	noJFRNote(t, "jk build", r)

	// jk guard, as a new user's agent runs it next: the starter pack the template extends ships in
	// the pack, is pinned in jkd's lock ([[pack.java.guards]]) and its rules load and pass.
	noFormatFirstOffline(t, demo)
	starterPackGuard(t, e, demo)
}

// noFormatFirstOffline turns [format] enforce off in dir's jk.toml when the test is offline, and
// says so: the formatters' jars (google-java-format 1.34.1 among them) are in none of this
// machine's stores, so the pass jk guard runs first could only fail there, and a failed step fails
// the verb (TestJavaGuardOfflineFormatFails). With JK_E2E_NETWORK=1 the pass fetches them and runs.
func noFormatFirstOffline(t *testing.T, dir string) {
	t.Helper()
	if os.Getenv("JK_E2E_NETWORK") == "1" {
		return
	}
	f := filepath.Join(dir, "jk.toml")
	b, err := os.ReadFile(f)
	if err != nil {
		return
	}
	lines := strings.Split(string(b), "\n")
	in, changed := false, false
	for i, l := range lines {
		trim := strings.TrimSpace(l)
		if strings.HasPrefix(trim, "[") {
			in = trim == "[format]"
			continue
		}
		if k, v, ok := strings.Cut(trim, "="); in && ok && strings.TrimSpace(k) == "enforce" && strings.HasPrefix(strings.TrimSpace(v), "true") {
			lines[i] = "enforce = false"
			changed = true
		}
	}
	if !changed {
		return
	}
	if err := os.WriteFile(f, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("JK_E2E_NETWORK unset: [format] enforce off in %s (the formatters' jars are not in the seeded stores)", f)
}

// starterPackGuard runs jk guard in a project made from a template that extends the library
// starter pack: the pin is in jkd's lock and the pack's rules run; an edit to `extends` moves the
// pin on the next run; a version nobody serves is refused by name.
func starterPackGuard(t *testing.T, e *env, dir string) {
	t.Helper()
	rulesFile := filepath.Join(dir, "jk-guards.toml")
	rules := read(t, rulesFile)
	m := regexp.MustCompile(`"cc\.jumpkick\.guards:library:([^"]+)"`).FindStringSubmatch(rules)
	if m == nil {
		t.Fatalf("the template's jk-guards.toml extends no library starter pack:\n%s", rules)
	}
	version := m[1]
	// jk guard explain must unpack the pinned starter pack on a fresh project before jk guard has run.
	if r := e.jk(dir, "-O", "jsonl", "guard", "explain"); r.code != 0 || !strings.Contains(r.stdout, "5 rules") {
		t.Fatalf("jk guard explain before jk guard (the library pack's 5 rules): %s", r)
	}
	r := e.jk(dir, "-O", "jsonl", "guard")
	if r.code != 0 || !strings.Contains(r.stdout, "5 rules over 1 member, clean") {
		t.Fatalf("jk guard in the new project (the library pack's 5 rules): %s", r)
	}
	lock := read(t, filepath.Join(dir, "jk-lock.toml"))
	for _, want := range []string{"[[pack.java.guards]]", `pack = "cc.jumpkick.guards:library"`, `source = "pack:java"`, `version = "` + version + `"`} {
		if !strings.Contains(lock, want) {
			t.Errorf("jk-lock.toml has no %s:\n%s", want, lock)
		}
	}
	write(t, rulesFile, strings.Replace(rules, "cc.jumpkick.guards:library:", "cc.jumpkick.guards:monorepo:", 1))
	if r := e.jk(dir, "-O", "jsonl", "guard"); r.code != 0 || !strings.Contains(r.stdout, "4 rules over 1 member, clean") {
		t.Errorf("jk guard after extends moved to the monorepo pack (its 4 rules): %s", r)
	}
	if lock := read(t, filepath.Join(dir, "jk-lock.toml")); !strings.Contains(lock, `pack = "cc.jumpkick.guards:monorepo"`) || strings.Contains(lock, `pack = "cc.jumpkick.guards:library"`) {
		t.Errorf("jk-lock.toml does not pin the monorepo pack alone:\n%s", lock)
	}
	// A starter pack pinned at another version than this jk's is refused, naming the pin that takes
	// this jk's: the starter packs ship inside the pack at its version alone.
	write(t, rulesFile, strings.Replace(rules, "cc.jumpkick.guards:library:"+version, "cc.jumpkick.guards:library:0.0.1", 1))
	if r := e.jk(dir, "-O", "jsonl", "guard"); r.code == 0 || !strings.Contains(r.stdout, "cc.jumpkick.guards:library:0.0.1") ||
		!strings.Contains(r.stdout, "pin cc.jumpkick.guards:library:"+version+" in [guards] extends, then run `jk lock`") {
		t.Errorf("jk guard with a starter pack at another version: want the refusal naming the pin to write: %s", r)
	}
	write(t, rulesFile, rules)
	// A pin jk-lock.toml holds whose jar nothing serves any more (gone from its repository): jk lock keeps the row and fails naming the pack, never drops it,
	// which would leave jk guard saying "run jk lock" for ever (JK-NRF9X).
	lockFile := filepath.Join(dir, "jk-lock.toml")
	lockBefore := read(t, lockFile)
	write(t, rulesFile, strings.Replace(rules, "cc.jumpkick.guards:library:"+version, "com.acme.gone:rules:1.0.0", 1))
	pinned := lockBefore + "\n[[pack.java.guards]]\npack = \"com.acme.gone:rules\"\nroot = \".\"\nsha256 = \"" +
		strings.Repeat("ab", 32) + "\"\nsource = \"acme+https://repo.acme.invalid/\"\nversion = \"1.0.0\"\n"
	write(t, lockFile, pinned)
	if r := e.jk(dir, "-O", "jsonl", "lock"); r.code == 0 || !strings.Contains(r.stdout, "com.acme.gone:rules:1.0.0") || !strings.Contains(r.stdout, "keeps its pin") {
		t.Errorf("jk lock over a pin nothing serves: want a failure naming it and keeping its row: %s", r)
	}
	if got := read(t, lockFile); got != pinned {
		t.Errorf("jk lock that failed over a pin nothing serves rewrote jk-lock.toml:\n%s", got)
	}
	write(t, lockFile, lockBefore)
	write(t, rulesFile, rules)
}

// noJFRNote fails when output holds the start-up note of a JFR recording (the test JVMs record
// what the suite reads): "[jfr,startup] Started recording 1 ...", "Use jcmd ... JFR.dump".
func noJFRNote(t *testing.T, what string, r result) {
	t.Helper()
	for _, s := range []string{"jfr,startup", "Started recording", "JFR.dump"} {
		if strings.Contains(r.stdout, s) || strings.Contains(r.stderr, s) {
			t.Errorf("%s output holds JFR's start-up note (%q):\n%s", what, s, r)
			return
		}
	}
}

// passedCases counts the passing test cases of -O jsonl output.
func passedCases(t *testing.T, out string) int {
	t.Helper()
	n := 0
	for _, ev := range events(t, out) {
		if res, ok := ev["result"].(map[string]any); ok && ev["type"] == "test-case" && res["outcome"] == "passed" {
			n++
		}
	}
	return n
}

// TestJavaImportBesideBothTools: a directory with Maven's and Gradle's build files and both
// wrappers (spring-petclinic, spock-example) is one jk build refuses until a jk.toml chooses; jk
// import is how that jk.toml is written. `jk import pom.xml` imports the POM; `jk import` with no
// file says which files it could import. No Gradle runs.
func TestJavaImportBesideBothTools(t *testing.T) {
	packs := javaPacks(t)
	parallel(t, jvmSlots)
	e := newEnv(t)
	e.vars = append(e.vars, "JK_PACKS="+packs, "JAVA_HOME="+jdkHome())
	dir := filepath.Join(t.TempDir(), "both")
	copyTree(t, filepath.Join("testdata", "gradlebuild"), dir)
	writeAll(t, filepath.Join(dir, "pom.xml"), "<project><modelVersion>4.0.0</modelVersion><groupId>x</groupId><artifactId>both</artifactId><version>1</version></project>\n")
	writeAll(t, filepath.Join(dir, "mvnw"), "#!/bin/sh\nexit 3\n")
	writeAll(t, filepath.Join(dir, "gradlew"), "#!/bin/sh\nexit 3\n")

	r := e.jk(dir, "import", "--offline")
	if r.code == 0 {
		t.Fatalf("jk import with no file chose one of two tools: %s", r)
	}
	for _, w := range []string{"each with its wrapper", "jk import pom.xml", "jk import settings.gradle"} {
		if !strings.Contains(r.stderr, w) {
			t.Errorf("jk import's refusal lacks %q:\n%s", w, r)
		}
	}
	if strings.Contains(r.stderr, "add a jk.toml") {
		t.Errorf("jk import's refusal tells the person to write the jk.toml it writes:\n%s", r)
	}
	r = e.jk(dir, "import", "pom.xml", "--offline")
	if r.code != 0 {
		t.Fatalf("jk import pom.xml beside both tools' files and wrappers: %s", r)
	}
	if m := read(t, filepath.Join(dir, "jk.toml")); !strings.Contains(m, `name     = "both"`) {
		t.Errorf("the jk.toml is not the POM's:\n%s", m)
	}
}

// TestJavaImport imports a Maven build through the real jk and jkd: jk.toml in jkd's format,
// refused over an existing one without --overwrite, a dry run that writes nothing, and the
// imported project builds and its tests pass.
func TestJavaImport(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "pom.xml"), `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.acme</groupId>
  <artifactId>legacy</artifactId>
  <version>1.4.0</version>
  <properties>
    <maven.compiler.release>25</maven.compiler.release>
  </properties>
  <dependencies>
    <dependency>
      <groupId>org.apache.commons</groupId>
      <artifactId>commons-lang3</artifactId>
      <version>3.21.0</version>
    </dependency>
    <dependency>
      <groupId>org.junit.jupiter</groupId>
      <artifactId>junit-jupiter</artifactId>
      <version>6.1.3</version>
      <scope>test</scope>
    </dependency>
  </dependencies>
</project>
`)
	writeAll(t, filepath.Join(dir, "src/main/java/com/acme/Legacy.java"), "package com.acme;\n\npublic final class Legacy {\n    public static String shout(String s) {\n        return org.apache.commons.lang3.StringUtils.upperCase(s);\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "src/test/java/com/acme/LegacyTest.java"), "package com.acme;\n\nimport static org.junit.jupiter.api.Assertions.assertEquals;\n\nimport org.junit.jupiter.api.Test;\n\nclass LegacyTest {\n    @Test\n    void shouts() {\n        assertEquals(\"HI\", Legacy.shout(\"hi\"));\n    }\n}\n")

	mcpSession := func() *mcpClient {
		c := e.mcp(dir)
		c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
			"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
		c.notify("notifications/initialized")
		return c
	}
	// An import evaluates the project's own build: on the agent channel, where nobody was asked,
	// it is refused until the operator allows it in their own config.toml.
	if text, isErr := mcpSession().tool("import", map[string]any{"dir": dir, "preview": true}); !isErr || !strings.Contains(text, "jk import") || !strings.Contains(text, "[agent] import = true") {
		t.Fatalf("import over MCP without the operator's leave: %v %s", isErr, text)
	}
	write(t, filepath.Join(e.home, "config.toml"), "[agent]\nimport = true\n")
	e.stopDaemon()
	if text, isErr := mcpSession().tool("import", map[string]any{"dir": dir, "preview": true}); isErr || !strings.Contains(text, "would write "+filepath.Join(dir, "jk.toml")) {
		t.Fatalf("import(preview) over MCP: %v %s", isErr, text)
	}
	r := e.jk(dir, "import", "--dry-run")
	if r.code != 0 || !strings.Contains(r.stdout, "would write") {
		t.Fatalf("jk import --dry-run: %s", r)
	}
	if _, err := os.Stat(filepath.Join(dir, "jk.toml")); err == nil {
		t.Fatal("jk import --dry-run wrote jk.toml")
	}
	r = e.jk(dir, "import")
	if r.code != 0 {
		t.Fatalf("jk import: %s", r)
	}
	// The console's envelope opens with a blank line; the notice is the first line after it.
	if first, _, _ := strings.Cut(strings.TrimLeft(r.stderr, "\n"), "\n"); !strings.Contains(first, "runs a Gradle build's scripts") {
		t.Errorf("jk import's first line does not say it runs the project's build: %q", first)
	}
	manifest := read(t, filepath.Join(dir, "jk.toml"))
	for _, want := range []string{"name     = \"legacy\"", "version  = \"1.4.0\"", "[java]", "group    = \"com.acme\"", "version  = 25", "[java.dependencies]", "commons-lang3", "[java.test-dependencies]", "junit-jupiter"} {
		if !strings.Contains(manifest, want) {
			t.Errorf("the imported jk.toml has no %q:\n%s", want, manifest)
		}
	}
	if top := topLevel(manifest); strings.Contains("\n"+manifest, "\n[dependencies]") || strings.Contains(top, "java") || strings.Contains(top, "group") {
		t.Errorf("the imported jk.toml is in jk's flat format:\n%s", manifest)
	}
	if _, err := os.Stat(filepath.Join(dir, "AGENTS.md")); err != nil {
		t.Errorf("jk import did not wire agents: %v", err)
	}
	if r := e.jk(dir, "import"); r.code == 0 {
		t.Fatalf("jk import over an existing jk.toml succeeded: %s", r)
	}
	r = firstJavaBuild(t, e, dir, "-O", "jsonl", "test")
	if r.code != 0 {
		t.Fatalf("jk test of the imported project: %s", r)
	}
	passed := passedCases(t, r.stdout)
	if passed != 1 {
		t.Fatalf("jk test of the imported project ran %d passing tests, want 1:\n%s", passed, r)
	}
}

// TestJavaImportKeepsLint imports a POM whose build runs Checkstyle (commons-text's and
// commons-lang's do, through commons-parent): the import writes [java.lint] from the plugin's
// configuration, says once that it runs under jk guard, and the pack runs it there (jk's lint
// plugin through the bridge). Before, the pack refused the table and the import left it out (docs/scoreboard.md).
func TestJavaImportKeepsLint(t *testing.T) {
	e := pluginEnv(t, "lint", nil)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "pom.xml"), `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.acme</groupId>
  <artifactId>linted</artifactId>
  <version>1.0.0</version>
  <properties>
    <maven.compiler.release>25</maven.compiler.release>
  </properties>
  <dependencies>
    <dependency>
      <groupId>org.apache.commons</groupId>
      <artifactId>commons-lang3</artifactId>
      <version>3.21.0</version>
    </dependency>
  </dependencies>
  <build>
    <plugins>
      <plugin>
        <groupId>org.apache.maven.plugins</groupId>
        <artifactId>maven-checkstyle-plugin</artifactId>
        <version>3.6.0</version>
        <configuration><configLocation>checkstyle.xml</configLocation></configuration>
        <executions><execution><goals><goal>check</goal></goals></execution></executions>
      </plugin>
    </plugins>
  </build>
</project>
`)
	writeAll(t, filepath.Join(dir, "checkstyle.xml"), "<?xml version=\"1.0\"?>\n<!DOCTYPE module PUBLIC \"-//Checkstyle//DTD Checkstyle Configuration 1.3//EN\" \"https://checkstyle.org/dtds/configuration_1_3.dtd\">\n<module name=\"Checker\"/>\n")
	writeAll(t, filepath.Join(dir, "src/main/java/com/acme/Linted.java"), "package com.acme;\n\npublic final class Linted {\n    public static String shout(String s) {\n        return org.apache.commons.lang3.StringUtils.upperCase(s);\n    }\n}\n")
	r := e.jk(dir, "import")
	if r.code != 0 {
		t.Fatalf("jk import: %s", r)
	}
	if strings.Contains(r.stdout+r.stderr, "[lint] not written") {
		t.Errorf("jk import left [lint] out:\n%s", r)
	}
	if n := strings.Count(r.stdout+r.stderr, "runs under `jk guard`"); n != 1 {
		t.Errorf("jk import: want it to say once that the lint runs under jk guard, said %d times:\n%s", n, r)
	}
	if manifest := read(t, filepath.Join(dir, "jk.toml")); !strings.Contains(manifest, "[java.lint]") || !strings.Contains(manifest, "checkstyle.xml") {
		t.Errorf("the imported jk.toml has no lint table naming the POM's rule set:\n%s", manifest)
	}
	r = firstJavaBuild(t, e, dir, "-O", "jsonl", "guard")
	if r.code != 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skipf("Checkstyle is not in the local stores (set JK_E2E_NETWORK=1):\n%s", r)
	}
	if r.code != 0 {
		t.Fatalf("jk guard of the imported project: %s", r)
	}
	if st := stepStatuses(t, r.stdout); st[". linted:java:plugin:lint-checkstyle"] != "succeeded" {
		t.Errorf("the imported lint did not run: %v", st)
	}
}

// TestJavaImportParentPins imports a multi-module Maven build whose parent pins a dependency in
// <dependencyManagement> for the modules that use it without a version (gson's, assertj's and
// guava's do): the import writes the pin to the root's [workspace.java.dependencies] and
// `name.workspace = true` in each member, and the pack reads and resolves those references
// against that catalog. Both used to fail: "names no Java member of this workspace", then "no
// workspace dependency or sibling named" (docs/scoreboard.md).
func TestJavaImportParentPins(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "pom.xml"), `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.acme</groupId>
  <artifactId>parent</artifactId>
  <version>1.0.0</version>
  <packaging>pom</packaging>
  <modules><module>a</module><module>b</module></modules>
  <properties><maven.compiler.release>25</maven.compiler.release></properties>
  <dependencyManagement>
    <dependencies>
      <dependency>
        <groupId>org.apache.commons</groupId>
        <artifactId>commons-lang3</artifactId>
        <version>3.21.0</version>
      </dependency>
    </dependencies>
  </dependencyManagement>
</project>
`)
	for _, m := range []string{"a", "b"} {
		writeAll(t, filepath.Join(dir, m, "pom.xml"), `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <parent><groupId>com.acme</groupId><artifactId>parent</artifactId><version>1.0.0</version></parent>
  <artifactId>`+m+`</artifactId>
  <dependencies>
    <dependency>
      <groupId>org.apache.commons</groupId>
      <artifactId>commons-lang3</artifactId>
    </dependency>
  </dependencies>
</project>
`)
		writeAll(t, filepath.Join(dir, m, "src/main/java/com/acme/"+m+"/Shout.java"), "package com.acme."+m+";\n\npublic final class Shout {\n    public static String shout(String s) {\n        return org.apache.commons.lang3.StringUtils.upperCase(s);\n    }\n}\n")
	}
	if r := e.jk(dir, "import"); r.code != 0 {
		t.Fatalf("jk import: %s", r)
	}
	root, member := read(t, filepath.Join(dir, "jk.toml")), read(t, filepath.Join(dir, "a", "jk.toml"))
	if !strings.Contains(root, "[workspace.java.dependencies]") || !strings.Contains(member, "commons-lang3.workspace = true") {
		t.Errorf("the import wrote the parent's pin some other way (this test covers the workspace reference):\n%s\n%s", root, member)
	}
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build of the imported workspace:\n%s\n--- jk.toml\n%s\n--- a/jk.toml\n%s", r, root, member)
	}
}

// An aggregator POM below the root that lists members and is no module itself (assertj's
// assertj-tests): jk import writes no jk.toml for it, and the pack must not take it, through jk's
// model, for a Maven reactor root whose shadow manifest owns its members' resolve.
func TestJavaImportNestedAggregator(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	pom := func(path, body string) {
		writeAll(t, filepath.Join(dir, path), `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
`+body+`
</project>
`)
	}
	parent := `<parent><groupId>com.acme</groupId><artifactId>root</artifactId><version>1.0.0</version></parent>`
	pom("pom.xml", `<groupId>com.acme</groupId><artifactId>root</artifactId><version>1.0.0</version>
  <packaging>pom</packaging>
  <modules><module>lib</module><module>tests</module></modules>
  <properties><maven.compiler.release>25</maven.compiler.release></properties>`)
	pom("lib/pom.xml", parent+`<artifactId>lib</artifactId>`)
	pom("tests/pom.xml", parent+`<artifactId>tests</artifactId><packaging>pom</packaging>
  <modules><module>it</module></modules>`)
	pom("tests/it/pom.xml", `<parent><groupId>com.acme</groupId><artifactId>tests</artifactId><version>1.0.0</version></parent>
  <artifactId>it</artifactId>
  <dependencies><dependency><groupId>com.acme</groupId><artifactId>lib</artifactId><version>1.0.0</version></dependency></dependencies>`)
	writeAll(t, filepath.Join(dir, "lib/src/main/java/com/acme/lib/Lib.java"), "package com.acme.lib;\n\npublic final class Lib {\n    public static int one() {\n        return 1;\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "tests/it/src/main/java/com/acme/it/It.java"), "package com.acme.it;\n\npublic final class It {\n    public static int two() {\n        return com.acme.lib.Lib.one() + 1;\n    }\n}\n")
	if r := e.jk(dir, "import"); r.code != 0 {
		t.Fatalf("jk import: %s", r)
	}
	if _, err := os.Stat(filepath.Join(dir, "tests", "jk.toml")); err == nil {
		t.Logf("the import wrote tests/jk.toml (this test covers an aggregator without one)")
	}
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build of the imported workspace:\n%s\n--- jk.toml\n%s", r, read(t, filepath.Join(dir, "jk.toml")))
	}
}

// A POM that compiles for Java 8 keeps java 8 through jk import. commons-io's level reaches Maven as
// maven.compiler.release from commons-parent's profile for JDK 9 and later, so it builds with
// --release 8: its FileSystems.newFileSystem(path, null) is ambiguous from Java 13 (a Map
// overload), and raising the level, or compiling against the build JDK, would fail a compile
// Maven's passes. A POM with <source>/<target> alone compiles against the build JDK under Maven
// (-source 8 -target 8): imported as [javac] source-target, its Java 11 call builds, as guava's
// JDK 9 calls behind runtime checks do.
func TestJavaImportKeepsJava8(t *testing.T) {
	e := javaEnv(t)
	for _, c := range []struct {
		name, properties, profile, body string
		sourceTarget                    bool
	}{
		{"release from a JDK profile", "<maven.compiler.source>1.8</maven.compiler.source>\n    <maven.compiler.target>1.8</maven.compiler.target>",
			"<profiles><profile><id>java-9-up</id><activation><jdk>[9,)</jdk></activation><properties><maven.compiler.release>8</maven.compiler.release></properties></profile></profiles>",
			"return FileSystems.newFileSystem(zip, null);", false},
		{"source and target alone", "<maven.compiler.source>1.8</maven.compiler.source>\n    <maven.compiler.target>1.8</maven.compiler.target>", "",
			"return \"\".isBlank() ? null : FileSystems.getDefault();", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			writeAll(t, filepath.Join(dir, "pom.xml"), `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.acme</groupId>
  <artifactId>old</artifactId>
  <version>1.0.0</version>
  <properties>
    `+c.properties+`
  </properties>
  `+c.profile+`
</project>
`)
			writeAll(t, filepath.Join(dir, "src/main/java/com/acme/Zips.java"), `package com.acme;

import java.io.IOException;
import java.nio.file.FileSystem;
import java.nio.file.FileSystems;
import java.nio.file.Path;

public final class Zips {
    public static FileSystem open(Path zip) throws IOException {
        `+c.body+`
    }
}
`)
			r := e.jk(dir, "import")
			if r.code != 0 {
				t.Fatalf("jk import: %s", r)
			}
			toml := read(t, filepath.Join(dir, "jk.toml"))
			if !regexp.MustCompile(`(?m)^version\s*=\s*8$`).MatchString(toml) {
				t.Fatalf("the import did not keep java 8:\n%s", toml)
			}
			if got := strings.Contains(toml, "source-target = true"); got != c.sourceTarget {
				t.Errorf("source-target written: %v, want %v:\n%s", got, c.sourceTarget, toml)
			}
			if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
				t.Fatalf("jk build at java 8:\n%s\n--- jk.toml\n%s", r, toml)
			}
		})
	}
}

// Maven's source templates (gson's templating-maven-plugin GsonBuildConfig, jackson-core's replacer
// PackageVersion.java.in) are imported as [java.resources] source-templates, which the pack expands
// ahead of the compile; the expanded version follows the manifest's.
func TestJavaImportSourceTemplates(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "pom.xml"), `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.acme</groupId>
  <artifactId>tpl</artifactId>
  <version>1.2.3</version>
  <properties>
    <maven.compiler.release>25</maven.compiler.release>
    <build.channel>stable</build.channel>
  </properties>
  <build><plugins>
    <plugin>
      <groupId>org.codehaus.mojo</groupId>
      <artifactId>templating-maven-plugin</artifactId>
      <version>3.0.0</version>
      <executions><execution><id>t</id><goals><goal>filter-sources</goal></goals></execution></executions>
    </plugin>
    <plugin>
      <groupId>com.google.code.maven-replacer-plugin</groupId>
      <artifactId>replacer</artifactId>
      <version>1.5.3</version>
      <executions><execution><id>v</id><phase>generate-sources</phase><goals><goal>replace</goal></goals></execution></executions>
      <configuration>
        <file>${basedir}/src/main/java/com/acme/PackageVersion.java.in</file>
        <outputFile>${project.build.directory}/generated-sources/com/acme/PackageVersion.java</outputFile>
        <replacements>
          <replacement><token>@package@</token><value>com.acme</value></replacement>
          <replacement><token>@projectversion@</token><value>${project.version}</value></replacement>
        </replacements>
      </configuration>
    </plugin>
  </plugins></build>
</project>
`)
	writeAll(t, filepath.Join(dir, "src/main/java-templates/com/acme/BuildConfig.java"),
		"package com.acme;\n\npublic final class BuildConfig {\n    public static final String VERSION = \"${project.version}\";\n    public static final String CHANNEL = \"${build.channel}\";\n}\n")
	writeAll(t, filepath.Join(dir, "src/main/java/com/acme/PackageVersion.java.in"),
		"package @package@;\n\npublic final class PackageVersion {\n    public static final String VERSION = \"@projectversion@-pv\";\n}\n")
	writeAll(t, filepath.Join(dir, "src/main/java/com/acme/Uses.java"),
		"package com.acme;\n\npublic final class Uses {\n    public static String all() {\n        return BuildConfig.VERSION + BuildConfig.CHANNEL + PackageVersion.VERSION;\n    }\n}\n")
	if r := e.jk(dir, "import"); r.code != 0 {
		t.Fatalf("jk import: %s", r)
	}
	toml := read(t, filepath.Join(dir, "jk.toml"))
	if !strings.Contains(toml, "source-templates") {
		t.Fatalf("the import wrote no source templates:\n%s", toml)
	}
	jarHas := func(version, want string, built result) {
		t.Helper()
		var jar string
		var jars []string
		// Every build after jk import writes under target/, the first too (JK-PVSP0: jkd's
		// manager kept the output tree it chose before the import wrote jk.toml).
		_ = filepath.WalkDir(e.out(dir), func(p string, d os.DirEntry, err error) error {
			if err == nil && strings.HasSuffix(d.Name(), ".jar") {
				jars = append(jars, p)
				if d.Name() == "tpl-"+version+"-SNAPSHOT.jar" {
					jar = p
				}
			}
			return nil
		})
		_ = filepath.WalkDir(filepath.Join(e.home, "out"), func(p string, d os.DirEntry, err error) error {
			if err == nil && strings.HasSuffix(d.Name(), ".jar") {
				t.Errorf("a build after jk import wrote under the home's out/: %s", p)
			}
			return nil
		})
		z, err := zip.OpenReader(jar)
		if err != nil {
			t.Fatalf("no tpl-%s-SNAPSHOT.jar in %s: %v\njars there: %q\n--- jk.toml\n%s\n--- the build\n%s",
				version, e.out(dir), err, jars, read(t, filepath.Join(dir, "jk.toml")), built)
		}
		defer z.Close()
		var all []byte
		for _, f := range z.File {
			if strings.HasPrefix(f.Name, "com/acme/") {
				rc, _ := f.Open()
				b, _ := io.ReadAll(rc)
				_ = rc.Close()
				all = append(all, b...)
			}
		}
		// A build that is no release is the next release's snapshot: project.version expands as
		// filtered resources expand it (SnapshotQualifier).
		for _, s := range []string{want + "-SNAPSHOT", "stable", want + "-SNAPSHOT-pv"} {
			if !strings.Contains(string(all), s) {
				t.Errorf("the jar's classes hold no %q", s)
			}
		}
	}
	// The first build reads the manifest once it is past every racy window (2 s), as a loaded
	// runner does (CI run 47886130062): the pack host then keeps what it read under the manifest's
	// stamp, and only a stamp the edit below moves makes it read the manifest again.
	time.Sleep(3 * time.Second)
	first := firstJavaBuild(t, e, dir, "build")
	if first.code != 0 {
		t.Fatalf("jk build:\n%s\n--- jk.toml\n%s", first, toml)
	}
	jarHas("1.2.3", "1.2.3", first)
	// The edit keeps the manifest's size and puts its modification time back: only its change time
	// (where the platform has one) and its content say it changed.
	manifest := filepath.Join(dir, "jk.toml")
	imported, err := os.Stat(manifest)
	if err != nil {
		t.Fatal(err)
	}
	bumped := strings.Replace(toml, `version  = "1.2.3"`, `version  = "1.2.4"`, 1)
	if bumped == toml {
		t.Fatalf("the import wrote no `version  = \"1.2.3\"`:\n%s", toml)
	}
	write(t, manifest, bumped)
	if err := os.Chtimes(manifest, imported.ModTime(), imported.ModTime()); err != nil {
		t.Fatal(err)
	}
	second := e.jk(dir, "build")
	if second.code != 0 {
		t.Fatalf("jk build at 1.2.4:\n%s", second)
	}
	jarHas("1.2.4", "1.2.4", second)
}

// topLevel is a manifest's text before its first table.
func topLevel(toml string) string {
	if i := strings.Index("\n"+toml, "\n["); i >= 0 {
		return toml[:max(i-1, 0)]
	}
	return toml
}

// writeAll is write, making the parent directories.
func writeAll(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, path, text)
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
