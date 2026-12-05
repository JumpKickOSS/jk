package javapack_test

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/packs/java/javatest"
)

// junit4Packages are what a JUnit 4 fixture resolves beyond the Jupiter ones: JUnit 4 and its
// Hamcrest, and the Vintage engine jk adds for a declared junit:junit (on the declared Jupiter's
// line: without one it is resolved at latest, which needs a repository's metadata).
var junit4Packages = []string{
	"junit/junit/4.13.2",
	"org/hamcrest/hamcrest-core/1.3",
	"org/hamcrest/hamcrest-parent/1.3",
	"org/junit/vintage/junit-vintage-engine/6.1.3",
}

// setupJUnit4 is setup with the JUnit 4 packages seeded too.
func setupJUnit4(t *testing.T) (pack.Descriptor, string) {
	t.Helper()
	d, home := setup(t)
	stores = javatest.SeedLocal(t, t.TempDir(), append(slices.Clone(javatest.FixturePackages), junit4Packages...))
	return d, home
}

const junit4Toml = `name = "app"
version = "0.1.0"

[java]
version = 25
group = "com.example"

[java.dependencies]
commons-lang3 = "3.21.0"

[java.test-dependencies]
junit = { group = "junit", version = "4.13.2" }
junit-jupiter = "6.1.3"
`

// TestJavaRunnerOutOfTheTestsView proves a test JVM's class path is what the build declared, as
// under Surefire: a suite of JUnit 4 and Jupiter tests does not see the launcher or the Vintage
// engine jk adds (as assertj's TestNG suite does not see the opentest4j its engine brings:
// TestRunnerOnlyRowsTest; a suite without Jupiter resolves Vintage at latest, which this offline
// test cannot), nor any class of jk's runner but its boot class; no frame of the runner's is on
// the stack below a test (AssertJ's soft
// assertions name the first frame neither the JDK's, the Platform's nor Surefire's as the failing
// line: 49 assertj-core cases read LauncherPath.runOneShot there); and the context loader while a
// test runs is the one that defined it (Spring Data proxies a non-public repository interface in
// it).
func TestJavaRunnerOutOfTheTestsView(t *testing.T) {
	d, home := setupJUnit4(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), junit4Toml)
	write(t, filepath.Join(dir, "src/test/java/com/example/GreeterTest.java"), `package com.example;

import static org.junit.Assert.assertEquals;

import org.junit.Test;

public class GreeterTest {
    @Test
    public void greets() {
        assertEquals("Hello, Jk!", new Greeter().greet("jk"));
    }
}
`)
	write(t, filepath.Join(dir, "src/test/java/com/example/ViewTest.java"), `package com.example;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertNotNull;
import static org.junit.Assert.fail;

import java.lang.reflect.Proxy;
import org.junit.Test;

public class ViewTest {
    interface Repository {
        String name();
    }

    private static void absent(String name) {
        try {
            Class.forName(name);
            fail(name + " is on the tests' class path");
        } catch (ClassNotFoundException expected) {
            // what the build declared holds no such class
        }
    }

    @Test
    public void seesOnlyWhatTheBuildDeclared() {
        absent("org.junit.platform.launcher.Launcher");
        absent("org.junit.vintage.engine.VintageTestEngine");
        absent("cc.jumpkick.testrunner.TestRunner");
        absent("cc.jumpkick.plugin.process.PluginMain");
    }

    @Test
    public void noRunnerFrameBelowTheTest() {
        for (StackTraceElement e : new Throwable().getStackTrace()) {
            if (e.getClassName().startsWith("cc.jumpkick")) fail("a frame of jk's runner: " + e);
        }
        assertEquals("main", Thread.currentThread().getName());
    }

    @Test
    public void contextLoaderDefinesTheTests() {
        ClassLoader context = Thread.currentThread().getContextClassLoader();
        assertEquals(ViewTest.class.getClassLoader(), context);
        Object proxy = Proxy.newProxyInstance(context, new Class<?>[] {Repository.class}, (p, m, a) -> "repo");
        assertNotNull(proxy);
    }
}
`)
	b := newBuilder(t, d, home, dir)
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"test": "ran"})
	passed := 0
	for _, c := range b.cases() {
		if c.Outcome == "passed" {
			passed++
			continue
		}
		t.Errorf("case %v: %s %s\n%s", c.Test, c.Outcome, c.Message, c.Stack)
	}
	if passed != 4 {
		t.Errorf("%d cases passed, want 4 (greets, and ViewTest's three): %v", passed, b.cases())
	}
}

