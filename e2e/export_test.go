package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// exportApp is ExportCommandTest's app in jkd's format (commons-lang3 for its Guava: the private
// stores hold it).
const exportApp = `name = "app"
version = "1.2.3"

[java]
version = 25
group = "com.example"
jdk = { version = "25" }

[java.application]
main = "com.example.Main"

[java.dependencies]
commons-lang3 = "3.21.0"
`

// TestJavaExport carries the old ExportCommandTest's cases through the real jk and jkd: jk export
// gradle, maven (and its alias pom), bom, the overwrite guard (all or nothing, exit 73), a
// workspace's root and member files, a format the pack does not export, the MCP export tool.
func TestJavaExport(t *testing.T) {
	e := javaEnv(t)
	app := t.TempDir()
	writeAll(t, filepath.Join(app, "jk.toml"), exportApp)
	writeAll(t, filepath.Join(app, "src/main/java/com/example/Main.java"), "package com.example;\n\npublic final class Main {\n    public static void main(String[] args) {}\n}\n")

	r := firstJavaBuild(t, e, app, "export", "gradle")
	if r.code != 0 {
		t.Fatalf("jk export gradle: %s", r)
	}
	build := read(t, filepath.Join(app, "build.gradle.kts"))
	for _, want := range []string{"application", "mainClass = \"com.example.Main\"", "languageVersion = JavaLanguageVersion.of(25)", "implementation(\"org.apache.commons:commons-lang3:3.21.0\")"} {
		if !strings.Contains(build, want) {
			t.Errorf("build.gradle.kts has no %q:\n%s", want, build)
		}
	}
	if s := read(t, filepath.Join(app, "settings.gradle.kts")); !strings.Contains(s, "foojay-resolver-convention") {
		t.Errorf("settings.gradle.kts has no toolchain resolver:\n%s", s)
	}

	if r := e.jk(app, "export", "maven", "--dry-run"); r.code != 0 || !strings.Contains(r.stdout, "would write pom.xml") {
		t.Fatalf("jk export maven --dry-run: %s", r)
	}
	if _, err := os.Stat(filepath.Join(app, "pom.xml")); err == nil {
		t.Fatal("jk export maven --dry-run wrote pom.xml")
	}
	if r := e.jk(app, "export", "maven"); r.code != 0 {
		t.Fatalf("jk export maven: %s", r)
	}
	pom := read(t, filepath.Join(app, "pom.xml"))
	for _, want := range []string{"<artifactId>app</artifactId>", "<artifactId>commons-lang3</artifactId>", "<version>3.21.0</version>", "<artifactId>toolchains-maven-plugin</artifactId>"} {
		if !strings.Contains(pom, want) {
			t.Errorf("pom.xml has no %q:\n%s", want, pom)
		}
	}
	// The overwrite guard: refused (73, nothing written), then allowed with --overwrite.
	write(t, filepath.Join(app, "pom.xml"), "mine\n")
	r = e.jk(app, "export", "pom")
	if r.code != 73 || !strings.Contains(r.stderr, "pass --overwrite") || strings.Contains(r.stderr, "--force") {
		t.Fatalf("jk export pom over an existing pom.xml: %s", r)
	}
	if got := read(t, filepath.Join(app, "pom.xml")); got != "mine\n" {
		t.Fatalf("a refused export replaced pom.xml: %q", got)
	}
	if r := e.jk(app, "export", "pom", "--overwrite"); r.code != 0 || !strings.Contains(read(t, filepath.Join(app, "pom.xml")), "<artifactId>app</artifactId>") {
		t.Fatalf("jk export pom --overwrite: %s", r)
	}

	if r := e.jk(app, "export", "bom", "-S", "all"); r.code != 0 {
		t.Fatalf("jk export bom: %s", r)
	}
	bom := read(t, filepath.Join(app, "target", "app-bom.pom"))
	for _, want := range []string{"<dependencyManagement>", "<artifactId>commons-lang3</artifactId>", "<version>3.21.0</version>"} {
		if !strings.Contains(bom, want) {
			t.Errorf("target/app-bom.pom has no %q:\n%s", want, bom)
		}
	}

	if r := e.jk(app, "export", "ant"); r.code == 0 || !strings.Contains(r.stderr, "maven, gradle, bom") {
		t.Errorf("jk export ant: %s", r)
	}
	if r := e.jk(app, "export"); r.code != 64 {
		t.Errorf("jk export with no format: exit %d, want 64: %s", r.code, r)
	}

	// A workspace: the root's aggregator and each member's own file.
	ws := t.TempDir()
	writeAll(t, filepath.Join(ws, "jk.toml"), "name = \"root\"\nversion = \"1.0.0\"\n\n[java]\nversion = 25\ngroup = \"com.example\"\n\n[workspace]\nmembers = [\"mod-a\"]\n")
	writeAll(t, filepath.Join(ws, "mod-a/jk.toml"), "name = \"mod-a\"\nversion = \"1.0.0\"\n\n[java]\nversion = 25\ngroup = \"com.example\"\n")
	writeAll(t, filepath.Join(ws, "mod-a/src/main/java/com/example/A.java"), "package com.example;\n\npublic final class A {}\n")
	if r := e.jk(ws, "export", "maven"); r.code != 0 {
		t.Fatalf("jk export maven of a workspace: %s", r)
	}
	if root := read(t, filepath.Join(ws, "pom.xml")); !strings.Contains(root, "<packaging>pom</packaging>") || !strings.Contains(root, "<module>mod-a</module>") {
		t.Errorf("the workspace's pom.xml:\n%s", root)
	}
	if m := read(t, filepath.Join(ws, "mod-a/pom.xml")); !strings.Contains(m, "<artifactId>mod-a</artifactId>") || !strings.Contains(m, "<packaging>jar</packaging>") {
		t.Errorf("mod-a/pom.xml:\n%s", m)
	}
	if r := e.jk(ws, "export", "gradle"); r.code != 0 {
		t.Fatalf("jk export gradle of a workspace: %s", r)
	}
	if s := read(t, filepath.Join(ws, "settings.gradle.kts")); !strings.Contains(s, "include(\":mod-a\")") {
		t.Errorf("the workspace's settings.gradle.kts:\n%s", s)
	}
	if _, err := os.Stat(filepath.Join(ws, "mod-a/build.gradle.kts")); err != nil {
		t.Errorf("no mod-a/build.gradle.kts: %v", err)
	}

	// The MCP tool: the same export, the paths it wrote.
	c := e.mcp(ws)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	text, isErr := c.tool("export", map[string]any{"dir": ws, "format": "maven", "overwrite": true})
	if isErr || !strings.Contains(text, filepath.Join(ws, "mod-a", "pom.xml")) {
		t.Fatalf("export over MCP: %v %s", isErr, text)
	}
}
