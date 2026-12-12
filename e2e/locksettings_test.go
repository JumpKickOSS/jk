package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// fixtureModule writes one module into the Maven layout under repo: its POM (edges; managed pins
// make it a BOM), a jar unless it is a BOM, and the module's metadata listing every version
// written so far.
func fixtureModule(t *testing.T, repo, g, a, v string, deps, managed []string) {
	t.Helper()
	ga := filepath.Join(repo, filepath.FromSlash(strings.ReplaceAll(g, ".", "/")), a)
	dir := filepath.Join(ga, v)
	edges := func(cs []string) string {
		if len(cs) == 0 {
			return ""
		}
		var b strings.Builder
		b.WriteString("<dependencies>")
		for _, c := range cs {
			p := strings.Split(c, ":")
			fmt.Fprintf(&b, "<dependency><groupId>%s</groupId><artifactId>%s</artifactId><version>%s</version></dependency>", p[0], p[1], p[2])
		}
		b.WriteString("</dependencies>")
		return b.String()
	}
	packaging := "jar"
	if len(managed) > 0 {
		packaging = "pom"
	}
	pom := fmt.Sprintf("<project><modelVersion>4.0.0</modelVersion><groupId>%s</groupId><artifactId>%s</artifactId><version>%s</version><packaging>%s</packaging>", g, a, v, packaging)
	if len(managed) > 0 {
		pom += "<dependencyManagement>" + edges(managed) + "</dependencyManagement>"
	}
	pom += edges(deps) + "</project>"
	writeAll(t, filepath.Join(dir, a+"-"+v+".pom"), pom)
	if packaging == "jar" {
		writeZip(t, filepath.Join(dir, a+"-"+v+".jar"), map[string]string{"META-INF/MANIFEST.MF": "Manifest-Version: 1.0\nX-Fixture: " + g + ":" + a + ":" + v + "\n"})
	}
	ents, err := os.ReadDir(ga)
	if err != nil {
		t.Fatal(err)
	}
	var vs []string
	for _, e := range ents {
		if e.IsDir() {
			vs = append(vs, e.Name())
		}
	}
	sort.Strings(vs)
	meta := "<metadata><groupId>" + g + "</groupId><artifactId>" + a + "</artifactId><versioning><versions>"
	for _, x := range vs {
		meta += "<version>" + x + "</version>"
	}
	writeAll(t, filepath.Join(ga, "maven-metadata.xml"), meta+"</versions></versioning></metadata>")
}

// lockedVersions are the versions jk-lock.toml's rows hold for group:artifact, in every member.
func lockedVersions(lock, ga string) []string {
	re := regexp.MustCompile(`name     = "` + regexp.QuoteMeta(ga) + `:jar:"\nversion  = "([^"]+)"`)
	var out []string
	for _, m := range re.FindAllStringSubmatch(lock, -1) {
		out = append(out, m[1])
	}
	return out
}

