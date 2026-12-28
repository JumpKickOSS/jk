package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	toml "github.com/pelletier/go-toml/v2"
)

// providedWorkspace is a workspace whose lib (with a main and a runtime dependency) is provided to
// mid, a library, and to direct, an application; app is an application on mid. Both applications
// assemble a jar, a lib directory and a war.
func providedWorkspace(t *testing.T, base string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "ws")
	member := func(name, tables, src string) {
		writeFile(t, filepath.Join(root, name, "jk.toml"), "name = \""+name+"\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n"+tables)
		writeFile(t, filepath.Join(root, name, "src/main/java", name, "Main.java"), "package "+name+";\n\npublic final class Main {\n"+src+"}\n")
	}
	ships := func(name string) string {
		writeFile(t, filepath.Join(root, name, "src/main/webapp/index.html"), "<p>hello</p>\n")
		return "\n[java.application]\nmain = \"" + name + ".Main\"\nassembly = true\nlib-dir = \"lib\"\n\n[java.war]\nwebapp = \"src/main/webapp\"\n\n[image]\nbase = \"" + base + "\"\n"
	}
	writeFile(t, filepath.Join(root, "jk.toml"), "name = \"ws\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"lib\", \"mid\", \"app\", \"direct\"]\n")
	const provided = "\n[java.provided-dependencies]\nlib.workspace = true\n"
	member("lib", "\n[java.dependencies]\ncommons-lang3 = \"3.21.0\"\n\n[java.runtime-dependencies]\njspecify = \"org.jspecify:jspecify:1.0.0\"\n",
		"    public static final org.apache.commons.lang3.mutable.MutableInt N = new org.apache.commons.lang3.mutable.MutableInt(7);\n")
	member("mid", provided, "    public static int n() { return lib.Main.N.intValue(); }\n    public static String name() { return \"mid\"; }\n")
	member("app", ships("app")+"\n[java.dependencies]\nmid.workspace = true\n",
		"    public static void main(String[] args) { System.out.println(\"app on \" + mid.Main.name()); }\n")
	member("direct", ships("direct")+provided,
		"    public static int n() { return lib.Main.N.intValue(); }\n    public static void main(String[] args) { System.out.println(\"direct\"); }\n")
	writeFile(t, filepath.Join(root, "direct/src/test/java/direct/MainTest.java"),
		"package direct;\n\nclass MainTest {\n    @org.junit.jupiter.api.Test\n    void runsWithWhatIsProvided() {\n        org.junit.jupiter.api.Assertions.assertEquals(7, Main.n());\n    }\n}\n")
	return root
}

