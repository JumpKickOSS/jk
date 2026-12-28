package e2e

import (
	"encoding/xml"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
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

// TestJavaExportRunsTheSameCases: what jk export maven and gradle write builds with the real tool
// and runs the test cases jk test runs: a Java project, a Kotlin one, and a workspace of both.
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
	}{
		{"java", with(core, "", map[string]string{"jk.toml": exportedCore}), "", coreCases},
		{"kotlin", with(app, "", map[string]string{"jk.toml": exportedApp + shared + "commons-lang3 = \"3.21.0\"\n"}), "", appCases},
		{"workspace", with(core, "core/", with(app, "app/", map[string]string{
			"jk.toml": exportedWorkspace, "core/jk.toml": exportedCore, "app/jk.toml": exportedApp + shared + "core.workspace = true\n",
		})), "app", slices.Concat(coreCases, appCases)},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := e.sub(t)
			dir := t.TempDir()
			for name, text := range c.files {
				writeAll(t, filepath.Join(dir, filepath.FromSlash(name)), text)
			}
			r := e.jk(dir, "-O", "jsonl", "test")
			if r.code != 0 {
				t.Fatalf("jk test: %s", r)
			}
			if got := ranCases(t, r.stdout); !slices.Equal(got, sorted(c.cases)) {
				t.Fatalf("jk test ran %q, want %q", got, c.cases)
			}
			for _, tool := range []string{"maven", "gradle"} {
				if r := e.jk(dir, "export", tool); r.code != 0 || strings.Contains(r.stderr, "warning") {
					t.Fatalf("jk export %s: %s", tool, r)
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
			if c.name == "java" {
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
