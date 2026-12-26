package e2e

import (
	"archive/zip"
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"testing"
)

// mavenRepo writes a Maven repository at dir: for each "g:a:v" an empty jar and a POM depending
// on deps[that coordinate], with their checksums.
func mavenRepo(t *testing.T, dir string, deps map[string][]string) {
	t.Helper()
	for gav, ds := range deps {
		p := strings.Split(gav, ":")
		base := filepath.Join(dir, strings.ReplaceAll(p[0], ".", "/"), p[1], p[2], p[1]+"-"+p[2])
		var b strings.Builder
		b.WriteString("<project><modelVersion>4.0.0</modelVersion><groupId>" + p[0] + "</groupId><artifactId>" + p[1] + "</artifactId><version>" + p[2] + "</version><dependencies>")
		for _, d := range ds {
			q := strings.Split(d, ":")
			b.WriteString("<dependency><groupId>" + q[0] + "</groupId><artifactId>" + q[1] + "</artifactId><version>" + q[2] + "</version></dependency>")
		}
		b.WriteString("</dependencies></project>\n")
		var jar bytes.Buffer
		z := zip.NewWriter(&jar)
		w, _ := z.Create("META-INF/MANIFEST.MF")
		_, _ = w.Write([]byte("Manifest-Version: 1.0\n"))
		_ = z.Close()
		for ext, data := range map[string][]byte{".pom": []byte(b.String()), ".jar": jar.Bytes()} {
			writeAll(t, base+ext, string(data))
			s1, s256 := sha1.Sum(data), sha256.Sum256(data)
			writeAll(t, base+ext+".sha1", hex.EncodeToString(s1[:]))
			writeAll(t, base+ext+".sha256", hex.EncodeToString(s256[:]))
		}
	}
}

// TestJavaCompositeBuildWholeGraph: an include substitutes its members wherever the resolved
// graph reaches their coordinates, not only where a member names one: app reaches
// com.example.lib:lib only through the published com.example.x:x, whose POM asks for 1.0.0, and
// compiles against the source's classes (the published jar is empty), its lock holding no row of
// the published lib; in a workspace, alike for the member that names lib directly and the one that
// reaches it through x, in either order of the two; and again frozen.
func TestJavaCompositeBuildWholeGraph(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	mavenRepo(t, repo, map[string][]string{
		"com.example.x:x:1.0.0":     {"com.example.lib:lib:1.0.0"},
		"com.example.lib:lib:1.0.0": nil,
	})
	repos := "\n[java.repositories.local]\nurl = \"" + fileURL(repo) + "/\"\ngroups = [\"com.example.x\", \"com.example.lib\"]\n"
	plat := filepath.Join(root, "platform")
	writeAll(t, filepath.Join(plat, "jk.toml"), "name = \"platform\"\nversion = \"1.1.0\"\n\n[workspace]\nmembers = [\"lib\"]\n")
	sourceLib(t, filepath.Join(plat, "lib"), "1.1.0", "source")
	usesLib := func(dir, pkg string) {
		writeAll(t, filepath.Join(dir, "src/main/java", pkg, "Use.java"),
			"package "+pkg+";\n\npublic final class Use {\n    public static String word() {\n        return com.example.lib.Lib.name();\n    }\n}\n")
	}
	noPublishedLib := func(t *testing.T, dir string, members ...string) {
		t.Helper()
		lock := read(t, filepath.Join(dir, "jk-lock.toml"))
		for _, m := range members {
			if sec := lockSection(t, lock, m); sec == "" || strings.Contains(sec, `"com.example.lib:lib:jar:"`) {
				t.Errorf("member %s's lock section pins the published lib (or is missing):\n%s", m, sec)
			}
		}
	}

	t.Run("reached only through a published dependency", func(t *testing.T) {
		app := filepath.Join(root, "app")
		writeAll(t, filepath.Join(app, "jk.toml"), "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.includes]\nplatform = \"../platform\"\n\n[java.dependencies]\nx = \"com.example.x:x:1.0.0\"\n"+repos)
		usesLib(app, "app")
		for _, args := range [][]string{{"build"}, {"build"}} {
			if r := e.jk(app, args...); r.code != 0 {
				t.Fatalf("jk %v, lib reached through x: %s", args, r)
			}
		}
		noPublishedLib(t, app, ".")
	})

	for _, order := range []struct{ name, m1, m2 string }{
		{"direct first", `lib = "com.example.lib:lib:1.0.0"`, `x = "com.example.x:x:1.0.0"`},
		{"through x first", `x = "com.example.x:x:1.0.0"`, `lib = "com.example.lib:lib:1.0.0"`},
	} {
		t.Run("a workspace, "+order.name, func(t *testing.T) {
			ws := filepath.Join(root, "ws-"+strings.ReplaceAll(order.name, " ", "-"))
			writeAll(t, filepath.Join(ws, "jk.toml"), "name = \"ws\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.includes]\nplatform = \"../platform\"\n\n[workspace]\nmembers = [\"m1\", \"m2\"]\n"+repos)
			writeAll(t, filepath.Join(ws, "m1", "jk.toml"), "name = \"m1\"\n\n[java.dependencies]\n"+order.m1+"\n")
			writeAll(t, filepath.Join(ws, "m2", "jk.toml"), "name = \"m2\"\n\n[java.dependencies]\n"+order.m2+"\n")
			usesLib(filepath.Join(ws, "m1"), "m1")
			usesLib(filepath.Join(ws, "m2"), "m2")
			for _, args := range [][]string{{"build"}, {"build"}} {
				if r := e.jk(ws, args...); r.code != 0 {
					t.Fatalf("jk %v: %s", args, r)
				}
			}
			noPublishedLib(t, ws, "m1", "m2")
		})
	}
}

