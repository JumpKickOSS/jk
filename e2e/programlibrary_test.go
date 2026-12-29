package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/packs/java/javatest"
)

// A Spring Boot member is a library to the members that depend on it, though its own jar is a program
// with the classes under BOOT-INF/: Gradle takes the plain jar there, and Maven has the trap unless
// repackage is given a classifier.
func TestJavaSpringBootMemberIsALibraryToOthers(t *testing.T) {
	e := springBootEnvWith(t, javatest.FixturePackages)
	boot := fixture(t, "javaboot")
	table := "\n[java.spring-boot]\nversion = \"4.1.2\"\n"
	manifest := read(t, filepath.Join(boot, "jk.toml"))
	programIsALibrary(t, e, os.Getenv("JK_E2E_NATIVE"), map[string]string{
		"prog/jk.toml":                   strings.Replace(manifest, `name = "sb"`, `name = "prog"`, 1),
		"prog/src/main/java/sb/App.java": read(t, filepath.Join(boot, "src/main/java/sb/App.java")),
		"top/jk.toml":                    "name = \"top\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.dependencies]\nspring-boot = { group = \"org.springframework.boot\" }\nprog.workspace = true\n\n[java.application]\nmain = \"ear.Main\"\n" + table,
	}, "java -jar top", func(root string) []string {
		return []string{"-jar", filepath.Join(root, "target/top/top-1.0.0-SNAPSHOT.jar")}
	})
}

// The same of a Quarkus member, whose jar has none of its classes: another Quarkus application that
// uses it is augmented over them.
func TestJavaQuarkusMemberIsALibraryToOthers(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("Quarkus's platform, bootstrap and extensions come from Maven Central: JK_E2E_NETWORK=1")
	}
	e := quarkusEnv(t)
	manifest := func(name, rest string) string {
		return "name = \"" + name + "\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.quarkus]\nversion = \"" + quarkusVersion +
			"\"\n\n[java.dependencies]\nquarkus-arc = { group = \"io.quarkus\", name = \"quarkus-arc\" }\n" + rest
	}
	// Quarkus's libraries go into a native image by its own augmentation alone, which jk does not run.
	programIsALibrary(t, e, "", map[string]string{
		"prog/jk.toml":                   manifest("prog", ""),
		"prog/src/main/java/sb/App.java": "package sb;\n\npublic class App {\n    public static final class Greeter {\n        public String greet(String name) {\n            return \"hello \" + name;\n        }\n    }\n}\n",
		"top/jk.toml":                    manifest("top", "prog.workspace = true\n"),
		"top/src/main/java/top/Top.java": "package top;\n\nimport io.quarkus.runtime.QuarkusApplication;\nimport io.quarkus.runtime.annotations.QuarkusMain;\n\n@QuarkusMain\npublic class Top implements QuarkusApplication {\n    @Override\n    public int run(String... args) {\n        System.out.println(ear.Main.says());\n        return 0;\n    }\n}\n",
	}, "java -jar top", func(root string) []string {
		return []string{"-jar", filepath.Join(root, "target/top/quarkus-app/quarkus-run.jar")}
	})
}

