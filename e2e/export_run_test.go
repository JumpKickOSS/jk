package e2e

import (
	"encoding/xml"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const exportedWorkspace = `name = "acme"
version = "1.0.0"

[java]
version = 25
group = "com.acme"

[workspace]
members = ["core", "app"]
`

// core's tests are JUnit jk adds unasked (no test dependency), in a class whose name no build tool
// takes for a test's by default, with a nested class and a tagged test only another suite runs.
const exportedCore = `name = "core"
version = "1.0.0"

[java]
version = 25
group = "com.acme"

[java.dependencies]
commons-lang3 = "3.21.0"
`

const exportedCoreMain = `package com.acme.core;

import org.apache.commons.lang3.StringUtils;

public final class Words {
    private Words() {}

    public static String title(String s) {
        return StringUtils.capitalize(s);
    }
}
`

const exportedCoreTest = `package com.acme.core;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.fail;

import org.junit.jupiter.api.Nested;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;

class WordsBehaviour {
    @Test
    void titles() {
        assertEquals("Hello", Words.title("hello"));
    }

    @Nested
    class Empty {
        @Test
        void staysEmpty() {
            assertEquals("", Words.title(""));
        }
    }

    @Test
    @Tag("integration")
    void another_suites() {
        fail("jk test does not run this one");
    }
}
`

// app is Kotlin beside Java, reads a dependency of core's, and is run from its jar.
const exportedApp = `name = "app"
version = "1.0.0"

[java]
version = 25
group = "com.acme"
kotlin = "2.5.0"

[java.application]
main = "com.acme.app.MainKt"
`

const exportedAppMain = `package com.acme.app

import org.apache.commons.lang3.StringUtils

fun greet(name: String): String = Mark.of("Hello, " + StringUtils.capitalize(name))

fun main() = println(greet("world"))
`

const exportedAppJava = `package com.acme.app;

final class Mark {
    private Mark() {}

    static String of(String s) {
        return s + "!";
    }
}
`

const exportedAppTest = `package com.acme.app

import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Test

class GreetSpec {
    @Test
    fun greets() = assertEquals("Hello, World!", greet("world"))
}
`

// Spring reads the parameter's name from the class file, which holds it under -parameters alone: the
// [java.spring-boot] table's doing, not a key of the manifest's own. Kotlin beside it is open to
// Spring's proxies through a compiler plugin the table brings too.
const exportedSpring = `name = "web"
version = "1.0.0"

[java]
version = 25
group = "com.acme"
kotlin = "2.5.0"

[java.spring-boot]
version = "4.2.1"

[java.application]
main = "com.acme.web.Application"

[java.dependencies]
starter-webmvc = { group = "org.springframework.boot", name = "spring-boot-starter-webmvc" }

[java.test-dependencies]
starter-test = { group = "org.springframework.boot", name = "spring-boot-starter-test" }
`

const exportedSpringMain = `package com.acme.web;

import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.PathVariable;
import org.springframework.web.bind.annotation.RestController;

@SpringBootApplication
@RestController
public class Application {
    @GetMapping("/hello/{name}")
    String hello(@PathVariable String name) {
        return "Hello, " + name;
    }

    public static void main(String[] args) {
        SpringApplication.run(Application.class, args);
    }
}
`

const exportedSpringKotlin = `package com.acme.web

import org.springframework.stereotype.Service

@Service
class Names {
    fun of(id: Int): String = "n" + id
}
`

const exportedSpringTest = `package com.acme.web;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;

import java.lang.reflect.Modifier;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.core.env.Environment;

@SpringBootTest(webEnvironment = SpringBootTest.WebEnvironment.RANDOM_PORT)
class ApplicationTest {
    @Autowired
    private Environment env;

    @Test
    void readsTheNameFromThePath() throws Exception {
        URI uri = URI.create("http://localhost:" + env.getProperty("local.server.port") + "/hello/jk");
        HttpResponse<String> answer = HttpClient.newHttpClient()
                .send(HttpRequest.newBuilder(uri).build(), HttpResponse.BodyHandlers.ofString());
        assertEquals("Hello, jk", answer.body());
    }

    @Test
    void kotlinIsOpenAndNamesItsParameters() throws Exception {
        assertFalse(Modifier.isFinal(Names.class.getModifiers()));
        assertEquals("id", Names.class.getMethod("of", int.class).getParameters()[0].getName());
    }
}
`

// Java 11 sources with Spock specs, by a Groovy only the dependencies name: without its compiler a
// build is green with no tests. The options open a package of the JDK, which --release refuses.
const exportedSpock = `name = "spock"
version = "1.0.0"

[java]
version = 11
group = "com.acme"

[java.javac]
args = ["--add-exports", "java.base/sun.reflect.annotation=ALL-UNNAMED"]

[java.test-dependencies]
spock-core = "org.spockframework:spock-core:2.4-groovy-5.0"
`

const exportedSpockMain = `package com.acme.spock;

public final class Mark {
    private Mark() {}

    public static String of(String s) {
        return s + "!";
    }

    static Class<?> parser() {
        return sun.reflect.annotation.AnnotationParser.class;
    }
}
`

// In no package: Surefire reports a spec by its display name, which leaves the package out.
const exportedSpockSpec = `import com.acme.spock.Mark
import spock.lang.Specification

class MarkSpec extends Specification {
    def "marks"() {
        expect:
        Mark.of("a") == "a!"
    }
}
`

const exportedScala = `name = "scala"
version = "1.0.0"

[java]
version = 25
group = "com.acme"
scala = "3.10.1"
`

const exportedScalaMain = `package com.acme.scala

object Greeter:
  def greet(name: String): String = s"Hello, $name"
`

const exportedScalaTest = `package com.acme.scala

import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Test

class GreeterTest:
  @Test def greets(): Unit = assertEquals("Hello, jk", Greeter.greet("jk"))
`

// TestJavaExportRunsTheSameCases: what jk export maven and gradle write builds with the real tool
// and runs the test cases jk test runs: a Java project, a Kotlin one, a workspace of both, a Spring
// Boot one that needs what its table adds to the compiles, Spock specs, a Scala one, and the Micronaut template, whose tests
// need the main compile's processors. An export warns of what it leaves out and of nothing else.
// Maven and Gradle fetch their plugins, so it runs under JK_E2E_NETWORK=1 alone.
func TestJavaExportRunsTheSameCases(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("downloads the build tools' plugins: JK_E2E_NETWORK=1")
	}
	mvn, gradle := mavenHome(), gradleHome()
	if mvn == "" || gradle == "" {
		t.Skip("needs a Maven and a Gradle (JK_E2E_MAVEN_HOME, JK_E2E_GRADLE_HOME)")
	}
	e := javaEnv(t)
	core := map[string]string{
		"src/main/java/com/acme/core/Words.java":          exportedCoreMain,
		"src/test/java/com/acme/core/WordsBehaviour.java": exportedCoreTest,
	}
	app := map[string]string{
		"src/main/kotlin/com/acme/app/Main.kt":      exportedAppMain,
		"src/main/java/com/acme/app/Mark.java":      exportedAppJava,
		"src/test/kotlin/com/acme/app/GreetSpec.kt": exportedAppTest,
	}
	coreCases := []string{"com.acme.core.WordsBehaviour titles", "com.acme.core.WordsBehaviour$Empty staysEmpty"}
	appCases := []string{"com.acme.app.GreetSpec greets"}
	shared := "\n[java.dependencies]\n"
	for _, c := range []struct {
		name   string
		files  map[string]string
		member string // the program's directory
		cases  []string
		out    []string // what the export says it leaves out
	}{
		{"java", with(core, "", map[string]string{"jk.toml": exportedCore}), "", coreCases, nil},
		{"kotlin", with(app, "", map[string]string{"jk.toml": exportedApp + shared + "commons-lang3 = \"3.21.0\"\n"}), "", appCases, nil},
		{"workspace", with(core, "core/", with(app, "app/", map[string]string{
			"jk.toml": exportedWorkspace, "core/jk.toml": exportedCore, "app/jk.toml": exportedApp + shared + "core.workspace = true\n",
		})), "app", slices.Concat(coreCases, appCases), nil},
		{"spring-boot", map[string]string{
			"jk.toml": exportedSpring,
			"src/main/java/com/acme/web/Application.java":     exportedSpringMain,
			"src/main/kotlin/com/acme/web/Names.kt":           exportedSpringKotlin,
			"src/test/java/com/acme/web/ApplicationTest.java": exportedSpringTest,
		}, "", []string{
			"com.acme.web.ApplicationTest readsTheNameFromThePath",
			"com.acme.web.ApplicationTest kotlinIsOpenAndNamesItsParameters",
		}, []string{"[java.spring-boot]"}},
		{"spock", map[string]string{
			"jk.toml":                                exportedSpock,
			"src/main/java/com/acme/spock/Mark.java": exportedSpockMain,
			"src/test/groovy/MarkSpec.groovy":        exportedSpockSpec,
		}, "", []string{"MarkSpec marks"}, nil},
		{"scala", map[string]string{
			"jk.toml": exportedScala,
			"src/main/scala/com/acme/scala/Greeter.scala":     exportedScalaMain,
			"src/test/scala/com/acme/scala/GreeterTest.scala": exportedScalaTest,
		}, "", []string{"com.acme.scala.GreeterTest greets"}, nil},
		{"micronaut", nil, "", []string{
			"com.example.GreetingControllerTest serviceGreets",
			"com.example.GreetingControllerTest endpointResponds",
		}, []string{"[java.micronaut]", "[test.suites.", "[image]", "[format]"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := e.sub(t)
			dir := t.TempDir()
			for name, text := range c.files {
				writeAll(t, filepath.Join(dir, filepath.FromSlash(name)), text)
			}
			if c.files == nil {
				dir = filepath.Join(dir, "app")
				if r := e.jk(filepath.Dir(dir), "new", "-t", "java/"+c.name+"/hello", "app"); r.code != 0 {
					t.Fatalf("jk new: %s", r)
				}
			}
			r := e.jk(dir, "-O", "jsonl", "test")
			if r.code != 0 {
				t.Fatalf("jk test: %s", r)
			}
			if got := ranCases(t, r.stdout); !slices.Equal(got, sorted(c.cases)) {
				t.Fatalf("jk test ran %q, want %q", got, c.cases)
			}
			// Maven would run the classes jk left in target, whatever it compiled itself.
			for _, m := range []string{"", "core", "app"} {
				if err := os.RemoveAll(filepath.Join(dir, m, "target")); err != nil {
					t.Fatal(err)
				}
			}
			for _, tool := range []string{"maven", "gradle"} {
				r := e.jk(dir, "export", tool)
				if r.code != 0 {
					t.Fatalf("jk export %s: %s", tool, r)
				}
				for line := range strings.Lines(r.stderr) {
					if strings.Contains(line, "warning") && !slices.ContainsFunc(c.out, func(s string) bool { return strings.Contains(line, s) }) {
						t.Errorf("jk export %s says %q", tool, line)
					}
				}
			}
			runTool(t, e, dir, filepath.Join(mvn, "bin", mvnLauncher()), "-B", "-q", "-Dkotlin.compiler.daemon=false", "package")
			if got := junitCases(t, dir, "surefire-reports"); !slices.Equal(got, sorted(c.cases)) {
				t.Errorf("mvn package ran %q, want %q", got, c.cases)
			}
			runTool(t, e, dir, filepath.Join(gradle, "bin", exe("gradle")), "--no-scan", "--no-daemon", "-q", "build")
			if got := junitCases(t, dir, filepath.Join("build", "test-results")); !slices.Equal(got, sorted(c.cases)) {
				t.Errorf("gradle build ran %q, want %q", got, c.cases)
			}
			for _, d := range gradleBesideLock(t, e, dir, gradle) {
				t.Errorf("the export's Gradle build resolves %s", d)
			}
			if c.name != "kotlin" && c.name != "workspace" {
				return
			}
			jars, _ := filepath.Glob(filepath.Join(dir, c.member, "target", "app-*.jar"))
			if len(jars) != 1 {
				t.Fatalf("Maven's jars: %q", jars)
			}
			jar := jars[0]
			if out := toolOutput(t, e, dir, "jar", "tf", jar); !strings.Contains(out, "com/acme/app/MainKt.class") || !strings.Contains(out, "com/acme/app/Mark.class") {
				t.Errorf("Maven's %s holds:\n%s", jar, out)
			}
			if out := runTool(t, e, dir, filepath.Join(gradle, "bin", exe("gradle")), "--no-scan", "--no-daemon", "-q", ":"+strings.Trim(c.member+":run", ":")); !strings.Contains(out, "Hello, World!") {
				t.Errorf("gradle run printed %q", out)
			}
		})
	}
}