// TestJavaCompositeBuild: a project includes another workspace ([java.includes]); a dependency on
// one of its members' published coordinates builds that member from source instead (its tests
// never run), says so when the version written differs from the member's, and locks the member in
// a section of its own, with no row for the published artifact. A path to no directory is refused.
func TestJavaCompositeBuild(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	plat, app := filepath.Join(root, "platform"), filepath.Join(root, "app")
	writeAll(t, filepath.Join(plat, "jk.toml"), "name = \"platform\"\nversion = \"1.1.0\"\n\n[workspace]\nmembers = [\"lib\"]\n")
	sourceLib(t, filepath.Join(plat, "lib"), "1.1.0", "source")
	sourceApp(t, app, `"0"`)
	manifest := func(includes string) {
		writeAll(t, filepath.Join(app, "jk.toml"), "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n"+
			"[java.includes]\nplatform = \""+includes+"\"\n\n[java.dependencies]\nlib = \"com.example.lib:lib:1.0.0\"\n\n[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n")
	}
	manifest("../platform")

	r := e.jk(app, "test")
	if r.code != 0 {
		t.Fatalf("jk test with an included workspace: %s", r)
	}
	if out := r.stdout + r.stderr; !strings.Contains(out, "com.example.lib:lib 1.0.0 is built from source by @platform/lib, which is version 1.1.0") {
		t.Errorf("the version written and the source's are not stated:\n%s", out)
	}
	lock := read(t, filepath.Join(app, "jk-lock.toml"))
	if strings.Contains(lock, `"com.example.lib:lib:jar:"`) {
		t.Errorf("the lock pins the published lib the included workspace serves:\n%s", lock)
	}
	if !strings.Contains(lockSection(t, lock, "@platform/lib"), "commons-lang3") {
		t.Errorf("the lock has no section of @platform/lib's own:\n%s", lock)
	}

	manifest("../nowhere")
	if r = e.jk(app, "build"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "is no directory (an include is another jk workspace's directory") {
		t.Fatalf("jk build with an include of no directory: %s", r)
	}
}