// programIsALibrary builds a workspace of files, whose member prog is a framework's program and whose
// member top is another that uses it, and of ear, a plain application that uses prog's class
// sb.App.Greeter and its resource word.txt. ear and top run with them wherever they run: under jk
// run and jk test, from the fat jar, the lib directory, the image, the native executable (with a GraalVM, graal) and top's own
// artifact (topArgs), and the war has them. prog itself stays a program, no build but that of a member
// using it makes the jar the others read, and jk install warns of what an outsider gets.
func programIsALibrary(t *testing.T, e *env, graal string, files map[string]string, topName string, topArgs func(root string) []string) {
	t.Helper()
	reg := newOCIRegistry(t)
	reg.seedBase(t, "e2e/base", "25-jre")
	root := filepath.Join(t.TempDir(), "ws")
	const uses = `package ear;

public class Main {
    public static String says() {
        try (var in = sb.App.class.getResourceAsStream("/word.txt")) {
            return new sb.App.Greeter().greet(new String(in.readAllBytes()).strip());
        } catch (java.io.IOException e) {
            throw new java.io.UncheckedIOException(e);
        }
    }

    public static void main(String[] args) {
        System.out.println(says());
    }
}
`
	const want = "hello library"
	native := ""
	if graal != "" {
		native = "\n[java.native]\nargs = [\"-H:IncludeResources=word.txt\"]\n"
	}
	for name, text := range with(files, "", map[string]string{
		"jk.toml":                          "name = \"ws\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"prog\", \"top\", \"ear\"]\n",
		"prog/src/main/resources/word.txt": "library\n",
		"top/src/main/java/ear/Main.java":  uses,
		"ear/jk.toml": "name = \"ear\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.dependencies]\nprog.workspace = true\n" +
			"\n[java.application]\nmain = \"ear.Main\"\nassembly = true\nlib-dir = \"lib\"\n\n[java.war]\n\n[image]\nbase = \"" + reg.host() + "/e2e/base:25-jre\"\n" + native,
		"ear/src/main/java/ear/Main.java":     uses,
		"ear/src/test/java/ear/MainTest.java": "package ear;\n\nclass MainTest {\n    @org.junit.jupiter.api.Test\n    void says() {\n        org.junit.jupiter.api.Assertions.assertEquals(\"" + want + "\", Main.says());\n    }\n}\n",
	}) {
		writeAll(t, filepath.Join(root, name), text)
	}

	// Alone, prog is its program and nothing more.
	r := firstJavaBuild(t, e, root, "-O", "jsonl", "build", "-S", "-m", "prog")
	if r.code != 0 {
		t.Fatalf("jk build -m prog: %s", r)
	}
	made := func(out string) bool {
		_, ok := stepStatuses(t, out)["prog java:library-jar"]
		return ok
	}
	if made(r.stdout) {
		t.Errorf("jk build -m prog makes the jar only another member reads: %v", stepStatuses(t, r.stdout))
	}
	if r = e.jk(root, "-O", "jsonl", "build", "-S"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	if !made(r.stdout) {
		t.Errorf("jk build makes no jar of prog for ear and top: %v", stepStatuses(t, r.stdout))
	}

	java := filepath.Join(jdkHome(), "bin", exe("java"))
	starts := func(name, dir string, argv ...string) {
		t.Helper()
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir, cmd.Env = dir, slices.Clone(e.vars)
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), want) {
			t.Errorf("%s: %v, want %q:\n%s", name, err, want, out)
		}
	}
	starts("the fat jar", root, java, "-jar", filepath.Join(root, "target/ear/ear-1.0.0-SNAPSHOT-all.jar"))
	starts("the lib directory", root, java, "-jar", filepath.Join(root, "target/ear/ear.jar"))
	starts(topName, root, append([]string{java}, topArgs(root)...)...)
	for _, m := range []string{"ear", "top"} {
		starts("jk run -m "+m, root, filepath.Join(bin, exe("jk")), "run", "-m", m)
	}
	if r := e.jk(root, "test", "-m", "ear"); r.code != 0 {
		t.Errorf("jk test -m ear: %s", r)
	}
	archive := filepath.Join(t.TempDir(), "ear.tar")
	if r := e.jk(root, "image", "-m", "ear", "--tarball", archive); r.code != 0 {
		t.Fatalf("jk image: %s", r)
	}
	img := unpack(t, archive)
	starts("the image", filepath.Join(img.dir, filepath.FromSlash(img.Config.WorkingDir)), append([]string{java}, img.Config.Entrypoint[1:]...)...)

	war := t.TempDir()
	runTool(t, e, war, filepath.Join(jdkHome(), "bin", exe("jar")), "xf", findOut(t, root, "ear-1.0.0-SNAPSHOT.war"))
	starts("the war's classes", war, java, "-cp", filepath.Join("WEB-INF", "classes")+string(os.PathListSeparator)+filepath.Join("WEB-INF", "lib", "*"), "ear.Main")

	if graal != "" {
		if r := e.run(root, []string{"GRAALVM_HOME=" + graal}, filepath.Join(bin, exe("jk")), "native", "-m", "ear"); r.code != 0 {
			t.Errorf("jk native -m ear: %s", r)
		} else {
			starts("the native executable", root, filepath.Join(root, "target/ear", exe("ear")))
		}
	}

	// Under the member's own coordinate goes its program: said, and a warning where a library needs it.
	r = e.jk(root, "install", "-S")
	if r.code != 0 {
		t.Fatalf("jk install: %s", r)
	}
	said := strings.Join(strings.Fields(r.stdout+r.stderr), " ")
	for _, s := range []string{"what depends on ear needs its classes and does not see them", "top: jk install sends out the program"} {
		if !strings.Contains(said, s) {
			t.Errorf("jk install does not say %q: %s", s, r)
		}
	}
}
