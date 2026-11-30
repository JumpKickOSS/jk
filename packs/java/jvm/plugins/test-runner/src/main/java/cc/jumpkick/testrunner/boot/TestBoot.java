// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner.boot;

import java.lang.invoke.MethodHandle;
import java.lang.invoke.MethodHandles;
import java.lang.invoke.MethodType;
import java.net.MalformedURLException;
import java.net.URL;
import java.net.URLClassLoader;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;

/**
 * A test JVM's main class, the one class of jk's its class path holds, as Surefire's booter is the
 * one of Maven's: the class path is the tests' own (their classes, the module's test dependencies,
 * its siblings), and jk's test runner, with the JUnit Platform launcher and engines jk adds and
 * what only they bring ({@value #PATH}), loads in a loader below it. A test sees what the build
 * declared: a TestNG suite that asserts {@code org.opentest4j} is absent finds it absent, though
 * the TestNG engine needs it; nothing of the runner's is on its class path. The runner's loader is
 * the context loader of the thread that starts it; the tests run on a thread whose context loader
 * is the application's ({@code TestThread}).
 */
public final class TestBoot {

    /** The system property naming the runner's class path, entries separated as a class path is. */
    public static final String PATH = "jk.test.runner.path";

    /** The system property naming the runner's main class, loaded from {@link #PATH}. */
    public static final String MAIN = "jk.test.runner.main";

    private TestBoot() {}

    public static void main(String[] args) throws Throwable {
        String path = System.getProperty(PATH);
        String main = System.getProperty(MAIN);
        if (path == null || path.isBlank() || main == null || main.isBlank()) {
            System.err.println("jk-test-runner: the test JVM was started without -D" + PATH + " and -D" + MAIN);
            System.exit(70);
            return;
        }
        System.clearProperty(PATH);
        System.clearProperty(MAIN);
        ClassLoader runner =
                new URLClassLoader("jk-test-runner", urls(path), ClassLoader.getSystemClassLoader());
        Thread.currentThread().setContextClassLoader(runner);
        MethodHandle entry = MethodHandles.publicLookup()
                .findStatic(
                        Class.forName(main, true, runner), "main", MethodType.methodType(void.class, String[].class));
        entry.invokeExact(args);
    }

    /** The URLs of a class path's entries, in order. */
    static URL[] urls(String path) throws MalformedURLException {
        List<URL> urls = new ArrayList<>();
        // JDK classes only: the JVM's own separator, as it splits its class path (an allow entry of
        // the one-host-surface guard: Classpaths would put jk's host classes before the tests).
        String separator = System.getProperty("path.separator", ":");
        for (String entry : path.split(java.util.regex.Pattern.quote(separator))) {
            if (!entry.isEmpty()) urls.add(Path.of(entry).toUri().toURL());
        }
        return urls.toArray(new URL[0]);
    }
}
