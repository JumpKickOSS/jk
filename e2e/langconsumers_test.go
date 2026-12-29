package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/packs/java/javatest"
)

// langLibraries are Kotlin, Groovy and Scala libraries whose manifests do not name their language's
// library, which jk puts on their class paths unasked, with one that names it, one whose platform
// manages it, one that needs it for its tests alone, and a Java library on top of the Kotlin one.
var langLibraries = map[string]string{
	"jk.toml": "name = \"libs\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.acme\"\nversion = 25\n\n[workspace]\nmembers = [\"klib\", \"glib\", \"slib\", \"kown\", \"kbom\", \"ktest\", \"over\"]\n",

	"klib/jk.toml":                  "name = \"klib\"\n\n[java]\nkotlin = \"=2.4.21\"\n",
	"klib/src/main/kotlin/K.kt":     "package klib\n\nclass K {\n    fun says(): String = listOf(\"kotlin\", \"library\").joinToString(\" \")\n}\n",
	"glib/jk.toml":                  "name = \"glib\"\n\n[java]\ngroovy = \"=6.0.0\"\n",
	"glib/src/main/groovy/G.groovy": "package glib\n\nclass G {\n    String says() { ['groovy', 'library'].join(' ') }\n}\n",
	"slib/jk.toml":                  "name = \"slib\"\n\n[java]\nscala = \"=3.8.1\"\n",
	"slib/src/main/scala/S.scala":   "package slib\n\nclass S:\n  def says: String = List(\"scala\", \"library\").mkString(\" \")\n",

	"kown/jk.toml":              "name = \"kown\"\n\n[java]\nkotlin = \"=2.4.21\"\n\n[java.export-dependencies]\nkotlin-stdlib = \"org.jetbrains.kotlin:kotlin-stdlib:2.4.21\"\n",
	"kown/src/main/kotlin/O.kt": "package kown\n\nclass O {\n    fun says(): String = listOf(\"own\").first()\n}\n",
	"kbom/jk.toml":              "name = \"kbom\"\n\n[java]\nkotlin = \"=2.4.21\"\n\n[java.platform-dependencies]\nkotlin-bom = \"org.jetbrains.kotlin:kotlin-bom:2.4.21\"\n",
	"kbom/src/main/kotlin/B.kt": "package kbom\n\nclass B {\n    fun says(): String = listOf(\"bom\").first()\n}\n",

	"ktest/jk.toml":                  "name = \"ktest\"\n\n[java]\nkotlin = \"=2.4.21\"\n",
	"ktest/src/main/java/T.java":     "package ktest;\n\npublic class T {\n    public String says() { return \"java\"; }\n}\n",
	"ktest/src/test/kotlin/TTest.kt": "package ktest\n\nimport org.junit.jupiter.api.Assertions.assertEquals\nimport org.junit.jupiter.api.Test\n\nclass TTest {\n    @Test fun says() { assertEquals(\"java\", listOf(T().says()).first()) }\n}\n",

	"over/jk.toml":              "name = \"over\"\n\n[java.dependencies]\nklib.workspace = true\n",
	"over/src/main/java/V.java": "package over;\n\npublic class V {\n    public String says() { return \"over \" + new klib.K().says(); }\n}\n",
}

const langConsumerMain = `package app;

public class Main {
    public static void main(String[] args) {
        System.out.println(String.join("; ", new klib.K().says(), new glib.G().says(), new slib.S().says(),
                new kown.O().says(), new kbom.B().says(), new ktest.T().says(), new over.V().says()));
    }
}
`

