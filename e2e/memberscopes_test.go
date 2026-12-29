package e2e

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/packs/java/javatest"
)

// scopedMembers writes three members, prov, late and tool, each of one class with a package of its
// own, for app to name in its provided, runtime and development table.
func scopedMembers(t *testing.T, root string) (tables string) {
	t.Helper()
	for _, m := range []struct{ name, table, pkg, uses string }{
		{"prov", "provided", `commons-lang3 = "3.21.0"`, "org.apache.commons.lang3.StringUtils"},
		{"late", "runtime", `jspecify = "org.jspecify:jspecify:1.0.0"`, "org.jspecify.annotations.Nullable"},
		{"tool", "dev", `lombok = "1.18.48"`, "lombok.Getter"},
	} {
		writeFile(t, filepath.Join(root, m.name, "jk.toml"), "name = \""+m.name+"\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.dependencies]\n"+m.pkg+"\n")
		writeFile(t, filepath.Join(root, m.name, "src/main/java", m.name, "It.java"),
			"package "+m.name+";\n\npublic final class It {\n    public static final Class<?> USES = "+m.uses+".class;\n}\n")
		tables += "\n[java." + m.table + "-dependencies]\n" + m.name + ".workspace = true\n"
	}
	return tables
}

// hasIt is Java that says which of the three members a class path has, each with its package.
const hasIt = `    static String has() {
        StringBuilder out = new StringBuilder("has");
        for (String name : new String[] {"prov", "late", "tool"}) {
            try {
                Class.forName(name + ".It").getField("USES").get(null);
                out.append(' ').append(name);
            } catch (ReflectiveOperationException | LinkageError e) {
                // not on this class path
            }
        }
        return out.append('.').toString();
    }
`

// shippedMembers are the members, and the packages of theirs, among the files of an archive.
func shippedMembers(names []string) (found []string) {
	for _, n := range names {
		base := path.Base(filepath.ToSlash(n))
		for member, pkg := range map[string]string{"prov": "commons-lang3", "late": "jspecify", "tool": "lombok"} {
			if strings.HasPrefix(n, member+"/It") || strings.HasPrefix(base, member+"-") || base == member+".jar" {
				found = append(found, member)
			}
			classes := map[string]string{"prov": "org/apache/commons/lang3/StringUtils.class", "late": "org/jspecify/annotations/Nullable.class", "tool": "lombok/Getter.class"}[member]
			if n == classes || strings.HasPrefix(base, pkg+"-") {
				found = append(found, pkg)
			}
		}
	}
	slices.Sort(found)
	return slices.Compact(found)
}

