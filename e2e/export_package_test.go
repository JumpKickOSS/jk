package e2e

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Two folders of one name in one group. The library's optional dependency is its own alone; it and
// the program each provide the one service. The war pins a library lower than another asks for it, and
// has an optional one that brings two more.
var exportedPackages = map[string]string{
	"jk.toml": `name = "acme"
version = "1.0.0"

[java]
version = 25
group = "com.acme"

[workspace]
members = ["libs/core", "apps/core", "web"]
`,
	"libs/core/jk.toml": `name = "lib-core"
version = "1.0.0"

[java]
version = 25
group = "com.acme"

[java.dependencies]
jspecify = { group = "org.jspecify", name = "jspecify", version = "1.0.0", optional = true }
`,
	"libs/core/src/main/java/com/acme/core/Greeting.java": `package com.acme.core;

public interface Greeting {
    String text();
}
`,
	"libs/core/src/main/java/com/acme/core/Library.java": `package com.acme.core;

public final class Library implements Greeting {
    public String text() {
        return "library";
    }

    static @org.jspecify.annotations.Nullable String title(String s) {
        return s.toUpperCase();
    }
}
`,
	"libs/core/src/main/resources/META-INF/services/com.acme.core.Greeting": "com.acme.core.Library\n",
	"libs/core/src/test/java/com/acme/core/LibraryTest.java": `package com.acme.core;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class LibraryTest {
    @Test
    void titles() {
        assertEquals("HELLO", Library.title("hello"));
    }
}
`,
	// Eclipse signs its annotations' jar: a merged jar with that signature does not start.
	"apps/core/jk.toml": `name = "app-core"
version = "1.0.0"

[java]
version = 25
group = "com.acme"

[java.application]
main = "com.acme.app.Main"
assembly = true

[java.dependencies]
lib-core.workspace = true
annotation = "org.eclipse.jdt:org.eclipse.jdt.annotation:2.3.0"
`,
	"apps/core/src/main/java/com/acme/app/Main.java": `package com.acme.app;

import com.acme.core.Greeting;
import java.util.ServiceLoader;
import java.util.TreeSet;

public final class Main implements Greeting {
    public String text() {
        return "program";
    }

    public static void main(String[] args) {
        TreeSet<String> found = new TreeSet<>();
        for (Greeting g : ServiceLoader.load(Greeting.class)) found.add(g.text());
        System.out.println(found);
    }
}
`,
	"apps/core/src/main/resources/META-INF/services/com.acme.core.Greeting": "com.acme.app.Main\n",
	"web/jk.toml": `name = "web"
version = "1.0.0"

[java]
version = 25
group = "com.acme"

[java.war]

[java.dependencies]
lib-core.workspace = true
commons-csv = { group = "org.apache.commons", name = "commons-csv", version = "1.14.0", optional = true }
commons-text = "org.apache.commons:commons-text:1.13.1"

[java.managed-dependencies]
commons-lang3 = "org.apache.commons:commons-lang3:3.12.0"
`,
	"web/src/main/java/com/acme/web/Page.java": `package com.acme.web;

public final class Page {
    static final com.acme.core.Greeting GREETING = new com.acme.core.Library();
}
`,
	"web/src/main/webapp/index.html": "<p>Hello</p>\n",
}

// TestJavaExportPackagesTheSame: the fat jar and the war a real Maven and Gradle make of an export
// hold what jk's do: every provider of a service, no signature, a member's optional libraries in
// none of its dependents, a war's own with what they bring not in it, a managed version where a library asks for a newer one, each jar under its
// artifact's name.
func TestJavaExportPackagesTheSame(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("downloads the build tools' plugins: JK_E2E_NETWORK=1")
	}
	mvn, gradle := mavenHome(), gradleHome()
	if mvn == "" || gradle == "" {
		t.Skip("needs a Maven and a Gradle (JK_E2E_MAVEN_HOME, JK_E2E_GRADLE_HOME)")
	}
	e := javaEnv(t)
	dir := t.TempDir()
	for name, text := range exportedPackages {
		writeAll(t, filepath.Join(dir, filepath.FromSlash(name)), text)
	}
	check := func(t *testing.T) {
		t.Helper()
		if out := toolOutput(t, e, dir, "java", "-jar", built(t, dir, "app-core-1.0.0", "-all.jar")); !strings.Contains(out, "[library, program]") {
			t.Errorf("the fat jar finds %q", out)
		}
		var libs []string
		for line := range strings.Lines(toolOutput(t, e, dir, "jar", "tf", built(t, dir, "web-1.0.0", ".war"))) {
			if name, ok := strings.CutPrefix(strings.TrimSpace(line), "WEB-INF/lib/"); ok && name != "" {
				libs = append(libs, strings.Replace(name, "-SNAPSHOT", "", 1))
			}
		}
		slices.Sort(libs)
		if want := []string{"commons-lang3-3.12.0.jar", "commons-text-1.13.1.jar", "lib-core-1.0.0.jar"}; !slices.Equal(libs, want) {
			t.Errorf("the war holds %q, want %q", libs, want)
		}
	}
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	check(t)
	for _, tool := range []string{"maven", "gradle"} {
		r := e.jk(dir, "export", tool)
		if r.code != 0 {
			t.Fatalf("jk export %s: %s", tool, r)
		}
		if strings.Contains(r.stderr, "warning") {
			t.Errorf("jk export %s says %s", tool, r.stderr)
		}
	}
	for _, c := range []struct {
		name string
		args []string
	}{
		{"maven", []string{filepath.Join(mvn, "bin", mvnLauncher()), "-B", "-q", "package"}},
		{"gradle", []string{filepath.Join(gradle, "bin", exe("gradle")), "--no-scan", "--no-daemon", "-q", "build"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, m := range []string{"", "libs/core", "apps/core", "web"} {
				for _, out := range []string{"target", "build"} {
					if err := os.RemoveAll(filepath.Join(dir, filepath.FromSlash(m), out)); err != nil {
						t.Fatal(err)
					}
				}
			}
			runTool(t, e, dir, c.args[0], c.args[1:]...)
			check(t)
		})
	}
}

// built is the one file under dir named prefix, a snapshot's mark or none, and suffix.
func built(t *testing.T, dir, prefix, suffix string) string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && (d.Name() == prefix+suffix || d.Name() == prefix+"-SNAPSHOT"+suffix) {
			found = append(found, p)
		}
		return err
	})
	if err != nil || len(found) != 1 {
		t.Fatalf("%s…%s: %q, %v", prefix, suffix, found, err)
	}
	return found[0]
}