// What jk install writes for a Kotlin, Groovy or Scala library is enough for whoever uses it: the POM
// names the language's library as the Kotlin Gradle plugin's does (compile, at the version the
// library was built with), once though the manifest names it too, and not for tests' sake. Programs
// that real Maven, real Gradle and jk build on the installed libraries, naming no language, run.
// jk publish sends that POM and a bill of materials that names the library.
// Maven and Gradle fetch their plugins, so it runs under JK_E2E_NETWORK=1 alone.
func TestJavaConsumersOfLanguageLibraries(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("downloads compilers and the build tools' plugins: JK_E2E_NETWORK=1")
	}
	mvn, gradle := mavenHome(), gradleHome()
	if mvn == "" || gradle == "" {
		t.Skip("needs a Maven and a Gradle (JK_E2E_MAVEN_HOME, JK_E2E_GRADLE_HOME)")
	}
	var stores javatest.Stores
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		stores = javatest.Seed(t, dir, nil)
		return stores
	})
	repo := newLoopbackRepo(t)
	libs := filepath.Join(t.TempDir(), "libs")
	for name, text := range langLibraries {
		if name == "jk.toml" {
			text += "\n[java.publish]\nrepository = \"corp\"\n\n[java.repositories.corp]\nurl = \"" + repo.srv.URL + "/maven/\"\ngroups = [\"com.corp.none\"]\n"
		}
		writeAll(t, filepath.Join(libs, name), text)
	}
	if r := firstJavaBuild(t, e, libs, "install"); r.code != 0 {
		t.Fatalf("jk install: %s", r)
	}
	names := []string{"klib", "glib", "slib", "kown", "kbom", "ktest", "over"}
	for name, want := range map[string]string{
		"klib": "kotlin-stdlib 2.4.21", "kown": "kotlin-stdlib 2.4.21", "kbom": "kotlin-stdlib 2.4.21",
		"glib": "groovy 6.0.0", "slib": "scala3-library_3 3.8.1", "ktest": "", "over": "klib 1.0.0-SNAPSHOT",
	} {
		pom := read(t, filepath.Join(stores.M2, "com/acme", name, "1.0.0-SNAPSHOT", name+"-1.0.0-SNAPSHOT.pom"))
		if got := strings.Join(compileDependencies(pom), ", "); got != want {
			t.Errorf("%s's POM has the compile dependencies %q, want %q:\n%s", name, got, want, pom)
		}
	}

	// jk publish sends the same POM, and a bill of materials that has the library too.
	e.stdin = shipPass
	r := e.jk(libs, "repo", "login", "corp", "--url", repo.srv.URL+"/maven", "-s", shipUser)
	e.stdin = ""
	if r.code != 0 {
		t.Fatalf("jk repo login: %s", r)
	}
	if r := e.jk(libs, "publish", "-S"); r.code != 0 {
		t.Fatalf("jk publish: %s", r)
	}
	for name, purl := range map[string]string{
		"klib": "pkg:maven/org.jetbrains.kotlin/kotlin-stdlib@2.4.21", "kown": "pkg:maven/org.jetbrains.kotlin/kotlin-stdlib@2.4.21",
		"glib": "pkg:maven/org.apache.groovy/groovy@6.0.0", "slib": "pkg:maven/org.scala-lang/scala3-library_3@3.8.1",
	} {
		sent := func(suffix string) string {
			for _, p := range repo.paths() {
				if strings.Contains(p, "/com/acme/"+name+"/") && strings.HasSuffix(p, suffix) {
					repo.mu.Lock()
					defer repo.mu.Unlock()
					return string(repo.files[p])
				}
			}
			t.Errorf("jk publish sent no %s of %s: %v", suffix, name, repo.paths())
			return ""
		}
		if sbom := sent("-cyclonedx.json"); !strings.Contains(sbom, purl) {
			t.Errorf("%s's bill of materials lacks %s:\n%s", name, purl, sbom)
		}
		if got, want := sent(".pom"), read(t, filepath.Join(stores.M2, "com/acme", name, "1.0.0-SNAPSHOT", name+"-1.0.0-SNAPSHOT.pom")); got != strings.ReplaceAll(want, "-SNAPSHOT", "") {
			t.Errorf("%s is published with another POM than it is installed with:\n%s\n%s", name, got, want)
		}
	}

	const want = "kotlin library; groovy library; scala library; own; bom; java; over kotlin library"
	java := filepath.Join(jdkHome(), "bin", exe("java"))
	local := "-Dmaven.repo.local=" + stores.M2
	t.Run("maven", func(t *testing.T) {
		dir := t.TempDir()
		deps := ""
		for _, n := range names {
			deps += "<dependency><groupId>com.acme</groupId><artifactId>" + n + "</artifactId><version>1.0.0-SNAPSHOT</version></dependency>"
		}
		writeAll(t, filepath.Join(dir, "pom.xml"), "<project><modelVersion>4.0.0</modelVersion><groupId>x</groupId><artifactId>app</artifactId><version>1</version>"+
			"<properties><maven.compiler.release>25</maven.compiler.release></properties><dependencies>"+deps+"</dependencies></project>\n")
		writeAll(t, filepath.Join(dir, "src/main/java/app/Main.java"), langConsumerMain)
		runTool(t, e, dir, filepath.Join(mvn, "bin", mvnLauncher()), "-B", "-ntp", local, "compile", "org.apache.maven.plugins:maven-dependency-plugin:3.8.1:copy-dependencies", "-DincludeScope=runtime")
		if out := runTool(t, e, dir, java, "-cp", filepath.Join("target", "classes")+string(os.PathListSeparator)+filepath.Join("target", "dependency", "*"), "app.Main"); !strings.Contains(out, want) {
			t.Errorf("the program Maven builds says %q, want %q", out, want)
		}
	})
	t.Run("gradle", func(t *testing.T) {
		dir := t.TempDir()
		deps := ""
		for _, n := range names {
			deps += "    implementation(\"com.acme:" + n + ":1.0.0-SNAPSHOT\")\n"
		}
		writeAll(t, filepath.Join(dir, "settings.gradle.kts"), "rootProject.name = \"app\"\n")
		writeAll(t, filepath.Join(dir, "build.gradle.kts"), "plugins { application }\nrepositories { mavenLocal(); mavenCentral() }\napplication { mainClass = \"app.Main\" }\ndependencies {\n"+deps+"}\n")
		writeAll(t, filepath.Join(dir, "src/main/java/app/Main.java"), langConsumerMain)
		if out := runTool(t, e, dir, filepath.Join(gradle, "bin", exe("gradle")), "--no-scan", "--no-daemon", "-q", local, "run"); !strings.Contains(out, want) {
			t.Errorf("the program Gradle builds says %q, want %q", out, want)
		}
	})
	t.Run("jk", func(t *testing.T) {
		e := e.sub(t)
		dir := t.TempDir()
		deps := ""
		for _, n := range names {
			deps += n + " = \"com.acme:" + n + ":1.0.0-SNAPSHOT\"\n"
		}
		writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"app\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"x\"\nversion = 25\n\n[java.application]\nmain = \"app.Main\"\n\n[java.dependencies]\n"+deps)
		writeAll(t, filepath.Join(dir, "src/main/java/app/Main.java"), langConsumerMain)
		if r := e.jk(dir, "run"); r.code != 0 || !strings.Contains(r.stdout, want) {
			t.Errorf("the program jk builds: %s, want %q", r, want)
		}
	})
}

// compileDependencies are the dependencies of compile scope that a POM declares, "<artifact> <version>".
func compileDependencies(pom string) (out []string) {
	if _, after, managed := strings.Cut(pom, "</dependencyManagement>"); managed {
		pom = after
	}
	for _, d := range strings.Split(pom, "<dependency>")[1:] {
		d, _, _ = strings.Cut(d, "</dependency>")
		field := func(name string) string {
			_, after, _ := strings.Cut(d, "<"+name+">")
			v, _, _ := strings.Cut(after, "<")
			return v
		}
		if s := field("scope"); s == "" || s == "compile" {
			out = append(out, field("artifactId")+" "+field("version"))
		}
	}
	return out
}