// A member is where a package of the same table is: a provided one where its consumer is compiled
// and tested, a runtime one where it runs and in what it ships, a development one beside the program
// jk run starts, and nowhere else.
func TestJavaMemberIsWhereItsTableSays(t *testing.T) {
	e := javaEnv(t)
	reg := newOCIRegistry(t)
	reg.seedBase(t, "e2e/base", "25-jre")
	root := filepath.Join(t.TempDir(), "ws")
	tables := scopedMembers(t, root)
	writeFile(t, filepath.Join(root, "jk.toml"), "name = \"ws\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"prov\", \"late\", \"tool\", \"app\"]\n")
	writeFile(t, filepath.Join(root, "app/jk.toml"), "name = \"app\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n"+
		"\n[java.application]\nmain = \"app.Main\"\nassembly = true\nlib-dir = \"lib\"\n\n[java.war]\nwebapp = \"src/main/webapp\"\n\n[image]\nbase = \""+reg.host()+"/e2e/base:25-jre\"\n"+tables)
	writeFile(t, filepath.Join(root, "app/src/main/webapp/index.html"), "<p>hello</p>\n")
	main := filepath.Join(root, "app/src/main/java/app/Main.java")
	source := "package app;\n\npublic final class Main {\n    static Class<?> compiled() { return prov.It.USES; }\n" + hasIt +
		"    public static void main(String[] args) { System.out.println(has()); }\n}\n"
	writeFile(t, main, source)
	if r := firstJavaBuild(t, e, root, "-O", "jsonl", "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}

	want := []string{"jspecify", "late"}
	for _, file := range []string{"-all.jar", ".war"} {
		b, err := os.ReadFile(filepath.Join(root, "target/app/app-1.0.0-SNAPSHOT"+file))
		if err != nil {
			t.Fatal(err)
		}
		if got := shippedMembers(zipNames(t, b)); !slices.Equal(got, want) {
			t.Errorf("app%s ships %v, want %v; it holds %v", file, got, want, zipNames(t, b))
		}
	}
	var libs []string
	found, err := os.ReadDir(filepath.Join(root, "target/app/lib"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		libs = append(libs, f.Name())
	}
	if got := shippedMembers(libs); !slices.Equal(got, want) {
		t.Errorf("app's lib directory ships %v, want %v; it holds %v", got, want, libs)
	}
	archive := filepath.Join(t.TempDir(), "app.tar")
	if r := e.jk(root, "image", "-m", "app", "--tarball", archive); r.code != 0 {
		t.Fatalf("jk image --tarball: %s", r)
	}
	files := unpack(t, archive).files
	if got := shippedMembers(files); !slices.Equal(got, want) {
		t.Errorf("app's image ships %v, want %v; it holds %v", got, want, files)
	}
	locked := lockedScopes(t, root)
	for pkg, want := range map[string]string{"org.apache.commons:commons-lang3": "provided", "org.jspecify:jspecify": "runtime", "org.projectlombok:lombok": "dev"} {
		if got := locked[pkg]["app"]; !slices.Contains(got, want) || slices.Contains(got, "main") {
			t.Errorf("%s is locked %v in app, want %s", pkg, got, want)
		}
	}
	if r := e.jk(root, "run", "-m", "app"); r.code != 0 || !strings.Contains(r.stdout, "has late tool.") {
		t.Errorf("jk run -m app: %s", r)
	}
	writeFile(t, filepath.Join(root, "app/src/test/java/app/MainTest.java"),
		"package app;\n\nclass MainTest {\n    @org.junit.jupiter.api.Test\n    void has() {\n        org.junit.jupiter.api.Assertions.assertEquals(\"has prov late.\", Main.has());\n    }\n}\n")
	if r := e.jk(root, "test", "-m", "app"); r.code != 0 {
		t.Errorf("jk test -m app: %s", r)
	}
	for _, name := range []string{"late", "tool"} {
		writeFile(t, main, strings.Replace(source, "prov.It.USES", name+".It.USES", 1))
		if r := e.jk(root, "build", "-m", "app"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "package "+name+" does not exist") {
			t.Errorf("app compiles against %s: %s", name, r)
		}
	}
}

// Spring Boot's program is its own container, so nobody else brings what is provided: its jar and jk
// run have a provided member with that member's packages, as they have a provided library. Boot's Maven
// plugin does the same with a module of <scope>provided</scope>, and its Gradle plugin with a
// providedRuntime project. A runtime member is there too, and a development one in jk run alone.
func TestJavaSpringBootMemberScopes(t *testing.T) {
	e := springBootEnvWith(t, javatest.FixturePackages)
	root := filepath.Join(t.TempDir(), "ws")
	tables := scopedMembers(t, root)
	boot := fixture(t, "javaboot")
	writeFile(t, filepath.Join(root, "jk.toml"), "name = \"ws\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"prov\", \"late\", \"tool\", \"sb\"]\n")
	writeFile(t, filepath.Join(root, "sb/jk.toml"), read(t, filepath.Join(boot, "jk.toml"))+tables)
	source := read(t, filepath.Join(boot, "src/main/java/sb/App.java"))
	source = strings.Replace(source, `" param=" + param`, `" param=" + param + " " + has()`, 1)
	source = strings.Replace(source, "public class App {\n", "public class App {\n    static Class<?> compiled() { return prov.It.USES; }\n"+hasIt, 1)
	writeFile(t, filepath.Join(root, "sb/src/main/java/sb/App.java"), source)
	if r := firstJavaBuild(t, e, root, "-O", "jsonl", "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	b, err := os.ReadFile(filepath.Join(root, "target/sb/sb-1.0.0-SNAPSHOT.jar"))
	if err != nil {
		t.Fatal(err)
	}
	names := zipNames(t, b)
	if !slices.ContainsFunc(names, func(n string) bool { return strings.HasPrefix(n, "BOOT-INF/lib/spring-boot-") }) {
		t.Fatalf("not a boot jar: %v", names)
	}
	if got, want := shippedMembers(names), []string{"commons-lang3", "jspecify", "late", "prov"}; !slices.Equal(got, want) {
		t.Errorf("the boot jar ships %v, want %v; it holds %v", got, want, names)
	}
	if r := e.jk(root, "run", "-m", "sb", "--", "ada"); r.code != 0 || !strings.Contains(r.stdout, "hello ada param=name has prov late tool.") {
		t.Errorf("jk run -m sb: %s", r)
	}
}

// What an edge onto a member excludes stays out of what comes through it, for that consumer alone.
func TestJavaExclusionsOnAMember(t *testing.T) {
	e := javaEnv(t)
	root := filepath.Join(t.TempDir(), "ws")
	writeFile(t, filepath.Join(root, "jk.toml"), "name = \"ws\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"lib\", \"less\", \"all\"]\n")
	for name, tables := range map[string]string{
		"lib":  "commons-lang3 = \"3.21.0\"\njspecify = \"org.jspecify:jspecify:1.0.0\"\n",
		"less": "lib = { workspace = true, exclude = [\"org.apache.commons:*\"] }\n",
		"all":  "lib.workspace = true\n",
	} {
		writeFile(t, filepath.Join(root, name, "jk.toml"), "name = \""+name+"\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.application]\nmain = \""+name+".Main\"\nlib-dir = \"lib\"\n\n[java.dependencies]\n"+tables)
		writeFile(t, filepath.Join(root, name, "src/main/java", name, "Main.java"), "package "+name+";\n\npublic final class Main {\n    public static void main(String[] args) {}\n}\n")
	}
	if r := firstJavaBuild(t, e, root, "-O", "jsonl", "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	for name, want := range map[string][]string{
		"less": {"jspecify-1.0.0.jar", "lib-1.0.0-SNAPSHOT.jar"},
		"all":  {"commons-lang3-3.21.0.jar", "jspecify-1.0.0.jar", "lib-1.0.0-SNAPSHOT.jar"},
	} {
		found, err := os.ReadDir(filepath.Join(root, "target", name, "lib"))
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, f := range found {
			got = append(got, f.Name())
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s ships %v, want %v", name, got, want)
		}
	}
}
