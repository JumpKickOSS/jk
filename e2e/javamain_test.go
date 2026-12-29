package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A manifest names the class a program starts with, and no compiler reads it: a rename and a move of
// that class, or of the function it starts with, take the manifests of its member and of the workspace
// with them, and the program runs afterwards. A delete of what a manifest names is refused, and a main
// class that nothing has fails the build, which names the key.
func TestJavaManifestNamesTheMainClass(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	file := func(p, s string) {
		t.Helper()
		p = filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, p, s)
	}
	file("jk.toml", "[workspace]\nmembers = [\"app\", \"core\", \"started\"]\n")
	file("core/jk.toml", "name = \"core\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.acme\"\nversion = 25\n")
	file("core/src/main/java/com/acme/core/Starter.java", "package com.acme.core;\n\npublic final class Starter {\n    public static void main(String[] args) {\n        System.out.println(\"started from core\");\n    }\n}\n")
	app := "name = \"app\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.acme\"\nversion = 25\n\n[java.application]\nmain = \"com.acme.Main\" # the program\n\n[java.manifest]\nLauncher-Agent = \"com.acme.Main$Agent\"\n"
	file("app/jk.toml", app)
	file("app/src/main/java/com/acme/Main.java", "package com.acme;\n\npublic final class Main {\n    static final class Agent {}\n\n    public static void main(String[] args) {\n        System.out.println(\"hello from \" + Main.class.getName());\n    }\n}\n")
	file("app/src/main/java/com/acme/run/Other.java", "package com.acme.run;\n\npublic final class Other {\n    int one() {\n        return 1;\n    }\n}\n")
	// A program whose main class is another member's.
	file("started/jk.toml", "name = \"started\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.acme\"\nversion = 25\n\n[java.application]\nmain = \"com.acme.core.Starter\"\n\n[java.dependencies]\ncore = { workspace = true }\n")
	file("started/src/main/java/com/acme/started/Unused.java", "package com.acme.started;\n\nfinal class Unused {}\n")
	manifest := func(member string) string { return read(t, filepath.Join(dir, member, "jk.toml")) }
	step := func(want string, args ...string) result {
		t.Helper()
		r := e.jk(dir, args...)
		if r.code != 0 || !strings.Contains(r.stdout, want) {
			t.Fatalf("jk %s: want %q: %s\n%s", strings.Join(args, " "), want, r, e.jkdLogTail())
		}
		return r
	}
	refused := func(want string, args ...string) {
		t.Helper()
		if r := e.jk(dir, args...); r.code == 0 || !strings.Contains(r.stdout+r.stderr, want) {
			t.Fatalf("jk %s: want a failure with %q: %s\n%s", strings.Join(args, " "), want, r, e.jkdLogTail())
		}
	}
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	step("started from core", "run", "-m", "started")

	refused(`app/jk.toml:9 [java.application] main  main = "com.acme.Main"`, "code", "delete", "com.acme.Main")
	refused("a program starts with", "code", "rename", "com.acme.Main.main", "start")

	r := step("app/jk.toml", "code", "rename", "com.acme.Main", "Launch")
	if got, want := manifest("app"), strings.ReplaceAll(app, "com.acme.Main", "com.acme.Launch"); got != want {
		t.Fatalf("app/jk.toml after the rename:\n%s\nwant\n%s\n%s", got, want, r)
	}
	step("hello from com.acme.Launch", "run", "-m", "app")
	step("app/jk.toml", "code", "rename", "com.acme.Launch", "com.acme.run.Launch")
	step("hello from com.acme.run.Launch", "run", "-m", "app")
	step("app/jk.toml", "code", "rename", "file:app/src/main/java/com/acme/run/Launch.java", "com.acme.boot")
	step("hello from com.acme.boot.Launch", "run", "-m", "app")
	step("app/jk.toml", "code", "move", "com.acme.boot.Launch.main", "com.acme.run.Other")
	if got := manifest("app"); !strings.Contains(got, `main = "com.acme.run.Other" # the program`) || !strings.Contains(got, `"com.acme.boot.Launch$Agent"`) {
		t.Fatalf("app/jk.toml after the move of main:\n%s", got)
	}
	step("hello from com.acme.boot.Launch", "run", "-m", "app")
	step("started/jk.toml", "code", "rename", "com.acme.core.Starter", "Boot")
	step("started from core", "run", "-m", "started")

	file("app/jk.toml", strings.Replace(manifest("app"), "com.acme.run.Other", "com.acme.Gone", 1))
	refused("[java.application] main names com.acme.Gone, and no class has that name", "build")
	file("app/jk.toml", strings.Replace(manifest("app"), "com.acme.Gone", "com.acme.run.Other", 1))
	file("started/jk.toml", strings.Replace(manifest("started"), "core.Boot", "core.Starter", 1))
	refused("[java.application] main names com.acme.core.Starter, and no class has that name", "build", "-m", "started")
}

// Kotlin's class of a file's functions goes by the file's name: the manifest follows a rename of
// the file.
func TestKotlinManifestNamesTheFilesClass(t *testing.T) {
	e := langEnv(t)
	dir := fixture(t, "langkotlin")
	manifest := filepath.Join(dir, "jk.toml")
	write(t, manifest, read(t, manifest)+"\n[java.application]\nmain = \"com.acme.run.MainKt\"\n")
	src := filepath.Join(dir, "src", "main", "kotlin", "com", "acme", "run")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(src, "Main.kt"), "package com.acme.run\n\nfun main() {\n    println(\"hello from kotlin\")\n}\n")
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	r := e.jk(dir, "code", "rename", "file:src/main/kotlin/com/acme/run/Main.kt", "Launch.kt")
	if r.code != 0 || !strings.Contains(read(t, manifest), `main = "com.acme.run.LaunchKt"`) {
		t.Fatalf("a rename of the file: %s\n%s\n%s", r, read(t, manifest), e.jkdLogTail())
	}
	if r := e.jk(dir, "run"); r.code != 0 || !strings.Contains(r.stdout, "hello from kotlin") {
		t.Fatalf("run: %s", r)
	}
}

// The program a plugin packages starts with the same key: a class of a library of the member is one to
// start with, and one that nothing has fails the build.
func TestJavaSpringBootMainClassIsThere(t *testing.T) {
	e := springBootEnv(t)
	dir := fixture(t, "javaboot")
	manifest := filepath.Join(dir, "jk.toml")
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	if r := e.jk(dir, "code", "rename", "sb.App", "Shop"); r.code != 0 || !strings.Contains(read(t, manifest), `main = "sb.Shop"`) {
		t.Fatalf("rename: %s\n%s", r, read(t, manifest))
	}
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build after the rename: %s", r)
	}
	write(t, manifest, strings.Replace(read(t, manifest), "sb.Shop", "sb.App", 1))
	if r := e.jk(dir, "build"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "[java.application] main names sb.App, and no class has that name") {
		t.Fatalf("a main class that is gone: %s", r)
	}
	write(t, manifest, strings.Replace(read(t, manifest), "sb.App", "org.springframework.core.SpringVersion", 1))
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("a main class of a library: %s", r)
	}
}