// TestJavaVintageClassByClass proves the Vintage engine's tests are discovered and run one class
// at a time, as Surefire's JUnit 4 provider runs them: eight JUnit 3 suites whose suite() builds
// 40 MiB of test cases each run in a 96 MiB heap. Discovered over the whole test root at once, as
// before, every runner was built before the first test ran, and guava-testlib's 1.1 million cases
// outgrew its own -Xmx1536M.
func TestJavaVintageClassByClass(t *testing.T) {
	d, home := setupJUnit4(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), junit4Toml+"\n[java.test]\njvm-args = [\"-Xmx96m\"]\n")
	write(t, filepath.Join(dir, "src/test/java/com/example/GreeterTest.java"), `package com.example;

import junit.framework.TestCase;

public class GreeterTest extends TestCase {
    public void testGreets() {
        assertEquals("Hello, Jk!", new Greeter().greet("jk"));
    }
}
`)
	const classes, cases = 8, 2560
	for i := range classes {
		write(t, filepath.Join(dir, fmt.Sprintf("src/test/java/com/example/Big%dTest.java", i)), fmt.Sprintf(`package com.example;

import junit.framework.Test;
import junit.framework.TestCase;
import junit.framework.TestSuite;

public class Big%[1]dTest extends TestCase {
    private final byte[] held = new byte[16 * 1024];

    public Big%[1]dTest(String name) {
        super(name);
    }

    public static Test suite() {
        TestSuite suite = new TestSuite("Big%[1]d");
        for (int i = 0; i < %[2]d; i++) suite.addTest(new Big%[1]dTest("testHolds"));
        return suite;
    }

    public void testHolds() {
        assertEquals(16 * 1024, held.length);
    }
}
`, i, cases))
	}
	b := newBuilder(t, d, home, dir)
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"test": "ran"})
	passed := 0
	for _, c := range b.cases() {
		if c.Outcome == "passed" {
			passed++
			continue
		}
		t.Errorf("case %v: %s %s", c.Test, c.Outcome, c.Message)
		break
	}
	if want := classes*cases + 1; passed != want {
		var why []string
		for _, dg := range b.diagnostics() {
			why = append(why, dg.Message)
		}
		t.Errorf("%d cases passed, want %d; diagnostics: %s", passed, want, strings.Join(why, " | "))
	}
}