// resolvedPaths prints every library of the exported build's class and processor paths.
const resolvedPaths = `allprojects { p -> p.tasks.register('resolvedPaths') { doLast {
  ['compileClasspath', 'runtimeClasspath', 'testRuntimeClasspath', 'annotationProcessor', 'testAnnotationProcessor'].each { n ->
    p.configurations.findByName(n)?.incoming?.resolutionResult?.allComponents?.each {
      def id = it.id
      if (id instanceof org.gradle.api.artifacts.component.ModuleComponentIdentifier) println "resolved $n $id.group:$id.module $id.version"
    }
  }
} } }
`

// gradleBesideLock names each library the exported Gradle build of dir resolves to another version
// than dir's lock holds.
func gradleBesideLock(t *testing.T, e *env, dir, gradle string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "jk-lock.toml"))
	if err != nil {
		t.Fatal(err)
	}
	locked := map[string][]string{}
	for _, m := range regexp.MustCompile(`(?m)^name = "([^":]+:[^":]+)[^"]*"\nversion = "([^"]+)"`).FindAllStringSubmatch(string(b), -1) {
		locked[m[1]] = append(locked[m[1]], m[2])
	}
	if len(locked) == 0 {
		t.Fatalf("no library read from %s/jk-lock.toml", dir)
	}
	script := filepath.Join(t.TempDir(), "resolved.gradle")
	writeAll(t, script, resolvedPaths)
	out := runTool(t, e, dir, filepath.Join(gradle, "bin", exe("gradle")), "--no-scan", "--no-daemon", "-q", "-I", script, "resolvedPaths")
	var differ []string
	read := 0
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) != 4 || f[0] != "resolved" {
			continue
		}
		read++
		if v := locked[f[2]]; v != nil && !slices.Contains(v, f[3]) {
			differ = append(differ, f[2]+" "+f[3]+" on "+f[1]+", locked at "+strings.Join(v, ", "))
		}
	}
	if read == 0 {
		t.Fatalf("Gradle printed no library:\n%s", out)
	}
	return differ
}