// A provided member, as Maven has it: its consumer compiles and tests with it and with what it
// brings, and neither that consumer nor one of its own ships it, in a jar, a war, a lib directory or
// an image; what comes through it alone is locked provided, and the next consumer cannot compile
// against it.
func TestJavaProvidedMemberIsNotShipped(t *testing.T) {
	e := javaEnv(t)
	reg := newOCIRegistry(t)
	reg.seedBase(t, "e2e/base", "25-jre")
	root := providedWorkspace(t, reg.host()+"/e2e/base:{java-major-version}-jre")
	if r := firstJavaBuild(t, e, root, "-O", "jsonl", "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}

	unwanted := func(where string, names []string) {
		t.Helper()
		for _, n := range names {
			if strings.HasPrefix(n, "lib/Main") || strings.Contains(n, "commons") || strings.Contains(n, "jspecify") ||
				strings.HasPrefix(filepath.Base(n), "lib-") || filepath.Base(n) == "lib.jar" {
				t.Errorf("%s holds %s, which is provided", where, n)
				return
			}
		}
	}
	jars := func(dir string) (names []string) {
		t.Helper()
		found, err := os.ReadDir(filepath.Join(root, "target", dir, "lib"))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		for _, f := range found {
			names = append(names, f.Name())
		}
		return names
	}
	const midJar = "mid-1.0.0-SNAPSHOT.jar"
	for _, name := range []string{"app", "direct"} {
		for _, file := range []string{"-all.jar", ".war"} {
			b, err := os.ReadFile(filepath.Join(root, "target", name, name+"-1.0.0-SNAPSHOT"+file))
			if err != nil {
				t.Fatal(err)
			}
			unwanted(name+file, zipNames(t, b))
			own := map[string]string{"-all.jar": "mid/Main.class", ".war": "WEB-INF/lib/" + midJar}[file]
			if zipHas(t, b, own) != (name == "app") {
				t.Errorf("%s%s: %s in it is %v; it holds %v", name, file, own, zipHas(t, b, own), zipNames(t, b))
			}
		}
		unwanted(name+"'s lib directory", jars(name))
	}
	if got := jars("app"); !slices.Contains(got, midJar) {
		t.Errorf("app's lib directory holds %v, want %s", got, midJar)
	}
	if r := e.jk(root, "run", "-m", "app"); r.code != 0 || !strings.Contains(r.stdout, "app on mid") {
		t.Errorf("jk run -m app: %s", r)
	}
	if r := e.jk(root, "test", "-m", "direct"); r.code != 0 {
		t.Errorf("direct's test, which calls the provided member: %s", r)
	}

	archive := filepath.Join(t.TempDir(), "direct.tar")
	if r := e.jk(root, "-O", "jsonl", "image", "-m", "direct", "--tarball", archive); r.code != 0 {
		t.Fatalf("jk image --tarball: %s", r)
	}
	unwanted("direct's image", unpack(t, archive).files)
	if r := e.jk(root, "-O", "jsonl", "image", "-m", "direct", "--registry", reg.host()); r.code != 0 {
		t.Fatalf("jk image --registry: %s", r)
	}
	m, ok := reg.manifest("direct", "1.0.0-SNAPSHOT")
	if !ok {
		t.Fatal("the registry holds no direct:1.0.0-SNAPSHOT")
	}
	sbom := string(reg.attached(t, "direct", sha(m.body))["application/vnd.cyclonedx+json"])
	if sbom == "" || strings.Contains(sbom, "commons-lang3") || strings.Contains(sbom, "jspecify") {
		t.Errorf("direct's bill of materials names what is provided, or there is none: %s", sbom)
	}

	locked := lockedScopes(t, root)
	for pkg, libs := range map[string]string{"org.apache.commons:commons-lang3": "main", "org.jspecify:jspecify": "runtime"} {
		for member, want := range map[string][]string{"lib": {libs}, "mid": {"provided"}, "direct": {"provided"}, "app": nil} {
			got := slices.DeleteFunc(slices.Clone(locked[pkg][member]), func(s string) bool { return s == "test" })
			if !slices.Equal(got, want) {
				t.Errorf("%s is locked %v in %s, want %v", pkg, locked[pkg][member], member, want)
			}
		}
	}

	writeFile(t, filepath.Join(root, "app/src/main/java/app/Main.java"),
		"package app;\n\npublic final class Main {\n    public static void main(String[] args) { System.out.println(lib.Main.N); }\n}\n")
	if r := e.jk(root, "build", "-m", "app"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "package lib does not exist") {
		t.Errorf("app compiles against a member provided to mid: %s", r)
	}
}

// lockedScopes is what the workspace's lock says of each package: its scopes in each member.
func lockedScopes(t *testing.T, root string) map[string]map[string][]string {
	t.Helper()
	var lock struct {
		Pack struct {
			Java struct {
				Artifact []struct {
					Name    string
					Members map[string][]string
				}
			}
		}
	}
	if err := toml.Unmarshal([]byte(read(t, filepath.Join(root, "jk-lock.toml"))), &lock); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string][]string{}
	for _, a := range lock.Pack.Java.Artifact {
		out[strings.TrimSuffix(a.Name, ":jar:")] = a.Members
	}
	return out
}

// An included project's member that the graph reaches only through provided packages, two of them, is
// provided as well: compiled against, and not in the jar.
func TestJavaIncludeReachedThroughProvidedPackages(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	mavenRepo(t, repo, map[string][]string{
		"com.example.y:y:1.0.0": nil, "com.example.y:a:1.0.0": {"com.example.y:y:1.0.0"}, "com.example.y:b:1.0.0": {"com.example.y:y:1.0.0"}})
	writeAll(t, filepath.Join(root, "yplat/jk.toml"), "name = \"yplat\"\nversion = \"1.2.0\"\n\n[workspace]\nmembers = [\"y\"]\n")
	writeAll(t, filepath.Join(root, "yplat/y/jk.toml"), "name = \"y\"\n\n[java]\ngroup = \"com.example.y\"\nversion = 25\n")
	writeAll(t, filepath.Join(root, "yplat/y/src/main/java/com/example/y/Y.java"),
		"package com.example.y;\n\npublic final class Y {\n    public static String word() {\n        return \"source\";\n    }\n}\n")
	app := filepath.Join(root, "app")
	writeAll(t, filepath.Join(app, "jk.toml"), "name = \"app\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.application]\nmain = \"app.Main\"\nassembly = true\n\n"+
		"[java.includes]\nyplat = \"../yplat\"\n\n[java.provided-dependencies]\na = \"com.example.y:a:1.0.0\"\nb = \"com.example.y:b:1.0.0\"\n\n"+
		"[java.repositories.local]\nurl = \""+fileURL(repo)+"/\"\ngroups = [\"com.example.y\"]\n")
	writeAll(t, filepath.Join(app, "src/main/java/app/Main.java"),
		"package app;\n\npublic final class Main {\n    static String word() {\n        return com.example.y.Y.word();\n    }\n\n    public static void main(String[] args) {\n        System.out.println(\"app\");\n    }\n}\n")
	if r := e.jk(app, "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	b, err := os.ReadFile(findOut(t, app, "app-1.0.0-SNAPSHOT-all.jar"))
	if err != nil {
		t.Fatal(err)
	}
	if zipHas(t, b, "com/example/y/Y.class") || !zipHas(t, b, "app/Main.class") {
		t.Errorf("the jar holds %v, want app's own classes alone", zipNames(t, b))
	}
}