// The settings jk lock hands its solver besides the manifest's dependencies, which the Java pack's
// lock once left at the solver's defaults whatever the manifest said: a member's [java.resolve]
// policies (pom-repositories needs a loopback repository, which an offline run does not ask:
// ResolutionsTest covers it), and in a workspace the root's repositories and [java.resolve], which the Java jk's
// workspace lock applied to every member; and jk update's floor, the lock it replaces. Fixture
// repositories on disk, no network.
func TestJavaLockSolverSettings(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo, extra := filepath.Join(root, "repo"), filepath.Join(root, "extra")
	g := "org.demo"
	for _, v := range []string{"1.0", "2.0"} {
		fixtureModule(t, repo, g, "y", v, nil, nil)
		fixtureModule(t, repo, g, "u", v, nil, nil)
	}
	fixtureModule(t, repo, g, "bom", "1.0", nil, []string{g + ":y:1.0"})
	fixtureModule(t, repo, g, "a", "1.0", []string{g + ":y:2.0"}, nil)
	fixtureModule(t, repo, g, "b", "1.0", []string{g + ":u:1.0"}, nil)
	fixtureModule(t, repo, g, "c", "1.0", []string{g + ":u:2.0"}, nil)
	fixtureModule(t, extra, g, "w", "1.0", nil, nil)

	project := func(name, resolve, deps string) string {
		dir := filepath.Join(root, name)
		writeAll(t, filepath.Join(dir, "jk.toml"), fmt.Sprintf(`name = %q
version = "0.1.0"

[java]
group = "com.example"
version = 25

[java.repositories.fx]
url = %q
%s
[java.platform-dependencies]
bom = "org.demo:bom:1.0"

[java.dependencies]
%s`, name, fileURL(repo), resolve, deps))
		return dir
	}
	lock := func(dir string) string {
		t.Helper()
		if r := e.jk(dir, "lock"); r.code != 0 {
			t.Fatalf("jk lock in %s: %s", filepath.Base(dir), r)
		}
		return read(t, filepath.Join(dir, "jk-lock.toml"))
	}
	refused := func(dir, names string) {
		t.Helper()
		r := e.jk(dir, "lock")
		if r.code == 0 || !strings.Contains(r.stdout+r.stderr, names) {
			t.Errorf("jk lock in %s: want a refusal naming %s, got %s", filepath.Base(dir), names, r)
		}
	}
	ay := "a = \"org.demo:a:1.0\"\n"
	bc := "b = \"org.demo:b:1.0\"\nc = \"org.demo:c:1.0\"\n"

	if got := lockedVersions(lock(project("enforced", "", ay)), g+":y"); strings.Join(got, ",") != "1.0" {
		t.Errorf("platform enforced (the default): y locked at %v, want the BOM's 1.0", got)
	}
	if got := lockedVersions(lock(project("floor", "\n[java.resolve]\nplatform = \"floor\"\n", ay)), g+":y"); strings.Join(got, ",") != "2.0" {
		t.Errorf("[java.resolve] platform = \"floor\": y locked at %v, want 2.0 (a's edge lifts the BOM's floor)", got)
	}
	if got := lockedVersions(lock(project("mediate", "", bc)), g+":u"); strings.Join(got, ",") != "2.0" {
		t.Errorf("unmapped mediate (the default): u locked at %v, want the highest fill 2.0", got)
	}
	refused(project("strict", "\n[java.resolve]\nunmapped = \"strict\"\n", bc), g+":u")
	// jk update floats forward from the lock it replaces: with c gone, u keeps the 2.0 the old lock
	// held (b asks 1.0, which 2.0 meets), as jk update did; a fresh solve took it down to 1.0.
	upd := project("update", "", bc)
	lock(upd)
	writeAll(t, filepath.Join(upd, "jk.toml"), strings.Replace(read(t, filepath.Join(upd, "jk.toml")), "c = \"org.demo:c:1.0\"\n", "", 1))
	if r := e.jk(upd, "update"); r.code != 0 {
		t.Fatalf("jk update: %s", r)
	}
	if got := lockedVersions(read(t, filepath.Join(upd, "jk-lock.toml")), g+":u"); strings.Join(got, ",") != "2.0" {
		t.Errorf("jk update after dropping c: u locked at %v, want the 2.0 the lock held", got)
	}

	// A workspace: the root names a repository and a platform policy; its member, neither.
	ws := filepath.Join(root, "ws")
	writeAll(t, filepath.Join(ws, "jk.toml"), fmt.Sprintf(`name = "ws"
version = "0.1.0"

[workspace]
members = ["app"]

[java]
group = "com.example"
version = 25

[java.repositories.extra]
url = %q

[java.resolve]
platform = "floor"
`, fileURL(extra)))
	writeAll(t, filepath.Join(ws, "app", "jk.toml"), fmt.Sprintf(`name = "app"

[java.repositories.fx]
url = %q

[java.platform-dependencies]
bom = "org.demo:bom:1.0"

[java.dependencies]
%sw = "org.demo:w:1.0"
`, fileURL(repo), ay))
	wl := lock(ws)
	if got := lockedVersions(wl, g+":w"); strings.Join(got, ",") != "1.0" {
		t.Errorf("the root's [java.repositories]: w locked at %v, want 1.0 from the root's repository", got)
	}
	if got := lockedVersions(wl, g+":y"); strings.Join(got, ",") != "2.0" {
		t.Errorf("the root's [java.resolve] platform = \"floor\": y locked at %v in app, want 2.0", got)
	}
}

// A build that writes the lock leaves the next build nothing to do: the plan over the lock its
// solve made is the plan over that lock read back. A solve meets a module's edges in its POM's
// order (z before m here) and the lock is written sorted, so a step keyed on that order (the POM's
// managed runtime closure) once ran again in the second build of an unchanged tree.
func TestJavaLockWriteLeavesNothingToDo(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	g := "org.demo"
	fixtureModule(t, repo, g, "z", "1.0", nil, nil)
	fixtureModule(t, repo, g, "m", "1.0", nil, nil)
	fixtureModule(t, repo, g, "a", "1.0", []string{g + ":z:1.0", g + ":m:1.0"}, nil)
	dir := filepath.Join(root, "app")
	writeAll(t, filepath.Join(dir, "jk.toml"), fmt.Sprintf(`name = "app"
version = "0.1.0"

[java]
group = "com.example"
version = 25

[java.repositories.fx]
url = %q

[java.dependencies]
a = "org.demo:a:1.0"
`, fileURL(repo)))
	writeAll(t, filepath.Join(dir, "src", "main", "java", "com", "example", "App.java"),
		"package com.example;\n\npublic final class App {}\n")

	build := []string{"-O", "jsonl", "build"}
	first := firstJavaBuild(t, e, dir, build...)
	if first.code != 0 {
		t.Fatalf("first build: %s", first)
	}
	if _, err := os.Stat(filepath.Join(dir, "jk-lock.toml")); err != nil {
		t.Fatalf("the first build wrote no lock: %v", err)
	}
	keys := func(r result) map[string]string {
		got := map[string]string{}
		for _, ev := range events(t, r.stdout) {
			if ev["type"] == "step-finished" {
				got[fmt.Sprint(ev["step"])] = fmt.Sprint(ev["key"])
			}
		}
		return got
	}
	second := e.jk(dir, build...)
	if second.code != 0 {
		t.Fatalf("second build: %s", second)
	}
	for step, status := range stepStatuses(t, second.stdout) {
		if status != "cached" {
			t.Errorf("the build after the one that wrote the lock ran %s (%s)", step, status)
		}
	}
	before, after := keys(first), keys(second)
	if len(after) == 0 {
		t.Fatalf("the second build finished no step: %s", second)
	}
	for step, k := range after {
		if before[step] != k {
			t.Errorf("%s: key %s after the lock was written, %s in the build that wrote it", step, k, before[step])
		}
	}
}