// with adds files, each name after prefix, to into.
func with(files map[string]string, prefix string, into map[string]string) map[string]string {
	for name, text := range files {
		into[prefix+name] = text
	}
	return into
}

// runTool runs a build tool in dir in the test's private homes and fails the test when it fails.
func runTool(t *testing.T, e *env, dir, tool string, args ...string) string {
	t.Helper()
	cmd := exec.Command(tool, args...)
	cmd.Dir = dir
	cmd.Env = append(slices.Clone(e.vars), "JAVA_HOME="+jdkHome(), "GRADLE_USER_HOME="+filepath.Join(e.user, ".gradle"),
		"MAVEN_OPTS=-Duser.home="+e.user, "GRADLE_OPTS=-Duser.home="+e.user)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", filepath.Base(tool), strings.Join(args, " "), err, out)
	}
	return string(out)
}

func toolOutput(t *testing.T, e *env, dir, tool string, args ...string) string {
	t.Helper()
	return runTool(t, e, dir, filepath.Join(jdkHome(), "bin", exe(tool)), args...)
}

// junitCases is every case, "<class> <method>", of the JUnit XML reports in dir's directories that
// end in where, sorted.
func junitCases(t *testing.T, dir, where string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasPrefix(d.Name(), "TEST-") || !strings.HasSuffix(d.Name(), ".xml") ||
			!strings.Contains(filepath.Dir(p)+string(filepath.Separator), string(filepath.Separator)+where+string(filepath.Separator)) {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		var suite struct {
			Cases []struct {
				Name  string `xml:"name,attr"`
				Class string `xml:"classname,attr"`
			} `xml:"testcase"`
		}
		if err := xml.Unmarshal(b, &suite); err != nil {
			return err
		}
		for _, c := range suite.Cases {
			out = append(out, c.Class+" "+strings.TrimSuffix(c.Name, "()"))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// ranCases is junitCases of a jk test -O jsonl run.
func ranCases(t *testing.T, stdout string) []string {
	t.Helper()
	var out []string
	for _, line := range replayedCases(t, stdout) {
		line = strings.TrimSuffix(strings.TrimSuffix(line, " passed"), "()")
		out = append(out, strings.Replace(line, " ", "$", strings.Count(line, " ")-1)) // a nested class, as the JVM names it
	}
	slices.Sort(out)
	return out
}