// TestJavaCompositeBuildTwoIncludes: an include stands in for its coordinates everywhere in the
// build, inside another include's members too: platform's lib asks for the published
// com.example.y:y (an empty jar), the other include builds y from source, and lib compiles
// against that source, in either order of the includes; no lock section pins the published y.
// When the two includes need each other, the cycle is refused naming it.
func TestJavaCompositeBuildTwoIncludes(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	mavenRepo(t, repo, map[string][]string{"com.example.y:y:1.0.0": nil, "com.example.lib:lib:1.0.0": nil})
	repos := "\n[java.repositories.local]\nurl = \"" + fileURL(repo) + "/\"\ngroups = [\"com.example.y\", \"com.example.lib\"]\n"
	lay := func(dir string, cycle bool) {
		plat, yplat := filepath.Join(dir, "platform"), filepath.Join(dir, "yplat")
		writeAll(t, filepath.Join(plat, "jk.toml"), "name = \"platform\"\nversion = \"1.1.0\"\n\n[workspace]\nmembers = [\"lib\"]\n")
		writeAll(t, filepath.Join(plat, "lib", "jk.toml"), "name = \"lib\"\n\n[java]\ngroup = \"com.example.lib\"\nversion = 25\n\n[java.dependencies]\ny = \"com.example.y:y:1.0.0\"\n"+repos)
		writeAll(t, filepath.Join(plat, "lib", "src/main/java/com/example/lib/Lib.java"),
			"package com.example.lib;\n\npublic final class Lib {\n    public static String name() {\n        return com.example.y.Y.word();\n    }\n}\n")
		writeAll(t, filepath.Join(yplat, "jk.toml"), "name = \"yplat\"\nversion = \"1.2.0\"\n\n[workspace]\nmembers = [\"y\"]\n")
		ydeps := ""
		if cycle {
			ydeps = "\n[java.dependencies]\nlib = \"com.example.lib:lib:1.0.0\"\n" + repos
		}
		writeAll(t, filepath.Join(yplat, "y", "jk.toml"), "name = \"y\"\n\n[java]\ngroup = \"com.example.y\"\nversion = 25\n"+ydeps)
		writeAll(t, filepath.Join(yplat, "y", "src/main/java/com/example/y/Y.java"),
			"package com.example.y;\n\npublic final class Y {\n    public static String word() {\n        return \"source\";\n    }\n}\n")
	}
	app := func(dir, includes string) string {
		a := filepath.Join(dir, "app")
		writeAll(t, filepath.Join(a, "jk.toml"), "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.includes]\n"+includes+"\n[java.dependencies]\nlib = \"com.example.lib:lib:1.0.0\"\n"+repos)
		writeAll(t, filepath.Join(a, "src/main/java/app/Use.java"),
			"package app;\n\npublic final class Use {\n    public static String word() {\n        return com.example.lib.Lib.name() + com.example.y.Y.word();\n    }\n}\n")
		return a
	}
	for _, order := range []struct{ name, includes string }{
		{"platform first", "platform = \"../platform\"\nyplat = \"../yplat\"\n"},
		{"yplat first", "yplat = \"../yplat\"\nplatform = \"../platform\"\n"},
	} {
		t.Run(order.name, func(t *testing.T) {
			e := e.sub(t)
			dir := t.TempDir()
			lay(dir, false)
			a := app(dir, order.includes)
			for range 2 {
				if r := e.jk(a, "build"); r.code != 0 {
					t.Fatalf("jk build with two includes: %s", r)
				}
			}
			lock := read(t, filepath.Join(a, "jk-lock.toml"))
			for _, m := range []string{".", "@platform/lib"} {
				if sec := lockSection(t, lock, m); sec == "" || strings.Contains(sec, `"com.example.y:y:jar:"`) {
					t.Errorf("%s's lock section pins the published y (or is missing):\n%s", m, sec)
				}
			}
		})
	}
	t.Run("the includes need each other", func(t *testing.T) {
		e := e.sub(t)
		dir := t.TempDir()
		lay(dir, true)
		a := app(dir, "platform = \"../platform\"\nyplat = \"../yplat\"\n")
		r := e.jk(a, "build")
		out := strings.ReplaceAll(r.stdout+r.stderr, "->", "→")
		if r.code == 0 || !strings.Contains(out, "cycle") || !strings.Contains(out, "@platform/lib") || !strings.Contains(out, "@yplat/y") {
			t.Fatalf("jk build with includes that need each other: %s", r)
		}
	})
}