// TestJavaTestsListenerSeesTheLauncher proves a suite that plugs into the JUnit Platform launcher
// from its own test sources runs: the tests register a TestExecutionListener
// (META-INF/services/org.junit.platform.launcher.TestExecutionListener, as jk's own Java tree's
// members do) and compile against the launcher jk adds without declaring it. The launcher then
// loads with the tests' class path, where the listener can see the interface it implements, as
// the Java-only jk and Surefire put it; below it, beside jk's runner, the test JVM failed with
// NoClassDefFoundError: org/junit/platform/launcher/TestExecutionListener and no case ran.
func TestJavaTestsListenerSeesTheLauncher(t *testing.T) {
	d, home := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "src/test/java/com/example/PlanListener.java"), `package com.example;

import org.junit.platform.launcher.TestExecutionListener;
import org.junit.platform.launcher.TestPlan;

public class PlanListener implements TestExecutionListener {
    static volatile boolean started;

    @Override
    public void testPlanExecutionStarted(TestPlan plan) {
        started = true;
    }
}
`)
	write(t, filepath.Join(dir, "src/test/resources/META-INF/services/org.junit.platform.launcher.TestExecutionListener"),
		"com.example.PlanListener\n")
	write(t, filepath.Join(dir, "src/test/java/com/example/ListenerTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;

class ListenerTest {
    @Test
    void theLauncherCalledTheListener() {
        assertTrue(PlanListener.started, "the launcher never called the tests' TestExecutionListener");
    }
}
`)
	b := newBuilder(t, d, home, dir)
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"test": "ran"})
	passed := 0
	for _, c := range b.cases() {
		if c.Outcome == "passed" {
			passed++
			continue
		}
		t.Errorf("case %v: %s %s\n%s", c.Test, c.Outcome, c.Message, c.Stack)
	}
	if want := 3; passed != want { // the fixture's GreeterTest's two and ListenerTest's one
		var why []string
		for _, dg := range b.diagnostics() {
			why = append(why, dg.Message)
		}
		t.Errorf("%d cases passed, want %d: %v; diagnostics: %s", passed, want, b.cases(), strings.Join(why, " | "))
	}
}

// TestJavaRunnerClassesOnTheTestsPathStayJks proves jk's runner runs as jk's when the tests' class
// path holds classes of the same names (jk's own pack host depends on jk's test runner, so its
// tests' class path holds a copy of the runner and the plugin SDK it starts from): the runner's
// loader looks in its own path first. Asked of the tests' class path first, the copy ran: in jk's
// tree it linked against a launcher only the runner's loader holds and the test JVM failed with
// NoClassDefFoundError: org/junit/platform/launcher/TestExecutionListener; here the project's
// PluginMain stands in for it and exits.
func TestJavaRunnerClassesOnTheTestsPathStayJks(t *testing.T) {
	d, home := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "src/test/java/cc/jumpkick/plugin/process/PluginMain.java"), `package cc.jumpkick.plugin.process;

public final class PluginMain {
    public static void main(String[] args) {
        System.err.println("the project's PluginMain ran instead of jk's runner");
        System.exit(70);
    }
}
`)
	b := newBuilder(t, d, home, dir)
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"test": "ran"})
	passed := 0
	for _, c := range b.cases() {
		if c.Outcome == "passed" {
			passed++
			continue
		}
		t.Errorf("case %v: %s %s\n%s", c.Test, c.Outcome, c.Message, c.Stack)
	}
	if want := 2; passed != want { // the fixture's GreeterTest's two
		var why []string
		for _, dg := range b.diagnostics() {
			why = append(why, dg.Message)
		}
		t.Errorf("%d cases passed, want %d: %v; diagnostics: %s", passed, want, b.cases(), strings.Join(why, " | "))
	}
}

// TestJavaRunnerServicesOnTheTestsPathStayJks proves jk's runner finds itself alone when the
// tests' class path registers providers of the runner's own service (jk's pack host depends on
// jk's plugins, whose jars register cc.jumpkick.plugin.Plugin): a service jk's runner jar
// registers is looked up on the runner's path alone. Through the tests' class path, the runner's
// plugin lookup met the tests' providers and the test JVM failed with ServiceConfigurationError:
// cc.jumpkick.plugin.Plugin: ... not a subtype.
func TestJavaRunnerServicesOnTheTestsPathStayJks(t *testing.T) {
	d, home := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "src/test/java/com/example/NotJksPlugin.java"), `package com.example;

public final class NotJksPlugin {}
`)
	write(t, filepath.Join(dir, "src/test/resources/META-INF/services/cc.jumpkick.plugin.Plugin"), "com.example.NotJksPlugin\n")
	b := newBuilder(t, d, home, dir)
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"test": "ran"})
	passed := 0
	for _, c := range b.cases() {
		if c.Outcome == "passed" {
			passed++
			continue
		}
		t.Errorf("case %v: %s %s\n%s", c.Test, c.Outcome, c.Message, c.Stack)
	}
	if want := 2; passed != want { // the fixture's GreeterTest's two
		var why []string
		for _, dg := range b.diagnostics() {
			why = append(why, dg.Message)
		}
		t.Errorf("%d cases passed, want %d: %v; diagnostics: %s", passed, want, b.cases(), strings.Join(why, " | "))
	}
}
