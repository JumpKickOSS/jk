package e2e

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// shippedJars are the jars of an archive's or a directory's names, but for app's own, without the
// snapshot version of a member's.
func shippedJars(names []string) (jars []string) {
	for _, n := range names {
		if base := path.Base(filepath.ToSlash(n)); strings.HasSuffix(base, ".jar") {
			jars = append(jars, strings.TrimSuffix(strings.TrimSuffix(base, ".jar"), "-1.0.0-SNAPSHOT"))
		}
	}
	slices.Sort(jars)
	return jars
}

// A program ships the members and packages every path of edges brings it, less what each path leaves
// out: an exclusion holds for the path it is on, a sibling's optional member is the sibling's own, the
// version the program itself declares in any table is the one, and what it declares provided is in
// nothing it ships, whatever else brings it, with what that alone brings.
func TestJavaWhatEveryPathShips(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	repo, root := filepath.Join(dir, "repo"), filepath.Join(dir, "ws")
	mavenRepo(t, repo, map[string][]string{
		"com.example.x:lang:1.0.0": nil,
		"com.example.x:lang:1.5.0": nil,
		"com.example.x:lang:2.0.0": nil,
		"com.example.x:text:1.0.0": {"com.example.x:lang:1.0.0"},
		"com.example.x:log:1.0.0":  {"com.example.x:lang:1.5.0"},
		"com.example.x:api:1.0.0":  {"com.example.x:spec:1.0.0"},
		"com.example.x:spec:1.0.0": nil,
		"com.example.x:web:1.0.0":  {"com.example.x:api:1.0.0", "com.example.x:lang:1.0.0"},
	})
	const lang, text, noText = `lang = "com.example.x:lang:`, `text = "com.example.x:text:1.0.0"`, `exclude = ["com.example.x:text"]`
	libs := []struct{ name, tables string }{
		{"core", "[java.dependencies]\n" + text},
		{"alpha", "[java.dependencies]\ncore = { workspace = true, " + noText + " }"},
		{"beta", "[java.dependencies]\ncore.workspace = true"},
		{"maybe", "[java.dependencies]\ncore = { workspace = true, optional = true }"},
		{"old", "[java.dependencies]\n" + lang + `1.0.0"`},
	}
	programs := []struct {
		name, tables string
		want         []string
	}{
		{"twopaths", "[java.dependencies]\nalpha.workspace = true\nbeta.workspace = true", []string{"alpha", "beta", "core", "lang-1.0.0", "text-1.0.0"}},
		{"runtimepath", "[java.dependencies]\nalpha.workspace = true\n[java.runtime-dependencies]\nbeta.workspace = true", []string{"alpha", "beta", "core", "lang-1.0.0", "text-1.0.0"}},
		{"onepath", "[java.dependencies]\nalpha.workspace = true", []string{"alpha", "core"}},
		{"optional", "[java.dependencies]\nmaybe.workspace = true", []string{"maybe"}},
		{"nomember", "[java.dependencies]\nbeta = { workspace = true, exclude = [\"com.example:core\"] }", []string{"beta"}},
		{"runtimepin", "[java.dependencies]\nold.workspace = true\n[java.runtime-dependencies]\n" + lang + `2.0.0"`, []string{"lang-2.0.0", "old"}},
		{"testpin", "[java.dependencies]\nold.workspace = true\n[java.test-dependencies]\n" + lang + `2.0.0"`, []string{"lang-2.0.0", "old"}},
		{"newer", "[java.dependencies]\nold.workspace = true\nlog = \"com.example.x:log:1.0.0\"\n[java.test-dependencies]\n" + lang + `1.0.0"`, []string{"lang-1.5.0", "log-1.0.0", "old"}},
		{"managed", "[java.dependencies]\nold.workspace = true\n[java.managed-dependencies]\n" + lang + `2.0.0"`, []string{"lang-2.0.0", "old"}},
		{"provided", "[java.dependencies]\nweb = \"com.example.x:web:1.0.0\"\n[java.provided-dependencies]\napi = \"com.example.x:api:1.0.0\"", []string{"lang-1.0.0", "web-1.0.0"}},
		{"providedmember", "[java.dependencies]\nbeta.workspace = true\nold.workspace = true\n[java.provided-dependencies]\ncore.workspace = true", []string{"beta", "lang-1.0.0", "old"}},
	}
	var members []string
	head := func(name string) string {
		members = append(members, name)
		return "name = \"" + name + "\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n"
	}
	class := func(name, body string) {
		writeFile(t, filepath.Join(root, name, "src/main/java", name, "Main.java"), "package "+name+";\n\npublic final class Main {\n"+body+"}\n")
	}
	for _, l := range libs {
		writeFile(t, filepath.Join(root, l.name, "jk.toml"), head(l.name)+l.tables+"\n")
		class(l.name, "")
	}
	for _, p := range programs {
		writeFile(t, filepath.Join(root, p.name, "jk.toml"), head(p.name)+"[java.application]\nmain = \""+p.name+".Main\"\nlib-dir = \"lib\"\n\n[java.war]\nwebapp = \"src/main/webapp\"\n\n"+p.tables+"\n")
		writeFile(t, filepath.Join(root, p.name, "src/main/webapp/index.html"), "<p>hello</p>\n")
		class(p.name, "    public static void main(String[] args) {}\n")
	}
	writeFile(t, filepath.Join(root, "jk.toml"), "name = \"ws\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\""+strings.Join(members, "\", \"")+
		"\"]\n\n[java.repositories.local]\nurl = \""+fileURL(repo)+"/\"\ngroups = [\"com.example.x\"]\n")
	// Not firstJavaBuild, which reads a resolve that fails as packages no test seeded.
	if r := e.jk(root, "-O", "jsonl", "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	for _, p := range programs {
		war, err := os.ReadFile(filepath.Join(root, "target", p.name, p.name+"-1.0.0-SNAPSHOT.war"))
		if err != nil {
			t.Fatal(err)
		}
		if got := shippedJars(zipNames(t, war)); !slices.Equal(got, p.want) {
			t.Errorf("%s's war ships %v, want %v", p.name, got, p.want)
		}
		found, err := os.ReadDir(filepath.Join(root, "target", p.name, "lib"))
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, f := range found {
			names = append(names, f.Name())
		}
		if got := shippedJars(names); !slices.Equal(got, p.want) {
			t.Errorf("%s's lib directory holds %v, want %v", p.name, got, p.want)
		}
	}
}

// A Boot application's provided dependency is out of its war though another package brings it too, as
// the container's Tomcat is under spring-boot-starter-web.
func TestJavaSpringBootWarProvided(t *testing.T) {
	e := springBootEnvWith(t, nil)
	root := fixture(t, "javaboot")
	manifest := filepath.Join(root, "jk.toml")
	writeFile(t, manifest, read(t, manifest)+"\n[java.war]\n\n[java.provided-dependencies]\naop = { group = \"org.springframework\", name = \"spring-aop\" }\n")
	if r := firstJavaBuild(t, e, root, "-O", "jsonl", "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	war, err := os.ReadFile(findOut(t, root, "sb-1.0.0-SNAPSHOT.war"))
	if err != nil {
		t.Fatal(err)
	}
	got := shippedJars(zipNames(t, war))
	if slices.Contains(got, "spring-aop-7.0.10") || !slices.Contains(got, "spring-context-7.0.10") {
		t.Errorf("the war ships %v, want spring-context and not spring-aop", got)
	}
}
